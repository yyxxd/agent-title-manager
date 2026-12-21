package engine

import (
	"context"
	"database/sql"
	"time"
)

// The desktop owns the timer. Take its next deadline in the same transaction
// as the claim so no second query or independent polling worker is needed.
type inboxScheduleKey struct{}

func WithInboxSchedule(ctx context.Context, wait *time.Duration) context.Context {
	return context.WithValue(ctx, inboxScheduleKey{}, wait)
}

func inboxSchedule(ctx context.Context, tx *sql.Tx, now int64, key string) error {
	wait, ok := ctx.Value(inboxScheduleKey{}).(*time.Duration)
	if !ok {
		return nil
	}
	var due sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT min(coalesce(next_retry_at,0)) FROM event_inbox
  WHERE (status IN ('received','queued','retryable_failed') OR (status='skipped_protected' AND next_retry_at IS NOT NULL))
  AND (idempotency_key=? OR (?='' AND idempotency_key NOT GLOB 'canary-*'))`, key, key).Scan(&due)
	if err != nil {
		return err
	}
	*wait = 30 * time.Second
	if due.Valid && due.Int64 < now+wait.Milliseconds() {
		*wait = time.Duration(max(int64(0), due.Int64-now)) * time.Millisecond
	}
	return nil
}

// Only a scoped, first-turn Hook may ask the desktop to look for a writer.
// The row stays protected while probing. Only recheckChatAdmission can admit it.
const pendingHook = `status='skipped_protected' AND error_code='conditional_write_unavailable'
 AND agent IN ('codex','claude') AND id>(SELECT last_inbox_id FROM ingress_cutover WHERE id=1)
 AND idempotency_key NOT GLOB 'canary-*' AND CASE WHEN json_valid(payload_json) THEN
 coalesce(json_extract(payload_json,'$.nativeHandle'),session_id)=session_id AND json_extract(payload_json,'$.hostSessionHint')<>''
 AND json_extract(payload_json,'$.sourceScope')=json_extract(payload_json,'$.observation.scope')
 AND json_extract(payload_json,'$.sourceScope')<>'' AND json_extract(payload_json,'$.observation.version')=''
 AND json_extract(payload_json,'$.protectionEpoch')=0 AND coalesce(json_extract(payload_json,'$.nativeTitleOnly'),0)=0
 AND coalesce(json_extract(payload_json,'$.titleOrigin'),'')<>'manual'
 AND coalesce(json_extract(payload_json,'$.orcaTitleOrigin'),'')<>'manual'
 AND coalesce(json_extract(payload_json,'$.sessionKind'),'')<>'bot' END
 AND NOT EXISTS(SELECT 1 FROM session_registry r
    JOIN session_sources src USING(source_id)
    LEFT JOIN session_registration_bindings link ON link.registry_id=r.id AND link.generation=r.generation AND link.ended_at IS NULL
    WHERE r.agent=event_inbox.agent AND r.entry='orca'
    AND r.source_session=CASE WHEN json_valid(event_inbox.payload_json) THEN replace(json_extract(event_inbox.payload_json,'$.hostSessionHint'),'orca_session_id:','') END
    AND (r.historical=1 OR r.generation>1 OR src.disabled=1 OR r.manual_title<>'' OR r.state IN ('protected','cancelled','failed','format_error')
        OR link.native_id<>event_inbox.session_id OR link.scope<>json_extract(event_inbox.payload_json,'$.observation.scope')))
 AND NOT EXISTS(SELECT 1 FROM sessions s WHERE s.agent=event_inbox.agent AND s.session_id=event_inbox.session_id)
 AND NOT EXISTS(SELECT 1 FROM events ev WHERE ev.agent=event_inbox.agent AND ev.session_id=event_inbox.session_id)
 AND NOT EXISTS(SELECT 1 FROM title_operations op WHERE op.agent=event_inbox.agent AND op.session_id=event_inbox.session_id)`

// A verified live snapshot may arrive after the hook. Consume each host
// revision once, even if multiple observers report it. A prior reader's
// done flag is not a model decision when it never submitted any event.
func wakeVerifiedChat(ctx context.Context, tx *sql.Tx, source SessionSource, p SessionSighting, now int64) (bool, error) {
	if source.Agent != "codex" && source.Agent != "claude" {
		return false, nil
	}
	stamp := DigestTitle(source.id() + "\x00" + p.SessionID + "\x00" + p.Revision)
	result, err := tx.ExecContext(ctx, `UPDATE event_inbox SET next_retry_at=?,observed_version=?
    WHERE agent=? AND session_id=? AND observed_version<>? AND `+pendingHook+`
    AND json_extract(payload_json,'$.observation.scope')=?
    AND replace(json_extract(payload_json,'$.hostSessionHint'),'orca_session_id:','')=?`,
		now, stamp, source.Agent, p.NativeID, stamp, p.NativeScope, p.SessionID)
	if err != nil {
		return false, err
	}
	woke, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	result, err = tx.ExecContext(ctx, `UPDATE session_recovery_attempts SET done=0,phase='content_pending',due=?
    WHERE source_id=? AND session_id=? AND revision=? AND generation=1 AND native_id=? AND native_scope=?
    AND phase='kept' AND done=1 AND inbox_key='' AND `+currentRecoveryLease+`
    AND (attempts=1 OR due<=?-300000)
    AND NOT EXISTS(SELECT 1 FROM sessions WHERE agent=? AND session_id=?)
    AND NOT EXISTS(SELECT 1 FROM events WHERE agent=? AND session_id=?)
    AND NOT EXISTS(SELECT 1 FROM title_operations WHERE agent=? AND session_id=?)
    AND NOT EXISTS(SELECT 1 FROM event_inbox WHERE agent=? AND session_id=?)`,
		now, source.id(), p.SessionID, p.Revision, p.NativeID, p.NativeScope, now,
		source.Agent, p.NativeID, source.Agent, p.NativeID, source.Agent, p.NativeID, source.Agent, p.NativeID)
	if err != nil {
		return false, err
	}
	reopened, err := result.RowsAffected()
	return woke+reopened > 0, err
}

func scheduleWriterProbe(ctx context.Context, q queryer, key string, now int64) error {
	_, err := q.ExecContext(ctx, `UPDATE event_inbox SET next_retry_at=? WHERE idempotency_key=? AND `+pendingHook, now+2000, key)
	return err
}

func claimWriterProbe(ctx context.Context, tx *sql.Tx, id, now int64) (bool, error) {
	// Consume the attempt before leaving the transaction. Crashes and duplicate
	// notifications cannot reset the budget. After four probes only sweep slowly.
	res, err := tx.ExecContext(ctx, `UPDATE event_inbox SET next_retry_at=?+CASE attempts
 WHEN 0 THEN 8000 WHEN 1 THEN 30000 WHEN 2 THEN 120000 ELSE 300000 END,
 attempts=min(attempts+1,4) WHERE id=? AND `+pendingHook+`
 AND NOT EXISTS(SELECT 1 FROM event_inbox newer WHERE newer.agent=event_inbox.agent
 AND newer.session_id=event_inbox.session_id AND newer.id>event_inbox.id
 AND CASE WHEN json_valid(newer.payload_json) THEN json_extract(newer.payload_json,'$.observation.scope')=json_extract(event_inbox.payload_json,'$.observation.scope')
 AND json_extract(newer.payload_json,'$.revision')<>json_extract(event_inbox.payload_json,'$.revision') END)`, now, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 1 {
		return n == 1, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE event_inbox SET next_retry_at=NULL WHERE id=?", id)
	return false, err
}

func (e *Engine) modelWait() time.Duration {
	const sweep = 30 * time.Second
	if e.canary != nil {
		return 2 * time.Second
	}
	now := e.now().UnixMilli()
	var next sql.NullInt64
	err := e.reader().QueryRowContext(e.ctx, `SELECT min(updated) FROM events WHERE base='' AND native_only=0
        AND status IN ('candidate','claimed') AND updated>?`, now-initialClaimWindow.Milliseconds()).Scan(&next)
	if err != nil {
		return 2 * time.Second
	}
	if !next.Valid {
		return sweep
	}
	delay := time.Duration(next.Int64+initialClaimWindow.Milliseconds()-now) * time.Millisecond
	if delay < sweep {
		return delay
	}
	return sweep
}
