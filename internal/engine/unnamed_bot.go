package engine

import (
	"context"
	"database/sql"
	"encoding/hex"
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
 AND op.surface='native' AND op.claim_state='committed' AND op.readback_confirmed=1
 AND op.ownership_state='atm_owned' AND op.after_title=e.title AND op.source_scope=src.scope
 AND op.protection_epoch=s.protection_epoch
 AND (SELECT last.revision FROM events last WHERE last.agent=e.agent AND last.session_id=e.session_id ORDER BY last.rowid DESC LIMIT 1)=s.revision
 AND NOT EXISTS(SELECT 1 FROM events later WHERE later.agent=e.agent AND later.session_id=e.session_id AND later.rowid>e.rowid
 AND (later.status<>'kept' OR later.base<>e.title OR later.title<>e.title OR later.sync_status<>'' OR later.orca_id<>'' OR later.review_only<>0))
 AND NOT EXISTS(SELECT 1 FROM title_operations newer WHERE newer.agent=e.agent AND newer.session_id=e.session_id
 AND newer.op_id<>op.op_id AND (newer.rowid>op.rowid OR newer.updated_at>op.updated_at)
 AND (newer.ownership_state='user_owned' OR (newer.surface='native' AND newer.claim_state IN ('claimed','committed')))))`,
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
