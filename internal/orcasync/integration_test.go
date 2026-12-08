package orcasync

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/pluginmgr"
)

func TestDisabledIntegrationDoesNotTouchOrca(t *testing.T) {
	i := Integration{
		Enabled: func(context.Context, string) (bool, error) { return false, nil },
		Changes: func() <-chan struct{} {
			t.Error("disabled Orca subscribed to settings changes")
			return nil
		},
		run: func(context.Context, ...string) ([]byte, error) {
			t.Fatal("disabled Orca launched a CLI command")
			return nil, nil
		},
		origin: func(context.Context, string, string, string) string {
			t.Fatal("disabled Orca queried title origin")
			return ""
		},
	}
	if _, ok := i.ResolveTitleOrigin(t.Context(), "codex", nativeFixture, "", "chat"); ok {
		t.Fatal("resolved while disabled")
	}
	if _, ok := i.RetryBinding(t.Context(), "antigravity", nativeFixture, nativeFixture, "chat"); ok {
		t.Fatal("retried while disabled")
	}
	if err := i.SyncVerified(t.Context(), "chat", "", "title", "codex", nativeFixture, nativeFixture); !errors.Is(err, ErrSkipped) {
		t.Fatal(err)
	}
	if _, err := i.readACPSettlements(t.Context(), time.Now().UnixMilli()); !errors.Is(err, ErrSkipped) {
		t.Fatal("disabled Orca opened ACP database")
	}
	if err := i.RunACPObserver(t.Context(), "unused", nil, nil); err != nil {
		t.Fatal("disabled Orca started ACP observer")
	}
	if err := i.RunCodexObserver(t.Context(), "unused", nil, &engine.Engine{}); err != nil {
		t.Fatal("disabled Orca started Codex observer")
	}
	if names := i.RecordNames(t.Context(), []engine.RecordIdentity{{Agent: "codex", OrcaID: nativeFixture}}); len(names) != 0 {
		t.Fatal("disabled Orca resolved record names")
	}
	if _, _, err := i.ReadProtectionTitles(t.Context(), "codex", nativeFixture, nativeFixture, "chat"); err == nil {
		t.Fatal("disabled Orca verified a bound title")
	}
}

func TestIntegrationDiscoversAllNativeAdapters(t *testing.T) {
	for _, agent := range []string{"codex", "claude", "pi", "antigravity"} {
		t.Run(agent, func(t *testing.T) {
			handle := nativeFixture
			if agent == "pi" {
				handle, _ = piTitleFile(t, "native")
			}
			shows := 0
			i := Integration{
				Enabled:  alwaysEnabled,
				Validate: (&pluginmgr.Manager{}).ValidateNativeHandle,
				origin:   func(context.Context, string, string, string) string { return titleAuto },
				run: func(_ context.Context, args ...string) ([]byte, error) {
					switch strings.Join(args[:2], " ") {
					case "agent show":
						if args[2] == handle {
							return providerMapping("chat")
						}
						shows++
						if agent == "antigravity" {
							return replyPlace(place{ID: "chat", Agent: agent, Kind: "terminal", HostID: "local", PaneKey: "tab:leaf"})
						}
						title := "native baseline"
						return replyPlace(place{ID: "chat", Agent: agent, Kind: "chat", HostID: "local", Title: &title})
					case "terminal list":
						return singleTerminalLayout(agent, false)
					default:
						t.Fatalf("unexpected command %v", args)
						return nil, nil
					}
				},
			}
			got, ok := i.ResolveTitleOrigin(t.Context(), agent, nativeFixture, handle, idPrefix+"chat")
			if !ok || got.ID != "chat" || got.Origin != titleAuto || got.Handle != handle || shows != 1 {
				t.Fatalf("unexpected binding: %+v, found=%v, shows=%d", got, ok, shows)
			}
			for _, hint := range []string{"different", idPrefix} {
				if _, ok := i.ResolveTitleOrigin(t.Context(), agent, nativeFixture, handle, hint); ok || shows != 1 {
					t.Fatalf("trusted conflicting hint %q", hint)
				}
			}
		})
	}
}

func TestAntigravityChatBindingRequiresACPRoot(t *testing.T) {
	home := t.TempDir()
	account := filepath.Join(home, "gemini")
	root := filepath.Join(account, "antigravity-cli")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORCA_USER_DATA_PATH", home)
	db := makeACPDatabase(t, home)
	putACPFixture(t, db, root, account, acpChat, acpNative, "", time.Now())
	title := "ordinary folder"
	i := Integration{Enabled: alwaysEnabled, run: func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] == "agent" && args[1] == "show" && args[2] == acpNative {
			return providerMapping(acpChat)
		}
		return replyPlace(place{ID: acpChat, Agent: "antigravity", Kind: "chat", HostID: "local", Title: &title})
	}}
	if got, ok := i.ResolveTitleOrigin(t.Context(), "antigravity", acpNative, acpNative, acpChat); !ok || got.Surface != "chat" {
		t.Fatalf("verified ACP chat was rejected: %+v, %v", got, ok)
	}
	if _, ok := i.ResolveTitleOrigin(t.Context(), "antigravity", acpNative, acpNative, "different"); ok {
		t.Fatal("conflicting hint accepted")
	}
}

func TestAntigravityChatRejectsMissingACPRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", home)
	db := makeACPDatabase(t, home)
	putACPFixture(t, db, filepath.Join(home, "missing"), home, acpChat, acpNative, "", time.Now())
	i := Integration{Enabled: alwaysEnabled, run: func(_ context.Context, args ...string) ([]byte, error) {
		if args[2] == acpNative {
			return providerMapping(acpChat)
		}
		return replyPlace(place{ID: acpChat, Agent: "antigravity", Kind: "chat", HostID: "local", Title: ptr("folder")})
	}}
	if _, ok := i.ResolveTitleOrigin(t.Context(), "antigravity", acpNative, acpNative, acpChat); ok {
		t.Fatal("chat without a verified ACP root accepted")
	}
}

func ptr(value string) *string { return &value }

func TestTerminalDiscoveryRetriesAndRejectsSplitTabs(t *testing.T) {
	probes := 0
	split := false
	i := Integration{Enabled: alwaysEnabled, run: func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] == "terminal" {
			return singleTerminalLayout("antigravity", split)
		}
		if args[2] == nativeFixture {
			probes++
			if probes == 1 {
				return nil, errors.New("not mapped yet")
			}
			return providerMapping("chat")
		}
		return replyPlace(place{ID: "chat", Agent: "antigravity", Kind: "terminal", HostID: "local", PaneKey: "tab:leaf"})
	}}
	got, ok := i.RetryBinding(t.Context(), "antigravity", nativeFixture, nativeFixture, "chat")
	if !ok || got.Title != "agy" || probes != 2 {
		t.Fatalf("delayed lookup: %+v, found=%v, probes=%d", got, ok, probes)
	}
	split = true
	if _, ok := i.ResolveTitleOrigin(t.Context(), "antigravity", nativeFixture, nativeFixture, "chat"); ok {
		t.Fatal("split tab was approved")
	}
}

func TestCodexChatRefreshesTitleBeforeClassifyingOrigin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		origin string
	}{
		{"automatic", titleAuto},
		{"manual", titleManual},
		{"unknown", titleUnknown},
		{"different chat", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shows := 0
			i := Integration{
				Enabled: alwaysEnabled,
				origin: func(_ context.Context, _, _, displayed string) string {
					if displayed == "First message seed" {
						return titleUnknown
					}
					return tc.origin
				},
				run: func(_ context.Context, args ...string) ([]byte, error) {
					if args[2] == nativeFixture {
						if shows > 0 && tc.origin == "" {
							return providerMapping("different")
						}
						return providerMapping("chat")
					}
					shows++
					title := "First message seed"
					if shows > 1 {
						title = "Refreshed title"
					}
					return replyPlace(place{ID: "chat", Agent: "codex", Kind: "chat", HostID: "local", Title: &title})
				},
			}
			got, ok := i.ResolveTitleOrigin(t.Context(), "codex", nativeFixture, nativeFixture, "chat")
			if tc.origin == "" {
				if ok || shows != 1 {
					t.Fatalf("accepted changed chat mapping: %+v, found=%v, shows=%d", got, ok, shows)
				}
				return
			}
			if !ok || got.Title != "Refreshed title" || got.Origin != tc.origin || shows != 2 {
				t.Fatalf("unexpected refreshed binding: %+v, found=%v, shows=%d", got, ok, shows)
			}
		})
	}
}

func alwaysEnabled(context.Context, string) (bool, error) { return true, nil }

func replyPlace(at place) ([]byte, error) {
	return json.Marshal(map[string]any{"ok": true, "result": map[string]any{"orcaSessionId": at.ID, "kind": at.Kind, "places": []place{at}}})
}

func singleTerminalLayout(agent string, split bool) ([]byte, error) {
	pane := map[string]any{"type": "terminal", "handle": "fixture", "leafId": "leaf", "title": "agy"}
	var panes any = pane
	if split {
		panes = map[string]any{"type": "split", "children": []any{pane, pane}}
	}
	return json.Marshal(map[string]any{
		"ok": true, "result": map[string]any{
			"terminals": []terminalEntry{{Handle: "fixture", HostID: "local", TabID: "tab", LeafID: "leaf", Identity: agent}},
			"visualLayouts": []any{map[string]any{
				"type": "tabs", "tabs": []any{map[string]any{"tabId": "tab", "title": "agy", "panes": panes}},
			}},
		},
	})
}
