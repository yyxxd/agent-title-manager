package engine

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// 管道和宿主进程只对一次操作有效。跨轮只比较另行核验的物理会话，
// 每次写入仍需完整目标一致。旧版仅有进程摘要时只允许原进程精确匹配。
func sameChatTarget(previous, current string) bool {
	live, physical, ok := strings.Cut(current, ".")
	if !ok || !registrationScope.MatchString(live) || !registrationScope.MatchString(physical) {
		return false
	}
	old, prior, split := strings.Cut(previous, ".")
	return registrationScope.MatchString(old) && (split && physical == prior || !split && live == old)
}

const latestChatCommit = `w.rowid=(SELECT max(last.rowid) FROM title_operations last
 WHERE last.agent=w.agent AND last.session_id=w.session_id AND last.write_token=w.write_token
 AND last.surface='orca' AND last.claim_state='committed')`

// 使用当前绑定最近一次提交的双端结果。不能先按标题筛选，否则改回更早的名字会被误认领。
func managedChatBaseline(ctx context.Context, q queryer, agent, session, host, scope, generation, target, title, native string, writer OrcaChatWriter) (bool, error) {
	if title == "" || generation == "" || agent != "codex" && agent != "antigravity" || !writer.Covers(agent) {
		return false, nil
	}
	var previous, held, original string
	err := q.QueryRowContext(ctx, `SELECT w.host_target,w.after_title,e.base
 FROM sessions s JOIN ingress_observations o USING(agent,session_id)
 JOIN title_operations w USING(agent,session_id)
 JOIN events e ON w.op_id='orca:'||e.id AND e.agent=w.agent AND e.session_id=w.session_id
 WHERE s.agent=? AND s.session_id=? AND s.orca_id=? AND o.scope=? AND w.source_scope=o.scope
 AND s.manual=0 AND s.protection_reason='' AND s.title=? AND s.orca_managed=?
 AND w.surface='orca' AND w.policy_id=? AND w.write_token=? AND w.protection_epoch=s.protection_epoch
 AND `+latestChatCommit+`
 AND w.claim_state='committed' AND w.ownership_state='atm_owned' AND w.write_started=1
 AND w.write_receipt IN (2,3) AND w.readback_confirmed=1 AND w.host_revision<>'' AND w.source_version<>''
 AND e.orca_id=s.orca_id AND e.native_handle=s.session_id AND e.sync_status='synced'
 AND e.revision=w.source_revision AND e.archived_revision='' AND e.title=w.after_title`,
		agent, session, host, scope, native, title, writer, generation).Scan(&previous, &held, &original)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || held != title || !sameChatTarget(previous, target) {
		return false, err
	}
	if writer == OrcaChatOnly {
		return native == original, nil
	}
	return native == held, nil
}

func (p submission) managedChat() bool {
	return p.orcaGeneration != "" && p.OrcaOrigin == "manual" && p.OrcaTitle != nil
}

// Hook 和补采可在同一轮分别送达。相同的现场证明不能推进观察版本使待发操作失效。
func samePendingChat(ctx context.Context, tx *sql.Tx, p submission) (bool, error) {
	if p.orcaGeneration == "" || p.orcaWriter.Bot || p.Observation == nil || p.OrcaTitle == nil ||
		p.TitleOrigin == "manual" || p.orcaManual || p.Agent != "codex" && p.Agent != "antigravity" {
		return false, nil
	}
	var same bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events e
 JOIN title_operations w ON w.op_id='orca:'||e.id
 WHERE e.agent=? AND e.session_id=? AND e.revision=? AND e.orca_id=? AND e.native_handle=?
 AND e.base=? AND e.orca_base=? AND e.orca_origin=? AND e.turns_hash=?
 AND w.policy_id=? AND w.write_token=? AND w.host_revision=? AND w.host_target=? AND w.source_scope=?
 AND w.claim_state='claimed' AND w.write_started=0 AND w.source_version=? AND e.status='orca_candidate')`,
		p.Agent, p.SessionID, p.Revision, p.OrcaID, p.OrcaNativeHandle, p.CurrentTitle, *p.OrcaTitle, p.OrcaOrigin,
		turnsHash(p.OriginalGoal, p.Turns), p.orcaWriter.Writer, p.orcaGeneration, p.orcaWriter.HostRevision,
		p.orcaWriter.TargetIdentity, p.Observation.Scope, p.Observation.Version).Scan(&same)
	return same, err
}

// 现场核验可能早于分页扫描。只接收宿主读取器的手动来源，不采信插件提交的标题。
func (e *Engine) ProtectChatTitle(ctx context.Context, source SessionSource, p SessionSighting) error {
	if !source.valid() || !validSighting(p) || p.ObservedAt <= 0 {
		return ErrRegistrationStale
	}
	unlock, err := e.chatSends.lock(ctx, chatSendKey{agent: source.Agent, id: p.SessionID, orca: true})
	if err != nil {
		return err
	}
	defer unlock()
	return transactVoid(ctx, e.db, func(tx *sql.Tx) error { return lockChangedChat(ctx, tx, source, p) })
}

// 一旦可靠观察到手改，后来改回旧名也不能自动解锁。写入后收到的同目标快照
// 可能先于自己的回执，只保留原来的待核实屏障，不能据此接管或判为手改。
func lockChangedChat(ctx context.Context, tx *sql.Tx, source SessionSource, p SessionSighting) error {
	if source.Entry != "orca" || source.Agent != "codex" && source.Agent != "antigravity" ||
		!p.Verified || !p.Authoritative || p.ManualTitle == "" || p.NativeScope == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE sessions AS s SET manual=1,protection_reason='manual_locked',protection_epoch=protection_epoch+1
 WHERE s.agent=? AND s.session_id=? AND s.orca_id=? AND s.manual=0 AND s.protection_reason=''
 AND s.orca_managed<>'' AND s.orca_managed<>? AND EXISTS(
  SELECT 1 FROM session_registry r JOIN session_registration_bindings b
    ON b.registry_id=r.id AND b.generation=r.generation AND b.ended_at IS NULL
  JOIN ingress_observations src ON src.agent=r.agent AND src.session_id=b.native_id AND src.scope=b.scope
  JOIN title_operations w ON w.agent=r.agent AND w.session_id=b.native_id AND w.source_scope=b.scope
    AND w.write_token=r.session_key||':'||r.generation
  JOIN events e ON w.op_id='orca:'||e.id AND e.agent=r.agent AND e.session_id=b.native_id AND e.orca_id=r.source_session
  WHERE r.source_id=? AND r.source_session=s.orca_id AND r.verified=1 AND b.native_id=s.session_id AND b.scope=?
    AND w.policy_id IN `+orcaChatPolicies+` AND w.protection_epoch=s.protection_epoch AND w.after_title=s.orca_managed
    AND w.claim_state='committed' AND w.write_started=1 AND w.write_receipt IN (2,3) AND w.readback_confirmed=1
    AND `+latestChatCommit+` AND w.updated_at<=? AND e.sync_status='synced' AND e.revision=w.source_revision
    AND NOT EXISTS(SELECT 1 FROM title_operations sent WHERE sent.agent=w.agent AND sent.session_id=w.session_id
      AND sent.write_token=w.write_token AND sent.source_scope=w.source_scope AND sent.write_started=1
      AND sent.claim_state='claimed' AND sent.after_title=? AND sent.policy_id IN `+orcaChatPolicies+`))`,
		source.Agent, p.NativeID, p.SessionID, p.ManualTitle, source.id(), p.NativeScope, p.ObservedAt, p.ManualTitle)
	return err
}
