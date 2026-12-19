package desktop

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
)

func TestIdentityFailureBackoffAndReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		changed := make(chan struct{}, 1)
		key := "one"
		var runs atomic.Int32
		go runObserver(ctx, func() <-chan struct{} { return changed }, Observer{
			Select: func(context.Context) (string, error) { return key, nil },
			Run:    func(context.Context, string) error { runs.Add(1); return orcasync.ErrUnverifiedOrcaPeer },
		})
		synctest.Wait()
		for _, wait := range []time.Duration{3, 6, 12, 24, 48, 96, 96} {
			before := runs.Load()
			changed <- struct{}{}
			synctest.Wait()
			time.Sleep(wait*time.Second - time.Millisecond)
			synctest.Wait()
			if runs.Load() != before {
				t.Fatal("same key bypassed backoff", wait, runs.Load())
			}
			time.Sleep(time.Millisecond)
			synctest.Wait()
			if runs.Load() != before+1 {
				t.Fatal("missing retry", wait, runs.Load())
			}
		}
		key = "two"
		changed <- struct{}{}
		synctest.Wait()
		if runs.Load() != 9 {
			t.Fatal("new instance inherited old deadline", runs.Load())
		}
	})
}

func TestPumpStartupCommitAndLostSignalSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var calls atomic.Int32
		ingress := startIngress(ctx, Backend{InboxClaimDue: func(context.Context, int) ([]engine.InboxEntry, error) { calls.Add(1); return nil, nil }})
		defer ingress.stop()
		synctest.Wait()
		time.Sleep(29 * time.Second)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatal("idle polling", calls.Load())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if calls.Load() != 2 {
			t.Fatal("lost signal was not swept")
		}
		ingress.wakePump()
		synctest.Wait()
		if calls.Load() != 3 {
			t.Fatal("commit did not wake pump")
		}
	})
}

func TestLateBindingsSleepUntilEarliestJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := lateBindings{jobs: map[eventBindingKey]lateBinding{}}
		if l.nextDue() != nil {
			t.Fatal("idle timer")
		}
		for _, s := range []string{"a", "b"} {
			d := time.Minute
			if s == "b" {
				d = time.Second
			}
			key := eventBindingKey{session: s}
			l.jobs[key] = lateBinding{eventBindingKey: key, due: time.Now().Add(d), unresolved: unresolved{until: time.Now().Add(time.Hour)}}
		}
		start := time.Now()
		<-l.nextDue()
		if job, ok := l.take(time.Now()); !ok || job.session != "b" || time.Since(start) != time.Second {
			t.Fatal(job, ok)
		}
	})
}

func TestLostWakeAcrossProcesses(t *testing.T) {
	const revision = "019d2e30-dca9-7425-a382-000000000001"
	key := engine.InboxKey("codex", "fixture", revision, false)
	ctx := t.Context()
	if os.Getenv("ATM_TEST_CHILD_ENQUEUE") == "1" {
		if _, err := os.Stat("isolated-test-root"); err != nil {
			t.Fatal(err)
		}
		// A second Engine is intentionally locked out. Seed the committed row without notifying the pump.
		child, err := sql.Open("sqlite", "file:engine.sqlite3?mode=rw&_pragma=busy_timeout(2500)")
		if err != nil {
			t.Fatal(err)
		}
		defer child.Close()
		payload := map[string]any{"agent": "codex", "sessionId": "fixture", "surface": "cli", "revision": revision, "turnId": revision, "currentTitle": "", "turns": []any{}}
		wire, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UnixMilli()
		if _, err := child.ExecContext(ctx, `INSERT INTO event_inbox(idempotency_key,agent,session_id,payload_json,status,created_at,updated_at)
 VALUES(?,'codex','fixture',?,'received',?,?)`, key, string(wire), now, now); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := t.TempDir()
	core, err := engine.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	idle := make(chan struct{}, 1)
	applied := make(chan string, 2)
	var calls atomic.Int32
	ingress := startIngress(ctx, Backend{
		Enabled:      func(context.Context, string) (bool, error) { return true, nil },
		InboxEnqueue: core.EnqueueInbox, InboxRetry: core.MarkInboxRetry,
		InboxClaimDue: func(ctx context.Context, n int) ([]engine.InboxEntry, error) {
			rows, err := core.ClaimDueInbox(ctx, n)
			if err == nil && len(rows) == 0 {
				select {
				case idle <- struct{}{}:
				default:
				}
			}
			return rows, err
		},
		InboxUpdate: func(ctx context.Context, k, status, code string, retry bool) error {
			err := core.UpdateInbox(ctx, k, status, code, retry)
			if err == nil && status == engine.InboxApplied {
				applied <- k
			}
			return err
		},
		Engine: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			calls.Add(1)
			return core.Handle(ctx, method, params)
		},
	})
	defer ingress.stop()
	select {
	case <-idle:
	case <-time.After(5 * time.Second):
		t.Fatal("no startup scan")
	}
	if err := os.WriteFile(dir+"/isolated-test-root", nil, 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestLostWakeAcrossProcesses$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "ATM_TEST_CHILD_ENQUEUE=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", output, err)
	}
	select {
	case got := <-applied:
		if got != key {
			t.Fatal(got)
		}
	case <-time.After(45 * time.Second):
		t.Fatal("lost commit")
	}
	entry, dup, err := core.EnqueueInbox(ctx, key, "codex", "fixture", struct{}{})
	if err != nil || !dup || entry.Status != engine.InboxApplied || calls.Load() != 1 {
		t.Fatal(entry.Status, dup, calls.Load(), err)
	}
}
