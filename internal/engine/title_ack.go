package engine

import (
	"context"
	"database/sql"
	"errors"
)

func (e *Engine) ackScoped(ctx context.Context, p ackRequest, scope string, tokens ...string) (accepted, error) {
	if e.canary != nil && e.canary.orca != nil {
		return accepted{}, ErrCanaryWriteBlocked
	}
	return e.ackWriter(ctx, p, scope, tokens...)
}

func (e *Engine) ackWriter(ctx context.Context, p ackRequest, scope string, tokens ...string) (accepted, error) {
	if c := e.canary; c != nil && (p.ID != c.eventID || p.Agent != c.target.Agent || p.SessionID != c.target.NativeID || scope != c.target.NativeScope) {
		return accepted{}, ErrCanaryWriteBlocked
	}
	if !validKey(p.Agent, p.SessionID) || p.ID == "" || !validString(p.ID, 128) || !validString(p.ObservedTitle, 2048) {
		return accepted{}, errors.New("回执无效")
	}
	unlock, err := e.chatSends.lock(ctx, chatSendKey{agent: p.Agent, id: p.SessionID})
	if err != nil {
		return accepted{}, err
	}
	result, err := transact(ctx, e.db, func(tx *sql.Tx) (accepted, error) {
		if c := e.canary; c != nil {
			if allowed, err := c.binding(ctx, tx); err != nil || !allowed {
				return accepted{}, err
			}
		}
		token := ""
		if len(tokens) != 0 {
			token = tokens[0]
		}
		source, err := observationState(ctx, tx, p.Agent, p.SessionID)
		if err != nil || source.Scope != "" && source.Scope != scope {
			return accepted{}, err
		}
		now := e.now()
		if e.canary == nil {
			if err := expireInitialClaims(ctx, tx, now.Add(-initialClaimWindow).UnixMilli(), now.UnixMilli()); err != nil {
				return accepted{}, err
			}
		}
		var status, base, title, revision, orcaID, origin string
		var orcaBase *string
		err = tx.QueryRowContext(ctx, `SELECT status,base,title,revision,orca_id,orca_base,orca_origin
			FROM events WHERE id=? AND agent=? AND session_id=?`, p.ID, p.Agent, p.SessionID).
			Scan(&status, &base, &title, &revision, &orcaID, &orcaBase, &origin)
		if errors.Is(err, sql.ErrNoRows) {
			return accepted{}, nil
		}
		if err != nil {
			return accepted{}, err
		}
		if p.ObservedTitle != title {
			return accepted{}, nil
		}
		if c := e.canary; c != nil {
			desired := title
			if c.orca != nil && c.orca.TerminalLabel {
				desired = base
			}
			if !c.nativeTitleMatches(ctx, desired) {
				return accepted{}, nil
			}
		}
		if status == "applied" {
			var existing string
			if err := tx.QueryRowContext(ctx, `SELECT sync_status FROM events WHERE id=?`, p.ID).Scan(&existing); err != nil {
				return accepted{}, err
			}
			return accepted{Accepted: true, SyncStatus: existing}, nil
		}
		if status != "claimed" {
			return accepted{}, nil
		}
		s, err := loadSession(ctx, tx, p.Agent, p.SessionID)
		if err != nil {
			return accepted{}, err
		}
		if s.manual || (s.title != title && (s.title != base || s.revision != revision && base != "")) {
			return accepted{}, nil
		}
		if ok, err := verifyNativeReceipt(ctx, tx, p, source, s, base, token, now.UnixMilli()); err != nil || !ok {
			return accepted{}, err
		}
		if tracked, err := registryRecoveredEvent(ctx, tx, p.ID); err != nil {
			return accepted{}, err
		} else if tracked {
			var stillBound bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events e JOIN sessions s USING(agent,session_id)
				LEFT JOIN ingress_observations source USING(agent,session_id) WHERE e.id=? AND `+currentRegistryDestination+`)`,
				p.ID).Scan(&stillBound)
			if err != nil || !stillBound {
				return accepted{}, err
			}
		}
		syncStatus := syncPolicy(orcaID, orcaBase, origin, s.orcaManaged, title)
		if syncStatus == "unchanged" {
			if tracked, err := registryRecoveredEvent(ctx, tx, p.ID); err != nil {
				return accepted{}, err
			} else if tracked {
				// Confirm the equal Orca title through an independent host read.
				syncStatus = "pending"
			}
		}
		if s.orcaUnlockedBase != nil && orcaBase != nil && *orcaBase != title {
			syncStatus = "blocked"
		}
		if e.canary != nil && e.canary.orca != nil {
			syncStatus = "synced"
		}
		return accepted{Accepted: true, SyncStatus: syncStatus, EventRevision: revision, SessionRevision: s.revision},
			e.applyAck(ctx, tx, p, title, syncStatus)
	})
	unlock()
	if err == nil && result.Accepted {
		signal(e.syncWake)
		signal(e.modelWake)
	}
	return result, err
}

func (e *Engine) applyAck(ctx context.Context, tx *sql.Tx, p ackRequest, title, syncStatus string) error {
	now := e.now().UnixMilli()
	if _, err := tx.ExecContext(ctx, `UPDATE events SET status='applied',sync_status=?,updated=?,finalized=?,renamed_at=? WHERE id=?`,
		syncStatus, now, now, now, p.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE title_operations SET after_title=?,claim_state='committed',readback_confirmed=1,ownership_state=?,ownership_epoch=ownership_epoch+1,updated_at=? WHERE op_id=?`, title, OwnershipATM, now, "event:"+p.ID); err != nil {
		return err
	}
	if e.canary != nil && e.canary.orca != nil && e.canary.orca.TerminalLabel {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET title=? WHERE agent=? AND session_id=?`,
		title, p.Agent, p.SessionID); err != nil {
		return err
	}
	if err := advanceObservation(ctx, tx, p.Agent, p.SessionID, ""); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE events SET status='stale',payload=NULL,updated=?
		WHERE agent=? AND session_id=? AND id<>? AND base<>? AND status IN ('queued','candidate','claimed','needs_review')`,
		now, p.Agent, p.SessionID, p.ID, title)
	return err
}
