package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestIngressRecoversUUIDBacklogAfterRestart(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	before, err := engine.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer before.Close()

	const backlog = 106
	for n := range backlog {
		revision := fmt.Sprintf("019d2e30-dca9-7425-a382-%012x", n)
		payload := map[string]any{"agent": "codex", "sessionId": "fixture", "surface": "cli",
			"revision": revision, "turnId": revision, "currentTitle": "", "turns": []any{}}
		key := engine.InboxKey("codex", "fixture", revision, false)
		if _, duplicate, err := before.EnqueueInbox(ctx, key, "codex", "fixture", payload); err != nil || duplicate {
			t.Fatalf("seed %d: duplicate=%v err=%v", n, duplicate, err)
		}
	}
	if claimed, err := before.ClaimDueInbox(ctx, 1); err != nil || len(claimed) != 1 {
		t.Fatalf("claim before restart: %v, %v", claimed, err)
	}
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}

	after, err := engine.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer after.Close()
	if err := after.RecoverProcessingInbox(ctx); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	applied := make(chan string, backlog)
	backend := Backend{
		Enabled:       func(context.Context, string) (bool, error) { return true, nil },
		InboxEnqueue:  after.EnqueueInbox,
		InboxClaimDue: after.ClaimDueInbox,
		InboxRetry:    after.MarkInboxRetry,
		InboxUpdate: func(ctx context.Context, key, status, errorCode string, retry bool) error {
			err := after.UpdateInbox(ctx, key, status, errorCode, retry)
			if err == nil && status == engine.InboxApplied {
				applied <- key
			}
			return err
		},
		Engine: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			if calls.Add(1) == 1 {
				return nil, errors.New("fixture: ingress backend unavailable")
			}
			return after.Handle(ctx, method, params)
		},
	}
	ingress := startIngress(ctx, backend)
	defer ingress.stop()

	// Bound the whole replay separately from a stall. The shared Windows race
	// runner can still be forwarding a same-session backlog at 30 seconds.
	deadline := time.NewTimer(3 * time.Minute)
	defer deadline.Stop()
	stalled := time.NewTimer(45 * time.Second)
	defer stalled.Stop()
	seen := make(map[string]bool, backlog)
	for len(seen) < backlog {
		select {
		case key := <-applied:
			if seen[key] {
				t.Fatalf("applied twice: %s", key)
			}
			seen[key] = true
			stalled.Reset(45 * time.Second)
		case <-stalled.C:
			t.Fatalf("backlog stopped progressing: applied %d/%d, forwarded %d times", len(seen), backlog, calls.Load())
		case <-deadline.C:
			t.Fatalf("applied %d/%d after restart, forwarded %d times", len(seen), backlog, calls.Load())
		}
	}
	for key := range seen {
		entry, dup, err := after.EnqueueInbox(ctx, key, "codex", "fixture", struct{}{})
		if err != nil || !dup || entry.Status != engine.InboxApplied {
			t.Fatalf("stored state on repeat: status=%q duplicate=%v err=%v", entry.Status, dup, err)
		}
	}
	if total := calls.Load(); total != backlog+1 {
		t.Fatalf("forwarded %d times, want %d", total, backlog+1)
	}
}
