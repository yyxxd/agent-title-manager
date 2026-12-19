package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
)

const nativeWriteProtocol = 1

func (e *Engine) claimWithPermit(ctx context.Context, p scopedClaimRequest) (claimResponse, error) {
	if e.canary != nil && e.canary.orca != nil {
		return claimResponse{Status: "disabled"}, nil
	}
	return e.claimWithWriter(ctx, p)
}

func (e *Engine) claimWithWriter(ctx context.Context, p scopedClaimRequest) (claimResponse, error) {
	if e.canary != nil {
		if status, err := e.prepareCanaryClaim(ctx, p); err != nil || status != "" {
			return claimResponse{Status: status}, err
		}
		if p.WriteToken != "" {
			return transact(ctx, e.db, func(tx *sql.Tx) (claimResponse, error) {
				if allowed, err := e.canary.binding(ctx, tx); err != nil || !allowed || !e.canary.live() ||
					!e.canary.nativeTitleMatches(ctx, p.CurrentTitle) {
					return claimResponse{Status: "disabled"}, err
				}
				result, err := e.authorizeNativeWriteWith(ctx, tx, p)
				if err == nil && result.Status == "authorized" && e.canary.proof != nil {
					proof := e.canary.proof()
					result.Canary = &proof
				}
				return result, err
			})
		}
		return e.claimScoped(ctx, p.claimRequest, p.SourceScope)
	}
	switch p.Agent {
	case "antigravity", "codex", "claude", "pi":
		// 旧 Hook 收到候选后会直接写入，必须在发出候选前确认它支持写入许可。
		if p.NativeWriteProtocol != nativeWriteProtocol {
			return claimResponse{Status: "upgrade_required"}, nil
		}
	}
	if p.WriteToken != "" {
		result, err := e.authorizeNativeWrite(ctx, p)
		if err == nil && result.Status == "authorized" {
			signal(e.receiptWake)
		}
		return result, err
	}
	return e.claimScoped(ctx, p.claimRequest, p.SourceScope)
}

func nativeTarget(agent, session, scope string) string {
	return DigestTitle(agent + "\x00" + session + "\x00" + scope)
}

func (e *Engine) reserveNativeClaim(ctx context.Context, tx *sql.Tx, c candidate) (string, error) {
	var agent, session, revision, version, scope string
	var epoch int64
	err := tx.QueryRowContext(ctx, `SELECT e.agent,e.session_id,s.revision,s.protection_epoch,
		coalesce(src.version,''),coalesce(src.scope,'') FROM events e JOIN sessions s USING(agent,session_id)
		LEFT JOIN ingress_observations src USING(agent,session_id) WHERE e.id=?`, c.ID).
		Scan(&agent, &session, &revision, &epoch, &version, &scope)
	if err != nil {
		return "", err
	}
	policy := "native_candidate"
	surface := "native"
	if e.canary != nil && e.canary.orca != nil {
		policy, surface = "canary_orca_single_writer", "orca"
	} else if agent == "antigravity" {
		policy = "agy_first_turn_takeover_v1"
	}
	now := e.now()
	var token string
	err = tx.QueryRowContext(ctx, `INSERT INTO title_operations(
		op_id,agent,session_id,surface,policy_id,ownership_state,before_title_digest,after_title,
		host_target,claim_state,created_at,updated_at,source_revision,source_version,source_scope,protection_epoch,expires_at,write_token,write_started)
		VALUES(?,?,?,?,?,'atm_owned',?,?,?,'claimed',?,?,?,?,?,?,?,?,?)
		ON CONFLICT(op_id) DO UPDATE SET
			write_token=CASE WHEN title_operations.source_version=excluded.source_version
				AND title_operations.source_revision=excluded.source_revision
				THEN title_operations.write_token ELSE excluded.write_token END,
			source_version=excluded.source_version,source_revision=excluded.source_revision
		WHERE title_operations.claim_state='claimed' AND title_operations.host_target=excluded.host_target
			AND title_operations.before_title_digest=excluded.before_title_digest AND title_operations.after_title=excluded.after_title
			AND title_operations.protection_epoch=excluded.protection_epoch AND title_operations.expires_at>?
			AND (title_operations.write_started=0 OR title_operations.source_scope='' OR
				(title_operations.source_revision=excluded.source_revision AND title_operations.source_version=excluded.source_version))
		RETURNING write_token`, "event:"+c.ID, agent, session, surface, policy, DigestTitle(c.BaseTitle), c.Title,
		nativeTarget(agent, session, scope), now.UnixMilli(), now.UnixMilli(), revision, version, scope,
		epoch, now.Add(initialClaimWindow).UnixMilli(), rand.Text(), scope == "",
		now.UnixMilli()).Scan(&token)
	return token, err
}

func (e *Engine) authorizeNativeWrite(ctx context.Context, p scopedClaimRequest) (claimResponse, error) {
	return e.authorizeNativeWriteWith(ctx, e.db, p)
}

type nativeAuthorizer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (e *Engine) authorizeNativeWriteWith(ctx context.Context, q nativeAuthorizer, p scopedClaimRequest) (claimResponse, error) {
	if !validKey(p.Agent, p.SessionID) || p.SourceScope == "" || p.ID == "" || p.WriteToken == "" ||
		!validString(p.CurrentTitle, 2048) || !validString(p.Revision, 512) {
		return claimResponse{Status: "stale"}, nil
	}
	now := e.now().UnixMilli()
	result, err := q.ExecContext(ctx, `UPDATE title_operations AS op
		SET write_started=1,updated_at=?,next_attempt_at=0,attempts=attempts+1
		WHERE op_id=? AND host_target=? AND source_scope=? AND write_token=? AND claim_state='claimed'
		AND write_started=0 AND attempts=0 AND before_title_digest=? AND expires_at>?
		AND NOT EXISTS(SELECT 1 FROM title_operations writer WHERE writer.agent=op.agent AND writer.session_id=op.session_id
			AND writer.source_scope=op.source_scope AND writer.policy_id IN `+orcaChatPolicies+`
			AND ((writer.write_started=1 AND writer.readback_confirmed=0) OR (writer.claim_state='claimed' AND EXISTS(
				SELECT 1 FROM events task WHERE writer.op_id='orca:'||task.id
				AND task.status IN ('queued','running','orca_candidate')
				AND task.sync_status IN ('','pending','writing','readback_required')))))
		AND EXISTS(SELECT 1 FROM events e JOIN sessions s USING(agent,session_id)
			JOIN ingress_observations source USING(agent,session_id)
			WHERE e.id=? AND e.agent=? AND e.session_id=? AND e.status='claimed' AND e.title=op.after_title
			AND s.manual=0 AND s.title=? AND s.revision=? AND s.revision=op.source_revision
			AND s.protection_epoch=op.protection_epoch AND source.scope=op.source_scope AND source.version=op.source_version
			AND `+currentRegistryDestination+`)`,
		now, "event:"+p.ID, nativeTarget(p.Agent, p.SessionID, p.SourceScope), p.SourceScope, p.WriteToken,
		DigestTitle(p.CurrentTitle), now, p.ID, p.Agent, p.SessionID, p.CurrentTitle, p.Revision)
	if err != nil {
		return claimResponse{}, err
	}
	count, err := result.RowsAffected()
	if count == 1 && err == nil {
		return claimResponse{Status: "authorized"}, nil
	}
	return claimResponse{Status: "stale"}, err
}

func verifyNativeReceipt(ctx context.Context, tx *sql.Tx, p ackRequest, source eventObservation, s session, base, token string, now int64) (bool, error) {
	var matches bool
	err := tx.QueryRowContext(ctx, `SELECT claim_state='claimed' AND host_target=?
		AND ((source_revision=? AND source_version=?) OR ?)
		AND source_scope=? AND protection_epoch=? AND before_title_digest=? AND after_title=?
		AND expires_at>? AND write_started=1 AND (source_scope='' OR write_token=?)
		FROM title_operations WHERE op_id=?`, nativeTarget(p.Agent, p.SessionID, source.Scope), s.revision,
		source.Version, source.Scope == "" && s.title == p.ObservedTitle, source.Scope, s.protectionEpoch,
		DigestTitle(base), p.ObservedTitle, now, token, "event:"+p.ID).Scan(&matches)
	// An unscoped pre-intent client keeps the existing trusted host path.
	if errors.Is(err, sql.ErrNoRows) {
		return source.Scope == "", nil
	}
	return matches, err
}
