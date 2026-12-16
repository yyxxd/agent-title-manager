package engine

import (
	"context"
	"database/sql"
	"time"
)

func (job syncJob) operationID() string { return "orca:" + job.id }

func (job syncJob) persist(ctx context.Context, tx *sql.Tx, now int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO title_operations(
		op_id,agent,session_id,surface,policy_id,ownership_state,before_title_digest,after_title,
		claim_state,created_at,updated_at,source_revision,source_version,source_scope,protection_epoch,expires_at)
		VALUES(?,?,?,'orca','orca_sync','atm_owned',?,?,'claimed',?,?,?,?,?,?,?)
		ON CONFLICT(op_id) DO UPDATE SET claim_state='claimed', attempts=0, next_attempt_at=0,
		updated_at=excluded.updated_at, error_code='', source_revision=excluded.source_revision,
		source_version=excluded.source_version,source_scope=excluded.source_scope,
		protection_epoch=excluded.protection_epoch,expires_at=excluded.expires_at
		WHERE title_operations.claim_state='failed' AND title_operations.write_started=0`,
		job.operationID(), job.agent, job.sessionID, DigestTitle(job.expected), job.title,
		now, now, job.revision, job.version, job.scope, job.protectionEpoch, job.expires)
	return err
}

type syncIntent struct {
	engine *Engine
	job    syncJob
}

type endpointEvidence struct {
	target, origin    string
	revision, version string
	started, receipt  bool
}

func getSyncIntent(ctx context.Context) *syncIntent {
	state, _ := ctx.Value(syncTargetKey{}).(syncTargetState)
	return state.intent
}

func IsManualRetry(ctx context.Context) bool {
	i := getSyncIntent(ctx)
	return i != nil && i.job.manualRetry
}

func SyncIntentScope(ctx context.Context) (string, bool) {
	if intent := getSyncIntent(ctx); intent != nil {
		return intent.job.scope, true
	}
	return "", false
}

func (i *syncIntent) withEndpoint(ctx context.Context, target string, verify func(*sql.Tx, endpointEvidence) error) error {
	if target == "" {
		return ErrSyncReadPending
	}
	return transactVoid(ctx, i.engine.db, func(tx *sql.Tx) error {
		job, err := i.job.checkedGeneration(ctx, tx)
		if err != nil {
			return err
		}
		e := endpointEvidence{revision: job.revision, version: job.version}
		var same bool
		err = tx.QueryRowContext(ctx, `SELECT host_target,before_origin,write_started,
			CASE WHEN policy_id IN `+orcaChatPolicies+` THEN write_receipt=2 OR (write_receipt=3 AND readback_confirmed=1)
			ELSE write_receipt=1 END,
			claim_state='claimed' AND before_title_digest=? AND after_title=? AND source_revision=?
			AND source_version=? AND source_scope=? AND protection_epoch=? AND expires_at>?
			AND (?='' OR (policy_id=? AND write_token=? AND host_revision=?))
			FROM title_operations WHERE op_id=? AND agent=? AND session_id=? AND surface='orca' AND ownership_state='atm_owned'`,
			DigestTitle(i.job.expected), i.job.title, job.revision, job.version, i.job.scope, i.job.protectionEpoch,
			i.engine.now().UnixMilli(), i.job.chatWriter, i.job.chatWriter, i.job.chatGeneration, i.job.hostRevision, i.job.operationID(), i.job.agent, i.job.sessionID).
			Scan(&e.target, &e.origin, &e.started, &e.receipt, &same)
		if err == sql.ErrNoRows {
			return ErrSyncStale
		}
		if err != nil {
			return err
		}
		if !same || e.target != "" && e.target != target {
			return ErrSyncStale
		}
		return verify(tx, e)
	})
}

type syncReadKey struct{}
type syncRead struct {
	intent            *syncIntent
	revision, version string
}

// BeginSyncRead snapshots the pinned generation before any external lookup.
// The transaction ends before the caller contacts the host. Only inspection
// consumes this evidence: a real write receipt survives intervening echoes.
func BeginSyncRead(ctx context.Context) (context.Context, error) {
	i := getSyncIntent(ctx)
	if i == nil || !i.job.unnamedBot {
		return ctx, nil
	}
	job, err := transact(ctx, i.engine.db, func(tx *sql.Tx) (syncJob, error) {
		return i.job.checkedGeneration(ctx, tx)
	})
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, syncReadKey{}, syncRead{i, job.revision, job.version}), nil
}

// InspectSyncEndpoint pins the verified physical destination and classifies a
// read. A matching title without our receipt cannot establish ownership.
func InspectSyncEndpoint(ctx context.Context, target, title, origin string) error {
	i := getSyncIntent(ctx)
	if i == nil || i.job.chatWriter != "" {
		return ErrSyncStale
	}
	if err := CheckSyncTarget(ctx, title, origin); err != nil {
		return err
	}
	return i.withEndpoint(ctx, target, func(tx *sql.Tx, e endpointEvidence) error {
		if i.job.unnamedBot {
			read, _ := ctx.Value(syncReadKey{}).(syncRead)
			if read.intent != i {
				return ErrSyncStale
			}
			if read.revision != e.revision || read.version != e.version {
				return ErrSyncReadPending
			}
		}
		switch {
		case title == i.job.title:
			if !e.started {
				return ErrSyncAlreadyPresent
			}
			if !e.receipt {
				return ErrSyncReadPending
			}
			_, err := tx.ExecContext(ctx, "UPDATE title_operations SET readback_confirmed=1 WHERE op_id=?", i.job.operationID())
			return err
		case e.started && title == i.job.expected:
			// An old title after a timeout is not evidence that the write failed.
			return ErrSyncReadPending
		case title != i.job.expected || e.target != "" && e.origin != origin:
			return ErrSyncSkipped
		default:
			_, err := tx.ExecContext(ctx, `UPDATE title_operations SET host_target=?,before_origin=?
				WHERE op_id=? AND host_target=''`, target, origin, i.job.operationID())
			return err
		}
	})
}

func BeginSyncWrite(ctx context.Context, target string) error {
	i := getSyncIntent(ctx)
	if i == nil || i.job.chatWriter != "" {
		return ErrSyncStale
	}
	return i.withEndpoint(ctx, target, func(tx *sql.Tx, e endpointEvidence) error {
		if c := i.engine.canary; c != nil {
			ok, err := c.binding(ctx, tx)
			if err != nil {
				return err
			}
			if !ok || !c.live() || c.eventID != i.job.id || i.job.orcaID != c.target.OrcaID ||
				!c.match(i.job.agent, i.job.sessionID, i.job.scope) || e.started {
				return ErrCanaryWriteBlocked
			}
		}
		if e.target == "" {
			return ErrSyncStale
		}
		if e.started {
			return ErrSyncReadPending
		}
		_, err := tx.ExecContext(ctx, `UPDATE title_operations SET write_started=1
			WHERE op_id=?`, i.job.operationID())
		return err
	})
}

func RecordSyncReceipt(ctx context.Context, target string) error {
	return recordSyncReceipt(ctx, target, false)
}

// RecordOrcaChatChange requires independent, request-correlated proof of an
// actual change from the trusted writer. An applied reply alone is ambiguous.
func RecordOrcaChatChange(ctx context.Context, target string) error {
	return recordSyncReceipt(ctx, target, true)
}

func recordSyncReceipt(ctx context.Context, target string, chatChange bool) error {
	i := getSyncIntent(ctx)
	if i == nil || chatChange != (i.job.chatWriter != "") {
		return ErrSyncStale
	}
	// Keep legacy Chat receipts (1) distinguishable after a restart.
	receiptKind := 1
	if chatChange {
		receiptKind = 2
	}
	receipt := *i
	receipt.job.recordingReceipt = true
	queued := false
	// A trusted response can reach bookkeeping when the host deadline has
	// elapsed. Keep the values but bound this local transaction separately.
	record, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	err := receipt.withEndpoint(record, target, func(tx *sql.Tx, e endpointEvidence) error {
		if e.target == "" || !e.started {
			return ErrSyncStale
		}
		if e.receipt {
			return nil
		}
		now := i.engine.now().UnixMilli()
		res, err := tx.ExecContext(record, `UPDATE events SET sync_status='pending',updated=?
			WHERE id=? AND sync_status='readback_required'`, now, i.job.id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		queued = n != 0
		_, err = tx.ExecContext(record, `UPDATE title_operations SET write_receipt=?,
			next_attempt_at=CASE WHEN ? THEN 0 ELSE next_attempt_at END WHERE op_id=?`, receiptKind, queued, i.job.operationID())
		return err
	})
	if err == nil && queued {
		signal(i.engine.syncWake)
	}
	return err
}
