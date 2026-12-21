package engine

import "testing"

func sharedFailedDelivery(t *testing.T, e *Engine) (nativeKey, hostKey string) {
	t.Helper()
	ctx := t.Context()
	scope := DigestTitle("source")
	native := SessionSource{"codex", "native", scope}
	host := SessionSource{"codex", "orca", DigestTitle("host")}
	h := SessionSighting{SessionID: "host-chat", NativeID: "native-thread", NativeScope: scope, Revision: "host-rev", Verified: true, State: "ready"}
	n := h
	n.SessionID, n.Revision = h.NativeID, "native-rev"
	queue := func(src SessionSource, item SessionSighting) (string, string) {
		t.Helper()
		if err := e.ObserveSessions(ctx, src, []SessionSighting{item}, nil); err != nil {
			t.Fatal(err)
		}
		started, err := e.StartRegistryRecovery(ctx, src, &item)
		if err != nil || !started {
			t.Fatal(started, err)
		}
		token, err := e.RegistryRecoveryToken(ctx, src, item)
		if err != nil {
			t.Fatal(err)
		}
		inbox, _, err := e.EnqueueInbox(ctx, "unused", src.Agent, h.NativeID, registrySubmission{
			Token: token, Revision: "turn", Hint: h.SessionID, Observed: &eventObservation{Scope: scope},
		})
		if err != nil {
			t.Fatal(err)
		}
		var key string
		if err := e.db.QueryRow("SELECT session_key FROM session_registry WHERE source_id=?", src.id()).Scan(&key); err != nil {
			t.Fatal(err)
		}
		return key, inbox.IdempotencyKey
	}
	hostKey, first := queue(host, h)
	nativeKey, second := queue(native, n)
	if first != second || first == "" {
		t.Fatal("expected the same inbox item")
	}
	for range 3 {
		if _, err := e.MarkInboxRetry(ctx, first, "external_forward_failed", "", "", "turn"); err != nil {
			t.Fatal(err)
		}
	}
	assertRegistryPhase(t, e, host, h, "delivery_failed")
	assertRegistryPhase(t, e, native, n, "delivery_failed")
	h.State, h.Reason, h.ManualTitle, h.Authoritative = "protected", "manual_lock", "用户固定名", true
	if err := e.ObserveSessions(ctx, host, []SessionSighting{h}, nil); err != nil {
		t.Fatal(err)
	}
	return nativeKey, hostKey
}

func TestRegistrySharedDeliveryFailure(t *testing.T) {
	dir := t.TempDir()
	e := engineAt(t, dir, nil)
	nativeKey, hostKey := sharedFailedDelivery(t, e)
	src := SessionSource{"codex", "native", DigestTitle("source")}
	if err := e.ObserveSessions(t.Context(), src, []SessionSighting{{SessionID: "earlier", State: "ready", Historical: true}}, nil); err != nil {
		t.Fatal(err)
	}
	check := func(row registryRecord) {
		t.Helper()
		if row.SessionKey != hostKey || !row.Locked || row.OrcaTitle != "用户固定名" || row.Reason != "ingress_failed" ||
			row.State != "failed" || row.InboxReason != "external_forward_failed" || row.RecoveryStatus != "delivery_failed" ||
			len(row.Attempts) != 0 || len(row.Actions) != 0 {
			t.Fatalf("missing lock or delivery evidence: %+v", row)
		}
	}
	for round := range 2 {
		if round == 1 {
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = engineAt(t, dir, nil)
		}
		for _, filter := range []registryListRequest{
			{View: "attention"}, {View: "locked"}, {View: "conversations"}, {View: "conversations", Source: src.id()},
			{Query: "native-rev"}, {Query: "host-rev"}, {Query: "native-thread"}, {Query: "host-chat"}, {Query: "用户固定名"},
		} {
			res := call[registryList](t, e, "records.sessions.list", filter)
			if res.Total != 1 || res.AttentionCount != 1 || len(res.Items) != 1 {
				t.Fatalf("filter %+v: total %d, attention %d", filter, res.Total, res.AttentionCount)
			}
			check(res.Items[0])
		}
		for _, key := range []string{nativeKey, hostKey} {
			row := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": key})
			check(row.Session)
			if len(row.Changes) != 0 || len(row.Attempts) != 0 || len(row.Bindings) != 1 || row.Bindings[0].NativeID != "native-thread" {
				t.Fatal("unexpected history")
			}
		}
		first := call[registryList](t, e, "records.sessions.list", registryListRequest{Limit: 1})
		last := call[registryList](t, e, "records.sessions.list", registryListRequest{Limit: 1, Before: first.Next})
		if first.Total != 2 || first.Next == nil || last.Total != 2 || last.Next != nil || first.Items[0].SessionKey == last.Items[0].SessionKey ||
			first.Items[0].Historical == last.Items[0].Historical {
			t.Fatal("pagination lost a distinct historical record")
		}
		var ops, failed, attempts int
		if err := e.db.QueryRow(`SELECT (SELECT count(*) FROM title_operations),
			(SELECT count(*) FROM session_recovery_attempts WHERE phase='delivery_failed'), (SELECT count(*) FROM attempts)`).
			Scan(&ops, &failed, &attempts); err != nil || ops != 0 || failed != 2 || attempts != 0 {
			t.Fatal("unexpected activity or lost evidence", ops, failed, attempts, err)
		}
	}
}

func TestRegistryDistinctDeliveryFailuresStaySeparate(t *testing.T) {
	for name, change := range map[string]string{
		"independent delivery": "UPDATE session_recovery_attempts SET inbox_key='other' WHERE session_id='native-thread'",
		"format error":         "UPDATE session_recovery_attempts SET phase='format_error' WHERE session_id='native-thread'",
		"missing host proof":   "DELETE FROM session_recovery_attempts WHERE session_id='host-chat'",
		"stale revision":       "UPDATE session_recovery_attempts SET revision='older' WHERE session_id='native-thread'",
		"stale generation":     "UPDATE session_recovery_attempts SET generation=2 WHERE session_id='host-chat'",
		"different account":    "UPDATE session_registration_bindings SET scope='other' WHERE registry_id IN (SELECT id FROM session_registry WHERE entry='native')",
		"foreign inbox":        "UPDATE event_inbox SET payload_json=json_object('sourceScope','other')",
	} {
		t.Run(name, func(t *testing.T) {
			e := engineAt(t, t.TempDir(), nil)
			nativeKey, _ := sharedFailedDelivery(t, e)
			if _, err := e.db.Exec(change); err != nil {
				t.Fatal(err)
			}
			rows := call[registryList](t, e, "records.sessions.list", registryListRequest{})
			if rows.Total < 2 {
				t.Fatal("independent issue hidden")
			}
			detail := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": nativeKey})
			if detail.Session.Entry != "native" || detail.Session.Locked || detail.Session.OrcaTitle != "" {
				t.Fatal("native failure inherited unrelated host lock")
			}
		})
	}
}
