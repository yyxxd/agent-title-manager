package engine

import "testing"

func TestConfirmedChatRecoveryEcho(t *testing.T) {
	// 同一个旧观察版本送达两个入口。接纳第一份后，收件事务推进观察版本，
	// 模型结束时才登记写入版本。用真实已接纳的收件构造另一入口的补采。
	const priorObservation = `UPDATE event_inbox AS echo SET
		payload_json=(SELECT json_set(i.payload_json,'$.recoveryToken','receipt','$.hostSessionHint',e.orca_id)
			FROM event_inbox i JOIN events e ON e.session_id=i.session_id AND e.revision=json_extract(i.payload_json,'$.revision')
			WHERE i.status='applied' AND e.orca_origin='manual'),
		created_at=updated_at-3028,updated_at=updated_at-510 WHERE idempotency_key='echo';`
	for _, tc := range []struct{ name, mutate, want string }{
		{"same-round", "", ""},
		{"shared-prior-observation", priorObservation, ""},
		{"prior-different-input", priorObservation + "UPDATE event_inbox SET payload_json=json_set(payload_json,'$.turns[0].text','另一问题') WHERE idempotency_key='echo'", "protected"},
		{"prior-not-accepted", priorObservation + "UPDATE event_inbox SET status='queued' WHERE status='applied'", "protected"},
		{"prior-wrong-version", priorObservation + "UPDATE event_inbox SET payload_json=json_set(payload_json,'$.observation.version','other') WHERE idempotency_key='echo'", "protected"},
		{"real-lock", "UPDATE sessions SET manual=1,protection_reason='manual_locked'", "protected"},
		{"host-lock", "UPDATE session_registry SET state='protected',reason='manual_lock',manual_title='人工固定'", "protected"},
		{"different-account", "UPDATE session_recovery_attempts SET native_scope='other'", "protected"},
		{"mixed-account", "UPDATE event_inbox SET payload_json=json_set(payload_json,'$.sourceScope','other') WHERE idempotency_key='echo'", "protected"},
		{"wrong-token", "UPDATE session_recovery_attempts SET token='other'", "protected"},
		{"before-confirmation", "UPDATE event_inbox SET created_at=updated_at-3027,updated_at=updated_at-100 WHERE idempotency_key='echo'", ""},
		{"after-confirmation", "UPDATE event_inbox SET created_at=updated_at WHERE idempotency_key='echo'", ""},
		{"after-readback", "UPDATE event_inbox SET created_at=updated_at,payload_json=json_set(payload_json,'$.currentTitle',(SELECT orca_managed FROM sessions)) WHERE idempotency_key='echo'", ""},
		{"manual-source", "UPDATE event_inbox SET payload_json=json_set(payload_json,'$.titleOrigin','manual') WHERE idempotency_key='echo'", "protected"},
		{"different-binding", "UPDATE title_operations SET write_token='old'", "protected"},
		{"different-observation", "UPDATE event_inbox SET payload_json=json_set(payload_json,'$.observation.version','other') WHERE idempotency_key='echo'", "protected"},
		{"later-turn", "UPDATE session_registry SET revision='later'; UPDATE session_recovery_attempts SET revision='later'", "protected"},
		{"later-title", "UPDATE event_inbox SET payload_json=json_set(payload_json,'$.currentTitle','新名字') WHERE idempotency_key='echo'", "protected"},
		{"native-drift", "UPDATE sessions SET title='其他名字'", "protected"},
		{"pending", "UPDATE title_operations SET claim_state='claimed',readback_confirmed=0,write_receipt=0;UPDATE events SET sync_status='readback_required'", "protected"},
		{"no-receipt", "UPDATE title_operations SET write_receipt=0", "protected"},
		{"real-failure", "UPDATE event_inbox SET status='terminal_failed',error_code='binding_changed' WHERE idempotency_key='echo'; UPDATE session_recovery_attempts SET phase='binding_changed'", "binding_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFollowUpFixture(t, "codex")
			f.run(t, "换个话题，请说明热带雨林如何形成。", "💬 热带雨林｜成因说明")
			// 补采与当前命名同轮，取到原名后排队。写入成功后它才因无条件写能力被拒。
			_, err := f.e.db.Exec(`INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,error_code,created_at,updated_at)
 SELECT 'echo',w.agent,w.session_id,json_object('agent',w.agent,'sessionId',w.session_id,'hostSessionHint',e.orca_id,
 'revision',e.revision,'sourceScope',w.source_scope,'observation',json_object('version',w.source_version,'scope',w.source_scope),
 'currentTitle',e.base,'titleOrigin','unknown','protectionEpoch',w.protection_epoch,'recoveryToken','receipt'),
 'skipped_protected','conditional_write_unavailable',w.created_at,w.updated_at+67
 FROM title_operations w JOIN events e ON w.op_id='orca:'||e.id WHERE e.orca_origin='manual';
 INSERT INTO session_recovery_attempts(source_id,session_id,revision,due,done,attempts,token,inbox_key,generation,native_id,native_scope,phase)
 SELECT r.source_id,r.source_session,r.revision,0,0,1,'receipt','echo',r.generation,b.native_id,b.scope,'protected'
 FROM session_registry r JOIN session_registration_bindings b ON b.registry_id=r.id AND b.ended_at IS NULL;` + tc.mutate)
			if err != nil {
				t.Fatal(err)
			}
			rows := call[registryList](t, f.e, "records.sessions.list", registryListRequest{View: "conversations"})
			if rows.Total != 1 {
				t.Fatal(rows.Total)
			}
			row := rows.Items[0]
			detail := call[registryDetail](t, f.e, "records.sessions.detail", map[string]string{"sessionKey": row.SessionKey})
			if row.RecoveryStatus != tc.want || detail.Session.RecoveryStatus != tc.want {
				t.Errorf("list and detail recovery = %q, %q, want %q", row.RecoveryStatus, detail.Session.RecoveryStatus, tc.want)
			}
			if tc.want == "" && (row.OrcaStatus != "synced" || row.Locked || row.OrcaTitle != f.host || row.InboxReason != "") {
				t.Fatal("lost confirmed status")
			}
			if (tc.name == "real-lock" || tc.name == "host-lock") && !row.Locked {
				t.Fatal("lost lock")
			}
			if tc.name == "pending" && row.OrcaStatus != "readback_required" {
				t.Fatal(row.OrcaStatus)
			}
			if tc.name == "real-failure" && (row.State != "failed" || row.InboxReason != "terminal_failed") {
				t.Fatal(row.InboxReason)
			}
		})
	}
}
