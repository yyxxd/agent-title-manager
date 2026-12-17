package engine

import "testing"

func TestProtectedACPClaimReleasesObserver(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	e.cancel()
	e.wg.Wait()
	ctx := t.Context()
	scope := DigestTitle("one")
	req := claimRequest{Agent: "antigravity", SessionID: "session", Revision: "turn"}
	for n, tc := range []struct{ scope, revision, state, want string }{
		{DigestTitle("other"), "turn", "skipped_protected", "none"},
		{scope, "old", "skipped_protected", "none"},
		{scope, "turn", "skipped_protected", "locked"},
		{scope, "turn", "queued", "none"},
		{scope, "turn", "terminal_failed", "failed"},
	} {
		if _, err := e.db.Exec(`INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,created_at,updated_at)
 VALUES(?,'antigravity','session',json_object('revision',?,'sourceScope',?,'orcaSessionId','host'),?,?,?)`, n, tc.revision, tc.scope, tc.state, n, n); err != nil {
			t.Fatal(err)
		}
		result, err := e.claimScoped(ctx, req, scope)
		if err != nil || result.Status != tc.want || result.Candidate != nil {
			t.Errorf("state %s: %+v, %v want %s", tc.state, result, err, tc.want)
		}
	}
}

func TestProtectedACPClaimCannotRetireNativeOnlyOrOtherAccount(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	e.cancel()
	e.wg.Wait()
	scope := DigestTitle("current")
	req := claimRequest{Agent: "antigravity", SessionID: "session", Revision: "next"}
	_, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual) VALUES('antigravity','session','prior','baseline',0);
 INSERT INTO ingress_observations VALUES('antigravity','session','v',?1);
 INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,created_at,updated_at)
 VALUES('p','antigravity','session',json_object('revision','next','sourceScope',?1,'orcaSessionId','host','nativeTitleOnly',1),'skipped_protected',11,11)`, scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ change, want string }{
		{"", "stale"},
		{"UPDATE event_inbox SET payload_json=json_remove(payload_json,'$.nativeTitleOnly','$.orcaSessionId')", "stale"},
		{"UPDATE event_inbox SET payload_json=json_set(payload_json,'$.orcaSessionId','host','$.observation.scope','other')", "stale"},
		{"UPDATE event_inbox SET payload_json=json_remove(payload_json,'$.observation')", "locked"},
	} {
		if tc.change != "" {
			if _, err := e.db.Exec(tc.change); err != nil {
				t.Fatal(err)
			}
		}
		got, err := e.claimScoped(t.Context(), req, scope)
		if err != nil || got.Candidate != nil || got.Status != tc.want {
			t.Fatal(got, err, tc.want)
		}
	}
}
