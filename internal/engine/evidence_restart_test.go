package engine

import (
	"encoding/json"
	"testing"
	"time"
)

func TestVerifiedChatReopensUnsubmittedDoneOnce(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	ctx := t.Context()
	source := SessionSource{"codex", "orca", DigestTitle("host")}
	page, err := e.SessionSourceCheckpoint(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	item := SessionSighting{SessionID: "chat", NativeID: "thread", NativeScope: DigestTitle("scope"), Revision: "host", Verified: true, State: "ready", ObservedAt: page.StartedAt + 2}
	if err := e.ObserveSessions(ctx, source, []SessionSighting{item}, nil); err != nil {
		t.Fatal(err)
	}
	for n := range 2 {
		if ok, err := e.StartRegistryRecovery(ctx, source, &item); err != nil || !ok {
			t.Fatal(n, ok, err)
		}
		if err := e.FinishRegistryRecovery(ctx, source, item, true); err != nil {
			t.Fatal(err)
		}
		if ok, err := e.StartRegistryRecovery(ctx, source, &item); err != nil || ok {
			t.Fatal("done was lost", ok, err)
		}
		if err := e.RegisterVerifiedChat(ctx, source, item, page.StartedAt+1); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := e.StartRegistryRecovery(ctx, source, &item); err != nil || ok {
		t.Fatal("duplicate evidence reopened the reader", ok, err)
	}
}

func TestHookProbeDeadlineRestartAndEvidenceWake(t *testing.T) {
	t.Run("never-probed", func(t *testing.T) { checkProbeRestart(t, 0) })
	t.Run("already-probed", func(t *testing.T) { checkProbeRestart(t, 1) })
}

func checkProbeRestart(t *testing.T, attempts int) {
	dir := t.TempDir()
	e := engineAt(t, dir, nil)
	ctx := t.Context()
	p, b := chatFixture(t, e, "codex", "wait", "A")
	source := SessionSource{"codex", "orca", b.RegistryScope}
	page, err := e.SessionSourceCheckpoint(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(p)
	var m map[string]any
	_ = json.Unmarshal(wire, &m)
	m["hostSessionHint"] = p.OrcaID
	delete(m, "orcaSessionId")
	entry, _, err := e.EnqueueInbox(ctx, "hook", p.Agent, p.SessionID, m)
	if err != nil {
		t.Fatal(err)
	}
	p.IngressKey = entry.IdempotencyKey
	weak := b
	weak.Writer = ""
	submitProven(t, e, p, weak)
	// Simulate a pre-upgrade protected row with no scheduled probe.
	if _, err := e.db.Exec("UPDATE event_inbox SET next_retry_at=NULL,attempts=?", attempts); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = engineAt(t, dir, nil)
	e.cancel()
	e.wg.Wait()
	now := time.Now()
	e.setTestClock(func() time.Time { return now })
	if err := e.RecoverProcessingInbox(ctx); err != nil {
		t.Fatal(err)
	}
	check := func(count int, delay time.Duration) {
		t.Helper()
		var wait time.Duration
		entries, err := e.ClaimDueInbox(WithInboxSchedule(ctx, &wait), 1)
		if err != nil || len(entries) != count || wait != delay {
			t.Fatalf("entries=%d wait=%v expected=%d,%v err=%v", len(entries), wait, count, delay, err)
		}
	}
	delays := []time.Duration{8, 30, 120}
	delays = delays[attempts:]
	check(1, delays[0]*time.Second)
	if err := e.RecoverProcessingInbox(ctx); err != nil {
		t.Fatal(err)
	}
	check(0, delays[0]*time.Second)
	for _, delay := range delays {
		now = now.Add(delay * time.Second)
		check(1, 30*time.Second)
	}
	item := SessionSighting{SessionID: p.OrcaID, NativeID: p.SessionID, NativeScope: b.Scope, Revision: b.HostRevision, State: "ready", Verified: true, ObservedAt: page.StartedAt + 2}
	for n := range 2 {
		if err := e.RegisterVerifiedChat(ctx, source, item, page.StartedAt+1); err != nil {
			t.Fatal(err)
		}
		check(1-n, 30*time.Second)
	}
	if _, err := e.db.Exec("INSERT INTO sessions(agent,session_id,revision,title,manual,protection_reason) VALUES(?,?,?,'user',1,'manual_locked')", p.Agent, p.SessionID, p.Revision); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Minute)
	check(0, 30*time.Second)
}
