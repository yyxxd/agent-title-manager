package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestOrcaLaunchBoundary(t *testing.T) {
	for _, mode := range []string{"quota", "unsupported", "locked", "lost"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			e := engineAt(t, dir, nil)
			e.setSyncRetryDelays([]time.Duration{0})

			p := sessionRequest{"codex", "session-test", "new-turn", DigestTitle("native account")}
			check := func(want string) {
				t.Helper()
				if got, err := e.orcaClaimStatus(t.Context(), p); err != nil || got != want {
					t.Fatalf("status %q want %q err %v", got, want, err)
				}
			}
			var writes atomic.Int32
			send := func(ctx context.Context, _, before, title string) error {
				intent, _ := OrcaChatSync(ctx)
				sent, err := SendOrcaChatWrite(ctx, intent.Target, before, "auto", intent.NativeBefore, false, func() error {
					writes.Add(1)
					if mode == "lost" {
						return ErrSyncReadPending
					}
					return nil
				})
				if err != nil || !sent {
					return err
				}
				return ConfirmOrcaChatReply(ctx, intent.Target, title, "manual", title, false)
			}
			e.syncer = func(ctx context.Context, id, before, title string) error {
				switch mode {
				case "unsupported":
					return ErrOrcaJobUnsupported
				case "lost":
					return send(ctx, id, before, title)
				default:
					return ErrOrcaJobQuota
				}
			}
			stageOrcaChat(t, e, "codex", OrcaChatForward)
			check("pending")
			other := p
			other.SourceScope = DigestTitle("different")
			if got, err := e.orcaClaimStatus(t.Context(), other); err != nil || got != "" {
				t.Fatal(got, err)
			}
			key := func() string {
				var k string
				if err := e.db.QueryRow("SELECT op_id||write_token FROM title_operations WHERE surface='orca'").Scan(&k); err != nil {
					t.Fatal(err)
				}
				return k
			}
			original := key()
			if worked, err := e.processSync(); !worked || err != nil {
				t.Fatal(worked, err)
			}
			var started bool
			var code string
			if err := e.db.QueryRow("SELECT write_started,error_code FROM title_operations WHERE surface='orca'").Scan(&started, &code); err != nil || started != (mode == "lost") {
				t.Fatal(started, err)
			}
			switch mode {
			case "unsupported":
				if code != ErrOrcaJobUnsupported.Error() || latest(t, e).SyncStatus != "failed" {
					t.Fatal(code)
				}
			case "lost":
				check("readback_pending")
			default:
				if code != ErrOrcaJobQuota.Error() {
					t.Fatal(code)
				}
				check("pending")
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = engineAt(t, dir, nil)
			if mode == "locked" {
				if _, err := e.db.Exec("UPDATE sessions SET manual=1,protection_epoch=protection_epoch+1"); err != nil {
					t.Fatal(err)
				}
				check("locked")
			}
			e.syncer = send
			done := make(chan error, 2)
			for range 2 {
				go func() { _, err := e.processSync(); done <- err }()
			}
			for range 2 {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			if key() != original {
				t.Fatal("changed operation or binding generation")
			}
			var want int32
			switch mode {
			case "quota":
				want = 1
				if latest(t, e).SyncStatus != "synced" {
					t.Fatal(latest(t, e))
				}
			case "lost":
				want = 1
				check("readback_pending")
			}
			if writes.Load() != want {
				t.Fatalf("writes %d want %d", writes.Load(), want)
			}
		})
	}
}

func TestInboxPendingSeparatesAccountAndRevision(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	a, b := DigestTitle("account A"), DigestTitle("account B")
	p := event("turn", "")
	epoch := int64(1)
	enqueue := func(scope string, duplicate bool) {
		t.Helper()
		p.Observation = &eventObservation{Version: "fixture", Scope: scope}
		key := observationInboxKey(p.Agent, p.SessionID, p.Revision, false, p.Observation, &epoch)
		if _, dup, err := e.EnqueueInbox(t.Context(), key, p.Agent, p.SessionID, p); err != nil || dup != duplicate {
			t.Fatal(err, dup)
		}
	}
	check := func(scope, revision string, want bool) {
		t.Helper()
		got, err := e.InboxPending(WithInboxScope(t.Context(), scope), p.Agent, p.SessionID, revision)
		if err != nil || got != want {
			t.Fatalf("pending=%v want=%v err=%v", got, want, err)
		}
	}
	enqueue(a, false)
	check(a, "turn", true)
	check(b, "turn", false)
	check("", "turn", false)
	check(a, "other", false)
	enqueue(b, false)
	enqueue(a, true)
	check(b, "turn", true)
}

func TestClaimStatusRetiredBinding(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	e.syncer = func(context.Context, string, string, string) error { return ErrSyncStale }
	stageOrcaChat(t, e, "codex", OrcaChatForward)
	p := sessionRequest{"codex", "session-test", "new-turn", DigestTitle("native account")}
	if got, err := e.orcaClaimStatus(t.Context(), p); err != nil || got != "pending" {
		t.Fatal(got, err)
	}
	if _, err := e.db.Exec("UPDATE session_registration_bindings SET ended_at=1 WHERE ended_at IS NULL"); err != nil {
		t.Fatal(err)
	}
	if got, err := e.orcaClaimStatus(t.Context(), p); err != nil || got != "" {
		t.Fatal("retired instance matched", got, err)
	}
}
