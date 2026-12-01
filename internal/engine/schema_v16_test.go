package engine

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestSchemaV16MigratesV15Fixture(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "fixture.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{schema, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8, schemaV9, schemaV10, schemaV11, schemaV12, schemaV13, schemaV14, schemaV15} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,since) VALUES('codex','old','r','legacy',0,0)`); err == nil {
		t.Fatal("fixture unexpectedly accepted invalid columns")
	}
	if _, err := db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual) VALUES('codex','old','r','legacy',0)`); err != nil {
		t.Fatal(err)
	}
	if err := initialize(db); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("version=%d err=%v", version, err)
	}
	var title string
	if err := db.QueryRow(`SELECT title FROM sessions WHERE session_id='old'`).Scan(&title); err != nil || title != "legacy" {
		t.Fatalf("title=%q err=%v", title, err)
	}
	for _, table := range []string{"event_inbox", "title_operations"} {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil || n != 1 {
			t.Fatalf("missing %s", table)
		}
	}
}
