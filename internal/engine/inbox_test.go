package engine

import (
	"context"
	"testing"
)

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
