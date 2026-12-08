package engine

import (
	"context"
	"testing"
	"time"
)

func TestSafetyGateRunnerAndBoundaries(t *testing.T) {
	e, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := context.Background()
	o := SafetyObservation{Agent: "antigravity", SessionID: "s", Surface: "chat", PathRoot: "root", Turn: 1, FirstTurnEvidence: true, BindingTrusted: true, CASValid: true, CurrentTitle: "Default", NativeDefault: true, Revision: "1"}
	result, err := e.RunSafetyGate(ctx, SafetyGateRequest{Observation: o}, SafetyGateHooks{ReadFresh: func(context.Context) (SafetyObservation, error) { return o, nil }, Generate: func(context.Context, SafetyObservation) (string, error) { return "New", nil }, WriteTitle: func(context.Context, string) error { return nil }, Readback: func(context.Context) (string, error) { return "New", nil }})
	if err != nil || !result.Decision.Allowed || result.Operation.OwnershipEpoch != 1 {
		t.Fatalf("runner: %#v %v", result, err)
	}
	if d := EvaluateSafetyGate(SafetyObservation{Agent: "codex", Turn: 1, FirstTurnEvidence: true}); d.Allowed {
		t.Fatal("codex takeover allowed")
	}
	if _, err := e.CommitOperation(ctx, result.Operation.OpID, "Again", true); err == nil {
		t.Fatal("committed claim reused")
	}
}

func safetyHooks(read func() SafetyObservation, write, back string) SafetyGateHooks {
	return SafetyGateHooks{ReadFresh: func(context.Context) (SafetyObservation, error) { return read(), nil }, Generate: func(context.Context, SafetyObservation) (string, error) { return write, nil }, WriteTitle: func(context.Context, string) error { return nil }, Readback: func(context.Context) (string, error) { return back, nil }}
}

func TestSafetyGateCASAndReadbackProtection(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	ctx := context.Background()
	o := SafetyObservation{Agent: "antigravity", SessionID: "cas", Surface: "chat", PathRoot: "root", Turn: 1, FirstTurnEvidence: true, BindingTrusted: true, CASValid: true, NativeDefault: true, CurrentTitle: "Default", Revision: "1"}
	for _, tc := range []struct {
		name, nextTitle, nextRevision string
	}{
		{"manual title", "User", "1"},
		{"new revision with same title", "Default", "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initial := o
			initial.SessionID = tc.name
			current := initial
			hooks := safetyHooks(func() SafetyObservation { return current }, "New", "New")
			hooks.Generate = func(context.Context, SafetyObservation) (string, error) {
				current.CurrentTitle, current.Revision = tc.nextTitle, tc.nextRevision
				return "New", nil
			}
			hooks.WriteTitle = func(context.Context, string) error {
				t.Error("stale candidate reached the title writer")
				return nil
			}
			got, err := e.RunSafetyGate(ctx, SafetyGateRequest{Observation: initial}, hooks)
			if err != nil || got.Decision.Allowed || got.Decision.ReasonCode != "cas_mismatch" {
				t.Fatalf("cas=%#v err=%v", got, err)
			}
		})
	}
	o.SessionID = "readback"
	got, err := e.RunSafetyGate(ctx, SafetyGateRequest{Observation: o}, safetyHooks(func() SafetyObservation { return o }, "New", "Other"))
	if err != nil || got.Decision.Allowed || got.Decision.ReasonCode != "readback_mismatch" {
		t.Fatalf("readback=%#v err=%v", got, err)
	}
	op, err := e.Operation(ctx, got.Decision.OperationID)
	if err != nil || op.ClaimState != Failed {
		t.Fatalf("readback failure was not persisted: %#v %v", op, err)
	}
}

func TestSafetyGateUnknownTitleDoesNotGenerateOrWrite(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	observation := SafetyObservation{
		Agent: "antigravity", SessionID: "unknown-origin", Surface: "chat", PathRoot: "root",
		Turn: 1, FirstTurnEvidence: true, BindingTrusted: true, CASValid: true,
		CurrentTitle: "Existing title", Revision: "1",
	}
	hooks := safetyHooks(func() SafetyObservation { return observation }, "New", "New")
	hooks.Generate = func(context.Context, SafetyObservation) (string, error) {
		t.Error("unknown origin reached the model")
		return "New", nil
	}
	hooks.WriteTitle = func(context.Context, string) error {
		t.Error("unknown origin reached the title writer")
		return nil
	}
	got, err := e.RunSafetyGate(t.Context(), SafetyGateRequest{Observation: observation}, hooks)
	if err != nil || got.Decision.Allowed || got.Decision.ReasonCode != "title_origin_ambiguous" {
		t.Fatalf("unknown title safety decision: %#v %v", got, err)
	}
}

func TestSafetyGateHistoryRetryAndManagedMatch(t *testing.T) {
	e, _ := Open(t.TempDir(), nil)
	defer e.Close()
	ctx := context.Background()
	history := SafetyObservation{Agent: "antigravity", SessionID: "history", Surface: "chat", PathRoot: "root", Turn: 1, FirstTurnEvidence: true, BindingTrusted: true, CASValid: true, NativeDefault: true}
	if err := e.RecordLedgerObservation(ctx, Operation{OpID: "history-observed", Agent: history.Agent, SessionID: history.SessionID, OwnershipState: OwnershipUnknown, ClaimState: Failed}); err != nil {
		t.Fatal(err)
	}
	if got, err := e.RunSafetyGate(ctx, SafetyGateRequest{Observation: history}, safetyHooks(func() SafetyObservation { return history }, "x", "x")); err != nil || got.Decision.Allowed {
		t.Fatal("history was allowed")
	}
	retry := history
	retry.SessionID = "retry"
	retry.Turn = 1
	d, err := e.ClaimSafetyOperation(ctx, retry, "retry-op")
	if err != nil || !d.Allowed {
		t.Fatal(err)
	}
	retry.Turn = 2
	got, err := e.RunSafetyGate(ctx, SafetyGateRequest{Observation: retry, OperationID: "retry-op"}, safetyHooks(func() SafetyObservation { return retry }, "x", "x"))
	if err != nil || got.Decision.ReasonCode != "claim_invalidated" {
		t.Fatalf("retry=%#v", got)
	}
	managed := Operation{OpID: "managed", Agent: "antigravity", SessionID: "managed", OwnershipState: OwnershipATM, ClaimState: Claimed}
	if _, err := e.ClaimOperation(ctx, managed); err != nil {
		t.Fatal(err)
	}
	if _, err := e.CommitOperation(ctx, "managed", "Title", true); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := e.MatchManagedOperation(ctx, "antigravity", "managed", "Title"); err != nil || !ok {
		t.Fatalf("match=%v err=%v", ok, err)
	}
	time.Sleep(2 * time.Millisecond)
	if err := e.RecordLedgerObservation(ctx, Operation{OpID: "user-observed", Agent: "antigravity", SessionID: "managed", OwnershipState: OwnershipUser, ClaimState: Failed}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := e.MatchManagedOperation(ctx, "antigravity", "managed", "Title"); err != nil || ok {
		t.Fatalf("user override matched=%v", ok)
	}
}
