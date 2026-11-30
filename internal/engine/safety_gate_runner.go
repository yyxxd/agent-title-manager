package engine

import (
	"context"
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

var safetyLocks sync.Map

func safetySessionLock(agent, session string) *sync.Mutex {
	key := agent + "\x00" + session
	value, _ := safetyLocks.LoadOrStore(key, &sync.Mutex{})
	return value.(*sync.Mutex)
}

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
	lock := safetySessionLock(fresh.Agent, fresh.SessionID)
	lock.Lock()
	if req.OperationID != "" && (fresh.Turn >= 2 || fresh.UserOwned || fresh.ManualLocked) {
		_ = e.InvalidateOperation(ctx, opID, "turn_or_user_changed")
		lock.Unlock()
		return SafetyGateResult{Decision: SafetyDecision{PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: "claim_invalidated", OwnershipState: string(OwnershipUnknown), OperationID: opID}}, nil
	}
	var decision SafetyDecision
	if req.OperationID != "" {
		existing, lookupErr := e.Operation(ctx, opID)
		if lookupErr == nil && existing.Agent == fresh.Agent && existing.SessionID == fresh.SessionID && existing.ClaimState == Claimed {
			decision = EvaluateSafetyGate(fresh)
			decision.OperationID = opID
		} else if lookupErr == nil {
			lock.Unlock()
			return SafetyGateResult{Decision: SafetyDecision{PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: "claim_not_active", OwnershipState: string(OwnershipUnknown), OperationID: opID}}, nil
		} else {
			decision, err = e.ClaimSafetyOperation(ctx, fresh, opID)
		}
	} else {
		decision, err = e.ClaimSafetyOperation(ctx, fresh, opID)
	}
	lock.Unlock()
	if err != nil || !decision.Allowed {
		return SafetyGateResult{Decision: decision}, err
	}
	title, err := hooks.Generate(ctx, fresh)
	if err != nil {
		_ = e.FailOperation(ctx, opID, "generation_failed")
		return SafetyGateResult{Decision: decision}, err
	}
	lock.Lock()
	latest, err := hooks.ReadFresh(ctx)
	if err == nil && !sameSafetyObservation(fresh, latest) {
		_ = e.FailOperation(ctx, opID, "cas_mismatch")
		lock.Unlock()
		decision.Allowed = false
		decision.ReasonCode = "cas_mismatch"
		return SafetyGateResult{Decision: decision}, nil
	}
	if err != nil {
		lock.Unlock()
		return SafetyGateResult{}, err
	}
	err = hooks.WriteTitle(ctx, title)
	lock.Unlock()
	if err != nil {
		_ = e.FailOperation(ctx, opID, "write_failed")
		return SafetyGateResult{Decision: decision}, err
	}
	readback, err := hooks.Readback(ctx)
	if err != nil || readback != title {
		_ = e.FailOperation(ctx, opID, "readback_mismatch")
		decision.Allowed = false
		decision.ReasonCode = "readback_mismatch"
		if err != nil {
			return SafetyGateResult{Decision: decision}, err
		}
		return SafetyGateResult{Decision: decision}, nil
	}
	op, err := e.CommitSafetyOperation(ctx, opID, title, true)
	if err != nil {
		return SafetyGateResult{Decision: decision}, err
	}
	decision.ReasonCode = "committed"
	return SafetyGateResult{Decision: decision, Operation: op, Title: title}, nil
}

func sameSafetyObservation(a, b SafetyObservation) bool {
	return a.Agent == b.Agent && a.SessionID == b.SessionID && a.Surface == b.Surface && a.PathRoot == b.PathRoot && a.Turn == b.Turn && a.CurrentTitle == b.CurrentTitle && a.Revision == b.Revision
}
