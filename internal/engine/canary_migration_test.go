package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCanaryDatabaseRejectsHardLink(t *testing.T) {
	original := t.TempDir()
	seed := engineAt(t, original, nil)
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	copyDir := t.TempDir()
	if err := os.Link(filepath.Join(original, "engine.sqlite3"), filepath.Join(copyDir, "engine.sqlite3")); err != nil {
		t.Fatal(err)
	}
	if e, err := OpenCanary(copyDir, CanaryTarget{}, nil, nil); err == nil {
		e.Close()
		t.Fatal("opened a hard-linked database in the private root")
	}
}

func TestCanaryPermitDoesNotBecomeRegularBackgroundWork(t *testing.T) {
	dir := t.TempDir()
	seed := engineAt(t, dir, nil)
	seed.cancel()
	seed.wg.Wait()
	if _, err := seed.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id) VALUES
		('pi','fixture','revision','before',0,'fixture-orca');
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_base,orca_origin,sync_status,created,updated)
		VALUES('canary-inflight','pi','fixture','revision','before','after','claimed','fixture-orca','before','auto','pending',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	regular := engineAt(t, dir, nil)
	var naming, sync string
	if err := regular.db.QueryRow(`SELECT status,sync_status FROM events WHERE id='canary-inflight'`).Scan(&naming, &sync); err != nil ||
		naming != "stale" || sync != "readback_required" {
		t.Fatalf("regular startup recovered canary work: %q %q %v", naming, sync, err)
	}
}

func TestCanaryRequiresExplicitMigrationWithoutStartupRecovery(t *testing.T) {
	dir := t.TempDir()
	seed := engineAt(t, dir, nil)
	seed.cancel()
	seed.wg.Wait()
	_, err := seed.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason) VALUES
		('pi','prior','round-old','Manual',1,'manual_locked');
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_base,orca_origin,sync_status,created,updated)
		VALUES('old-running','pi','prior','round-old','','Manual','running','','','auto','writing',1,1);
		DROP TABLE session_recovery_attempts;
		DROP TABLE session_registration_bindings;
		DROP TABLE session_registry;
		DROP TABLE session_registry_cutover;
		DROP TABLE session_sources;
		DROP TABLE session_reconciles;
		ALTER TABLE title_operations DROP COLUMN host_revision;
		PRAGMA user_version=24;`)
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenCanary(dir, CanaryTarget{}, nil, nil); err == nil {
		t.Fatal("ordinary canary start implicitly migrated")
	}
	if err := MigrateCanary(dir, 25); err == nil {
		t.Fatal("mismatched source schema was accepted")
	}
	if err := MigrateCanary(dir, 24); err != nil {
		t.Fatal(err)
	}
	if err := MigrateCanary(dir, 24); err == nil {
		t.Fatal("migration repeated")
	}
	gray, err := OpenCanary(dir, CanaryTarget{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gray.Close()
	var naming, sync, protection string
	err = gray.db.QueryRow(`SELECT e.status,e.sync_status,s.protection_reason FROM events e
		JOIN sessions s USING(agent,session_id) WHERE e.id='old-running'`).Scan(&naming, &sync, &protection)
	if err != nil || naming != "running" || sync != "writing" || protection != "manual_locked" {
		t.Fatalf("old in-flight evidence changed %q %q %q: %v", naming, sync, protection, err)
	}
}

func TestCanaryMigrationPreservesV26RegistryQueue(t *testing.T) {
	dir := t.TempDir()
	seed := engineAt(t, dir, nil)
	seed.cancel()
	seed.wg.Wait()
	if _, err := seed.db.Exec(`DROP TABLE session_recovery_attempts;
		CREATE TABLE session_recovery_attempts (
			source_id TEXT NOT NULL, session_id TEXT NOT NULL, revision TEXT NOT NULL,
			due INTEGER NOT NULL, done INTEGER NOT NULL, attempts INTEGER NOT NULL,
			PRIMARY KEY(source_id,session_id));
		INSERT INTO session_recovery_attempts VALUES('source','fixture','round',100,1,3);
		ALTER TABLE title_operations DROP COLUMN host_revision;
		ALTER TABLE session_registry DROP COLUMN manual_title;
		ALTER TABLE session_registration_bindings DROP COLUMN pi_account;
		PRAGMA user_version=26;`); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := MigrateCanary(dir, 26); err != nil {
		t.Fatal(err)
	}
	gray, err := OpenCanary(dir, CanaryTarget{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gray.Close()
	var due, done, attempts int64
	if err := gray.db.QueryRow(`SELECT due,done,attempts FROM session_recovery_attempts WHERE source_id='source' AND session_id='fixture'`).
		Scan(&due, &done, &attempts); err != nil || due != 100 || done != 1 || attempts != 3 {
		t.Fatalf("migration rewrote recovery evidence: %d %d %d %v", due, done, attempts, err)
	}
}
