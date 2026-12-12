package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func createV18(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "engine.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, script := range []string{schema, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8, schemaV9, schemaV10, schemaV11, schemaV12, schemaV13, schemaV14, schemaV15, schemaV16, schemaV17, schemaV18,
		`INSERT INTO attempts(agent,provider,model,source,requested_tier,status,started) VALUES('test','api','legacy','openai_compatible','default','completed',1)`} {
		if _, err := db.Exec(script); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestSchemaV19EffortMigration(t *testing.T) {
	e := engineAt(t, createV18(t), nil)
	settings := call[Settings](t, e, "settings.get", nil)
	var version int
	if err := e.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion || settings.APIEffort != "" {
		t.Fatalf("version %d settings %+v err %v", version, settings, err)
	}
	history := call[recordList](t, e, "records.list", map[string]any{"includeTests": true})
	if len(history.TestAttempts) != 1 {
		t.Fatalf("%+v", history)
	}
	old := history.TestAttempts[0]
	if old.RequestedEffort != nil || old.ActualEffort != nil || old.EffortSource != nil || old.Model != "legacy" {
		t.Fatalf("legacy %+v", old)
	}
}

func TestSchemaV19EffortMigrationRollback(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(createV18(t), "engine.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`ALTER TABLE attempts ADD COLUMN actual_effort TEXT`); err != nil {
		t.Fatal(err)
	}
	if err := initialize(db); err == nil {
		t.Fatal("migration should fail on duplicate column")
	}
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 18 {
		t.Fatalf("version=%d err=%v", version, err)
	}
	var columns int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM pragma_table_info('settings') WHERE name='api_effort') +(SELECT count(*) FROM pragma_table_info('attempts') WHERE name IN ('requested_effort','effort_source'))`).Scan(&columns); err != nil || columns != 0 {
		t.Fatalf("new columns=%d err=%v", columns, err)
	}
}

func TestAPIEffortSettingsAndAttemptRecords(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload["reasoning_effort"] == "high" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte("Unknown parameter: reasoning_effort"))
			return
		}
		_, _ = w.Write([]byte(chatTestSuccess))
	}))
	defer server.Close()
	e := engineAt(t, t.TempDir(), nil)
	s := call[Settings](t, e, "settings.save", map[string]any{"provider": "api", "apiBaseUrl": server.URL, "apiModel": "gpt-5", "apiEffort": "high"})
	if s.APIEffort != "high" || call[Settings](t, e, "settings.get", nil).APIEffort != "high" {
		t.Fatalf("settings %+v", s)
	}
	if _, err := e.Handle(context.Background(), "settings.save", json.RawMessage(`{"apiEffort":"-injected"}`)); err == nil {
		t.Fatal("invalid effort saved")
	}
	call[testResult](t, e, "providers.test", map[string]any{})
	history := call[recordList](t, e, "records.list", map[string]any{"includeTests": true})
	if len(history.TestAttempts) != 1 {
		t.Fatalf("%+v", history)
	}
	attempt := history.TestAttempts[0]
	if attempt.RequestedEffort == nil || *attempt.RequestedEffort != "high" || attempt.ActualEffort == nil || *attempt.ActualEffort != "" || attempt.EffortSource == nil || *attempt.EffortSource != effortFallback || attempt.EffortFallbackReason != reasoningFallbackReason {
		t.Fatalf("%+v", attempt)
	}
	s = call[Settings](t, e, "settings.save", map[string]any{"apiModel": "different-model"})
	if s.APIEffort != "" {
		t.Fatal(s)
	}
}

func TestNativeAttemptEffortRecords(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	for _, tc := range []struct {
		provider  string
		settings  Settings
		requested string
		source    EffortSource
	}{
		{"codex", Settings{CodexEffort: "xhigh"}, "xhigh", effortNative},
		{"claude", Settings{ClaudeEffort: "low"}, "low", effortNative},
		{"claude", Settings{}, "", effortDefault},
	} {
		id, err := e.startAttempt(context.Background(), attemptRequest{provider: tc.provider, settings: tc.settings, agent: "test"})
		if err != nil {
			t.Fatal(err)
		}
		var requested, actual string
		var source EffortSource
		if err := e.db.QueryRow(`SELECT requested_effort,actual_effort,effort_source FROM attempts WHERE id=?`, id).Scan(&requested, &actual, &source); err != nil || requested != tc.requested || actual != tc.requested || source != tc.source {
			t.Fatalf("%s requested=%s actual=%s source=%s err=%v", tc.provider, requested, actual, source, err)
		}
	}
}
