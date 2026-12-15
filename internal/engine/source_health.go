package engine

import (
	"context"
	"database/sql"
	"errors"
)

func validRegistryReason(reason string) bool {
	switch reason {
	case "", "source_unavailable", "permission_denied", "timeout", "format_changed", "identity_conflict",
		"path_unverified", "content_pending", "cancelled", "provider_failed", "manual_lock", "legacy_unverified",
		"write_unconfirmed", "backlog":
		return true
	default:
		return false
	}
}

func ensureSessionSource(ctx context.Context, q queryer, source SessionSource) error {
	_, err := q.ExecContext(ctx, `INSERT INTO session_sources(source_id,agent,entry,scope) VALUES(?,?,?,?)
		ON CONFLICT(source_id) DO NOTHING`, source.id(), source.Agent, source.Entry, source.Scope)
	return err
}

type sessionSourceHealth struct {
	SourceID            string `json:"sourceId"`
	Agent               string `json:"agent"`
	Entry               string `json:"entry"`
	Status              string `json:"status"`
	CheckpointVersion   int64  `json:"checkpointVersion"`
	LastSuccessAt       int64  `json:"lastSuccessAt"`
	LastFailureAt       int64  `json:"lastFailureAt"`
	ConsecutiveFailures int    `json:"consecutiveFailures"`
	Reason              string `json:"reason"`
	NextRetryAt         int64  `json:"nextRetryAt"`
	AlertKey            string `json:"alertKey"`
	Pending             int    `json:"pending"`
	OldestPendingAt     int64  `json:"oldestPendingAt"`
}

func saveSourceCoverage(ctx context.Context, tx *sql.Tx, id string, p SourceCoverage, now int64) (string, error) {
	var recovered string
	if err := tx.QueryRowContext(ctx, `SELECT alert_key FROM session_sources WHERE source_id=?`, id).Scan(&recovered); err != nil {
		return "", err
	}
	result, err := tx.ExecContext(ctx, `UPDATE session_sources SET checkpoint=?,checkpoint_version=checkpoint_version+1,
		last_success=CASE WHEN ? THEN ? ELSE last_success END,
		consecutive_failures=CASE WHEN ? THEN 0 ELSE consecutive_failures END,
		reason=CASE WHEN ? THEN '' ELSE reason END,next_retry=CASE WHEN ? THEN 0 ELSE next_retry END,
		alert_key=CASE WHEN ? THEN '' ELSE alert_key END
		WHERE source_id=? AND checkpoint_version=?`, p.Checkpoint, p.Finished, now, p.Finished, p.Finished, p.Finished, p.Finished, id, p.Version)
	if err != nil {
		return "", err
	}
	count, err := result.RowsAffected()
	if count == 0 {
		return "", ErrRegistrationStale
	}
	if p.Finished && recovered != "" {
		return "records.source.recovered", err
	}
	return "session.observe", err
}

// SessionSourceCheckpoint also lets a scanner register an empty source before its first page.
func (e *Engine) SessionSourceCheckpoint(ctx context.Context, source SessionSource) (SourceCoverage, error) {
	var p SourceCoverage
	if !source.valid() {
		return p, errors.New("会话来源无效")
	}
	if err := ensureSessionSource(ctx, e.db, source); err != nil {
		return p, err
	}
	err := e.db.QueryRowContext(ctx, `UPDATE session_sources SET started_at=CASE WHEN started_at=0 THEN ? ELSE started_at END,disabled=0
		WHERE source_id=? RETURNING checkpoint_version,checkpoint,started_at`, e.now().UnixMilli(), source.id()).
		Scan(&p.Version, &p.Checkpoint, &p.StartedAt)
	return p, err
}

func (e *Engine) DisableSessionSource(ctx context.Context, source SessionSource) error {
	_, err := e.db.ExecContext(ctx, `UPDATE session_sources SET disabled=1 WHERE source_id=? AND disabled=0`, source.id())
	return err
}

// ReportSessionSourceFailure records an allowlisted reason, never a raw host error.
func (e *Engine) ReportSessionSourceFailure(ctx context.Context, source SessionSource, version int64, reason string, nextRetry int64) error {
	if !source.valid() || version < 0 || reason == "" || !validRegistryReason(reason) || nextRetry < 0 {
		return errors.New("会话来源错误状态无效")
	}
	notify, err := transact(ctx, e.db, func(tx *sql.Tx) (bool, error) {
		if err := ensureSessionSource(ctx, tx, source); err != nil {
			return false, err
		}
		var count int
		var alert string
		err := tx.QueryRowContext(ctx, `SELECT consecutive_failures,alert_key FROM session_sources
			WHERE source_id=? AND checkpoint_version=?`, source.id(), version).Scan(&count, &alert)
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrRegistrationStale
		}
		if err != nil {
			return false, err
		}
		nextAlert := alert
		if count >= 1 || reason == "format_changed" || reason == "identity_conflict" || reason == "path_unverified" {
			nextAlert = DigestTitle(source.id() + ":" + reason)
		}
		_, err = tx.ExecContext(ctx, `UPDATE session_sources SET last_failure=?,consecutive_failures=consecutive_failures+1,
			reason=?,next_retry=?,alert_key=?,checkpoint_version=checkpoint_version+1 WHERE source_id=?`,
			e.now().UnixMilli(), reason, nextRetry, nextAlert, source.id())
		return nextAlert != "" && nextAlert != alert, err
	})
	if err == nil && notify {
		e.notifyChange("records.source.alert")
	}
	return err
}

func (e *Engine) sessionSourcesHealth(ctx context.Context) ([]sessionSourceHealth, error) {
	ctx, cancel := readContext(ctx)
	defer cancel()
	rows, err := e.reader().QueryContext(ctx, `SELECT s.source_id,s.agent,s.entry,
		CASE WHEN disabled=1 THEN 'disabled' WHEN alert_key<>'' THEN 'alert' WHEN consecutive_failures>0 THEN 'degraded'
			WHEN last_success=0 THEN 'waiting' ELSE 'healthy' END,
		checkpoint_version,last_success,last_failure,consecutive_failures,s.reason,next_retry,alert_key,
		count(r.id),coalesce(min(r.first_seen),0)
		FROM session_sources s LEFT JOIN session_registry r ON r.source_id=s.source_id
		AND r.state IN ('discovered','awaiting_content','identity_unverified','format_error')
		GROUP BY s.source_id ORDER BY s.agent,s.entry,s.source_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []sessionSourceHealth{}
	for rows.Next() {
		var h sessionSourceHealth
		if err := rows.Scan(&h.SourceID, &h.Agent, &h.Entry, &h.Status, &h.CheckpointVersion, &h.LastSuccessAt, &h.LastFailureAt,
			&h.ConsecutiveFailures, &h.Reason, &h.NextRetryAt, &h.AlertKey, &h.Pending, &h.OldestPendingAt); err != nil {
			return nil, err
		}
		items = append(items, h)
	}
	return items, rows.Err()
}
