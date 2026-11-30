package engine

import (
	"context"
	"testing"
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
