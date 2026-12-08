package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestDurableIngressSerializesOneSession(t *testing.T) {
	var mu sync.Mutex
	seen := []string{}
	started, release := make(chan struct{}), make(chan struct{})
	var startedOnce, releaseOnce sync.Once
	backend := Backend{
		InboxEnqueue: func(context.Context, string, string, string, any) (engine.InboxEntry, bool, error) {
			return engine.InboxEntry{Status: engine.InboxReceived}, false, nil
		},
		Enabled: func(context.Context, string) (bool, error) { return true, nil },
		Engine: func(_ context.Context, _ string, body json.RawMessage) (any, error) {
			var submitted struct {
				Revision string `json:"revision"`
			}
			if err := json.Unmarshal(body, &submitted); err != nil {
				return nil, err
			}
			if submitted.Revision == "1" {
				startedOnce.Do(func() { close(started) })
				<-release
			}
			mu.Lock()
			seen = append(seen, submitted.Revision)
			mu.Unlock()
			return nil, nil
		},
	}
	ingress := startIngress(context.Background(), backend)
	var stopOnce sync.Once
	drain := func() {
		releaseOnce.Do(func() { close(release) })
		stopOnce.Do(ingress.stop)
	}
	defer drain()
	first := ingressFixtureEvent("1")
	if queued, duplicate, err := ingress.add(first); !queued || duplicate || err != nil {
		t.Fatalf("initial enqueue: %v %v %v", queued, duplicate, err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first revision did not start")
	}
	if queued, duplicate, err := ingress.add(first); !queued || !duplicate || err != nil {
		t.Fatalf("duplicate enqueue: %v %v %v", queued, duplicate, err)
	}
	if queued, duplicate, err := ingress.add(ingressFixtureEvent("2")); !queued || duplicate || err != nil {
		t.Fatalf("next revision enqueue: %v %v %v", queued, duplicate, err)
	}
	drain()
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0] != "1" || seen[1] != "2" {
		t.Fatalf("order=%v", seen)
	}
}

func TestIngressFailureDoesNotLogSensitiveValues(t *testing.T) {
	const title, conversation, path, credential = "private-title", "private-turn", "C:/private/session", "private-credential"
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })
	backend := Backend{
		Enabled: func(context.Context, string) (bool, error) { return true, nil },
		Engine: func(context.Context, string, json.RawMessage) (any, error) {
			return nil, errors.New(strings.Join([]string{title, conversation, path, credential}, " "))
		},
	}
	ingress := startIngress(t.Context(), backend)
	queued, _, err := ingress.add(ingressFixtureEvent("1"))
	ingress.stop()
	if err != nil || !queued || !strings.Contains(output.String(), "ingress forward failed: session_hash=") {
		t.Fatalf("expected a recorded ingress error: queued=%v err=%v log=%q", queued, err, output.String())
	}
	for _, value := range []string{title, conversation, path, credential} {
		if strings.Contains(output.String(), value) {
			t.Fatal("ingress failure leaked the error contents")
		}
	}
}

func ingressFixtureEvent(revision string) pendingEvent {
	return pendingEvent{
		key: eventKey{agent: "codex", session: "same", revision: revision}, probe: true,
		fields: map[string]json.RawMessage{
			"agent": json.RawMessage(`"codex"`), "sessionId": json.RawMessage(`"same"`),
			"revision": json.RawMessage(`"` + revision + `"`), "turns": json.RawMessage(`[]`),
		},
	}
}
