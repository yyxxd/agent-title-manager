package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func inspectFreshEndpoint(ctx context.Context, target, title, origin string) error {
	read, err := BeginSyncRead(ctx)
	if err != nil {
		return err
	}
	return InspectSyncEndpoint(read, target, title, origin)
}

func TestBotAlreadyPresentRequiresCurrentRead(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	var calls atomic.Int32
	p := throttledBotProof(t, e, &calls)
	target := DigestTitle("owner A")
	if ok, err := e.AttachUnnamedCodexBot(t.Context(), p, target); err != nil || !ok {
		t.Fatal(ok, err)
	}
	e.setSyncRetryDelays([]time.Duration{0})
	reads := 0
	e.syncer = func(ctx context.Context, _, _, title string) error {
		read, err := BeginSyncRead(ctx)
		if err != nil {
			return err
		}
		reads++
		if reads == 1 {
			submitBotObservation(t, e, "during-initial", "unbound")
		}
		return InspectSyncEndpoint(read, target, title, "manual")
	}
	for _, want := range []string{"pending", "unchanged"} {
		if worked, err := e.processSync(); err != nil || !worked {
			t.Fatal(worked, err)
		}
		if got := revisionRecord(t, e, "first").SyncStatus; got != want {
			t.Fatal(got, want)
		}
	}
	if reads != 2 || calls.Load() != 1 {
		t.Fatal(reads, calls.Load())
	}
}
