package engine

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStartupDoesNotWriteUntrackedSync(t *testing.T) {
	dir := t.TempDir()
	e := engineAt(t, dir, nil)
	for id, state := range map[string]string{"pending": "pending", "failed": "failed", "requeued": "failed"} {
		if _, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id)
			VALUES('codex',?,'revision','desired',0,'target')`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.Exec(`INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_base,
			orca_origin,sync_status,sync_error,created,updated)
			VALUES(?,'codex',?,'revision','before','desired','applied','target','old','auto',?,'previous evidence',1,2)`,
			id, id, state); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.Exec(`INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,
		before_title_digest,after_title,claim_state,created_at,updated_at)
		VALUES('orca:requeued','codex','requeued','orca','orca_sync','atm_owned',?,'desired','failed',1,2),
			('orca:older','codex','requeued','orca','orca_sync','atm_owned',?,'desired','failed',0,1);
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_base,
			orca_origin,sync_status,sync_error,created,updated)
			VALUES('older','codex','requeued','old','before','desired','applied','target','old','auto','failed','previous evidence',0,1)`,
		DigestTitle("old"), DigestTitle("old")); err != nil {
		t.Fatal(err)
	}
	e.syncer = func(context.Context, string, string, string) error {
		t.Fatal("fixture started a worker")
		return nil
	}
	if !call[accepted](t, e, "sync.retry", idRequest{ID: "requeued"}).Accepted {
		t.Fatal("proven unsent synchronization could not be queued")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	after := engineAt(t, dir, nil)
	var writes int
	after.syncer = func(ctx context.Context, id, before, desired string) error {
		target, _ := SyncTargetFromContext(ctx)
		if target.SessionID != "requeued" || id != "target" || before != "old" || desired != "desired" {
			t.Fatalf("wrong recovered target: %+v", target)
		}
		if err := InspectSyncEndpoint(ctx, "endpoint", before, "auto"); err != nil {
			return err
		}
		if err := BeginSyncWrite(ctx, "endpoint"); err != nil {
			return err
		}
		writes++
		if err := RecordSyncReceipt(ctx, "endpoint"); err != nil {
			return err
		}
		return InspectSyncEndpoint(ctx, "endpoint", desired, "manual")
	}
	for id, want := range map[string]string{"pending": "readback_required", "failed": "failed", "older": "failed"} {
		var status, diagnostic string
		err := after.db.QueryRow("SELECT sync_status,sync_error FROM events WHERE id=?", id).Scan(&status, &diagnostic)
		if err != nil || status != want || diagnostic != "previous evidence" {
			t.Fatalf("lost recovery evidence for %s: %q %q, %v", id, status, diagnostic, err)
		}
		if call[accepted](t, after, "sync.retry", idRequest{ID: id}).Accepted {
			t.Fatalf("untracked synchronization %s could be retried", id)
		}
	}
	if worked, err := after.processSync(); err != nil || !worked {
		t.Fatalf("proven unsent retry did not survive startup: worked=%t, err=%v", worked, err)
	}
	var status string
	if err := after.db.QueryRow("SELECT sync_status FROM events WHERE id='requeued'").Scan(&status); err != nil || status != "synced" || writes != 1 {
		t.Fatalf("unsent retry: status=%s, writes=%d, err=%v", status, writes, err)
	}
	if worked, err := after.processSync(); err != nil || worked {
		t.Fatalf("untracked synchronization was scheduled: worked=%t, err=%v", worked, err)
	}
}

func TestHistoricalSyncMigrationRetainsEvidenceWithoutSchedulingWrites(t *testing.T) {
	dir := createV18(t)
	db, err := sql.Open("sqlite", filepath.Join(dir, "engine.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(schemaV19 + schemaV20); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ id, status, message, wantStatus, wantMessage string }{
		{"old-pending", "stale", "historical_write_unverified:pending", "recheck_required", ""},
		{"old-writing", "stale", "historical_write_unverified:writing:lost:reply", "readback_required", "lost:reply"},
		{"v20-pending", "pending", "", "recheck_required", ""},
		{"v20-writing", "writing", "starting", "readback_required", "starting"},
		{"already-synced", "synced", "", "synced", ""},
		{"unrelated-stale", "stale", "title changed", "stale", "title changed"},
	}
	for _, tc := range cases {
		if _, err := db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id,protection_epoch)
			VALUES('codex',?,'live-revision','desired',0,'orca-target',4)`, tc.id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_base,orca_origin,native_handle,sync_status,sync_error,created,updated)
			VALUES(?,'codex',?,'original','before','desired','applied','orca-target','baseline','auto','native-target',?,?,1,2)`,
			tc.id, tc.id, tc.status, tc.message); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	var writes atomic.Int32
	e := engineAt(t, dir, func(context.Context, string, string, string) error {
		writes.Add(1)
		return nil
	})
	for _, tc := range cases {
		var status, message string
		if err := e.db.QueryRow("SELECT sync_status,sync_error FROM events WHERE id=?", tc.id).Scan(&status, &message); err != nil ||
			status != tc.wantStatus || message != tc.wantMessage {
			t.Fatalf("%s moved from %q to %q with %q, err=%v", tc.id, tc.status, status, message, err)
		}
		if !strings.HasSuffix(tc.wantStatus, "_required") {
			continue
		}
		target, err := e.HistoricalSyncTarget(t.Context(), tc.id)
		if err != nil || target.Status != tc.wantStatus || target.ErrorCode != tc.wantMessage || !target.StillCurrent ||
			target.SessionRevision != "live-revision" || target.ProtectionEpoch != 4 || target.NativeHandle != "native-target" ||
			target.OrcaID != "orca-target" || target.DesiredTitle != "desired" || target.ExpectedTitle == nil || *target.ExpectedTitle != "baseline" {
			t.Fatalf("recoverable evidence for %s: %+v %v", tc.id, target, err)
		}
		if retry := call[accepted](t, e, "sync.retry", idRequest{ID: tc.id}); retry.Accepted {
			t.Fatalf("unsafe legacy retry enabled: %s", tc.id)
		}
	}
	if err := initialize(e.db); err != nil {
		t.Fatal(err)
	}
	if job, err := e.nextSync(); err != nil || job != nil || writes.Load() != 0 {
		t.Fatalf("historical writes scheduled after reopen: %+v, err=%v, writes=%d", job, err, writes.Load())
	}
	t.Log("pending -> recheck_required, writing -> readback_required, synced/stale unchanged, zero writes")
}
