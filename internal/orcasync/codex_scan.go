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

// Resolve the current turn once per session, not once per historical turn.
// Apply the window after resolving the latest timestamp. An older successful
// turn must never substitute for a newer one inside the hook grace period.
func codexSettlementSQL(since, before int64, after, only string, limit int) (string, []any) {
	filter := "r.session_id COLLATE BINARY > ?"
	args := []any{after}
	if only != "" {
		filter += " AND r.session_id=?"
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
 SELECT r.session_id,r.thread,r.account,MAX(j.turn_completed_at)
 FROM current_sessions r JOIN journal_items j ON j.session_id=r.session_id
 WHERE r.completed IS NULL AND j.kind='turn' AND j.lifecycle_state='completed'
 GROUP BY r.session_id,r.thread,r.account
 )
 SELECT r.session_id,r.thread,j.provider_turn_id,r.account,CAST(j.turn_completed_at AS INTEGER)
 FROM journal_items j JOIN latest r ON r.session_id=j.session_id AND j.turn_completed_at=r.completed
 WHERE j.kind='turn' AND j.lifecycle_state='completed' AND j.turn_completed_at>? AND j.turn_completed_at<=?
 AND (j.codex_thread_id IS NULL OR j.codex_thread_id=r.thread)
 AND (j.codex_turn_id IS NULL OR j.codex_turn_id=j.provider_turn_id)
 GROUP BY r.session_id HAVING count(DISTINCT j.provider_turn_id)=1
 ORDER BY r.session_id COLLATE BINARY LIMIT ?`, append(args, since, before, limit)
}
