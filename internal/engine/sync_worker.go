package engine

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"time"
)

const syncIntentLifetime = 8 * time.Minute

func (e *Engine) syncWorker() {
	defer e.wg.Done()
	// One short follow-up catches concurrent startup and burst commits whose
	// notifications were coalesced before the last drain finished.
	followUp := true
	for e.ctx.Err() == nil {
		worked, err := e.processSync()
		if err != nil && e.ctx.Err() == nil {
			log.Printf("sync worker: %T", err)
		}
		if worked && err == nil {
			followUp = true
			continue
		}
		wait := e.syncWait()
		if err != nil {
			wait = 2 * time.Second
		}
		if followUp && wait > 2*time.Second {
			wait = 2 * time.Second
		}
		followUp = false
		timer := time.NewTimer(wait)
		select {
		case <-e.ctx.Done():
		case <-e.syncWake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (e *Engine) syncWait() time.Duration {
	const poll = 30 * time.Second
	now := e.now().UnixMilli()
	var due sql.NullInt64
	err := e.reader().QueryRowContext(e.ctx, `SELECT min(coalesce(o.next_attempt_at,0)) FROM events e
        JOIN sessions s USING(agent,session_id)
		LEFT JOIN title_operations o ON o.op_id='orca:'||e.id WHERE e.sync_status='pending'`).Scan(&due)
	if err != nil || !due.Valid {
		return poll
	}
	if due.Int64 <= now {
		if e.canary != nil {
			return 2 * time.Second
		}
		return 10 * time.Millisecond
	}
	delay := time.Duration(due.Int64-now) * time.Millisecond
	if delay < poll {
		return delay
	}
	return poll
}

func (e *Engine) nextSync() (*syncJob, error) {
	ctx := e.ctx
	return transact(ctx, e.db, func(tx *sql.Tx) (*syncJob, error) {
		now := e.now().UnixMilli()
		canaryEvent := ""
		if c := e.canary; c != nil {
			if allowed, err := c.binding(ctx, tx); err != nil || !allowed || !c.live() || c.target.OrcaID == "" {
				return nil, err
			}
			canaryEvent = c.eventID
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE events AS e SET sync_status='stale',updated=?
				WHERE sync_status='pending' AND (orca_base IS NULL OR archived_revision<>'' OR NOT `+currentSyncSession+`)`, now); err != nil {
				return nil, err
			}
		}
		var job syncJob
		var claimed, expired int64
		err := tx.QueryRowContext(ctx, `SELECT e.id,e.agent,e.session_id,e.orca_id,e.orca_base,e.title,e.native_handle,
			CASE WHEN o.claim_state='claimed' THEN o.source_revision ELSE s.revision END,
			CASE WHEN o.claim_state='claimed' THEN o.protection_epoch ELSE s.protection_epoch END,
			s.manual,e.orca_origin,s.orca_managed,coalesce(o.policy_id='orca_unnamed_bot',0),coalesce(o.policy_id='orca_manual_retry',0),
			CASE WHEN o.claim_state='claimed' THEN o.source_version ELSE coalesce(src.version,'') END,
			CASE WHEN o.claim_state='claimed' THEN o.source_scope ELSE coalesce(src.scope,'') END,
			CASE WHEN o.claim_state='claimed' THEN o.attempts ELSE 0 END,
			CASE WHEN o.claim_state='claimed' THEN o.expires_at ELSE 0 END,
			CASE WHEN o.policy_id IN `+orcaChatPolicies+` THEN o.policy_id ELSE '' END,
			coalesce(o.write_token,''),coalesce(o.host_target,''),e.base,coalesce(o.host_revision,''),s.session_kind='bot'
			FROM events e JOIN sessions s USING(agent,session_id)
			LEFT JOIN ingress_observations src USING(agent,session_id)
			LEFT JOIN title_operations o ON o.op_id='orca:'||e.id
			WHERE e.sync_status='pending' AND coalesce(o.next_attempt_at,0)<=? AND (?='' OR e.id=?)
			ORDER BY e.updated,e.rowid LIMIT 1`, now, canaryEvent, canaryEvent).
			Scan(&job.id, &job.agent, &job.sessionID, &job.orcaID, &job.expected, &job.title, &job.nativeHandle,
				&job.revision, &job.protectionEpoch, &job.manual, &job.origin, &job.managed, &job.unnamedBot, &job.manualRetry,
				&job.version, &job.scope, &claimed, &expired, &job.chatWriter, &job.chatGeneration, &job.chatTarget, &job.nativeBefore, &job.hostRevision, &job.chatBot)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		job.attempts = int(claimed)
		job.expires = expired
		if job.expires == 0 {
			job.expires = now + syncIntentLifetime.Milliseconds()
		}
		if err := job.persist(ctx, tx, now); err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, "UPDATE events SET sync_status='writing',updated=? WHERE id=?", now, job.id)
		return &job, err
	})
}

func (e *Engine) setSyncRetryDelays(delays []time.Duration) {
	e.retryMu.Lock()
	e.syncRetryDelays = append([]time.Duration(nil), delays...)
	e.retryMu.Unlock()
}

func (e *Engine) getSyncRetryDelays() []time.Duration {
	e.retryMu.RLock()
	delays := append([]time.Duration(nil), e.syncRetryDelays...)
	e.retryMu.RUnlock()
	return delays
}

func (e *Engine) processSync() (bool, error) {
	job, err := e.nextSync()
	if err != nil || job == nil {
		return false, err
	}
	run, cancel := context.WithTimeout(e.ctx, syncCallTimeout)
	defer cancel()
	intent := syncIntent{engine: e, job: *job}
	switch {
	case !e.now().Before(time.UnixMilli(job.expires)):
		err = ErrSyncReadPending
	default:
		if err = job.checkLive(run, e.db); err == nil {
			state := syncTargetState{
				target: SyncTarget{job.agent, job.sessionID, job.nativeHandle, job.title},
				intent: &intent,
				check: func(ctx context.Context, liveTitle, liveOrigin string) error {
					// A manual recovery can write only over the exact auto baseline.
					// A read of the desired title still needs the receipt checks in InspectSyncEndpoint.
					if job.manualRetry && liveTitle != job.title && (liveTitle != job.expected || liveOrigin != "auto") {
						return ErrSyncSkipped
					}
					if liveTitle != job.title && job.origin == "auto" && liveOrigin == "manual" &&
						(job.managed == "" || job.managed != job.expected) {
						return ErrSyncSkipped
					}
					return job.checkLive(ctx, e.db)
				},
			}
			err = e.syncer(context.WithValue(run, syncTargetKey{}, state), job.orcaID, job.expected, job.title)
		}
	}
	if e.ctx.Err() != nil {
		return true, nil
	}
	ctx, finish := context.WithTimeout(context.Background(), 3*time.Second)
	defer finish()
	ended, finishErr := e.finishSync(ctx, *job, err)
	if finishErr == nil && ended {
		e.notifyChange("sync.finished")
	}
	return true, finishErr
}

func (e *Engine) finishSync(ctx context.Context, job syncJob, syncErr error) (bool, error) {
	ended := false
	err := transactVoid(ctx, e.db, func(tx *sql.Tx) error {
		now := e.now().UnixMilli()
		if _, err := job.checkedGeneration(ctx, tx); err != nil {
			if !errors.Is(err, ErrSyncStale) {
				return err
			}
			syncErr = err
		}
		var pinned string
		var started, confirmed bool
		err := tx.QueryRowContext(ctx, `SELECT host_target,write_started,readback_confirmed FROM title_operations WHERE op_id=?`,
			job.operationID()).Scan(&pinned, &started, &confirmed)
		if err != nil {
			return err
		}
		if syncErr == nil && pinned != "" && !confirmed {
			syncErr = ErrSyncReadPending
		}
		status, claim, next := "synced", Committed, int64(0)
		switch {
		case !started && errors.Is(syncErr, ErrOrcaJobUnsupported):
			status, claim = "failed", Failed
		case errors.Is(syncErr, ErrChatNativeChanged):
			status, claim = "stale", Invalidated
			if started {
				status, claim = "readback_required", Claimed
			}
		case errors.Is(syncErr, ErrSyncAlreadyPresent):
			status, claim = "unchanged", Invalidated
		case job.chatWriter != "" && started && (errors.Is(syncErr, ErrSyncStale) || errors.Is(syncErr, ErrSyncSkipped)):
			status, claim = "readback_required", Claimed
		case errors.Is(syncErr, ErrSyncStale):
			status, claim = "stale", Invalidated
		case errors.Is(syncErr, ErrSyncSkipped):
			status, claim = "skipped", Invalidated
		case syncErr != nil:
			delays := e.getSyncRetryDelays()
			if job.attempts < len(delays) && now < job.expires {
				status, claim, next = "pending", Claimed, now+delays[job.attempts].Milliseconds()
				if next > job.expires {
					next = job.expires
				}
			} else if started || errors.Is(syncErr, ErrSyncReadPending) {
				status, claim = "readback_required", Claimed
			} else {
				status, claim = "failed", Failed
			}
		}
		message := ""
		if syncErr != nil && status != "unchanged" {
			message = syncErr.Error()
			if job.chatWriter != "" && errors.Is(syncErr, ErrSyncStale) {
				message = "聊天绑定或结算版本已变化"
			} else if job.chatWriter != "" && status == "readback_required" && !errors.Is(syncErr, ErrChatNativeChanged) {
				message = "未能核实 Orca 写入结果"
			}
		}
		res, err := tx.ExecContext(ctx, "UPDATE events SET sync_status=?,sync_error=?,updated=? WHERE id=? AND sync_status='writing'",
			status, message, now, job.id)
		if err != nil {
			return err
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			status, claim, next = "stale", Invalidated, 0
		}
		ended = status != "pending"
		verifiedEqual := false
		if status == "unchanged" && pinned != "" && !started {
			verifiedEqual, err = registryRecoveredEvent(ctx, tx, job.id)
			if err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE title_operations SET claim_state=?,next_attempt_at=?,attempts=attempts+1,
			error_code=?,updated_at=?,readback_confirmed=?,ownership_epoch=ownership_epoch+?
			WHERE op_id=? AND claim_state='claimed'`, claim, next, message, now, status == "synced" || verifiedEqual, status == "synced", job.operationID()); err != nil {
			return err
		}
		if status == "synced" {
			if job.chatWriter != "" {
				return finishOrcaChat(ctx, tx, job, now)
			}
			_, err := tx.ExecContext(ctx, "UPDATE sessions SET orca_managed=? WHERE agent=? AND session_id=? AND orca_id=?",
				job.title, job.agent, job.sessionID, job.orcaID)
			return err
		}
		return nil
	})
	return ended, err
}
