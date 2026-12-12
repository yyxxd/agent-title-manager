package engine

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestSyncBackoffDoesNotBlockAnotherEndpoint(t *testing.T) {
	first, second := make(chan struct{}, 1), make(chan struct{}, 1)
	e := engineAt(t, t.TempDir(), func(_ context.Context, id, expected, title string) error {
		if id == "unavailable" {
			first <- struct{}{}
			return errors.New("fixture unavailable")
		}
		second <- struct{}{}
		return nil
	})
	e.setSyncRetryDelays([]time.Duration{time.Minute})
	for _, id := range []string{"unavailable", "independent"} {
		empty := ""
		p := submission{Agent: "codex", SessionID: id, Revision: "native", CurrentTitle: "observed",
			TitleOrigin: "auto", OrcaID: id, OrcaTitle: &empty, OrcaOrigin: "auto", NativeOnly: true, Turns: []turn{}}
		call[accepted](t, e, "event.submit", p)
	}
	waitNamingSignal(t, first)
	select {
	case <-second:
	case <-time.After(time.Second):
		t.Fatal("the first endpoint's retry delay blocked an independent endpoint")
	}
}

func TestSyncIntentResumeRequiresSameEndpointAndReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, title, origin, endpoint, wantStatus    string
		begin, receipt, expired, newEpoch, readError bool
		writes                                       int
	}{
		{name: "crash before write", title: "", origin: "auto", endpoint: "same", wantStatus: "synced", writes: 1},
		{name: "crash after begin before host call", begin: true, title: "", origin: "auto", endpoint: "same", wantStatus: "synced", writes: 1},
		{name: "receipt durable before crash", begin: true, receipt: true, title: "observed", origin: "manual", endpoint: "same", wantStatus: "synced"},
		{name: "same text without receipt", begin: true, title: "observed", origin: "manual", endpoint: "same", wantStatus: "readback_required"},
		{name: "matching text written by someone else", title: "observed", origin: "manual", endpoint: "same", wantStatus: "unchanged"},
		{name: "same account display name but different endpoint", begin: true, receipt: true, title: "observed", origin: "manual", endpoint: "other", wantStatus: "stale"},
		{name: "manual relabel of original baseline", begin: true, title: "", origin: "manual", endpoint: "same", wantStatus: "skipped"},
		{name: "third title stops old write", title: "someone else", origin: "auto", endpoint: "same", wantStatus: "skipped"},
		{name: "unreadable title awaits verification", begin: true, readError: true, endpoint: "same", wantStatus: "readback_required"},
		{name: "expired intent", begin: true, expired: true, endpoint: "same", wantStatus: "readback_required"},
		{name: "new protection epoch", begin: true, newEpoch: true, endpoint: "same", wantStatus: "stale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			e := engineAt(t, dir, nil)
			empty := ""
			call[accepted](t, e, "event.submit", submission{Agent: "codex", SessionID: "session", Revision: "native",
				CurrentTitle: "observed", TitleOrigin: "auto", OrcaID: "chat", OrcaTitle: &empty, OrcaOrigin: "auto",
				NativeOnly: true, Turns: []turn{}})
			job, err := e.nextSync()
			if err != nil || job == nil {
				t.Fatalf("cannot stage intent: %+v, %v", job, err)
			}
			intent := syncIntent{engine: e, job: *job}
			ctx := context.WithValue(t.Context(), syncTargetKey{}, syncTargetState{
				intent: &intent, check: func(ctx context.Context, _, _ string) error { return job.check(ctx, e.db) },
			})
			if err := InspectSyncEndpoint(ctx, "same", "", "auto"); err != nil {
				t.Fatal(err)
			}
			if tc.begin {
				if err := BeginSyncWrite(ctx, "same"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.receipt {
				if err := RecordSyncReceipt(ctx, "same"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.newEpoch {
				if _, err := e.db.Exec("UPDATE sessions SET protection_epoch=protection_epoch+1"); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}

			after := engineAt(t, dir, nil)
			if tc.expired {
				after.setTestClock(func() time.Time { return time.UnixMilli(job.expires + 1) })
			}
			writes, reads := 0, 0
			after.syncer = func(ctx context.Context, _, _, desired string) error {
				reads++
				if tc.readError {
					return ErrSyncReadPending
				}
				if err := InspectSyncEndpoint(ctx, tc.endpoint, tc.title, tc.origin); err != nil || tc.title == desired {
					return err
				}
				if err := BeginSyncWrite(ctx, tc.endpoint); err != nil {
					return err
				}
				writes++
				if err := RecordSyncReceipt(ctx, tc.endpoint); err != nil {
					return err
				}
				return InspectSyncEndpoint(ctx, tc.endpoint, desired, "manual")
			}
			if worked, err := after.processSync(); err != nil || !worked {
				t.Fatalf("recovery did not run: %t, %v", worked, err)
			}
			got := latest(t, after).SyncStatus
			if got != tc.wantStatus || writes != tc.writes || (tc.expired || tc.newEpoch) && reads != 0 {
				t.Fatalf("state=%q, reads=%d, writes=%d, want %q and %d writes", got, reads, writes, tc.wantStatus, tc.writes)
			}
			op, err := after.Operation(t.Context(), job.operationID())
			if err != nil || op.HostTarget != "same" || op.BeforeTitleDigest != DigestTitle("") ||
				op.AfterTitle != "observed" || op.ReadbackConfirmed != (got == "synced") {
				t.Fatalf("evidence lost or false ownership: %+v, %v", op, err)
			}
			if got == "readback_required" && call[accepted](t, after, "sync.retry", idRequest{ID: job.id}).Accepted {
				t.Fatal("normal retry activated a readback-only record")
			}
		})
	}
}

func TestNativeReceiptRequiresCurrentPermitAndAccount(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	var clock atomic.Int64
	clock.Store(time.Now().UnixMilli())
	e.setTestClock(func() time.Time { return time.UnixMilli(clock.Load()) })
	e.generate = func(_ context.Context, _ attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
		}
		return modelResult{status: "completed", decision: decision{Action: "rename", Title: goodTitle}}
	}
	p := event("first", "")
	submitProtectionSnapshot(t, e, p, "account")
	eventually(t, func() bool { return revisionRecord(t, e, p.Revision).Status == "candidate" })
	claim := func() *candidate {
		c, err := e.claimScoped(t.Context(), claimRequest{p.Agent, p.SessionID, "", p.Revision}, "account")
		if err != nil || c.Candidate == nil || c.Candidate.WriteToken == "" {
			t.Fatalf("missing native intent: %+v, %v", c, err)
		}
		return c.Candidate
	}
	first := claim()
	p.Revision = "latest"
	submitProtectionSnapshot(t, e, p, "account")
	reissued := claim()
	if first.ID != reissued.ID || first.WriteToken == reissued.WriteToken {
		t.Fatalf("first-title candidate did not rebind only its permit: %+v, %+v", first, reissued)
	}
	request := ackRequest{p.Agent, p.SessionID, first.ID, first.Title}
	for _, proof := range []struct{ scope, permit string }{
		{"account", first.WriteToken}, {"account", ""}, {"other", reissued.WriteToken},
	} {
		result, err := e.ackScoped(t.Context(), request, proof.scope, proof.permit)
		if err != nil || result.Accepted {
			t.Fatalf("unproven receipt accepted: %+v, %v", result, err)
		}
	}
	begin := scopedClaimRequest{claimRequest: claimRequest{p.Agent, p.SessionID, p.CurrentTitle, p.Revision},
		ID: reissued.ID, SourceScope: "account", WriteToken: reissued.WriteToken}
	if result, err := e.authorizeNativeWrite(t.Context(), begin); err != nil || result.Status != "authorized" {
		t.Fatalf("current permit did not authorize: %+v, %v", result, err)
	}
	if result, err := e.authorizeNativeWrite(t.Context(), begin); err != nil || result.Status == "authorized" {
		t.Fatalf("duplicate authorization could write twice: %+v, %v", result, err)
	}
	if observed := claim(); observed.WriteToken != reissued.WriteToken {
		t.Fatal("a reread during backoff changed the permit")
	}
	clock.Add(nativeRetryDelay.Milliseconds())
	retried := claim()
	if retried.ID != reissued.ID || retried.WriteToken == reissued.WriteToken {
		t.Fatal("a baseline reread after backoff did not refresh the permit")
	}
	if result, err := e.ackScoped(t.Context(), request, "account", reissued.WriteToken); err != nil || result.Accepted {
		t.Fatalf("previous receipt committed after retry: %+v, %v", result, err)
	}
	begin.WriteToken = retried.WriteToken
	if result, err := e.authorizeNativeWrite(t.Context(), begin); err != nil || result.Status != "authorized" {
		t.Fatalf("retry was not authorized after baseline reread: %+v, %v", result, err)
	}
	if result, err := e.ackScoped(t.Context(), request, "account"); err != nil || result.Accepted {
		t.Fatalf("receipt without the authorized token was accepted: %+v, %v", result, err)
	}
	if result, err := e.ackScoped(t.Context(), request, "account", retried.WriteToken); err != nil || !result.Accepted {
		t.Fatalf("current receipt did not commit: %+v, %v", result, err)
	}
}
