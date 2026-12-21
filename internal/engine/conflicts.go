package engine

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func titleConflict(ctx context.Context, tx *sql.Tx, id, title string) (bool, error) {
	var conflict bool
	err := tx.QueryRowContext(ctx, `WITH acp AS NOT MATERIALIZED (
		SELECT op.op_id,op.session_id,op.source_scope,r.source_session
		FROM title_operations op JOIN session_registry r ON r.agent=op.agent AND r.entry='orca'
		JOIN session_registration_bindings b ON b.registry_id=r.id AND b.generation=r.generation
		WHERE op.policy_id='orca_chat_only' AND op.agent='antigravity' AND op.claim_state IN ('claimed','committed')
			AND op.write_token=r.session_key||':'||r.generation AND b.ended_at IS NULL
			AND b.native_id=op.session_id AND b.scope=op.source_scope AND r.verified AND r.historical=0
	) SELECT EXISTS(
		SELECT 1 FROM events target JOIN sessions owner USING(agent,session_id)
		JOIN sessions peer ON peer.project_key=owner.project_key AND peer.project_key<>''
		LEFT JOIN ingress_observations own ON own.agent=owner.agent AND own.session_id=owner.session_id
        LEFT JOIN ingress_observations other_scope ON other_scope.agent=peer.agent AND other_scope.session_id=peer.session_id
        WHERE target.id=? AND (peer.agent<>owner.agent OR peer.session_id<>owner.session_id)
        AND ((owner.project_key NOT GLOB 'acp:*' AND coalesce(own.scope,'')=coalesce(other_scope.scope,'')) OR (
			owner.agent='antigravity' AND peer.agent=owner.agent AND owner.project_key GLOB 'acp:*'
			AND EXISTS(SELECT 1 FROM acp WHERE op_id='orca:'||target.id AND source_session=owner.orca_id
				AND session_id=owner.session_id AND source_scope=own.scope)
			AND EXISTS(SELECT 1 FROM acp WHERE session_id=peer.session_id AND source_session=peer.orca_id
				AND source_scope=other_scope.scope)))
        AND (peer.title=? OR (peer.orca_id<>'' AND peer.orca_managed=?) OR EXISTS(SELECT 1 FROM events other
			WHERE other.agent=peer.agent AND other.session_id=peer.session_id
			AND (other.revision=peer.revision OR (other.base='' AND peer.title='' AND peer.manual=0))
			AND other.title=? AND other.status IN ('candidate','claimed','orca_candidate')))
	)`, id, title, title, title).Scan(&conflict)
	return conflict, err
}

// 同项目并发命名在同一写事务内选择和保留名称。只给尚未发送、已核验的
// 自动聊天加序号，不更改先前会话，也不截断模型给出的对象和目标。
func distinguishChatTitle(ctx context.Context, tx *sql.Tx, id, title string, preset int) (string, error) {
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
	limit := acceptedTitleLength(preset)
	for n := 2; n <= 999; n++ {
		alt := numberedChatTitle(title, n, limit)
		if alt == "" {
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

// 模型原题已经通过 titleFailure。只在确实放不下普通序号时使用单码点的
// 带圈数字，满长时仅替换类别后的空格。没有无损写法时保留冲突。
func numberedChatTitle(title string, n, limit int) string {
	gap := ' '
	suffix := " " + strconv.Itoa(n)
	room := limit - utf8.RuneCountInString(title)
	var alt string
	last, _ := utf8.DecodeLastRuneInString(title)
	switch {
	case unicode.IsNumber(last):
		// 尾号可能是版本、年份或章节。原文不动，改用类别后的字母标记会话。
		if n > 26 {
			return ""
		}
		gap = 'Ⓐ' + rune(n-1)
		alt = strings.Replace(title, " ", string(gap), 1)
	case room >= len(suffix):
		alt = title + suffix
	case room < 0 || n > 50:
		return ""
	case room > 0:
		alt = title + string(circledOrdinal(n))
	default:
		gap = circledOrdinal(n)
		alt = strings.Replace(title, " ", string(gap), 1)
	}
	if titleLayoutFailure(alt, limit, gap).Code != "" {
		return ""
	}
	return alt
}

// Unicode 的带圈数字 1–50 分布在三个不连续的区间。
func circledOrdinal(n int) rune {
	switch {
	case n <= 20:
		return '①' + rune(n-1)
	case n <= 35:
		return '㉑' + rune(n-21)
	default:
		return '㊱' + rune(n-36)
	}
}
