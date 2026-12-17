package engine

import "testing"

func TestRegistryConversationViews(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	scope := DigestTitle("first account")
	native := SessionSource{"codex", "native", scope}
	host := SessionSource{"codex", "orca", DigestTitle("host")}
	add := func(src SessionSource, items ...SessionSighting) {
		t.Helper()
		if err := e.ObserveSessions(t.Context(), src, items, nil); err != nil {
			t.Fatal(err)
		}
	}
	row := SessionSighting{SessionID: "native-thread", NativeID: "native-thread", NativeScope: scope, Revision: "native-rev", Verified: true, State: "ready"}
	add(native, row, SessionSighting{SessionID: "transient", State: "awaiting_content"}, SessionSighting{SessionID: "old", Historical: true, State: "ready"}, SessionSighting{SessionID: "failed", State: "failed", Reason: "provider_failed"})
	row.SessionID, row.Revision = "host-chat", "host-rev"
	add(host, row)
	_, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason,orca_id) VALUES
 ('codex','native-thread','native-rev','Ocean history',1,'manual_locked','host-chat');
 INSERT INTO ingress_observations VALUES('codex','native-thread','v',?);
 INSERT INTO events(id,agent,session_id,revision,base,title,status,orca_id,orca_origin,created,updated,finalized)
 VALUES('user-edit','codex','native-thread','native-rev','Before','Ocean history','manual_change','host-chat','manual',10,11,11)`, scope)
	if err != nil {
		t.Fatal(err)
	}
	list := func(p registryListRequest) registryList {
		t.Helper()
		return call[registryList](t, e, "records.sessions.list", p)
	}
	if all := list(registryListRequest{}); all.Total != 4 {
		t.Errorf("verified pair still split: total=%d", all.Total)
	}
	for view, total := range map[string]int{"conversations": 2, "history": 1, "observations": 1, "attention": 1, "locked": 1, "changes": 1} {
		t.Run(view, func(t *testing.T) {
			p := registryListRequest{View: view, Limit: 1}
			res := call[registryList](t, e, "records.sessions.list", p)
			if res.Total != total || res.AttentionCount != 1 || len(res.Items) != 1 || (res.Next != nil) != (total > 1) {
				t.Fatalf("%s %+v", view, res)
			}
			if total > 1 {
				p.Before = res.Next
				next := list(p)
				if next.Total != total || next.Next != nil || len(next.Items) != 1 || next.Items[0].SessionKey == res.Items[0].SessionKey {
					t.Fatal("bad cursor")
				}
			}
		})
	}
	for _, query := range []string{"oCEAn", "native-thread", "host-chat", "native-rev", "host-rev", "before"} {
		r := list(registryListRequest{Query: query})
		if r.Total != 1 || !r.Items[0].Locked || r.Items[0].Entry != "orca" || len(r.Items[0].Actions) != 1 || r.Items[0].Actions[0].EventID != "user-edit" {
			t.Errorf("search %s lost action or alias: %+v", query, r)
		}
	}
	for _, p := range []registryListRequest{{Source: native.id()}, {Entry: "native"}} {
		p.Query = "ocean"
		if got := list(p); got.Total != 1 {
			t.Errorf("native filter lost merged record %+v", got)
		}
	}
	var nativeKey string
	if err := e.db.QueryRow("SELECT session_key FROM session_registry WHERE source_id=? AND source_session='native-thread'", native.id()).Scan(&nativeKey); err != nil {
		t.Fatal(err)
	}
	detail := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": nativeKey})
	if detail.Session.Entry != "orca" || detail.Session.Title != "Ocean history" || !detail.Session.Locked {
		t.Fatal("original native detail key lost its owning host")
	}
	other := SessionSource{"codex", "native", DigestTitle("second account")}
	row.SessionID, row.NativeScope = "native-thread", other.Scope
	add(other, row)
	if r := list(registryListRequest{Source: other.id()}); r.Total != 1 || r.Items[0].Locked || r.Items[0].Title != "" || len(r.Items[0].Actions) != 0 {
		t.Fatalf("account leak %+v", r)
	}
	row.NativeScope, row.SessionID = scope, "second-host"
	add(host, row)
	if r := list(registryListRequest{Query: "native-thread"}); r.Total < 2 {
		t.Fatal("ambiguous host collapsed")
	}
	if r := list(registryListRequest{}); r.Total != 7 {
		t.Errorf("ambiguous grouping: %d", r.Total)
	}
}

func TestRegistryConversationPageWithBackfill(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	source := SessionSource{"codex", "native", DigestTitle("test-account")}
	if _, err := e.SessionSourceCheckpoint(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	// 复现调查规模和同一毫秒的并列排序，仅使用合成 ID。
	_, err := e.db.Exec(`WITH RECURSIVE samples(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM samples WHERE n<1327)
 INSERT INTO session_registry(session_key,agent,entry,source_id,source_session,first_seen,last_seen,observed_at,
 historical,verified,revision,state,reason,generation)
 SELECT printf('key-%04d',n),'codex','native',?,printf('thread-%04d',n),1,2,2,n<=1269,1,
 CASE WHEN n>1320 THEN '' ELSE printf('revision-%04d',n) END,
 CASE WHEN n>1320 THEN 'awaiting_content' ELSE 'ready' END,'',1 FROM samples;
 INSERT INTO session_registration_bindings(registry_id,generation,scope,native_id,started_at,ended_at) SELECT id,1,?2,source_session,1,NULL FROM session_registry`, source.id(), source.Scope)
	if err != nil {
		t.Fatal(err)
	}
	pure := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "conversations"})
	if pure.Total != 51 || len(pure.Items) != 50 || pure.Next == nil {
		t.Fatal("pure native page")
	}
	sourceHost := SessionSource{"codex", "orca", DigestTitle("host")}
	row := SessionSighting{SessionID: "host", NativeID: "thread-1270", NativeScope: source.Scope, Revision: "later", Verified: true, State: "ready"}
	if err := e.ObserveSessions(t.Context(), sourceHost, []SessionSighting{row}, nil); err != nil {
		t.Fatal(err)
	}
	p := registryListRequest{View: "conversations"}
	first := call[registryList](t, e, "records.sessions.list", p)
	if first.Total != 51 || len(first.Items) != 50 || first.Next == nil || first.AttentionCount != 0 {
		t.Fatalf("page 1: total=%d shown=%d", first.Total, len(first.Items))
	}
	p.Before = first.Next
	last := call[registryList](t, e, "records.sessions.list", p)
	if last.Total != 51 || len(last.Items) != 1 || last.Next != nil || last.Items[0].FirstSeenAt != 1 || last.Items[0].SessionKey == first.Items[49].SessionKey {
		t.Fatal("page 2: lost the tied cursor")
	}
	detail := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": "key-1270"})
	if detail.Session.Entry != "orca" {
		t.Fatal("native alias lost")
	}
	for _, q := range []struct {
		view, query string
		total       int
	}{
		{"history", "", 1269}, {"observations", "", 7}, {"conversations", "thread-0001", 0}, {"history", "thread-0001", 1},
	} {
		result := call[registryList](t, e, "records.sessions.list", registryListRequest{View: q.view, Query: q.query})
		if result.Total != q.total {
			t.Errorf("view=%s total=%d want=%d", q.view, result.Total, q.total)
		}
	}
}

func TestRegistryEndedBindingIsNotAnAlias(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	scope := DigestTitle("account")
	for _, entry := range []string{"native", "orca"} {
		id := "thread"
		if entry == "orca" {
			id = "host"
		}
		source := SessionSource{"codex", entry, scope}
		item := SessionSighting{SessionID: id, NativeID: "thread", NativeScope: scope, Verified: true, State: "ready", Revision: "turn"}
		if err := e.ObserveSessions(t.Context(), source, []SessionSighting{item}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.Exec("UPDATE session_registration_bindings SET ended_at=42 WHERE registry_id IN (SELECT id FROM session_registry WHERE entry='native')"); err != nil {
		t.Fatal(err)
	}
	if got := call[registryList](t, e, "records.sessions.list", registryListRequest{}); got.Total != 2 {
		t.Fatal("ended native binding collapsed")
	}
}
