package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// Codex 的结算观察器已重新核验当前宿主和原生回合。只取本次登记关联的未转发通知，
// 直接使用现场证据走正常提交事务，避免再排队、再启动 CLI 或重新分配投递令牌。
func (e *Engine) RecheckCodexChat(ctx context.Context, b OrcaIngressEvidence, title, kind string) (bool, error) {
	if b.Agent != "codex" || b.Bot || b.Writer != OrcaChatForward || b.NativeHandle != b.SessionID || b.HostRevision == "" || b.Revision == "" {
		return false, nil
	}
	source := SessionSource{b.Agent, "orca", b.RegistryScope}
	var exists bool
	err := e.reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events ev JOIN ingress_observations o USING(agent,session_id)
  WHERE ev.agent=? AND ev.session_id=? AND ev.revision=? AND ev.native_only=0 AND o.scope=? AND ev.orca_id=?)`,
		b.Agent, b.SessionID, b.Revision, b.Scope, b.OrcaID).Scan(&exists)
	if err != nil || exists {
		return exists, err
	}
	var key string
	var wire []byte
	err = e.reader().QueryRowContext(ctx, `SELECT ix.idempotency_key,ix.payload_json FROM session_recovery_attempts a
  JOIN event_inbox ix ON ix.idempotency_key=a.inbox_key
  WHERE a.source_id=? AND a.session_id=? AND a.native_id=? AND a.native_scope=? AND a.revision=?
  AND ix.status IN ('skipped_protected','terminal_failed') AND ix.updated_at<=?`,
		source.id(), b.OrcaID, b.SessionID, b.Scope, b.HostRevision, e.now().Add(-5*time.Second).UnixMilli()).Scan(&key, &wire)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var p submission
	if err := json.Unmarshal(wire, &p); err != nil {
		return true, err
	}
	if p.Agent != b.Agent || p.SessionID != b.SessionID || p.Revision != b.Revision || p.NativeOnly || p.Observation == nil || p.Observation.Scope != b.Scope {
		return true, nil
	}
	p.IngressKey, p.OrcaID, p.OrcaTitle, p.OrcaOrigin, p.OrcaNativeHandle, p.SessionKind = key, b.OrcaID, &title, "auto", b.NativeHandle, kind
	_, err = e.submit(WithOrcaIngressBinding(ctx, b), p)
	return true, err
}

// 只允许修复首次投递。旧通知本身绝不能提供写权限，事务内仍需完整的当前来源、
// 账户、登记代次、保护版本与轮次校验。存在任何旧事件或操作时不重开。
func recheckChatAdmission(ctx context.Context, tx *sql.Tx, key string, p submission) (bool, error) {
	b, ok := OrcaIngressBinding(ctx)
	if !ok || b.Bot || p.Observation == nil || p.ProtectionEpoch == nil || *p.ProtectionEpoch != 0 || p.Observation.Version != "" ||
		p.TitleOrigin == "manual" || p.OrcaOrigin != "auto" || !verifiedOrcaChat(b, p) || unverifiedOrcaWriter(ctx, p, p.Observation.Scope) ||
		b.NativeHandle != p.SessionID || p.SourceScope != b.Scope || !RequiresOrcaWriterProof(b.Agent) {
		return false, nil
	}
	source := SessionSource{b.Agent, "orca", b.RegistryScope}
	var wire []byte
	err := tx.QueryRowContext(ctx, `SELECT ix.payload_json FROM event_inbox ix
 JOIN session_registry r ON r.agent=ix.agent AND r.source_id=? AND r.source_session=? AND r.revision=?
 JOIN session_registration_bindings link ON link.registry_id=r.id AND link.generation=r.generation AND link.ended_at IS NULL
 JOIN session_sources src ON src.source_id=r.source_id AND src.disabled=0
 WHERE ix.idempotency_key=? AND ix.agent=? AND ix.session_id=? AND ix.id>(SELECT last_inbox_id FROM ingress_cutover WHERE id=1)
 AND ix.created_at>=src.started_at AND link.scope=? AND link.native_id=ix.session_id
 AND r.verified=1 AND r.historical=0 AND r.state='ready' AND r.generation=1 AND r.manual_title=''
 AND NOT EXISTS(SELECT 1 FROM sessions WHERE agent=ix.agent AND session_id=ix.session_id)
 AND NOT EXISTS(SELECT 1 FROM events WHERE agent=ix.agent AND session_id=ix.session_id)
 AND NOT EXISTS(SELECT 1 FROM title_operations WHERE agent=ix.agent AND session_id=ix.session_id)
 AND ((ix.agent='antigravity' AND ix.status='skipped_protected' AND ix.error_code='conditional_write_unavailable'
       AND json_extract(ix.payload_json,'$.orcaSessionId')=r.source_session)
 OR (ix.agent IN ('codex','claude') AND ix.status='skipped_protected' AND ix.error_code='conditional_write_unavailable'
    AND coalesce(json_extract(ix.payload_json,'$.recoveryToken'),'')=''
    AND EXISTS(SELECT 1 FROM event_inbox WHERE id=ix.id AND `+pendingHook+`)
    AND replace(json_extract(ix.payload_json,'$.hostSessionHint'),'orca_session_id:','')=r.source_session
    AND coalesce(json_extract(ix.payload_json,'$.orcaSessionId'),'') IN ('',r.source_session)
    AND NOT EXISTS(SELECT 1 FROM event_inbox newer WHERE newer.agent=ix.agent AND newer.session_id=ix.session_id
       AND newer.id>ix.id AND json_valid(newer.payload_json) AND json_extract(newer.payload_json,'$.observation.scope')=link.scope
       AND json_extract(newer.payload_json,'$.revision')<>json_extract(ix.payload_json,'$.revision')))
 OR (ix.agent IN ('codex','claude') AND ((ix.agent='codex' AND ix.status='terminal_failed' AND ix.error_code='external_forward_failed')
    OR (ix.status='skipped_protected' AND ix.error_code='conditional_write_unavailable'))
    AND replace(json_extract(ix.payload_json,'$.hostSessionHint'),'orca_session_id:','')=r.source_session
    AND EXISTS(SELECT 1 FROM session_recovery_attempts a WHERE a.source_id=r.source_id AND a.session_id=r.source_session
      AND a.native_id=ix.session_id AND a.native_scope=link.scope AND a.revision=r.revision AND a.generation=r.generation
      AND a.inbox_key=ix.idempotency_key AND a.token=json_extract(ix.payload_json,'$.recoveryToken'))))`,
		source.id(), p.OrcaID, b.HostRevision, key, p.Agent, p.SessionID, b.Scope).Scan(&wire)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var prior submission
	if json.Unmarshal(wire, &prior) != nil || prior.NativeOnly || prior.Agent != p.Agent || prior.SessionID != p.SessionID ||
		prior.Revision != p.Revision || prior.Observation == nil || *prior.Observation != *p.Observation || prior.SourceScope != p.SourceScope ||
		prior.ProtectionEpoch == nil || *prior.ProtectionEpoch != *p.ProtectionEpoch || prior.TitleOrigin == "manual" || prior.OrcaOrigin == "manual" ||
		prior.CurrentTitle != p.CurrentTitle || prior.OriginalGoal != p.OriginalGoal || prior.Project != p.Project || !slices.Equal(prior.Turns, p.Turns) {
		return false, nil
	}
	if _, err = tx.ExecContext(ctx, "UPDATE session_recovery_attempts SET phase='queued',done=0 WHERE inbox_key=?", key); err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE event_inbox SET status='processing',next_retry_at=NULL WHERE idempotency_key=?", key)
	return err == nil, err
}
