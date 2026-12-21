package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
)

type sessionRequest struct {
	Agent       string `json:"agent"`
	SessionID   string `json:"sessionId"`
	Revision    string `json:"revision"`
	SourceScope string `json:"sourceScope,omitempty"`
}

type titleEligibility struct {
	ScopeUnverified    bool    `json:"scopeUnverified,omitempty"`
	Locked             bool    `json:"locked"`
	Epoch              int64   `json:"epoch"`
	Seen               bool    `json:"seen"`
	ObservationVersion *string `json:"observationVersion,omitempty"`
	title              string
	revision           string
}

func (e *Engine) titleEligibility(ctx context.Context, q queryer, p sessionRequest) (titleEligibility, error) {
	if !validKey(p.Agent, p.SessionID) || !validString(p.Revision, 512) {
		return titleEligibility{}, errors.New("会话 ID 无效")
	}
	var state titleEligibility
	err := q.QueryRowContext(ctx, `SELECT protection_reason='manual_locked',protection_epoch,title,revision,
		(recheck_revision='' OR recheck_revision<>?) AND
		EXISTS(SELECT 1 FROM events WHERE agent=s.agent AND session_id=s.session_id AND revision=? AND native_only=0)
		FROM sessions s WHERE agent=? AND session_id=?`, p.Revision, p.Revision, p.Agent, p.SessionID).
		Scan(&state.Locked, &state.Epoch, &state.title, &state.revision, &state.Seen)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return state, err
}

type ProtectionTarget struct {
	Agent, SessionID, OrcaID, NativeHandle, Revision string
	Epoch                                            int64
	Baseline                                         string
	Locked                                           bool
	OrcaBaseline                                     *string
	SourceScope, ObservationVersion                  string
}

// 列表、读取解锁目标以及最终解除保护使用同一绑定条件。两次读取之间仍可能发生换绑。
const unlockDestination = "e.orca_id=s.orca_id AND " + currentRegistryDestination

func (e *Engine) protectionTarget(ctx context.Context, p idRequest) (ProtectionTarget, error) {
	var target ProtectionTarget
	err := e.db.QueryRowContext(ctx, `
		SELECT s.agent,s.session_id,s.orca_id,s.revision,s.protection_epoch,s.title,s.protection_reason='manual_locked',
			coalesce((SELECT native_handle FROM events
				WHERE agent=s.agent AND session_id=s.session_id AND orca_id=s.orca_id AND native_handle<>''
				ORDER BY rowid DESC LIMIT 1),''),
			(SELECT CASE WHEN sync_status IN ('synced','unchanged') THEN title ELSE orca_base END
				FROM events WHERE agent=s.agent AND session_id=s.session_id AND orca_id=s.orca_id
				AND orca_id<>'' AND orca_base IS NOT NULL
				ORDER BY CASE WHEN sync_status='synced' THEN updated ELSE created END DESC,rowid DESC LIMIT 1),
			coalesce(source.scope,''),coalesce(source.version,'')
		FROM sessions s JOIN events e USING(agent,session_id) LEFT JOIN ingress_observations source USING(agent,session_id)
		WHERE e.id=? AND s.manual=1 AND `+unlockDestination, p.ID).
		Scan(&target.Agent, &target.SessionID, &target.OrcaID, &target.Revision, &target.Epoch, &target.Baseline, &target.Locked,
			&target.NativeHandle, &target.OrcaBaseline, &target.SourceScope, &target.ObservationVersion)
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.New("会话保护状态已更新，请刷新记录")
	}
	return target, err
}

type protectionRelease struct {
	ProtectionTarget
	NativeTitle string
	OrcaTitle   *string
}

func (e *Engine) releaseProtection(ctx context.Context, p protectionRelease) (accepted, error) {
	if !validKey(p.Agent, p.SessionID) || !validString(p.NativeTitle, 2048) ||
		(p.OrcaID != "" && p.OrcaTitle == nil) ||
		(p.OrcaTitle != nil && !validString(*p.OrcaTitle, 2048)) {
		return accepted{}, errors.New("现有标题未完整确认，无法解除保护")
	}
	unlock, err := e.chatSends.lock(ctx, chatSendKey{agent: p.Agent, id: p.SessionID})
	if err != nil {
		return accepted{}, err
	}
	e.activeMu.Lock()
	defer e.activeMu.Unlock()
	result, err := transact(ctx, e.db, func(tx *sql.Tx) (accepted, error) {
		source, err := observationState(ctx, tx, p.Agent, p.SessionID)
		if err != nil || source != (eventObservation{Version: p.ObservationVersion, Scope: p.SourceScope}) {
			return accepted{}, err
		}
		var current bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions s JOIN events e USING(agent,session_id)
    LEFT JOIN ingress_observations source USING(agent,session_id)
    WHERE s.agent=? AND s.session_id=? AND s.orca_id=? AND `+unlockDestination+`)`, p.Agent, p.SessionID, p.OrcaID).Scan(&current); err != nil || !current {
			return accepted{}, err
		}
		res, err := tx.ExecContext(ctx, `UPDATE sessions SET title=?,orca_unlocked_base=?,manual=0,
			protection_reason='',protection_epoch=protection_epoch+1,recheck_revision=revision WHERE agent=? AND session_id=?
			AND orca_id=? AND revision=? AND protection_epoch=? AND title=? AND manual=1
			AND (protection_reason='manual_locked')=?`,
			p.NativeTitle, p.OrcaTitle, p.Agent, p.SessionID, p.OrcaID, p.Revision, p.Epoch, p.Baseline, p.Locked)
		if err != nil {
			return accepted{}, err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return accepted{}, err
		}
		now := e.now().UnixMilli()
		if p.Locked {
			if err := recordUnlockObservation(ctx, tx, p.ProtectionTarget, p.Baseline, p.NativeTitle, "", now); err != nil {
				return accepted{}, err
			}
			if p.OrcaBaseline != nil && p.OrcaTitle != nil {
				if err := recordUnlockObservation(ctx, tx, p.ProtectionTarget, *p.OrcaBaseline, *p.OrcaTitle, "orca_observation", now); err != nil {
					return accepted{}, err
				}
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE events SET
			status=CASE WHEN status IN ('queued','running','candidate','claimed','needs_review') THEN 'stale' ELSE status END,
			sync_status=CASE WHEN sync_status IN ('pending','writing','failed','protected','blocked','recheck_required','readback_required')
				THEN CASE WHEN `+pendingChatWrite+` THEN 'readback_required' ELSE 'stale' END ELSE sync_status END,
			payload=NULL,updated=?
			WHERE agent=? AND session_id=? AND (status IN ('queued','running','candidate','claimed','needs_review')
			    OR sync_status IN ('pending','writing','failed','protected','blocked','recheck_required','readback_required'))`,
			now, p.Agent, p.SessionID)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE events SET sync_status='stale' WHERE agent=? AND session_id=? AND status='applied' AND sync_status='unbound'`,
				p.Agent, p.SessionID)
		}
		if err == nil {
			err = advanceObservation(ctx, tx, p.Agent, p.SessionID, "")
		}
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE event_inbox AS ix SET status='skipped_protected',
				error_code='superseded_by_unlock'||CASE WHEN error_code='' THEN '' ELSE ':'||error_code END,updated_at=?
				WHERE agent=? AND session_id=? AND status IN ('received','queued','processing','retryable_failed') AND `+registryInboxScope+`=?`, now, p.Agent, p.SessionID, p.SourceScope)
		}
		return accepted{Accepted: err == nil}, err
	})
	unlock()
	if err == nil && result.Accepted {
		e.cancelSuperseded(p.Agent, p.SessionID)
	}
	return result, err
}

func recordUnlockObservation(ctx context.Context, tx *sql.Tx, target ProtectionTarget, before, after, reason string, now int64) error {
	if before == after {
		return nil
	}
	id := rand.Text()
	_, err := tx.ExecContext(ctx, `INSERT INTO events(id,agent,session_id,revision,native_only,base,
		title,status,orca_id,orca_origin,native_handle,created,updated,finalized,decision_reason)
		VALUES(?,?,?,?,1,?,?,'observed_change',?,'',?,?,?,?,?)`,
		id, target.Agent, target.SessionID, id, before, after, target.OrcaID, target.NativeHandle, now, now, now, reason)
	return err
}
