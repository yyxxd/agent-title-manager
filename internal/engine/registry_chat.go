package engine

import (
	"context"
	"database/sql"
	"errors"
)

// 首轮可能早于分页扫描送达。只接受本进程在核对宿主与原生回合后给出的现场登记。
// 不替换既有绑定、不解除保护，提交和写入仍分别检查实际的登记代数与修订号。
func (e *Engine) RegisterVerifiedChat(ctx context.Context, source SessionSource, p SessionSighting, completedAt int64) error {
	if !source.valid() || source.Entry == "native" || !RequiresOrcaWriterProof(source.Agent) ||
		!validSighting(p) || p.State != "ready" || p.Reason != "" || !p.Verified || p.Historical ||
		p.NativeID == "" || p.Revision == "" || p.ObservedAt < completedAt || p.Authoritative || p.PreviousGeneration != 0 {
		return ErrRegistrationStale
	}
	unlock, err := e.chatSends.lock(ctx, chatSendKey{agent: source.Agent, id: p.SessionID, orca: true})
	if err != nil {
		return err
	}
	defer unlock()
	wake := false
	err = transactVoid(ctx, e.db, func(tx *sql.Tx) error {
		var started int64
		err := tx.QueryRowContext(ctx, `SELECT started_at FROM session_sources WHERE source_id=? AND disabled=0`, source.id()).Scan(&started)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (started <= 0 || completedAt <= started) {
			return ErrRegistrationStale
		}
		if err != nil {
			return err
		}
		var denied bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_registry r
			WHERE r.source_id=? AND r.source_session=? AND
			(r.state IN ('protected','format_error','identity_unverified','failed','cancelled')
			OR (r.historical=0 AND r.observed_at>? AND r.revision<>?)
			OR (r.generation>0 AND NOT EXISTS (SELECT 1 FROM session_registration_bindings b
				WHERE b.registry_id=r.id AND b.generation=r.generation AND b.ended_at IS NULL AND b.scope=? AND b.native_id=?))))`,
			source.id(), p.SessionID, p.ObservedAt, p.Revision, p.NativeScope, p.NativeID).Scan(&denied); err != nil {
			return err
		}
		if denied {
			return ErrRegistrationStale
		}
		now := e.now().UnixMilli()
		if err := storeSighting(ctx, tx, source, p, now); err != nil {
			return err
		}
		if source.Entry != "orca" {
			return nil
		}
		var errWake error
		wake, errWake = wakeVerifiedChat(ctx, tx, source, p, now)
		return errWake
	})
	if err == nil && wake {
		e.notifySourceChange("records.evidence", source)
	}
	return err
}

// Orca 的条件改名回读也标记 user。只有当前绑定上已提交且已回读的同名操作才算 ATM 的标题。
func (e *Engine) ConfirmedChatTitle(ctx context.Context, source SessionSource, p SessionSighting, title string) bool {
	if title == "" || e == nil || !source.valid() || p.NativeScope == "" || p.NativeID == "" || p.SessionID == "" {
		return false
	}
	var confirmed bool
	err := e.reader().QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM session_registry r JOIN session_registration_bindings b
 ON b.registry_id=r.id AND b.generation=r.generation AND b.ended_at IS NULL
 JOIN title_operations w ON w.session_id=b.native_id AND w.source_scope=b.scope AND w.write_token=r.session_key||':'||r.generation
 JOIN events ev ON w.op_id='orca:'||ev.id JOIN sessions s ON s.agent=ev.agent AND s.session_id=ev.session_id
 WHERE r.source_id=? AND r.source_session=? AND r.verified=1 AND ev.orca_id=r.source_session AND ev.revision=w.source_revision AND ev.agent=r.agent
 AND w.agent=r.agent AND w.session_id=? AND ev.session_id=w.session_id AND w.source_scope=?
 AND w.policy_id IN `+orcaChatPolicies+` AND w.claim_state='committed' AND w.ownership_state='atm_owned'
 AND w.write_started=1 AND w.write_receipt IN (2,3) AND w.readback_confirmed=1 AND ev.sync_status='synced'
 AND s.manual=0 AND s.protection_reason='' AND s.orca_id=r.source_session AND s.protection_epoch=w.protection_epoch
 AND s.orca_managed=w.after_title AND w.after_title=?)`, source.id(), p.SessionID, p.NativeID, p.NativeScope, title).Scan(&confirmed)
	return err == nil && confirmed
}
