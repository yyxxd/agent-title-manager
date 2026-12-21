package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"time"
)

// Gate background attempts while the observation is still current. A lease
// survives process exit, and a different revision gets its own attempt.
func (e *Engine) StartRegistryRecovery(ctx context.Context, source SessionSource, claimed *SessionSighting) (bool, error) {
	item := *claimed
	batch, _ := ctx.Value(recoveryPageKey{}).(*recoveryPage)
	if batch != nil && item.SessionID != batch.selected[0] && item.SessionID != batch.selected[1] {
		return false, nil
	}
	if !source.valid() || !validSighting(item) || item.Historical || !item.Verified || item.State != "ready" || item.Revision == "" {
		return false, nil
	}
	now := e.now().UnixMilli()
	phase, changed, err := e.refreshRegistryRecovery(ctx, source, item)
	if err != nil {
		return false, err
	}
	if changed {
		e.notifyChange("records.recovery")
	}
	switch phase {
	case "queued", "delivery_retry", "naming_pending", "native_readback_pending", "orca_readback_pending",
		"completed", "kept", "protected", "delivery_failed", "naming_failed", "orca_failed", "binding_changed":
		return false, nil
	case "awaiting_native_host":
		if source.Agent == "pi" || source.Agent == "claude" {
			return false, nil
		}
	}
	// Rotate unsubmitted reader credentials on reclaim. Once linked, the token
	// identifies durable delivery and must survive inbox retries.
	var attempt int
	var token string
	err = e.db.QueryRowContext(ctx, `INSERT INTO session_recovery_attempts(source_id,session_id,revision,due,done,attempts,token,generation,native_id,native_scope,phase)
		SELECT ?,?,?,?,0,1,?,generation,?,?,'reading' FROM session_registry WHERE source_id=? AND source_session=?
			AND historical=0 AND verified=1 AND revision=? AND state='ready'
            AND EXISTS(SELECT 1 FROM session_sources src WHERE src.source_id=session_registry.source_id AND src.disabled=0)
            AND EXISTS(SELECT 1 FROM session_registration_bindings b WHERE b.registry_id=session_registry.id
               AND b.generation=session_registry.generation AND b.ended_at IS NULL AND b.native_id=? AND b.scope=?)
		ON CONFLICT(source_id,session_id) DO UPDATE SET revision=excluded.revision,due=excluded.due,done=0,
			token=CASE WHEN revision<>excluded.revision OR generation<>excluded.generation OR inbox_key='' OR token='' THEN excluded.token ELSE token END,
			inbox_key=CASE WHEN revision<>excluded.revision OR generation<>excluded.generation THEN '' ELSE inbox_key END,
			phase=CASE WHEN revision<>excluded.revision OR generation<>excluded.generation OR inbox_key='' THEN 'reading' ELSE phase END,
			attempts=CASE WHEN revision<>excluded.revision OR generation<>excluded.generation THEN 1 ELSE attempts+1 END,
			generation=excluded.generation,native_id=excluded.native_id,native_scope=excluded.native_scope
		WHERE (revision<>excluded.revision OR generation<>excluded.generation OR (done=0 AND due<=?))
		RETURNING attempts,token`, source.id(), item.SessionID, item.Revision, now+time.Minute.Milliseconds(), rand.Text(),
		item.NativeID, item.NativeScope, source.id(),
		item.SessionID, item.Revision, item.NativeID, item.NativeScope, now).Scan(&attempt, &token)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err == nil {
		claimed.recoveryAttempt, claimed.recoveryToken = attempt, token
		if batch != nil {
			batch.progressed = true
		}
	}
	return err == nil, err
}

func (e *Engine) FinishRegistryRecovery(ctx context.Context, source SessionSource, item SessionSighting, done bool) error {
	_, err := e.db.ExecContext(ctx, `UPDATE session_recovery_attempts SET done=CASE WHEN inbox_key='' THEN ? ELSE 0 END,
		phase=CASE WHEN inbox_key<>'' THEN phase WHEN ? THEN 'kept' ELSE 'content_pending' END,
		due=?+1000*(1 << min(attempts,8))
		WHERE source_id=? AND session_id=? AND revision=? AND native_id=? AND native_scope=? AND token=? AND attempts=? AND `+currentRecoveryLease,
		done, done, e.now().UnixMilli(), source.id(), item.SessionID, item.Revision, item.NativeID, item.NativeScope, item.recoveryToken, item.recoveryAttempt)
	return err
}

const currentRecoveryLease = `EXISTS(SELECT 1 FROM session_registry r JOIN session_sources src USING(source_id)
 WHERE r.source_id=session_recovery_attempts.source_id AND r.source_session=session_recovery_attempts.session_id
 AND r.revision=session_recovery_attempts.revision AND r.generation=session_recovery_attempts.generation
 AND r.verified=1 AND r.historical=0 AND r.state='ready' AND src.disabled=0)`

// A finished page may have a durable content retry due before the next
// sweep. Ignore already overdue rows here: the page has a fixed work budget.
func (e *Engine) RegistryRecoveryWait(ctx context.Context, source SessionSource, sweep time.Duration) time.Duration {
	now := e.now().UnixMilli()
	var due sql.NullInt64
	err := e.reader().QueryRowContext(ctx, `SELECT min(due) FROM session_recovery_attempts
        WHERE source_id=? AND inbox_key='' AND phase IN ('reading','content_pending')
        AND done=0 AND due>? AND due<? AND `+currentRecoveryLease, source.id(), now, now+sweep.Milliseconds()).Scan(&due)
	if err != nil || !due.Valid {
		return sweep
	}
	return time.Duration(due.Int64-now) * time.Millisecond
}

func (e *Engine) RegistryRecoveryToken(ctx context.Context, source SessionSource, item SessionSighting) (string, error) {
	var token string
	err := e.reader().QueryRowContext(ctx, `SELECT token FROM session_recovery_attempts WHERE source_id=? AND session_id=? AND revision=? AND native_id=? AND native_scope=? AND token=? AND attempts=? AND `+currentRecoveryLease,
		source.id(), item.SessionID, item.Revision, item.NativeID, item.NativeScope, item.recoveryToken, item.recoveryAttempt).Scan(&token)
	return token, err
}

func (e *Engine) ReportRegistryRecoveryFormat(ctx context.Context, source SessionSource, item SessionSighting) error {
	_, err := e.db.ExecContext(ctx, `UPDATE session_recovery_attempts SET phase='format_error',done=1
		WHERE source_id=? AND session_id=? AND revision=? AND inbox_key='' AND native_id=? AND native_scope=? AND token=? AND attempts=? AND `+currentRecoveryLease, source.id(), item.SessionID, item.Revision, item.NativeID, item.NativeScope, item.recoveryToken, item.recoveryAttempt)
	if err == nil {
		e.notifyChange("records.recovery")
	}
	return err
}

func (e *Engine) RegistryBinding(ctx context.Context, source SessionSource, id string) (native, scope string, generation int64, err error) {
	err = e.reader().QueryRowContext(ctx, `SELECT b.native_id,b.scope,b.generation FROM session_registry r
		JOIN session_registration_bindings b ON b.registry_id=r.id AND b.generation=r.generation AND b.ended_at IS NULL
		WHERE r.source_id=? AND r.source_session=?`, source.id(), id).Scan(&native, &scope, &generation)
	return
}

// Recheck a registered Orca destination in the same transaction as each
// write permit. Older events without registration retain their original gate.
const currentRegistryDestination = `NOT EXISTS(
	SELECT 1 FROM session_registry rr
	JOIN session_registration_bindings bb ON bb.registry_id=rr.id AND bb.generation=rr.generation
	WHERE rr.agent=s.agent AND rr.entry IN ('orca','bot') AND rr.source_session=replace(e.orca_id,'orca_session_id:','')
	AND (bb.native_id<>s.session_id OR bb.scope<>coalesce(source.scope,'') OR
		rr.state IN ('identity_unverified','format_error') OR EXISTS(
			SELECT 1 ` + bindingProtection + ` AND old.registry_id=rr.id))
)`
