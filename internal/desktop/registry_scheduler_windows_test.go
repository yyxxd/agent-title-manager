package desktop

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestRegistrySchedulerRunsAtStartupAndConsumesManualRequest(t *testing.T) {
	e, err := engine.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scope := strings.Repeat("e", 64)
	id := engine.SessionSource{Agent: "codex", Entry: "native", Scope: scope}
	var ready atomic.Bool
	attempted := make(chan struct{}, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		RunRegistrySources(ctx, e, []RegistrySource{{
			Identity: id, Enabled: func(context.Context) (bool, error) { return true, nil },
			ReadPage: func(context.Context, engine.SourceCoverage) ([]engine.SessionSighting, string, error) {
				select {
				case attempted <- struct{}{}:
				default:
				}
				if !ready.Load() {
					return nil, "", os.ErrPermission
				}
				return []engine.SessionSighting{{SessionID: "found", State: "awaiting_content"}}, "", nil
			},
		}})
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-attempted:
	case <-time.After(3 * time.Second):
		t.Fatal("no startup scan")
	}
	ready.Store(true)
	sourceID := engine.DigestTitle("codex\x00native\x00" + scope)
	raw := json.RawMessage(`{"sourceId":"` + sourceID + `"}`)
	out, err := e.Handle(ctx, "records.reconcile", raw)
	if err != nil {
		t.Fatal(err)
	}
	req := out.(engine.SessionReconcile)
	deadline := time.After(4 * time.Second)
	for {
		out, err := e.Handle(ctx, "records.reconcile.status", json.RawMessage(`{"requestId":"`+req.RequestID+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		if out.(engine.SessionReconcile).Status == "completed" {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("manual request not consumed: %+v", out)
		case <-time.After(10 * time.Millisecond):
		}
	}
	out, err = e.Handle(ctx, "records.sessions.list", json.RawMessage(`{"sourceId":"`+sourceID+`"}`))
	wire, _ := json.Marshal(out)
	if err != nil || !strings.Contains(string(wire), `"state":"awaiting_content"`) {
		t.Fatalf("scan did not persist the item: %s %v", wire, err)
	}
}
