package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/desktop"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
	"github.com/yyxxd/agent-title-manager/internal/pluginmgr"
)

const replayNative = "6dfb3d8c-6914-4394-853f-999affec2f6b"
const replayReplacement = "e120991d-749c-4870-9666-cbbc891abb38"
const replayOrca = "44444444-4444-4444-8444-444444444444"

type registryReplaySource struct {
	agent, entry, session, file string
	source                      desktop.RegistrySource
	domain                      *sql.DB
	account                     string
	native                      string
	nativeRoot                  pluginmgr.NativeRegistryRoot
	manager                     *pluginmgr.Manager
}

func newRegistryReplaySource(t *testing.T, core *engine.Engine, root, agent, entry string) registryReplaySource {
	t.Helper()
	home, profile := filepath.Join(root, "home"), filepath.Join(root, "orca")
	t.Setenv("ORCA_USER_DATA_PATH", profile)
	t.Setenv("ORCA_CLI_COMMAND", filepath.Join(root, "unavailable-orca.exe"))
	mgr := pluginmgr.New(filepath.Join(root, "atm"), "")
	p := registryReplaySource{agent: agent, entry: entry, session: replayNative, account: home, native: replayNative, manager: mgr}
	var nativeDir string
	switch agent {
	case "codex":
		nativeDir = home
		p.file = filepath.Join(home, "sessions", "rollout-"+replayNative+".jsonl")
	case "claude":
		nativeDir = filepath.Join(home, "projects")
		p.file = filepath.Join(nativeDir, "project", replayNative+".jsonl")
	case "pi":
		nativeDir = filepath.Join(home, "sessions")
		p.file = filepath.Join(nativeDir, "project", "fixture_"+replayNative+".jsonl")
	case "antigravity":
		nativeDir = filepath.Join(home, "brain")
		if entry != "native" {
			sum := sha256.Sum256([]byte(replayOrca))
			nativeDir = filepath.Join(profile, "agy-sessions", hex.EncodeToString(sum[:16]), "brain")
		}
		p.file = filepath.Join(nativeDir, replayNative, ".system_generated", "logs", "transcript.jsonl")
	}
	for _, dir := range []string{home, nativeDir, profile} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if entry == "native" {
		p.nativeRoot = pluginmgr.NativeRegistryRoot{Agent: agent, Home: home, Path: nativeDir}
	} else {
		p.session = replayOrca
		p.domain = replayDatabase(t, filepath.Join(profile, "agent-session-domain.db"),
			"CREATE TABLE agent_session_records(session_id TEXT PRIMARY KEY,record_json TEXT)")
		bots := replayDatabase(t, filepath.Join(profile, "orchestration.db"), "CREATE TABLE bot_conversation_acts_for(session_id TEXT)")
		if entry == "bot" {
			if _, err := bots.Exec("INSERT INTO bot_conversation_acts_for VALUES(?)", p.session); err != nil {
				t.Fatal(err)
			}
		}
	}
	p.configure(core)
	return p
}

func (p *registryReplaySource) configure(core *engine.Engine) {
	if p.domain == nil {
		id := engine.SessionSource{Agent: p.agent, Entry: p.entry, Scope: p.nativeRoot.Scope()}
		p.source = nativeRegistrySource(core, p.manager, p.nativeRoot, id)
	} else {
		orca := &orcasync.Integration{ValidatePiAt: p.manager.ValidatePiAt}
		p.source = orcaRegistrySource(core, p.manager, orca, orcasync.RegistrySource(p.agent, p.entry))
	}
	p.source.Enabled = func(context.Context) (bool, error) { return true, nil }
}

func replayDatabase(t *testing.T, file, schema string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout=2500"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func (p registryReplaySource) record(t *testing.T, round int, outcome string) {
	t.Helper()
	// A fresh terminal record changes content and size to invalidate scanner caches.
	var transcript, transport, variable, handle string
	switch p.agent {
	case "codex":
		transcript = fmt.Sprintf("{\"type\":\"session_meta\",\"payload\":{\"id\":%q}}\n", p.native)
		terminal := map[string]string{"": "task_started", "success": "task_complete", "cancellation": "turn_aborted", "failure": "error"}[outcome]
		transcript += fmt.Sprintf("{\"type\":\"event_msg\",\"payload\":{\"type\":%q,\"turn_id\":\"fixture-%d\"}}\n", terminal, round)
		transport, variable = "codex-app-server", "CODEX_HOME"
	case "claude":
		role, stop := "user", ""
		if outcome == "success" || outcome == "failure" {
			role, stop = "assistant", "end_turn"
		}
		if outcome == "failure" {
			stop = "stop_sequence"
		}
		row := map[string]any{"type": role, "sessionId": p.native,
			"message": map[string]any{"stop_reason": stop, "content": strings.Repeat("fixture ", round+1)}}
		if outcome == "failure" {
			row["isApiErrorMessage"] = true
		}
		if outcome == "cancellation" || outcome == "cancellation_unverified" {
			if outcome == "cancellation" {
				row["interruptedByCancel"] = true
			}
			row["message"] = map[string]any{"content": []map[string]string{{"type": "text", "text": "[Request interrupted by user]"}}}
		}
		transcript = string(replayJSON(row)) + "\n"
		transport, variable = "claude-sdk", "CLAUDE_CONFIG_DIR"
	case "pi":
		role := "user"
		stop := map[string]string{"success": "stop", "cancellation": "aborted", "failure": "error"}[outcome]
		if stop != "" {
			role = "assistant"
		}
		transcript = fmt.Sprintf("{\"type\":\"session\",\"version\":3,\"id\":%q}\n{\"type\":\"message\",\"id\":\"fixture-%d\",\"parentId\":null,\"message\":{\"role\":%q,\"stopReason\":%q}}\n",
			p.native, round, role, stop)
		transport, variable, handle = "jsonl-rpc", "PI_CODING_AGENT_DIR", p.file
	case "antigravity":
		kind, source := "USER_INPUT", "USER_EXPLICIT"
		if outcome == "success" {
			kind, source = "PLANNER_RESPONSE", "MODEL"
		}
		if outcome == "failure" {
			kind, source = "ERROR_MESSAGE", "MODEL"
		}
		transcript = fmt.Sprintf("{\"type\":%q,\"source\":%q,\"step_index\":%d,\"status\":\"DONE\"}\n", kind, source, round)
		transport, variable = "acp", "GEMINI_HOME"
	}
	p.writeTranscript(t, transcript)
	if p.domain == nil {
		return
	}
	if handle == "" {
		handle = p.native
	}
	account := map[string]string{"variable": variable, "path": p.account}
	state := "settled"
	if outcome == "" {
		state = "running"
	}
	record := map[string]any{
		"sessionId": p.session, "schemaVersion": 2, "provider": p.agent, "accountHome": account,
		"location":            map[string]string{"executionHostId": "local", "workspaceKind": "git-worktree"},
		"providerHandleChain": []map[string]any{{"handle": map[string]string{"transport": transport, "agent": p.agent, "nativeId": handle}}},
		"lastTurn":            map[string]any{"state": state, "outcome": outcome, "at": time.Now().UnixMilli(), "id": fmt.Sprintf("round-%d", round)},
	}
	if p.agent == "antigravity" {
		record["launchedAccount"] = map[string]any{"accountHome": account}
	}
	wire, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.domain.Exec("INSERT OR REPLACE INTO agent_session_records VALUES(?,?)", p.session, string(wire)); err != nil {
		t.Fatal(err)
	}
}

func (p registryReplaySource) writeTranscript(t *testing.T, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p.file), 0700); err != nil {
		t.Fatal(err)
	}
	// Publish complete JSONL atomically so this test controls when settlement begins.
	tmp := p.file + ".next"
	if err := os.WriteFile(tmp, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; ; attempt++ {
		err := os.Rename(tmp, p.file)
		if err == nil {
			return
		}
		if !errors.Is(err, os.ErrPermission) || attempt == 30 {
			t.Fatal(err)
		}
		// Windows can deny a fixture rename while the scanner has the old
		// file open. Keep the original content until that read has drained.
		time.Sleep(10 * time.Millisecond)
	}
}
