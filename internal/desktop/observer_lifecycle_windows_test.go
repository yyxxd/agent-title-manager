package desktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/orcasync"
	"github.com/yyxxd/agent-title-manager/internal/pluginmgr"
)

func TestObserverFailureUsesRedactedCategories(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("private path: %w", orcasync.ErrUnsupportedOrcaEntrypoint), "orca_entrypoint_unsupported"},
		{orcasync.ErrOrcaRelease, "orca_release_unsupported"},
		{orcasync.ErrOrcaCapability, "orca_capability_missing"},
		{orcasync.ErrUnverifiedOrcaPeer, "orca_peer_unverified"},
		{fmt.Errorf("private payload: %w", context.DeadlineExceeded), "timeout"},
		{context.Canceled, "canceled"},
		{fs.ErrPermission, "permission_denied"},
		{fs.ErrNotExist, "not_found"},
		{orcasync.ErrUnavailable, "unavailable"},
		{errors.New("private path and payload"), "observer_error"},
	} {
		output.Reset()
		logObserverFailure(observerFailure(tc.err))
		if !strings.HasSuffix(output.String(), "Observer failed: "+tc.want+"\n") || strings.Count(output.String(), "\n") != 1 ||
			strings.Contains(output.String(), "private") {
			t.Errorf("expected one fixed log record with category %q", tc.want)
		}
	}
	output.Reset()
	logObserverFailure(observerFailureKind(255))
	if !strings.HasSuffix(output.String(), "Observer failed: observer_error\n") {
		t.Error("unknown category did not use the fixed fallback")
	}
}

func TestOrcaObserverIdentityBackoff(t *testing.T) {
	for _, err := range []error{orcasync.ErrUnverifiedOrcaPeer, orcasync.ErrUnsupportedOrcaEntrypoint, orcasync.ErrOrcaRelease, orcasync.ErrOrcaCapability} {
		failures := 0
		for _, want := range []int{3, 6, 12, 24, 48, 96, 96} {
			delay, next := observerRetry(fmt.Errorf("wrapped: %w", err), failures)
			if delay != time.Duration(want)*time.Second {
				t.Fatalf("%v: delay %v, want %ds", err, delay, want)
			}
			failures = next
		}
	}
}

func TestObserversFollowRegistrySwitchesAndShutdown(t *testing.T) {
	manager := pluginmgr.New(t.TempDir(), "")
	var agent atomic.Bool
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, stopped, done := make(chan string, 8), make(chan string, 8), make(chan struct{})
	run := func(ctx context.Context, key string) error {
		started <- key
		<-ctx.Done()
		stopped <- key
		return nil
	}
	go func() {
		defer close(done)
		RunObservers(ctx, manager.Changes,
			Observer{Name: "desktop", Select: func(context.Context) (string, error) {
				if agent.Load() {
					return "desktop", nil
				}
				return "", nil
			}, Run: run},
			Observer{Name: "chat", Select: func(ctx context.Context) (string, error) {
				active, err := manager.IntegrationEnabled(ctx, pluginmgr.OrcaIntegration)
				if active && agent.Load() {
					return "chat", nil
				}
				return "", err
			}, Run: run})
	}()
	toggle := func(method string) {
		t.Helper()
		if _, err := manager.Handle(ctx, "plugins."+method, []byte(`{"id":"orca"}`)); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(channel <-chan string, key string) {
		t.Helper()
		select {
		case got := <-channel:
			if got != key {
				t.Fatalf("observer %s, want %s", got, key)
			}
		case <-time.After(time.Second):
			t.Fatalf("observer %s did not respond to switch", key)
		}
	}
	agent.Store(true)
	toggle("disable")
	expect(started, "desktop")
	toggle("enable")
	expect(started, "chat")
	toggle("disable")
	expect(stopped, "chat")
	toggle("enable")
	expect(started, "chat")
	cancel()
	await(t, done)
	if len(stopped) != 2 {
		t.Fatalf("shutdown left an observer running: %d stopped", len(stopped))
	}
}
