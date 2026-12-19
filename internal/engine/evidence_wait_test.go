package engine

import (
	"encoding/json"
	"testing"
	"time"
)

func TestMissingWriterIsNotManualLock(t *testing.T) {
	e, calls := chatTestEngine(t)
	p, b := chatFixture(t, e, "antigravity", "weak", "A")
	weak := b
	weak.Writer = ""
	submitProven(t, e, p, weak)
	got, err := e.claimScoped(t.Context(), claimRequest{Agent: p.Agent, SessionID: p.SessionID, Revision: p.Revision}, p.SourceScope)
	if err != nil || got.Status != "evidence_pending" {
		t.Fatalf("missing writer became terminal: %+v %v", got, err)
	}
	submitProven(t, e, p, b)
	submitProven(t, e, p, b)
	assertRecoveredChatReceipt(t, e, p, b)
	if calls.Load() != 1 {
		t.Fatal("duplicate model generation", calls.Load())
	}
}

func TestRegistryLeaseRejectsOldBindingCompletion(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	ctx := t.Context()
	src := SessionSource{"codex", "orca", DigestTitle("host")}
	item := SessionSighting{SessionID: "host", NativeID: "old", NativeScope: DigestTitle("account"), Revision: "rev", Verified: true, State: "ready"}
	start := func(x SessionSighting) SessionSighting {
		if err := e.ObserveSessions(ctx, src, []SessionSighting{x}, nil); err != nil {
			t.Fatal(err)
		}
		if ok, err := e.StartRegistryRecovery(ctx, src, &x); err != nil || !ok {
			t.Fatal(ok, err)
		}
		return x
	}
	item = start(item)
	newer := item
	newer.NativeID = "new"
	newer.PreviousGeneration = 1
	newer = start(newer)
	rebound := newer
	rebound.NativeID = item.NativeID
	rebound.PreviousGeneration = 2
	start(rebound)
	if _, err := e.RegistryRecoveryToken(ctx, src, item); err == nil {
		t.Fatal("old reader obtained the replacement token")
	}
	if err := e.FinishRegistryRecovery(ctx, src, item, true); err != nil {
		t.Fatal(err)
	}
	var phase string
	if err := e.db.QueryRow("SELECT phase FROM session_recovery_attempts").Scan(&phase); err != nil || phase != "reading" {
		t.Fatal(phase, err)
	}
}

func TestProtectedHookWithLiveRegistryProof(t *testing.T) {
	for _, agent := range []string{"codex", "claude"} {
		t.Run(agent, func(t *testing.T) {
			e, calls := chatTestEngine(t)
			p, b := chatFixture(t, e, agent, "hook", "A")
			ctx := t.Context()
			wire, _ := json.Marshal(p)
			var m map[string]any
			_ = json.Unmarshal(wire, &m)
			m["hostSessionHint"] = p.OrcaID
			// Real Codex and Claude hooks omit nativeHandle. The resolver must prove it.
			for _, field := range []string{"orcaSessionId", "orcaNativeHandle", "orcaTitle", "orcaTitleOrigin", "sessionKind"} {
				delete(m, field)
			}
			entry, _, err := e.EnqueueInbox(ctx, "hook", agent, p.SessionID, m)
			if err != nil {
				t.Fatal(err)
			}
			p.IngressKey = entry.IdempotencyKey
			weak := b
			weak.Writer = ""
			submitProven(t, e, p, weak)
			if _, err := e.db.Exec("UPDATE event_inbox SET next_retry_at=1 WHERE next_retry_at IS NOT NULL"); err != nil {
				t.Fatal(err)
			}
			claimed, err := e.ClaimDueInbox(ctx, 1)
			if err != nil || len(claimed) != 1 || claimed[0].Status != InboxSkippedProtected {
				t.Fatalf("durable probe missing: %+v %v", claimed, err)
			}
			if duplicate, err := e.ClaimDueInbox(ctx, 1); err != nil || len(duplicate) != 0 {
				t.Fatal(duplicate, err)
			}
			submitProven(t, e, p, weak)
			if calls.Load() != 0 {
				t.Fatal("weak retry wrote")
			}
			submitProven(t, e, p, b)
			submitProven(t, e, p, b)
			assertRecoveredChatReceipt(t, e, p, b)
			if calls.Load() != 1 {
				t.Fatal("duplicate model generation", calls.Load())
			}
		})
	}
}

func TestIdleSyncWaitUsesDueOrSweep(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	if got := e.syncWait(); got < 15*time.Second {
		t.Fatal(got)
	}
}

func assertRecoveredChatReceipt(t *testing.T, e *Engine, p submission, b OrcaIngressEvidence) {
	t.Helper()
	eventually(t, func() bool { return revisionRecord(t, e, p.Revision).Status == "orca_candidate" })
	if ok, err := e.processSync(); err != nil || !ok {
		t.Fatal("missing write", ok, err)
	}
	source := SessionSource{p.Agent, "orca", b.RegistryScope}
	item := SessionSighting{SessionID: p.OrcaID, NativeID: p.SessionID, NativeScope: p.SourceScope}
	if !e.ConfirmedChatTitle(t.Context(), source, item, goodTitle) {
		t.Fatal("no verified final receipt")
	}
	item.NativeScope = DigestTitle("different account")
	if e.ConfirmedChatTitle(t.Context(), source, item, goodTitle) {
		t.Fatal("receipt escaped the account")
	}
	if ok, err := e.processSync(); err != nil || ok {
		t.Fatal("duplicate delivery", ok, err)
	}
}

func TestConcurrentRecoveryCompletionAfterReclaim(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	ctx := t.Context()
	src := SessionSource{"claude", "orca", DigestTitle("host")}
	item := SessionSighting{SessionID: "host", NativeID: "old", NativeScope: DigestTitle("account"), Revision: "rev", Verified: true, State: "ready"}
	if err := e.ObserveSessions(ctx, src, []SessionSighting{item}, nil); err != nil {
		t.Fatal(err)
	}
	start := func() {
		if ok, err := e.StartRegistryRecovery(ctx, src, &item); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	start()
	old := item
	release := make(chan struct{})
	result := make(chan error, 2)
	go func() { <-release; result <- e.FinishRegistryRecovery(ctx, src, old, true) }()
	go func() { <-release; result <- e.ReportRegistryRecoveryFormat(ctx, src, old) }()
	if _, err := e.db.Exec("UPDATE session_recovery_attempts SET due=0"); err != nil {
		t.Fatal(err)
	}
	start()
	close(release)
	for range 2 {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	var phase string
	if err := e.db.QueryRow("SELECT phase FROM session_recovery_attempts").Scan(&phase); err != nil || phase != "reading" {
		t.Fatal(phase, err)
	}
	if err := e.FinishRegistryRecovery(ctx, src, item, true); err != nil {
		t.Fatal(err)
	}
	if err := e.db.QueryRow("SELECT phase FROM session_recovery_attempts").Scan(&phase); err != nil || phase != "kept" {
		t.Fatal(phase, err)
	}
}

func (f *followUpFixture) confirmed(t *testing.T, title string) bool {
	source := SessionSource{f.p.Agent, "orca", f.b.RegistryScope}
	item := SessionSighting{SessionID: f.p.OrcaID, NativeID: f.p.SessionID, NativeScope: f.b.Scope}
	return (f.b.Writer != OrcaChatForward || f.native == title) && f.e.ConfirmedChatTitle(t.Context(), source, item, title)
}

func TestClaudeFollowUpLeavesNamesakeUntouched(t *testing.T) {
	f := newFollowUpFixture(t, "claude")
	other, b := chatFixture(t, f.e, "claude", "namesake", "B")
	held := f.host
	other.OrcaTitle, other.OrcaOrigin, other.CurrentTitle, other.TitleOrigin = &held, "manual", held, "unknown"
	b.NativeBaseline = held
	b.TargetIdentity = DigestTitle("process") + "." + DigestTitle("other-workspace")
	ctx := t.Context()
	got, err := f.e.submit(WithOrcaIngressBinding(ctx, b), other)
	if err != nil || got.Status != InboxSkippedProtected {
		t.Fatal(got, err)
	}
	f.run(t, "another topic", "💬 光纤｜信号传输")
	if ok, err := f.e.processSync(); err != nil || ok {
		t.Fatal(ok, err)
	}
	var writes int
	if err := f.e.db.QueryRow("SELECT count(*) FROM title_operations WHERE write_started=1 AND session_id<>?", f.p.SessionID).Scan(&writes); err != nil || writes != 0 || f.sends.Load() != 2 || f.calls.Load() != 2 {
		t.Fatal(writes, f.sends.Load(), f.calls.Load(), err)
	}
}
