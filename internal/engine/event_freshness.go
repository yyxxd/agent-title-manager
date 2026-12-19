package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"time"
)

func (e *Engine) now() time.Time {
	if clock := e.clock.Load(); clock != nil {
		return (*clock)()
	}
	return time.Now()
}

// The adapter reads the version before checking its native snapshot. The
// engine compares it in the same transaction that changes the session.
type eventObservation struct {
	Version string `json:"version"`
	Scope   string `json:"scope"`
}

type accepted struct {
	Accepted        bool   `json:"accepted"`
	Status          string `json:"status,omitempty"`
	Reason          string `json:"reason,omitempty"`
	SyncStatus      string `json:"syncStatus,omitempty"`
	EventRevision   string `json:"-"`
	SessionRevision string `json:"-"`
}

func EventNeedsWriter(result any) bool {
	v, ok := result.(accepted)
	return ok && v.Status == InboxSkippedProtected && v.Reason == orcaWriterUnverified
}

func EventWasAccepted(result any) bool {
	value, ok := result.(accepted)
	return !ok || value.Accepted && value.Status == ""
}

func observationState(ctx context.Context, q queryer, agent, session string) (eventObservation, error) {
	var state eventObservation
	err := q.QueryRowContext(ctx, `SELECT version,scope FROM ingress_observations WHERE agent=? AND session_id=?`, agent, session).
		Scan(&state.Version, &state.Scope)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return state, err
}

func (e *Engine) eventEligibility(ctx context.Context, p sessionRequest) (titleEligibility, error) {
	return transact(ctx, e.db, func(tx *sql.Tx) (titleEligibility, error) {
		state, err := observationState(ctx, tx, p.Agent, p.SessionID)
		if err != nil || !validString(p.SourceScope, 128) || state.Scope != "" && state.Scope != p.SourceScope {
			// 同 ID 不代表同一账户，不提供其他账户的锁、代次、版本或已处理状态。
			return titleEligibility{ScopeUnverified: true}, err
		}
		eligibility, err := e.titleEligibility(ctx, tx, p)
		if err != nil {
			return eligibility, err
		}
		eligibility.ObservationVersion = &state.Version
		return eligibility, err
	})
}

func advanceObservation(ctx context.Context, tx *sql.Tx, agent, session, scope string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO ingress_observations(agent,session_id,version,scope) VALUES(?,?,?,?)
		ON CONFLICT(agent,session_id) DO UPDATE SET version=excluded.version,
		scope=CASE WHEN ingress_observations.scope='' THEN excluded.scope ELSE ingress_observations.scope END`,
		agent, session, rand.Text(), scope)
	return err
}
