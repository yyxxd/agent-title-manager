package orcasync

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestNamesShareOneAuthorizedLocalRosterPerRound(t *testing.T) {
	var calls atomic.Int32
	enabled := map[string]bool{"codex": true, "claude": true}
	i := Integration{Enabled: func(_ context.Context, a string) (bool, error) { return enabled[a], nil }, run: func(_ context.Context, args ...string) ([]byte, error) {
		calls.Add(1)
		if args[0] == "agent" {
			return []byte(`{"ok":true,"result":{"agents":[{"orcaSessionId":"a","hostId":"local","repo":"A","agent":"codex"},{"orcaSessionId":"b","hostId":"local","repo":"B","agent":"claude"}]}}`), nil
		}
		if args[1] == "list" {
			return []byte(`{"ok":true,"result":{"bots":[{"id":"owner","name":"Bot"}]}}`), nil
		}
		return []byte(`{"ok":true,"result":{"chats":[]}}`), nil
	}}
	keys := []engine.RecordIdentity{{Agent: "codex", OrcaID: "a"}, {Agent: "claude", OrcaID: "b"}}
	if got := i.RecordNames(t.Context(), keys); len(got) != 2 || calls.Load() != 3 {
		t.Fatalf("names=%v CLI=%d", got, calls.Load())
	}
	enabled["claude"] = false
	if got := i.RecordNames(t.Context(), keys); len(got) != 1 || got["a"].Name != "A" || calls.Load() != 6 {
		t.Fatalf("cross-round reuse %v CLI=%d", got, calls.Load())
	}
}
