package engine

import (
	"context"
	"errors"
	"testing"
)

func TestRegisterVerifiedChatBeforeFirstScan(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	ctx := t.Context()
	source := SessionSource{"codex", "orca", DigestTitle("isolated host")}
	row := SessionSighting{SessionID: "conversation", NativeID: "thread", NativeScope: DigestTitle("account"), State: "ready", Verified: true, Revision: "host-rev"}
	expectStale := func(item SessionSighting, at int64) {
		t.Helper()
		if err := e.RegisterVerifiedChat(ctx, source, item, at); !errors.Is(err, ErrRegistrationStale) {
			t.Fatalf("untrusted registration accepted: %v", err)
		}
	}
	expectStale(row, 0)
	page, err := e.SessionSourceCheckpoint(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	row.ObservedAt = page.StartedAt + 2
	at := page.StartedAt + 1
	expectStale(row, page.StartedAt)
	if err := e.RegisterVerifiedChat(ctx, source, row, at); err != nil {
		t.Fatal(err)
	}
	changed := row
	changed.NativeID = "new-thread"
	expectStale(changed, at)
	changed = row
	changed.NativeScope = DigestTitle("other account")
	expectStale(changed, at)
	if id, scope, generation, err := e.RegistryBinding(ctx, source, row.SessionID); err != nil || id != row.NativeID || scope != row.NativeScope || generation != 1 {
		t.Fatal(id, generation, err)
	}
	for _, state := range []string{"protected", "format_error", "identity_unverified", "cancelled", "failed"} {
		locked := row
		locked.State = state
		if err := e.ObserveSessions(ctx, source, []SessionSighting{locked}, nil); err != nil {
			t.Fatal(err)
		}
		expectStale(row, at)
	}
	if err := e.DisableSessionSource(ctx, source); err != nil {
		t.Fatal(err)
	}
	row.SessionID = "other"
	expectStale(row, at)
}

func TestOnlyConfirmedCurrentChatCanSuppressAProtectedEcho(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	e.syncer = func(ctx context.Context, _, before, desired string) error {
		intent, _ := OrcaChatSync(ctx)
		sent, err := SendOrcaChatWrite(ctx, intent.Target, before, "auto", "", false, func() error { return nil })
		if err != nil || !sent {
			t.Fatalf("send %t: %v", sent, err)
		}
		return ConfirmOrcaChatReply(ctx, intent.Target, desired, "manual", desired, false)
	}
	stageOrcaChat(t, e, "codex", OrcaChatForward)
	source := SessionSource{"codex", "orca", DigestTitle("host profile")}
	p := SessionSighting{SessionID: "host-chat", NativeID: event("new-turn", "").SessionID, NativeScope: DigestTitle("native account")}
	if e.ConfirmedChatTitle(t.Context(), source, p, goodTitle) {
		t.Fatal("unconfirmed title treated as owned")
	}
	if worked, err := e.processSync(); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if !e.ConfirmedChatTitle(t.Context(), source, p, goodTitle) || e.ConfirmedChatTitle(t.Context(), source, p, "different") {
		t.Fatal("title proof missing or reused")
	}
	other := p
	other.NativeScope = DigestTitle("different account")
	if e.ConfirmedChatTitle(t.Context(), source, other, goodTitle) {
		t.Fatal("ownership crossed account")
	}
	_, err := e.db.Exec(`INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,error_code,created_at,updated_at)
  VALUES('echo','codex',?,json_object('revision','new-turn','sourceScope',?),'skipped_protected','conditional_write_unavailable',?,?)`, p.NativeID, p.NativeScope, e.now().UnixMilli()+1, e.now().UnixMilli()+1)
	if err != nil {
		t.Fatal(err)
	}
	list := func() registryRecord {
		return call[registryList](t, e, "records.sessions.list", registryListRequest{View: "conversations"}).Items[0]
	}
	if r := list(); r.OrcaTitle != goodTitle || r.InboxReason != "" || r.State != "ready" {
		t.Fatalf("late echo hid successful write: %+v", r)
	}
	if _, err := e.db.Exec(`UPDATE session_registry SET revision='next-turn'`); err != nil {
		t.Fatal(err)
	}
	if r := list(); r.OrcaTitle != goodTitle || r.OrcaStatus == "synced" {
		t.Errorf("previous write lost or treated as current: %+v", r)
	}
	if _, err := e.db.Exec(`UPDATE event_inbox SET status='terminal_failed',error_code='external_forward_failed';UPDATE sessions SET protection_epoch=protection_epoch+1`); err != nil {
		t.Fatal(err)
	}
	if r := list(); r.State != "failed" || r.InboxReason != "external_forward_failed" {
		t.Fatal("failure was hidden")
	}
	if e.ConfirmedChatTitle(t.Context(), source, p, goodTitle) {
		t.Fatal("ownership survived protection change")
	}
}

func TestRegistryAGYConfirmedChangeSurvivesLaterTurn(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	e.syncer = func(ctx context.Context, _, before, desired string) error {
		intent, _ := OrcaChatSync(ctx)
		sent, err := SendOrcaChatWrite(ctx, intent.Target, before, "auto", "", false, func() error { return nil })
		if err != nil || !sent {
			t.Fatal(sent, err)
		}
		return ConfirmOrcaChatReply(ctx, intent.Target, desired, "manual", "", false)
	}
	stageOrcaChat(t, e, "antigravity", OrcaChatOnly)
	if worked, err := e.processSync(); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if _, err := e.db.Exec(`UPDATE session_registry SET revision='next-turn'`); err != nil {
		t.Fatal(err)
	}
	got := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "changes", Query: goodTitle})
	if got.Total != 1 || got.Items[0].OrcaTitle != goodTitle || got.Items[0].OrcaStatus == "synced" || got.Items[0].NativeStatus != "not_synced" {
		t.Fatal(got)
	}
	detail := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": got.Items[0].SessionKey})
	if len(detail.Changes) != 1 || detail.Changes[0].From != "Orca baseline" || detail.Changes[0].Title != goodTitle || detail.Changes[0].Side != "orca" {
		t.Fatal("missing confirmed host history", detail.Changes)
	}
}
