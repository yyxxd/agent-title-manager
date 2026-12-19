package engine

const representedRegistryKey = `'legacy-'||atm_digest(hex(agent)||':'||hex(naming_id))`
const registryInboxScope = `CASE WHEN json_valid(ix.payload_json) THEN coalesce(
	nullif(json_extract(ix.payload_json,'$.observation.scope'),''),json_extract(ix.payload_json,'$.sourceScope'),'') ELSE '' END`

// chat_event 已核对当前账户、绑定代次和宿主轮次。只有未发帧的本轮命名失败可优先于重复补采。
const failedChatNaming = `r.entry='orca' AND r.discovered_state='ready' AND r.manual_title='' AND pending.op_id IS NULL
	AND e.id=chat_event.id AND e.status='failed' AND e.failure_code<>'' AND e.sync_status=''
	AND e.revision=s.revision AND e.orca_id=s.orca_id AND e.base=s.title AND s.manual=0 AND s.protection_reason=''
	AND chat_history.protection_epoch=s.protection_epoch AND chat_history.claim_state='invalidated'
	AND chat_history.write_started=0 AND chat_history.write_receipt=0 AND chat_history.readback_confirmed=0`

// Pi 的写入范围是单个文件。仅当两代文件均已在同一账户目录中核验时，才展示跨文件的历史。
const bindingHistory = `JOIN session_registration_bindings active
 ON active.registry_id=b.registry_id AND active.generation=r.generation AND active.ended_at IS NULL
 AND (b.scope=active.scope OR (r.agent='pi' AND active.pi_account<>'' AND active.pi_account=b.pi_account))`

// scoped 和 pairs 固定为单次计算，避免 SQLite 在相关子查询中为每一行重新构造配对。
// 只折叠当前有效的一对一绑定。跨账户、多个宿主、失效绑定和独立故障保留各自的记录。
const awaitingWriter = `incoming.status='skipped_protected' AND incoming.error_code='conditional_write_unavailable'
    AND incoming.next_retry_at IS NOT NULL AND r.discovered_state='ready' AND r.manual_title=''
    AND coalesce(s.manual,0)=0 AND pending.op_id IS NULL AND e.id IS NULL`

const registryRecordRows = `
WITH scoped AS MATERIALIZED (
	SELECT r.id,r.agent,r.source_session,r.session_key,r.source_id,r.entry,r.first_seen,r.last_seen,r.historical,
		r.generation,r.verified,r.revision,r.state,r.reason,r.manual_title,
		coalesce(b.native_id,CASE WHEN r.entry='native' AND r.generation=0 THEN r.source_session END,'') AS scoped_id,
		coalesce(b.scope,CASE WHEN r.entry='native' AND r.generation=0 THEN src.scope END,'') AS scoped_account,
		CASE WHEN r.generation>1 THEN coalesce(b.started_at,0) ELSE 0 END AS bound_after
	FROM session_registry r LEFT JOIN session_sources src ON src.source_id=r.source_id
	LEFT JOIN session_registration_bindings b ON b.registry_id=r.id AND b.generation=r.generation AND b.ended_at IS NULL
), pairs AS MATERIALIZED (
	SELECT n.id AS native_row,h.id AS host_row,n.source_id AS alias_source,n.session_key AS alias_key,n.revision AS alias_revision,
		n.first_seen,n.last_seen,n.historical
	FROM scoped n JOIN scoped h ON h.agent=n.agent AND h.scoped_id=n.scoped_id AND h.scoped_account=n.scoped_account
	WHERE n.entry='native' AND h.entry IN ('orca','bot') AND n.verified AND h.verified
		AND n.generation=1 AND h.generation>0 AND n.scoped_id<>'' AND n.scoped_account<>''
		AND n.state IN ('ready','discovered','awaiting_content') AND h.state NOT IN ('identity_unverified','format_error')
		AND NOT EXISTS(SELECT 1 FROM scoped alt WHERE alt.agent=n.agent AND alt.scoped_id=n.scoped_id
			AND alt.scoped_account=n.scoped_account AND alt.id NOT IN (n.id,h.id))
		AND NOT EXISTS(SELECT 1 FROM session_recovery_attempts a WHERE a.source_id=n.source_id AND a.session_id=n.source_session
			AND a.phase IN ('format_error','delivery_failed','naming_failed','orca_failed','binding_changed')
			-- 两个入口可能认领同一条投递。只在当前绑定、两端版本和失败收件均吻合时，
			-- 由宿主行同时展示失败和手锁，独立故障仍然分列。
			AND NOT EXISTS(SELECT 1 FROM session_recovery_attempts host
				JOIN event_inbox ix ON ix.idempotency_key=host.inbox_key
				WHERE a.phase='delivery_failed' AND host.phase=a.phase AND a.inbox_key<>'' AND host.inbox_key=a.inbox_key
				AND host.source_id=h.source_id AND host.session_id=h.source_session
				AND a.revision=n.revision AND host.revision=h.revision
				AND a.generation=n.generation AND host.generation=h.generation AND h.generation=n.generation
				AND a.native_id=n.scoped_id AND host.native_id=h.scoped_id
				AND a.native_scope=n.scoped_account AND host.native_scope=h.scoped_account
				AND ix.status='terminal_failed' AND ix.agent=n.agent AND ix.session_id=n.scoped_id
				AND ` + registryInboxScope + `=n.scoped_account))
		AND NOT EXISTS(SELECT 1 FROM sessions s JOIN ingress_observations o USING(agent,session_id)
			WHERE s.agent=n.agent AND s.session_id=n.scoped_id AND o.scope=n.scoped_account
			AND s.orca_id<>'' AND replace(s.orca_id,'orca_session_id:','')<>h.source_session)
), candidates AS (
	-- 收件箱只能表明本账户收过一条通知，只有 ingress_observations 才能关联命名历史。
	SELECT r.*,coalesce(o.session_id,'') AS naming_id
	FROM scoped r LEFT JOIN ingress_observations o ON o.agent=r.agent AND o.session_id=r.scoped_id AND o.scope=r.scoped_account
	WHERE NOT EXISTS(SELECT 1 FROM pairs p WHERE p.native_row=r.id)
), linked AS (
	SELECT *,row_number() OVER (PARTITION BY agent,naming_id,scoped_account ORDER BY entry<>'native',id) AS link_rank FROM candidates
), intake AS (
	SELECT agent,session_id,min(created_at) AS first_seen,max(updated_at) AS last_seen,max(id) AS latest
	FROM event_inbox GROUP BY agent,session_id
), legacy AS (
	SELECT s.agent,s.session_id,s.session_kind FROM sessions s
	UNION ALL SELECT i.agent,i.session_id,'' FROM intake i
	WHERE NOT EXISTS(SELECT 1 FROM sessions s WHERE s.agent=i.agent AND s.session_id=i.session_id)
), represented AS (
	SELECT id,agent,naming_id FROM linked WHERE naming_id<>''
	UNION SELECT l.id,l.agent,l.scoped_id FROM linked l JOIN event_inbox ix
		ON ix.agent=l.agent AND ix.session_id=l.scoped_id AND ix.created_at>=l.bound_after AND ` + registryInboxScope + `=l.scoped_account
	WHERE NOT EXISTS(SELECT 1 FROM sessions s WHERE s.agent=l.agent AND s.session_id=l.scoped_id)
	UNION SELECT r.id,r.agent,o.session_id FROM session_registration_bindings b
	JOIN scoped r ON r.id=b.registry_id
  ` + bindingHistory + `
	JOIN ingress_observations o ON o.agent=r.agent AND o.session_id=b.native_id AND o.scope=b.scope
	WHERE b.ended_at IS NOT NULL
), records AS (
	SELECT id,session_key,source_id,agent,entry,
		min(l.first_seen,coalesce(p.first_seen,l.first_seen)) AS first_seen,
		max(l.last_seen,coalesce(p.last_seen,l.last_seen)) AS last_seen,
		(l.historical AND coalesce(p.historical,1)) AS historical,generation,verified,revision,state AS discovered_state,reason AS discovered_reason,
		CASE WHEN link_rank=1 THEN naming_id ELSE '' END AS naming_id,scoped_id,scoped_account,bound_after,
		p.alias_source,p.alias_key,p.alias_revision,source_session,manual_title
	FROM linked l LEFT JOIN pairs p ON p.host_row=l.id
	UNION ALL
	SELECT 0,'legacy-'||atm_digest(hex(l.agent)||':'||hex(l.session_id)),'',l.agent,
		CASE l.session_kind WHEN 'bot' THEN 'bot' WHEN 'project' THEN 'orca'
			ELSE CASE WHEN length(s.orca_id)>0 THEN 'orca' ELSE 'native' END END,
		coalesce(i.first_seen,(SELECT min(created) FROM events WHERE agent=l.agent AND session_id=l.session_id),0),
		coalesce(i.last_seen,(SELECT max(updated) FROM events WHERE agent=l.agent AND session_id=l.session_id),0),
		coalesce(i.latest,0)<=(SELECT last_inbox_id FROM session_registry_cutover WHERE id=1),0,0,coalesce(s.revision,''),
		CASE WHEN s.revision<>'' THEN 'ready' ELSE 'discovered' END,
		'legacy_unverified',l.session_id,l.session_id,coalesce(o.scope,''),0,NULL,NULL,NULL,l.session_id,''
	FROM legacy l LEFT JOIN sessions s USING(agent,session_id)
	LEFT JOIN intake i USING(agent,session_id) LEFT JOIN ingress_observations o USING(agent,session_id)
	WHERE NOT EXISTS(SELECT 1 FROM represented a WHERE a.agent=l.agent AND a.naming_id=l.session_id)
), projected AS (
	SELECT r.*,
		CASE WHEN recovery.phase='format_error' THEN 'format_error' WHEN incoming.status='terminal_failed' THEN 'failed'
			WHEN ` + awaitingWriter + ` THEN 'ready'
            WHEN incoming.status='skipped_protected' THEN 'protected'
			WHEN ` + failedChatNaming + ` THEN 'failed' ELSE r.discovered_state END AS state,
		CASE WHEN pending.op_id IS NOT NULL AND r.discovered_reason='manual_lock' THEN ''
			WHEN recovery.phase='format_error' THEN 'format_changed' WHEN incoming.status='terminal_failed' THEN 'ingress_failed'
			WHEN ` + awaitingWriter + ` THEN 'conditional_write_unavailable'
            WHEN incoming.status='skipped_protected' THEN 'ingress_protected' ELSE r.discovered_reason END AS reason,
		CASE WHEN ` + awaitingWriter + ` THEN 'delivery_retry'
            WHEN write.op_id IS NOT NULL AND recovery.phase='delivery_failed' AND EXISTS(
            SELECT 1 FROM event_inbox echo WHERE echo.idempotency_key=recovery.inbox_key
            AND echo.agent=r.agent AND echo.session_id=r.scoped_id AND echo.error_code='external_forward_failed'
            AND CASE WHEN json_valid(echo.payload_json) THEN json_extract(echo.payload_json,'$.revision')=chat_event.revision
                AND json_extract(echo.payload_json,'$.observation.scope')=r.scoped_account END)
            THEN 'completed'
		-- 补采可能早于或晚于另一入口的确认。按同轮观察版本和双端回执判定，不能按收件先后判定。
		WHEN recovery.phase='protected' AND r.entry='orca' AND r.discovered_state='ready' AND r.manual_title=''
			AND recovery.native_id=r.scoped_id AND recovery.native_scope=r.scoped_account AND recovery.token<>''
			AND write.op_id=previous.op_id AND chat_event.id=e.id AND e.revision=s.revision AND e.orca_id=s.orca_id
			AND s.manual=0 AND s.protection_reason='' AND write.protection_epoch=s.protection_epoch
			AND write.after_title=s.orca_managed AND e.title=write.after_title AND pending.op_id IS NULL
			AND s.title=CASE WHEN write.policy_id='orca_chat_only' THEN e.base ELSE write.after_title END
			AND write.source_version<>'' AND write.source_version=source.version AND EXISTS(
				SELECT 1 FROM event_inbox echo WHERE echo.idempotency_key=recovery.inbox_key
				AND echo.agent=r.agent AND echo.session_id=r.scoped_id AND echo.status='skipped_protected'
				AND echo.error_code='conditional_write_unavailable'
				AND CASE WHEN json_valid(echo.payload_json) THEN json_extract(echo.payload_json,'$.revision')=e.revision
					AND json_extract(echo.payload_json,'$.recoveryToken')=recovery.token
					AND json_extract(echo.payload_json,'$.agent')=r.agent AND json_extract(echo.payload_json,'$.sessionId')=r.scoped_id
					AND json_extract(echo.payload_json,'$.hostSessionHint')=e.orca_id
					AND json_extract(echo.payload_json,'$.sourceScope')=r.scoped_account
					AND json_extract(echo.payload_json,'$.observation.scope')=r.scoped_account
					AND (json_extract(echo.payload_json,'$.observation.version')=write.source_version OR (
						-- 同时到达的两个入口都可能读到入箱前版本。须有与当前事件一起接纳的完整同版本输入。
						json_extract(echo.payload_json,'$.observation.version')<>'' AND json_array_length(echo.payload_json,'$.turns')>0
						AND EXISTS(SELECT 1 FROM event_inbox admitted
							WHERE admitted.agent=echo.agent AND admitted.session_id=echo.session_id
							AND admitted.status='applied' AND admitted.error_code='' AND admitted.created_at<=e.created
							AND admitted.updated_at BETWEEN e.created AND write.updated_at
							AND CASE WHEN json_valid(admitted.payload_json) THEN
								coalesce(json_extract(admitted.payload_json,'$.hostSessionHint'),'') IN ('',e.orca_id)
								AND json_remove(admitted.payload_json,'$.hostSessionHint','$.recoveryToken')
									=json_remove(echo.payload_json,'$.hostSessionHint','$.recoveryToken') END)))
					AND json_extract(echo.payload_json,'$.protectionEpoch')=s.protection_epoch
					AND json_extract(echo.payload_json,'$.currentTitle') IN (e.base,s.title)
					AND json_extract(echo.payload_json,'$.titleOrigin')='unknown' END)
			THEN '' ELSE coalesce(recovery.phase,'') END AS recovery_status,
		CASE WHEN s.protection_reason IS NULL THEN '' ELSE s.protection_reason END AS protection,
		coalesce(s.title,'') AS title,CASE WHEN incoming.status IN ('terminal_failed','skipped_protected') THEN incoming.error_code ELSE '' END AS inbox_reason,
		(coalesce(s.manual,0) OR (pending.op_id IS NULL AND r.verified AND (r.discovered_reason='manual_lock' OR r.manual_title<>'')) OR EXISTS(SELECT 1 FROM represented h JOIN sessions hs
			ON hs.agent=h.agent AND hs.session_id=h.naming_id WHERE h.id=r.id AND hs.manual=1)) AS locked,
		coalesce(e.id,'') AS event_id,CASE WHEN e.status='orca_candidate' THEN 'candidate' ELSE coalesce(e.status,'') END AS naming_status,
		coalesce(nullif(s.session_kind,''),CASE WHEN r.entry IN ('orca','bot') THEN r.entry ELSE '' END) AS kind,
		coalesce(nullif(s.orca_id,''),CASE WHEN r.entry IN ('orca','bot') AND r.id<>0
			THEN (SELECT source_session FROM session_registry WHERE id=r.id) END,'') AS orca_id,
		coalesce(nullif(r.naming_id,''),r.source_session,'') AS public_id,
		CASE WHEN e.status='needs_review' THEN e.title ELSE '' END AS suggested_title,
		CASE WHEN pending.op_id IS NOT NULL THEN 'readback_required'
			WHEN chat_event.sync_status='synced' AND write.op_id IS NULL THEN 'readback_required'
			WHEN chat_event.id IS NOT NULL THEN chat_event.sync_status
			WHEN chat_history.op_id IS NOT NULL THEN '' ELSE coalesce(retry.sync_status,e.sync_status,'') END AS orca_status,
		CASE WHEN chat_event.id IS NOT NULL THEN chat_event.sync_error
			WHEN chat_history.op_id IS NOT NULL THEN '' ELSE coalesce(retry.sync_error,e.sync_error,'') END AS sync_error,
		-- 仅解释另一轮被拦截的收件。上次回执不能作为本轮成功或可写的证据。
		CASE WHEN incoming.status='skipped_protected' AND incoming.error_code='conditional_write_unavailable'
			AND r.entry='orca' AND NOT r.historical AND r.discovered_state='ready' AND r.manual_title=''
			AND chat_event.id IS NULL AND pending.op_id IS NULL AND previous.op_id=chat_history.op_id
			AND r.revision<>'' AND previous.host_revision<>'' AND previous.host_revision<>r.revision
			AND s.manual=0 AND s.protection_reason='' AND s.protection_epoch=previous.protection_epoch
			AND s.orca_id=r.source_session AND s.orca_managed=previous.after_title
			AND incoming.created_at>=previous.updated_at AND CASE WHEN json_valid(incoming.payload_json) THEN
				nullif(json_extract(incoming.payload_json,'$.revision'),'')<>previous.source_revision
				AND coalesce(json_extract(incoming.payload_json,'$.orcaSessionId'),'') IN ('',r.source_session) END
			THEN 1 ELSE 0 END AS prior_orca_write,
		coalesce(retry.orca_origin,e.orca_origin,'') AS orca_origin,
		CASE WHEN incoming.status IN ('terminal_failed','skipped_protected') THEN incoming.status ELSE coalesce(e.decision_reason,'') END AS naming_reason,
		coalesce(e.failure_code,'') AS failure_code,e.failure_length,e.failure_limit,
		(previous.op_id IS NOT NULL OR write.op_id IS NOT NULL OR EXISTS(SELECT 1 FROM events e WHERE e.agent=r.agent AND e.session_id=s.session_id AND ` + renameEvidence + `)) AS has_change,
		(pending.op_id IS NOT NULL OR coalesce(e.status IN ('failed','interrupted','needs_review'),0) OR retry.id IS NOT NULL OR
			r.discovered_state IN ('failed','format_error') OR (r.discovered_state='identity_unverified' AND r.generation>0) OR coalesce(recovery.phase='format_error',0) OR
			coalesce(incoming.status='terminal_failed',0) OR
			coalesce(e.sync_status IN ('blocked','readback_required','recheck_required') OR ` + recordAdoptable + `,0)) AS attention,
		CASE WHEN coalesce(write.policy_id,previous.policy_id)='orca_chat_only' THEN 'not_synced'
			WHEN write.policy_id='orca_chat_forward' THEN 'confirmed'
			WHEN op.readback_confirmed=1 THEN 'confirmed' WHEN op.claim_state='claimed' AND op.write_started=1 THEN 'readback_pending'
			WHEN op.claim_state IS NOT NULL THEN op.claim_state
			WHEN e.status='applied' THEN 'legacy_applied' ELSE 'unobserved' END AS native_status,
		CASE WHEN r.verified AND (r.discovered_reason='manual_lock' OR r.manual_title<>'') THEN r.manual_title ELSE coalesce(write.after_title,previous.after_title,'') END AS orca_title
	FROM records r LEFT JOIN ingress_observations source ON source.agent=r.agent AND source.session_id=r.naming_id AND source.scope=r.scoped_account
	LEFT JOIN session_recovery_attempts recovery ON recovery.source_id=r.source_id AND recovery.session_id=
		(SELECT source_session FROM session_registry WHERE id=r.id) AND recovery.generation=r.generation AND recovery.revision=r.revision
	LEFT JOIN sessions s ON s.agent=r.agent AND s.session_id=r.naming_id AND (r.id=0 OR source.session_id IS NOT NULL)
	LEFT JOIN events e ON e.rowid=(SELECT rowid FROM events WHERE agent=r.agent AND session_id=r.naming_id
		AND s.session_id IS NOT NULL ORDER BY (status='kept' AND decision_reason='pending_proposal') ASC,created DESC,rowid DESC LIMIT 1)
	LEFT JOIN title_operations op ON op.op_id='event:'||e.id
	LEFT JOIN title_operations chat_history ON chat_history.op_id='orca:'||e.id AND chat_history.policy_id IN ` + orcaChatPolicies + `
	LEFT JOIN events chat_event ON chat_event.rowid=(SELECT ce.rowid FROM events ce
		JOIN title_operations co ON co.op_id='orca:'||ce.id AND co.policy_id IN ` + orcaChatPolicies + `
		WHERE r.entry IN ('orca','bot') AND r.verified=1 AND r.historical=0 AND r.scoped_account<>''
		AND co.agent=r.agent AND co.session_id=r.scoped_id AND ce.agent=r.agent AND ce.session_id=r.scoped_id AND ce.revision=co.source_revision AND ce.archived_revision=''
		AND (co.host_revision=r.revision OR (co.host_revision='' AND ce.revision=r.revision AND co.claim_state='committed'))
		AND ce.orca_id=(SELECT source_session FROM session_registry WHERE id=r.id)
		AND co.write_token=r.session_key||':'||r.generation AND co.source_scope=r.scoped_account
		ORDER BY ce.created DESC,ce.rowid DESC LIMIT 1)
	-- Orca 也把 ATM 的条件改名标为 user。相同绑定上已发出但未确认的同名操作只能展示待核实，不能据此认领标题或解除保护。
	LEFT JOIN title_operations pending ON pending.rowid=(SELECT w.rowid FROM title_operations w
		JOIN events ev ON w.op_id='orca:'||ev.id AND ev.agent=w.agent AND ev.session_id=w.session_id
		WHERE r.entry IN ('orca','bot') AND r.verified AND r.scoped_account<>'' AND r.manual_title<>''
		AND w.agent=r.agent AND w.session_id=r.scoped_id AND w.source_scope=r.scoped_account
		AND w.write_token=r.session_key||':'||r.generation AND w.after_title=r.manual_title
		AND ev.orca_id=r.source_session AND ev.revision=w.source_revision AND ev.sync_status IN ('writing','pending','readback_required')
		AND w.policy_id IN ` + orcaChatPolicies + ` AND w.write_started=1 AND w.readback_confirmed=0
		AND s.manual=0 AND s.protection_reason='' AND s.orca_id=r.source_session AND s.protection_epoch=w.protection_epoch
		ORDER BY w.updated_at DESC,w.rowid DESC LIMIT 1)
	LEFT JOIN title_operations write ON write.op_id='orca:'||chat_event.id
		AND write.claim_state='committed' AND write.write_started=1 AND write.write_receipt IN (2,3) AND write.readback_confirmed=1
		AND chat_event.sync_status='synced'
	LEFT JOIN title_operations previous ON previous.rowid=(SELECT w.rowid FROM title_operations w
		JOIN events ev ON w.op_id='orca:'||ev.id AND ev.agent=w.agent AND ev.session_id=w.session_id
		WHERE r.entry IN ('orca','bot') AND r.verified AND r.scoped_account<>'' AND w.agent=r.agent AND w.session_id=r.scoped_id
		AND w.source_scope=r.scoped_account AND w.write_token=r.session_key||':'||r.generation
		AND ev.orca_id=r.source_session AND ev.revision=w.source_revision AND ev.sync_status='synced'
		AND w.policy_id IN ` + orcaChatPolicies + ` AND w.claim_state='committed' AND w.ownership_state='atm_owned'
		AND w.write_started=1 AND w.write_receipt IN (2,3) AND w.readback_confirmed=1
		ORDER BY w.updated_at DESC,w.rowid DESC LIMIT 1)
	LEFT JOIN events retry ON retry.rowid=(SELECT e.rowid FROM events e WHERE e.agent=r.agent AND e.session_id=s.session_id
		AND ` + recordRetryable + ` ORDER BY e.created DESC,e.rowid DESC LIMIT 1)
	LEFT JOIN event_inbox incoming ON incoming.id=(SELECT ix.id FROM event_inbox ix
		WHERE ix.agent=r.agent AND ix.session_id=r.scoped_id AND ` + registryInboxScope + `=r.scoped_account
		AND ix.created_at>=r.bound_after
		AND NOT (write.op_id IS NOT NULL AND ((ix.status='skipped_protected' AND ix.error_code='conditional_write_unavailable') OR (ix.status='terminal_failed' AND ix.error_code='external_forward_failed'))
			AND CASE WHEN json_valid(ix.payload_json) THEN coalesce(json_extract(ix.payload_json,'$.revision')=chat_event.revision,0) ELSE 0 END)
		AND NOT coalesce((ix.status='skipped_protected' AND ix.error_code='conditional_write_unavailable'
			AND ` + failedChatNaming + `
			AND CASE WHEN json_valid(ix.payload_json) THEN json_extract(ix.payload_json,'$.revision')=e.revision
				AND json_extract(ix.payload_json,'$.currentTitle')=e.base AND json_extract(ix.payload_json,'$.protectionEpoch')=s.protection_epoch
				AND coalesce(json_extract(ix.payload_json,'$.sourceScope'),'') IN ('',r.scoped_account)
				AND coalesce(json_extract(ix.payload_json,'$.orcaSessionId'),'') IN ('',e.orca_id)
				AND coalesce(json_extract(ix.payload_json,'$.hostSessionHint'),'') IN ('',e.orca_id)
				AND coalesce(json_extract(ix.payload_json,'$.orcaTitle'),e.orca_base)=e.orca_base
				AND coalesce(json_extract(ix.payload_json,'$.titleOrigin'),'')<>'manual'
				AND coalesce(json_extract(ix.payload_json,'$.orcaTitleOrigin'),'')<>'manual' END),0)
		-- 重启补采已决定保留的同一轮，无需重新获取写权限。只忽略完整匹配的重复保护通知。
		AND NOT coalesce((ix.status='skipped_protected' AND ix.error_code='conditional_write_unavailable'
			AND r.entry='orca' AND r.discovered_state='ready' AND r.manual_title='' AND e.id=chat_event.id
			AND e.status='kept' AND e.decision_reason IN ('model_keep','model_keep_goal','model_keep_progress','model_keep_unspecified','same_title')
			AND chat_history.write_started=0 AND chat_history.claim_state='invalidated' AND e.title=previous.after_title
			AND s.manual=0 AND s.protection_reason='' AND s.protection_epoch=previous.protection_epoch AND s.orca_managed=previous.after_title
			AND CASE WHEN json_valid(ix.payload_json) THEN json_extract(ix.payload_json,'$.revision')=e.revision
				AND json_extract(ix.payload_json,'$.orcaSessionId')=e.orca_id AND json_extract(ix.payload_json,'$.orcaTitle')=e.title
				AND json_extract(ix.payload_json,'$.currentTitle')=e.base AND json_extract(ix.payload_json,'$.protectionEpoch')=s.protection_epoch END),0)
		AND ix.created_at>=coalesce((SELECT max(ne.created) FROM events ne
			WHERE ne.agent=r.agent AND ne.session_id=s.session_id),0)
		ORDER BY ix.created_at DESC,ix.id DESC LIMIT 1)
)`
