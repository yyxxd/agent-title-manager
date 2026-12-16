package orcasync

import (
	"context"
	"errors"
)

func scanFailure(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "query"
	}
}

// 先按候选会话解析最新回合，再应用时间窗口，避免用旧回合替代仍在等待 Hook 的新回合。
// 外层沿会话索引按游标顺序查日志，让 LIMIT 在访问足够的有效回合后就能停止。
func codexSettlementSQL(since, before int64, after, only string, limit int) (string, []any) {
	filter := "r.session_id COLLATE BINARY > ?1"
	args := []any{after}
	if only != "" {
		filter += " AND r.session_id=?2"
		args = append(args, only)
	}
	return `WITH current_sessions AS MATERIALIZED (
 SELECT r.session_id,CASE WHEN json_extract(r.record_json,'$.providerHandleChain[#-1].handle.transport')='codex-app-server'
 THEN json_extract(r.record_json,'$.providerHandleChain[#-1].handle.nativeId')
 ELSE json_extract(r.record_json,'$.providerHandleChain[#-1].handle.threadId') END AS thread,
 json_extract(r.record_json,'$.accountHome.path') AS account,
 CASE WHEN json_type(r.record_json,'$.lastTurn.at')='integer' THEN json_extract(r.record_json,'$.lastTurn.at') END AS completed
 FROM agent_session_records r WHERE ` + filter + `
 AND length(r.session_id)=36 AND r.session_id NOT GLOB '*[^a-fA-F0-9-]*'
 AND CASE WHEN json_valid(r.record_json) THEN (
 json_extract(r.record_json,'$.schemaVersion')=2
 AND json_extract(r.record_json,'$.sessionId')=r.session_id
 AND json_extract(r.record_json,'$.provider')='codex'
 AND json_extract(r.record_json,'$.location.executionHostId')='local'
 AND json_extract(r.record_json,'$.accountHome.variable')='CODEX_HOME'
 AND ((json_extract(r.record_json,'$.providerHandleChain[#-1].handle.transport')='codex-app-server'
	AND json_extract(r.record_json,'$.providerHandleChain[#-1].handle.agent')='codex')
	OR (json_extract(r.record_json,'$.providerHandleChain[#-1].handle.transport') IS NULL
	AND json_extract(r.record_json,'$.providerHandleChain[#-1].handle.provider')='codex'))
 AND json_extract(r.record_json,'$.lastTurn.state')='settled'
 AND json_extract(r.record_json,'$.lastTurn.outcome')='success'
 ) ELSE 0 END
 ), latest AS MATERIALIZED (
 SELECT session_id,thread,account,completed FROM current_sessions WHERE completed IS NOT NULL
 UNION ALL
 SELECT r.session_id,r.thread,r.account,(SELECT MAX(j.turn_completed_at)
 FROM journal_items j WHERE j.session_id=r.session_id AND j.kind='turn' AND j.lifecycle_state='completed')
 FROM current_sessions r WHERE r.completed IS NULL
 )
 SELECT r.session_id,l.thread,j.provider_turn_id,l.account,CAST(j.turn_completed_at AS INTEGER)
 FROM agent_session_records r
 CROSS JOIN latest l ON l.session_id=r.session_id
 CROSS JOIN journal_items j ON r.session_id=j.session_id AND j.turn_completed_at=l.completed
 WHERE ` + filter + `
 AND j.kind='turn' AND j.lifecycle_state='completed' AND j.turn_completed_at>? AND j.turn_completed_at<=?
 AND (j.codex_thread_id IS NULL OR j.codex_thread_id=l.thread)
 AND (j.codex_turn_id IS NULL OR j.codex_turn_id=j.provider_turn_id)
 GROUP BY r.session_id COLLATE BINARY HAVING count(DISTINCT j.provider_turn_id)=1
 ORDER BY r.session_id COLLATE BINARY LIMIT ?`, append(args, since, before, limit)
}
