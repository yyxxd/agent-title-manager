package engine

import (
	"context"
	"errors"
)

const noNewerSync = `NOT EXISTS(
	SELECT 1 FROM events newer WHERE newer.agent=e.agent AND newer.session_id=e.session_id
	AND (newer.created,newer.rowid)>(e.created,e.rowid) AND
	(newer.status='applied' OR newer.sync_status<>'' OR EXISTS (
		SELECT 1 FROM title_operations next WHERE next.op_id='event:'||newer.id)))`

// This retry can schedule a read only. The recorded receipt and send marker
// remain on the same claimed operation when the worker takes it again.
const recordReadbackRetryable = `(e.sync_status='readback_required' AND e.archived_revision=''
	AND ` + currentSyncSession + ` AND ` + noNewerSync + ` AND EXISTS(
	SELECT 1 FROM sessions s JOIN title_operations o USING(agent,session_id)
	LEFT JOIN ingress_observations src USING(agent,session_id)
	WHERE s.agent=e.agent AND s.session_id=e.session_id AND s.manual=0 AND s.protection_reason<>'manual_locked'
	AND o.op_id='orca:'||e.id AND o.surface='orca' AND o.ownership_state='atm_owned'
	AND o.claim_state='claimed' AND o.host_target<>''
	AND o.write_started=1 AND o.write_receipt=CASE WHEN o.policy_id IN ` + orcaChatPolicies + ` THEN 2 ELSE 1 END
	AND o.expires_at>CAST(unixepoch('subsec')*1000 AS INTEGER)
	AND o.source_revision=s.revision AND o.protection_epoch=s.protection_epoch
	AND o.source_scope=coalesce(src.scope,'') AND o.source_version=coalesce(src.version,'')))`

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
		(`+currentSyncSession+` AND `+noNewerSync+`)
		FROM events e JOIN sessions s USING(agent,session_id)
		WHERE e.id=? AND e.sync_status IN ('readback_required','recheck_required')`, id).
		Scan(&target.ID, &target.Agent, &target.SessionID, &target.OrcaID, &target.NativeHandle,
			&target.Status, &target.ErrorCode, &target.DesiredTitle, &target.ExpectedTitle,
			&target.SessionRevision, &target.ProtectionEpoch, &target.StillCurrent)
	return target, err
}
