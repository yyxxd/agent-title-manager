package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/yyxxd/agent-title-manager/internal/desktop"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
)

func startRegistryReplayService(t *testing.T, ctx context.Context, core *engine.Engine, pipe string, p registryReplaySource, files replayTitleFiles, forwarding *atomic.Bool) (*desktop.Service, <-chan engine.SessionSighting) {
	t.Helper()
	pending := make(chan engine.SessionSighting, 16)
	latest := []engine.SessionSighting{}
	originalRead := p.source.ReadPage
	p.source.ReadPage = func(ctx context.Context, coverage engine.SourceCoverage) ([]engine.SessionSighting, string, error) {
		items, next, err := originalRead(ctx, coverage)
		latest = items
		return items, next, err
	}
	// Test host boundary. The production source reader, scheduler, IPC,
	// durable ingress and naming workers remain in the loop.
	sent := make(map[string]string)
	p.source.AfterPage = func(ctx context.Context, _ engine.SourceCoverage) {
		for _, item := range latest {
			if item.State != "ready" || !item.Verified || item.Historical || sent[item.SessionID] == item.Revision {
				continue
			}
			select {
			case pending <- item:
				sent[item.SessionID] = item.Revision
			case <-ctx.Done():
			default:
			}
		}
	}
	service := desktop.NewService(pipe, func() (desktop.Backend, error) {
		return desktop.Backend{
			Engine: func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
				if method == "event.submit" && !forwarding.Load() {
					return nil, errors.New("fixture forward interruption")
				}
				return core.Handle(ctx, method, raw)
			},
			Close:        func() error { return nil },
			Enabled:      func(context.Context, string) (bool, error) { return true, nil },
			InboxEnqueue: core.EnqueueInbox, InboxClaimDue: core.ClaimDueInbox,
			InboxRecover: core.RecoverProcessingInbox, InboxPending: core.InboxPending,
			InboxRetry: core.MarkInboxRetry, InboxUpdate: core.UpdateInbox,
			RegistryNeedsBinding: core.RegistryNeedsBinding,
			OrcaEnabled:          func(context.Context, string) bool { return p.entry != "native" },
			ResolveTitleOrigin: func(ctx context.Context, _ string, session, handle, hint string) (orcasync.Binding, bool) {
				native, _, _, err := core.RegistryBinding(ctx, p.source.Identity, p.session)
				if err != nil || native != session || hint != p.session {
					return orcasync.Binding{}, false
				}
				title, err := os.ReadFile(files.orca)
				kind := "project"
				if p.entry == "bot" {
					kind = "bot"
				}
				return orcasync.Binding{ID: hint, Handle: handle, Title: string(title), Origin: "auto", Kind: kind, Surface: "chat"}, err == nil
			},
			BindingMatchesScope: func(ctx context.Context, _, session string, _ orcasync.Binding, scope string) bool {
				native, actual, _, err := core.RegistryBinding(ctx, p.source.Identity, p.session)
				return err == nil && native == session && actual == scope
			},
			Observe: func(ctx context.Context) {
				var workers sync.WaitGroup
				workers.Go(func() { core.RunRegistryReceipts(ctx) })
				desktop.RunRegistrySources(ctx, core, []desktop.RegistrySource{p.source})
				workers.Wait()
			},
		}, nil
	})
	if err := service.ServiceStartup(ctx, application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	return service, pending
}
