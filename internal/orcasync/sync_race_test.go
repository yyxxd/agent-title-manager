package orcasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestEngineOrcaSyncRejectsChangesDuringNativeRead(t *testing.T) {
	for _, change := range []string{"manual ownership", "manual before native read", "native manual ownership", "revision", "remote binding", "local binding"} {
		t.Run(change, func(t *testing.T) {
			const original, title = "Codex Chat", "规范标题"
			fixture := &cliFixture{t: t, title: original, write: true}
			mapping, origin := "codex_chat", titleAuto
			var core *engine.Engine
			i := Integration{
				Enabled: alwaysEnabled,
				origin:  func(context.Context, string, string, string) string { return origin },
				run: func(ctx context.Context, args ...string) ([]byte, error) {
					if args[0] == "agent" && args[1] == "show" && args[2] == nativeFixture {
						if change == "manual before native read" {
							origin = titleManual
						}
						return providerMapping(mapping)
					}
					return fixture.run(ctx, args...)
				},
			}
			i.ReadNative = func(ctx context.Context, _, _, _ string) (string, error) {
				observed := map[string]any{
					"agent": "codex", "sessionId": nativeFixture, "revision": "next-revision",
					"currentTitle": title, "titleOrigin": "auto", "turns": []any{},
				}
				switch change {
				case "manual ownership", "manual before native read":
					origin = titleManual
					return title, nil
				case "native manual ownership":
					observed["titleOrigin"] = "manual"
				case "remote binding":
					mapping = "new_chat"
					return title, nil
				case "local binding":
					observed["nativeTitleOnly"] = true
					observed["orcaSessionId"] = "new_chat"
					observed["orcaTitle"] = title
					observed["orcaTitleOrigin"] = "auto"
				}
				wire, err := json.Marshal(observed)
				if err != nil {
					return "", err
				}
				_, err = core.Handle(ctx, "event.submit", wire)
				return title, err
			}
			dir := t.TempDir()
			var err error
			core, err = engine.Open(dir, func(ctx context.Context, id, expected, title string) error {
				err := i.SyncVerified(ctx, id, expected, title, "codex", nativeFixture, nativeFixture)
				if errors.Is(err, ErrSkipped) {
					return engine.ErrSyncSkipped
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = core.Close() })
			engineRPC(t, core, "event.submit", map[string]any{
				"agent": "codex", "sessionId": nativeFixture, "revision": "first-native",
				"currentTitle": title, "titleOrigin": "auto", "turns": []any{}, "nativeTitleOnly": true,
				"orcaSessionId": "codex_chat", "orcaTitle": original, "orcaTitleOrigin": "auto", "orcaNativeHandle": nativeFixture,
			}, nil)
			want := "stale"
			if change == "remote binding" || change == "manual ownership" || change == "manual before native read" {
				want = "skipped"
			}
			assertNoPersistedOrcaSync(t, dir, want)
			if err := core.Close(); err != nil {
				t.Fatal(err)
			}
			if fixture.writes != 0 || fixture.title != original {
				t.Fatalf("stale operation reached Orca: writes=%d title=%q", fixture.writes, fixture.title)
			}
		})
	}
}

func assertNoPersistedOrcaSync(t *testing.T, dir, want string) {
	t.Helper()
	db, err := sql.Open("sqlite", databaseURI(filepath.Join(dir, "engine.sqlite3"), nil))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	var status, managed string
	var confirmed int
	for ctx.Err() == nil {
		err = db.QueryRowContext(ctx, `SELECT e.sync_status,s.orca_managed,(SELECT count(*) FROM title_operations WHERE surface='orca' AND readback_confirmed=1) FROM events e JOIN sessions s USING(agent,session_id) WHERE e.native_only=1 AND e.revision='first-native'`).Scan(&status, &managed, &confirmed)
		if err == nil && status == want {
			if managed != "" || confirmed != 0 {
				t.Fatalf("synced title persisted: managed=%q confirmed=%d", managed, confirmed)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("wanted %s, got %s: %v", want, status, err)
}

func TestOrcaSyncWritesOnceWhileReadbackIsBlocked(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	const title = "规范标题"
	fixture := &cliFixture{t: t, title: "old", write: true}
	blocked, finish, secondStarted := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var hold, started sync.Once
	type secondCall struct{}
	i := Integration{
		Enabled: func(ctx context.Context, _ string) (bool, error) {
			if ctx.Value(secondCall{}) != nil {
				started.Do(func() { close(secondStarted) })
			}
			return true, nil
		},
		ReadNative: func(context.Context, string, string, string) (string, error) { return title, nil },
		run: func(ctx context.Context, args ...string) ([]byte, error) {
			if fixture.writes == 1 && args[0] == "agent" && args[1] == "list" {
				hold.Do(func() {
					close(blocked)
					select {
					case <-finish:
					case <-ctx.Done():
					}
				})
			}
			if args[0] == "agent" && args[1] == "show" && args[2] == nativeFixture {
				return providerMapping("codex_chat")
			}
			return fixture.run(ctx, args...)
		},
	}
	results := make(chan error, 2)
	call := func(ctx context.Context) {
		results <- i.SyncVerified(ctx, "codex_chat", "old", title, "codex", nativeFixture, nativeFixture)
	}
	go call(ctx)
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("first write did not reach readback")
	}
	go call(context.WithValue(ctx, secondCall{}, true))
	select {
	case <-secondStarted:
	case <-ctx.Done():
		t.Fatal("second sync did not start")
	}
	close(finish)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if fixture.writes != 1 {
		t.Fatalf("duplicate sync made %d writes", fixture.writes)
	}
}
