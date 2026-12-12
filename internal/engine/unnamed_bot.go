package engine

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
)

// AttachUnnamedCodexBot requires a live observation from UnboundAppliedTitle
// and a digest of the physical Bot endpoint. Public readback flags alone
// never turn an ordinary binding into a write.
func (e *Engine) AttachUnnamedCodexBot(ctx context.Context, p ConfirmedBinding, target string) (bool, error) {
	digest, err := hex.DecodeString(target)
	if err != nil || len(digest) != 32 || p.Agent != "codex" || p.Kind != "bot" || !p.ReadbackOnly ||
		p.OrcaTitle != "" || p.Origin != "auto" || p.NativeHandle != p.SessionID || p.SourceScope == "" ||
		p.observationVersion == "" || p.SessionRevision == "" {
		return false, nil
	}
	_, changed, err := e.attachBinding(ctx, p, attachBindingGuard, true, target)
	return changed, err
}

// The same persisted predicate is used at attachment, on every accepted
// turn, and when reconciling after a restart. A bound observation can only
// continue an already-started write. NULL orca_base is not a title match.
const botKeptHistory = `NOT EXISTS (
 SELECT 1 FROM events later
 WHERE later.agent=e.agent AND later.session_id=e.session_id AND later.rowid>e.rowid
 AND (later.status<>'kept' OR later.native_only<>0 OR later.review_only<>0 OR later.archived_revision<>''
   OR later.base<>e.title OR later.title<>e.title OR later.sync_status<>''
   OR NOT (
     (later.orca_id='' AND later.orca_base IS NULL AND later.orca_origin='' AND later.native_handle='')
     OR (later.orca_id<>'' AND later.orca_id=e.orca_id AND s.orca_id=e.orca_id AND s.session_kind='bot'
       AND later.native_handle=e.native_handle AND e.native_handle=e.session_id
       AND later.orca_base IS NOT NULL AND later.orca_base=e.title AND later.orca_origin IN ('manual','auto')
       AND EXISTS (SELECT 1 FROM title_operations w WHERE w.op_id='orca:'||e.id
         AND w.agent=e.agent AND w.session_id=e.session_id AND w.surface='orca'
         AND w.policy_id='orca_unnamed_bot' AND w.claim_state='claimed' AND w.ownership_state='atm_owned'
         AND w.write_started=1 AND w.host_target<>'' AND w.after_title=e.title
         AND w.source_scope=src.scope AND w.protection_epoch=s.protection_epoch))
   ))
)`

const nativeReceipt = ` AND op.surface='native' AND op.claim_state='committed' AND op.readback_confirmed=1
 AND op.ownership_state='atm_owned' AND op.after_title=e.title AND op.source_scope=src.scope
 AND op.protection_epoch=s.protection_epoch
 AND (SELECT last.revision FROM events last WHERE last.agent=e.agent AND last.session_id=e.session_id ORDER BY last.rowid DESC LIMIT 1)=s.revision
 AND NOT EXISTS(SELECT 1 FROM title_operations newer WHERE newer.agent=e.agent AND newer.session_id=e.session_id
 AND newer.op_id<>op.op_id AND (newer.rowid>op.rowid OR newer.updated_at>op.updated_at)
 AND (newer.ownership_state='user_owned' OR (newer.op_id<>('orca:'||e.id) AND newer.surface IN ('native','orca') AND (newer.write_started<>0 OR newer.write_receipt<>0 OR newer.readback_confirmed<>0 OR newer.claim_state IN ('claimed','committed')))))`

// Only same-title kept turns (including throttle skips) can separate the
// acknowledged event from the current settlement. Repeat this at each permit.
func validBotReceipt(ctx context.Context, q queryer, id, version, scope, revision string, epoch int64) (bool, error) {
	var valid bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM events e JOIN sessions s USING(agent,session_id)
 JOIN ingress_observations src USING(agent,session_id)
 JOIN title_operations op ON op.op_id='event:'||e.id AND op.agent=e.agent AND op.session_id=e.session_id
 WHERE e.id=? AND e.agent='codex' AND e.status='applied' AND e.native_only=0 AND e.review_only=0 AND e.archived_revision=''
 AND s.manual=0 AND s.protection_reason<>'manual_locked' AND s.title=e.title AND e.title<>''
 AND src.version=? AND src.scope=? AND s.revision=? AND s.protection_epoch=?
 AND `+botKeptHistory+nativeReceipt+`)`,
		id, version, scope, revision, epoch).Scan(&valid)
	return valid, err
}

// Pin owner, scope and generation in the same transaction as the binding.
// A restarted worker must not adopt a different owner on its first lookup.
func (e *Engine) pinBotIntent(ctx context.Context, tx *sql.Tx, p ConfirmedBinding, target string) error {
	now := e.now()
	job := syncJob{id: p.ID, agent: p.Agent, sessionID: p.SessionID, title: p.NativeTitle,
		revision: p.SessionRevision, version: p.observationVersion, scope: p.SourceScope,
		protectionEpoch: p.ProtectionEpoch, expires: now.Add(syncIntentLifetime).UnixMilli()}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM title_operations WHERE op_id=?)", job.operationID()).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrSyncStale
	}
	if err := job.persist(ctx, tx, now.UnixMilli()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE title_operations SET policy_id='orca_unnamed_bot',host_target=?,before_origin='auto' WHERE op_id=?`, target, job.operationID())
	return err
}

func IsUnnamedBotSync(ctx context.Context) bool {
	intent := getSyncIntent(ctx)
	return intent != nil && intent.job.unnamedBot
}

// Advance only an already pinned intent in the same transaction that inserted
// a new kept turn. A duplicate observation or an unrelated version change
// cannot bridge a gap in the revision chain.
func advanceKeptBot(ctx context.Context, tx *sql.Tx, p submission, before session, old eventObservation) error {
	// Kind is a session field, not a per-event column. Check it on ingress
	// before advancing the version chain; later observations cannot bridge a gap.
	bound := p.OrcaID != ""
	if bound && (p.SessionKind != "bot" || p.Observation == nil || p.ProtectionEpoch == nil) {
		return nil
	}
	var id string
	err := tx.QueryRowContext(ctx, `SELECT e.id FROM events e JOIN title_operations o ON o.op_id='orca:'||e.id
 WHERE e.agent=? AND e.session_id=? AND e.orca_id=? AND e.sync_status IN ('pending','writing')
 AND o.policy_id='orca_unnamed_bot' AND o.claim_state='claimed' AND o.host_target<>''
 AND o.source_revision=? AND o.source_version=? AND o.source_scope=? AND o.protection_epoch=?`,
		p.Agent, p.SessionID, before.orcaID, before.revision, old.Version, old.Scope, before.protectionEpoch).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	current, err := observationState(ctx, tx, p.Agent, p.SessionID)
	if err != nil {
		return err
	}
	valid, err := validBotReceipt(ctx, tx, id, current.Version, old.Scope, p.Revision, before.protectionEpoch)
	if err != nil || !valid {
		return err
	}
	// The desktop does not send the Bot owner. A bound echo after the last
	// read invalidates that read, so finishSync must reconcile the pinned
	// endpoint again. Keep both write_started and the actual CLI receipt.
	_, err = tx.ExecContext(ctx, `UPDATE title_operations SET source_version=?,source_revision=?,
 readback_confirmed=CASE WHEN ? THEN 0 ELSE readback_confirmed END
 WHERE op_id=? AND source_version=? AND source_revision=?`, current.Version, p.Revision, bound, "orca:"+id, old.Version, before.revision)
	return err
}

// A kept turn can land between any two steps, including after the host call.
// Read the persisted generation and verify it in one snapshot. Never refresh
// the endpoint, scope, epoch, expiry or write/receipt state from the session.
func (job syncJob) checkedGeneration(ctx context.Context, tx *sql.Tx) (syncJob, error) {
	if job.unnamedBot {
		err := tx.QueryRowContext(ctx, `SELECT source_revision,source_version FROM title_operations
 WHERE op_id=? AND surface='orca' AND ownership_state='atm_owned' AND policy_id='orca_unnamed_bot' AND claim_state='claimed' AND host_target<>''
 AND source_scope=? AND protection_epoch=?`, job.operationID(), job.scope, job.protectionEpoch).Scan(&job.revision, &job.version)
		if errors.Is(err, sql.ErrNoRows) {
			return job, ErrSyncStale
		}
		if err != nil {
			return job, err
		}
	}
	return job, job.check(ctx, tx)
}

func (job syncJob) checkLive(ctx context.Context, db *sql.DB) error {
	if !job.unnamedBot {
		return job.check(ctx, db)
	}
	return transactVoid(ctx, db, func(tx *sql.Tx) error {
		_, err := job.checkedGeneration(ctx, tx)
		return err
	})
}
