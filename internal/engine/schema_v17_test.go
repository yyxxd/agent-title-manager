package engine

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func createV16(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "engine.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, script := range []string{schema, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8, schemaV9, schemaV10, schemaV11, schemaV12, schemaV13, schemaV14, schemaV15, schemaV16} {
		if _, err := db.Exec(script); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual) VALUES('codex','legacy','r','old',0)`); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestSchemaV16MigratesToV17AndKeepsData(t *testing.T) {
	dir := t.TempDir()
	db := createV16(t, dir)
	if _, err := db.Exec("CREATE INDEX events_session_order ON events(agent, session_id, created DESC, id DESC)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	e := engineAt(t, dir, nil)
	var version int
	if err := e.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("version=%d err=%v", version, err)
	}
	var title string
	if err := e.db.QueryRow(`SELECT title FROM sessions WHERE agent='codex' AND session_id='legacy'`).Scan(&title); err != nil || title != "old" {
		t.Fatalf("title=%q err=%v", title, err)
	}
	for _, name := range []string{"events_session_order", "events_session_sync", "events_unread_partial"} {
		var found int
		if err := e.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&found); err != nil || found != 1 {
			t.Fatalf("index %s found=%d err=%v", name, found, err)
		}
	}
}

func TestSchemaV17MigrationRollsBackOnFailure(t *testing.T) {
	db := createV16(t, t.TempDir())
	if _, err := db.Exec("CREATE TABLE events_unread_partial (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if err := initialize(db); err == nil {
		t.Fatal("expected migration failure")
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 16 {
		t.Fatalf("version=%d err=%v", version, err)
	}
	var found int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('events_session_order','events_session_sync')").Scan(&found); err != nil || found != 0 {
		t.Fatalf("rollback left derived indexes: %d %v", found, err)
	}
}
