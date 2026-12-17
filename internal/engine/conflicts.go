package engine

import (
	"context"
	"database/sql"
	"strconv"
)

func titleConflict(ctx context.Context, tx *sql.Tx, id, title string) (bool, error) {
	var conflict bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM events target JOIN sessions owner USING(agent,session_id)
		JOIN sessions peer ON peer.project_key=owner.project_key AND peer.project_key<>''
		LEFT JOIN ingress_observations own ON own.agent=owner.agent AND own.session_id=owner.session_id
        LEFT JOIN ingress_observations other_scope ON other_scope.agent=peer.agent AND other_scope.session_id=peer.session_id
        WHERE target.id=? AND (peer.agent<>owner.agent OR peer.session_id<>owner.session_id)
        AND coalesce(own.scope,'')=coalesce(other_scope.scope,'')
        AND (peer.title=? OR (peer.orca_id<>'' AND peer.orca_managed=?) OR EXISTS(SELECT 1 FROM events other
			WHERE other.agent=peer.agent AND other.session_id=peer.session_id
			AND (other.revision=peer.revision OR (other.base='' AND peer.title='' AND peer.manual=0))
			AND other.title=? AND other.status IN ('candidate','claimed','orca_candidate')))
	)`, id, title, title, title).Scan(&conflict)
	return conflict, err
}

// 同项目并发命名在同一写事务内选择和保留名称。只给尚未发送、已核验的
// 自动聊天加序号，不更改先前会话，也不截断模型给出的对象和目标。
func distinguishChatTitle(ctx context.Context, tx *sql.Tx, id, title string, limit int) (string, error) {
	var allowed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events ev JOIN sessions s USING(agent,session_id)
    JOIN title_operations op ON op.op_id='orca:'||ev.id
    JOIN ingress_observations o ON o.agent=s.agent AND o.session_id=s.session_id AND o.scope=op.source_scope
    JOIN session_registry r ON r.agent=s.agent AND r.source_session=ev.orca_id AND r.entry='orca'
    WHERE ev.id=? AND ev.status='running' AND s.manual=0 AND s.protection_reason='' AND s.orca_managed=''
      AND s.orca_id=ev.orca_id AND ev.orca_origin='auto' AND ev.revision=s.revision AND op.protection_epoch=s.protection_epoch
      AND op.policy_id IN `+orcaChatPolicies+` AND op.claim_state='claimed' AND op.write_started=0 AND op.attempts=0
      AND op.write_token=r.session_key||':'||r.generation AND op.host_revision=r.revision AND r.state='ready'
      AND r.historical=0 AND r.verified=1)`, id).Scan(&allowed)
	if err != nil || !allowed {
		return "", err
	}
	for n := 2; n <= 999; n++ {
		alt := title + " " + strconv.Itoa(n)
		if titleFailure(alt, limit).Code != "" {
			return "", nil
		}
		used, err := titleConflict(ctx, tx, id, alt)
		if err != nil {
			return "", err
		}
		if !used {
			return alt, nil
		}
	}
	return "", nil
}
