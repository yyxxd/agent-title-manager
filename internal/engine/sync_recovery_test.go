package engine

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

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
