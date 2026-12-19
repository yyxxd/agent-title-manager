package engine

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

func chatFixture(t *testing.T, e *Engine, agent, label, account string) (submission, OrcaIngressEvidence) {
	t.Helper()
	p := event("turn-"+label, "")
	p.Agent, p.SessionID, p.OrcaID, p.Project, p.OrcaOrigin = agent, "native-"+label, "chat-"+label, `D:\project`, "auto"
	p.OrcaNativeHandle = p.SessionID
	old := "自动占位"
	p.OrcaTitle = &old
	p.SourceScope = DigestTitle(account)
	source := SessionSource{agent, "orca", DigestTitle("host")}
	b := OrcaIngressEvidence{Agent: agent, SessionID: p.SessionID, Revision: p.Revision, Scope: p.SourceScope, OrcaID: p.OrcaID, NativeHandle: p.SessionID, Surface: "chat", TargetIdentity: "pinned-" + label, Instance: "verified", Writer: OrcaChatForward, HostRevision: "host-" + label, RegistryScope: source.Scope}
	if agent == "antigravity" {
		b.Writer = OrcaChatOnly
	}
	if err := e.ObserveSessions(t.Context(), source, []SessionSighting{{SessionID: p.OrcaID, NativeID: p.SessionID, NativeScope: p.SourceScope, Revision: b.HostRevision, State: "ready", Verified: true}}, nil); err != nil {
		t.Fatal(err)
	}
	state := call[titleEligibility](t, e, "event.eligibility", sessionRequest{agent, p.SessionID, p.Revision, p.SourceScope})
	p.Observation = &eventObservation{Scope: p.SourceScope, Version: *state.ObservationVersion}
	p.ProtectionEpoch = &state.Epoch
	return p, b
}

func chatTestEngine(t *testing.T) (*Engine, *atomic.Int32) {
	t.Helper()
	e := engineAt(t, t.TempDir(), nil)
	e.syncer = func(ctx context.Context, _, before, desired string) error {
		b, _ := OrcaChatSync(ctx)
		sent, err := SendOrcaChatWrite(ctx, b.Target, before, "auto", "", false, func() error { return nil })
		if err != nil || !sent {
			t.Fatal(sent, err)
		}
		native := desired
		if b.Writer == OrcaChatOnly {
			native = ""
		}
		return ConfirmOrcaChatReply(ctx, b.Target, desired, "manual", native, false)
	}
	var calls atomic.Int32
	e.generate = func(_ context.Context, _ attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
		}
		calls.Add(1)
		return modelResult{status: "completed", decision: decision{Action: "rename", Title: goodTitle}}
	}
	return e, &calls
}

func submitProven(t *testing.T, e *Engine, p submission, b OrcaIngressEvidence) {
	t.Helper()
	if got, err := e.submit(WithOrcaIngressBinding(t.Context(), b), p); err != nil || !got.Accepted {
		t.Fatalf("submit: %+v %v", got, err)
	}
}

func TestChatScopedCollision(t *testing.T) {
	e, calls := chatTestEngine(t)
	p, b := chatFixture(t, e, "codex", "one", "A")
	q, c := chatFixture(t, e, "codex", "two", "A")
	r, d := chatFixture(t, e, "codex", "three", "B")
	// Hold both generated names in the reservation phase before either send.
	submitProven(t, e, p, b)
	submitProven(t, e, q, c)
	submitProven(t, e, p, b)
	eventually(t, func() bool {
		var n int
		return e.db.QueryRow("select count(*) from events where status in ('kept','orca_candidate')").Scan(&n) == nil && n == 2
	})
	names := func() map[string]int {
		rows, err := e.db.Query("select title,count(*) from events where status='orca_candidate' group by title")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		seen := map[string]int{}
		for rows.Next() {
			var name string
			var count int
			if err := rows.Scan(&name, &count); err != nil {
				t.Fatal(err)
			}
			seen[name] = count
		}
		return seen
	}
	if v := names(); v[goodTitle] != 1 || v[goodTitle+" 2"] != 1 {
		t.Errorf("reserved %v", v)
	}
	for range 2 {
		if ok, err := e.processSync(); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	submitProven(t, e, r, d)
	s, f := chatFixture(t, e, "codex", "four", "A")
	submitProven(t, e, s, f)
	eventually(t, func() bool {
		var n int
		return e.db.QueryRow("select count(*) from events where status in ('kept','orca_candidate')").Scan(&n) == nil && n == 2
	})
	if v := names(); v[goodTitle] != 1 || v[goodTitle+" 3"] != 1 {
		t.Errorf("committed/cross account %v", v)
	}
	if calls.Load() != 4 {
		t.Errorf("duplicate model calls %d", calls.Load())
	}
}

func TestChatReverifiedAfterFirstProtection(t *testing.T) {
	e, calls := chatTestEngine(t)
	p, b := chatFixture(t, e, "antigravity", "waiting", "A")
	weak := b
	weak.Writer = ""
	submitProven(t, e, p, weak)
	submitProven(t, e, p, weak)
	if calls.Load() != 0 {
		t.Fatal("weak proof generated a title")
	}
	submitProven(t, e, p, b)
	eventually(t, func() bool { return calls.Load() == 1 })
}

func TestChatRecoveryRegistrationGuard(t *testing.T) {
	e, _ := chatTestEngine(t)
	p, b := chatFixture(t, e, "codex", "waiting", "A")
	source := SessionSource{"codex", "orca", b.RegistryScope}
	item := SessionSighting{SessionID: p.OrcaID, NativeID: p.SessionID, NativeScope: p.SourceScope, Revision: b.HostRevision, State: "ready", Verified: true}
	if ok, err := e.StartRegistryRecovery(t.Context(), source, &item); err != nil || !ok {
		t.Fatal(ok, err)
	}
	token, err := e.RegistryRecoveryToken(t.Context(), source, item)
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(p)
	var m map[string]any
	_ = json.Unmarshal(wire, &m)
	m["recoveryToken"], m["hostSessionHint"] = token, p.OrcaID
	entry, _, err := e.EnqueueInbox(t.Context(), "unused", p.Agent, p.SessionID, m)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := e.MarkInboxRetry(t.Context(), entry.IdempotencyKey, "external_forward_failed", "", "", p.Revision); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.Exec("update event_inbox set updated_at=?", time.Now().Add(-time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.StartRegistryRecovery(t.Context(), source, &item); err != nil || ok {
		t.Fatal("ordinary scan retried a terminal result", err)
	}
	if ok, err := e.RecheckCodexChat(t.Context(), b, *p.OrcaTitle, "project"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	eventually(t, func() bool { return revisionRecord(t, e, p.Revision).Status == "orca_candidate" })
}

func TestChatRegistryObservationDuringReadback(t *testing.T) {
	for _, tc := range []struct {
		name           string
		reply, changed bool
		want           string
	}{
		{"reply", true, false, "synced"}, {"lost reply", false, false, "readback_required"}, {"manual", true, true, "readback_required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := chatTestEngine(t)
			e.setSyncRetryDelays(nil)
			p, b := chatFixture(t, e, "antigravity", "reading", "A")
			sends := 0
			e.syncer = func(ctx context.Context, _, before, desired string) error {
				sent, err := SendOrcaChatWrite(ctx, b.TargetIdentity, before, "auto", "", false, func() error { sends++; return nil })
				if !sent || err != nil {
					t.Fatal(sent, err)
				}
				source := SessionSource{p.Agent, "orca", b.RegistryScope}
				name := desired
				if tc.changed {
					name = "手动更改"
				}
				err = e.ObserveSessions(ctx, source, []SessionSighting{{SessionID: p.OrcaID, NativeID: p.SessionID, NativeScope: b.Scope, Revision: b.HostRevision, Verified: true, State: "protected", Reason: "manual_lock", Authoritative: true, ManualTitle: name}}, nil)
				if err != nil {
					t.Fatal(err)
				}
				if !tc.reply {
					return ErrSyncReadPending
				}
				return ConfirmOrcaChatReply(ctx, b.TargetIdentity, name, "manual", "", false)
			}
			submitProven(t, e, p, b)
			eventually(t, func() bool { return revisionRecord(t, e, p.Revision).Status == "orca_candidate" })
			if ok, err := e.processSync(); err != nil || !ok {
				t.Fatal(ok, err)
			}
			if got := latest(t, e); got.SyncStatus != tc.want || sends != 1 {
				t.Fatalf("sync %q sends %d", got.SyncStatus, sends)
			}
		})
	}
}
