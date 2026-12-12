package engine

import (
	"context"
	"errors"
)

// SyncRecoveryTarget is the evidence retained for the later read-only
// reconciliation of a historical sync. Pending rows also require readback:
// a previous version could have reset a writing row to pending on restart.
type SyncRecoveryTarget struct {
	ID, Agent, SessionID, OrcaID, NativeHandle string
	Status, ErrorCode, DesiredTitle            string
	ExpectedTitle                              *string
	SessionRevision                            string
	ProtectionEpoch                            int64
	StillCurrent                               bool
}

func (e *Engine) HistoricalSyncTarget(ctx context.Context, id string) (SyncRecoveryTarget, error) {
	if id == "" || !validString(id, 128) {
		return SyncRecoveryTarget{}, errors.New("invalid synchronization record")
	}
	var target SyncRecoveryTarget
	err := e.reader().QueryRowContext(ctx, `SELECT e.id,e.agent,e.session_id,e.orca_id,e.native_handle,
		e.sync_status,e.sync_error,e.title,e.orca_base,s.revision,s.protection_epoch,
		(`+currentSyncSession+` AND NOT EXISTS(
			SELECT 1 FROM events newer WHERE newer.agent=e.agent AND newer.session_id=e.session_id
			AND (newer.created,newer.rowid)>(e.created,e.rowid) AND
			(newer.status='applied' OR newer.sync_status IN ('pending','writing','synced','unchanged','readback_required','recheck_required'))))
		FROM events e JOIN sessions s USING(agent,session_id)
		WHERE e.id=? AND e.sync_status IN ('readback_required','recheck_required')`, id).
		Scan(&target.ID, &target.Agent, &target.SessionID, &target.OrcaID, &target.NativeHandle,
			&target.Status, &target.ErrorCode, &target.DesiredTitle, &target.ExpectedTitle,
			&target.SessionRevision, &target.ProtectionEpoch, &target.StillCurrent)
	return target, err
}
