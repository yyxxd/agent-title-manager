package desktop

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
)

const (
	mockChat   = "10000000-0000-4000-8000-000000000001"
	mockThread = "20000000-0000-4000-8000-000000000002"
)

// Run the same binary as a local-only CLI fixture. No installed CLI or model.
func TestMain(m *testing.M) {
	if root := os.Getenv("ATM_REBIND_FIXTURE"); root != "" && len(os.Args) > 2 && os.Getenv("ORCA_USER_DATA_PATH") == root {
		fixtureCLI(root, os.Args[1:])
		return
	}
	os.Exit(m.Run())
}

func fixtureCLI(root string, args []string) {
	at := map[string]any{"agent": "codex", "kind": "chat", "hostId": "local", "title": "Bot", "workspace": "Bot", "orcaSessionId": mockChat, "paneKey": strings.Repeat("x", 98)}
	var result any
	file := filepath.Join(root, "renamed")
	switch args[0] + " " + args[1] {
	case "agent show":
		if args[2] == mockThread {
			fmt.Printf(`{"ok":false,"error":{"code":"agent_provider_id","message":"Address it as orca_session_id:%s."}}`, mockChat)
			return
		}
		result = map[string]any{"orcaSessionId": mockChat, "kind": "chat", "places": []any{at}}
	case "agent list":
		result = map[string]any{"agents": []any{at}, "truncated": false}
	case "bot list":
		result = map[string]any{"bots": []any{map[string]string{"id": "bot-00", "name": "Bot"}}}
	case "bot chats":
		var title any
		if _, err := os.Stat(file); err == nil {
			title = "Target"
		}
		result = map[string]any{"chats": []any{map[string]any{"id": mockChat, "title": title}}}
	case "chat rename":
		if args[3] != mockChat || args[5] != "Target" {
			os.Exit(2)
		}
		f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			os.Exit(3)
		}
		_, err = f.WriteString("1")
		if err != nil || f.Close() != nil {
			os.Exit(4)
		}
	default:
		os.Exit(5)
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": true, "result": result}); err != nil {
		os.Exit(6)
	}
}

func fixtureDB(t *testing.T, dir, name string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestServiceManualBotRecovery(t *testing.T) {
	for _, stale := range []bool{true, false} {
		t.Run(fmt.Sprintf("stale-%v", stale), func(t *testing.T) {
			root, dir, account := t.TempDir(), t.TempDir(), t.TempDir()
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("ORCA_USER_DATA_PATH", root)
			t.Setenv("ORCA_CLI_COMMAND", exe)
			t.Setenv("ATM_REBIND_FIXTURE", root)
			t.Setenv("GORACE", "atexit_sleep_ms=0")
			account, err = filepath.EvalSymlinks(account)
			if err != nil {
				t.Fatal(err)
			}
			scope := engine.DigestTitle(strings.ToLower(account))
			host := fixtureDB(t, root, "agent-session-domain.db")
			ledger := fixtureDB(t, root, "orchestration.db")
			if _, err = ledger.Exec(`CREATE TABLE bot_conversation_acts_for(session_id TEXT,acts_for TEXT,triggered_by TEXT,created_at INTEGER,list_holder TEXT);
 INSERT INTO bot_conversation_acts_for VALUES(?,'delegate-123456789','fixture',1,NULL)`, mockChat); err != nil {
				t.Fatal(err)
			}
			if _, err = host.Exec(`CREATE TABLE agent_session_records(session_id TEXT PRIMARY KEY,record_json TEXT);
 INSERT INTO agent_session_records VALUES(?1,json_object('schemaVersion',2,'sessionId',?1,'provider','codex',
 'location',json_object('executionHostId','local','workspaceKind','folder'),
 'accountHome',json_object('variable','CODEX_HOME','path',?2),
 'providerHandleChain',json_array(json_object('origin','created','handle',json_object('provider','codex','threadId',?3)),
 json_object('handle',json_object('provider','codex','threadId','other')),
 json_object('handle',json_object('provider','codex','threadId',?3)))))`, mockChat, account, mockThread); err != nil {
				t.Fatal(err)
			}
			integration := orcasync.Integration{Enabled: func(context.Context, string) (bool, error) { return true, nil },
				ReadNative: func(context.Context, string, string, string) (string, error) { return "", fmt.Errorf("unscoped") },
				ReadNativeAt: func(_ context.Context, agent, session, home string) (string, error) {
					if agent != "codex" || session != mockThread || home != account {
						return "", fmt.Errorf("wrong identity")
					}
					return "Target", nil
				}}
			core, err := engine.Open(dir, func(ctx context.Context, id, before, title string) error {
				return integration.SyncVerified(ctx, id, before, title, "codex", mockThread, mockThread)
			})
			if err != nil {
				t.Fatal(err)
			}
			defer core.Close()
			db := fixtureDB(t, dir, "engine.sqlite3")
			seedManualBot(t, db, scope, stale)
			s := Service{backend: Backend{Engine: core.Handle, OrcaEnabled: integration.Active, UnboundRetryTarget: core.UnboundRetryTarget, VerifyRebind: integration.VerifyRebind, QueueRebind: core.QueueRebind}}
			for _, grouped := range []bool{false, true} {
				result, err := s.Call(t.Context(), "records.list", fmt.Sprintf(`{"grouped":%t,"filter":"all"}`, grouped))
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				var page struct {
					Items []struct {
						CanRebind    bool
						SyncRebindID string
					}
				}
				if err := json.Unmarshal(raw, &page); err != nil {
					t.Fatal(err)
				}
				found := 0
				for _, row := range page.Items {
					if row.CanRebind && row.SyncRebindID == "ack" {
						found++
					}
				}
				if found != 1 {
					t.Fatal(grouped, found)
				}
			}
			done := make(chan struct{}, 1)
			defer core.OnChange(func(e engine.ChangeEvent) {
				if e.Reason == "sync.finished" {
					select {
					case done <- struct{}{}:
					default:
					}
				}
			})()
			if _, err = s.Call(t.Context(), "sync.bind", `{"id":"ack"}`); err != nil {
				t.Fatal(err)
			}
			if _, err = s.Call(t.Context(), "sync.bind", `{"id":"ack"}`); err == nil {
				t.Fatal("second click accepted")
			}
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("sync timeout")
			}
			var status string
			var receipt, confirmed, managed bool
			var attempts int
			err = db.QueryRow(`SELECT e.sync_status,w.write_receipt,w.readback_confirmed,s.orca_managed=e.title,(SELECT count(*) FROM attempts)
 FROM events e JOIN sessions s USING(agent,session_id) JOIN title_operations w ON w.op_id='orca:'||e.id WHERE e.id='ack'`).Scan(&status, &receipt, &confirmed, &managed, &attempts)
			writes, readErr := os.ReadFile(filepath.Join(root, "renamed"))
			if err != nil || readErr != nil || string(writes) != "1" || status != "synced" || !receipt || !confirmed || !managed || attempts != 0 {
				t.Fatal(err, readErr, status, receipt, confirmed, managed, attempts, len(writes))
			}
		})
	}
}

func seedManualBot(t *testing.T, db *sql.DB, scope string, stale bool) {
	t.Helper()
	run := func(q string, args ...any) {
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	run("PRAGMA busy_timeout=5000")
	run(`INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id) VALUES('codex',?,'kept5','Target',0,'')`, mockThread)
	run(`INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,sync_status,created,updated) VALUES('ack','codex',?,'first','','Target','applied','','','unbound',1,1)`, mockThread)
	run(`INSERT INTO ingress_observations(agent,session_id,version,scope) VALUES('codex',?,'now',?)`, mockThread, scope)
	run(`INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,after_title,claim_state,created_at,updated_at,readback_confirmed,source_scope) VALUES('event:ack','codex',?,'native','native_candidate','atm_owned','Target','committed',1,1,1,?)`, mockThread, scope)
	if stale {
		old := engine.DigestTitle(strings.Join([]string{"local", "chat", mockChat, "bot-00", "", "", "codex", mockThread, mockThread, scope, scope}, "\x00"))
		run(`UPDATE sessions SET orca_id=?,session_kind='bot'`, mockChat)
		run(`UPDATE events SET sync_status='stale',orca_id=?,orca_base='',orca_origin='auto',native_handle=session_id`, mockChat)
		run(`INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,after_title,claim_state,created_at,updated_at,source_scope,source_revision,source_version,host_target,before_title_digest,before_origin,attempts)
 VALUES('orca:ack','codex',?,'orca','orca_unnamed_bot','atm_owned','Target','invalidated',2,2,?,'first','old',?,?,'auto',1)`, mockThread, scope, old, engine.DigestTitle(""))
	}
	run(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<5)
 INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,sync_status,created,updated,decision_reason)
 SELECT 'kept'||x,'codex',?,'kept'||x,'Target','Target','kept','','','',x+2,x+2,'throttled' FROM n`, mockThread)
}
