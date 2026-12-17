package engine

import (
	"context"
	"testing"
)

func TestUnconfirmedChatEchoIsNotAManualLock(t *testing.T) {
	dir := t.TempDir()
	e := engineAt(t, dir, nil)
	e.setSyncRetryDelays(nil)
	sends := 0
	e.syncer = func(ctx context.Context, _, before, _ string) error {
		intent, _ := OrcaChatSync(ctx)
		_, err := SendOrcaChatWrite(ctx, intent.Target, before, "auto", "", false, func() error { sends++; return ErrSyncReadPending })
		return err
	}
	stageOrcaChat(t, e, "codex", OrcaChatForward)
	if worked, err := e.processSync(); !worked || err != nil {
		t.Fatal(worked, err)
	}
	src := SessionSource{"codex", "orca", DigestTitle("host profile")}
	seen := SessionSighting{SessionID: "host-chat", NativeID: event("new-turn", "").SessionID, NativeScope: DigestTitle("native account"), Verified: true, Authoritative: true, State: "protected", Reason: "manual_lock", ManualTitle: goodTitle}
	check := func(wantLock bool) {
		t.Helper()
		list := call[registryList](t, e, "records.sessions.list", registryListRequest{Source: src.id()})
		if list.Total != 1 {
			t.Fatal(list)
		}
		row := list.Items[0]
		detail := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": row.SessionKey})
		if row.Locked != wantLock || detail.Session.Locked != wantLock || len(row.Actions) != 0 || len(detail.Session.Actions) != 0 || len(detail.Changes) != 0 || row.OrcaTitle != seen.ManualTitle {
			t.Fatalf("wrong pending/lock projection: %+v", row)
		}
		if !wantLock && (row.OrcaStatus != "readback_required" || detail.Session.OrcaStatus != row.OrcaStatus || row.Reason == "manual_lock" || e.ConfirmedChatTitle(t.Context(), src, seen, goodTitle)) {
			t.Fatal(row)
		}
		if got := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "locked"}); (got.Total == 1) != wantLock {
			t.Fatal(got)
		}
	}
	if err := e.ObserveSessions(t.Context(), src, []SessionSighting{seen}, nil); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = engineAt(t, dir, nil)
	check(false)
	if worked, err := e.processSync(); worked || err != nil || sends != 1 {
		t.Fatal(worked, err, sends)
	}
	seen.ManualTitle = "separate manual edit"
	if err := e.ObserveSessions(t.Context(), src, []SessionSighting{seen}, nil); err != nil {
		t.Fatal(err)
	}
	check(true)
}
