package desktop

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestDurableIngressSerializesOneSession(t *testing.T) {
	var mu sync.Mutex
	seen := []string{}
	backend := Backend{
		InboxEnqueue: func(context.Context, string, string, string, any) (engine.InboxEntry, bool, error) {
			return engine.InboxEntry{Status: engine.InboxReceived}, false, nil
		},
		Enabled: func(context.Context, string) (bool, error) { return true, nil },
		Engine: func(_ context.Context, _ string, body json.RawMessage) (any, error) {
			var f map[string]string
			_ = json.Unmarshal(body, &f)
			mu.Lock()
			seen = append(seen, f["revision"])
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
			return nil, nil
		},
	}
	ingress := startIngress(context.Background(), backend)
	defer ingress.stop()
	for _, rev := range []string{"1", "2"} {
		ingress.add(pendingEvent{key: eventKey{agent: "codex", session: "same", revision: rev}, probe: true, fields: map[string]json.RawMessage{"agent": json.RawMessage(`"codex"`), "sessionId": json.RawMessage(`"same"`), "revision": json.RawMessage(`"` + rev + `"`), "turns": json.RawMessage(`[]`)}})
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0] != "1" || seen[1] != "2" {
		t.Fatalf("order=%v", seen)
	}
}
