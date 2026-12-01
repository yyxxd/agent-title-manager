package engine

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestSchemaV18RetiresNeedsReviewWithoutDroppingReason(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "x.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, script := range []string{schema, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8, schemaV9, schemaV10, schemaV11, schemaV12, schemaV13, schemaV14, schemaV15, schemaV16, schemaV17} {
		if _, err := db.Exec(script); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO sessions(agent,session_id,revision,title,manual) VALUES('codex','s','r','t',0)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated,decision_reason) VALUES('e','codex','s','r','','t','needs_review','','unknown',1,1,'baseline_unverified')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaV18); err != nil {
		t.Fatal(err)
	}
	var status, reason string
	if err := db.QueryRow("SELECT status,decision_reason FROM events WHERE id='e'").Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != "stale" || reason != "baseline_unverified" {
		t.Fatalf("got %s %s", status, reason)
	}
}
