package engine

import (
	"context"
	"database/sql"
	"errors"
)

// 仅公开稳定错误码，不把命令行、安装路径或宿主返回内容写入记录。
var (
	ErrOrcaCLIStart       = errors.New("orca_cli_start_failed")
	ErrOrcaJobQuota       = errors.New("orca_job_quota")
	ErrOrcaJobDenied      = errors.New("orca_job_access_denied")
	ErrOrcaJobSetup       = errors.New("orca_job_setup_failed")
	ErrOrcaJobUnsupported = errors.New("orca_job_unsupported")
)

func knownLaunchFailure(code string) bool {
	switch code {
	case ErrOrcaCLIStart.Error(), ErrOrcaJobQuota.Error(), ErrOrcaJobDenied.Error(), ErrOrcaJobSetup.Error(), ErrOrcaJobUnsupported.Error():
		return true
	}
	return false
}

// 只为同账户同轮次的托管操作返回无候选状态。任何未命中仍走原有身份核验。
func (e *Engine) orcaClaimStatus(ctx context.Context, p sessionRequest) (string, error) {
	if !RequiresOrcaWriterProof(p.Agent) || !validKey(p.Agent, p.SessionID) || p.Revision == "" || p.SourceScope == "" {
		return "", nil
	}
	var status string
	err := e.reader().QueryRowContext(ctx, `SELECT CASE
 WHEN s.manual THEN 'locked'
 WHEN o.readback_confirmed AND o.claim_state='committed' AND ev.sync_status='synced' THEN ev.status
 WHEN o.write_started THEN 'readback_pending'
 WHEN o.claim_state='claimed' AND ev.status IN ('queued','running','orca_candidate') THEN 'pending'
 ELSE 'needs_review' END
 FROM events ev JOIN title_operations o ON o.op_id='orca:'||ev.id JOIN sessions s USING(agent,session_id)
 WHERE ev.agent=? AND ev.session_id=? AND ev.revision=? AND s.revision=ev.revision
 AND ev.archived_revision='' AND o.agent=ev.agent AND o.session_id=ev.session_id
 AND EXISTS (SELECT 1 FROM session_registry r JOIN session_registration_bindings b
 ON b.registry_id=r.id AND b.generation=r.generation AND b.ended_at IS NULL
 WHERE r.agent=ev.agent AND r.source_session=ev.orca_id AND r.verified=1 AND r.historical=0
 AND b.native_id=ev.session_id AND b.scope=o.source_scope AND o.write_token=r.session_key||':'||r.generation)
 AND o.source_revision=ev.revision AND o.source_scope=? AND o.policy_id IN `+orcaChatPolicies,
		p.Agent, p.SessionID, p.Revision, p.SourceScope).Scan(&status)
	if err != sql.ErrNoRows {
		return status, err
	}
	err = e.reader().QueryRowContext(ctx, `SELECT 'needs_review' FROM event_inbox
 WHERE agent=? AND session_id=? AND id>(SELECT last_inbox_id FROM ingress_cutover WHERE id=1)
 AND id=(SELECT max(id) FROM event_inbox ix WHERE agent=? AND session_id=? AND `+registryInboxScope+`=?)
 AND status='skipped_protected' AND error_code='conditional_write_unavailable'
 AND CASE WHEN json_valid(payload_json) THEN json_extract(payload_json,'$.revision')=? AND json_extract(payload_json,'$.observation.scope')=? END LIMIT 1`,
		p.Agent, p.SessionID, p.Agent, p.SessionID, p.SourceScope, p.Revision, p.SourceScope).Scan(&status)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return status, err
}
