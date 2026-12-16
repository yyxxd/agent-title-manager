package engine

import (
	"context"
	"database/sql"
	"errors"
)

type ConfirmedBinding struct {
	ID, Agent, SessionID, Revision, NativeTitle string
	OrcaID, OrcaTitle, Origin, NativeHandle     string
	SessionRevision                             string
	Kind                                        string
	ReadbackOnly                                bool
	ProtectionEpoch                             int64
	SourceScope                                 string
	observationVersion                          string
}

// UnboundAppliedTitle returns an acknowledgement from the Agent's own naming flow.
func (e *Engine) UnboundAppliedTitle(ctx context.Context, agent, session, revision string) (ConfirmedBinding, error) {
	p := ConfirmedBinding{Agent: agent, SessionID: session, SessionRevision: revision}
	err := e.db.QueryRowContext(ctx, `
		SELECT e.id,e.revision,e.title,s.protection_epoch,coalesce(o.scope,''),coalesce(o.version,'') FROM events e JOIN sessions s USING(agent,session_id)
		LEFT JOIN ingress_observations o USING(agent,session_id)
		WHERE e.agent=? AND e.session_id=? AND s.revision=? AND s.manual=0 AND e.title=s.title
		  AND e.title<>'' AND e.status='applied' AND e.sync_status='unbound' AND e.review_only=0
		ORDER BY e.renamed_at DESC,e.rowid DESC LIMIT 1`, agent, session, revision).
		Scan(&p.ID, &p.Revision, &p.NativeTitle, &p.ProtectionEpoch, &p.SourceScope, &p.observationVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return ConfirmedBinding{}, nil
	}
	return p, err
}

func UnboundAckRevisions(result any) (event, session string, ok bool) {
	ack, ok := result.(accepted)
	if !ok || !ack.Accepted || ack.SyncStatus != "unbound" || ack.EventRevision == "" {
		return "", "", false
	}
	return ack.EventRevision, ack.SessionRevision, true
}

const attachBindingGuard = `e.revision=? AND e.title=? AND e.status='applied' AND e.sync_status='unbound'
	AND NOT EXISTS (SELECT 1 FROM events newer WHERE newer.agent=e.agent AND newer.session_id=e.session_id
		AND newer.rowid>e.rowid AND newer.status='applied')`

const unboundRetryGuard = `e.revision=? AND e.title=? AND ` + recordRebindable

// UnboundRetryTarget snapshots one user-selected applied event before external reads.
type UnboundRetryTarget struct {
	ID, Agent, SessionID, Revision, Title, NativeHandle, SessionRevision, OrcaID string
	ProtectionEpoch                                                              int64
	SourceScope, Expected, Policy                                                string
	version, priorTarget, priorVersion, priorRevision, priorBefore               string
	priorUpdated, attempts                                                       int64
}

func (e *Engine) UnboundRetryTarget(ctx context.Context, id string) (UnboundRetryTarget, error) {
	if id == "" || !validString(id, 128) {
		return UnboundRetryTarget{}, errors.New("记录 ID 无效")
	}
	target, err := manualTarget(ctx, e.db, id)
	if errors.Is(err, sql.ErrNoRows) {
		return UnboundRetryTarget{}, errors.New("记录状态已更新，请刷新后查看")
	}
	return target, err
}

// AttachBinding 补充已确认的同一条记录，不重新提交原生事件或创建命名任务。
func (e *Engine) AttachBinding(ctx context.Context, p ConfirmedBinding) error {
	_, _, err := e.attachBinding(ctx, p, attachBindingGuard, true, "")
	return err
}

// RetryUnbound 在手动补同步时写入重新解析的绑定，返回最终同步状态。
func (e *Engine) RetryUnbound(ctx context.Context, p ConfirmedBinding) (string, error) {
	status, _, err := e.attachBinding(ctx, p, unboundRetryGuard, false, "")
	return status, err
}

func (e *Engine) attachBinding(ctx context.Context, p ConfirmedBinding, guard string, automatic bool, botTarget string) (string, bool, error) {
	if !validKey(p.Agent, p.SessionID) || p.OrcaID == "" || !validString(p.OrcaID, 256) ||
		!validString(p.OrcaTitle, 2048) || !validString(p.NativeHandle, 4096) || !validOrigin(p.Origin) {
		return "", false, errors.New("Orca 绑定无效")
	}
	if p.SessionRevision == "" {
		p.SessionRevision = p.Revision
	}
	status := ""
	unlock, err := e.chatSends.lock(ctx, chatSendKey{agent: p.Agent, id: p.SessionID})
	if err != nil {
		return "", false, err
	}
	changed, err := transact(ctx, e.db, func(tx *sql.Tx) (bool, error) {
		s, err := loadSession(ctx, tx, p.Agent, p.SessionID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (s.revision != p.SessionRevision || s.title != p.NativeTitle || s.manual) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if automatic || p.observationVersion != "" {
			state, err := observationState(ctx, tx, p.Agent, p.SessionID)
			if err != nil || state.Scope != p.SourceScope || !automatic && state.Version != p.observationVersion {
				return false, err
			}
		}
		if (p.ReadbackOnly || !automatic && p.observationVersion != "") && (p.ProtectionEpoch != s.protectionEpoch || s.orcaID != "" && s.orcaID != p.OrcaID) {
			return false, nil
		}
		if s.orcaID != p.OrcaID {
			s.orcaManaged = ""
		}
		status = syncPolicy(p.OrcaID, &p.OrcaTitle, p.Origin, s.orcaManaged, p.NativeTitle)
		if botTarget != "" {
			if status != "pending" {
				return false, nil
			}
			ok, err := validBotReceipt(ctx, tx, p.ID, p.observationVersion, p.SourceScope, p.SessionRevision, p.ProtectionEpoch)
			if err != nil || !ok {
				return false, err
			}
		} else if p.ReadbackOnly && p.OrcaTitle != p.NativeTitle {
			status = "blocked"
		}
		result, err := tx.ExecContext(ctx, `UPDATE events AS e SET orca_id=?,orca_base=?,orca_origin=?,native_handle=?,sync_status=?,updated=?
			WHERE e.id=? AND e.agent=? AND e.session_id=? AND `+guard,
			p.OrcaID, p.OrcaTitle, p.Origin, p.NativeHandle, status, e.now().UnixMilli(),
			p.ID, p.Agent, p.SessionID, p.Revision, p.NativeTitle)
		if err != nil {
			return false, err
		}
		n, err := result.RowsAffected()
		if err != nil || n == 0 {
			return false, err
		}
		if botTarget != "" {
			if err := e.pinBotIntent(ctx, tx, p, botTarget); err != nil {
				return false, err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE sessions SET orca_id=?,orca_managed=?,
			session_kind=coalesce(nullif(?,''),session_kind) WHERE agent=? AND session_id=?`,
			p.OrcaID, s.orcaManaged, p.Kind, p.Agent, p.SessionID)
		return err == nil, err
	})
	unlock()
	if err == nil && changed {
		signal(e.syncWake)
		e.notifyChange("binding.attached")
	}
	return status, changed, err
}
