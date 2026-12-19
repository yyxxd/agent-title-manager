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
	if r := list(); r.OrcaTitle != goodTitle || r.OrcaStatus == "synced" || r.PriorOrcaWrite {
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

func TestProtectedChatAfterConfirmedWrite(t *testing.T) {
	for _, agent := range []string{"codex", "antigravity"} {
		for _, prompt := range []string{"构建路径还需要哪些权限？", "换个话题，请解释月食的成因。"} {
			t.Run(agent+"/"+prompt, func(t *testing.T) {
				e, calls := chatTestEngine(t)
				p, b := chatFixture(t, e, agent, "one", "A")
				submitProven(t, e, p, b)
				if got := waitChatDecision(t, e, p); got.Status != "orca_candidate" {
					t.Fatal(got)
				}
				if ok, err := e.processSync(); !ok || err != nil {
					t.Fatal(ok, err)
				}
				list := func() registryRecord {
					t.Helper()
					rows := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "conversations"})
					if rows.Total != 1 {
						t.Fatal(rows)
					}
					return rows.Items[0]
				}
				first := list()
				if first.OrcaStatus != "synced" || first.PriorOrcaWrite || first.OrcaTitle != goodTitle {
					t.Fatal(first)
				}
				// Orca 将第一次写入标作 user。即使标题相同，也没有第二次写入的授权。
				source := SessionSource{agent, "orca", b.RegistryScope}
				b.Writer, b.Revision, b.HostRevision = "", "follow-up", "host-follow-up"
				sighting := SessionSighting{SessionID: b.OrcaID, NativeID: b.SessionID, NativeScope: b.Scope, Revision: b.HostRevision, State: "ready", Verified: true}
				if err := e.ObserveSessions(t.Context(), source, []SessionSighting{sighting}, nil); err != nil {
					t.Fatal(err)
				}
				state := call[titleEligibility](t, e, "event.eligibility", sessionRequest{agent, p.SessionID, b.Revision, b.Scope})
				p.Observation.Version, p.ProtectionEpoch = *state.ObservationVersion, &state.Epoch
				p.Revision, p.CurrentTitle, p.TitleOrigin = b.Revision, first.Title, "unknown"
				p.OrcaTitle, p.OrcaOrigin, p.TurnCount = &first.OrcaTitle, "manual", 2
				p.Turns = append(p.Turns, turn{"user", prompt}, turn{"assistant", "说明如下"})
				got, err := e.submit(WithOrcaIngressBinding(t.Context(), b), p)
				if err != nil || got.Status != InboxSkippedProtected {
					t.Fatal(got, err)
				}
				detail := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": first.SessionKey})
				for _, r := range []registryRecord{list(), detail.Session} {
					if !r.PriorOrcaWrite || r.State != "protected" || r.Reason != "ingress_protected" ||
						r.OrcaStatus != "unobserved" || r.InboxReason != orcaWriterUnverified || r.Locked ||
						r.EventID != first.EventID || r.OrcaTitle != first.OrcaTitle || len(r.Actions) != 0 {
						t.Errorf("protected turn confused with previous write: %+v", r)
					}
				}
				if worked, err := e.processSync(); worked || err != nil || calls.Load() != 1 || len(detail.Changes) != 1 {
					t.Fatal(worked, err, calls.Load(), detail.Changes)
				}
			})
		}
	}
}

// A detail scan must release its binding cursor before reading the history on
// the same SQLite transaction. This is especially important under -race where
// the settlement observer can be scanning the same database concurrently.
func TestRegistrySessionDetailReleasesBindingCursor(t *testing.T) {
	e, _ := chatTestEngine(t)
	p, b := chatFixture(t, e, "antigravity", "cursor", "A")
	submitProven(t, e, p, b)
	if got := waitChatDecision(t, e, p); got.Status != "orca_candidate" {
		t.Fatal(got)
	}
	if worked, err := e.processSync(); !worked || err != nil {
		t.Fatal(worked, err)
	}
	list := call[registryList](t, e, "records.sessions.list", registryListRequest{View: "conversations"})
	if list.Total != 1 {
		t.Fatal(list)
	}
	for range 20 {
		detail := call[registryDetail](t, e, "records.sessions.detail", map[string]string{"sessionKey": list.Items[0].SessionKey})
		if detail.Session.EventID != list.Items[0].EventID || len(detail.Changes) == 0 {
			t.Fatalf("detail lost history: %+v", detail)
		}
	}
}
