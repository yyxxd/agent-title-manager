package engine

import (
	"context"
	"database/sql"
	"encoding/hex"
)

// History can advance after invalidation. Require an unbroken sequence of
// same-title decisions from the applied event, including the old op revision.
const manualKeptHistory = ` NOT EXISTS (
 SELECT 1 FROM events k WHERE k.agent=e.agent AND k.session_id=e.session_id AND k.rowid>e.rowid
 AND (k.status<>'kept' OR k.base<>e.title OR k.title<>e.title OR k.sync_status<>'' OR k.native_only<>0
 OR k.review_only<>0 OR k.archived_revision<>'' OR NOT (
 (k.orca_id='' AND k.orca_base IS NULL AND k.orca_origin='' AND k.native_handle='')
 OR (k.orca_id=e.orca_id AND k.orca_base IS NOT NULL AND k.orca_base=e.orca_base
 AND k.orca_origin='auto' AND k.native_handle=e.native_handle AND e.orca_base<>''))))`

const staleCandidate = `(e.sync_status='stale' AND e.status='applied' AND e.review_only=0
 AND e.native_only=0 AND e.archived_revision='' AND e.title<>'' AND e.orca_id<>'' AND e.native_handle<>''
 AND e.orca_base IS NOT NULL AND e.orca_origin='auto' AND e.title<>e.orca_base
 AND EXISTS (SELECT 1 FROM sessions s JOIN ingress_observations src USING(agent,session_id)
 JOIN title_operations op ON op.op_id='event:'||e.id AND op.agent=s.agent AND op.session_id=s.session_id
 JOIN title_operations w ON w.op_id='orca:'||e.id AND w.agent=s.agent AND w.session_id=s.session_id
 WHERE s.agent=e.agent AND s.session_id=e.session_id AND s.title=e.title AND s.orca_id=e.orca_id
 AND s.manual=0 AND s.protection_reason<>'manual_locked' AND s.orca_managed=''
 AND src.version<>'' AND src.scope<>'' AND w.source_scope=src.scope AND w.protection_epoch=s.protection_epoch
 AND w.surface='orca' AND w.claim_state='invalidated' AND w.ownership_state='atm_owned'
 AND w.write_started=0 AND w.write_receipt=0 AND w.readback_confirmed=0 AND w.ownership_epoch=0
 AND w.after_title=e.title AND w.before_origin=e.orca_origin AND length(w.host_target)=64
 AND w.source_version<>'' AND w.source_revision<>'' AND w.attempts>0
 AND ((w.policy_id='orca_unnamed_bot' AND e.agent='codex' AND s.session_kind='bot'
 AND e.orca_base='' AND e.native_handle=e.session_id) OR w.policy_id='orca_sync')
 AND EXISTS(SELECT 1 FROM events anchor WHERE anchor.agent=e.agent AND anchor.session_id=e.session_id
 AND anchor.revision=w.source_revision AND anchor.rowid>=e.rowid
 AND ((anchor.revision=s.revision AND w.source_version=src.version) OR (anchor.revision<>s.revision
 AND EXISTS (SELECT 1 FROM events tail WHERE tail.agent=e.agent AND tail.session_id=e.session_id AND tail.rowid>anchor.rowid))))
 AND ` + manualKeptHistory + nativeReceipt + `))`

const recordManualCandidate = `((` + recordRebindable + ` AND NOT EXISTS(SELECT 1 FROM title_operations prior WHERE prior.op_id='orca:'||e.id)) OR ` + staleCandidate + `)`

func manualTarget(ctx context.Context, q queryer, id string) (UnboundRetryTarget, error) {
	var t UnboundRetryTarget
	err := q.QueryRowContext(ctx, `SELECT e.id,e.agent,e.session_id,e.revision,e.title,e.native_handle,
 s.revision,s.orca_id,s.protection_epoch,coalesce(src.scope,''),coalesce(src.version,''),coalesce(e.orca_base,''),
 coalesce(w.policy_id,''),coalesce(w.host_target,''),coalesce(w.source_version,''),coalesce(w.source_revision,''),
 coalesce(w.before_title_digest,''),coalesce(w.updated_at,0),coalesce(w.attempts,0)
 FROM events e JOIN sessions s USING(agent,session_id)
 LEFT JOIN ingress_observations src USING(agent,session_id)
 LEFT JOIN title_operations w ON w.op_id='orca:'||e.id
 WHERE e.id=? AND `+recordManualCandidate, id).
		Scan(&t.ID, &t.Agent, &t.SessionID, &t.Revision, &t.Title, &t.NativeHandle, &t.SessionRevision, &t.OrcaID,
			&t.ProtectionEpoch, &t.SourceScope, &t.version, &t.Expected, &t.Policy, &t.priorTarget, &t.priorVersion,
			&t.priorRevision, &t.priorBefore, &t.priorUpdated, &t.attempts)
	return t, err
}

// RebindEvidence is produced by the trusted host, never decoded from RPC.
type RebindEvidence struct {
	ID, Title, Origin, Handle, Kind string
	Endpoint, LegacyEndpoint        string
}

func (e *Engine) QueueRebind(ctx context.Context, t UnboundRetryTarget, b RebindEvidence) (string, error) {
	if e.canary != nil {
		return "", ErrCanaryWriteBlocked
	}
	p := ConfirmedBinding{ID: t.ID, Agent: t.Agent, SessionID: t.SessionID, Revision: t.Revision, NativeTitle: t.Title,
		SessionRevision: t.SessionRevision, ProtectionEpoch: t.ProtectionEpoch, SourceScope: t.SourceScope, observationVersion: t.version,
		OrcaID: b.ID, OrcaTitle: b.Title, Origin: b.Origin, NativeHandle: b.Handle, Kind: b.Kind}
	if t.Policy == "" {
		if b.Endpoint == "" {
			return e.RetryUnbound(ctx, p)
		}
		p.ReadbackOnly = true
		changed, err := e.AttachUnnamedCodexBot(ctx, p, b.Endpoint)
		if err != nil {
			return "", err
		}
		if !changed {
			return "", ErrSyncStale
		}
		return "pending", nil
	}
	digest, err := hex.DecodeString(b.Endpoint)
	if err != nil || len(digest) != 32 || b.ID != t.OrcaID || b.Handle != t.NativeHandle || b.Title != t.Expected ||
		b.Origin != "auto" || t.priorBefore != DigestTitle(t.Expected) {
		return "", ErrSyncStale
	}
	policy := "orca_manual_retry"
	if t.Policy == "orca_unnamed_bot" {
		if b.Kind != "bot" {
			return "", ErrSyncStale
		}
		policy = t.Policy
	}
	// A legacy digest only proves compatibility with today's verified owner,
	// not which pane was open historically. Only a new user click can replace it.
	if b.Endpoint != t.priorTarget && !(policy == "orca_unnamed_bot" && t.attempts == 1 && b.LegacyEndpoint == t.priorTarget) {
		return "", ErrSyncStale
	}
	err = transactVoid(ctx, e.db, func(tx *sql.Tx) error {
		current, err := manualTarget(ctx, tx, t.ID)
		if err == sql.ErrNoRows {
			return ErrSyncStale
		}
		if err != nil {
			return err
		}
		if current != t {
			return ErrSyncStale
		}
		now := e.now()
		res, err := tx.ExecContext(ctx, `UPDATE title_operations SET policy_id=?,claim_state='claimed',host_target=?,
    source_revision=?,source_version=?,attempts=0,next_attempt_at=0,expires_at=?,updated_at=?,error_code=''
    WHERE op_id=? AND claim_state='invalidated' AND write_started=0 AND write_receipt=0 AND readback_confirmed=0`,
			policy, b.Endpoint, t.SessionRevision, t.version, now.Add(syncIntentLifetime).UnixMilli(), now.UnixMilli(), "orca:"+t.ID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return ErrSyncStale
		}
		res, err = tx.ExecContext(ctx, "UPDATE events SET sync_status='pending',sync_error='',updated=? WHERE id=? AND sync_status='stale'", now.UnixMilli(), t.ID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return ErrSyncStale
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	signal(e.syncWake)
	e.notifyChange("binding.attached")
	return "pending", nil
}
