package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
)

type claimRequest struct {
	Agent        string `json:"agent"`
	SessionID    string `json:"sessionId"`
	CurrentTitle string `json:"currentTitle"`
	Revision     string `json:"revision"`
}
type candidate struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	BaseTitle  string `json:"baseTitle"`
	Revision   string `json:"revision"`
	WriteToken string `json:"writeToken,omitempty"`
}
type claimResponse struct {
	Candidate *candidate        `json:"candidate"`
	Status    string            `json:"status,omitempty"`
	Canary    *CanaryWriteProof `json:"canary,omitempty"`
}
type ackRequest struct {
	Agent         string `json:"agent"`
	SessionID     string `json:"sessionId"`
	ID            string `json:"id"`
	ObservedTitle string `json:"observedTitle"`
}

type scopedClaimRequest struct {
	claimRequest
	SourceScope         string `json:"sourceScope"`
	ID                  string `json:"id"`
	WriteToken          string `json:"writeToken"`
	NativeWriteProtocol int    `json:"nativeWriteProtocol"`
}

func (e *Engine) claimScoped(ctx context.Context, p claimRequest, scope string) (claimResponse, error) {
	if !validKey(p.Agent, p.SessionID) || !validString(p.CurrentTitle, 2048) || !validString(p.Revision, 512) {
		return claimResponse{}, errors.New("会话键、版本或标题无效")
	}
	unlock, err := e.chatSends.lock(ctx, chatSendKey{agent: p.Agent, id: p.SessionID})
	if err != nil {
		return claimResponse{}, err
	}
	e.activeMu.Lock()
	defer e.activeMu.Unlock()
	manual, changed := false, false
	result, err := transact(ctx, e.db, func(tx *sql.Tx) (claimResponse, error) {
		source, err := observationState(ctx, tx, p.Agent, p.SessionID)
		if err != nil || source.Scope != "" && source.Scope != scope {
			return claimResponse{Status: "stale"}, err
		}
		s, err := loadSession(ctx, tx, p.Agent, p.SessionID)
		if errors.Is(err, sql.ErrNoRows) {
			return noCandidate(ctx, tx, p, scope)
		}
		if err != nil {
			return claimResponse{}, err
		}
		if s.protectionReason == decisionManual {
			return claimResponse{Status: "locked"}, nil
		}
		if scope != "" && source.Scope == "" {
			return claimResponse{Status: "stale"}, nil
		}
		revision := p.Revision
		if revision == "" {
			revision = s.revision
		}
		if revision != s.revision {
			if result, err := noCandidate(ctx, tx, p, scope); err != nil || result.Status != "none" {
				return result, err
			}
			return claimResponse{Status: "stale"}, nil
		}
		now := e.now()
		if e.canary == nil {
			if err := expireInitialClaims(ctx, tx, now.Add(-initialClaimWindow).UnixMilli(), now.UnixMilli()); err != nil {
				return claimResponse{}, err
			}
		}
		var c candidate
		var status string
		err = tx.QueryRowContext(ctx, `SELECT id,title,base,revision,status FROM events WHERE agent=? AND session_id=?
			AND revision=? AND native_only=0`, p.Agent, p.SessionID, revision).Scan(&c.ID, &c.Title, &c.BaseTitle, &c.Revision, &status)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return claimResponse{}, err
		}
		if errors.Is(err, sql.ErrNoRows) {
			status = "none"
		}
		switch status {
		case "applied", "failed", "interrupted", "stale", "disabled", "needs_review":
			return claimResponse{Status: status}, nil
		}
		if status == "claimed" {
			if waiting, err := nativeWriteInDoubt(ctx, tx, c.ID); err != nil || waiting {
				return claimResponse{Status: "readback_pending"}, err
			}
		}
		if s.title != p.CurrentTitle {
			status, err = e.observeChangedTitle(ctx, tx, p, s)
			manual = status == "stale"
			changed = manual
			return claimResponse{Status: status}, err
		}
		if status != "candidate" && status != "claimed" && !s.manual && s.title == "" {
			initial, active, err := initialClaim(ctx, tx, p.Agent, p.SessionID, revision)
			if err != nil {
				return claimResponse{}, err
			}
			if active != "" {
				c, status = initial, active
				c.Revision = revision
				if status == "claimed" {
					if waiting, err := nativeWriteInDoubt(ctx, tx, c.ID); err != nil || waiting {
						return claimResponse{Status: "readback_pending"}, err
					}
				}
			}
		}
		if status == "none" {
			return noCandidate(ctx, tx, p, scope)
		}
		if status != "candidate" && status != "claimed" {
			return claimResponse{Status: status}, nil
		}
		if s.manual || c.BaseTitle != p.CurrentTitle {
			return claimResponse{Status: "stale"}, nil
		}
		changed = status == "candidate"
		return e.issueClaim(ctx, tx, c, status)
	})
	unlock()
	if err == nil {
		if changed {
			e.notifyChange("title.claim")
		}
		if manual {
			e.cancelSuperseded(p.Agent, p.SessionID)
		}
		if result.Status == "kept" {
			signal(e.modelWake)
		}
	}
	return result, err
}

func initialClaim(ctx context.Context, tx *sql.Tx, agent, sessionID, revision string) (candidate, string, error) {
	var c candidate
	var status string
	err := tx.QueryRowContext(ctx, `SELECT id,title,base,revision,status FROM events
		WHERE agent=? AND session_id=? AND native_only=0 AND base=''
		  AND (agent<>'pi' OR revision=?)
		  AND status IN ('candidate','claimed','running')
		ORDER BY CASE WHEN status='running' THEN 1 ELSE 0 END, rowid LIMIT 1`, agent, sessionID, revision).
		Scan(&c.ID, &c.Title, &c.BaseTitle, &c.Revision, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return candidate{}, "", nil
	}
	return c, status, err
}

func (e *Engine) issueClaim(ctx context.Context, tx *sql.Tx, c candidate, status string) (claimResponse, error) {
	now := e.now().UnixMilli()
	conflict, err := titleConflict(ctx, tx, c.ID, c.Title)
	if err != nil {
		return claimResponse{}, err
	}
	if conflict {
		_, err = tx.ExecContext(ctx, `UPDATE events SET status='kept',title=base,updated=?,finalized=?,decision_reason=? WHERE id=?`,
			now, now, decisionCollision, c.ID)
		return claimResponse{Status: "kept"}, err
	}
	c.WriteToken, err = e.reserveNativeClaim(ctx, tx, c)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `UPDATE events SET status='stale',updated=? WHERE id=?`, now, c.ID)
		return claimResponse{Status: "stale"}, err
	}
	if err != nil {
		return claimResponse{}, err
	}
	if status != "claimed" {
		_, err = tx.ExecContext(ctx, `UPDATE events SET status='claimed',updated=? WHERE id=?`, now, c.ID)
	}
	return claimResponse{Candidate: &c, Status: "claimed"}, err
}

func (e *Engine) observeChangedTitle(ctx context.Context, tx *sql.Tx, p claimRequest, s session) (string, error) {
	var inFlight bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE agent=? AND session_id=?
		AND status='claimed' AND title=?)`, p.Agent, p.SessionID, p.CurrentTitle).Scan(&inFlight)
	if err != nil {
		return "", err
	}
	if inFlight {
		return "claimed", nil
	}
	s.manual = true
	if p.Agent == "antigravity" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,claim_state,error_code,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, "user:"+rand.Text(), p.Agent, p.SessionID, "native", "user_observed", OwnershipUser, Failed, decisionManual, e.now().UnixMilli(), e.now().UnixMilli()); err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET manual=1,title=?,protection_reason=? WHERE agent=? AND session_id=?`,
		p.CurrentTitle, decisionProtected, p.Agent, p.SessionID); err != nil {
		return "", err
	}
	if err := advanceObservation(ctx, tx, p.Agent, p.SessionID, ""); err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `UPDATE events SET status='stale',payload=NULL,updated=?,decision_reason=?
		WHERE agent=? AND session_id=? AND status IN ('queued','running','candidate','claimed')`,
		e.now().UnixMilli(), s.protection(), p.Agent, p.SessionID)
	return "stale", err
}

type scopedAckRequest struct {
	ackRequest
	SourceScope string `json:"sourceScope"`
	WriteToken  string `json:"writeToken"`
}

// 已保护的 ACP 投递不会生成原生候选。只终止同账户、同回合的等待，保留仍在处理的请求。
func noCandidate(ctx context.Context, tx *sql.Tx, p claimRequest, scope string) (claimResponse, error) {
	result := claimResponse{Status: "none"}
	if p.Agent != "antigravity" || scope == "" || p.Revision == "" {
		return result, nil
	}
	var status, reason string
	err := tx.QueryRowContext(ctx, `SELECT ix.status,ix.error_code FROM event_inbox ix
 WHERE ix.agent=? AND ix.session_id=? AND `+registryInboxScope+`=?
 AND CASE WHEN json_valid(ix.payload_json) THEN
 json_extract(ix.payload_json,'$.revision')=? AND coalesce(json_extract(ix.payload_json,'$.nativeTitleOnly'),0)=0
 AND json_extract(ix.payload_json,'$.orcaSessionId')<>'' END
 ORDER BY ix.created_at DESC,ix.id DESC LIMIT 1`, p.Agent, p.SessionID, scope, p.Revision).Scan(&status, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	if status == InboxSkippedProtected && reason == orcaWriterUnverified {
		result.Status = "evidence_pending"
	} else if status == InboxSkippedProtected {
		result.Status = "locked"
	} else if status == InboxTerminalFailed {
		result.Status = "failed"
	}
	return result, err
}
