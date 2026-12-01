package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

type OwnershipState string

const (
	OwnershipATM        OwnershipState = "atm_owned"
	OwnershipUser       OwnershipState = "user_owned"
	OwnershipNative     OwnershipState = "native_observed"
	OwnershipUnknown    OwnershipState = "unknown_protected"
	OwnershipUnreadable OwnershipState = "unreadable"
)

type ClaimState string

const (
	Claimed     ClaimState = "claimed"
	Committed   ClaimState = "committed"
	Failed      ClaimState = "failed"
	Invalidated ClaimState = "invalidated"
)

type Operation struct {
	OpID, Agent, SessionID, Surface, PolicyID         string
	OwnershipState                                    OwnershipState
	OwnershipEpoch                                    int64
	TurnID, BeforeTitleDigest, AfterTitle, HostTarget string
	ClaimState                                        ClaimState
	ReadbackConfirmed                                 bool
	ErrorCode                                         string
	CreatedAt, UpdatedAt                              int64
}

func DigestTitle(title string) string {
	d := sha256.Sum256([]byte(title))
	return hex.EncodeToString(d[:])
}

func (e *Engine) ClaimOperation(ctx context.Context, op Operation) (Operation, error) {
	if op.OpID == "" || !validKey(op.Agent, op.SessionID) {
		return Operation{}, errors.New("操作标识无效")
	}
	now := e.now().UnixMilli()
	if op.CreatedAt == 0 {
		op.CreatedAt = now
	}
	op.UpdatedAt = now
	if op.ClaimState == "" {
		op.ClaimState = Claimed
	}
	if op.OwnershipState == "" {
		op.OwnershipState = OwnershipUnknown
	}
	_, err := e.db.ExecContext(ctx, `INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,ownership_epoch,turn_id,before_title_digest,after_title,host_target,claim_state,readback_confirmed,error_code,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, op.OpID, op.Agent, op.SessionID, op.Surface, op.PolicyID, op.OwnershipState, op.OwnershipEpoch, op.TurnID, op.BeforeTitleDigest, op.AfterTitle, op.HostTarget, op.ClaimState, op.ReadbackConfirmed, op.ErrorCode, op.CreatedAt, op.UpdatedAt)
	return op, err
}

func (e *Engine) CommitOperation(ctx context.Context, opID, afterTitle string, readback bool) (Operation, error) {
	var op Operation
	err := transactVoid(ctx, e.db, func(tx *sql.Tx) error {
		var state, claim string
		var confirmed int
		err := tx.QueryRowContext(ctx, `SELECT agent,session_id,surface,policy_id,ownership_state,ownership_epoch,turn_id,before_title_digest,after_title,host_target,claim_state,readback_confirmed,error_code,created_at,updated_at FROM title_operations WHERE op_id=?`, opID).Scan(&op.Agent, &op.SessionID, &op.Surface, &op.PolicyID, &state, &op.OwnershipEpoch, &op.TurnID, &op.BeforeTitleDigest, &op.AfterTitle, &op.HostTarget, &claim, &confirmed, &op.ErrorCode, &op.CreatedAt, &op.UpdatedAt)
		if err != nil {
			return err
		}
		if !readback {
			return errors.New("写后读回不一致")
		}
		op.OwnershipState = OwnershipState(state)
		op.ClaimState = ClaimState(claim)
		now := e.now().UnixMilli()
		result, err := tx.ExecContext(ctx, `UPDATE title_operations SET after_title=?,claim_state='committed',readback_confirmed=1,ownership_epoch=ownership_epoch+1,updated_at=? WHERE op_id=? AND claim_state='claimed'`, afterTitle, now, opID)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed != 1 {
			return errors.New("操作 claim 已失效")
		}
		op.AfterTitle = afterTitle
		op.ClaimState = Committed
		op.ReadbackConfirmed = true
		op.OwnershipEpoch++
		op.UpdatedAt = now
		return nil
	})
	return op, err
}

func (e *Engine) InvalidateOperation(ctx context.Context, opID, reason string) error {
	return e.transitionOperation(ctx, opID, Invalidated, reason)
}

func (e *Engine) FailOperation(ctx context.Context, opID, reason string) error {
	return e.transitionOperation(ctx, opID, Failed, reason)
}

func (e *Engine) transitionOperation(ctx context.Context, opID string, state ClaimState, reason string) error {
	if opID == "" {
		return errors.New("操作标识无效")
	}
	result, err := e.db.ExecContext(ctx, `UPDATE title_operations SET claim_state=?,error_code=?,updated_at=? WHERE op_id=? AND claim_state='claimed'`, state, reason, e.now().UnixMilli(), opID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("操作 claim 已失效")
	}
	return nil
}

func (e *Engine) RecordLedgerObservation(ctx context.Context, op Operation) error {
	if op.OpID == "" {
		op.OpID = "observation-" + DigestTitle(op.Agent+op.SessionID+op.ErrorCode+time.Now().String())
	}
	if op.ClaimState == "" {
		op.ClaimState = Failed
	}
	if op.OwnershipState == "" {
		op.OwnershipState = OwnershipUnknown
	}
	_, err := e.ClaimOperation(ctx, op)
	return err
}

func (e *Engine) MatchManagedOperation(ctx context.Context, agent, session, title string) (Operation, bool, error) {
	var opID string
	err := e.db.QueryRowContext(ctx, `SELECT op_id FROM title_operations AS own WHERE agent=? AND session_id=? AND claim_state='committed' AND readback_confirmed=1 AND after_title=? AND NOT EXISTS (SELECT 1 FROM title_operations AS later WHERE later.agent=own.agent AND later.session_id=own.session_id AND later.created_at>own.updated_at AND later.ownership_state='user_owned') ORDER BY ownership_epoch DESC,updated_at DESC LIMIT 1`, agent, session, title).Scan(&opID)
	if errors.Is(err, sql.ErrNoRows) {
		return Operation{}, false, nil
	}
	if err != nil {
		return Operation{}, false, err
	}
	op, err := e.Operation(ctx, opID)
	return op, err == nil, err
}

func transactVoid(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	_, err := transact(ctx, db, func(tx *sql.Tx) (struct{}, error) { return struct{}{}, fn(tx) })
	return err
}

func (e *Engine) SessionHasOperations(ctx context.Context, agent, session string) (bool, error) {
	var found bool
	err := e.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM title_operations WHERE agent=? AND session_id=?)`, agent, session).Scan(&found)
	return found, err
}

func (e *Engine) Operation(ctx context.Context, opID string) (Operation, error) {
	var op Operation
	var state, claim string
	var confirmed int
	err := e.db.QueryRowContext(ctx, `SELECT agent,session_id,surface,policy_id,ownership_state,ownership_epoch,turn_id,before_title_digest,after_title,host_target,claim_state,readback_confirmed,error_code,created_at,updated_at FROM title_operations WHERE op_id=?`, opID).Scan(&op.Agent, &op.SessionID, &op.Surface, &op.PolicyID, &state, &op.OwnershipEpoch, &op.TurnID, &op.BeforeTitleDigest, &op.AfterTitle, &op.HostTarget, &claim, &confirmed, &op.ErrorCode, &op.CreatedAt, &op.UpdatedAt)
	op.OpID = opID
	op.OwnershipState = OwnershipState(state)
	op.ClaimState = ClaimState(claim)
	op.ReadbackConfirmed = confirmed != 0
	return op, err
}
