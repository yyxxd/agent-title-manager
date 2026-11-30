package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	InboxReceived         = "received"
	InboxQueued           = "queued"
	InboxProcessing       = "processing"
	InboxApplied          = "applied"
	InboxSkippedProtected = "skipped_protected"
	InboxRetryableFailed  = "retryable_failed"
	InboxTerminalFailed   = "terminal_failed"
)

type InboxEntry struct {
	ID                                                  int64 `json:"id"`
	IdempotencyKey, Agent, SessionID, Status, ErrorCode string
	PayloadJSON                                         []byte
	Attempts, MaxAttempts                               int
	NextRetryAt                                         *int64
	ObservedTitle, ObservedOrigin, ObservedVersion      string
	CreatedAt, UpdatedAt                                int64
}

func InboxKey(agent, session, revision string, nativeOnly bool) string {
	s := agent + "\x00" + session + "\x00" + revision
	if nativeOnly {
		s += "\x00native"
	}
	d := sha256.Sum256([]byte(s))
	return hex.EncodeToString(d[:])
}

func (e *Engine) EnqueueInbox(ctx context.Context, key, agent, session string, payload any) (InboxEntry, bool, error) {
	if key == "" || !validKey(agent, session) {
		return InboxEntry{}, false, errors.New("inbox 参数无效")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return InboxEntry{}, false, err
	}
	now := e.now().UnixMilli()
	duplicate := false
	entry, err := transact(ctx, e.db, func(tx *sql.Tx) (InboxEntry, error) {
		var existing InboxEntry
		err := tx.QueryRowContext(ctx, `SELECT id,idempotency_key,agent,session_id,payload_json,status,attempts,max_attempts,next_retry_at,error_code,observed_title,observed_origin,observed_version,created_at,updated_at FROM event_inbox WHERE idempotency_key=?`, key).
			Scan(&existing.ID, &existing.IdempotencyKey, &existing.Agent, &existing.SessionID, &existing.PayloadJSON, &existing.Status, &existing.Attempts, &existing.MaxAttempts, &existing.NextRetryAt, &existing.ErrorCode, &existing.ObservedTitle, &existing.ObservedOrigin, &existing.ObservedVersion, &existing.CreatedAt, &existing.UpdatedAt)
		if err == nil {
			duplicate = true
			return existing, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return InboxEntry{}, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`, key, agent, session, body, InboxReceived, now, now)
		if err != nil {
			return InboxEntry{}, err
		}
		return InboxEntry{IdempotencyKey: key, Agent: agent, SessionID: session, PayloadJSON: body, Status: InboxReceived, MaxAttempts: 3, CreatedAt: now, UpdatedAt: now}, nil
	})
	if err != nil {
		return InboxEntry{}, false, err
	}
	return entry, duplicate, nil
}

func (e *Engine) UpdateInbox(ctx context.Context, key, status, errorCode string, retry bool) error {
	if key == "" || !validInboxStatus(status) {
		return errors.New("inbox 状态无效")
	}
	if retry {
		_, err := e.MarkInboxRetry(ctx, key, errorCode, "", "", "")
		return err
	}
	now := e.now().UnixMilli()
	_, err := e.db.ExecContext(ctx, `UPDATE event_inbox SET status=?,next_retry_at=NULL,error_code=?,updated_at=? WHERE idempotency_key=?`, status, errorCode, now, key)
	return err
}

func (e *Engine) MarkInboxRetry(ctx context.Context, key, errorCode, title, origin, version string) (string, error) {
	if key == "" || errorCode == "" {
		return "", errors.New("inbox retry 参数无效")
	}
	now := e.now().UnixMilli()
	var status string
	err := transactVoid(ctx, e.db, func(tx *sql.Tx) error {
		var attempts, max int
		if err := tx.QueryRowContext(ctx, `SELECT attempts,max_attempts FROM event_inbox WHERE idempotency_key=?`, key).Scan(&attempts, &max); err != nil {
			return err
		}
		attempts++
		status = InboxRetryableFailed
		var next any = now + int64(time.Second)*int64(1<<min(attempts-1, 8))
		if attempts >= max {
			status, next = InboxTerminalFailed, nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE event_inbox SET status=?,attempts=?,next_retry_at=?,error_code=?,observed_title=?,observed_origin=?,observed_version=?,updated_at=? WHERE idempotency_key=?`, status, attempts, next, errorCode, title, origin, version, now, key)
		return err
	})
	return status, err
}

func (e *Engine) RecoverProcessingInbox(ctx context.Context) error {
	_, err := e.db.ExecContext(ctx, `UPDATE event_inbox SET status='queued',updated_at=? WHERE status IN ('processing','received')`, e.now().UnixMilli())
	return err
}

func (e *Engine) ClaimDueInbox(ctx context.Context, limit int) ([]InboxEntry, error) {
	if limit <= 0 || limit > 64 {
		return nil, fmt.Errorf("inbox limit 无效")
	}
	now := e.now().UnixMilli()
	return transact(ctx, e.db, func(tx *sql.Tx) ([]InboxEntry, error) {
		rows, err := tx.QueryContext(ctx, `SELECT id,idempotency_key,agent,session_id,payload_json,status,attempts,max_attempts,next_retry_at,error_code,observed_title,observed_origin,observed_version,created_at,updated_at FROM event_inbox WHERE status IN ('received','queued','retryable_failed') AND (next_retry_at IS NULL OR next_retry_at<=?) ORDER BY created_at LIMIT ?`, now, limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var entries []InboxEntry
		for rows.Next() {
			var x InboxEntry
			if err := rows.Scan(&x.ID, &x.IdempotencyKey, &x.Agent, &x.SessionID, &x.PayloadJSON, &x.Status, &x.Attempts, &x.MaxAttempts, &x.NextRetryAt, &x.ErrorCode, &x.ObservedTitle, &x.ObservedOrigin, &x.ObservedVersion, &x.CreatedAt, &x.UpdatedAt); err != nil {
				return nil, err
			}
			entries = append(entries, x)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		for i, x := range entries {
			result, err := tx.ExecContext(ctx, `UPDATE event_inbox SET status='processing',updated_at=? WHERE id=? AND status IN ('received','queued','retryable_failed')`, now, x.ID)
			if err != nil {
				return nil, err
			}
			changed, err := result.RowsAffected()
			if err != nil {
				return nil, err
			}
			if changed != 1 {
				continue
			}
			entries[i].Status = InboxProcessing
		}
		return entries, nil
	})
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func validInboxStatus(s string) bool {
	switch s {
	case InboxReceived, InboxQueued, InboxProcessing, InboxApplied, InboxSkippedProtected, InboxRetryableFailed, InboxTerminalFailed:
		return true
	}
	return false
}
