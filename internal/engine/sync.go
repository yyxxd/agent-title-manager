package engine

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrSyncSkipped is returned by a syncer when its live safety checks disallow the write.
var ErrSyncSkipped = errors.New("Orca 同步已安全跳过")

// ErrSyncStale indicates the current native title differs from the synchronization target.
var ErrSyncStale = errors.New("原生标题已变化")

// SyncTarget identifies the native title that the host must re-read before any Orca write.
type SyncTarget struct {
	Agent, SessionID, NativeHandle, ExpectedTitle string
}

type syncTargetKey struct{}

type syncTargetState struct {
	target SyncTarget
	check  func(context.Context, string, string) error
}

// SyncTargetFromContext returns the native observation required by the host syncer.
func SyncTargetFromContext(ctx context.Context) (SyncTarget, bool) {
	state, ok := ctx.Value(syncTargetKey{}).(syncTargetState)
	return state.target, ok
}

func CheckSyncTarget(ctx context.Context, liveTitle, liveOrigin string) error {
	if state, ok := ctx.Value(syncTargetKey{}).(syncTargetState); ok {
		return state.check(ctx, liveTitle, liveOrigin)
	}
	return ctx.Err()
}

type idRequest struct {
	ID string `json:"id"`
}

const currentSyncSession = `EXISTS(SELECT 1 FROM sessions s WHERE s.agent=e.agent
	AND s.session_id=e.session_id AND s.title=e.title AND s.orca_id=e.orca_id AND (e.native_only=1 OR s.manual=0))`

// A newer synchronization for the same title supersedes an older failure. Checks
// with no synchronization state leave the earlier failure actionable.
const recordRetryable = `(e.sync_status='failed' AND ` + currentSyncSession + ` AND NOT EXISTS(
	SELECT 1 FROM events later WHERE later.agent=e.agent AND later.session_id=e.session_id
	AND later.orca_id=e.orca_id AND later.title=e.title AND (later.created,later.rowid)>(e.created,e.rowid)
	AND later.sync_status IN ('pending','writing','failed','synced','unchanged','protected','blocked')))`

// An applied record without a binding stays eligible until a newer sync or
// applied event supersedes it; the session must still carry the same title.
const recordRebindable = `(e.status='applied' AND e.sync_status='unbound' AND e.review_only=0 AND e.title<>''
	AND EXISTS(SELECT 1 FROM sessions current_session WHERE current_session.agent=e.agent
		AND current_session.session_id=e.session_id AND current_session.manual=0 AND current_session.title=e.title)
	AND NOT EXISTS(SELECT 1 FROM events later WHERE later.agent=e.agent AND later.session_id=e.session_id
		AND (later.created,later.rowid)>(e.created,e.rowid)
		AND (later.sync_status IN ('pending','writing','failed','synced','unchanged','protected','blocked')
			OR later.status='applied')))`

const syncCallTimeout = 20 * time.Second

func syncPolicy(id string, expected *string, origin, managed, title string) string {
	switch {
	case id == "" || expected == nil:
		return "unbound"
	case *expected == title:
		return "unchanged"
	case managed != "" && *expected == managed:
		return "pending"
	case origin == "manual":
		return "protected"
	case origin == "auto" || *expected == "":
		return "pending"
	default:
		return "protected"
	}
}

type syncJob struct {
	id, agent, sessionID, orcaID, expected, title, nativeHandle, revision string
	origin, managed                                                       string
	protectionEpoch                                                       int64
	manual                                                                bool
}

func (job syncJob) check(ctx context.Context, q queryer) error {
	var current bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events e JOIN sessions s USING(agent,session_id)
		WHERE e.id=? AND e.sync_status='writing' AND e.orca_id=? AND e.orca_base=? AND e.title=? AND e.native_handle=?
		AND s.orca_id=e.orca_id AND s.title=e.title AND s.manual=? AND s.revision=? AND s.protection_epoch=?)`,
		job.id, job.orcaID, job.expected, job.title, job.nativeHandle, job.manual, job.revision, job.protectionEpoch).Scan(&current)
	if err == nil && !current {
		return ErrSyncStale
	}
	return err
}

func (e *Engine) nextSync() (*syncJob, error) {
	ctx := e.ctx
	return transact(ctx, e.db, func(tx *sql.Tx) (*syncJob, error) {
		now := e.now().UnixMilli()
		_, err := tx.ExecContext(ctx, `UPDATE events SET sync_status='stale',updated=?
			WHERE sync_status='pending' AND NOT EXISTS(SELECT 1 FROM sessions s WHERE s.agent=events.agent
			AND s.session_id=events.session_id AND s.title=events.title AND s.orca_id=events.orca_id
			AND (events.native_only=1 OR s.manual=0))`, now)
		if err != nil {
			return nil, err
		}
		var job syncJob
		err = tx.QueryRowContext(ctx, `SELECT e.id,e.agent,e.session_id,e.orca_id,e.orca_base,e.title,e.native_handle,
			s.revision,s.protection_epoch,s.manual,e.orca_origin,s.orca_managed FROM events e JOIN sessions s USING(agent,session_id)
			WHERE e.sync_status='pending' ORDER BY e.updated LIMIT 1`).
			Scan(&job.id, &job.agent, &job.sessionID, &job.orcaID, &job.expected, &job.title, &job.nativeHandle,
				&job.revision, &job.protectionEpoch, &job.manual, &job.origin, &job.managed)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, "UPDATE events SET sync_status='writing',sync_error='',updated=? WHERE id=?", now, job.id)
		return &job, err
	})
}

func (e *Engine) processSync() (bool, error) {
	job, err := e.nextSync()
	if err != nil || job == nil {
		return false, err
	}
	runSync := func(parent context.Context) error {
		ctx, cancel := context.WithTimeout(parent, syncCallTimeout)
		defer cancel()
		if err := job.check(ctx, e.db); err != nil {
			return err
		}
		state := syncTargetState{
			target: SyncTarget{job.agent, job.sessionID, job.nativeHandle, job.title},
			check: func(ctx context.Context, liveTitle, liveOrigin string) error {
				// Orca 会把 ATM 写入的标题标为 manual。已匹配目标时只确认读回。
				if liveTitle != job.title && job.origin == "auto" && liveOrigin == "manual" &&
					(job.managed == "" || job.managed != job.expected) {
					return ErrSyncSkipped
				}
				return job.check(ctx, e.db)
			},
		}
		ctx = context.WithValue(ctx, syncTargetKey{}, state)
		return e.syncer(ctx, job.orcaID, job.expected, job.title)
	}
	syncErr := runSync(e.ctx)
	if syncErr != nil && !errors.Is(syncErr, ErrSyncStale) && !errors.Is(syncErr, ErrSyncSkipped) {
		for _, delay := range e.getSyncRetryDelays() {
			select {
			case <-e.ctx.Done():
				return true, nil
			case <-time.After(delay):
			}
			syncErr = runSync(e.ctx)
			if syncErr == nil || errors.Is(syncErr, ErrSyncStale) || errors.Is(syncErr, ErrSyncSkipped) {
				break
			}
		}
	}
	// An interrupted write can be read back and retried without invoking a model.
	if e.ctx.Err() != nil {
		return true, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = transact(ctx, e.db, func(tx *sql.Tx) (bool, error) {
		if syncErr == nil {
			if liveErr := job.check(ctx, tx); liveErr != nil {
				if !errors.Is(liveErr, ErrSyncStale) {
					return false, liveErr
				}
				syncErr = liveErr
			}
		}
		status := "synced"
		if errors.Is(syncErr, ErrSyncStale) {
			status = "stale"
		} else if errors.Is(syncErr, ErrSyncSkipped) {
			status = "skipped"
		} else if syncErr != nil {
			status = "failed"
		}
		syncMessage := ""
		if syncErr != nil {
			syncMessage = syncErr.Error()
		}
		res, err := tx.ExecContext(ctx, "UPDATE events SET sync_status=?,sync_error=?,updated=? WHERE id=? AND sync_status='writing'",
			status, syncMessage, e.now().UnixMilli(), job.id)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return false, err
		}
		if syncErr == nil {
			_, err := tx.ExecContext(ctx, `UPDATE sessions SET orca_managed=? WHERE agent=? AND session_id=? AND orca_id=?`,
				job.title, job.agent, job.sessionID, job.orcaID)
			if err != nil {
				return true, err
			}
			_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,after_title,claim_state,readback_confirmed,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, "orca:"+job.id, job.agent, job.sessionID, "orca", "orca_sync", OwnershipATM, job.title, Committed, 1, e.now().UnixMilli(), e.now().UnixMilli())
			return true, err
		}
		return true, nil
	})
	if err == nil {
		e.notifyChange("sync.finished")
	}
	return true, err
}

func (e *Engine) resync(ctx context.Context, p idRequest, adopt bool) (accepted, error) {
	if e.syncer == nil {
		return accepted{}, errors.New("Orca 同步服务未连接")
	}
	if p.ID == "" || !validString(p.ID, 128) {
		return accepted{}, errors.New("记录 ID 无效")
	}
	eligible := recordRetryable
	if adopt {
		eligible = recordAdoptable
	}
	result, err := e.db.ExecContext(ctx, `UPDATE events AS e SET sync_status='pending', sync_error='', updated=?
		WHERE id=? AND `+eligible, e.now().UnixMilli(), p.ID)
	if err != nil {
		return accepted{}, err
	}
	n, err := result.RowsAffected()
	if n > 0 {
		signal(e.syncWake)
	}
	return accepted{Accepted: n > 0}, err
}
