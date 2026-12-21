package engine

import (
	"context"
	"errors"
	"time"
)

// ErrSyncSkipped is returned by a syncer when its live safety checks disallow the write.
var ErrSyncSkipped = errors.New("Orca 同步已安全跳过")

// ErrSyncStale indicates the current native title differs from the synchronization target.
var ErrSyncStale = errors.New("原生标题已变化")

// 仅当读到了同一 AGY 账户、同一结算回合的不同标题时报告原生变化。
var ErrChatNativeChanged = errors.New("原生标题与写入前不同")

var ErrSyncReadPending = errors.New("sync readback pending")
var ErrSyncAlreadyPresent = errors.New("target title already present")

// SyncTarget identifies the native title that the host must re-read before any Orca write.
type SyncTarget struct {
	Agent, SessionID, NativeHandle, ExpectedTitle string
}

type syncTargetKey struct{}

type syncTargetState struct {
	target SyncTarget
	check  func(context.Context, string, string) error
	intent *syncIntent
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
	AND s.session_id=e.session_id AND s.title=CASE WHEN e.status='orca_candidate' THEN e.base ELSE e.title END
	AND s.orca_id=e.orca_id AND (e.native_only=1 OR s.manual=0))`

// A newer synchronization for the same title supersedes an older failure. Checks
// with no synchronization state leave the earlier failure actionable.
const recordRetryable = `((e.sync_status='failed' AND ` + currentSyncSession + ` AND EXISTS(
	SELECT 1 FROM title_operations o WHERE o.op_id='orca:'||e.id AND o.claim_state='failed' AND o.write_started=0
	AND o.policy_id NOT IN ` + orcaChatPolicies + `)
	AND NOT EXISTS(
	SELECT 1 FROM events later WHERE later.agent=e.agent AND later.session_id=e.session_id
	AND later.orca_id=e.orca_id AND later.title=e.title AND (later.created,later.rowid)>(e.created,e.rowid)
	AND later.sync_status IN ('pending','writing','failed','synced','unchanged','protected','blocked','readback_required','recheck_required'))) OR ` + recordReadbackRetryable + `)`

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
	manual, unnamedBot, manualRetry, recordingReceipt                     bool
	version, scope                                                        string
	attempts                                                              int
	expires                                                               int64
	chatWriter                                                            OrcaChatWriter
	chatBot                                                               bool
	chatGeneration, chatTarget, nativeBefore, hostRevision                string
}

func (job syncJob) check(ctx context.Context, q queryer) error {
	var current bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events e JOIN sessions s USING(agent,session_id)
		LEFT JOIN ingress_observations source USING(agent,session_id)
		WHERE e.id=? AND (e.sync_status='writing' OR (? AND s.manual=0 AND e.sync_status IN ('pending','readback_required')))
		AND e.orca_id=? AND e.orca_base=? AND e.title=? AND e.native_handle=?
		AND s.orca_id=e.orca_id AND s.title=CASE WHEN ? THEN e.base ELSE e.title END
		AND s.manual=? AND s.revision=? AND s.protection_epoch=?
		AND (NOT ? OR (e.status='orca_candidate' AND s.protection_reason=''))
		AND s.protection_reason<>'manual_locked' AND e.archived_revision=''
		AND coalesce(source.version,'')=? AND coalesce(source.scope,'')=? AND `+currentRegistryDestination+`
		AND `+noNewerSync+`)`,
		job.id, job.recordingReceipt, job.orcaID, job.expected, job.title, job.nativeHandle, job.chatWriter != "",
		job.manual, job.revision, job.protectionEpoch, job.chatWriter != "", job.version, job.scope).Scan(&current)
	if err == nil && current && job.chatWriter != "" {
		return job.checkChatGeneration(ctx, q)
	}
	if err == nil && current && job.unnamedBot {
		current, err = validBotReceipt(ctx, q, job.id, job.version, job.scope, job.revision, job.protectionEpoch)
	}
	if err == nil && current && job.manualRetry {
		err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events e JOIN sessions s USING(agent,session_id)
    JOIN ingress_observations src USING(agent,session_id)
    JOIN title_operations op ON op.op_id='event:'||e.id AND op.agent=e.agent AND op.session_id=e.session_id
    WHERE e.id=? AND e.status='applied' AND e.native_only=0 AND e.review_only=0 AND s.manual=0
    AND s.orca_managed='' AND e.orca_origin='auto' AND `+manualKeptHistory+nativeReceipt+`)`, job.id).Scan(&current)
	}
	if err == nil && !current {
		return ErrSyncStale
	}
	return err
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
