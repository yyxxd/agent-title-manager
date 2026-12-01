package orcasync

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestRecordNameCacheIsNonBlockingAndSingleflight(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	changed := make(chan map[string]engine.RecordName, 1)
	c := NewRecordNameCache(func(ctx context.Context, keys []engine.RecordIdentity) map[string]engine.RecordName {
		calls.Add(1)
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return map[string]engine.RecordName{"session": {Kind: "project", Name: "Demo"}}
	}, time.Minute, func(names map[string]engine.RecordName) { changed <- names })
	defer c.Close()
	key := []engine.RecordIdentity{{Agent: "codex", OrcaID: "session"}}
	start := time.Now()
	if got := c.CachedRecordNames(t.Context(), key); len(got) != 0 || time.Since(start) > 50*time.Millisecond {
		t.Fatalf("cache miss blocked: %+v", got)
	}
	for i := 0; i < 8; i++ {
		_ = c.CachedRecordNames(t.Context(), key)
	}
	<-started
	if calls.Load() != 1 {
		t.Fatalf("singleflight calls=%d", calls.Load())
	}
	close(release)
	select {
	case got := <-changed:
		if got["session"].Name != "Demo" {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("refresh callback missing")
	}
	start = time.Now()
	got := c.CachedRecordNames(t.Context(), key)
	if got["session"].Name != "Demo" || time.Since(start) > 50*time.Millisecond {
		t.Fatalf("cache hit slow: %+v", got)
	}
}

func TestRecordNamesGateIsIndependentPerAgent(t *testing.T) {
	i := Integration{Enabled: alwaysEnabled, run: func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] == "agent" {
			return []byte(`{"ok":true,"result":{"agents":[{"orcaSessionId":"orca_session_id:a","agent":"codex","hostId":"local","repo":"A"},{"orcaSessionId":"orca_session_id:b","agent":"claude","hostId":"local","repo":"B"}]}}`), nil
		}
		return []byte(`{"ok":true,"result":{"bots":[]}}`), nil
	}}
	got := i.RecordNames(t.Context(), []engine.RecordIdentity{{Agent: "codex", OrcaID: "a"}, {Agent: "claude", OrcaID: "b"}})
	if got["a"].Name != "A" || got["b"].Name != "B" {
		t.Fatalf("names=%+v", got)
	}
}
