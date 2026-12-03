package engine

import (
	"context"
	"errors"
)

func normalizeRecordRequest(p listRequest) listRequest {
	if p.Agent == "" && (p.Filter == "codex" || p.Filter == "claude" || p.Filter == "antigravity" || p.Filter == "pi") {
		p.Agent, p.Filter = p.Filter, "all"
	}
	return p
}

func (e *Engine) recordCounts(ctx context.Context, p listRequest) (recordCounts, error) {
	p = normalizeRecordRequest(p)
	if p.Grouped {
		p.Limit = 1
		list, err := e.records(ctx, p, false)
		return list.Counts, err
	}
	if len(p.Query) > 2048 || (p.Agent != "" && !validAgent.MatchString(p.Agent)) {
		return recordCounts{}, errors.New("记录筛选参数无效")
	}
	readCtx, cancel := readContext(ctx)
	defer cancel()
	where, args := recordSearch(p.Query)
	if p.Agent != "" {
		where += " AND e.agent=?"
		args = append(args, p.Agent)
	}
	var result recordCounts
	err := e.reader().QueryRowContext(readCtx, `SELECT COUNT(*),COUNT(*) FILTER (WHERE `+recordUnread+`),COUNT(*) FILTER (WHERE `+recordAttention+`),
		COUNT(*) FILTER (WHERE e.status='failed'),COUNT(*) FILTER (WHERE e.sync_status='failed'),COUNT(*) FILTER (WHERE `+recordAdoptable+`) FROM events e`+where, args...).
		Scan(&result.Total, &result.Unread, &result.Attention, &result.Failed, &result.SyncFailed, &result.Protected)
	return result, err
}

func (e *Engine) markRecordsRead(ctx context.Context) (accepted, error) {
	result, err := e.db.ExecContext(ctx, `UPDATE events AS e SET reminder_read=1 WHERE `+recordUnread)
	if err != nil {
		return accepted{}, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return accepted{}, err
	}
	if affected > 0 {
		e.notifyChange("records.markRead")
	}
	return accepted{Accepted: true}, nil
}
