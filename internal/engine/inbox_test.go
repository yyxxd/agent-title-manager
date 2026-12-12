package engine

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func TestInboxRetryBackoff(t *testing.T) {
	e, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.cancel()
	e.wg.Wait()
	now := time.Unix(1800000000, 0)
	e.setTestClock(func() time.Time { return now })
	ctx := context.Background()

	for _, tc := range []struct {
		key    string
		delays []int64
	}{
		{"default", []int64{1, 2}},
		{"capped", []int64{1, 2, 4, 8, 16, 32, 64, 128, 256, 256}},
	} {
		t.Run(tc.key, func(t *testing.T) {
			key := InboxKey("codex", "s", tc.key, false)
			if _, _, err := e.EnqueueInbox(ctx, key, "codex", "s", struct{}{}); err != nil {
				t.Fatal(err)
			}
			if tc.key == "capped" {
				if _, err := e.db.Exec(`UPDATE event_inbox SET max_attempts=? WHERE idempotency_key=?`, len(tc.delays)+1, key); err != nil {
					t.Fatal(err)
				}
			}
			for i, seconds := range tc.delays {
				status, err := e.MarkInboxRetry(ctx, key, "external_forward_failed", "", "", tc.key)
				if err != nil || status != InboxRetryableFailed {
					t.Fatalf("attempt %d: status=%s err=%v", i+1, status, err)
				}
				var next int64
				if err := e.db.QueryRow(`SELECT next_retry_at FROM event_inbox WHERE idempotency_key=?`, key).Scan(&next); err != nil {
					t.Fatal(err)
				}
				if delay := next - now.UnixMilli(); delay != seconds*1000 {
					t.Fatalf("attempt %d: delay=%d ms, want %d ms", i+1, delay, seconds*1000)
				}
				now = time.UnixMilli(next - 1)
				if due, err := e.ClaimDueInbox(ctx, 1); err != nil || len(due) != 0 {
					t.Fatalf("claimed before due time: %v, %v", due, err)
				}
				now = time.UnixMilli(next)
				if due, err := e.ClaimDueInbox(ctx, 1); err != nil || len(due) != 1 || due[0].IdempotencyKey != key || due[0].Attempts != i+1 {
					t.Fatalf("claim at due time: %v, %v", due, err)
				}
			}
			status, err := e.MarkInboxRetry(ctx, key, "external_forward_failed", "", "", tc.key)
			if err != nil || status != InboxTerminalFailed {
				t.Fatalf("final attempt: status=%s err=%v", status, err)
			}
			var next sql.NullInt64
			if err := e.db.QueryRow(`SELECT next_retry_at FROM event_inbox WHERE idempotency_key=?`, key).Scan(&next); err != nil || next.Valid {
				t.Fatalf("terminal retry deadline = %v, err=%v", next, err)
			}
			now = now.Add(time.Hour)
			if due, err := e.ClaimDueInbox(ctx, 1); err != nil || len(due) != 0 {
				t.Fatalf("terminal entry reclaimed: %v, %v", due, err)
			}
		})
	}
}

func TestInboxIdempotencyRecoveryAndRetry(t *testing.T) {
	e, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := context.Background()
	key := InboxKey("codex", "s", "r", false)
	one, dup, err := e.EnqueueInbox(ctx, key, "codex", "s", map[string]string{"revision": "r"})
	if err != nil || dup || one.Status != InboxReceived {
		t.Fatalf("first enqueue: %#v %v %v", one, dup, err)
	}
	two, dup, err := e.EnqueueInbox(ctx, key, "codex", "s", map[string]string{"revision": "r"})
	if err != nil || !dup || two.Status != InboxReceived {
		t.Fatalf("duplicate enqueue: %#v %v %v", two, dup, err)
	}
	if err := e.RecoverProcessingInbox(ctx); err != nil {
		t.Fatal(err)
	}
	claimed, err := e.ClaimDueInbox(ctx, 4)
	if err != nil || len(claimed) != 1 || claimed[0].Status != InboxProcessing {
		t.Fatalf("claim: %#v %v", claimed, err)
	}
	again, err := e.ClaimDueInbox(ctx, 4)
	if err != nil || len(again) != 0 {
		t.Fatalf("claimed twice: %#v %v", again, err)
	}
	for i := 0; i < 3; i++ {
		if _, err := e.MarkInboxRetry(ctx, key, "external_failed", "t", "auto", "r"); err != nil {
			t.Fatal(err)
		}
	}
	var status string
	if err := e.db.QueryRow(`SELECT status FROM event_inbox WHERE idempotency_key=?`, key).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != InboxTerminalFailed {
		t.Fatalf("status=%s", status)
	}
}
