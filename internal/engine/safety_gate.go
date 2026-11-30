package engine

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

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
	if strings.TrimSpace(o.CurrentTitle) != "" && !(o.NativeDefault || o.NativeAutomatic) {
		return SafetyDecision{PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: "title_origin_ambiguous", OwnershipState: string(OwnershipUnknown)}
	}
	if !o.CASValid {
		return SafetyDecision{PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: "cas_failed", OwnershipState: string(OwnershipUnknown)}
	}
	return SafetyDecision{Allowed: true, PolicyID: AGYFirstTurnTakeoverV1, ReasonCode: "eligible", OwnershipState: string(OwnershipATM)}
}

func (e *Engine) ClaimSafetyOperation(ctx context.Context, o SafetyObservation, opID string) (SafetyDecision, error) {
	d := EvaluateSafetyGate(o)
	d.OperationID = opID
	if !d.Allowed {
		return d, nil
	}
	if opID == "" {
		return d, errors.New("操作标识无效")
	}
	now := e.now().UnixMilli()
	err := transactVoid(ctx, e.db, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM title_operations WHERE agent=? AND session_id=?)`, o.Agent, o.SessionID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			d.Allowed = false
			d.ReasonCode = "history_exists"
			d.OwnershipState = string(OwnershipUnknown)
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,turn_id,before_title_digest,claim_state,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, opID, o.Agent, o.SessionID, o.Surface, d.PolicyID, OwnershipATM, o.TurnID, DigestTitle(o.CurrentTitle), Claimed, now, now)
		return err
	})
	d.OperationID = opID
	return d, err
}

func (e *Engine) CommitSafetyOperation(ctx context.Context, opID, title string, readback bool) (Operation, error) {
	return e.CommitOperation(ctx, opID, title, readback)
}
