package engine

import (
	"errors"
	"testing"
)

func TestEligibilityNeverReturnsAnotherAccountsState(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	ctx := t.Context()
	a, b := DigestTitle("owner"), DigestTitle("visitor")
	for _, scope := range []string{a, b} {
		if err := e.ObserveSessions(ctx, SessionSource{"codex", "native", scope}, []SessionSighting{{SessionID: "same", NativeID: "same", NativeScope: scope, Verified: true, State: "ready", Revision: "rev"}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	_, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason,protection_epoch) VALUES('codex','same','rev','Owner Only',1,'manual_locked',7);
 INSERT INTO ingress_observations VALUES('codex','same','owner-only',?);
 INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated) VALUES('a','codex','same','rev','Before','Owner Only','manual_change','','manual',1,2)`, a)
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"", b, a} {
		got := call[titleEligibility](t, e, "event.eligibility", map[string]string{"agent": "codex", "sessionId": "same", "revision": "rev", "sourceScope": scope})
		if scope == a {
			if !got.Locked || !got.Seen || got.Epoch != 7 || got.ObservationVersion == nil || *got.ObservationVersion != "owner-only" {
				t.Error("lost owner state", got)
			}
		} else if !got.ScopeUnverified || got.Locked || got.Seen || got.Epoch != 0 || got.ObservationVersion != nil {
			t.Error("exposed owner state", got)
		}
	}
	p := event("new", "")
	p.Agent, p.SessionID = "codex", "same"
	p.ProtectionEpoch = new(int64)
	p.Observation = &eventObservation{Scope: b}
	if got := call[accepted](t, e, "event.submit", p); got.Accepted || got.Status != "observation_scope_unverified" {
		t.Errorf("mismatched scope received owner lock: %+v", got)
	}
	if c, err := e.claimScoped(ctx, claimRequest{"codex", "same", "", "rev"}, b); err != nil || c.Status == "locked" || c.Candidate != nil {
		t.Error("claim disclosed wrong owner", c, err)
	}
	if got := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "locked"}); got.Total != 1 || got.Items[0].Title != "Owner Only" {
		t.Fatal(got)
	}
}

func TestPriorBindingLockOnlyBlocksSameAccount(t *testing.T) {
	for _, same := range []bool{false, true} {
		e := engineAt(t, t.TempDir(), nil)
		ctx := t.Context()
		a, b := DigestTitle("A"), DigestTitle("B")
		if same {
			b = a
		}
		src := SessionSource{"codex", "orca", DigestTitle("host")}
		row := SessionSighting{SessionID: "host", NativeID: "a", NativeScope: a, Revision: "turn", Verified: true, State: "ready"}
		if err := e.ObserveSessions(ctx, src, []SessionSighting{row}, nil); err != nil {
			t.Fatal(err)
		}
		_, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason,orca_id) VALUES('codex','a','turn','A only',1,'manual_locked','host'),('codex','b','turn','',0,'','host');
 INSERT INTO ingress_observations VALUES('codex','a','old',?1),('codex','b','new',?2);
 INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated) VALUES('a','codex','a','turn','Before','A only','manual_change','host','manual',1,2),('b','codex','b','turn','','','kept','host','auto',3,4)`, a, b)
		if err != nil {
			t.Fatal(err)
		}
		old, err := e.protectionTarget(ctx, idRequest{"a"})
		if err != nil {
			t.Fatal(err)
		}
		key := call[registryList](t, e, "records.sessions.list", registryListRequest{Source: src.id()}).Items[0].SessionKey
		if err := e.CheckSessionBinding(ctx, key, 1, 0, a, "a", "turn"); !errors.Is(err, ErrRegistrationStale) {
			t.Fatal("locked A writable")
		}
		row.NativeID, row.NativeScope, row.PreviousGeneration, row.PreviousNativeScope, row.Authoritative = "b", b, 1, a, true
		if err := e.ObserveSessions(ctx, src, []SessionSighting{row}, nil); err != nil {
			t.Fatal(err)
		}
		if err := e.CheckSessionBinding(ctx, key, 2, 0, b, "b", "turn"); (err == nil) == same {
			t.Error("binding check", same, err)
		}
		if _, err := orcaChatGeneration(ctx, e.db, "codex", "b", "host", b, "turn", "", src.id()); (err == nil) == same {
			t.Error("writer gate", same, err)
		}
		var ok bool
		err = e.db.QueryRow(`SELECT ` + currentRegistryDestination + ` FROM sessions s JOIN events e USING(agent,session_id) JOIN ingress_observations source USING(agent,session_id) WHERE e.id='b'`).Scan(&ok)
		if err != nil || ok == same {
			t.Error("destination", same, ok, err)
		}
		if err := e.CheckSessionBinding(ctx, key, 1, 0, a, "a", "turn"); !errors.Is(err, ErrRegistrationStale) {
			t.Fatal("old generation writable")
		}
		title := "A only"
		if result, err := e.releaseProtection(ctx, protectionRelease{ProtectionTarget: old, NativeTitle: title, OrcaTitle: &title}); err != nil || result.Accepted {
			t.Error("stale unlock")
		}
		if result := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "locked"}); result.Total != 1 {
			t.Fatal("A lock lost", result)
		}
	}
}
