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

func delegatedBotFixture(t *testing.T, provider string) *sql.DB {
	t.Helper()
	db := folderBotFixture(t, provider)
	if _, err := db.Exec(`ALTER TABLE bot_conversation_acts_for ADD COLUMN acts_for TEXT;
 ALTER TABLE bot_conversation_acts_for ADD COLUMN triggered_by TEXT;
 ALTER TABLE bot_conversation_acts_for ADD COLUMN created_at INTEGER;
 ALTER TABLE bot_conversation_acts_for ADD COLUMN list_holder TEXT;
 INSERT INTO bot_conversation_acts_for VALUES(?, 'delegate-123456789','fixture',1,NULL)`, acpChat); err != nil {
		t.Fatal(err)
	}
	return db
}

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
			db := delegatedBotFixture(t, provider)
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
						if test.name == "owner conflict" {
							return envelope(map[string]any{"chats": []any{map[string]any{"id": acpChat, "title": nil}}}), nil
						}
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
	for _, mode := range []string{"success", "late manual", "late owner", "late read failure", "stale tail", "manual", "empty", "owner", "native"} {
		t.Run(mode, func(t *testing.T) {
			delegatedBotFixture(t, "codex")
			dir, account := t.TempDir(), t.TempDir()
			scope := nativeScopeDigest(account)
			records, err := sql.Open("sqlite", orcaDatabase())
			if err != nil {
				t.Fatal(err)
			}
			defer records.Close()
			tail := acpNative
			if mode == "stale tail" {
				tail = manualNative
			}
			if _, err := records.Exec(`CREATE TABLE journal_items(session_id TEXT,kind TEXT,lifecycle_state TEXT,turn_completed_at REAL,
 provider_turn_id TEXT,codex_thread_id TEXT,codex_turn_id TEXT);
 INSERT INTO journal_items VALUES(?,'turn','completed',10,'turn',?,'turn')`, acpChat, acpNative); err != nil {
				t.Fatal(err)
			}
			if _, err = records.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,
 '$.accountHome',json_object('variable','CODEX_HOME','path',?),
 '$.lastTurn',json_object('at',10,'state','settled','outcome','success'),
 '$.providerHandleChain',json_array(
 json_object('origin','created','handle',json_object('provider','codex','threadId',?)),
 json_object('handle',json_object('provider','codex','threadId',?)),
 json_object('handle',json_object('provider','codex','threadId',?))))`, account, acpNative, manualNative, tail); err != nil {
				t.Fatal(err)
			}
			const title = "Native title"
			bot, owner := "Bot", "bot-00"
			at := place{ID: acpChat, Agent: "codex", Kind: "chat", HostID: "local", Title: &bot, Workspace: bot}
			var topic any
			writes, reads := 0, 0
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
					reads++
					// Observer, list verification, preflight discovery and native readback
					// have seen null. Change the host after its fourth response was formed.
					reply := envelope(map[string]any{"chats": []map[string]any{{"id": acpChat, "title": topic}}})
					if reads == 4 {
						switch mode {
						case "late manual":
							topic = "manual"
						case "late owner":
							owner = "different"
						}
					}
					if reads >= 5 && mode == "late read failure" {
						return nil, errors.New("roster unavailable")
					}
					return reply, nil
				case "chat rename":
					writes++
					if args[3] != acpChat || args[5] != title {
						t.Error("wrong target")
					}
					if _, err := records.Exec(`UPDATE agent_session_records SET record_json=json_set(record_json,'$.conversationName',?,'$.conversationNameSource','user')`, args[5]); err != nil {
						return nil, err
					}
					topic = args[5]
					return envelope(nil), nil
				}
				return nil, fmt.Errorf("unexpected command %v", args)
			}
			core, err := engine.Open(dir, func(ctx context.Context, id, expected, next string) error {
				err := i.SyncVerified(ctx, id, expected, next, "codex", acpNative, acpNative)
				if mode == "late read failure" && err != nil {
					return engine.ErrSyncSkipped
				}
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
			db.SetMaxOpenConns(1)
			if _, err := db.Exec("PRAGMA busy_timeout=5000"); err != nil {
				t.Fatal(err)
			}
			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			for _, query := range []string{
				`INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id) VALUES('codex',?1,'turn','Native title',0,'')`,
				`INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,sync_status,created,updated) VALUES('ack','codex',?1,'first','','Native title','applied','','','unbound',1,1)`,
				`WITH RECURSIVE turns(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM turns WHERE n<5)
 INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,sync_status,created,updated,decision_reason)
 SELECT 'kept-'||n,'codex',?1,CASE WHEN n=5 THEN 'turn' ELSE 'followup-'||n END,'Native title','Native title','kept','','','',n+1,n+1,'throttled' FROM turns`,
				`INSERT INTO ingress_observations(agent,session_id,version,scope) VALUES('codex',?1,'v',?2)`,
				`INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,after_title,claim_state,created_at,updated_at,readback_confirmed,source_scope) VALUES('event:ack','codex',?1,'native','native_candidate','atm_owned','Native title','committed',1,1,1,?2)`,
			} {
				if _, err := tx.Exec(query, acpNative, scope); err != nil {
					t.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			row := codexSettlement{orcaID: acpChat, nativeID: acpNative, account: account, revision: "turn", at: 10}
			r := codexBindingRecovery{find: core.UnboundAppliedTitle, attach: core.AttachBinding, attachBot: core.AttachUnnamedCodexBot,
				read: func(context.Context, codexSettlement) (string, error) { return title, nil }, current: func(ctx context.Context, candidate codexSettlement) (bool, error) {
					page, _, err := readCodexSettlements(ctx, orcaDatabase(), 0, 20, "", candidate.orcaID, 1)
					return len(page) == 1 && page[0] == candidate, err
				}}
			done, err := i.recoverCodexBinding(t.Context(), r, row)
			if mode == "stale tail" {
				var status string
				if dbErr := db.QueryRow("SELECT sync_status FROM events WHERE id='ack'").Scan(&status); dbErr != nil || status != "unbound" || done || err != nil || writes != 0 {
					t.Fatal(status, done, err, dbErr, writes)
				}
				return
			}
			if err != nil || !done {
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
