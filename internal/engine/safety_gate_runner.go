package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"
)

type SafetyGateRequest struct {
	Observation SafetyObservation
	OperationID string
}
type SafetyGateHooks struct {
	ReadFresh  func(context.Context) (SafetyObservation, error)
	Generate   func(context.Context, SafetyObservation) (string, error)
	WriteTitle func(context.Context, string) error
	Readback   func(context.Context) (string, error)
}
type SafetyGateResult struct {
	Decision  SafetyDecision
	Operation Operation
	Title     string
}

var safetyInFlight sync.Map

func (e *Engine) RunSafetyGate(ctx context.Context, req SafetyGateRequest, hooks SafetyGateHooks) (SafetyGateResult, error) {
	if hooks.ReadFresh == nil || hooks.Generate == nil || hooks.WriteTitle == nil || hooks.Readback == nil {
		return SafetyGateResult{}, errors.New("安全门 hooks 不完整")
	}
	fresh, err := hooks.ReadFresh(ctx)
	if err != nil {
		return SafetyGateResult{}, err
	}
	opID := req.OperationID
	if opID == "" {
		opID = fmt.Sprintf("op-%x", DigestTitle(fresh.Agent+fresh.SessionID+time.Now().String()))
	}
	session := [2]string{fresh.Agent, fresh.SessionID}
	if _, busy := safetyInFlight.LoadOrStore(session, struct{}{}); busy {
		return blockedSafetyOperation(opID, "claim_in_flight"), nil
	}
	defer safetyInFlight.Delete(session)

	claim, err := e.prepareSafetyClaim(ctx, fresh, opID)
	if err != nil || !claim.Decision.Allowed {
		return claim, err
	}
	title, err := hooks.Generate(ctx, fresh)
	if err != nil {
		return blockedSafetyOperation(opID, "generation_failed"), errors.Join(err, e.FailOperation(ctx, opID, "generation_failed"))
	}
	latest, err := hooks.ReadFresh(ctx)
	if err != nil {
		return blockedSafetyOperation(opID, "cas_mismatch"), errors.Join(err, e.FailOperation(ctx, opID, "cas_mismatch"))
	}
	if !sameSafetyObservation(fresh, latest) || !EvaluateSafetyGate(latest).Allowed {
		return blockedSafetyOperation(opID, "cas_mismatch"), e.FailOperation(ctx, opID, "cas_mismatch")
	}
	op, err := e.Operation(ctx, opID)
	if err != nil {
		return blockedSafetyOperation(opID, "claim_not_active"), err
	}
	if !matchesSafetyClaim(op, latest) {
		return blockedSafetyOperation(opID, "claim_not_active"), nil
	}
	if err := hooks.WriteTitle(ctx, title); err != nil {
		return blockedSafetyOperation(opID, "write_failed"), errors.Join(err, e.FailOperation(ctx, opID, "write_failed"))
	}
	readback, err := hooks.Readback(ctx)
	if err != nil || readback != title {
		return blockedSafetyOperation(opID, "readback_mismatch"), errors.Join(err, e.FailOperation(ctx, opID, "readback_mismatch"))
	}
	op, err = e.CommitSafetyOperation(ctx, opID, title, true)
	if err != nil {
		return blockedSafetyOperation(opID, "commit_failed"), err
	}
	decision := claim.Decision
	decision.ReasonCode = "committed"
	return SafetyGateResult{Decision: decision, Operation: op, Title: title}, nil
}

func sameSafetyObservation(a, b SafetyObservation) bool {
	a.ReadbackValid, b.ReadbackValid = false, false
	return a == b
}

func (e *Engine) prepareSafetyClaim(ctx context.Context, fresh SafetyObservation, opID string) (SafetyGateResult, error) {
	existing, err := e.Operation(ctx, opID)
	if errors.Is(err, sql.ErrNoRows) {
		decision, err := e.ClaimSafetyOperation(ctx, fresh, opID)
		return SafetyGateResult{Decision: decision}, err
	}
	if err != nil || !matchesSafetyClaim(existing, fresh) {
		return blockedSafetyOperation(opID, "claim_not_active"), err
	}
	decision := EvaluateSafetyGate(fresh)
	if !decision.Allowed {
		return blockedSafetyOperation(opID, "claim_invalidated"), e.InvalidateOperation(ctx, opID, "turn_or_user_changed")
	}
	decision.OperationID = opID
	return SafetyGateResult{Decision: decision}, nil
}

func matchesSafetyClaim(op Operation, o SafetyObservation) bool {
	return op.ClaimState == Claimed && op.OwnershipState == OwnershipATM && op.PolicyID == AGYFirstTurnTakeoverV1 &&
		op.Agent == o.Agent && op.SessionID == o.SessionID && op.Surface == o.Surface &&
		op.TurnID == o.TurnID && op.BeforeTitleDigest == DigestTitle(o.CurrentTitle)
}

func blockedSafetyOperation(opID, reason string) SafetyGateResult {
	return SafetyGateResult{Decision: SafetyDecision{
		PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: reason, OwnershipState: string(OwnershipUnknown), OperationID: opID,
	}}
}
