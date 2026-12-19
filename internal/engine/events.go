package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type submission struct {
	Agent                string            `json:"agent"`
	SessionID            string            `json:"sessionId"`
	Revision             string            `json:"revision"`
	CurrentTitle         string            `json:"currentTitle"`
	TitleOrigin          string            `json:"titleOrigin"`
	Project              string            `json:"project"`
	OriginalGoal         string            `json:"originalGoal"`
	ConfirmationOnly     bool              `json:"confirmationOnly"`
	SubstantiveActivity  bool              `json:"substantiveActivity"`
	OrcaID               string            `json:"orcaSessionId"`
	OrcaNativeHandle     string            `json:"orcaNativeHandle"`
	OrcaTitle            *string           `json:"orcaTitle"`
	OrcaOrigin           string            `json:"orcaTitleOrigin"`
	NativeOnly           bool              `json:"nativeTitleOnly"`
	Turns                []turn            `json:"turns"`
	ProtectionEpoch      *int64            `json:"protectionEpoch"`
	Observation          *eventObservation `json:"observation,omitempty"`
	IngressKey           string            `json:"ingressKey,omitempty"`
	SourceScope          string            `json:"sourceScope,omitempty"`
	SessionKind          string            `json:"sessionKind"`
	TurnCount            int               `json:"turnCount"`
	TurnID               json.RawMessage   `json:"turnId"`
	Surface              string            `json:"surface"`
	ReviewOnly           bool              `json:"reviewOnly"`
	returning            bool
	sourceChanged        bool
	orcaManual, reassess bool
	orcaWriter           OrcaIngressEvidence
	orcaGeneration       string
}

type turn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type session struct {
	revision, title, orcaID, orcaManaged    string
	projectKey, priorRevision, priorProject string
	protectionReason                        string
	priorTitle                              string
	orcaUnlockedBase                        *string
	protectionEpoch                         int64
	queuePosition                           int64
	manualChanged                           bool
	manual                                  bool
	supersedes, abortNaming                 bool
}

var validAgent = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
var validTurnUUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validTurnID(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var legacy int
	if json.Unmarshal(raw, &legacy) == nil {
		return true // 保留历史整数及显式 null。
	}
	var uuid string
	return json.Unmarshal(raw, &uuid) == nil && validTurnUUID.MatchString(uuid)
}

func validString(value string, max int) bool {
	return len(value) <= max && !strings.ContainsFunc(value, unicode.IsControl)
}

func validKey(agent, id string) bool {
	return validAgent.MatchString(agent) && id != "" && validString(id, 256)
}

func validOrigin(origin string) bool {
	return origin == "" || origin == "auto" || origin == "manual" || origin == "unknown"
}

func (p submission) validate() error {
	if !validKey(p.Agent, p.SessionID) || p.Revision == "" || !validString(p.Revision, 512) ||
		!validString(p.CurrentTitle, 2048) || !validString(p.Project, 4096) || !validString(p.OrcaID, 256) ||
		!validString(p.OrcaNativeHandle, 4096) {
		return errors.New("会话键、版本或标题无效")
	}
	if !validOrigin(p.TitleOrigin) || !validOrigin(p.OrcaOrigin) ||
		(p.OrcaTitle != nil && (p.OrcaID == "" || !validString(*p.OrcaTitle, 2048))) ||
		(p.OrcaOrigin != "" && p.OrcaTitle == nil) || (p.OrcaNativeHandle != "" && p.OrcaID == "") {
		return errors.New("标题来源或 Orca 绑定无效")
	}
	if p.TurnCount < 0 || !validTurnID(p.TurnID) || !validString(p.Surface, 128) ||
		(p.ProtectionEpoch != nil && *p.ProtectionEpoch < 0) ||
		(p.SessionKind != "" && p.SessionKind != "project" && p.SessionKind != "bot") ||
		p.ReviewOnly {
		return errors.New("会话保护版本或类型无效")
	}
	if p.NativeOnly && (strings.TrimSpace(p.CurrentTitle) == "" || len(p.Turns) > 0 || p.OrcaID == "" || p.OrcaTitle == nil) {
		return errors.New("仅同步模式需要宿主已确认的会话标题及完整 Orca 绑定")
	}
	if !validString(p.SourceScope, 128) || p.Observation != nil && (p.NativeOnly || p.ProtectionEpoch == nil || p.Observation.Scope == "" ||
		!validString(p.Observation.Scope, 128) || !validString(p.Observation.Version, 128)) {
		return errors.New("invalid event observation")
	}
	if len(p.Turns) > 24 {
		return errors.New("最近对话最多 24 条")
	}
	for _, t := range p.Turns {
		if t.Role != "user" && t.Role != "assistant" {
			return errors.New("不支持的对话角色")
		}
	}
	return nil
}

func loadSession(ctx context.Context, q queryer, agent, id string) (session, error) {
	var s session
	err := q.QueryRowContext(ctx, `SELECT revision,title,manual,orca_id,orca_managed,project_key,protection_reason,
		protection_epoch,orca_unlocked_base FROM sessions WHERE agent=? AND session_id=?`, agent, id).
		Scan(&s.revision, &s.title, &s.manual, &s.orcaID, &s.orcaManaged, &s.projectKey, &s.protectionReason, &s.protectionEpoch, &s.orcaUnlockedBase)
	return s, err
}

func (e *Engine) submit(ctx context.Context, p submission) (accepted, error) {
	if err := p.validate(); err != nil {
		return accepted{}, err
	}
	// Persist the external event before any downstream work. This makes the
	// accepted response recoverable across process restarts and gives callers a
	// stable idempotency boundary.
	key := p.IngressKey
	if key == "" {
		var err error
		entry, _, err := e.EnqueueInbox(ctx, observationInboxKey(p.Agent, p.SessionID, p.Revision, p.NativeOnly, p.Observation, p.ProtectionEpoch), p.Agent, p.SessionID, p)
		if err != nil {
			return accepted{}, err
		}
		key = entry.IdempotencyKey
	}
	// AGY 的原生标题保持不动。后续命名比较的是侧栏中上次已确认的 Orca 标题。
	input := p
	if b, ok := OrcaIngressBinding(ctx); ok && b.Writer == OrcaChatOnly && p.OrcaOrigin == "manual" && p.OrcaTitle != nil {
		input.CurrentTitle = *p.OrcaTitle
	}
	payload, err := makePrompt(input)
	if err != nil {
		return accepted{}, err
	}
	unlock, err := e.chatSends.lock(ctx, chatSendKey{agent: p.Agent, id: p.SessionID})
	if err != nil {
		return accepted{}, err
	}
	e.activeMu.Lock()
	defer e.activeMu.Unlock()
	var observed session
	result, err := transact(ctx, e.db, func(tx *sql.Tx) (accepted, error) {
		if c := e.canary; c != nil {
			if err := c.checkSubmit(ctx, tx, key, p); err != nil {
				return accepted{}, err
			}
		}
		finish := func(result accepted, status, code string) (accepted, error) {
			if status == InboxSkippedProtected {
				result.Reason = code
			}
			return result, updateInbox(ctx, tx, key, status, code, e.now().UnixMilli())
		}
		var inboxStatus, inboxError string
		if err := tx.QueryRowContext(ctx, `SELECT status,error_code FROM event_inbox WHERE idempotency_key=? AND agent=? AND session_id=?`,
			key, p.Agent, p.SessionID).Scan(&inboxStatus, &inboxError); err != nil {
			return accepted{}, err
		}
		if e.canary == nil && (inboxStatus == InboxTerminalFailed || inboxStatus == InboxSkippedProtected) {
			resumed, err := recheckChatAdmission(ctx, tx, key, p)
			if err != nil {
				return accepted{}, err
			}
			if resumed {
				inboxStatus = InboxProcessing
			}
		}
		if inboxStatus == InboxTerminalFailed || inboxStatus == InboxRetryableFailed {
			return accepted{Status: inboxError}, nil
		}
		if inboxStatus == InboxSkippedProtected && inboxError != "" {
			return accepted{Accepted: true, Status: InboxSkippedProtected, Reason: inboxError}, nil
		}
		if allowed, err := permitRegistryDelivery(ctx, tx, key, p); err != nil || !allowed {
			if err != nil {
				return accepted{}, err
			}
			return finish(accepted{Status: "binding_changed"}, InboxTerminalFailed, "binding_changed")
		}
		current, err := observationState(ctx, tx, p.Agent, p.SessionID)
		if err != nil {
			return accepted{}, err
		}
		scope := p.SourceScope
		if !p.NativeOnly {
			scope = ""
			if p.Observation != nil {
				scope = p.Observation.Scope
			}
		}
		if current.Scope != "" && scope != current.Scope || p.SourceScope != "" && p.Observation != nil && scope != p.SourceScope {
			return finish(accepted{Status: "observation_scope_unverified"}, InboxTerminalFailed, "observation_scope_unverified")
		}
		state, err := e.titleEligibility(ctx, tx, sessionRequest{Agent: p.Agent, SessionID: p.SessionID, Revision: p.Revision})
		if err != nil {
			return accepted{}, err
		}
		if (state.Locked && (!p.NativeOnly || p.TitleOrigin != "manual" || p.CurrentTitle == state.title)) ||
			(p.ProtectionEpoch != nil && *p.ProtectionEpoch != state.Epoch) {
			return finish(accepted{Accepted: true, Status: InboxSkippedProtected}, InboxSkippedProtected, "")
		}
		if e.canary == nil && unverifiedOrcaWriter(ctx, p, scope) && (!p.NativeOnly || p.TitleOrigin != "manual") {
			return finish(accepted{Accepted: true, Status: InboxSkippedProtected}, InboxSkippedProtected, orcaWriterUnverified)
		}
		if b, ok := OrcaIngressBinding(ctx); e.canary == nil && ok &&
			b.Writer.Covers(p.Agent) && verifiedOrcaChat(b, p) && !unverifiedOrcaWriter(ctx, p, scope) {
			source := SessionSource{Agent: p.Agent, Entry: registrySubmissionEntry(p), Scope: b.RegistryScope}
			generation, err := orcaChatGeneration(ctx, tx, p.Agent, p.SessionID, p.OrcaID, scope, b.HostRevision, "", source.id())
			if errors.Is(err, sql.ErrNoRows) || e.syncer == nil {
				return finish(accepted{Accepted: true, Status: InboxSkippedProtected}, InboxSkippedProtected, orcaWriterUnverified)
			}
			if err != nil {
				return accepted{}, err
			}
			if p.OrcaOrigin == "manual" {
				owned, err := managedChatBaseline(ctx, tx, p.Agent, p.SessionID, p.OrcaID, scope, generation, b.TargetIdentity, *p.OrcaTitle, p.CurrentTitle, b.Writer)
				if err != nil {
					return accepted{}, err
				}
				if !owned {
					return finish(accepted{Accepted: true, Status: InboxSkippedProtected}, InboxSkippedProtected, orcaWriterUnverified)
				}
			}
			p.orcaWriter, p.orcaGeneration = b, generation
			if b.Writer == OrcaChatOnly && b.NativeBaseline != "" && p.TitleOrigin == "unknown" {
				p.TitleOrigin = "auto"
			}
		}
		p.sourceChanged = p.Observation != nil && current.Scope == ""
		before, err := loadSession(ctx, tx, p.Agent, p.SessionID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return accepted{}, err
		}
		if p.orcaGeneration != "" && !p.orcaWriter.Bot && before.orcaManaged != "" && !p.managedChat() &&
			RequiresOrcaWriterProof(p.Agent) {
			// 经确认的普通聊天不能借来源回退重新取得首轮权限。
			return finish(accepted{Accepted: true, Status: InboxSkippedProtected}, InboxSkippedProtected, orcaWriterUnverified)
		}
		p.orcaManual, err = verifiedOrcaManual(ctx, tx, p, before)
		if err != nil {
			return accepted{}, err
		}
		if p.Observation != nil && p.Observation.Version != current.Version {
			newProtectionEvidence := p.orcaManual || p.TitleOrigin == "manual" && p.CurrentTitle != before.title ||
				p.TitleOrigin == "auto" && before.protection() == decisionProtected
			if state.Seen && state.revision == p.Revision && !newProtectionEvidence {
				return finish(accepted{Accepted: true, Status: "duplicate"}, InboxApplied, "")
			}
			return finish(accepted{Status: "stale_observation"}, InboxTerminalFailed, "stale_observation")
		}
		var exists bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events
			WHERE agent=? AND session_id=? AND revision=? AND native_only=?)`, p.Agent, p.SessionID, p.Revision, p.NativeOnly).Scan(&exists)
		if err != nil {
			return accepted{}, err
		}
		if exists {
			p.reassess, err = reconsiderCurrentTitle(ctx, tx, p)
			if err != nil {
				return accepted{}, err
			}
			if p.reassess {
				if err := archiveEvaluation(ctx, tx, p); err != nil {
					return accepted{}, err
				}
				exists = false
			}
		}
		if exists {
			// A current native branch can return to an old revision. Invalidate
			// other work, but do not attach a binding or replay its old result.
			if p.Observation != nil {
				prior, err := loadSession(ctx, tx, p.Agent, p.SessionID)
				if err != nil {
					return accepted{}, err
				}
				if prior.revision != p.Revision || p.sourceChanged || p.OrcaID != "" && p.OrcaID != prior.orcaID {
					p.returning = prior.revision != p.Revision
					observed, err = observeSubmission(ctx, tx, p, e.now().UnixMilli())
					if err != nil {
						return accepted{}, err
					}
					if err = advanceObservation(ctx, tx, p.Agent, p.SessionID, scope); err != nil {
						return accepted{}, err
					}
					return finish(accepted{Accepted: true, Status: "duplicate"}, InboxApplied, "")
				}
			}
			if same, err := samePendingChat(ctx, tx, p); err != nil {
				return accepted{}, err
			} else if same {
				return finish(accepted{Accepted: true, Status: "duplicate"}, InboxApplied, "")
			}
			attached, err := e.attachDuplicateBinding(ctx, tx, p)
			if err != nil {
				return accepted{}, err
			}
			if p.Observation != nil {
				// A verified duplicate consumed this observation. A future
				// title read of the same turn must be able to get a new receipt.
				if err := advanceObservation(ctx, tx, p.Agent, p.SessionID, scope); err != nil {
					return accepted{}, err
				}
			}
			return finish(accepted{Accepted: true, SyncStatus: attached}, InboxApplied, "")
		}
		observed, err = observeSubmission(ctx, tx, p, e.now().UnixMilli())
		if err != nil {
			return accepted{}, err
		}
		if err := e.insertSubmission(ctx, tx, p, observed, payload); err != nil {
			return accepted{}, err
		}
		if !p.NativeOnly && (payload != nil || observed.protectionReason == decisionManual) {
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET recheck_revision='' WHERE agent=? AND session_id=? AND recheck_revision<>''`, p.Agent, p.SessionID); err != nil {
				return accepted{}, err
			}
		}
		if !p.NativeOnly || observed.supersedes {
			if err := advanceObservation(ctx, tx, p.Agent, p.SessionID, scope); err != nil {
				return accepted{}, err
			}
		}
		if p.Agent == "codex" && !p.NativeOnly && !observed.manual && before.orcaID != "" &&
			current.Scope != "" && before.title == p.CurrentTitle {
			if err := advanceKeptBot(ctx, tx, p, before, current); err != nil {
				return accepted{}, err
			}
		}
		if !p.NativeOnly && !observed.manual && p.OrcaID != "" && p.OrcaTitle != nil && validOrigin(p.OrcaOrigin) && p.OrcaNativeHandle != "" && observed.title != "" && observed.title == p.CurrentTitle {
			status := syncPolicy(p.OrcaID, p.OrcaTitle, p.OrcaOrigin, observed.orcaManaged, observed.title)
			_, err = tx.ExecContext(ctx, `UPDATE events SET orca_id=?,orca_base=?,orca_origin=?,native_handle=?,sync_status=?,updated=?
				WHERE agent=? AND session_id=? AND title=? AND status='applied' AND sync_status='unbound' AND review_only=0
				AND NOT EXISTS (SELECT 1 FROM events newer WHERE newer.agent=events.agent AND newer.session_id=events.session_id AND newer.rowid>events.rowid AND (newer.status='applied' OR newer.sync_status IN ('pending','writing','synced','unchanged','protected','blocked')))
				AND rowid=(SELECT rowid FROM events latest WHERE latest.agent=? AND latest.session_id=? AND latest.title=? AND latest.status='applied' AND latest.sync_status='unbound' AND latest.review_only=0 ORDER BY latest.rowid DESC LIMIT 1)`,
				p.OrcaID, *p.OrcaTitle, p.OrcaOrigin, p.OrcaNativeHandle, status, e.now().UnixMilli(), p.Agent, p.SessionID, observed.title, p.Agent, p.SessionID, observed.title)
			if err != nil {
				return accepted{}, err
			}
		}
		if observed.protectionReason != "" {
			return finish(accepted{Accepted: true, Status: InboxSkippedProtected}, InboxSkippedProtected, "")
		}
		return finish(accepted{Accepted: true}, InboxApplied, "")
	})
	unlock()
	if err == nil {
		if observed.abortNaming {
			e.cancelSuperseded(p.Agent, p.SessionID)
		}
		signal(e.modelWake)
		signal(e.syncWake)
	}
	return result, err
}

func observeSubmission(ctx context.Context, tx *sql.Tx, p submission, now int64) (session, error) {
	s, err := loadSession(ctx, tx, p.Agent, p.SessionID)
	first := errors.Is(err, sql.ErrNoRows)
	if err != nil && !first {
		return s, err
	}
	wasManual := s.manual
	manual := p.TitleOrigin == "manual" || p.orcaManual
	if !manual && !first {
		manual, err = confirmedExternalCodexRename(ctx, tx, p, s)
		if err != nil {
			return s, err
		}
	}
	if manual {
		s.manualChanged = !first && (s.title != p.CurrentTitle || p.orcaManual)
		s.priorTitle = s.title
		if s.protectionReason != decisionManual {
			s.protectionEpoch++
		}
		s.manual = true
		s.protectionReason = decisionManual
	} else if s.protection() == decisionProtected && p.Observation != nil && p.TitleOrigin == "auto" {
		s.manual, s.protectionReason = false, ""
	}
	if first {
		agyTakeover := p.Agent == "antigravity" && p.TurnCount == 1 && p.Revision != "" && !manual && p.TitleOrigin != "manual" && p.OrcaOrigin != "manual"
		codexTakeover := p.Agent == "codex" && p.Surface == "cli" && p.TurnCount == 1 && p.Revision != "" && !manual && p.TitleOrigin != "manual" && p.OrcaOrigin != "manual" && !p.NativeOnly
		if agyTakeover || codexTakeover {
			var history bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM title_operations WHERE agent=? AND session_id=?)`, p.Agent, p.SessionID).Scan(&history); err != nil {
				return s, err
			}
			agyTakeover, codexTakeover = agyTakeover && !history, codexTakeover && !history
		}
		s.manual = s.manual || (!agyTakeover && !codexTakeover && p.CurrentTitle != "" && p.TitleOrigin != "auto")
	} else if p.CurrentTitle != s.title {
		var inFlight bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events
			WHERE agent=? AND session_id=? AND status='claimed' AND title=?)`, p.Agent, p.SessionID, p.CurrentTitle).Scan(&inFlight)
		if err != nil {
			return s, err
		}
		var managed bool
		if !inFlight && p.Agent == "antigravity" {
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM title_operations own WHERE own.agent=? AND own.session_id=? AND own.claim_state='committed' AND own.readback_confirmed=1 AND own.after_title=? AND NOT EXISTS (SELECT 1 FROM title_operations later WHERE later.agent=own.agent AND later.session_id=own.session_id AND later.created_at>own.updated_at AND later.ownership_state='user_owned'))`, p.Agent, p.SessionID, p.CurrentTitle).Scan(&managed)
			if err != nil {
				return s, err
			}
		}
		if !inFlight && !managed && p.TitleOrigin != "auto" {
			s.manual = true
		}
	}
	if s.orcaUnlockedBase != nil && p.OrcaID == s.orcaID && p.OrcaTitle != nil && *p.OrcaTitle != *s.orcaUnlockedBase {
		s.orcaUnlockedBase = nil
	}
	if p.Agent == "antigravity" && !wasManual && s.manual {
		_, err = tx.ExecContext(ctx, `INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,claim_state,error_code,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, "user:"+rand.Text(), p.Agent, p.SessionID, p.Surface, "user_observed", OwnershipUser, Failed, decisionManual, now, now)
		if err != nil {
			return s, err
		}
	}
	targetChanged := p.sourceChanged || p.returning || !first && p.OrcaID != "" && p.OrcaID != s.orcaID
	s.abortNaming = targetChanged || p.CurrentTitle != s.title || s.manual
	s.supersedes = !p.NativeOnly || s.abortNaming
	preserveInitial := !s.abortNaming && s.title == "" && p.Agent != "pi"
	if s.supersedes {
		if !s.abortNaming {
			err = tx.QueryRowContext(ctx, `SELECT coalesce(min(coalesce(queue_position,rowid)),0)
				FROM events WHERE agent=? AND session_id=? AND status='queued' AND review_only=0`,
				p.Agent, p.SessionID).Scan(&s.queuePosition)
			if err != nil {
				return s, err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE events SET status='stale',payload=NULL,updated=?,decision_reason=?
			WHERE agent=? AND session_id=? AND (status='queued' OR
				(status='running' AND ?) OR
				(NOT (? AND base='') AND (status='candidate' OR (status='claimed' AND (title<>? OR ?)))))`,
			now, s.protection(), p.Agent, p.SessionID, s.abortNaming, preserveInitial, p.CurrentTitle, s.manual || targetChanged)
		if err != nil {
			return s, err
		}
	}
	if s.protectionReason == decisionManual {
		_, err = tx.ExecContext(ctx, `UPDATE events SET sync_status=CASE WHEN `+pendingChatWrite+`
			THEN 'readback_required' ELSE 'stale' END,updated=?
			WHERE agent=? AND session_id=? AND sync_status IN ('pending','writing','failed','protected','blocked','readback_required','recheck_required')`, now, p.Agent, p.SessionID)
		if err != nil {
			return s, err
		}
	}
	if !p.NativeOnly {
		s.priorRevision, s.priorProject = s.revision, s.projectKey
		s.revision = p.Revision
		_, s.projectKey = inspectProject(p.Project)
		if p.Agent == "antigravity" && p.orcaGeneration != "" && p.orcaWriter.Writer == OrcaChatOnly &&
			!p.orcaWriter.Bot && registrationScope.MatchString(p.orcaWriter.ChatProject) {
			s.projectKey = "acp:" + p.orcaWriter.ChatProject
		}
	}
	if p.OrcaID != "" && p.OrcaID != s.orcaID {
		s.orcaID = p.OrcaID
		s.orcaManaged = ""
		s.orcaUnlockedBase = nil
	}
	s.title = p.CurrentTitle
	_, err = tx.ExecContext(ctx, `INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id,orca_managed,project_key,
		protection_reason,protection_epoch,session_kind,orca_unlocked_base)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(agent,session_id) DO UPDATE SET
		revision=excluded.revision,title=excluded.title,manual=excluded.manual,orca_id=excluded.orca_id,
		orca_managed=excluded.orca_managed,project_key=excluded.project_key,protection_reason=excluded.protection_reason,
		protection_epoch=excluded.protection_epoch,
		orca_unlocked_base=excluded.orca_unlocked_base,
		session_kind=coalesce(nullif(excluded.session_kind,''),sessions.session_kind)`,
		p.Agent, p.SessionID, s.revision, s.title, s.manual, s.orcaID, s.orcaManaged, s.projectKey,
		s.protection(), s.protectionEpoch, p.SessionKind, s.orcaUnlockedBase)
	return s, err
}

func confirmedExternalCodexRename(ctx context.Context, tx *sql.Tx, p submission, s session) (bool, error) {
	// Orca also marks the manager's own rename as user. Require a verified common
	// baseline, and exclude this manager's current and earlier writes.
	if p.Agent != "codex" || p.TitleOrigin == "auto" || p.OrcaID == "" || p.OrcaID != s.orcaID || p.OrcaNativeHandle != p.SessionID ||
		p.OrcaOrigin != "manual" || p.OrcaTitle == nil || *p.OrcaTitle != p.CurrentTitle || p.CurrentTitle == "" ||
		s.orcaManaged == "" || s.title != s.orcaManaged || p.CurrentTitle == s.title {
		return false, nil
	}
	var ownWrite bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE agent=? AND session_id=?
		AND title=? AND (status IN ('claimed','applied') OR sync_status IN ('writing','synced')))`,
		p.Agent, p.SessionID, p.CurrentTitle).Scan(&ownWrite)
	return err == nil && !ownWrite, err
}

func (e *Engine) insertSubmission(ctx context.Context, tx *sql.Tx, p submission, s session, payload []byte) error {
	status, syncStatus := "queued", ""
	reason := s.protection()
	var finalized *int64
	now := e.now().UnixMilli()
	var skips int
	var err error
	if !p.reassess {
		skips, err = confirmationSkips(ctx, tx, p, s)
		if err != nil {
			return err
		}
	}
	var throttled bool
	var throttleSkip int
	var hashes []string
	var goalHash string
	if !p.NativeOnly {
		hashes = hashTurnWindow(p.Turns)
		goalHash = hashText([]byte(p.OriginalGoal))
	}
	if payload != nil && skips == 0 && !p.reassess {
		throttled, throttleSkip, err = throttleNaming(ctx, tx, p, s, now, hashes, goalHash)
		if err != nil {
			return err
		}
	}
	if reason == "" && !p.NativeOnly {
		switch {
		case payload == nil:
			reason = decisionNoContent
		case skips > 0:
			reason = decisionConfirmation
		case throttled && throttleSkip == 0:
			reason = decisionDuplicate
		case throttled:
			reason = decisionThrottle
		}
	}
	switch {
	case s.manualChanged:
		status, finalized, payload = "manual_change", &now, nil
		if p.OrcaTitle != nil && *p.OrcaTitle != p.CurrentTitle {
			syncStatus = "blocked"
		}
	case p.NativeOnly:
		status = "native"
		if s.protectionReason == decisionManual {
			syncStatus = "blocked"
		} else {
			syncStatus = syncPolicy(p.OrcaID, p.OrcaTitle, p.OrcaOrigin, s.orcaManaged, p.CurrentTitle)
		}
	case s.manual || payload == nil || skips > 0 || throttled:
		status = "kept"
		finalized = &now
		payload = nil
	}
	base := p.CurrentTitle
	if s.manualChanged {
		base = s.priorTitle
	}
	eventID := rand.Text()
	if e.canary != nil {
		eventID = e.canary.eventID
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO events(id,agent,session_id,revision,native_only,base,title,status,payload,
		orca_id,orca_base,orca_origin,sync_status,created,updated,finalized,turns_hash,turn_count,confirmation_skips,native_handle,throttle_skips,
		turn_hashes,goal_hash,decision_reason,queue_position)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,nullif(?,0))`,
		eventID, p.Agent, p.SessionID, p.Revision, p.NativeOnly, base, p.CurrentTitle,
		status, payload, p.OrcaID, p.OrcaTitle, p.OrcaOrigin, syncStatus, now, now, finalized,
		turnsHash(p.OriginalGoal, p.Turns), len(p.Turns), skips, p.OrcaNativeHandle, throttleSkip, strings.Join(hashes, ","), goalHash, reason, s.queuePosition)
	if err == nil && status == "queued" && p.orcaGeneration != "" {
		err = reserveOrcaChat(ctx, tx, p, eventID, s.protectionEpoch, now)
	}
	return err
}

var categories = []string{"🎬", "🧩", "🔎", "📝", "📅", "🎨", "⚙️", "💬"}

func acceptedTitleLength(preset int) int {
	if preset == shortTitleLength {
		return 20
	}
	return preset
}

func titleFailure(title string, limit int) failureReason {
	return titleLayoutFailure(title, limit, ' ')
}

// 模型必须在类别后用空格。只有本地重名编号可以在此处用带圈数字或字母。
func titleLayoutFailure(title string, limit int, gap rune) failureReason {
	if length := utf8.RuneCountInString(title); length > limit {
		return failureReason{Code: failureTooLong, Length: &length, Limit: &limit}
	}
	if strings.TrimSpace(title) != title || !validString(title, 256) {
		return failureReason{Code: failureTitleFormat}
	}
	for _, emoji := range categories {
		body, ok := strings.CutPrefix(title, emoji+string(gap))
		if !ok {
			continue
		}
		subject, goal, ok := strings.Cut(body, "｜")
		if !ok || subject == "" || goal == "" || strings.TrimSpace(subject) != subject ||
			strings.TrimSpace(goal) != goal || strings.Contains(goal, "｜") {
			return failureReason{Code: failureSeparator}
		}
		if strings.ContainsAny(title, "|:：@\\`") {
			return failureReason{Code: failureTitleFormat}
		}
		for _, r := range body {
			if unicode.Is(unicode.So, r) || r == '\uFE0F' || r == '\u200D' {
				return failureReason{Code: failureTitleFormat}
			}
		}
		return failureReason{}
	}
	return failureReason{Code: failureCategory}
}
