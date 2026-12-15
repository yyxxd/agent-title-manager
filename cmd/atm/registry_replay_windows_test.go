package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/ipc"
)

const replayTitle = "🧩 构建｜修复路径"

func TestRegistryReplaySourceToDurableQueue(t *testing.T) {
	if os.Getenv("ATM_TEST_ISOLATION_ROOT") == "" {
		t.Skip("run through tests/acceptance/run-isolated.ps1")
	}
	for _, agent := range []string{"antigravity", "codex", "claude", "pi"} {
		for _, entry := range []string{"native", "orca", "bot"} {
			t.Run(agent+"/"+entry, func(t *testing.T) { replayRegistryEntry(t, agent, entry) })
		}
	}
}

func replayRegistryEntry(t *testing.T, agent, entry string) {
	t.Helper()
	root := t.TempDir()
	data := filepath.Join(root, "atm")
	t.Setenv("ATM_DATA_DIR", data)
	_, pipe, err := ipc.Profile()
	if err != nil || pipe == "" {
		t.Fatalf("fixture IPC scope: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var orcaWrites atomic.Int32
	files := replayTitleFiles{native: filepath.Join(root, "native-title"), orca: filepath.Join(root, "orca-title"), orcaWrites: &orcaWrites}
	for path, title := range map[string]string{files.native: "", files.orca: "Fixture Orca baseline"} {
		if err := os.WriteFile(path, []byte(title), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var forwarding, orcaOnline atomic.Bool
	var orcaAttempts atomic.Int32
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		action := `{"action":"keep","reason":"same goal"}`
		if calls.Add(1) == 1 {
			title, _ := json.Marshal(replayTitle)
			action = `{"action":"rename","reason":"goal","title":` + string(title) + "}"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": action}}}})
	}))
	defer api.Close()
	syncer := func(ctx context.Context, id, expected, title string) error {
		orcaAttempts.Add(1)
		if !orcaOnline.Load() {
			return errors.New("fixture Orca endpoint unavailable")
		}
		return files.writeOrca(ctx, id, expected, title)
	}
	core, err := engine.Open(data, syncer)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if core != nil {
			_ = core.Close()
		}
	}()
	if _, err := core.Handle(ctx, "settings.save", replayJSON(map[string]any{
		"provider": "api", "apiBaseUrl": api.URL + "/v1", "apiModel": "fixture",
	})); err != nil {
		t.Fatal(err)
	}

	p := newRegistryReplaySource(t, core, root, agent, entry)
	service, pending := startRegistryReplayService(t, ctx, core, pipe, p, files, &forwarding)
	defer func() {
		if service != nil {
			if err := service.ServiceShutdown(); err != nil {
				t.Error(err)
			}
		}
	}()
	db, err := sql.Open("sqlite", filepath.Join(data, "engine.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	p.record(t, 0, "")
	p.reconcile(t, ctx, core)
	replayInactiveState(t, ctx, db, "awaiting_content")
	p.record(t, 91, "failure")
	p.reconcile(t, ctx, core)
	replayInactiveState(t, ctx, db, "failed")
	if entry == "native" && agent == "claude" {
		p.record(t, 90, "cancellation_unverified")
		p.reconcile(t, ctx, core)
		replayInactiveState(t, ctx, db, "awaiting_content")
	}
	if entry == "native" && agent == "antigravity" {
		// Without a native cancellation marker a new user input remains pending.
		p.record(t, 92, "")
		p.reconcile(t, ctx, core)
		replayInactiveState(t, ctx, db, "awaiting_content")
	} else {
		p.record(t, 92, "cancellation")
		p.reconcile(t, ctx, core)
		replayInactiveState(t, ctx, db, "cancelled")
	}
	p.breakFormat(t)
	p.reconcile(t, ctx, core)
	replayInactiveState(t, ctx, db, "format_error")
	waitReplayRecord(t, ctx, core, p, "attention", func(row replayVisibleRow) bool {
		return row.State == "format_error" && row.Reason == "format_changed"
	})

	previous := replayRegistryWorkerFormat(t, ctx, core, p, pending)
	for round := 1; round <= 2; round++ {
		p.record(t, round, "success")
		p.reconcile(t, ctx, core)
		item := replayAwaitSighting(t, ctx, pending, previous)
		previous = item.Revision
		waitReplayRecord(t, ctx, core, p, "all", func(row replayVisibleRow) bool {
			return row.State == "ready" && row.Revision == item.Revision
		})
		if replayCount(db, "SELECT count(*) FROM event_inbox") != round-1 {
			t.Fatal("source discovery unexpectedly submitted a naming event")
		}
		replayOffer(t, ctx, pipe, core, p, item, files, round)
		if round == 1 {
			waitRegistryReplay(t, ctx, func() bool {
				return replayCount(db, "SELECT count(*) FROM event_inbox WHERE status='retryable_failed'") == 1
			}, "durable retry after interrupted forwarding")
			if err := service.ServiceShutdown(); err != nil {
				service = nil
				t.Fatal(err)
			}
			service = nil
			if err := core.Close(); err != nil {
				core = nil
				t.Fatal(err)
			}
			core, err = engine.Open(data, syncer)
			if err != nil {
				t.Fatal(err)
			}
			p.configure(core)
			forwarding.Store(true)
			service, pending = startRegistryReplayService(t, ctx, core, pipe, p, files, &forwarding)
			replayNativeWrite(t, ctx, pipe, core, p, item, files)
		}
		want := round
		waitRegistryReplay(t, ctx, func() bool {
			return replayCount(db, "SELECT count(*) FROM event_inbox WHERE status='applied'") == want
		}, "delivered round")
		status := "applied"
		if round == 2 {
			status = "kept"
		}
		waitRegistryReplay(t, ctx, func() bool {
			var recorded string
			return db.QueryRow("SELECT status FROM events WHERE revision=? AND native_only=0", item.Revision).Scan(&recorded) == nil && recorded == status
		}, "recorded naming terminal state")
		waitReplayRecord(t, ctx, core, p, "all", func(row replayVisibleRow) bool {
			return row.Revision == item.Revision && row.NamingStatus == status
		})
		if round == 1 && entry != "native" {
			waitRegistryReplay(t, ctx, func() bool {
				return replayCount(db, "SELECT count(*) FROM events WHERE sync_status='pending' AND sync_error<>''") == 1
			}, "Orca retry with the native title already recorded")
			replayAssertTitle(t, files.native, replayTitle)
			replayAssertTitle(t, files.orca, "Fixture Orca baseline")
			orcaOnline.Store(true)
			waitRegistryReplay(t, ctx, func() bool {
				return replayCount(db, "SELECT count(*) FROM title_operations WHERE op_id LIKE 'orca:%' AND readback_confirmed=1") == 1
			}, "Orca independent readback")
		}
		recovery := "completed"
		if round == 2 {
			recovery = "kept"
		}
		waitReplayRecord(t, ctx, core, p, "all", func(row replayVisibleRow) bool {
			return row.Revision == item.Revision && row.RecoveryStatus == recovery
		})
	}
	if n := replayCount(db, "SELECT count(*) FROM event_inbox"); n != 2 {
		t.Fatalf("wrong durable intake count: %d", n)
	}
	if n := replayCount(db, "SELECT count(*) FROM title_operations WHERE op_id LIKE 'event:%' AND write_started=1 AND readback_confirmed=1"); n != 1 {
		t.Fatalf("native write count=%d", n)
	}
	wantOrca := "Fixture Orca baseline"
	if entry != "native" {
		wantOrca = replayTitle
		if orcaAttempts.Load() < 2 {
			t.Fatal("Orca endpoint failure was not retried")
		}
		if got := orcaWrites.Load(); got != 1 {
			t.Fatalf("Orca endpoint performed %d writes", got)
		}
	} else if got := orcaWrites.Load(); got != 0 {
		t.Fatalf("unbound native endpoint performed %d Orca writes", got)
	}
	for path, want := range map[string]string{files.native: replayTitle, files.orca: wantOrca} {
		replayAssertTitle(t, path, want)
	}
	replayVerifyLockAndBinding(t, ctx, pipe, core, db, p, files, wantOrca)
}

func replayInactiveState(t *testing.T, ctx context.Context, db *sql.DB, want string) {
	t.Helper()
	waitRegistryReplay(t, ctx, func() bool {
		var state string
		return db.QueryRow("SELECT state FROM session_registry").Scan(&state) == nil && state == want
	}, "registry state "+want)
	if count := replayCount(db, "SELECT count(*) FROM event_inbox"); count != 0 {
		t.Fatalf("%s turn entered inbox: %d", want, count)
	}
}

func (p registryReplaySource) reconcile(t *testing.T, ctx context.Context, core *engine.Engine) {
	t.Helper()
	id := p.source.Identity
	source := engine.DigestTitle(strings.Join([]string{id.Agent, id.Entry, id.Scope}, "\x00"))
	result, err := core.Handle(ctx, "records.reconcile", replayJSON(map[string]string{"sourceId": source}))
	if err != nil {
		t.Fatal(err)
	}
	request := replayJSON(map[string]string{"requestId": result.(engine.SessionReconcile).RequestID})
	waitRegistryReplay(t, ctx, func() bool {
		result, err := core.Handle(ctx, "records.reconcile.status", request)
		if err != nil {
			t.Fatal(err)
		}
		receipt := result.(engine.SessionReconcile)
		if receipt.Status == "failed" {
			t.Fatalf("source reconcile failed: %s", receipt.Reason)
		}
		return receipt.Status == "completed"
	}, "source reconcile completion")
}

func replayAwaitSighting(t *testing.T, ctx context.Context, ch <-chan engine.SessionSighting, previous string) engine.SessionSighting {
	t.Helper()
	for {
		select {
		case item := <-ch:
			if item.State == "ready" && item.Verified && !item.Historical && item.Revision != previous {
				return item
			}
		case <-ctx.Done():
			t.Fatal("no current settled source item")
		}
	}
}

func replayCount(db *sql.DB, query string) int {
	var count int
	if db.QueryRow(query).Scan(&count) != nil {
		return -1
	}
	return count
}

func waitRegistryReplay(t *testing.T, ctx context.Context, predicate func() bool, step string) {
	t.Helper()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for !predicate() {
		select {
		case <-ctx.Done():
			t.Fatalf("%s: %v", step, ctx.Err())
		case <-tick.C:
		}
	}
}

func replayJSON(value any) json.RawMessage {
	wire, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("fixture JSON: %v", err))
	}
	return wire
}
