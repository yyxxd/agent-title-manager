package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/ipc"
)

// Run the production reader and adapter. Hold the bridge request until the
// next lease has been issued, then deliver it through the desktop pipe.
func captureClaudeOffer(t *testing.T, ctx context.Context, p registryReplaySource, token, prompt, answer string) map[string]any {
	t.Helper()
	at := time.Now().UTC().Format(time.RFC3339Nano)
	p.writeTranscript(t, fmt.Sprintf(`{"sessionId":%q,"type":"user","uuid":"user1","timestamp":%q,"message":{"content":%q}}
{"sessionId":%q,"type":"assistant","uuid":"reply1","timestamp":%q,"message":{"stop_reason":"end_turn","content":%q}}
`, p.native, at, prompt, p.native, at, answer))
	dir := t.TempDir()
	adapter, err := filepath.Abs("../../plugins/claude")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"client", "index", "transcript"} {
		src := fmt.Sprintf("export * from %q;\n", "file:///"+filepath.ToSlash(filepath.Join(adapter, name+".mjs")))
		if name == "client" {
			src += `
 import {writeFileSync} from "node:fs";
 export const readRuntime=()=>({});
 export const bridge=()=>async (method,params)=>{
 if(method==="event.eligibility")return {epoch:0,observationVersion:""};
 if(method!=="event.submit")throw Error(method);
 writeFileSync(new URL("./offer.json",import.meta.url),JSON.stringify(params));
 return {accepted:true};
 };`
		}
		if err := os.WriteFile(filepath.Join(dir, name+".mjs"), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile("../../internal/pluginmgr/registry-recovery.mjs")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "node", "--input-type=module", "-e", string(script), dir, "claude", p.account, p.native, p.file, "1", token)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), `"done":true`) {
		t.Fatalf("reader %s %v", out, err)
	}
	wire, err := os.ReadFile(filepath.Join(dir, "offer.json"))
	if err != nil {
		t.Fatal(err)
	}
	var offer map[string]any
	if err := json.Unmarshal(wire, &offer); err != nil || offer["recoveryToken"] != token {
		t.Fatal(err)
	}
	return offer
}

func TestExpiredReaderIPC(t *testing.T) {
	if os.Getenv("ATM_TEST_ISOLATION_ROOT") == "" {
		t.Skip("isolated replay only")
	}
	for _, answer := range []string{"same", "different"} {
		t.Run(answer, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			root := t.TempDir()
			data := filepath.Join(root, "atm")
			t.Setenv("ATM_DATA_DIR", data)
			_, pipe, err := ipc.Profile()
			if err != nil || pipe == "" {
				t.Fatal(err)
			}
			var calls, stale atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body any
				if json.NewDecoder(r.Body).Decode(&body) != nil || strings.Contains(string(replayJSON(body)), "expired-prompt") {
					stale.Add(1)
				}
				calls.Add(1)
				content := string(replayJSON(map[string]string{"action": "rename", "reason": "goal", "title": replayTitle}))
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": content}}}})
			}))
			defer api.Close()
			core, err := engine.Open(data, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer core.Close()
			if _, err := core.Handle(ctx, "settings.save", replayJSON(map[string]string{"provider": "api", "apiBaseUrl": api.URL + "/v1", "apiModel": "fixture"})); err != nil {
				t.Fatal(err)
			}
			p := newRegistryReplaySource(t, core, root, "claude", "native")
			source := p.source.Identity
			// Freeze the registry observation while the native file advances.
			item := engine.SessionSighting{SessionID: p.native, NativeID: p.native, NativeScope: source.Scope, State: "ready", Revision: engine.DigestTitle(`["user1","reply1","same"]`), Verified: true}
			if err := core.ObserveSessions(ctx, source, []engine.SessionSighting{item}, nil); err != nil {
				t.Fatal(err)
			}
			p.source.ReadPage = func(context.Context, engine.SourceCoverage) ([]engine.SessionSighting, string, error) {
				return []engine.SessionSighting{item}, "", nil
			}
			files := replayTitleFiles{native: filepath.Join(root, "native"), orca: filepath.Join(root, "orca-title")}
			for path, title := range map[string]string{files.native: "", files.orca: "Fixture Orca baseline"} {
				if err := os.WriteFile(path, []byte(title), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var forwarding atomic.Bool
			forwarding.Store(true)
			service, _ := startRegistryReplayService(t, ctx, core, pipe, p, files, &forwarding)
			defer service.ServiceShutdown()
			db := replayDatabase(t, filepath.Join(data, "engine.sqlite3"), "SELECT 1")
			claim := func() engine.SessionSighting {
				x := item
				if ok, err := core.StartRegistryRecovery(ctx, source, &x); err != nil || !ok {
					t.Fatal(ok, err)
				}
				return x
			}
			read := func(x engine.SessionSighting, prompt, answer string) map[string]any {
				token, err := core.RegistryRecoveryToken(ctx, source, x)
				if err != nil {
					t.Fatal(err)
				}
				return captureClaudeOffer(t, ctx, p, token, prompt, answer)
			}
			old := claim()
			first := read(old, "expired-prompt", answer)
			if _, err := db.Exec("UPDATE session_recovery_attempts SET due=0"); err != nil {
				t.Fatal(err)
			}
			current := claim()
			next := read(current, "current-prompt", "same")
			if (first["revision"] == next["revision"]) != (answer == "same") {
				t.Fatal("unexpected transcript revisions")
			}
			late, err := ipc.Call(ctx, pipe, ipc.Request{V: 1, Method: "event.submit", Params: replayJSON(first)})
			if err != nil {
				t.Fatal(err)
			}
			if late.OK || replayCount(db, "SELECT count(*) FROM event_inbox") != 0 {
				t.Errorf("expired reader occupied inbox: %s", late.Result)
			}
			if err := core.FinishRegistryRecovery(ctx, source, old, true); err != nil {
				t.Fatal(err)
			}
			type receipt struct{ Accepted, Duplicate bool }
			for n := range 2 {
				r := replayIPC[receipt](t, ctx, pipe, "event.submit", next)
				if !r.Accepted || r.Duplicate != (n == 1) {
					t.Errorf("current offer %d: %+v", n, r)
				}
			}
			if err := core.FinishRegistryRecovery(ctx, source, current, true); err != nil {
				t.Fatal(err)
			}
			waitRegistryReplay(t, ctx, func() bool { return calls.Load() > 0 }, "model input")
			if stale.Load() != 0 || replayCount(db, "SELECT count(*) FROM event_inbox WHERE json_extract(payload_json,'$.turns[0].text')='current-prompt'") != 1 {
				t.Fatalf("stale model requests=%d; current payload displaced", stale.Load())
			}
			nativeItem := item
			nativeItem.Revision = next["revision"].(string)
			replayNativeWrite(t, ctx, pipe, core, p, nativeItem, files)
			waitRegistryReplay(t, ctx, func() bool {
				return replayCount(db, "SELECT count(*) FROM session_recovery_attempts WHERE phase='completed'") == 1
			}, "final receipt")
			if calls.Load() != 1 || replayCount(db, "SELECT count(*) FROM title_operations WHERE write_started=1 AND readback_confirmed=1") != 1 || replayCount(db, "SELECT count(*) FROM event_inbox") != 1 {
				t.Fatal("unexpected duplicate")
			}
			replayAssertTitle(t, files.native, replayTitle)
			t.Logf("confirmed native writes=1, stale model requests=%d", stale.Load())
		})
	}
}
