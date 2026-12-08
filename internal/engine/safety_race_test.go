package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestSafetyGateRejectsChangedWriteEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*SafetyObservation)
	}{
		{"manual ownership with same title", func(o *SafetyObservation) { o.UserOwned = true }},
		{"revision advanced", func(o *SafetyObservation) { o.Revision = "2" }},
		{"binding lost", func(o *SafetyObservation) { o.BindingTrusted = false }},
		{"binding moved", func(o *SafetyObservation) { o.PathRoot = "other-root" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engineAt(t, t.TempDir(), nil)
			current := firstTurnObservation(tc.name)
			hooks := safetyHooks(func() SafetyObservation { return current }, "Generated", "Generated")
			hooks.Generate = func(context.Context, SafetyObservation) (string, error) {
				tc.change(&current)
				return "Generated", nil
			}
			writes := 0
			hooks.WriteTitle = func(context.Context, string) error { writes++; return nil }
			got, err := e.RunSafetyGate(t.Context(), SafetyGateRequest{OperationID: "attempt"}, hooks)
			if err != nil || got.Decision.Allowed || writes != 0 {
				t.Fatalf("changed evidence: decision=%+v, writes=%d, err=%v", got.Decision, writes, err)
			}
			op, err := e.Operation(t.Context(), "attempt")
			if err != nil || op.AfterTitle != "" || op.ReadbackConfirmed || op.OwnershipEpoch != 0 || op.ClaimState == Committed {
				t.Fatalf("changed evidence persisted an applied title: %+v, %v", op, err)
			}
		})
	}
}

func TestSafetyGateDeduplicatesWhileReadbackIsBlocked(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	current := firstTurnObservation("same-operation")
	req := SafetyGateRequest{OperationID: "same-operation"}
	if claim, err := e.ClaimSafetyOperation(ctx, current, req.OperationID); err != nil || !claim.Allowed {
		t.Fatalf("fixture claim: %+v, %v", claim, err)
	}
	var writes atomic.Int32
	readback, finish := make(chan struct{}), make(chan struct{})
	hooks := safetyHooks(func() SafetyObservation { return current }, "Generated", "Generated")
	hooks.WriteTitle = func(context.Context, string) error { writes.Add(1); return nil }
	hooks.Readback = func(ctx context.Context) (string, error) {
		close(readback)
		select {
		case <-finish:
			return "Generated", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	first := make(chan error, 1)
	go func() {
		_, err := e.RunSafetyGate(ctx, req, hooks)
		first <- err
	}()
	select {
	case <-readback:
	case <-ctx.Done():
		t.Fatal("first operation never reached readback")
	}
	duplicate := hooks
	duplicate.Readback = func(context.Context) (string, error) { return "Generated", nil }
	got, err := e.RunSafetyGate(ctx, req, duplicate)
	close(finish)
	if firstErr := <-first; firstErr != nil || err != nil || got.Decision.Allowed || writes.Load() != 1 {
		t.Fatalf("first=%v, duplicate=%+v, err=%v, writes=%d", firstErr, got.Decision, err, writes.Load())
	}
	op, err := e.Operation(ctx, req.OperationID)
	if err != nil || op.ClaimState != Committed || op.OwnershipEpoch != 1 || !op.ReadbackConfirmed {
		t.Fatalf("unexpected commit: %+v, %v", op, err)
	}
}

func firstTurnObservation(session string) SafetyObservation {
	return SafetyObservation{
		Agent: "antigravity", SessionID: session, Surface: "chat", PathRoot: "root", Turn: 1,
		FirstTurnEvidence: true, BindingTrusted: true, CASValid: true, NativeDefault: true,
		CurrentTitle: "Default", Revision: "1",
	}
}
