package pluginmgr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/ipc"
	"golang.org/x/sys/windows"
)

func TestAntigravityIsolatedCmdHookRoundTripWithRealBridge(t *testing.T) {
	if _, err := exec.LookPath("node.exe"); err != nil {
		t.Skip("Node.js is unavailable")
	}
	root := t.TempDir()
	profile := filepath.Join(root, "ATM Data")
	host := filepath.Join(root, "Gemini Config")
	data := filepath.Join(root, "Native Sessions")
	bundle := filepath.Join(root, "Bundled Runtime", "plugins")
	t.Setenv("ATM_DATA_DIR", profile)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", host)
	t.Setenv("ANTIGRAVITY_DATA_DIR", data)
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", "")
	t.Setenv("GEMINI_HOME", "")
	t.Setenv("ATM_ANTIGRAVITY_WORKER", "")
	t.Setenv("ORCA_CLI_COMMAND", filepath.Join(root, "orca-offline.exe"))
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(root, "Orca Data"))
	t.Setenv("USERPROFILE", root)
	t.Setenv("HOME", root)

	buildCtx, cancelBuild := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelBuild()
	source, err := filepath.Abs("../../plugins/antigravity")
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(bundle, "antigravity")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := copyLocal(buildCtx, source, target); err != nil {
		t.Fatal(err)
	}
	bridge := filepath.Join(filepath.Dir(bundle), "atm-bridge.exe")
	cmd := exec.CommandContext(buildCtx, "go", "build", "-o", bridge, "./cmd/atm-bridge")
	cmd.Dir = "../.."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build test bridge: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	_, scope, err := ipc.Profile()
	if err != nil || scope == "" {
		t.Fatal("isolated pipe scope required")
	}
	listener, err := ipc.Listen(scope)
	if err != nil {
		t.Fatal(err)
	}
	const (
		id      = "b68b5391-bfed-45ae-948e-259bb4abf012"
		title   = "修复标题｜隔离验收"
		private = "synthetic-body-must-not-enter-diagnostics"
	)
	var nativeTitle atomic.Value
	nativeTitle.Store("")
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			ConversationID string `json:"conversationId"`
			Annotations    struct{ Title string }
		}
		if r.Method != http.MethodPost || r.Header.Get("x-antigravity-csrf-token") != "fixture-csrf" ||
			json.NewDecoder(r.Body).Decode(&p) != nil || p.ConversationID != id {
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/product.v1.ConversationService/UpdateConversation":
			nativeTitle.Store(p.Annotations.Title)
		case "/product.v1.ConversationService/GetConversation":
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"conversationId": p.ConversationID,
			"annotations":    map[string]string{"title": nativeTitle.Load().(string)},
		})
	}))
	t.Cleanup(service.Close)
	t.Setenv("ANTIGRAVITY_LS_ADDRESS", service.URL)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fixture-csrf")
	path := filepath.Join(data, "brain", id, ".system_generated", "logs", "transcript.jsonl")
	writeFixture(t, path, `{"type":"USER_INPUT","source":"USER_EXPLICIT","step_index":1,"content":"`+private+`"}`+"\n"+
		`{"type":"PLANNER_RESPONSE","source":"MODEL","step_index":2,"content":"synthetic response","status":"DONE"}`+"\n")
	serverDone := make(chan error, 1)
	acknowledged := make(chan struct{}, 1)
	var mu sync.Mutex
	var revision, scopeProof string
	var authorized bool
	go func() {
		serverDone <- ipc.Serve(ctx, listener, func(_ context.Context, method string, body json.RawMessage) (any, error) {
			mu.Lock()
			defer mu.Unlock()
			var request map[string]any
			if json.Unmarshal(body, &request) != nil || request["agent"] != "antigravity" || request["sessionId"] != id {
				return nil, errors.New("unexpected fixture request")
			}
			switch method {
			case "event.eligibility":
				return map[string]any{"epoch": 0, "observationVersion": "fixture-current"}, nil
			case "event.submit":
				revision, _ = request["revision"].(string)
				observation, _ := request["observation"].(map[string]any)
				scopeProof, _ = observation["scope"].(string)
				if revision == "" || len(scopeProof) != 64 || observation["version"] != "fixture-current" ||
					!strings.Contains(string(body), private) {
					return nil, errors.New("snapshot missing")
				}
				return map[string]bool{"accepted": true}, nil
			case "title.claim":
				if revision == "" || request["revision"] != revision || request["currentTitle"] != "" || request["sourceScope"] != scopeProof ||
					request["nativeWriteProtocol"] != float64(1) {
					return nil, errors.New("incorrect candidate claim")
				}
				if request["writeToken"] == "fixture-permit" && request["id"] == "fixture" {
					authorized = true
					return map[string]string{"status": "authorized"}, nil
				}
				return map[string]any{"candidate": map[string]string{"id": "fixture", "title": title,
					"baseTitle": "", "revision": revision, "writeToken": "fixture-permit"}}, nil
			case "title.ack":
				if !authorized || request["id"] != "fixture" || request["observedTitle"] != title ||
					request["sourceScope"] != scopeProof || request["writeToken"] != "fixture-permit" {
					return nil, errors.New("incorrect title readback")
				}
				acknowledged <- struct{}{}
				return map[string]any{"accepted": true, "syncStatus": "unbound"}, nil
			}
			return nil, errors.New("unknown test method")
		})
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		if err := <-serverDone; err != nil {
			t.Error(err)
		}
	})

	m := New(profile, bundle)
	mustInvoke(t, m, "enable", request{ID: "antigravity"})
	state, err := m.load()
	if err != nil {
		t.Fatal(err)
	}
	dir := m.packageDir(state.Items["antigravity"].release)
	var settings map[string]map[string][]struct{ Command string }
	if err := json.Unmarshal([]byte(readFixture(t, filepath.Join(host, "hooks.json"))), &settings); err != nil {
		t.Fatal(err)
	}
	command := settings["agent-title-manager"]["Stop"][0].Command
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	cmdPath := filepath.Join(systemDir, "cmd.exe")
	cmd = exec.CommandContext(ctx, cmdPath)
	hideProcess(cmd)
	cmd.SysProcAttr.CmdLine = `"` + cmdPath + `" /d /c "` + command + `"`
	input, _ := json.Marshal(map[string]string{"conversation_id": id, "transcript_path": path, "hookEventName": "Stop", "unused": private})
	cmd.Stdin = strings.NewReader(string(input))
	if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != `{"decision":""}` {
		t.Fatalf("hook response %q, %v", out, err)
	}
	select {
	case <-acknowledged:
	case <-ctx.Done():
		wire, _ := os.ReadFile(filepath.Join(dir, "antigravity-diagnostics.log"))
		t.Fatalf("no readback acknowledgement: %s", wire)
	}
	if nativeTitle.Load().(string) != title {
		t.Fatal("official fixture did not retain the confirmed title")
	}
	var diagnostics string
	for ctx.Err() == nil {
		diagnostics = readFixture(t, filepath.Join(dir, "antigravity-diagnostics.log"))
		if strings.Contains(diagnostics, "worker.completed") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, stage := range []string{"hook.received", "submit.accepted", "claim.ready", "write.official.confirmed", "worker.completed"} {
		if !strings.Contains(diagnostics, stage) {
			t.Fatalf("missing stage %s in %s", stage, diagnostics)
		}
	}
	if strings.Contains(diagnostics, private) || strings.Contains(diagnostics, title) || strings.Contains(diagnostics, id) {
		t.Fatal("diagnostics leaked conversation data")
	}
	t.Log("cmd.exe → installed Hook → isolated Windows named pipe → submit/claim → native annotation → acknowledged readback")
}
