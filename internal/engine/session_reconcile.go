package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
)

type reconcileRequest struct {
	SourceID  string `json:"sourceId"`
	RequestID string `json:"requestId"`
}

type SessionReconcile struct {
	RequestID   string `json:"requestId"`
	SourceID    string `json:"sourceId"`
	Status      string `json:"status"`
	RequestedAt int64  `json:"requestedAt"`
	UpdatedAt   int64  `json:"updatedAt"`
	Reason      string `json:"reason"`
}

func (e *Engine) requestSessionReconcile(ctx context.Context, p reconcileRequest) (SessionReconcile, error) {
	if !registrationScope.MatchString(p.SourceID) {
		return SessionReconcile{}, errors.New("会话来源标识无效")
	}
	now := e.now().UnixMilli()
	prefix := e.reconcileCanaryPrefix()
	result, err := transact(ctx, e.db, func(tx *sql.Tx) (SessionReconcile, error) {
		var present bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_sources WHERE source_id=?)`, p.SourceID).Scan(&present); err != nil {
			return SessionReconcile{}, err
		}
		if !present {
			return SessionReconcile{}, errors.New("会话来源不存在")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_reconciles VALUES(?,?,'queued',?,?,'')
			ON CONFLICT(source_id) WHERE status IN ('queued','running') DO NOTHING`, prefix+rand.Text(), p.SourceID, now, now); err != nil {
			return SessionReconcile{}, err
		}
		return readSessionReconcile(tx.QueryRowContext(ctx, `SELECT request_id,source_id,status,requested_at,updated_at,reason
			FROM session_reconciles WHERE source_id=? AND status IN ('queued','running') AND instr(request_id,?)=1`, p.SourceID, prefix))
	})
	if prefix != "" && errors.Is(err, sql.ErrNoRows) {
		return SessionReconcile{}, ErrCanaryWriteBlocked
	}
	if err == nil {
		e.notifyChange("records.reconcile")
	}
	return result, err
}

func (e *Engine) reconcileCanaryPrefix() string {
	if e.canary != nil {
		return e.canary.eventID + "-"
	}
	return ""
}

func readSessionReconcile(row *sql.Row) (SessionReconcile, error) {
	var result SessionReconcile
	err := row.Scan(&result.RequestID, &result.SourceID, &result.Status, &result.RequestedAt, &result.UpdatedAt, &result.Reason)
	return result, err
}

func (e *Engine) sessionReconcileStatus(ctx context.Context, p reconcileRequest) (SessionReconcile, error) {
	if !registrationID.MatchString(p.RequestID) {
		return SessionReconcile{}, errors.New("对账请求标识无效")
	}
	return readSessionReconcile(e.reader().QueryRowContext(ctx, `SELECT request_id,source_id,status,requested_at,updated_at,reason
		FROM session_reconciles WHERE request_id=?`, p.RequestID))
}

// ClaimSessionReconcile allows only the scanner for this source to consume the request.
func (e *Engine) ClaimSessionReconcile(ctx context.Context, source SessionSource) (SessionReconcile, error) {
	if !source.valid() {
		return SessionReconcile{}, errors.New("会话来源无效")
	}
	return readSessionReconcile(e.db.QueryRowContext(ctx, `UPDATE session_reconciles SET status='running',updated_at=?
		WHERE source_id=? AND status='queued' AND instr(request_id,?)=1 RETURNING request_id,source_id,status,requested_at,updated_at,reason`,
		e.now().UnixMilli(), source.id(), e.reconcileCanaryPrefix()))
}

func (e *Engine) FinishSessionReconcile(ctx context.Context, source SessionSource, request string, reason string) error {
	if !source.valid() || !registrationID.MatchString(request) || !validRegistryReason(reason) {
		return errors.New("对账结果无效")
	}
	status := "completed"
	if reason != "" {
		status = "failed"
	}
	result, err := e.db.ExecContext(ctx, `UPDATE session_reconciles SET status=?,updated_at=?,reason=?
		WHERE source_id=? AND request_id=? AND status='running' AND instr(request_id,?)=1`,
		status, e.now().UnixMilli(), reason, source.id(), request, e.reconcileCanaryPrefix())
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if count == 0 {
		return ErrRegistrationStale
	}
	if err == nil {
		e.notifyChange("records.reconcile")
	}
	return err
}
