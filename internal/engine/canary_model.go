package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/yyxxd/agent-title-manager/internal/platform"
)

// CanaryModel explicitly selects the approved settings already in the copy.
type CanaryModel struct {
	Provider, APIBaseURL string
}

func ValidCanaryAutomationTarget(t CanaryTarget, model CanaryModel) bool {
	if t.Title != "" || !filepath.IsAbs(t.ProjectDir) || model.Provider != "api" || model.APIBaseURL == "" {
		return false
	}
	validation := t
	validation.Title = "canary validation"
	if t.BeforeTitle == validation.Title || t.OrcaBeforeTitle == validation.Title {
		validation.Title += " only"
	}
	return ValidCanaryTarget(validation)
}

// StartCanaryModel installs the model fence before ingress begins.
func (e *Engine) StartCanaryModel(model CanaryModel) error {
	c := e.canary
	if c == nil || c.model != nil || c.readNative == nil || !c.live() || !ValidCanaryAutomationTarget(c.target, model) ||
		c.target.OrcaID != "" && e.syncer == nil && c.orca == nil {
		return ErrCanaryWriteBlocked
	}
	settings, secret, err := loadSettings(e.ctx, e.db)
	clear(secret)
	if err != nil {
		return err
	}
	if settings.Provider != model.Provider || settings.APIBaseURL != model.APIBaseURL || !apiReady(settings) {
		return ErrCanaryWriteBlocked
	}
	e.activeModels = make(map[modelSession]*activeModel)
	e.modelWake = make(chan struct{}, 1)
	e.generate = e.runProvider
	c.model = &model
	e.wg.Add(1)
	go e.worker(e.modelWake, e.processModel)
	if c.orca != nil {
		e.wg.Go(e.runCanaryOrca)
	}
	return nil
}

// RevokeCanary blocks new work and cancels this run's in-flight provider work.
func (e *Engine) RevokeCanary() {
	if e.canary != nil {
		e.canary.revoked.Store(true)
		e.cancel()
	}
}

func (c *canaryRun) inboxKey() string { return c.eventID + ":submit" }

func (c *canaryRun) matchesSubmission(p submission) bool {
	return c.model != nil && p.Observation != nil && p.ProtectionEpoch != nil && c.match(p.Agent, p.SessionID, p.Observation.Scope) &&
		!p.NativeOnly && !p.ReviewOnly && p.Revision == c.target.Revision &&
		p.TitleOrigin != "manual" && (p.CurrentTitle == "" || p.TitleOrigin == "auto") &&
		p.CurrentTitle == c.target.BeforeTitle && filepath.IsAbs(p.Project) && platform.SamePath(c.target.ProjectDir, p.Project)
}

func (c *canaryRun) checkEnqueue(ctx context.Context, tx *sql.Tx, agent, session string, body []byte) error {
	var p submission
	if json.Unmarshal(body, &p) != nil || !c.matchesSubmission(p) || agent != p.Agent || session != p.SessionID {
		return ErrCanaryWriteBlocked
	}
	if ok, err := c.binding(ctx, tx); !ok || err != nil {
		return errors.Join(ErrCanaryWriteBlocked, err)
	}
	var untouched bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM event_inbox WHERE idempotency_key=?1)
		OR NOT EXISTS(SELECT 1 FROM sessions WHERE agent=?2 AND session_id=?3
		  UNION ALL SELECT 1 FROM events WHERE agent=?2 AND session_id=?3
		  UNION ALL SELECT 1 FROM event_inbox WHERE agent=?2 AND session_id=?3
		  UNION ALL SELECT 1 FROM title_operations WHERE agent=?2 AND session_id=?3
		  UNION ALL SELECT 1 FROM ingress_observations WHERE agent=?2 AND session_id=?3)`,
		c.inboxKey(), agent, session).Scan(&untouched)
	if !untouched || err != nil {
		return errors.Join(ErrCanaryWriteBlocked, err)
	}
	return nil
}

func (c *canaryRun) checkSubmit(ctx context.Context, tx *sql.Tx, key string, p submission) error {
	if !c.matchesSubmission(p) || key != c.inboxKey() || p.OrcaID != c.target.OrcaID ||
		p.OrcaID != "" && (p.OrcaTitle == nil || *p.OrcaTitle != c.target.OrcaBeforeTitle || p.OrcaOrigin != "auto") {
		return ErrCanaryWriteBlocked
	}
	ok, err := c.binding(ctx, tx)
	if !ok || err != nil {
		return errors.Join(ErrCanaryWriteBlocked, err)
	}
	return nil
}

func (c *canaryRun) modelClaimStatus(ctx context.Context, db *sql.DB, p scopedClaimRequest) (string, error) {
	authorize := p.WriteToken != ""
	if authorize && p.ID != c.eventID || !authorize && p.ID != "" {
		return "disabled", nil
	}
	ok, err := c.binding(ctx, db)
	if !ok || err != nil {
		return "disabled", err
	}
	var status string
	err = db.QueryRowContext(ctx, `SELECT status FROM events WHERE id=? AND archived_revision=''
		AND (?=base OR ?=title)`, c.eventID, p.CurrentTitle, p.CurrentTitle).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) && !authorize && p.CurrentTitle == c.target.BeforeTitle {
		var pending bool
		err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM event_inbox WHERE idempotency_key=?
			AND status IN ('received','queued','processing'))`, c.inboxKey()).Scan(&pending)
		if pending && err == nil && c.live() {
			return "pending", nil
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil || !c.live() {
		return "disabled", err
	}
	switch status {
	case "candidate", "claimed":
		return "", nil
	case "received", "queued", "running":
		if !authorize {
			return "pending", nil
		}
	case "applied", "failed", "kept", "stale", "interrupted", "needs_review":
		if !authorize {
			return status, nil
		}
	}
	return "disabled", nil
}
