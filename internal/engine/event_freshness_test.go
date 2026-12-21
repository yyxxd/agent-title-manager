package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestLateObservationDoesNotReplaceCurrentRound(t *testing.T) {
	e, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := t.Context()
	submit := func(revision string) {
		t.Helper()
		fields, err := json.Marshal(map[string]any{
			"agent": "codex", "sessionId": "session", "revision": revision,
			"currentTitle": "", "protectionEpoch": 0, "turns": []turn{},
			"observation": map[string]string{"version": "", "scope": "test-account"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Handle(ctx, "event.submit", fields); err != nil {
			t.Fatal(err)
		}
	}
	submit("a-new")
	submit("z-old")
	state, err := loadSession(ctx, e.db, "codex", "session")
	if err != nil || state.revision != "a-new" {
		t.Fatalf("current revision = %q, err = %v, want a-new", state.revision, err)
	}
}

func TestObservationSourceBranchAndProtection(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	ticket := func() string {
		t.Helper()
		r := call[titleEligibility](t, e, "event.eligibility", map[string]string{"agent": "codex", "sessionId": "s", "sourceScope": "root-a"})
		if r.ObservationVersion == nil {
			t.Fatal("missing observation version")
		}
		return *r.ObservationVersion
	}
	submit := func(revision, scope, version string, epoch int64) accepted {
		t.Helper()
		return call[accepted](t, e, "event.submit", submission{
			Agent: "codex", SessionID: "s", Revision: revision, Turns: []turn{},
			Observation: &eventObservation{Version: version, Scope: scope}, ProtectionEpoch: &epoch,
		})
	}
	first := ticket()
	if got := submit("first", "root-a", first, 0); !got.Accepted {
		t.Fatal(got)
	}
	firstApplied := ticket()
	if got := submit("first", "root-a", first, 0); !got.Accepted || ticket() != firstApplied || firstApplied == first {
		t.Fatalf("duplicate changed the applied observation: %+v", got)
	}
	second := ticket()
	if got := submit("second", "root-b", second, 0); got.Accepted || ticket() != second {
		t.Fatalf("other account changed source: %+v", got)
	}
	if got := call[claimResponse](t, e, "title.claim", map[string]string{"agent": "codex", "sessionId": "s",
		"revision": "first", "currentTitle": "", "sourceScope": "root-b"}); got.Status != "stale" || got.Candidate != nil {
		t.Fatalf("other account can claim: %+v", got)
	}
	if got := submit("second", "root-a", second, 0); !got.Accepted {
		t.Fatal(got)
	}
	if got := submit("first", "root-a", ticket(), 0); !got.Accepted {
		t.Fatal(got)
	}
	state, err := loadSession(t.Context(), e.db, "codex", "s")
	if err != nil || state.revision != "first" {
		t.Fatalf("current native branch was not accepted: %+v (%v)", state, err)
	}
	var rows int
	if err := e.db.QueryRow("SELECT count(*) FROM events WHERE session_id='s'").Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("branch return replayed history: rows=%d err=%v", rows, err)
	}
	if _, err := e.db.Exec("UPDATE sessions SET protection_epoch=1 WHERE session_id='s'"); err != nil {
		t.Fatal(err)
	}
	epochToken := ticket()
	if got := submit("third", "root-a", epochToken, 0); got.Status != InboxSkippedProtected || ticket() != epochToken {
		t.Fatalf("old protection epoch was applied: %+v", got)
	}
	if got := submit("third", "root-a", epochToken, 1); !got.Accepted || got.Status == InboxSkippedProtected {
		t.Fatalf("old receipt blocked new epoch: %+v", got)
	}
}

func TestObservationTakenBeforeTitleAckCannotRestoreEmptyTitle(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	zero := int64(0)
	current := submission{Agent: "codex", SessionID: "s", Revision: "settled", Turns: []turn{},
		Observation: &eventObservation{Scope: "account"}, ProtectionEpoch: &zero}
	if got := call[accepted](t, e, "event.submit", current); !got.Accepted {
		t.Fatal(got)
	}
	token, err := observationState(t.Context(), e.db, "codex", "s")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec("UPDATE events SET status='candidate',title='chosen' WHERE session_id='s'"); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := e.db.QueryRow("SELECT id FROM events WHERE session_id='s'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	claim, err := e.claimScoped(t.Context(), claimRequest{"codex", "s", "", "settled"}, "account")
	if err != nil || claim.Candidate == nil {
		t.Fatalf("claim = %+v, %v", claim, err)
	}
	if once, err := e.authorizeNativeWrite(t.Context(), scopedClaimRequest{claimRequest: claimRequest{"codex", "s", "", "settled"},
		ID: id, SourceScope: "account", WriteToken: claim.Candidate.WriteToken}); err != nil || once.Status != "authorized" {
		t.Fatalf("expected native authorization: %+v, %v", once, err)
	}
	got, err := e.ackScoped(t.Context(), ackRequest{Agent: "codex", SessionID: "s", ID: id, ObservedTitle: "chosen"}, "account", claim.Candidate.WriteToken)
	if err != nil || !got.Accepted {
		t.Fatalf("ack = %+v, %v", got, err)
	}
	current.Revision = "unapplied"
	current.Observation = &token
	if got := call[accepted](t, e, "event.submit", current); got.Status != "stale_observation" {
		t.Fatalf("pre-ack title observation was applied: %+v", got)
	}
	state, err := loadSession(t.Context(), e.db, "codex", "s")
	if err != nil || state.title != "chosen" {
		t.Fatalf("confirmed title changed: %+v, %v", state, err)
	}
}

func TestReturningToObservedBranchInvalidatesFirstClaim(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	zero := int64(0)
	stamp := func(p *submission) {
		t.Helper()
		seen, err := observationState(t.Context(), e.db, p.Agent, p.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		p.Observation = &eventObservation{Version: seen.Version, Scope: "account"}
		p.ProtectionEpoch = &zero
	}
	e.generate = func(_ context.Context, _ attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
			return modelResult{status: "failed"}
		}
		return modelResult{status: "completed", decision: decision{Action: "rename", Title: goodTitle}}
	}
	p := event("already-observed-branch", "")
	noContent := p
	noContent.Turns = []turn{}
	stamp(&noContent)
	call[accepted](t, e, "event.submit", noContent)
	p.Revision = "abandoned-branch"
	stamp(&p)
	call[accepted](t, e, "event.submit", p)
	var offered *candidate
	eventually(t, func() bool {
		offered = call[claimResponse](t, e, "title.claim", map[string]string{"agent": p.Agent, "sessionId": p.SessionID,
			"revision": p.Revision, "currentTitle": "", "sourceScope": "account"}).Candidate
		return offered != nil
	})
	stale := noContent
	if got := call[accepted](t, e, "event.submit", stale); got.Status != "stale_observation" {
		t.Fatalf("known branch with an old token was mistaken for a duplicate: %+v", got)
	}
	stamp(&noContent)
	call[accepted](t, e, "event.submit", noContent)
	if got := call[accepted](t, e, "title.ack", map[string]string{"agent": p.Agent, "sessionId": p.SessionID, "id": offered.ID,
		"observedTitle": offered.Title, "sourceScope": "account"}); got.Accepted {
		t.Fatalf("old branch claim survived switch: %+v", got)
	}
	if rec := revisionRecord(t, e, "abandoned-branch"); rec.Status != "stale" {
		t.Fatalf("inactive branch still holds work: %+v", rec)
	}
}

func TestInboxCutoverPreservesHistoryAndAllowsLiveRevision(t *testing.T) {
	ctx := t.Context()
	dir := createV18(t)
	db, err := sql.Open("sqlite", filepath.Join(dir, "engine.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(schemaV19); err != nil {
		t.Fatal(err)
	}
	cutover := time.Now().UnixMilli()
	keys := map[string]string{}
	for revision, delay := range map[string]int64{"bug": 1_000_000_000, "normal": 1_000, "nearly": 1_000_000_001} {
		key := InboxKey("codex", "fixture", revision, false)
		keys[revision] = key
		if _, err := db.Exec(`INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,attempts,max_attempts,next_retry_at,error_code,created_at,updated_at)
			VALUES(?,'codex','fixture','{}','retryable_failed',1,3,?,'external_forward_failed',?,?)`, key, cutover+delay, cutover, cutover); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason,protection_epoch) VALUES('pi','locked','v','manual',1,'manual_locked',7)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,sync_status,created,updated,sync_error)
		VALUES('old-write','pi','locked','v','','manual','applied','orca-id','auto','writing',1,2,'lost_reply')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	e := engineAt(t, dir, nil)
	e.cancel()
	e.wg.Wait()
	e.setTestClock(func() time.Time { return time.UnixMilli(cutover) })
	read := func(revision, status, code string, delay int64) {
		t.Helper()
		var gotStatus, gotCode string
		var gotDeadline int64
		err := e.db.QueryRow("SELECT status,error_code,next_retry_at FROM event_inbox WHERE idempotency_key=?", keys[revision]).
			Scan(&gotStatus, &gotCode, &gotDeadline)
		if err != nil || gotStatus != status || gotCode != code || gotDeadline != cutover+delay {
			t.Fatalf("%s: status=%q code=%q deadline=%d err=%v", revision, gotStatus, gotCode, gotDeadline, err)
		}
	}
	read("bug", InboxTerminalFailed, "legacy_retry_deadline:external_forward_failed", 1_000_000_000)
	read("normal", InboxRetryableFailed, "external_forward_failed", 1_000)
	read("nearly", InboxRetryableFailed, "external_forward_failed", 1_000_000_001)
	const wire = `{"agent":"codex","sessionId":"fixture","revision":"bug","currentTitle":"","turns":[]}`
	got, err := e.Handle(ctx, "event.submit", json.RawMessage(wire))
	if err != nil || !got.(accepted).Accepted {
		t.Fatalf("live legacy revision was blocked by historical deadline: %v %v", got, err)
	}
	e.setTestClock(func() time.Time { return time.UnixMilli(cutover + 1_000) })
	if due, err := e.ClaimDueInbox(ctx, 16); err != nil || len(due) != 0 {
		t.Fatalf("historical payload replayed without a new read: %v %v", due, err)
	}
	read("normal", InboxTerminalFailed, "historical_snapshot_unverified:external_forward_failed", 1_000)
	locked, err := loadSession(ctx, e.db, "pi", "locked")
	if err != nil || !locked.manual || locked.protectionEpoch != 7 || locked.title != "manual" {
		t.Fatalf("lock changed after upgrade: %+v, %v", locked, err)
	}
	if err := initialize(e.db); err != nil {
		t.Fatal(err)
	}
	read("bug", InboxTerminalFailed, "legacy_retry_deadline:external_forward_failed", 1_000_000_000)
	var writeStatus, writeError string
	if err := e.db.QueryRow("SELECT sync_status,sync_error FROM events WHERE id='old-write'").Scan(&writeStatus, &writeError); err != nil ||
		writeStatus != "readback_required" || writeError != "lost_reply" {
		t.Fatalf("old write would replay: %q %q %v", writeStatus, writeError, err)
	}
}

func TestInboxCutoverRollsBackOnFailure(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(createV18(t), "engine.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(schemaV19 + `CREATE TABLE ingress_cutover (fixture TEXT);`); err != nil {
		t.Fatal(err)
	}
	if err := initialize(db); err == nil {
		t.Fatal("conflicting cutover table did not cause rollback")
	}
	var version, tables int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 19 {
		t.Fatalf("database version after rollback: %d, %v", version, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='ingress_observations'").Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("partial migration survived rollback: %d, %v", tables, err)
	}
}
