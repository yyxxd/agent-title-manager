package engine

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestNamingHundredSessionsAndLateReboundResult(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	goAhead := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-goAhead:
		default:
			close(goAhead)
		}
	})
	first, canceled := make(chan struct{}), make(chan struct{})
	var calls, active, peak atomic.Int32
	e.generate = func(ctx context.Context, req attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
			return modelResult{status: "failed"}
		}
		calls.Add(1)
		n := active.Add(1)
		defer active.Add(-1)
		for prior := peak.Load(); n > prior && !peak.CompareAndSwap(prior, n); prior = peak.Load() {
		}
		var revision string
		if err := e.db.QueryRow("SELECT revision FROM events WHERE id=?", *req.eventID).Scan(&revision); err != nil {
			t.Error(err)
			return modelResult{status: "failed"}
		}
		if revision == "slow" {
			close(first)
			<-ctx.Done()
			close(canceled)
			<-goAhead // Deliver a response even after cancellation.
			return modelResult{status: "completed", decision: decision{Action: "rename", Title: goodTitle}}
		}
		return modelResult{status: "completed", decision: decision{Action: "keep"}}
	}
	p := event("slow", "")
	title := ""
	p.OrcaID, p.OrcaTitle, p.OrcaNativeHandle = "old-chat", &title, "native"
	call[accepted](t, e, "event.submit", p)
	waitNamingSignal(t, first)
	p.Revision, p.OrcaID = "rebound", "new-chat"
	call[accepted](t, e, "event.submit", p)
	waitNamingSignal(t, canceled)
	for i := 1; i < 100; i++ {
		q := event(fmt.Sprintf("round-%03d", i), "")
		q.SessionID = fmt.Sprintf("session-%03d", i)
		call[accepted](t, e, "event.submit", q)
	}
	eventually(t, func() bool {
		var count int
		return e.db.QueryRow("SELECT count(*) FROM events WHERE status='kept'").Scan(&count) == nil && count == 99
	})
	var status string
	var starts int
	if err := e.db.QueryRow(`SELECT e.status,(SELECT count(*) FROM attempts WHERE event_id=e.id)
		FROM events e WHERE e.revision='rebound'`).Scan(&status, &starts); err != nil || status != "queued" || starts != 0 {
		t.Fatalf("same session started too soon: status=%q starts=%d err=%v", status, starts, err)
	}
	if reply := call[claimResponse](t, e, "title.claim", claimRequest{p.Agent, p.SessionID, "", p.Revision}); reply.Candidate != nil {
		t.Fatalf("old target leaked a candidate: %+v", reply)
	}
	close(goAhead)
	eventually(t, func() bool {
		return e.db.QueryRow("SELECT status FROM events WHERE revision='rebound'").Scan(&status) == nil && status == "kept"
	})
	var stale string
	if err := e.db.QueryRow("SELECT status FROM events WHERE revision='slow'").Scan(&stale); err != nil || stale != "stale" {
		t.Fatalf("late result: %q, %v", stale, err)
	}
	if calls.Load() != 101 || peak.Load() != 2 {
		t.Fatalf("100 sessions plus a rebind: starts=%d peak=%d", calls.Load(), peak.Load())
	}
	t.Logf("100 sessions, %d provider starts after one rebind, peak %d", calls.Load(), peak.Load())
}

func TestNamingRestartOnlyEvaluatesPendingRevision(t *testing.T) {
	dir := t.TempDir()
	e := engineAt(t, dir, nil)
	e.cancel()
	e.wg.Wait()
	e.ctx = t.Context()
	p := event("interrupted", "")
	call[accepted](t, e, "event.submit", p)
	job, err := e.nextModel()
	if err != nil || job == nil {
		t.Fatalf("could not enter running state: %+v, %v", job, err)
	}
	if _, err := e.startAttempt(t.Context(), attemptRequest{eventID: &job.id, agent: p.Agent}); err != nil {
		t.Fatal(err)
	}
	for _, revision := range []string{"queued-then-replaced", "queued-latest"} {
		p.Revision = revision
		call[accepted](t, e, "event.submit", p)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	allow := make(chan struct{})
	after, err := Open(dir, nil, func(ctx context.Context, _ string) bool {
		select {
		case <-allow:
			return true
		case <-ctx.Done():
			return false
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { after.Close() })
	var starts atomic.Int32
	after.generate = func(_ context.Context, _ attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
			return modelResult{status: "failed"}
		}
		starts.Add(1)
		return modelResult{status: "completed", decision: decision{Action: "keep"}}
	}
	close(allow)
	eventually(t, func() bool { return revisionRecord(t, after, "queued-latest").Status == "kept" })
	history := revisionRecord(t, after, "interrupted")
	if history.Status != "interrupted" || len(history.Attempts) != 1 || history.Attempts[0].Status != "interrupted" ||
		revisionRecord(t, after, "queued-then-replaced").Status != "stale" || starts.Load() != 1 {
		t.Fatalf("unexpected restart history: %+v, new starts=%d", history, starts.Load())
	}
	t.Logf("restart: one interrupted prior charge record, %d new start for the latest pending revision", starts.Load())
}

func TestNamingLatestUpdateKeepsFirstQueuePosition(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	e.cancel()
	e.wg.Wait()
	e.ctx = t.Context()
	p := event("earliest", "")
	call[accepted](t, e, "event.submit", p)
	for i := range 99 {
		q := event("same-turn-id", "")
		q.SessionID = fmt.Sprintf("other-%02d", i)
		call[accepted](t, e, "event.submit", q)
	}
	for i := range 50 {
		p.Revision = fmt.Sprintf("latest-%02d", i)
		call[accepted](t, e, "event.submit", p)
	}
	var queued int
	if err := e.db.QueryRow("SELECT count(*) FROM events WHERE status='queued' AND session_id=?", p.SessionID).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("coalesced session queue count = %d, %v", queued, err)
	}
	chosen, err := e.nextModel()
	if err != nil || chosen == nil || chosen.sessionID != p.SessionID {
		t.Fatalf("50 fresh updates pushed the queue head behind other sessions: %+v, %v", chosen, err)
	}
	var revision string
	if err := e.db.QueryRow("SELECT revision FROM events WHERE id=?", chosen.id).Scan(&revision); err != nil || revision != p.Revision {
		t.Fatalf("queue head did not contain the latest revision: %q, %v", revision, err)
	}
}

func TestLegacyCurrentRevisionPromotesOnlyFreshScopedInput(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	var starts atomic.Int32
	e.generate = func(_ context.Context, _ attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
			return modelResult{status: "failed"}
		}
		if starts.Add(1) == 1 {
			return modelResult{status: "completed", decision: decision{Action: "rename", Title: goodTitle}}
		}
		return modelResult{status: "completed", decision: decision{Action: "keep"}}
	}
	p := event("legacy", "")
	call[accepted](t, e, "event.submit", p)
	stamp := func() titleEligibility {
		return call[titleEligibility](t, e, "event.eligibility", map[string]string{"agent": p.Agent, "sessionId": p.SessionID})
	}
	prior := stamp()
	var picked *candidate
	eventually(t, func() bool {
		picked = call[claimResponse](t, e, "title.claim", claimRequest{p.Agent, p.SessionID, "", p.Revision}).Candidate
		return picked != nil
	})
	if result := call[accepted](t, e, "title.ack", ackRequest{p.Agent, p.SessionID, picked.ID, picked.Title}); !result.Accepted {
		t.Fatal(result)
	}
	p.Revision, p.CurrentTitle, p.TitleOrigin = "scoped", picked.Title, "auto"
	p.Turns[0].Text = "different goal"
	p.ProtectionEpoch = &prior.Epoch
	p.Observation = &eventObservation{Version: *prior.ObservationVersion, Scope: "account-a"}
	if got := call[accepted](t, e, "event.submit", p); got.Status != "stale_observation" {
		t.Fatalf("old token overwrote the title: %+v", got)
	}
	current := stamp()
	p.Observation.Version = *current.ObservationVersion
	if got := call[accepted](t, e, "event.submit", p); !got.Accepted {
		t.Fatalf("fresh token was blocked by the rejected receipt: %+v", got)
	}
	unknown := event("legacy-delayed", "")
	if got := call[accepted](t, e, "event.submit", unknown); got.Status != "observation_scope_unverified" {
		t.Fatalf("unscoped path overwrote scoped ownership: %+v", got)
	}
	current = stamp()
	p.Revision, p.Observation = "other-account", &eventObservation{Version: *current.ObservationVersion, Scope: "account-b"}
	if got := call[accepted](t, e, "event.submit", p); got.Status != "observation_scope_unverified" {
		t.Fatalf("other account changed the lane: %+v", got)
	}
	eventually(t, func() bool { return revisionRecord(t, e, "scoped").Status == "kept" })
	if starts.Load() != 2 {
		t.Fatalf("legacy and scoped starts: %d", starts.Load())
	}
}

func TestExpiredInitialClaimLetsPendingReviewRun(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	var clock atomic.Int64
	clock.Store(time.Now().UnixMilli())
	e.setTestClock(func() time.Time { return time.UnixMilli(clock.Load()) })
	var calls atomic.Int32
	e.generate = func(_ context.Context, _ attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
			return modelResult{status: "failed"}
		}
		if calls.Add(1) == 1 {
			return modelResult{status: "completed", decision: decision{Action: "rename", Title: goodTitle}}
		}
		return modelResult{status: "failed"}
	}
	p := event("unclaimed", "")
	call[accepted](t, e, "event.submit", p)
	eventually(t, func() bool { return revisionRecord(t, e, p.Revision).Status == "candidate" })
	old := call[claimResponse](t, e, "title.claim", claimRequest{p.Agent, p.SessionID, "", p.Revision})
	p.Revision = "next"
	call[accepted](t, e, "event.submit", p)
	if got := calls.Load(); got != 1 || old.Candidate == nil {
		t.Fatalf("first candidate did not hold its session: starts=%d candidate=%+v", got, old.Candidate)
	}
	clock.Add((initialClaimWindow + time.Millisecond).Milliseconds())
	if got := call[accepted](t, e, "title.ack", ackRequest{p.Agent, p.SessionID, old.Candidate.ID, old.Candidate.Title}); got.Accepted {
		t.Fatal("expired candidate was applied")
	}
	signal(e.modelWake)
	eventually(t, func() bool { return revisionRecord(t, e, "next").Status == "failed" })
	p.Revision = "after-failure"
	call[accepted](t, e, "event.submit", p)
	eventually(t, func() bool { return revisionRecord(t, e, p.Revision).Status == "failed" })
	if got := calls.Load(); got != 3 {
		t.Fatalf("failure retried or blocked the lane: %d calls", got)
	}
	t.Logf("expired claim and a failed invocation left the lane runnable, %d starts total", calls.Load())
}
