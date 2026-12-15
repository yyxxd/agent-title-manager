package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCanaryFreezesOldQueuesAndCannotReusePermitAfterRestart(t *testing.T) {
	dir := t.TempDir()
	seed := engineAt(t, dir, nil)
	seed.cancel()
	seed.wg.Wait()
	ctx := t.Context()
	if _, err := seed.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id) VALUES('pi','old','old-round','Old',0,'old-place');
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_base,orca_origin,sync_status,created,updated)
		VALUES('old-event','pi','old','old-round','','Old','claimed','old-place','','auto','pending',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	target := canaryTargetFixture()
	var active atomic.Bool
	var writes atomic.Int64
	sync := func(ctx context.Context, id, expected, title string) error {
		if id != target.OrcaID || expected != target.OrcaBeforeTitle || title != target.Title {
			t.Error("unexpected fixture endpoint")
			return ErrSyncStale
		}
		err := InspectSyncEndpoint(ctx, "fixture", expected, "auto")
		if err != nil {
			return err
		}
		if err := BeginSyncWrite(ctx, "fixture"); err != nil {
			return err
		}
		writes.Add(1)
		if err := RecordSyncReceipt(ctx, "fixture"); err != nil {
			return err
		}
		return InspectSyncEndpoint(ctx, "fixture", title, "auto")
	}
	e, err := OpenCanary(dir, target, active.Load, sync)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	claim := canaryRegisterFixture(t, e, target)
	source := SessionSource{target.Agent, target.Entry, target.SourceScope}
	if _, err := e.db.Exec("INSERT INTO session_reconciles VALUES('old-reconcile',?,'queued',1,1,'')", source.id()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ClaimSessionReconcile(ctx, source); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("canary scanner resumed an old reconciliation: %v", err)
	}
	if got := call[claimResponse](t, e, "title.claim", claim); got.Status != "disabled" {
		t.Fatalf("default claim %+v", got)
	}
	if _, err := e.Handle(ctx, "sync.retry", json.RawMessage(`{"id":"old-event"}`)); !errors.Is(err, ErrCanaryWriteBlocked) {
		t.Fatal(err)
	}
	if _, err := e.Handle(ctx, "records.releaseProtection", nil); !errors.Is(err, ErrCanaryWriteBlocked) {
		t.Fatal(err)
	}
	active.Store(true)
	wrong := claim
	wrong.SourceScope = strings.Repeat("e", 64)
	if got := call[claimResponse](t, e, "title.claim", wrong); got.Candidate != nil {
		t.Fatalf("wrong account claim %+v", got)
	}
	_, err = e.db.Exec(`INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,created_at,updated_at)
		VALUES('prior-attempt',?,?, '{}','queued',1,1)`, claim.Agent, claim.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if got := call[claimResponse](t, e, "title.claim", claim); got.Status != "disabled" {
		t.Fatalf("old queued work for the same native ID was admitted: %+v", got)
	}
	if _, err := e.db.Exec("DELETE FROM event_inbox WHERE idempotency_key='prior-attempt'"); err != nil {
		t.Fatal(err)
	}
	candidate := call[claimResponse](t, e, "title.claim", claim).Candidate
	if candidate == nil {
		t.Fatal("no canary candidate")
	}
	claim.ID, claim.WriteToken = candidate.ID, candidate.WriteToken
	active.Store(false)
	if got := call[claimResponse](t, e, "title.claim", claim); got.Status != "disabled" {
		t.Fatalf("expired lease %+v", got)
	}
	active.Store(true)
	if got := call[claimResponse](t, e, "title.claim", claim); got.Status != "authorized" {
		t.Fatalf("write authorization %+v", got)
	}
	if got := call[claimResponse](t, e, "title.claim", claim); got.Status == "authorized" {
		t.Fatal("duplicate native authorization")
	}
	afterRetry := e.now().Add(nativeRetryDelay + time.Millisecond)
	e.setTestClock(func() time.Time { return afterRetry })
	retryClaim := claim
	retryClaim.ID, retryClaim.WriteToken = "", ""
	if replay := call[claimResponse](t, e, "title.claim", retryClaim).Candidate; replay != nil {
		claim.WriteToken = replay.WriteToken
	}
	if got := call[claimResponse](t, e, "title.claim", claim); got.Status == "authorized" {
		t.Fatal("ambiguous native send received a second authorization after cooldown")
	}
	ack := scopedAckRequest{ackRequest: ackRequest{Agent: claim.Agent, SessionID: claim.SessionID,
		ID: claim.ID, ObservedTitle: target.Title}, SourceScope: claim.SourceScope, WriteToken: claim.WriteToken}
	if got := call[accepted](t, e, "title.ack", ack); !got.Accepted {
		t.Fatalf("title receipt %+v", got)
	}
	active.Store(false)
	if worked, err := e.processSync(); worked || err != nil || writes.Load() != 0 {
		t.Fatalf("inactive sync %v %v count %d", worked, err, writes.Load())
	}
	active.Store(true)
	if worked, err := e.processSync(); !worked || err != nil || writes.Load() != 1 {
		t.Fatalf("active sync %v %v count %d", worked, err, writes.Load())
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := OpenCanary(dir, target, active.Load, sync)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if got := call[claimResponse](t, restarted, "title.claim", claim); got.Status != "disabled" {
		t.Fatalf("old claim after restart %+v", got)
	}
	if worked, err := restarted.processSync(); worked || err != nil || writes.Load() != 1 {
		t.Fatalf("old queue after restart %v %v", worked, err)
	}
	var status, syncStatus string
	if err := restarted.db.QueryRow("SELECT status,sync_status FROM events WHERE id='old-event'").Scan(&status, &syncStatus); err != nil ||
		status != "claimed" || syncStatus != "pending" {
		t.Fatalf("old queue changed %s %s %v", status, syncStatus, err)
	}
}

func TestCanaryRefusesRetiredGenerationAndManualLock(t *testing.T) {
	for _, scenario := range []string{"manual-lock", "replacement", "next-revision", "mid-flight-manual-title"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			seed := engineAt(t, dir, nil)
			if err := seed.Close(); err != nil {
				t.Fatal(err)
			}
			target := canaryTargetFixture()
			e, err := OpenCanary(dir, target, func() bool { return true }, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			p := canaryRegisterFixture(t, e, target)
			c := call[claimResponse](t, e, "title.claim", p).Candidate
			if c == nil {
				t.Fatal("no candidate")
			}
			p.ID, p.WriteToken = c.ID, c.WriteToken
			switch scenario {
			case "manual-lock":
				if _, err := e.db.Exec("UPDATE sessions SET manual=1,protection_reason='manual_locked'"); err != nil {
					t.Fatal(err)
				}
			case "replacement":
				source := SessionSource{target.Agent, target.Entry, target.SourceScope}
				replacement := SessionSighting{SessionID: target.OrcaID, NativeID: "replacement", NativeScope: target.NativeScope,
					Revision: "other-turn", Verified: true, State: "ready", PreviousGeneration: 1}
				if err := e.ObserveSessions(t.Context(), source, []SessionSighting{replacement}, nil); err != nil {
					t.Fatal(err)
				}
			case "next-revision":
				if _, err := e.db.Exec("UPDATE session_registry SET revision='other-turn'"); err != nil {
					t.Fatal(err)
				}
			case "mid-flight-manual-title":
				manual := p
				manual.CurrentTitle = "changed by user"
				if got := call[claimResponse](t, e, "title.claim", manual); got.Status == "authorized" {
					t.Fatalf("changed title allowed %+v", got)
				}
			}
			if got := call[claimResponse](t, e, "title.claim", p); got.Status == "authorized" {
				t.Fatalf("retired permit allowed %+v", got)
			}
		})
	}
}

func canaryTargetFixture() CanaryTarget {
	return CanaryTarget{Agent: "pi", Entry: "orca", SourceScope: strings.Repeat("c", 64), NativeScope: strings.Repeat("a", 64),
		NativeID: "temporary-session", OrcaID: "temporary-place", Revision: "test-turn", Title: "Canary title",
		Generation: 1, CreatedAfter: time.Now().Add(-time.Second).UnixMilli()}
}

func canaryRegisterFixture(t *testing.T, e *Engine, target CanaryTarget) scopedClaimRequest {
	t.Helper()
	source := SessionSource{target.Agent, target.Entry, target.SourceScope}
	sighting := SessionSighting{SessionID: target.OrcaID, NativeID: target.NativeID,
		NativeScope: target.NativeScope, Revision: target.Revision, State: "ready", Verified: true}
	if err := e.ObserveSessions(t.Context(), source, []SessionSighting{sighting}, nil); err != nil {
		t.Fatal(err)
	}
	return scopedClaimRequest{claimRequest: claimRequest{Agent: target.Agent, SessionID: target.NativeID, Revision: target.Revision},
		SourceScope: target.NativeScope, NativeWriteProtocol: 2}
}
