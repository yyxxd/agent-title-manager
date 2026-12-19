package desktop

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
)

func TestLateBindingRecoveryBeforeExpiry(t *testing.T) {
	for _, scenario := range []string{"available", "expired", "scope-changed", "replaced", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				key := eventBindingKey{"codex", "thread", "turn", "scope"}
				probes, attached := 0, 0
				var final time.Duration
				var l *lateBindings
				backend := Backend{OrcaEnabled: func(context.Context, string) bool { return true },
					RetryBinding: func(ctx context.Context, _, _, _, _ string) (orcasync.Binding, bool) {
						probes++
						final = time.Since(start)
						if time.Since(start) < 580*time.Second || scenario == "missing" {
							return orcasync.Binding{}, false
						}
						if scenario == "expired" {
							time.Sleep(25 * time.Second)
						}
						if scenario == "replaced" {
							l.mu.Lock()
							delete(l.jobs, key)
							delete(l.items, key)
							l.mu.Unlock()
						}
						return orcasync.Binding{ID: "host", Handle: "thread", Origin: "auto"}, true
					},
					BindingMatchesScope: func(context.Context, string, string, orcasync.Binding, string) bool {
						return scenario != "scope-changed"
					},
					AttachBinding: func(_ context.Context, b engine.ConfirmedBinding) error {
						if b.ID != "confirmed" || b.OrcaID != "host" || b.SourceScope != "scope" || time.Since(start) >= 10*time.Minute {
							t.Error("invalid attachment", b)
						}
						attached++
						return nil
					}}
				l = startLateBindings(t.Context(), backend)
				defer l.stop()
				l.mu.Lock()
				l.items[key] = unresolved{handle: "thread", until: start.Add(10 * time.Minute)}
				l.mu.Unlock()
				l.enqueue("codex", "thread", "turn", "turn", "confirmed", "title", "scope")
				time.Sleep(12 * time.Minute)
				synctest.Wait()
				t.Logf("probes=%d attached=%d last=%v", probes, attached, final)
				if final < 580*time.Second || final >= 10*time.Minute || probes > 13 || (scenario == "available" && attached != 1) || (scenario != "available" && attached != 0) {
					t.Fatal("deadline or stale job")
				}
			})
		})
	}
}
