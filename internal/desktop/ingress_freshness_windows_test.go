package desktop

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestIngressDoesNotApplyOldNativeObservationAfterRestart(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	before, err := engine.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer before.Close()
	snapshot := func(revision string) json.RawMessage {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"agent": "codex", "sessionId": "fixture", "revision": revision, "currentTitle": "",
			"turns": []any{}, "protectionEpoch": 0,
			"observation": map[string]string{"version": "", "scope": "account"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	var oldFields map[string]json.RawMessage
	if err := json.Unmarshal(snapshot("z-old"), &oldFields); err != nil {
		t.Fatal(err)
	}
	oldKey := engine.SubmissionInboxKey("codex", "fixture", "z-old", false, oldFields)
	if _, _, err := before.EnqueueInbox(ctx, oldKey, "codex", "fixture", oldFields); err != nil {
		t.Fatal(err)
	}
	if got, err := before.ClaimDueInbox(ctx, 1); err != nil || len(got) != 1 {
		t.Fatalf("old work not claimed: %+v %v", got, err)
	}
	if _, err := before.Handle(ctx, "event.submit", snapshot("a-new")); err != nil {
		t.Fatal(err)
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
	for revision, want := range map[string]bool{"z-old": true, "a-new": false} {
		pending, err := after.InboxPending(ctx, "codex", "fixture", revision)
		if err != nil || pending != want {
			t.Fatalf("pending %s = %t, %v, want %t", revision, pending, err, want)
		}
	}
	complete := make(chan string, 1)
	ingress := startIngress(ctx, Backend{
		Enabled:       func(context.Context, string) (bool, error) { return true, nil },
		Engine:        after.Handle,
		InboxClaimDue: after.ClaimDueInbox,
		InboxRetry:    after.MarkInboxRetry,
		InboxUpdate: func(ctx context.Context, key, status, code string, retry bool) error {
			err := after.UpdateInbox(ctx, key, status, code, retry)
			complete <- key
			return err
		},
	})
	defer ingress.stop()
	select {
	case key := <-complete:
		if key != oldKey {
			t.Fatalf("wrong receipt: %q", key)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("inbox did not resume after restart")
	}
	row, duplicate, err := after.EnqueueInbox(ctx, oldKey, "codex", "fixture", oldFields)
	if err != nil || !duplicate || row.Status != engine.InboxTerminalFailed || row.ErrorCode != "stale_observation" {
		t.Fatalf("stale outcome was lost: %+v, duplicate=%t, %v", row, duplicate, err)
	}
	reply, err := after.Handle(ctx, "title.claim", json.RawMessage(`{"agent":"codex","sessionId":"fixture","revision":"a-new","currentTitle":"","sourceScope":"account","nativeWriteProtocol":1}`))
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(reply)
	if err != nil || string(wire) != `{"candidate":null,"status":"kept"}` {
		t.Fatalf("new round was displaced: %s, %v", wire, err)
	}
}
