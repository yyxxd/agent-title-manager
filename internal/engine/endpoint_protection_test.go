package engine

import (
	"context"
	"sync/atomic"
	"testing"
)

func submitProtectionSnapshot(t *testing.T, e *Engine, p submission, scope string) accepted {
	t.Helper()
	eligibility := call[titleEligibility](t, e, "event.eligibility", sessionRequest{p.Agent, p.SessionID, p.Revision, scope})
	if eligibility.ObservationVersion == nil {
		t.Fatal("freshness token unavailable")
	}
	p.Observation = &eventObservation{Version: *eligibility.ObservationVersion, Scope: scope}
	p.ProtectionEpoch = &eligibility.Epoch
	return call[accepted](t, e, "event.submit", p)
}

func TestUnlockReassessesOneFreshSameRevisionAfterRestart(t *testing.T) {
	dir := t.TempDir()
	before := engineAt(t, dir, nil)
	p := event("latest-settled", "User title")
	p.TitleOrigin = "manual"
	submitProtectionSnapshot(t, before, p, "account")
	old := revisionRecord(t, before, p.Revision)
	target := call[ProtectionTarget](t, before, "records.protectionTarget", idRequest{old.ID})
	wrong := target
	wrong.SourceScope = "other-account"
	if got := call[accepted](t, before, "records.releaseProtection", protectionRelease{ProtectionTarget: wrong, NativeTitle: "User title"}); got.Accepted {
		t.Fatal("wrong account released the lock")
	}
	request := protectionRelease{ProtectionTarget: target, NativeTitle: "User title"}
	if !call[accepted](t, before, "records.releaseProtection", request).Accepted || call[accepted](t, before, "records.releaseProtection", request).Accepted {
		t.Fatal("expected exactly one release")
	}
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}

	after := engineAt(t, dir, nil)
	var attempts atomic.Int32
	after.generate = func(_ context.Context, _ attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
		}
		attempts.Add(1)
		return modelResult{status: "completed", decision: decision{Action: "keep"}}
	}
	state := call[titleEligibility](t, after, "event.eligibility", sessionRequest{p.Agent, p.SessionID, p.Revision, target.SourceScope})
	if state.Seen || state.Locked || state.Epoch != target.Epoch+1 {
		t.Fatalf("recheck marker did not survive restart: %+v", state)
	}
	p.ProtectionEpoch = &target.Epoch
	p.Observation = &eventObservation{Version: target.ObservationVersion, Scope: target.SourceScope}
	p.TitleOrigin = "unknown"
	if result := call[accepted](t, after, "event.submit", p); result.Status != InboxSkippedProtected {
		t.Fatalf("old observation replayed: %+v", result)
	}
	submitProtectionSnapshot(t, after, p, "account")
	eventually(t, func() bool {
		return revisionRecord(t, after, p.Revision).ID != old.ID && latest(t, after).Status == "kept"
	})
	submitProtectionSnapshot(t, after, p, "account")
	var archived string
	if err := after.db.QueryRow("SELECT archived_revision FROM events WHERE id=?", old.ID).Scan(&archived); err != nil || archived != p.Revision || attempts.Load() != 1 {
		t.Fatalf("old history changed or recheck repeated: archived=%q calls=%d err=%v", archived, attempts.Load(), err)
	}
	t.Log("one model invocation after restart, same revision, two unlock calls and preserved old event")
}

func TestUnknownEndpointProtectionCanRecoverWithoutGroupLock(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	var attempts atomic.Int32
	e.generate = func(_ context.Context, _ attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
		}
		attempts.Add(1)
		return modelResult{status: "completed", decision: decision{Action: "rename", Title: goodTitle}}
	}
	p := event("same-revision", "Native title with unknown origin")
	position := "Orca title with unknown origin"
	p.TitleOrigin = "unknown"
	p.OrcaID, p.OrcaTitle, p.OrcaOrigin, p.OrcaNativeHandle = "chat", &position, "unknown", p.SessionID
	submitProtectionSnapshot(t, e, p, "account")
	s, err := loadSession(t.Context(), e.db, p.Agent, p.SessionID)
	if err != nil || s.protection() != decisionProtected || attempts.Load() != 0 {
		t.Fatalf("unknown was not protected locally: %+v, %v", s, err)
	}
	p.TitleOrigin = "auto"
	submitProtectionSnapshot(t, e, p, "account")
	var claim claimResponse
	eventually(t, func() bool {
		claim, err = e.claimScoped(t.Context(), claimRequest{p.Agent, p.SessionID, p.CurrentTitle, p.Revision}, "account")
		return err == nil && claim.Candidate != nil
	})
	if once, err := e.authorizeNativeWrite(t.Context(), scopedClaimRequest{claimRequest: claimRequest{p.Agent, p.SessionID, p.CurrentTitle, p.Revision},
		ID: claim.Candidate.ID, SourceScope: "account", WriteToken: claim.Candidate.WriteToken}); err != nil || once.Status != "authorized" {
		t.Fatalf("expected native authorization: %+v, %v", once, err)
	}
	ack, err := e.ackScoped(t.Context(), ackRequest{p.Agent, p.SessionID, claim.Candidate.ID, goodTitle}, "account", claim.Candidate.WriteToken)
	if err != nil || !ack.Accepted || ack.SyncStatus != "protected" {
		t.Fatalf("native assessment touched unknown Orca title: %+v, %v", ack, err)
	}
	p.CurrentTitle, p.OrcaOrigin = goodTitle, "auto"
	got := submitProtectionSnapshot(t, e, p, "account")
	if got.SyncStatus != "pending" || attempts.Load() != 1 {
		t.Fatalf("known Orca provenance did not re-evaluate only the destination: %+v, models=%d", got, attempts.Load())
	}
}

func TestScopedOrcaManualCancelsRunningModelAndInvalidatesSync(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	started, canceled := make(chan struct{}), make(chan struct{})
	e.generate = func(ctx context.Context, _ attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
			return modelResult{status: "failed"}
		}
		close(started)
		<-ctx.Done()
		close(canceled)
		return modelResult{status: "completed", decision: decision{Action: "rename", Title: goodTitle}}
	}
	p := event("running", "")
	empty := ""
	p.OrcaID, p.OrcaTitle, p.OrcaOrigin, p.OrcaNativeHandle = "chat", &empty, "auto", p.SessionID
	submitProtectionSnapshot(t, e, p, "account")
	waitNamingSignal(t, started)
	if _, err := e.db.Exec(`INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_base,orca_origin,sync_status,created,updated)
		VALUES('awaiting-sync',?,?, 'prior', '', 'prior-title','applied','chat','','auto','pending',1,1)`, p.Agent, p.SessionID); err != nil {
		t.Fatal(err)
	}
	title := "Manual Orca edit during model call"
	p.Revision, p.OrcaTitle, p.OrcaOrigin = "lock", &title, "manual"
	submitProtectionSnapshot(t, e, p, "account")
	waitNamingSignal(t, canceled)
	eventually(t, func() bool {
		job := revisionRecord(t, e, "running")
		return job.Status == "stale" && len(job.Attempts) == 1 && job.Attempts[0].Status == "completed"
	})
	if job := revisionRecord(t, e, "prior"); job.SyncStatus != "stale" {
		t.Fatalf("prior queued sync is still actionable: %+v", job)
	}
}
