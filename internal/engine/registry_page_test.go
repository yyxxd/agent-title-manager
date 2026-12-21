package engine

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestRecoveryPageFairToDueAndNewWork(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	ctx := t.Context()
	src := SessionSource{"pi", "native", DigestTitle("fixture")}
	now := time.Now()
	e.cancel()
	e.wg.Wait()
	e.setTestClock(func() time.Time { return now })
	var items []SessionSighting
	for j := range 6 {
		id := fmt.Sprintf("item%d", j)
		items = append(items, SessionSighting{SessionID: id, NativeID: id, NativeScope: src.Scope, Revision: "turn", State: "ready", Verified: true})
	}
	if err := e.ObserveSessions(ctx, src, items, nil); err != nil {
		t.Fatal(err)
	}
	for _, x := range items[:4] {
		if ok, err := e.StartRegistryRecovery(ctx, src, &x); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if err := e.FinishRegistryRecovery(ctx, src, x, false); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(3 * time.Second)
	seen := map[string]int{}
	for n := range 3 {
		more := e.RunRecoveryPage(ctx, src, items, SourceCoverage{}, func(ctx context.Context, _ SourceCoverage) {
			budget := 2
			for _, x := range items {
				if budget == 0 {
					break
				}
				ok, err := e.StartRegistryRecovery(ctx, src, &x)
				if err != nil {
					t.Fatal(err)
				}
				if ok {
					budget--
					seen[x.SessionID]++
					if err := e.FinishRegistryRecovery(ctx, src, x, true); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
		if more != (n < 2) || n == 0 && (seen["item4"] != 1 || seen["item0"] != 1) {
			t.Fatalf("pass=%d more=%t seen=%v", n, more, seen)
		}
	}
	if len(seen) != 6 {
		t.Fatal(seen)
	}
}
