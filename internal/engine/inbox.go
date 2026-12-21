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

func observationInboxKey(agent, session, revision string, nativeOnly bool, observation *eventObservation, epoch *int64) string {
	key := InboxKey(agent, session, revision, nativeOnly)
	if observation == nil || nativeOnly || epoch == nil {
		return key
	}
	return InboxKey(agent, session, fmt.Sprintf("%s\x00%s\x00%s\x00%d", key, observation.Version, observation.Scope, *epoch), false)
}

func SubmissionInboxKey(agent, session, revision string, nativeOnly bool, fields map[string]json.RawMessage) string {
	var observation *eventObservation
	var epoch *int64
	if json.Unmarshal(fields["observation"], &observation) != nil || json.Unmarshal(fields["protectionEpoch"], &epoch) != nil {
		return InboxKey(agent, session, revision, nativeOnly)
	}
	return observationInboxKey(agent, session, revision, nativeOnly, observation, epoch)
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
		if c := e.canary; c != nil {
			if err := c.checkEnqueue(ctx, tx, agent, session, body); err != nil {
				return InboxEntry{}, err
			}
			key = c.inboxKey()
		}
		if p, _ := registrySubmissionFromJSON(body); p.Token != "" {
			if e.canary != nil {
				return InboxEntry{}, ErrCanaryWriteBlocked
			}
			key, err = linkRegistrySubmission(ctx, tx, agent, session, p)
			if err != nil {
				return InboxEntry{}, err
			}
		}
		var existing InboxEntry
		var historical bool
		read := func() error {
			return tx.QueryRowContext(ctx, `SELECT id,idempotency_key,agent,session_id,payload_json,status,attempts,max_attempts,next_retry_at,error_code,observed_title,observed_origin,observed_version,created_at,updated_at,
				id<=(SELECT last_inbox_id FROM ingress_cutover WHERE id=1) FROM event_inbox WHERE idempotency_key=?`, key).
				Scan(&existing.ID, &existing.IdempotencyKey, &existing.Agent, &existing.SessionID, &existing.PayloadJSON, &existing.Status, &existing.Attempts, &existing.MaxAttempts, &existing.NextRetryAt, &existing.ErrorCode, &existing.ObservedTitle, &existing.ObservedOrigin, &existing.ObservedVersion, &existing.CreatedAt, &existing.UpdatedAt, &historical)
		}
		err := read()
		if err == nil && historical && existing.Status != InboxApplied && existing.Status != InboxSkippedProtected {
			// A live observation of the same revision must not inherit a
			// historical retry deadline or overwrite its evidence.
			key = "live:" + key
			err = read()
		}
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
	return updateInbox(ctx, e.db, key, status, errorCode, e.now().UnixMilli())
}

func updateInbox(ctx context.Context, q queryer, key, status, errorCode string, now int64) error {
	res, err := q.ExecContext(ctx, `UPDATE event_inbox SET status=?,next_retry_at=NULL,error_code=?,updated_at=?
		WHERE idempotency_key=? AND status IN ('received','queued','processing')`, status, errorCode, now, key)
	if err == nil && status == InboxSkippedProtected && errorCode == orcaWriterUnverified {
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 1 {
			return scheduleWriterProbe(ctx, q, key, now)
		}
	}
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
		if err := tx.QueryRowContext(ctx, `SELECT attempts,max_attempts,status FROM event_inbox WHERE idempotency_key=?`, key).Scan(&attempts, &max, &status); err != nil {
			return err
		}
		if status != InboxReceived && status != InboxQueued && status != InboxProcessing && status != InboxRetryableFailed {
			return nil
		}
		attempts++
		status = InboxRetryableFailed
		delay := time.Second * time.Duration(1<<min(attempts-1, 8))
		var next any = now + delay.Milliseconds()
		if attempts >= max {
			status, next = InboxTerminalFailed, nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE event_inbox SET status=?,attempts=?,next_retry_at=?,error_code=?,observed_title=?,observed_origin=?,observed_version=?,updated_at=? WHERE idempotency_key=?`, status, attempts, next, errorCode, title, origin, version, now, key)
		return err
	})
	return status, err
}

func (e *Engine) RecoverProcessingInbox(ctx context.Context) error {
	now := e.now().UnixMilli()
	return transactVoid(ctx, e.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE event_inbox SET status='queued',updated_at=?
		WHERE id>(SELECT last_inbox_id FROM ingress_cutover WHERE id=1) AND status IN ('processing','received')
		AND idempotency_key NOT GLOB 'canary-*'`, now)
		if err != nil {
			return err
		}
		// Older databases did not schedule a protected Hook. Do not move a
		// surviving deadline earlier when restarting the service.
		_, err = tx.ExecContext(ctx, `UPDATE event_inbox SET next_retry_at=? WHERE next_retry_at IS NULL AND `+pendingHook, now)
		return err
	})
}

type inboxScopeKey struct{}

// WithInboxScope 仅缩小待处理查询范围，不能用作写入授权。
func WithInboxScope(ctx context.Context, scope string) context.Context {
	return context.WithValue(ctx, inboxScopeKey{}, scope)
}

func (e *Engine) InboxPending(ctx context.Context, agent, session, revision string) (bool, error) {
	scope, scoped := ctx.Value(inboxScopeKey{}).(string)
	var pending bool
	err := e.reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM event_inbox ix
		WHERE agent=? AND session_id=? AND id>(SELECT last_inbox_id FROM ingress_cutover WHERE id=1)
		AND status IN ('received','queued','processing','retryable_failed')
		AND (?='' OR CASE WHEN json_valid(payload_json) THEN json_extract(payload_json,'$.revision') END=?)
		AND (NOT ? OR `+registryInboxScope+`=?))`,
		agent, session, revision, revision, scoped, scope).Scan(&pending)
	return pending, err
}

func (e *Engine) ClaimDueInbox(ctx context.Context, limit int) ([]InboxEntry, error) {
	if limit <= 0 || limit > 64 {
		return nil, fmt.Errorf("inbox limit 无效")
	}
	now := e.now().UnixMilli()
	return transact(ctx, e.db, func(tx *sql.Tx) ([]InboxEntry, error) {
		key := ""
		if c := e.canary; c != nil {
			if c.model == nil || !c.live() {
				return nil, nil
			}
			if ok, err := c.binding(ctx, tx); !ok || err != nil {
				return nil, err
			}
			key = c.inboxKey()
		} else if _, err := tx.ExecContext(ctx, `UPDATE event_inbox SET status='terminal_failed',
			error_code=CASE WHEN error_code='' THEN 'historical_snapshot_unverified' ELSE 'historical_snapshot_unverified:'||error_code END
			WHERE id<=(SELECT last_inbox_id FROM ingress_cutover WHERE id=1)
			AND idempotency_key NOT GLOB 'canary-*'
			AND status IN ('received','queued','processing','retryable_failed') AND (next_retry_at IS NULL OR next_retry_at<=?)`, now); err != nil {
			return nil, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,idempotency_key,agent,session_id,payload_json,status,attempts,max_attempts,next_retry_at,error_code,observed_title,observed_origin,observed_version,created_at,updated_at FROM event_inbox
			WHERE (status IN ('received','queued','retryable_failed') OR (status='skipped_protected' AND next_retry_at IS NOT NULL))
            AND (next_retry_at IS NULL OR next_retry_at<=?)
			AND (idempotency_key=? OR (?='' AND idempotency_key NOT GLOB 'canary-*'))
			ORDER BY created_at,id LIMIT ?`, now, key, key, limit)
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
		claimed := entries[:0]
		for _, x := range entries {
			if x.Status == InboxSkippedProtected {
				ok, err := claimWriterProbe(ctx, tx, x.ID, now)
				if err != nil {
					return nil, err
				}
				if ok {
					claimed = append(claimed, x)
				}
				continue
			}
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
			x.Status = InboxProcessing
			claimed = append(claimed, x)
		}
		return claimed, inboxSchedule(ctx, tx, now, key)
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
