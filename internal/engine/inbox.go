package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	entry, err := transact(ctx, e.db, func(tx *sql.Tx) (InboxEntry, error) {
		var existing InboxEntry
		err := tx.QueryRowContext(ctx, `SELECT id,idempotency_key,agent,session_id,payload_json,status,attempts,max_attempts,next_retry_at,error_code,observed_title,observed_origin,observed_version,created_at,updated_at FROM event_inbox WHERE idempotency_key=?`, key).
			Scan(&existing.ID, &existing.IdempotencyKey, &existing.Agent, &existing.SessionID, &existing.PayloadJSON, &existing.Status, &existing.Attempts, &existing.MaxAttempts, &existing.NextRetryAt, &existing.ErrorCode, &existing.ObservedTitle, &existing.ObservedOrigin, &existing.ObservedVersion, &existing.CreatedAt, &existing.UpdatedAt)
		if err == nil {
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
	duplicate := entry.Status != InboxReceived
	return entry, duplicate, nil
}

func (e *Engine) UpdateInbox(ctx context.Context, key, status, errorCode string, retry bool) error {
	if key == "" || !validInboxStatus(status) {
		return errors.New("inbox 状态无效")
	}
	now := e.now().UnixMilli()
	var next any
	if retry {
		next = now + int64(time.Second)
	}
	_, err := e.db.ExecContext(ctx, `UPDATE event_inbox SET status=?,attempts=attempts+CASE WHEN ? THEN 1 ELSE 0 END,next_retry_at=?,error_code=?,updated_at=? WHERE idempotency_key=?`, status, retry, next, errorCode, now, key)
	return err
}

func validInboxStatus(s string) bool {
	switch s {
	case InboxReceived, InboxQueued, InboxProcessing, InboxApplied, InboxSkippedProtected, InboxRetryableFailed, InboxTerminalFailed:
		return true
	}
	return false
}
