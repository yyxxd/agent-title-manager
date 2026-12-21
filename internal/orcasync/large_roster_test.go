package orcasync

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestLargeRosterCoverage(t *testing.T) {
	for _, n := range []int{12, 13, 37} {
		for _, mode := range []string{"complete", "duplicate", "truncated", "timeout"} {
			t.Run(fmt.Sprintf("%d/%s", n, mode), func(t *testing.T) {
				var calls, active, peak atomic.Int32
				run := func(ctx context.Context, args ...string) ([]byte, error) {
					if args[1] == "list" {
						bots := []map[string]string{}
						for j := range n {
							bots = append(bots, map[string]string{"id": fmt.Sprintf("owner%d", j), "name": fmt.Sprintf("name%d", j)})
						}
						return envelope(map[string]any{"bots": bots}), nil
					}
					calls.Add(1)
					k := active.Add(1)
					defer active.Add(-1)
					for v := peak.Load(); k > v && !peak.CompareAndSwap(v, k); v = peak.Load() {
					}
					time.Sleep(time.Millisecond)
					last := args[3] == fmt.Sprintf("owner%d", n-1)
					if last && mode == "timeout" {
						return nil, context.DeadlineExceeded
					}
					chats := []map[string]string{}
					if last || args[3] == "owner0" && mode == "duplicate" {
						chats = append(chats, map[string]string{"id": "target", "botId": args[3], "title": "held"})
					}
					return envelope(map[string]any{"chats": chats, "truncated": last && mode == "truncated"}), nil
				}
				start := time.Now()
				chats, ok := localBotChats(t.Context(), run, func(string) bool { return true })
				t.Logf("owners=%d calls=%d peak=%d elapsed=%v", n, calls.Load(), peak.Load(), time.Since(start))
				match, found := chats["target"]
				if peak.Load() > 12 || int(calls.Load()) != n || ok != (mode == "complete" || mode == "duplicate") ||
					mode == "complete" && match.owner != fmt.Sprintf("owner%d", n-1) ||
					mode == "duplicate" && (!found || match.owner != "" || match.name != "") {
					t.Fatal(ok, chats)
				}
			})
		}
	}
}

func TestFolderRegistryLargeRoster(t *testing.T) {
	profile := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", profile)
	db := makeACPDatabase(t, profile)
	ledger, err := sql.Open("sqlite", filepath.Join(profile, "orchestration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	if _, err := ledger.Exec("CREATE TABLE bot_conversation_acts_for(session_id TEXT)"); err != nil {
		t.Fatal(err)
	}
	account := t.TempDir()
	for _, id := range []string{"regular", "direct"} {
		if _, err := db.Exec(`INSERT INTO agent_session_records VALUES(?,json_object('schemaVersion',2,'sessionId',?,'provider','claude',
 'location',json_object('executionHostId','local','workspaceKind','folder'),
 'accountHome',json_object('variable','CLAUDE_CONFIG_DIR','path',?),
 'providerHandleChain',json_array(json_object('handle',json_object('agent','claude','transport','claude-sdk','nativeId',?))),
 'lastTurn',json_object('at',100,'state','settled','outcome','success')))`, id, id, account, map[string]string{"regular": acpNative, "direct": manualNative}[id]); err != nil {
			t.Fatal(err)
		}
	}
	e, err := engine.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	duplicate := false
	i := Integration{Enabled: alwaysEnabled, run: func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] == "agent" {
			return envelope(map[string]any{"agents": []any{}}), nil
		}
		if args[1] == "list" {
			var bots []map[string]string
			for j := range 13 {
				bots = append(bots, map[string]string{"id": fmt.Sprint("bot", j), "name": fmt.Sprint("Name", j)})
			}
			return envelope(map[string]any{"bots": bots}), nil
		}
		if args[3] == "bot12" || duplicate && args[3] == "bot0" {
			return envelope(map[string]any{"chats": []map[string]string{{"id": "direct", "title": "held"}}}), nil
		}
		return envelope(map[string]any{"chats": []any{}}), nil
	}}
	for entry, id := range map[string]string{"bot": "direct", "orca": "regular"} {
		rows, _, err := i.ReadRegistryPage(t.Context(), e, RegistrySource("claude", entry), engine.SourceCoverage{StartedAt: 1})
		if err != nil || len(rows) != 1 || rows[0].SessionID != id || !rows[0].Verified || rows[0].State != "ready" {
			t.Errorf("%s %+v %v", entry, rows, err)
		}
	}
	if got := i.RecordNames(t.Context(), []engine.RecordIdentity{{Agent: "claude", OrcaID: "direct", Kind: "bot"}}); got["direct"].Name != "Name12" {
		t.Fatal(got)
	}
	duplicate = true
	for _, entry := range []string{"bot", "orca"} {
		rows, _, err := i.ReadRegistryPage(t.Context(), e, RegistrySource("claude", entry), engine.SourceCoverage{StartedAt: 1})
		states := map[string]string{}
		for _, row := range rows {
			states[row.SessionID] = row.State
		}
		if err != nil || entry == "bot" && len(rows) != 0 || entry == "orca" && (states["regular"] != "ready" || states["direct"] != "identity_unverified") {
			t.Errorf("%s %+v %v", entry, rows, err)
		}
	}
	if got := i.RecordNames(t.Context(), []engine.RecordIdentity{{Agent: "claude", OrcaID: "direct", Kind: "bot"}}); len(got) != 0 {
		t.Fatal(got)
	}
}
