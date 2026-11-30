package engine

import "context"

const AGYFirstTurnTakeoverV1 = "agy_first_turn_takeover_v1"

type SafetyObservation struct {
	Agent, SessionID, Surface, PathRoot, CurrentTitle, DefaultTitle, Origin, Revision, TurnID  string
	Turn                                                                                       int
	BindingTrusted, FirstTurnEvidence, UserOwned, ManualLocked, NativeDefault, NativeAutomatic bool
	CASValid, ReadbackValid                                                                    bool
}
type SafetyDecision struct {
	Allowed                                           bool
	PolicyID, ReasonCode, OwnershipState, OperationID string
}

func EvaluateSafetyGate(o SafetyObservation) SafetyDecision {
	if o.Agent != "antigravity" {
		return SafetyDecision{PolicyID: "deny", ReasonCode: "agent_not_eligible", OwnershipState: string(OwnershipUnknown)}
	}
	if o.Turn != 1 || !o.FirstTurnEvidence {
		return SafetyDecision{PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: "missing_first_turn_evidence", OwnershipState: string(OwnershipUnknown)}
	}
	if !o.BindingTrusted || o.Surface == "" || o.PathRoot == "" {
		return SafetyDecision{PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: "untrusted_binding", OwnershipState: string(OwnershipUnknown)}
	}
	if o.UserOwned || o.ManualLocked {
		return SafetyDecision{PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: "user_owned", OwnershipState: string(OwnershipUser)}
	}
	if stringsTrim(o.CurrentTitle) != "" && !(o.NativeDefault || o.NativeAutomatic) {
		return SafetyDecision{PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: "title_origin_ambiguous", OwnershipState: string(OwnershipUnknown)}
	}
	if !o.CASValid {
		return SafetyDecision{PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: "cas_failed", OwnershipState: string(OwnershipUnknown)}
	}
	return SafetyDecision{Allowed: true, PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: "eligible", OwnershipState: string(OwnershipATM)}
}

func stringsTrim(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t' || s[0] == '\n' || s[0] == '\r') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t' || s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

func (e *Engine) ClaimSafetyOperation(ctx context.Context, o SafetyObservation, opID string) (SafetyDecision, error) {
	d := EvaluateSafetyGate(o)
	d.OperationID = opID
	if !d.Allowed {
		return d, nil
	}
	_, err := e.ClaimOperation(ctx, Operation{OpID: opID, Agent: o.Agent, SessionID: o.SessionID, Surface: o.Surface, PolicyID: d.PolicyID, OwnershipState: OwnershipATM, TurnID: o.TurnID, BeforeTitleDigest: DigestTitle(o.CurrentTitle), ClaimState: Claimed})
	return d, err
}

func (e *Engine) CommitSafetyOperation(ctx context.Context, opID, title string, readback bool) (Operation, error) {
	return e.CommitOperation(ctx, opID, title, readback)
}
