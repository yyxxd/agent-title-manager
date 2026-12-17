package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
)

type usage struct {
	Input  *int64 `json:"input_tokens"`
	Output *int64 `json:"output_tokens"`
	Cached *int64 `json:"cached_input_tokens"`
}

type modelResult struct {
	attemptEffort
	decision    decision
	usage       usage
	actualTier  string
	actualModel string
	status      string
	message     string
	confirmed   bool
	failure     failureCode
}

type decision struct {
	Action string `json:"action"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

type modelJob struct {
	id, agent, sessionID, base string
	payload                    []byte
	settings                   Settings
	secret                     []byte
}

type attemptRequest struct {
	eventID  *string
	agent    string
	provider string
	settings Settings
	secret   []byte
	payload  []byte
	feedback *titleRetry
}

// Pi revisions identify a leaf without proving ancestry. The host must not
// receive a first-title candidate generated for a different leaf.
const currentModel = `s.title=e.base AND s.manual=0 AND (s.revision=e.revision OR (e.base='' AND e.agent<>'pi'))`

const (
	modelWorkers       = 2
	initialClaimWindow = 8 * time.Minute
)

type modelSession struct{ agent, id string }

type activeModel struct {
	job    *modelJob
	cancel context.CancelFunc
}

func expireInitialClaims(ctx context.Context, tx *sql.Tx, cutoff, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE events SET status='stale',updated=?,decision_reason=?
		WHERE base='' AND native_only=0 AND status IN ('candidate','claimed') AND updated<=?
		AND NOT EXISTS(SELECT 1 FROM title_operations WHERE op_id='event:'||events.id AND source_scope<>''
			AND (write_started=1 OR attempts>0) AND readback_confirmed=0)`,
		now, "initial_claim_expired", cutoff)
	return err
}

func (e *Engine) nextModel() (*modelJob, error) {
	ctx := e.ctx
	var active [modelWorkers]any
	i := 0
	for _, attempt := range e.activeModels {
		active[i] = attempt.job.id
		i++
	}
	return transact(ctx, e.db, func(tx *sql.Tx) (*modelJob, error) {
		var job modelJob
		now := e.now()
		canaryID := ""
		if c := e.canary; c != nil {
			if c.model == nil || !c.live() {
				return nil, nil
			}
			if ok, err := c.binding(ctx, tx); !ok || err != nil {
				return nil, err
			}
			canaryID = c.eventID
		} else if err := expireInitialClaims(ctx, tx, now.Add(-initialClaimWindow).UnixMilli(), now.UnixMilli()); err != nil {
			return nil, err
		}
		err := tx.QueryRowContext(ctx, `SELECT q.id,q.agent,q.session_id,q.base,q.payload FROM events q
			WHERE q.status='queued' AND q.review_only=0 AND (?='' OR q.id=?) AND NOT EXISTS(SELECT 1 FROM events first
				WHERE first.agent=q.agent AND first.session_id=q.session_id AND first.native_only=0
				  AND (first.id IN (?,?) OR first.base='' AND first.status IN ('candidate','claimed')))
			ORDER BY coalesce(q.queue_position,q.rowid),q.rowid LIMIT 1`, canaryID, canaryID, active[0], active[1]).
			Scan(&job.id, &job.agent, &job.sessionID, &job.base, &job.payload)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		job.settings, job.secret, err = loadSettings(ctx, tx)
		if err != nil {
			return nil, err
		}
		if c := e.canary; c != nil {
			if job.settings.Provider != c.model.Provider || job.settings.APIBaseURL != c.model.APIBaseURL {
				clear(job.secret)
				return nil, ErrCanaryWriteBlocked
			}
			job.settings.APIEffort = ""
			job.settings.FallbackEnabled = false
		}
		_, err = tx.ExecContext(ctx, `UPDATE events SET status='running',payload=NULL,updated=? WHERE id=?`, e.now().UnixMilli(), job.id)
		return &job, err
	})
}

func (e *Engine) processModel() (bool, error) {
	e.activeMu.Lock()
	job, err := e.nextModel()
	if err != nil || job == nil {
		e.activeMu.Unlock()
		return false, err
	}
	ctx, cancel := context.WithCancel(e.ctx)
	key := modelSession{job.agent, job.sessionID}
	e.activeModels[key] = &activeModel{job, cancel}
	e.activeMu.Unlock()
	signal(e.modelWake)
	defer func() {
		cancel()
		e.activeMu.Lock()
		delete(e.activeModels, key)
		e.activeMu.Unlock()
		signal(e.modelWake)
	}()
	result, err := e.runModelJob(ctx, job)
	if ctx.Err() != nil && e.ctx.Err() == nil {
		result.status = "stale"
		return true, errors.Join(err, e.finishModel(job, result))
	}
	if err != nil {
		return true, errors.Join(err, e.finishModel(job, modelResult{status: "failed"}))
	}
	return true, e.finishModel(job, result)
}

// 调用方持有 activeMu，事务提交与新任务登记之间才能准确取消旧请求。
func (e *Engine) cancelSuperseded(agent, sessionID string) {
	if active := e.activeModels[modelSession{agent, sessionID}]; active != nil {
		active.cancel()
	}
}

func (e *Engine) runModelJob(ctx context.Context, job *modelJob) (modelResult, error) {
	req := attemptRequest{eventID: &job.id, agent: job.agent, provider: job.settings.Provider,
		settings: job.settings, secret: job.secret, payload: job.payload}
	result, err := e.invoke(ctx, req)
	if err != nil || ctx.Err() != nil {
		return result, err
	}
	if req.provider == "codex" && req.settings.FallbackEnabled && result.confirmed && apiReady(req.settings) {
		if current, err := runningModelCurrent(ctx, e.db, job.id); err != nil || !current {
			return result, err
		}
		req.provider = "api"
		result, err = e.invoke(ctx, req)
		if err != nil || ctx.Err() != nil {
			return result, err
		}
	}
	if req.feedback = correctionFeedback(result, job.base, job.settings.MaxTitleLength); req.feedback != nil {
		if current, err := runningModelCurrent(ctx, e.db, job.id); err != nil || !current {
			return result, err
		}
		return e.invoke(ctx, req)
	}
	return result, nil
}

func runningModelCurrent(ctx context.Context, q queryer, id string) (bool, error) {
	var current bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events e JOIN sessions s USING(agent,session_id)
		WHERE e.id=? AND e.status='running' AND `+currentModel+`)`, id).Scan(&current)
	return current, err
}

func apiReady(s Settings) bool { return s.APIBaseURL != "" && s.APIModel != "" }

func (e *Engine) finishModel(job *modelJob, r modelResult) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	now := e.now().UnixMilli()
	_, err := transact(ctx, e.db, func(tx *sql.Tx) (bool, error) {
		var base string
		var current bool
		// 普通 AGY 续聊的命名基准是侧栏标题，e.base 仍用于核对未改动的原生端。
		err := tx.QueryRowContext(ctx, `SELECT CASE WHEN e.agent='antigravity' AND e.orca_origin='manual'
			AND e.orca_base IS NOT NULL AND EXISTS(SELECT 1 FROM title_operations w
				WHERE w.op_id='orca:'||e.id AND w.policy_id='orca_chat_only')
			THEN e.orca_base ELSE e.base END,`+currentModel+`
			FROM events e JOIN sessions s ON e.agent=s.agent AND e.session_id=s.session_id WHERE e.id=?`, job.id).
			Scan(&base, &current)
		if err != nil {
			return false, err
		}
		title, status, finalized, reason := modelOutcome(base, current, r, job.settings.MaxTitleLength, now)
		decisionReason := ""
		if status == "kept" {
			decisionReason = keptDecision(base, r)
		}
		if status == "candidate" {
			conflict, err := titleConflict(ctx, tx, job.id, title)
			if err != nil {
				return false, err
			}
			if conflict {
				alt, err := distinguishChatTitle(ctx, tx, job.id, title, job.settings.MaxTitleLength)
				if err != nil {
					return false, err
				}
				if alt != "" {
					title = alt
				} else {
					title, status, finalized = base, "kept", &now
					decisionReason = decisionCollision
				}
			}
		}
		syncStatus := ""
		if status == "candidate" {
			orca, ready, err := prepareOrcaChatCandidate(ctx, tx, job.id, title, now)
			if err != nil {
				return false, err
			}
			if ready {
				status, syncStatus = "orca_candidate", "pending"
			} else if orca {
				title, status, syncStatus = base, "stale", "stale"
			}
		}
		if syncStatus == "" {
			if _, err := tx.ExecContext(ctx, `UPDATE title_operations SET claim_state='invalidated'
				WHERE op_id=? AND policy_id IN `+orcaChatPolicies+` AND write_started=0`, "orca:"+job.id); err != nil {
				return false, err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE events SET status=?,title=?,updated=?,finalized=?,sync_status=coalesce(nullif(?,''),sync_status),
			failure_code=?,failure_length=?,failure_limit=?,decision_reason=? WHERE id=? AND status='running'`,
			status, title, now, finalized, syncStatus, reason.Code, reason.Length, reason.Limit, decisionReason, job.id)
		return true, err
	})
	if err == nil {
		signal(e.syncWake)
		e.notifyChange("model.finished")
	}
	return err
}

func modelOutcome(base string, current bool, r modelResult, maxLength int, now int64) (string, string, *int64, failureReason) {
	switch {
	case !current || r.status == "stale":
		return base, "stale", nil, failureReason{}
	case r.status == "disabled":
		return base, "disabled", nil, failureReason{}
	case r.status == "interrupted":
		return base, "interrupted", nil, failureReason{Code: r.failure}
	case r.status != "completed":
		if r.failure == "" {
			r.failure = failureGeneric
		}
		return base, "failed", nil, failureReason{Code: r.failure}
	case r.decision.Action == "keep" || r.decision.Title == base:
		return base, "kept", &now, failureReason{}
	}
	if reason := titleFailure(r.decision.Title, acceptedTitleLength(maxLength)); reason.Code != "" {
		return base, "failed", nil, reason
	}
	return r.decision.Title, "candidate", nil, failureReason{}
}

func (e *Engine) invoke(parent context.Context, req attemptRequest) (modelResult, error) {
	ctx, cancel := context.WithTimeout(parent, 100*time.Second)
	defer cancel()
	var id int64
	var startErr error
	if ctx.Err() != nil {
		return modelResult{status: "interrupted", failure: contextFailure(ctx.Err())}, nil
	}
	if !e.attemptEnabled(ctx, req) {
		return modelResult{status: "disabled"}, nil
	}
	r := e.generate(ctx, req, func() error {
		if !e.attemptEnabled(ctx, req) {
			startErr = errDisabled
			return startErr
		}
		id, startErr = e.startAttempt(ctx, req)
		return startErr
	})
	if errors.Is(startErr, errStale) {
		return modelResult{status: "stale"}, nil
	}
	if errors.Is(startErr, errDisabled) {
		return modelResult{status: "disabled"}, nil
	}
	if errors.Is(startErr, context.Canceled) || errors.Is(startErr, context.DeadlineExceeded) {
		return modelResult{status: "interrupted", failure: contextFailure(startErr)}, nil
	}
	if startErr != nil {
		return modelResult{}, startErr
	}
	if id == 0 {
		return r, nil
	}
	finishCtx, finishCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer finishCancel()
	_, err := e.db.ExecContext(finishCtx, `UPDATE attempts SET status=?,actual_tier=?,actual_model=?,input_tokens=?,output_tokens=?,cached_tokens=?,actual_effort=COALESCE(?,actual_effort),effort_source=COALESCE(?,effort_source) WHERE id=?`,
		r.status, r.actualTier, r.actualModel, r.usage.Input, r.usage.Output, r.usage.Cached, r.ActualEffort, r.EffortSource, id)
	return r, err
}

func (e *Engine) attemptEnabled(ctx context.Context, req attemptRequest) bool {
	if c := e.canary; c != nil {
		if c.model == nil || !c.live() || req.eventID == nil || *req.eventID != c.eventID ||
			req.provider != c.model.Provider || req.settings.APIBaseURL != c.model.APIBaseURL {
			return false
		}
		ok, err := c.binding(ctx, e.db)
		return ok && err == nil
	}
	return req.eventID == nil || e.isEnabled == nil || e.isEnabled(ctx, req.agent)
}

func (e *Engine) startAttempt(ctx context.Context, req attemptRequest) (int64, error) {
	id, err := transact(ctx, e.db, func(tx *sql.Tx) (int64, error) {
		if req.eventID != nil {
			current, err := runningModelCurrent(ctx, tx, *req.eventID)
			if err != nil {
				return 0, err
			}
			if !current {
				return 0, errStale
			}
		}
		model, source, tier := providerInfo(req.provider, req.settings)
		effort := initialEffort(req.provider, req.settings)
		result, err := tx.ExecContext(ctx, `INSERT INTO attempts(event_id,agent,provider,model,source,requested_tier,status,started,requested_effort,actual_effort,effort_source)
			VALUES(?,?,?,?,?,?,'running',?,?,?,?)`, req.eventID, req.agent, req.provider, model, source, tier, e.now().UnixMilli(), requestedEffort(req.provider, req.settings), effort.ActualEffort, effort.EffortSource)
		if err != nil {
			return 0, err
		}
		return result.LastInsertId()
	})
	if err == nil && req.eventID != nil {
		e.notifyChange("model.started")
	}
	return id, err
}

func providerInfo(provider string, s Settings) (model, source, tier string) {
	if provider == "claude" {
		return s.ClaudeModel, "claude_subscription", "default"
	}
	if provider == "api" {
		source := "openai_compatible"
		switch s.APIProtocol {
		case protocolAnthropic:
			source = "anthropic_compatible"
		case protocolGemini:
			source = "gemini_compatible"
		}
		return s.APIModel, source, "default"
	}
	tier = "default"
	if s.Fast {
		tier = "priority"
	}
	return s.CodexModel, "codex_subscription", tier
}

func readDecision(data []byte) (decision, error) {
	var d decision
	text := strings.TrimSpace(string(data))
	text = regexp.MustCompile(`(?s)<think>.*?</think>`).ReplaceAllString(text, "")
	text = regexp.MustCompile("(?is)^\\s*```(?:json)?\\s*|\\s*```\\s*$").ReplaceAllString(text, "")
	err := json.Unmarshal([]byte(strings.TrimSpace(text)), &d)
	if err != nil {
		for start := 0; start < len(text); {
			pos := strings.IndexByte(text[start:], '{')
			if pos < 0 {
				break
			}
			start += pos
			decoder := json.NewDecoder(strings.NewReader(text[start:]))
			if scanErr := decoder.Decode(&d); scanErr == nil && (d.Action == "keep" || d.Action == "rename") {
				err = nil
				break
			}
			start++
		}
	}
	if err != nil || (d.Action != "keep" && d.Action != "rename") || (d.Action == "rename" && d.Title == "") {
		return decision{}, errors.New("命名服务返回的决策格式无效")
	}
	return d, nil
}

func response(data []byte, u usage, tier string) modelResult {
	d, err := readDecision(data)
	r := modelResult{decision: d, usage: u, actualTier: knownTier(tier), status: "completed"}
	if err != nil {
		r.status = "invalid_response"
		r.message = err.Error()
		r.failure = failureResponse
	}
	return r
}

func knownTier(tier string) string {
	switch tier {
	case "default", "priority", "flex", "scale":
		return tier
	default:
		return ""
	}
}

func cleanTokens(count *int64) *int64 {
	if count == nil || *count < 0 || *count > 1_000_000_000 {
		return nil
	}
	return count
}

func (u usage) clean() usage {
	u.Input = cleanTokens(u.Input)
	u.Output = cleanTokens(u.Output)
	u.Cached = cleanTokens(u.Cached)
	if u.Input != nil && u.Cached != nil && *u.Cached > *u.Input {
		u.Cached = nil
	}
	return u
}
