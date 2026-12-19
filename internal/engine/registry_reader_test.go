package engine

import (
	"errors"
	"testing"
)

// Two retries from the current reader race a delayed submission from the
// previous lease. Only the accepted payload may be reused after a restart.
func TestReaderLeaseConcurrentInboxDelivery(t *testing.T) {
	dir := t.TempDir()
	e := engineAt(t, dir, nil)
	ctx := t.Context()
	source := SessionSource{"claude", "native", DigestTitle("account")}
	item := SessionSighting{SessionID: "thread", NativeID: "thread", NativeScope: source.Scope, State: "ready", Verified: true, Revision: "source"}
	if err := e.ObserveSessions(ctx, source, []SessionSighting{item}, nil); err != nil {
		t.Fatal(err)
	}
	offer := func(revision string) registrySubmission {
		x := item
		if ok, err := e.StartRegistryRecovery(ctx, source, &x); err != nil || !ok {
			t.Fatal(ok, err)
		}
		token, err := e.RegistryRecoveryToken(ctx, source, x)
		if err != nil || token == "" {
			t.Fatal(err)
		}
		return registrySubmission{Token: token, Revision: revision, Observed: &eventObservation{Scope: source.Scope}}
	}
	expired := offer("expired")
	if _, err := e.db.Exec("UPDATE session_recovery_attempts SET due=0"); err != nil {
		t.Fatal(err)
	}
	current := offer("current")
	type result struct {
		revision, key string
		dup           bool
		err           error
	}
	ready := make(chan struct{})
	results := make(chan result, 3)
	for _, p := range []registrySubmission{expired, current, current} {
		go func() {
			<-ready
			row, dup, err := e.EnqueueInbox(ctx, "fixture", source.Agent, item.NativeID, p)
			results <- result{p.Revision, row.IdempotencyKey, dup, err}
		}()
	}
	close(ready)
	unique := 0
	var key string
	for range 3 {
		r := <-results
		if r.revision == "expired" {
			if !errors.Is(r.err, ErrRegistrationStale) {
				t.Errorf("expired offer: %+v", r)
			}
			continue
		}
		if r.err != nil || r.key == "" || key != "" && key != r.key {
			t.Errorf("current offer: %+v", r)
		}
		key = r.key
		if !r.dup {
			unique++
		}
	}
	if unique != 1 {
		t.Fatal(unique)
	}
	if state, err := e.MarkInboxRetry(ctx, key, "interrupted", "", "", ""); err != nil || state != InboxRetryableFailed {
		t.Fatal(state, err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = engineAt(t, dir, nil)
	row, dup, err := e.EnqueueInbox(ctx, "retry", source.Agent, item.NativeID, current)
	if err != nil || !dup || row.IdempotencyKey != key || row.Status != InboxRetryableFailed || row.Attempts != 1 {
		t.Fatal(row, dup, err)
	}
	if _, _, err := e.EnqueueInbox(ctx, "late", source.Agent, item.NativeID, expired); !errors.Is(err, ErrRegistrationStale) {
		t.Fatal(err)
	}
}
