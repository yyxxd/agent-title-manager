package engine

import (
	"context"
	"database/sql"
)

const orcaChatPolicies = "('orca_chat_forward','orca_chat_only')"

const pendingChatWrite = `EXISTS(SELECT 1 FROM title_operations op WHERE op.op_id='orca:'||events.id
	AND op.policy_id IN ` + orcaChatPolicies + ` AND op.write_started=1 AND op.readback_confirmed=0)`

func orcaChatGeneration(ctx context.Context, q queryer, agent, native, orca, scope, revision, opID, registrySource string) (string, error) {
	var generation string
	err := q.QueryRowContext(ctx, `SELECT r.session_key||':'||r.generation
		FROM session_registry r JOIN session_registration_bindings b ON b.registry_id=r.id AND b.generation=r.generation
		WHERE r.agent=? AND r.entry IN ('orca','bot') AND r.source_session=? AND b.native_id=? AND b.scope=?
		AND (?='' OR r.source_id=?)
		AND r.revision=? AND r.verified=1 AND r.historical=0 AND b.ended_at IS NULL
        -- 宿主在回复前已将改名标作 user。这条分支仅供同一已发操作核验回执，
        -- 不给首次发送、其他操作或仅有同名回读的会话授予写权限。
        AND (r.state='ready' OR (r.state='protected' AND r.reason='manual_lock' AND r.manual_title<>'' AND EXISTS(
            SELECT 1 FROM title_operations sent WHERE sent.op_id=? AND sent.write_started=1
            AND sent.claim_state='claimed' AND sent.agent=r.agent AND sent.session_id=b.native_id AND sent.source_scope=b.scope
            AND sent.write_token=r.session_key||':'||r.generation AND sent.host_revision=r.revision
            AND sent.policy_id IN `+orcaChatPolicies+` AND sent.after_title=r.manual_title)))
		AND NOT EXISTS(SELECT 1 `+bindingProtection+` AND old.registry_id=r.id)
		AND NOT EXISTS(SELECT 1 FROM title_operations previous
			WHERE previous.agent=r.agent AND previous.op_id<>? AND previous.write_started=1 AND previous.readback_confirmed=0
			AND ((previous.session_id=b.native_id AND previous.source_scope IN ('',b.scope))
				OR (previous.policy_id IN `+orcaChatPolicies+` AND previous.write_token GLOB r.session_key||':*')))
		AND NOT EXISTS(SELECT 1 FROM events unresolved
			WHERE unresolved.agent=r.agent AND unresolved.session_id=b.native_id AND unresolved.orca_id=r.source_session
			AND 'orca:'||unresolved.id<>? AND unresolved.sync_status IN ('recheck_required','readback_required'))
		GROUP BY r.source_session HAVING count(*)=1`, agent, orca, native, scope, registrySource, registrySource, revision, opID, opID, opID).Scan(&generation)
	return generation, err
}

// This reservation is part of the submission transaction and precedes
// model completion, so the native Hook cannot win the title write.
func reserveOrcaChat(ctx context.Context, tx *sql.Tx, p submission, id string, epoch, now int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,
		before_title_digest,after_title,host_target,before_origin,claim_state,created_at,updated_at,source_revision,source_scope,
		protection_epoch,expires_at,write_token,host_revision)
		VALUES(?,?,?,'orca',?,'atm_owned',?,'',?,?,'claimed',?,?,?,?,?,?,?,?)`,
		"orca:"+id, p.Agent, p.SessionID, p.orcaWriter.Writer, DigestTitle(*p.OrcaTitle), p.orcaWriter.TargetIdentity,
		p.OrcaOrigin, now, now, p.Revision, p.orcaWriter.Scope, epoch, now+syncIntentLifetime.Milliseconds(), p.orcaGeneration, p.orcaWriter.HostRevision)
	return err
}

func prepareOrcaChatCandidate(ctx context.Context, tx *sql.Tx, id, title string, now int64) (routed, ready bool, err error) {
	res, err := tx.ExecContext(ctx, `UPDATE title_operations AS op SET after_title=?,updated_at=?,
		source_version=coalesce((SELECT version FROM ingress_observations WHERE agent=op.agent AND session_id=op.session_id), '')
		WHERE op_id=? AND policy_id IN `+orcaChatPolicies+` AND claim_state='claimed' AND write_started=0`, title, now, "orca:"+id)
	if err != nil {
		return false, false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 1 {
		return n == 1, n == 1, err
	}
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM title_operations
		WHERE op_id=? AND policy_id IN `+orcaChatPolicies+`)`, "orca:"+id).Scan(&routed)
	return routed, false, err
}

func (job syncJob) checkChatGeneration(ctx context.Context, q queryer) error {
	if job.hostRevision == "" {
		return ErrSyncStale
	}
	generation, err := orcaChatGeneration(ctx, q, job.agent, job.sessionID, job.orcaID, job.scope, job.hostRevision, job.operationID(), "")
	if err == sql.ErrNoRows || err == nil && generation != job.chatGeneration {
		return ErrSyncStale
	}
	if err == nil && job.origin == "manual" {
		owned, err := managedChatBaseline(ctx, q, job.agent, job.sessionID, job.orcaID, job.scope, generation, job.chatTarget, job.expected, job.nativeBefore, job.chatWriter)
		if err != nil {
			return err
		}
		if !owned || job.chatBot {
			return ErrSyncStale
		}
	}
	return err
}

func finishOrcaChat(ctx context.Context, tx *sql.Tx, job syncJob, now int64) error {
	status := "kept"
	if job.chatWriter == OrcaChatForward {
		status = "applied"
	}
	if _, err := tx.ExecContext(ctx, `UPDATE events SET status=?,finalized=?,renamed_at=?
		WHERE id=? AND status='orca_candidate' AND sync_status='synced'`, status, now, now, job.id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE sessions SET orca_managed=?,title=CASE WHEN ? THEN ? ELSE title END
		WHERE agent=? AND session_id=? AND orca_id=?`, job.title, job.chatWriter == OrcaChatForward, job.title,
		job.agent, job.sessionID, job.orcaID)
	return err
}

type OrcaChatSyncIntent struct {
	Writer                                              OrcaChatWriter
	Bot                                                 bool
	Target, Scope, Revision, HostRevision, NativeBefore string
	Managed                                             bool
}

func OrcaChatSync(ctx context.Context) (OrcaChatSyncIntent, bool) {
	i := getSyncIntent(ctx)
	if i == nil || i.job.chatWriter == "" {
		return OrcaChatSyncIntent{}, false
	}
	return OrcaChatSyncIntent{i.job.chatWriter, i.job.chatBot, i.job.chatTarget, i.job.scope, i.job.revision, i.job.hostRevision, i.job.nativeBefore, i.job.origin == "manual"}, true
}

// InspectOrcaChatEndpoint accepts readback from two distinct title sources.
// Orca-only jobs confirm the untouched native baseline separately.
func InspectOrcaChatEndpoint(ctx context.Context, target, orca, origin, native string, locked bool) (bool, error) {
	return inspectOrcaChatEndpoint(ctx, target, orca, origin, native, locked, false, false)
}

// ConfirmOrcaChatReply records a request-matched applied reply and independent
// readback together. The evidence establishes the outcome without proving which
// actor chose the title if both chose the same name concurrently.
func ConfirmOrcaChatReply(ctx context.Context, target, orca, origin, native string, locked bool) error {
	_, err := inspectOrcaChatEndpoint(ctx, target, orca, origin, native, locked, false, true)
	return err
}

// SendOrcaChatWrite checks and records the send at the frame boundary. The
// transaction ends before writeFrame, which must not wait for the host reply.
func SendOrcaChatWrite(ctx context.Context, target, orca, origin, native string, locked bool, writeFrame func() error) (bool, error) {
	i := getSyncIntent(ctx)
	if i == nil || i.job.chatWriter == "" || writeFrame == nil {
		return false, ErrSyncStale
	}
	keys, err := i.engine.chatTargetKeys(ctx, i.job)
	if err != nil {
		return false, err
	}
	unlock, err := i.engine.chatSends.lock(ctx, keys...)
	if err != nil {
		return false, err
	}
	defer unlock()
	ready, err := inspectOrcaChatEndpoint(ctx, target, orca, origin, native, locked, true, false)
	if err != nil || !ready {
		return false, err
	}
	return true, writeFrame()
}

func inspectOrcaChatEndpoint(ctx context.Context, target, orca, origin, native string, locked, begin, matchedReply bool) (bool, error) {
	i := getSyncIntent(ctx)
	if i == nil || i.job.chatWriter == "" || target != i.job.chatTarget || locked {
		return false, ErrSyncStale
	}
	ready := false
	changed := false
	err := i.withEndpoint(ctx, target, func(tx *sql.Tx, e endpointEvidence) error {
		if !e.started {
			if matchedReply {
				return ErrSyncStale
			}
			if i.job.origin == "manual" && origin == "manual" && orca != i.job.expected {
				// 在发送前看到了新标题，即使恰等于候选，也没有 ATM 写入回执。
				changed = true
				_, err := tx.ExecContext(ctx, `UPDATE sessions SET manual=1,protection_reason='manual_locked',protection_epoch=protection_epoch+1
					WHERE agent=? AND session_id=? AND orca_id=? AND manual=0 AND protection_epoch=?`,
					i.job.agent, i.job.sessionID, i.job.orcaID, i.job.protectionEpoch)
				return err
			}
			if orca == i.job.title {
				if i.job.chatWriter == OrcaChatOnly && native == i.job.nativeBefore || native == i.job.title {
					return ErrSyncAlreadyPresent
				}
				return ErrSyncSkipped
			}
			automaticDrift := i.job.chatWriter == OrcaChatOnly && i.job.origin == "auto" && origin == "auto"
			if origin == i.job.origin && e.origin == origin && (orca == i.job.expected || automaticDrift) && native == i.job.nativeBefore &&
				(i.job.chatWriter == OrcaChatOnly || native != i.job.title) {
				if begin {
					if _, err := tx.ExecContext(ctx, "UPDATE title_operations SET write_started=1 WHERE op_id=?", i.job.operationID()); err != nil {
						return err
					}
				}
				ready = true
				return nil
			}
			return ErrSyncSkipped
		}
		wantedNative := i.job.title
		if i.job.chatWriter == OrcaChatOnly {
			wantedNative = i.job.nativeBefore
		}
		if orca != i.job.title || origin != "manual" || native != wantedNative {
			return ErrSyncReadPending
		}
		if !e.receipt {
			if !matchedReply {
				return ErrSyncReadPending
			}
			return confirmMatchedChatReply(ctx, tx, i.job.operationID())
		}
		_, err := tx.ExecContext(ctx, "UPDATE title_operations SET readback_confirmed=1 WHERE op_id=?", i.job.operationID())
		return err
	})
	if changed && err == nil {
		return false, ErrSyncSkipped
	}
	return ready && err == nil, err
}

func confirmMatchedChatReply(ctx context.Context, tx *sql.Tx, opID string) error {
	res, err := tx.ExecContext(ctx, `UPDATE title_operations SET write_receipt=3,readback_confirmed=1
		WHERE op_id=? AND write_receipt=0`, opID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		return err
	}
	return ErrSyncReadPending
}
