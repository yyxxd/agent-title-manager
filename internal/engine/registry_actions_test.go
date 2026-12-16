package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRegistryActionsUseLegacyTargetsEvenAfterNewCheck(t *testing.T) {
	e := engineAt(t, t.TempDir(), func(context.Context, string, string, string) error { return nil })
	if _, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id)
		VALUES('codex','s','new','Current',0,'orca');
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_base,orca_origin,sync_status,sync_error,created,updated)
		VALUES('failure','codex','s','old','Before','Current','applied','orca','Before','auto','failed','C:/private/path',10,12),
			('check','codex','s','new','Current','Current','kept','orca','Current','auto','','',20,20);
		INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,before_title_digest,after_title,claim_state,created_at,updated_at)
		VALUES('orca:failure','codex','s','orca','orca_sync','atm_owned',?,'Current','failed',10,12);
		INSERT INTO attempts(event_id,agent,provider,model,source,requested_tier,status,started)
		VALUES('failure','codex','api','example','worker','default','succeeded',10)`, DigestTitle("Before")); err != nil {
		t.Fatal(err)
	}
	list := call[registryList](t, e, "records.sessions.list", registryListRequest{})
	if list.Total != 1 || list.Items[0].EventID != "check" || len(list.Items[0].Actions) != 1 ||
		list.Items[0].Actions[0] != (registryAction{Kind: "retry", EventID: "failure"}) || len(list.Items[0].Attempts) != 1 {
		t.Fatalf("wrong action target: %+v", list)
	}
	for _, query := range []string{"example", "codex", "s", "Before"} {
		found := call[registryList](t, e, "records.sessions.list", registryListRequest{Query: query})
		if found.Total != 1 {
			t.Fatalf("legacy search lost %q: %+v", query, found)
		}
	}
	if found := call[registryList](t, e, "records.sessions.list", registryListRequest{Query: "C:/private/path"}); found.Total != 0 {
		t.Fatalf("private diagnostic path searchable: %+v", found)
	}
	list = call[registryList](t, e, "records.sessions.list", registryListRequest{View: "attention"})
	wire, err := json.Marshal(AttachCachedRecordNames(list, map[string]RecordName{"orca": {Kind: "project", Name: "Demo"}}))
	for _, value := range []string{`"attentionCount":1`, `"actions":[{"kind":"retry","eventId":"failure"}]`,
		`"identityName":"Demo"`, `"kind":"project"`, `"sessionId":"s"`, `"orcaTitleOrigin":"auto"`, `"syncError":"source_unavailable"`, `"attempts":[{`} {
		if err != nil || !strings.Contains(string(wire), value) || strings.Contains(string(wire), "C:/private/path") {
			t.Fatalf("serialized registry did not match %s: %s (%v)", value, wire, err)
		}
	}
	if _, err := e.db.Exec(`UPDATE sessions SET manual=1,protection_reason='manual_locked' WHERE session_id='s'`); err != nil {
		t.Fatal(err)
	}
	got := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": list.Items[0].SessionKey})
	if len(got.Session.Actions) != 1 || got.Session.Actions[0] != (registryAction{Kind: "unlock", EventID: "check"}) {
		t.Fatalf("locked action mismatch: %+v", got.Session)
	}
}

func TestRegistryTerminalInboxIsScopedTimedAndVisibleWithoutEvents(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	scope := strings.Repeat("a", 64)
	otherScope := strings.Repeat("b", 64)
	source := SessionSource{"codex", "orca", strings.Repeat("f", 64)}
	ctx := t.Context()
	p := SessionSighting{SessionID: "orca", NativeID: "first", NativeScope: scope, State: "awaiting_content", Verified: true}
	if err := e.ObserveSessions(ctx, source, []SessionSighting{p}, nil); err != nil {
		t.Fatal(err)
	}
	inbox := func(id, rev, scope, status string, created int64) {
		t.Helper()
		_, err := e.db.Exec(`INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,created_at,updated_at,error_code)
			VALUES(?,'codex',?,json_object('revision',?,'observation',json_object('scope',?)),?,?,?,'external_forward_failed')`,
			id+rev, id, rev, scope, status, created, created+2000)
		if err != nil {
			t.Fatal(err)
		}
	}
	inbox("first", "a", scope, InboxTerminalFailed, 10)
	inbox("first", "b", otherScope, InboxSkippedProtected, 20)
	query := registryListRequest{Source: source.id(), State: "failed"}
	failed := call[registryList](t, e, "records.sessions.list", query)
	if failed.Total != 1 || failed.Items[0].EventID != "" || failed.Items[0].Reason != "ingress_failed" ||
		failed.Items[0].InboxReason != "external_forward_failed" {
		t.Fatalf("terminal scoped result lost: %+v", failed)
	}
	if _, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual) VALUES('codex','first','new','Title',0);
		INSERT INTO ingress_observations VALUES('codex','first','v',?);
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated)
			VALUES('newer-check','codex','first','new','Title','Title','kept','','',100,100)`, scope); err != nil {
		t.Fatal(err)
	}
	if newer := call[registryList](t, e, "records.sessions.list", query); newer.Total != 0 {
		t.Fatalf("late old failure replaced new check: %+v", newer)
	}
	p.NativeID, p.PreviousGeneration = "second", 1
	inbox("second", "y", scope, InboxTerminalFailed, 20)
	if err := e.ObserveSessions(ctx, source, []SessionSighting{p}, nil); err != nil {
		t.Fatal(err)
	}
	if old := call[registryList](t, e, "records.sessions.list", query); old.Total != 0 {
		t.Fatalf("pre-binding failure surfaced on new generation: %+v", old)
	}
	inbox("second", "z", scope, InboxSkippedProtected, e.now().UnixMilli()+1)
	protected := call[registryList](t, e, "records.sessions.list", registryListRequest{Source: source.id(), State: "protected"})
	if protected.Total != 1 || protected.Items[0].State != "protected" || protected.Items[0].Reason != "ingress_protected" ||
		protected.Items[0].Generation != 2 || len(protected.Items[0].Actions) != 0 {
		t.Fatalf("scoped current inbox protection missing: %+v", protected)
	}
}

func TestRegistryDetailSerializesSuggestedTitleAndStructuredFailure(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	_, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual) VALUES('pi','a','r','',0),('pi','b','r','',0);
		INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated,failure_code,failure_length,failure_limit)
		VALUES('review','pi','a','r','','Proposal','needs_review','','',1,2,'',NULL,NULL),
			('failure','pi','b','r','','','failed','','',1,2,'title_too_long',20,15)`)
	if err != nil {
		t.Fatal(err)
	}
	list := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "attention"})
	if list.Total != 2 || list.AttentionCount != 2 {
		t.Fatalf("attention counts: %+v", list)
	}
	for _, item := range list.Items {
		detail := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": item.SessionKey})
		wire, err := json.Marshal(detail)
		if err != nil || !strings.Contains(string(wire), `"session":{`) || !strings.Contains(string(wire), `"attempts":[]`) {
			t.Fatalf("detail shape: %s %v", wire, err)
		}
		if item.EventID == "review" && !strings.Contains(string(wire), `"suggestedTitle":"Proposal"`) ||
			item.EventID == "failure" && !strings.Contains(string(wire), `"failure":{"code":"title_too_long","length":20,"limit":15}`) {
			t.Fatalf("detail evidence lost: %s", wire)
		}
	}
}
