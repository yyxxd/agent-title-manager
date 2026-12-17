package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestChatResponseFailureAfterRestart(t *testing.T) {
	for _, tc := range []struct{ name, content string }{
		{"empty", ""},
		{"invalid-decision", `{"action":"rename","title":""}`},
		{"valid", `{"action":"rename","title":"💬 潮汐｜产生原因","reason":"提问成因"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, calls := chatTestEngine(t)
			p, b := chatFixture(t, e, "antigravity", "first", "A")
			p.TitleOrigin, p.CurrentTitle, p.TurnCount = "unknown", *p.OrcaTitle, 1
			p.OriginalGoal, b.NativeBaseline = "请用一句话解释为什么会出现潮汐，不用工具。", p.CurrentTitle
			p.Turns = []turn{{"user", p.OriginalGoal}, {"assistant", "与引潮力有关。"}}
			e.generate = func(_ context.Context, req attemptRequest, start func() error) modelResult {
				if err := start(); err != nil {
					t.Error(err)
				}
				if strings.Contains(string(req.payload), "不用工具") || strings.Contains(string(req.payload), p.CurrentTitle) {
					t.Error("answer instructions leaked into first-turn evidence")
				}
				calls.Add(1)
				body := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}],"usage":{"prompt_tokens":2301,"completion_tokens":337}}`, tc.content)
				return parseAPI(protocolChat, strings.NewReader(body))
			}
			submitProven(t, e, p, b)
			got := waitChatDecision(t, e, p)
			if calls.Load() != 1 || len(got.Attempts) != 1 {
				t.Fatal("unexpected repeated request")
			}
			if tc.name == "valid" {
				if got.Status != "orca_candidate" || got.Title != "💬 潮汐｜产生原因" {
					t.Fatal(got)
				}
				return
			}
			if got.Status != "failed" || got.Failure == nil || got.Failure.Code != failureResponse || got.Attempts[0].Status != "invalid_response" {
				t.Fatal(got)
			}
			a := got.Attempts[0]
			if a.InputTokens == nil || *a.InputTokens != 2301 || a.OutputTokens == nil || *a.OutputTokens != 337 {
				t.Fatal("missing response usage")
			}
			checkFailedChatRecord(t, e)
			checkRestartedChatFailure(t, e, p.OrcaID)
		})
	}
}

func checkRestartedChatFailure(t *testing.T, e *Engine, host string) {
	t.Helper()
	dir := e.dir
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = engineAt(t, dir, nil)
	if _, err := e.db.Exec(`INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,error_code,created_at,updated_at)
 SELECT 'echo',agent,session_id,json_set(payload_json,'$.hostSessionHint',?),'skipped_protected','conditional_write_unavailable',?,?
 FROM event_inbox WHERE status='applied'`, host, e.now().UnixMilli(), e.now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	checkFailedChatRecord(t, e)
	const restoreEcho = "UPDATE event_inbox SET payload_json=(SELECT payload_json FROM event_inbox WHERE status='applied') WHERE idempotency_key='echo'"
	for _, guard := range []struct{ name, mutate, restore string }{
		{"later", "UPDATE event_inbox SET payload_json=json_set(payload_json,'$.revision','later') WHERE idempotency_key='echo'", restoreEcho},
		{"renamed", "UPDATE event_inbox SET payload_json=json_set(payload_json,'$.orcaTitle','新标题') WHERE idempotency_key='echo'", restoreEcho},
		{"account", "UPDATE event_inbox SET payload_json=json_set(payload_json,'$.sourceScope','other') WHERE idempotency_key='echo'", restoreEcho},
		{"host", "UPDATE session_registry SET revision='new-host-turn'", "UPDATE session_registry SET revision=(SELECT host_revision FROM title_operations)"},
		{"binding", "UPDATE title_operations SET write_token='other-binding'", "UPDATE title_operations SET write_token=(SELECT session_key||':'||generation FROM session_registry)"},
		{"lock", "UPDATE sessions SET manual=1, protection_reason='manual_locked'", "UPDATE sessions SET manual=0,protection_reason=''"},
		{"pending", "UPDATE title_operations SET write_started=1,claim_state='claimed';UPDATE events SET sync_status='readback_required'",
			"UPDATE title_operations SET write_started=0,claim_state='invalidated';UPDATE events SET sync_status=''"},
	} {
		if _, err := e.db.Exec(guard.mutate); err != nil {
			t.Fatal(err)
		}
		list := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "conversations"})
		if len(list.Items) != 1 || list.Items[0].State != "protected" || list.Items[0].Locked != (guard.name == "lock") ||
			(list.Items[0].OrcaStatus == "readback_required") != (guard.name == "pending") {
			t.Error("lost separate protection", guard.name)
		}
		if _, err := e.db.Exec(guard.restore); err != nil {
			t.Fatal(err)
		}
	}
	checkFailedChatRecord(t, e)
}

func checkFailedChatRecord(t *testing.T, e *Engine) {
	t.Helper()
	rows := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "attention"})
	if rows.Total != 1 || rows.AttentionCount != 1 {
		t.Fatal("missing failed session")
	}
	row := rows.Items[0]
	detail := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": row.SessionKey})
	for _, r := range []registryRecord{row, detail.Session} {
		if r.Locked || r.State != "failed" || r.InboxReason != "" || r.NamingReason != "" || r.OrcaStatus != "unobserved" ||
			r.NamingStatus != "failed" || r.Failure == nil || r.Failure.Code != failureResponse || len(r.Actions) != 0 {
			t.Errorf("model failure masked by %q / %q / %q", r.State, r.InboxReason, r.NamingReason)
		}
	}
	var count int
	if err := e.db.QueryRow(`SELECT count(*) FROM title_operations WHERE claim_state='invalidated' AND write_started=0 AND write_receipt=0`).Scan(&count); err != nil || count != 1 || len(detail.Changes) != 0 {
		t.Fatal("unexpected write after invalid response", err)
	}
}
