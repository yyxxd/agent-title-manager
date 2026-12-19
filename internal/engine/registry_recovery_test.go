package engine

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRegistrationRecoveryLeaseSurvivesRestartAndRejectsStaleWork(t *testing.T) {
	dir := t.TempDir()
	e := engineAt(t, dir, nil)
	ctx := t.Context()
	source := SessionSource{"codex", "native", strings.Repeat("a", 64)}
	item := SessionSighting{SessionID: "live", NativeID: "live", NativeScope: source.Scope, Verified: true, Revision: "r1", State: "ready"}
	var now atomic.Int64
	now.Store(time.Now().UnixMilli())
	clock := func() time.Time { return time.UnixMilli(now.Load()) }
	e.setTestClock(clock)
	if err := e.ObserveSessions(ctx, source, []SessionSighting{item}, nil); err != nil {
		t.Fatal(err)
	}
	if started, err := e.StartRegistryRecovery(ctx, source, &item); err != nil || !started {
		t.Fatalf("initial lease: %v %v", started, err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = engineAt(t, dir, nil)
	e.setTestClock(clock)
	if started, err := e.StartRegistryRecovery(ctx, source, &item); err != nil || started {
		t.Fatalf("duplicate work during outstanding lease: %v %v", started, err)
	}
	now.Add((2 * time.Minute).Milliseconds())
	if started, err := e.StartRegistryRecovery(ctx, source, &item); err != nil || !started {
		t.Fatalf("missing retry after lease expired: %v %v", started, err)
	}
	if err := e.FinishRegistryRecovery(ctx, source, item, true); err != nil {
		t.Fatal(err)
	}
	now.Add((2 * time.Minute).Milliseconds())
	if started, err := e.StartRegistryRecovery(ctx, source, &item); err != nil || started {
		t.Fatalf("completed revision scheduled again: %v %v", started, err)
	}
	newItem := item
	newItem.Revision = "r2"
	if err := e.ObserveSessions(ctx, source, []SessionSighting{newItem}, nil); err != nil {
		t.Fatal(err)
	}
	if started, err := e.StartRegistryRecovery(ctx, source, &item); err != nil || started {
		t.Fatalf("stale revision scheduled: %v %v", started, err)
	}
	if started, err := e.StartRegistryRecovery(ctx, source, &newItem); err != nil || !started {
		t.Fatalf("new revision missing: %v %v", started, err)
	}
}

func TestRegistryOrcaWriteFenceStopsRetiredNativeTarget(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	scope := strings.Repeat("a", 64)
	source := SessionSource{"codex", "orca", strings.Repeat("b", 64)}
	ctx := t.Context()
	if _, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id) VALUES('codex','old','turn','Title',0,'dest');
		INSERT INTO ingress_observations VALUES('codex','old','v',?);
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_base,orca_origin,native_handle,sync_status,created,updated)
		VALUES('evt','codex','old','turn','','Title','applied','dest','','auto','old','writing',1,1)`, scope); err != nil {
		t.Fatal(err)
	}
	sighting := SessionSighting{SessionID: "dest", NativeID: "old", NativeScope: scope, Verified: true, State: "ready", Revision: "turn"}
	if err := e.ObserveSessions(ctx, source, []SessionSighting{sighting}, nil); err != nil {
		t.Fatal(err)
	}
	job := syncJob{id: "evt", orcaID: "dest", title: "Title", nativeHandle: "old", revision: "turn", version: "v", scope: scope}
	if err := job.check(ctx, e.db); err != nil {
		t.Fatal(err)
	}
	sighting.NativeID, sighting.PreviousGeneration = "new", 1
	if err := e.ObserveSessions(ctx, source, []SessionSighting{sighting}, nil); err != nil {
		t.Fatal(err)
	}
	if err := job.check(ctx, e.db); !errors.Is(err, ErrSyncStale) {
		t.Fatalf("old destination still writable: %v", err)
	}
}
