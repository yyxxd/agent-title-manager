package engine

import (
	"errors"
	"strings"
	"testing"
)

func TestRegistrationReplaysFailedPageAcrossRestartAndKeepsLiveDiscovery(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	e := engineAt(t, dir, nil)
	source := SessionSource{"codex", "native", strings.Repeat("a", 64)}
	page, err := e.SessionSourceCheckpoint(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	historical := SessionSighting{SessionID: "overlap", Revision: "historical", Historical: true, State: "ready",
		ObservedAt: 10, Verified: true, NativeID: "overlap", NativeScope: source.Scope}
	live := SessionSighting{SessionID: "overlap", Revision: "current", State: "awaiting_content", ObservedAt: 20}
	if err := e.ObserveSessions(ctx, source, []SessionSighting{live, {SessionID: "arrived-during-page", State: "cancelled"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.ReportSessionSourceFailure(ctx, source, page.Version, "timeout", 1); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = engineAt(t, dir, nil)
	nextPage, err := e.SessionSourceCheckpoint(ctx, source)
	if err != nil || nextPage.Checkpoint != page.Checkpoint || nextPage.Version != page.Version+1 {
		t.Fatalf("failed page advanced data cursor: %+v %v", nextPage, err)
	}
	pass := SourceCoverage{Version: nextPage.Version, Checkpoint: "p2", Finished: true}
	if err := e.ObserveSessions(ctx, source, []SessionSighting{historical}, &pass); err != nil {
		t.Fatal(err)
	}
	if err := e.ObserveSessions(ctx, source, []SessionSighting{historical}, &pass); !errors.Is(err, ErrRegistrationStale) {
		t.Fatalf("expected stale page replay: %v", err)
	}
	current, err := e.SessionSourceCheckpoint(ctx, source)
	if err != nil || current.Version != nextPage.Version+1 || current.Checkpoint != "p2" {
		t.Fatalf("checkpoint=%+v err=%v", current, err)
	}
	list := call[registryList](t, e, "records.sessions.list", registryListRequest{State: "awaiting_content"})
	if list.Total != 1 || list.Items[0].Revision != "current" || list.Items[0].Historical || list.Items[0].Verified {
		t.Fatalf("live observation was lost or elevated: %+v", list)
	}
	all := call[registryList](t, e, "records.sessions.list", registryListRequest{Limit: 1})
	if all.Total != 2 || all.Next == nil {
		t.Fatalf("unseen row or cursor: %+v", all)
	}
	next := call[registryList](t, e, "records.sessions.list", registryListRequest{Limit: 1, Before: all.Next})
	if len(next.Items) != 1 || next.Items[0].SessionKey == all.Items[0].SessionKey || next.Next != nil {
		t.Fatalf("duplicate cursor page: %+v", next)
	}
	var jobs int
	if err := e.db.QueryRow(`SELECT count(*) FROM events`).Scan(&jobs); err != nil || jobs != 0 {
		t.Fatalf("registration scheduled title work: %d %v", jobs, err)
	}
}

func TestRegistryLegacyMigrationLinksHistoryAndRetainsLockAcrossRebind(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	e := engineAt(t, dir, nil)
	source := SessionSource{"codex", "orca", strings.Repeat("b", 64)}
	scope := strings.Repeat("a", 64)
	_, err := e.db.Exec(`
		DROP TABLE session_recovery_attempts; DROP TABLE session_reconciles; DROP TABLE session_sources; DROP TABLE session_registry_cutover;
		DROP TABLE session_registration_bindings; DROP TABLE session_registry;
		ALTER TABLE title_operations DROP COLUMN host_revision;
		PRAGMA user_version=24;
		INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason,protection_epoch) VALUES
			('codex','old','rev','User title',1,'manual_locked',7);
		INSERT INTO ingress_observations VALUES('codex','old','v',?);
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated,finalized)
			VALUES('old-event','codex','old','rev','old title','User title','manual_change','','',10,11,11)`, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = engineAt(t, dir, nil)
	old := call[registryList](t, e, "records.sessions.list", registryListRequest{})
	if old.Total != 1 || !old.Items[0].Locked || old.Items[0].Title != "User title" {
		t.Fatalf("v24 session lost: %+v", old)
	}
	sighting := SessionSighting{SessionID: "orca-session", NativeID: "old", NativeScope: scope, State: "ready", Revision: "rev", Verified: true, ObservedAt: 1}
	if err := e.ObserveSessions(ctx, source, []SessionSighting{sighting}, nil); err != nil {
		t.Fatal(err)
	}
	list := call[registryList](t, e, "records.sessions.list", registryListRequest{})
	if list.Total != 1 || list.Items[0].EventID != "old-event" || !list.Items[0].Locked {
		t.Fatalf("legacy and registration are split: %+v", list)
	}
	key := list.Items[0].SessionKey
	if err := e.CheckSessionBinding(ctx, key, 1, 7, scope, "old", "rev"); !errors.Is(err, ErrRegistrationStale) {
		t.Fatalf("manual lock ignored: %v", err)
	}
	sighting.NativeID, sighting.PreviousGeneration, sighting.ObservedAt = "new", 1, 2
	if err := e.ObserveSessions(ctx, source, []SessionSighting{sighting}, nil); err != nil {
		t.Fatal(err)
	}
	detail := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": old.Items[0].SessionKey})
	if detail.Session.SessionKey != key || !detail.Session.Locked || detail.Session.Generation != 2 ||
		len(detail.Bindings) != 2 || detail.Bindings[1].EndedAt == nil || len(detail.Changes) != 1 {
		t.Fatalf("lost prior history or lock: %+v", detail)
	}
	if err := e.CheckSessionBinding(ctx, key, 1, 7, scope, "old", "rev"); !errors.Is(err, ErrRegistrationStale) {
		t.Fatalf("old binding still valid: %v", err)
	}
	sighting.NativeID, sighting.NativeScope, sighting.PreviousGeneration = "wrong", strings.Repeat("c", 64), 2
	if err := e.ObserveSessions(ctx, source, []SessionSighting{sighting}, nil); !errors.Is(err, ErrRegistrationStale) {
		t.Fatalf("cross-scope rebind: %v", err)
	}
}

func TestSessionSourceAlertAndReconcileSurviveRestart(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	e := engineAt(t, dir, nil)
	source := SessionSource{"pi", "bot", strings.Repeat("b", 64)}
	if _, err := e.SessionSourceCheckpoint(ctx, source); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := e.ReportSessionSourceFailure(ctx, source, int64(i), "timeout", 20); err != nil {
			t.Fatal(err)
		}
		if err := e.ReportSessionSourceFailure(ctx, source, int64(i), "timeout", 20); !errors.Is(err, ErrRegistrationStale) {
			t.Fatalf("failure replay changed health: %v", err)
		}
		health := call[[]sessionSourceHealth](t, e, "records.sources.health", struct{}{})
		if len(health) != 1 || health[0].ConsecutiveFailures != i+1 || (health[0].AlertKey != "") != (i == 1) {
			t.Fatalf("source alert advanced incorrectly: %+v", health)
		}
	}
	p := reconcileRequest{SourceID: source.id()}
	first := call[SessionReconcile](t, e, "records.reconcile", p)
	second := call[SessionReconcile](t, e, "records.reconcile", p)
	if first != second || first.Status != "queued" {
		t.Fatalf("request duplicated: %+v %+v", first, second)
	}
	if _, err := e.ClaimSessionReconcile(ctx, source); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = engineAt(t, dir, nil)
	again, err := e.ClaimSessionReconcile(ctx, source)
	if err != nil || again.RequestID != first.RequestID {
		t.Fatalf("request lost after restart: %+v %v", again, err)
	}
	if err := e.ObserveSessions(ctx, source, nil, &SourceCoverage{Version: 2, Finished: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.FinishSessionReconcile(ctx, source, again.RequestID, ""); err != nil {
		t.Fatal(err)
	}
	finished := call[SessionReconcile](t, e, "records.reconcile.status", reconcileRequest{RequestID: first.RequestID})
	health := call[[]sessionSourceHealth](t, e, "records.sources.health", struct{}{})
	if finished.Status != "completed" || health[0].AlertKey != "" || health[0].Status != "healthy" {
		t.Fatalf("recovery not persisted: %+v %+v", finished, health)
	}
}

func TestRegistrationFenceRequiresCurrentVerifiedGenerationRevisionAndLockEpoch(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	ctx := t.Context()
	scope := strings.Repeat("a", 64)
	source := SessionSource{"pi", "native", scope}
	if _, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,protection_epoch)
		VALUES('pi','s','rev','',0,3); INSERT INTO ingress_observations VALUES('pi','s','v',?)`, scope); err != nil {
		t.Fatal(err)
	}
	if err := e.ObserveSessions(ctx, source, []SessionSighting{{SessionID: "s", NativeID: "s", NativeScope: scope,
		Revision: "rev", State: "ready", Verified: true}}, nil); err != nil {
		t.Fatal(err)
	}
	other := SessionSource{"pi", "native", strings.Repeat("b", 64)}
	if err := e.ObserveSessions(ctx, other, []SessionSighting{{SessionID: "s", State: "format_error", Reason: "format_changed"}}, nil); err != nil {
		t.Fatal(err)
	}
	list := call[registryList](t, e, "records.sessions.list", registryListRequest{})
	if list.Total != 2 {
		t.Fatalf("merged duplicate ID across accounts: %+v", list)
	}
	verified := call[registryList](t, e, "records.sessions.list", registryListRequest{Source: source.id()}).Items[0]
	key := verified.SessionKey
	if err := e.CheckSessionBinding(ctx, key, 1, 3, scope, "s", "rev"); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		e.CheckSessionBinding(ctx, key, 0, 3, scope, "s", "rev"),
		e.CheckSessionBinding(ctx, key, 1, 2, scope, "s", "rev"),
		e.CheckSessionBinding(ctx, key, 1, 3, other.Scope, "s", "rev"),
		e.CheckSessionBinding(ctx, key, 1, 3, scope, "s", "old"),
	} {
		if !errors.Is(err, ErrRegistrationStale) {
			t.Fatalf("outdated binding passed: %v", err)
		}
	}
}
