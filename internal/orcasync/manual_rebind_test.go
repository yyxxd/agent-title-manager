package orcasync

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestVerifyRebindRequiresConsistentBot(t *testing.T) {
	for _, mode := range []string{"legacy", "owner", "account", "pane", "handle", "manual", "native", "stale tail", "missing", "duplicate", "failure"} {
		t.Run(mode, func(t *testing.T) {
			delegatedBotFixture(t, "codex")
			account := t.TempDir()
			db, err := sql.Open("sqlite", orcaDatabase())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			seedBotChat(t, db, account, mode)
			target := engine.UnboundRetryTarget{Agent: "codex", SessionID: acpNative, OrcaID: acpChat, NativeHandle: acpNative, SourceScope: nativeScopeDigest(account), Policy: "orca_unnamed_bot", Title: "Native"}
			name, owner := "Bot", "bot-00"
			at := place{ID: acpChat, HostID: "local", Agent: "codex", Kind: "chat", Workspace: name, Title: &name, PaneKey: fixtureChatPane("chat paneKey")}
			reads := 0
			i := Integration{Enabled: alwaysEnabled}
			i.ReadNativeAt = func(context.Context, string, string, string) (string, error) {
				reads++
				if reads == 1 {
					switch mode {
					case "owner":
						owner = "changed"
					case "account":
						if _, err := db.Exec("UPDATE agent_session_records SET record_json=json_set(record_json,'$.accountHome.path',?)", t.TempDir()); err != nil {
							t.Fatal(err)
						}
					case "pane":
						at.PaneKey = "other"
					case "handle":
						at.Handle = "different"
					case "manual":
						if _, err := db.Exec("UPDATE agent_session_records SET record_json=json_set(record_json,'$.conversationName','edit','$.conversationNameSource','user')"); err != nil {
							t.Fatal(err)
						}
					}
				}
				if mode == "native" && reads == 2 {
					return "manual edit", nil
				}
				return "Native", nil
			}
			i.run = func(_ context.Context, args ...string) ([]byte, error) {
				switch args[0] + " " + args[1] {
				case "agent show":
					if args[2] == acpNative {
						return providerMapping(acpChat)
					}
					return replyPlace(at)
				case "bot list":
					return envelope(map[string]any{"bots": []any{map[string]string{"id": owner, "name": name}}}), nil
				case "bot chats":
					item := map[string]any{"id": acpChat, "title": nil}
					chats := []any{item}
					if reads > 0 {
						switch mode {
						case "failure":
							return nil, fmt.Errorf("offline")
						case "missing":
							delete(item, "title")
						case "duplicate":
							chats = append(chats, item)
						}
					}
					return envelope(map[string]any{"chats": chats}), nil
				}
				return nil, fmt.Errorf("unexpected command")
			}
			proof, err := i.VerifyRebind(t.Context(), target)
			if mode == "legacy" {
				if err != nil || proof.Endpoint == "" || proof.LegacyEndpoint == "" || proof.Endpoint == proof.LegacyEndpoint || reads != 2 {
					t.Fatal(proof, reads, err)
				}
			} else if err == nil {
				t.Fatal("conflict accepted")
			}
		})
	}
}

func TestManualScopedTerminals(t *testing.T) {
	for _, agent := range []string{"codex", "claude", "pi", "antigravity"} {
		t.Run(agent, func(t *testing.T) {
			t.Setenv("ORCA_USER_DATA_PATH", t.TempDir())
			target := engine.UnboundRetryTarget{Agent: agent, SessionID: acpNative, NativeHandle: acpNative, OrcaID: acpChat, Title: "native", Expected: "agy", SourceScope: "scope", Policy: "orca_sync"}
			i := Integration{Enabled: alwaysEnabled, Validate: func(context.Context, string, string, string) bool { return true }}
			i.run = func(_ context.Context, args ...string) ([]byte, error) {
				switch args[0] + " " + args[1] {
				case "agent show":
					if args[2] == acpNative {
						return providerMapping(acpChat)
					}
					return replyPlace(place{ID: acpChat, Agent: agent, HostID: "local", Kind: "terminal", PaneKey: "tab:leaf"})
				case "terminal list":
					return singleTerminalLayout(agent, false)
				}
				return nil, fmt.Errorf("unexpected command")
			}
			i.ReadNativeInScope = func(_ context.Context, a, id, h, scope string) (string, error) {
				if a != agent || id != acpNative || scope != "scope" || h != acpNative {
					return "", ErrNativeStale
				}
				return "native", nil
			}
			proof, err := i.VerifyRebind(t.Context(), target)
			if err != nil || proof.Endpoint == "" || proof.LegacyEndpoint != "" {
				t.Fatal(proof, err)
			}
			target.SourceScope = "other"
			if _, err := i.VerifyRebind(t.Context(), target); err == nil {
				t.Fatal("different account accepted")
			}
		})
	}
}
