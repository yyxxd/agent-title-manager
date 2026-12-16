package engine

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestCanaryAutomationUsesFormalModelAndFreezesForeignWork(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	seed := engineAt(t, dir, nil)
	var requests, writes atomic.Int32
	modelStarted, allowModel := make(chan struct{}, 1), make(chan struct{})
	httpProvider(t, seed, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		modelStarted <- struct{}{}
		<-allowModel
		_, _ = w.Write([]byte(usageReply))
	})
	settings, _, err := loadSettings(ctx, seed.db)
	if err != nil {
		t.Fatal(err)
	}
	seed.cancel()
	seed.wg.Wait()
	if _, err := seed.db.Exec(`INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,created_at,updated_at)
		VALUES('old','pi','outside','{}','queued',1,1);
		INSERT INTO sessions(agent,session_id,revision,title,manual) VALUES('pi','outside','old','',0);
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated)
		VALUES('old','pi','outside','old','','','queued','','',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	target := canaryTargetFixture()
	target.Title = ""
	target.ProjectDir = filepath.Join(dir, "project")
	model := CanaryModel{"api", settings.APIBaseURL}
	syncer := func(ctx context.Context, id, before, desired string) error {
		if id != target.OrcaID || before != "" || desired != goodTitle {
			return ErrSyncStale
		}
		if err := InspectSyncEndpoint(ctx, id, before, "auto"); err != nil {
			return err
		}
		if err := BeginSyncWrite(ctx, id); err != nil {
			return err
		}
		writes.Add(1)
		if err := RecordSyncReceipt(ctx, id); err != nil {
			return err
		}
		return InspectSyncEndpoint(ctx, id, desired, "auto")
	}
	core, err := OpenCanary(dir, target, func() bool { return true }, syncer)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	released := false
	defer func() {
		if !released {
			close(allowModel)
		}
	}()
	var nativeTitle atomic.Value
	nativeTitle.Store("")
	core.SetCanaryNativeReadback(func(context.Context) (string, error) { return nativeTitle.Load().(string), nil })
	p := canaryRegisterFixture(t, core, target)
	if err := core.StartCanaryModel(model); err != nil {
		t.Fatal(err)
	}
	foreign := event(target.Revision, "")
	if _, _, err := core.EnqueueInbox(ctx, "different", foreign.Agent, foreign.SessionID, foreign); !errors.Is(err, ErrCanaryWriteBlocked) {
		t.Fatalf("wrong target admitted: %v", err)
	}
	if c := call[claimResponse](t, core, "title.claim", p); c.Status != "disabled" || c.Candidate != nil {
		t.Fatalf("unsubmitted target was not fenced: %+v", c)
	}
	in := event(target.Revision, "")
	in.Agent, in.SessionID = target.Agent, target.NativeID
	in.TitleOrigin = "auto"
	in.Project = filepath.Join(dir, "outside")
	epoch := int64(0)
	in.ProtectionEpoch = &epoch
	in.Observation = &eventObservation{Scope: target.NativeScope}
	if _, _, err := core.EnqueueInbox(ctx, "wrong-project", in.Agent, in.SessionID, in); !errors.Is(err, ErrCanaryWriteBlocked) {
		t.Fatalf("outside project admitted: %v", err)
	}
	in.Project = target.ProjectDir
	entry, duplicate, err := core.EnqueueInbox(ctx, "fresh", in.Agent, in.SessionID, in)
	if err != nil || duplicate {
		t.Fatalf("enqueue %v %v", duplicate, err)
	}
	if c := call[claimResponse](t, core, "title.claim", p); c.Status != "pending" || c.Candidate != nil {
		t.Fatalf("durably queued target should be pending: %+v", c)
	}
	foreignClaim := p
	foreignClaim.SourceScope = "other-account"
	if c := call[claimResponse](t, core, "title.claim", foreignClaim); c.Status != "disabled" || c.Candidate != nil {
		t.Fatalf("wrong scope was treated as pending: %+v", c)
	}
	if _, duplicate, err := core.EnqueueInbox(ctx, "second", in.Agent, in.SessionID, in); err != nil || !duplicate {
		t.Fatalf("replay enqueue %v %v", duplicate, err)
	}
	due, err := core.ClaimDueInbox(ctx, 4)
	if err != nil || len(due) != 1 || due[0].IdempotencyKey != entry.IdempotencyKey {
		t.Fatalf("due work %d: %v", len(due), err)
	}
	in.IngressKey, in.OrcaID, in.OrcaTitle, in.OrcaOrigin = entry.IdempotencyKey, target.OrcaID, &target.OrcaBeforeTitle, "auto"
	if result := call[accepted](t, core, "event.submit", in); !result.Accepted {
		t.Fatalf("formal submission rejected: %+v", result)
	}
	select {
	case <-modelStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("title model did not start")
	}
	if c := call[claimResponse](t, core, "title.claim", p); c.Status != "pending" || c.Candidate != nil {
		t.Fatalf("in-flight model should be pending: %+v", c)
	}
	close(allowModel)
	released = true
	var claim claimResponse
	eventually(t, func() bool {
		claim = call[claimResponse](t, core, "title.claim", p)
		return claim.Candidate != nil
	})
	if claim.Candidate.Title != goodTitle || requests.Load() != 1 {
		t.Fatal("candidate did not come from the single formal model request")
	}
	p.ID, p.WriteToken = claim.Candidate.ID, claim.Candidate.WriteToken
	nativeTitle.Store("manual change")
	if got := call[claimResponse](t, core, "title.claim", p); got.Status == "authorized" {
		t.Fatal("independent read shows changed title")
	}
	nativeTitle.Store("")
	if got := call[claimResponse](t, core, "title.claim", p); got.Status != "authorized" {
		t.Fatalf("write authorization: %+v", got)
	}
	ack := scopedAckRequest{ackRequest: ackRequest{Agent: p.Agent, SessionID: p.SessionID, ID: p.ID, ObservedTitle: goodTitle},
		SourceScope: p.SourceScope, WriteToken: p.WriteToken}
	if got := call[accepted](t, core, "title.ack", ack); got.Accepted {
		t.Fatal("unpersisted title accepted as successful")
	}
	nativeTitle.Store(goodTitle)
	if got := call[accepted](t, core, "title.ack", ack); !got.Accepted {
		t.Fatal("native readback was not accepted")
	}
	if worked, err := core.processSync(); !worked || err != nil || writes.Load() != 1 {
		t.Fatalf("Orca write count %d: %v %v", writes.Load(), worked, err)
	}
	var old string
	if err := core.db.QueryRow("SELECT status FROM event_inbox WHERE idempotency_key='old'").Scan(&old); err != nil || old != "queued" {
		t.Fatalf("old inbox changed: %q %v", old, err)
	}
	core.RevokeCanary()
	if c := call[claimResponse](t, core, "title.claim", p); c.Status != "disabled" {
		t.Fatalf("revoked lease retained permit: %+v", c)
	}
}

func TestCanaryAutomationRefusesManualOrUnprovenNativeBaseline(t *testing.T) {
	target := canaryTargetFixture()
	target.ProjectDir = t.TempDir()
	epoch := int64(0)
	for _, scenario := range []struct {
		title, origin string
		want          bool
	}{
		{"manual title", "manual", false},
		{"unproven title", "unknown", false},
		{"unproven title", "", false},
		{"", "manual", false},
		{"", "unknown", true},
		{"confirmed automatic title", "auto", true},
	} {
		target.BeforeTitle = scenario.title
		c := canaryRun{target: target, active: func() bool { return true }, model: &CanaryModel{}}
		in := event(target.Revision, scenario.title)
		in.Agent, in.SessionID, in.Project = target.Agent, target.NativeID, target.ProjectDir
		in.TitleOrigin, in.ProtectionEpoch = scenario.origin, &epoch
		in.Observation = &eventObservation{Scope: target.NativeScope}
		if got := c.matchesSubmission(in); got != scenario.want {
			t.Errorf("title %q origin %q admitted=%t, want %t", scenario.title, scenario.origin, got, scenario.want)
		}
	}
}
