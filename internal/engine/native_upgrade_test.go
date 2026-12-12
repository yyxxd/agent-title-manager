package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestBuiltinClaimsRequireWriteProtocol(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	for _, agent := range []string{"antigravity", "claude", "codex", "pi"} {
		t.Run(agent, func(t *testing.T) {
			for _, protocol := range []int{0, 2} {
				p := scopedClaimRequest{
					claimRequest:        claimRequest{Agent: agent, SessionID: "fixture", Revision: "round"},
					NativeWriteProtocol: protocol,
				}
				got := call[claimResponse](t, e, "title.claim", p)
				if got.Candidate != nil || got.Status != "upgrade_required" {
					t.Fatalf("unsupported protocol %d: %+v", protocol, got)
				}
			}
		})
	}
}

func TestV19StoppedBackupSurvivesUpgradeAndReopen(t *testing.T) {
	ctx := t.Context()
	dir := createV18(t)
	path := filepath.Join(dir, "engine.sqlite3")
	var writes, modelCalls atomic.Int32
	fakeModel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		modelCalls.Add(1)
		_, _ = w.Write([]byte(usageReply))
	}))
	defer fakeModel.Close()
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(schemaV19 + `
		INSERT INTO sessions(agent,session_id,revision,title,manual)
			VALUES('claude','in-flight','turn','',0), ('codex','queued','turn','',0);
		INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason,protection_epoch)
			VALUES('pi','protected','turn','My title',1,'manual_locked',5);
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,sync_status,sync_error,created,updated)
			VALUES('in-flight','claude','in-flight','turn','','Legacy title','claimed','','','','',1,2),
			      ('protected','pi','protected','turn','','My title','applied','orca','auto','writing','lost_readback',1,2),
			      ('queued','codex','queued','turn','','','queued','','','','',1,2);
		UPDATE events SET payload=CAST('{"fixture":"historical prompt"}' AS BLOB) WHERE id='queued';
	`)
	if err == nil {
		_, err = legacy.Exec("UPDATE settings SET provider='api',api_url=?,api_model='fixture' WHERE id=1", fakeModel.URL+"/v1")
	}
	if err != nil {
		_ = legacy.Close()
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "engine.sqlite3")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup, original, 0600); err != nil {
		t.Fatal(err)
	}
	sync := func(context.Context, string, string, string) error { writes.Add(1); return nil }
	for range 2 {
		e := engineAt(t, dir, sync)
		var version int
		if err := e.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
			t.Fatalf("upgrade or reopen yielded version %d: %v", version, err)
		}
		got := call[accepted](t, e, "title.ack", ackRequest{"claude", "in-flight", "in-flight", "Legacy title"})
		if got.Accepted {
			t.Fatal("ACK from before upgrade was accepted")
		}
		s, err := loadSession(ctx, e.db, "pi", "protected")
		if err != nil || !s.manual || s.protectionEpoch != 5 || s.title != "My title" {
			t.Fatalf("manual title changed: %+v, %v", s, err)
		}
		var status, syncError string
		if err := e.db.QueryRow("SELECT sync_status,sync_error FROM events WHERE id='protected'").Scan(&status, &syncError); err != nil ||
			status != "readback_required" || syncError != "lost_readback" {
			t.Fatalf("history changed: %q %q, %v", status, syncError, err)
		}
		var pendingPayload bool
		if err := e.db.QueryRow("SELECT status,payload IS NOT NULL FROM events WHERE id='queued'").Scan(&status, &pendingPayload); err != nil ||
			status != "interrupted" || pendingPayload {
			t.Fatalf("historical model job still has executable work: %q payload=%t, %v", status, pendingPayload, err)
		}
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if writes.Load() != 0 {
		t.Fatalf("replayed %d historical writes", writes.Load())
	}
	if modelCalls.Load() != 0 {
		t.Fatalf("replayed %d historical model calls", modelCalls.Load())
	}
	saved, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "engine.sqlite3")
	if err := os.WriteFile(restored, saved, 0600); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", restored+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var version int
	if err := old.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 19 {
		t.Fatalf("restored version %d: %v", version, err)
	}
	var status, title string
	if err := old.QueryRow("SELECT status,title FROM events WHERE id='in-flight'").Scan(&status, &title); err != nil ||
		status != "claimed" || title != "Legacy title" {
		t.Fatalf("backup did not preserve original v19 state: %q %q, %v", status, title, err)
	}
	if err := old.QueryRow("SELECT status FROM events WHERE id='queued'").Scan(&status); err != nil || status != "queued" {
		t.Fatalf("backup did not preserve original queue: %q, %v", status, err)
	}
}

func TestReleasedClaudeHookAgainstUpgradedEngine(t *testing.T) {
	old := os.Getenv("ATM_TEST_V083_PLUGINS")
	if old == "" {
		t.Skip("set ATM_TEST_V083_PLUGINS to plugins extracted from v0.8.3")
	}
	e := engineAt(t, t.TempDir(), nil)
	root := t.TempDir()
	script := `
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { appendFile, mkdir, writeFile } from "node:fs/promises";
const [moduleDir, root, url] = process.argv.slice(2);
const { handleClaude } = await import(pathToFileURL(join(moduleDir, "claude", "index.mjs")));
const sessionId = "upgrade-fixture";
const dir = join(root, "projects", "fixture");
await mkdir(dir, { recursive: true });
const transcript_path = join(dir, sessionId + ".jsonl");
const lines = [
  { type: "user", uuid: "prompt-1", message: { content: "Read an offline fixture" } },
  { type: "assistant", uuid: "reply-1", message: { content: "Fixture complete" } },
];
await writeFile(transcript_path, lines.map(line => JSON.stringify({sessionId, ...line})).join("\n") + "\n");
const input = { session_id: sessionId, transcript_path };
const calls = [];
const rpc = async (method, params) => {
  const result = await fetch(url, { method: "POST", body: JSON.stringify({method, params}) });
  if (!result.ok) throw new Error(await result.text());
  const reply = await result.json();
  calls.push({method, reply});
  return reply;
};
let confirmation;
const output = await handleClaude("prompt", { ...input, hook_event_name: "UserPromptSubmit" }, rpc, (...task) => {
  confirmation = task;
}, root);
const title = output.hookSpecificOutput?.sessionTitle;
if (title) {
  await appendFile(transcript_path, JSON.stringify({sessionId, type: "custom-title", customTitle: title}) + "\n");
  await handleClaude(...confirmation, rpc, undefined, root);
}
console.log(JSON.stringify({title, calls}));
`
	path := filepath.Join(root, "fixture.mjs")
	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var wire struct {
			Method string
			Params json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		ctx := r.Context()
		if wire.Method == "title.claim" {
			var p claimRequest
			if err := json.Unmarshal(wire.Params, &p); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			if _, err := e.db.ExecContext(ctx, "INSERT INTO sessions(agent,session_id,revision,title,manual) VALUES(?,?,?,'',0)", p.Agent, p.SessionID, p.Revision); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			if _, err := e.db.ExecContext(ctx, "INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated) VALUES('legacy-claim',?,?,?,'',?,'candidate','','',?,?)",
				p.Agent, p.SessionID, p.Revision, "Offline candidate title", e.now().UnixMilli(), e.now().UnixMilli()); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
		result, err := e.Handle(ctx, wire.Method, wire.Params)
		if err == nil && wire.Method == "title.claim" && result.(claimResponse).Candidate != nil {
			// 模拟旧 Hook 拿到候选后，新 Hook 已验证同一会话的数据来源。
			_, err = e.db.ExecContext(ctx, "INSERT INTO ingress_observations VALUES('claude','upgrade-fixture','fixture-version','verified-source')")
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if err := json.NewEncoder(w).Encode(result); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	cmd := exec.CommandContext(t.Context(), "node", path, old, root, server.URL)
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("released Claude hook: %v\n%s", err, got)
	}
	var reply struct {
		Title string
		Calls []struct {
			Method string
			Reply  struct {
				Status   string
				Accepted bool
			}
		}
	}
	if err := json.Unmarshal(got, &reply); err != nil {
		t.Fatalf("invalid host response %q: %v", got, err)
	}
	if reply.Title != "" || len(reply.Calls) != 1 || reply.Calls[0].Reply.Status != "upgrade_required" {
		t.Fatalf("released hook should be denied before writing: %s", got)
	}
}
