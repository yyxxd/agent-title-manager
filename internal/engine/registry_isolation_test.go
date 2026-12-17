package engine

import "testing"

func TestRegistryInboxIsNotAccountOwnership(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		e := engineAt(t, t.TempDir(), nil)
		a := SessionSource{"codex", "native", DigestTitle("first")}
		b := SessionSource{"codex", "native", DigestTitle("second")}
		if reverse {
			a, b = b, a
		}
		for _, src := range []SessionSource{a, b} {
			row := SessionSighting{SessionID: "same-thread", NativeID: "same-thread", NativeScope: src.Scope, Revision: "turn", Verified: true, State: "ready"}
			if err := e.ObserveSessions(t.Context(), src, []SessionSighting{row}, nil); err != nil {
				t.Fatal(err)
			}
		}
		_, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason) VALUES('codex','same-thread','turn','Account A Only',1,'manual_locked');
 INSERT INTO ingress_observations VALUES('codex','same-thread','v',?);
 INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated,finalized) VALUES('manual-a','codex','same-thread','turn','Secret A','Account A Only','manual_change','','manual',10,11,11);
 INSERT INTO attempts(event_id,agent,provider,model,source,requested_tier,status,started) VALUES('manual-a','codex','api','private-model','worker','default','succeeded',10);
 INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,created_at,updated_at) VALUES('b','codex','same-thread',json_object('sourceScope',?2),'skipped_protected',12,12)`, a.Scope, b.Scope)
		if err != nil {
			t.Fatal(err)
		}
		for _, src := range []SessionSource{a, b} {
			list := call[registryList](t, e, "records.sessions.list", registryListRequest{Source: src.id()})
			if list.Total != 1 {
				t.Fatal(list)
			}
			r := list.Items[0]
			d := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": r.SessionKey})
			if src == a {
				if !r.Locked || len(d.Changes) != 1 || len(r.Actions) != 1 || len(d.Attempts) != 1 {
					t.Error("owner lost metadata", d)
				}
			} else if r.Title != "" || r.Locked || r.State != "protected" || len(d.Changes)+len(r.Actions)+len(r.Attempts)+len(d.Attempts)+len(d.Session.Actions) != 0 {
				t.Errorf("inbox exposed other account: %+v", d)
			}
		}
		for _, q := range []string{"Secret A", "private-model", "Account A Only"} {
			if got := call[registryList](t, e, "records.sessions.list", registryListRequest{Query: q}); got.Total != 1 || got.Items[0].SourceID != a.id() {
				t.Errorf("search leak %s: %+v", q, got)
			}
		}
	}
}

func TestRegistryReboundAccountCannotReadOldOwner(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	a, b := DigestTitle("A"), DigestTitle("B")
	src := SessionSource{"codex", "orca", DigestTitle("host")}
	row := SessionSighting{SessionID: "host", NativeID: "a", NativeScope: a, Revision: "turn", Verified: true, State: "ready"}
	if err := e.ObserveSessions(t.Context(), src, []SessionSighting{row}, nil); err != nil {
		t.Fatal(err)
	}
	_, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason,orca_id) VALUES('codex','a','turn','Account A Only',1,'manual_locked','host');
 INSERT INTO ingress_observations VALUES('codex','a','v',?);
 INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated,finalized) VALUES('manual-a','codex','a','turn','Secret A','Account A Only','manual_change','host','manual',10,11,11)`, a)
	if err != nil {
		t.Fatal(err)
	}
	target, err := e.protectionTarget(t.Context(), idRequest{"manual-a"})
	if err != nil {
		t.Fatal(err)
	}
	row.NativeID, row.NativeScope, row.PreviousGeneration, row.PreviousNativeScope, row.Authoritative = "b", b, 1, a, true
	if err := e.ObserveSessions(t.Context(), src, []SessionSighting{row}, nil); err != nil {
		t.Fatal(err)
	}
	r := call[registryList](t, e, "records.sessions.list", registryListRequest{Source: src.id()}).Items[0]
	d := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": r.SessionKey})
	if d.Session.Locked || len(d.Bindings) != 1 || len(d.Changes) != 0 {
		t.Errorf("cross-account generation leak: %+v", d)
	}
	if got := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "locked"}); got.Total != 1 || got.Items[0].SessionKey == r.SessionKey || len(got.Items[0].Actions) != 0 {
		t.Error("old owner lost independent lock")
	}
	if _, err := e.protectionTarget(t.Context(), idRequest{"manual-a"}); err == nil {
		t.Error("stale unlock action accepted after rebind")
	}
	title := "Account A Only"
	if got, err := e.releaseProtection(t.Context(), protectionRelease{ProtectionTarget: target, NativeTitle: title, OrcaTitle: &title}); err != nil || got.Accepted {
		t.Errorf("lock released across rebinding: %+v %v", got, err)
	}
}

func TestRegistryHistoricalManualLock(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	src := SessionSource{"codex", "orca", DigestTitle("host")}
	row := SessionSighting{SessionID: "host", NativeID: "native", NativeScope: DigestTitle("account"), Historical: true, Verified: true, State: "protected", Reason: "manual_lock", Authoritative: true, ManualTitle: "固定测试"}
	if err := e.ObserveSessions(t.Context(), src, []SessionSighting{row}, nil); err != nil {
		t.Fatal(err)
	}
	if got := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "locked", Query: "固定测试"}); got.Total != 1 || got.Items[0].OrcaTitle != "固定测试" {
		t.Fatal("historical lock lost")
	}
}

func TestRegistryUnlockOnlySupersedesOwnerInbox(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	e.cancel()
	e.wg.Wait()
	ctx := t.Context()
	a, b := DigestTitle("owner"), DigestTitle("other")
	_, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason) VALUES('codex','same','rev','Owner',1,'manual_locked');
 INSERT INTO ingress_observations VALUES('codex','same','v',?1);
 INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated) VALUES('edit','codex','same','rev','Before','Owner','manual_change','','manual',1,2);
 INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,created_at,updated_at) VALUES
 ('a','codex','same',json_object('observation',json_object('scope',?1)),'queued',2,2),
 ('b','codex','same',json_object('sourceScope',?2),'queued',2,2)`, a, b)
	if err != nil {
		t.Fatal(err)
	}
	target, err := e.protectionTarget(ctx, idRequest{"edit"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.releaseProtection(ctx, protectionRelease{ProtectionTarget: target, NativeTitle: "Owner"})
	if err != nil || !got.Accepted {
		t.Fatal(got, err)
	}
	for key, want := range map[string]string{"a": "skipped_protected", "b": "queued"} {
		var status string
		if err := e.db.QueryRow("SELECT status FROM event_inbox WHERE idempotency_key=?", key).Scan(&status); err != nil || status != want {
			t.Errorf("inbox %s after unlock: got %s, want %s (%v)", key, status, want, err)
		}
	}
}

func TestRegistryPiHistoryRequiresVerifiedAccount(t *testing.T) {
	account := DigestTitle("pi account")
	for _, next := range []string{account, DigestTitle("other"), ""} {
		e := engineAt(t, t.TempDir(), nil)
		source := SessionSource{"pi", "orca", DigestTitle("host")}
		item := SessionSighting{SessionID: "host", NativeID: "old", NativeScope: DigestTitle("file 1"), Verified: true, Authoritative: true, PiAccount: account, State: "ready"}
		if err := e.ObserveSessions(t.Context(), source, []SessionSighting{item}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason,orca_id) VALUES('pi','old','r','private',1,'manual_locked','host');
 INSERT INTO ingress_observations VALUES('pi','old','v',?);
 INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated) VALUES('edit','pi','old','r','before','private','manual_change','host','manual',1,2)`, item.NativeScope); err != nil {
			t.Fatal(err)
		}
		item.PreviousGeneration, item.PreviousNativeScope = 1, item.NativeScope
		item.NativeID, item.NativeScope, item.PiAccount = "new", DigestTitle("file 2"), next
		if err := e.ObserveSessions(t.Context(), source, []SessionSighting{item}, nil); err != nil {
			t.Fatal(err)
		}
		r := call[registryList](t, e, "records.sessions.list", registryListRequest{Source: source.id()}).Items[0]
		d := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": r.SessionKey})
		want := 0
		if next == account {
			want = 1
		}
		if len(d.Bindings) != 1+want || len(d.Changes) != want || r.Locked != (want == 1) || len(r.Actions) > 0 || r.Title != "" {
			t.Fatalf("Pi history scope mismatch: %+v", d)
		}
		if err := e.CheckSessionBinding(t.Context(), r.SessionKey, 1, 0, item.PreviousNativeScope, "old", "r"); err != ErrRegistrationStale {
			t.Fatal("old file accepted", err)
		}
	}
}
