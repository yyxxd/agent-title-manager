package engine

import (
	"context"
	"encoding/json"
)

// The callbacks claim at most two leases per page. Select one new sighting
// and one overdue retry when both exist. The actual claim rechecks eligibility.
type recoveryPageKey struct{}
type recoveryPage struct {
	selected   [2]string
	progressed bool
}

func (e *Engine) RunRecoveryPage(ctx context.Context, source SessionSource, items []SessionSighting, page SourceCoverage, after func(context.Context, SourceCoverage)) bool {
	batch := e.recoveryBacklog(ctx, source, items)
	if batch == nil {
		after(ctx, page)
		return false
	}
	after(context.WithValue(ctx, recoveryPageKey{}, batch), page)
	return batch.progressed
}

func (e *Engine) recoveryBacklog(ctx context.Context, source SessionSource, items []SessionSighting) *recoveryPage {
	if len(items) <= 2 || source.Entry != "native" && source.Agent != "claude" && source.Agent != "pi" {
		return nil
	}
	ids := make(map[string]string)
	for _, item := range items {
		if item.Verified && !item.Historical && item.State == "ready" && item.Revision != "" && item.NativeID != "" {
			ids[item.SessionID] = item.Revision
		}
	}
	if len(ids) <= 2 {
		return nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil
	}
	rows, err := e.reader().QueryContext(ctx, `SELECT r.source_session,a.session_id IS NULL FROM json_each(?) p
 JOIN session_registry r ON r.source_id=? AND r.source_session=p.key AND r.revision=p.value
 LEFT JOIN session_recovery_attempts a ON a.source_id=r.source_id AND a.session_id=r.source_session
 AND a.generation=r.generation AND a.revision=r.revision
 WHERE r.historical=0 AND r.verified=1 AND r.state='ready'
 AND (a.session_id IS NULL OR (a.inbox_key='' AND a.done=0 AND a.due<=? AND a.phase IN ('reading','content_pending')))
 ORDER BY a.due,r.id`, string(raw), source.id(), e.now().UnixMilli())
	if err != nil {
		return nil
	}
	defer rows.Close()
	var fresh, due []string
	for rows.Next() {
		var id string
		var newItem bool
		if rows.Scan(&id, &newItem) != nil {
			return nil
		}
		if newItem {
			fresh = append(fresh, id)
		} else {
			due = append(due, id)
		}
	}
	if rows.Err() != nil || len(fresh)+len(due) <= 2 {
		return nil
	}
	if len(fresh) == 0 {
		return &recoveryPage{selected: [2]string{due[0], due[1]}}
	}
	if len(due) == 0 {
		return &recoveryPage{selected: [2]string{fresh[0], fresh[1]}}
	}
	return &recoveryPage{selected: [2]string{fresh[0], due[0]}}
}
