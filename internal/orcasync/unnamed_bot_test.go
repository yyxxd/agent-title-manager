package orcasync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestRecoverExplicitNullBot(t *testing.T) {
	for _, test := range []struct {
		name, fields string
		want         bool
	}{
		{"bot mismatch", `,"title":null,"botId":"other"`, false},
		{"no ledger entry", `,"title":null`, true},
		{"exact", `,"title":null`, true},
		{"missing", "", false}, {"empty", `,"title":""`, false},
		{"wrong type", `,"title":42`, false}, {"polluted", `,"title":"a\nb"`, false},
		{"duplicate key", `,"title":"manual","title":null`, false},
		{"duplicate id", `,"title":null},{"id":"orca_session_id:` + acpChat + `","title":null`, false},
		{"partial", `,"title":null`, false}, {"owner conflict", `,"title":null`, false},
		{"provider", `,"title":null`, false}, {"manual", `,"title":null`, false},
		{"changed", `,"title":null`, false}, {"truncated", `,"title":null`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider := "codex"
			if test.name == "provider" {
				provider = "claude"
			}
			db := folderBotFixture(t, provider)
			if _, err := db.Exec("ALTER TABLE bot_conversation_acts_for ADD COLUMN bot_id TEXT"); err != nil {
				t.Fatal(err)
			}
			owner := "bot-00"
			if test.name == "owner conflict" {
				owner = "another"
			}
			if _, err := db.Exec("INSERT INTO bot_conversation_acts_for VALUES (?,?)", acpChat, owner); err != nil {
				t.Fatal(err)
			}
			if test.name == "no ledger entry" {
				if _, err := db.Exec("DELETE FROM bot_conversation_acts_for"); err != nil {
					t.Fatal(err)
				}
			}
			row := codexSettlement{orcaID: acpChat, nativeID: acpNative, account: t.TempDir(), revision: "kept"}
			position := "Bot"
			i := Integration{Enabled: alwaysEnabled, origin: func(context.Context, string, string, string) string {
				if test.name == "manual" {
					return titleManual
				}
				return databaseOrigin(t.Context(), "codex", acpChat, "")
			}}
			i.run = func(_ context.Context, args ...string) ([]byte, error) {
				switch args[0] + " " + args[1] {
				case "agent show":
					if args[2] == acpNative {
						return providerMapping(acpChat)
					}
					return replyPlace(place{ID: acpChat, Agent: "codex", Kind: "chat", HostID: "local", Title: &position, Workspace: position})
				case "bot list":
					return rosterEnvelope(position, "Other"), nil
				case "bot chats":
					if args[3] != "bot-00" {
						if test.name == "partial" {
							return nil, fmt.Errorf("unavailable")
						}
						return envelope(map[string]any{"chats": []any{}}), nil
					}
					return []byte(fmt.Sprintf(`{"ok":true,"result":{"truncated":%t,"chats":[{"id":%q%s}]}}`, test.name == "truncated", acpChat, test.fields)), nil
				}
				return nil, fmt.Errorf("unexpected %v", args)
			}
			allowed := false
			r := codexBindingRecovery{
				attachBot: func(_ context.Context, p engine.ConfirmedBinding, target string) (bool, error) {
					if !p.ReadbackOnly || target == "" || p.OrcaTitle != "" || p.Kind != "bot" {
						t.Fatal("invalid proof")
					}
					allowed = true
					return true, nil
				},
				find: func(context.Context, string, string, string) (engine.ConfirmedBinding, error) {
					return engine.ConfirmedBinding{ID: "first", Agent: "codex", SessionID: acpNative, NativeTitle: "Native", SourceScope: nativeScopeDigest(row.account)}, nil
				},
				read:    func(context.Context, codexSettlement) (string, error) { return "Native", nil },
				current: func(context.Context, codexSettlement) (bool, error) { return test.name != "changed", nil },
				attach: func(_ context.Context, p engine.ConfirmedBinding) error {
					if !p.ReadbackOnly {
						t.Fatal("readback bypass")
					}
					return nil
				},
			}
			done, err := i.recoverCodexBinding(t.Context(), r, row)
			if allowed != test.want {
				t.Fatalf("allowed=%t err=%v", allowed, err)
			}
			if test.want && (!done || err != nil) {
				t.Fatalf("explicit null lost: done=%t err=%v", done, err)
			}
		})
	}
}

func TestUnnamedBotDurableSync(t *testing.T) {
	for _, mode := range []string{"success", "manual", "empty", "owner", "native"} {
		t.Run(mode, func(t *testing.T) {
			folderBotFixture(t, "codex")
			dir, account := t.TempDir(), t.TempDir()
			scope := nativeScopeDigest(account)
			records, err := sql.Open("sqlite", orcaDatabase())
			if err != nil {
				t.Fatal(err)
			}
			defer records.Close()
			if _, err = records.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,
 '$.accountHome',json_object('variable','CODEX_HOME','path',?),
 '$.providerHandleChain',json_array(json_object('handle',json_object('provider','codex','threadId',?))))`, account, acpNative); err != nil {
				t.Fatal(err)
			}
			const title = "Native title"
			bot, owner := "Bot", "bot-00"
			at := place{ID: acpChat, Agent: "codex", Kind: "chat", HostID: "local", Title: &bot, Workspace: bot}
			var topic any
			writes := 0
			i := Integration{Enabled: alwaysEnabled, ReadNative: func(context.Context, string, string, string) (string, error) { return "", errors.New("unscoped read") }}
			i.ReadNativeAt = func(_ context.Context, _, session, home string) (string, error) {
				if session != acpNative || home != account {
					return "", errors.New("scope mismatch")
				}
				if writes == 0 {
					switch mode {
					case "manual":
						topic = "user"
					case "empty":
						topic = ""
					case "owner":
						owner = "bot-other"
					case "native":
						return "changed", nil
					}
				}
				return title, nil
			}
			i.run = func(_ context.Context, args ...string) ([]byte, error) {
				switch args[0] + " " + args[1] {
				case "agent show":
					if args[2] == acpNative {
						return providerMapping(acpChat)
					}
					return replyPlace(at)
				case "agent list":
					return envelope(map[string]any{"agents": []place{at}, "truncated": false}), nil
				case "bot list":
					return envelope(map[string]any{"bots": []map[string]string{{"id": owner, "name": bot}}}), nil
				case "bot chats":
					return envelope(map[string]any{"chats": []map[string]any{{"id": acpChat, "title": topic}}}), nil
				case "chat rename":
					writes++
					if args[3] != acpChat || args[5] != title {
						t.Error("wrong target")
					}
					topic = args[5]
					return envelope(nil), nil
				}
				return nil, fmt.Errorf("unexpected command %v", args)
			}
			core, err := engine.Open(dir, func(ctx context.Context, id, expected, next string) error {
				err := i.SyncVerified(ctx, id, expected, next, "codex", acpNative, acpNative)
				if errors.Is(err, ErrSkipped) || errors.Is(err, ErrNativeStale) {
					return engine.ErrSyncSkipped
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			defer core.Close()
			finished := watchOrcaSyncCompletion(t, core)
			db, err := sql.Open("sqlite", filepath.Join(dir, "engine.sqlite3"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for _, query := range []string{
				`INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id) VALUES('codex',?1,'turn','Native title',0,'')`,
				`INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,sync_status,created,updated) VALUES('ack','codex',?1,'turn','','Native title','applied','','','unbound',1,1)`,
				`INSERT INTO ingress_observations(agent,session_id,version,scope) VALUES('codex',?1,'v',?2)`,
				`INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,after_title,claim_state,created_at,updated_at,readback_confirmed,source_scope) VALUES('event:ack','codex',?1,'native','native_candidate','atm_owned','Native title','committed',1,1,1,?2)`,
			} {
				if _, err := db.Exec(query, acpNative, scope); err != nil {
					t.Fatal(err)
				}
			}
			row := codexSettlement{orcaID: acpChat, nativeID: acpNative, account: account, revision: "turn"}
			r := codexBindingRecovery{find: core.UnboundAppliedTitle, attach: core.AttachBinding, attachBot: core.AttachUnnamedCodexBot,
				read: func(context.Context, codexSettlement) (string, error) { return title, nil }, current: func(context.Context, codexSettlement) (bool, error) { return true, nil }}
			if done, err := i.recoverCodexBinding(t.Context(), r, row); err != nil || !done {
				t.Fatal(done, err)
			}
			select {
			case <-finished:
			case <-time.After(8 * time.Second):
				t.Fatal("sync timeout")
			}
			var status string
			var confirmed bool
			if err := db.QueryRow("SELECT sync_status,readback_confirmed FROM events JOIN title_operations ON op_id='orca:'||id WHERE id='ack'").Scan(&status, &confirmed); err != nil {
				t.Fatal(err)
			}
			if mode == "success" {
				if status != "synced" || writes != 1 || !confirmed {
					t.Fatal(status, writes, confirmed)
				}
				if _, err := i.recoverCodexBinding(t.Context(), r, row); !errors.Is(err, errCodexAckPending) {
					t.Fatal(err)
				}
			} else if writes != 0 || confirmed || status != "skipped" {
				t.Fatal(status, writes, confirmed)
			}
		})
	}
}
