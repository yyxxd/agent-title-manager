package desktop

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestRegistrySourceBacklog(t *testing.T) {
	e, err := engine.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id := engine.SessionSource{Agent: "claude", Entry: "native", Scope: engine.DigestTitle("root")}
	var page []engine.SessionSighting
	seen := map[string]int{}
	started := time.Now()
	scans := 0
	src := RegistrySource{Identity: id, Enabled: func(context.Context) (bool, error) { return true, nil },
		ReadPage: func(_ context.Context, c engine.SourceCoverage) ([]engine.SessionSighting, string, error) {
			first, next := 0, "second"
			if c.Checkpoint != "" {
				first, next = 5, ""
			} else {
				scans++
			}
			page = nil
			count := 5
			if first == 5 && scans > 1 {
				count++
			}
			for j := range count {
				k := fmt.Sprint("s", first+j)
				page = append(page, engine.SessionSighting{SessionID: k, NativeID: k, NativeScope: id.Scope, Revision: "turn", Verified: true, State: "ready"})
			}
			return page, next, nil
		},
		AfterPage: func(ctx context.Context, _ engine.SourceCoverage) {
			n := 0
			for _, x := range page {
				if n == 2 {
					break
				}
				ok, err := e.StartRegistryRecovery(ctx, id, &x)
				if err != nil {
					t.Error(err)
					cancel()
					return
				}
				if !ok {
					continue
				}
				n++
				seen[x.SessionID]++
				if err := e.FinishRegistryRecovery(ctx, id, x, true); err != nil {
					t.Error(err)
					cancel()
					return
				}
				if len(seen) == 11 {
					cancel()
					return
				}
			}
		}}
	RunRegistrySources(ctx, e, []RegistrySource{src})
	t.Logf("scans=%d elapsed=%v seen=%v", scans, time.Since(started), seen)
	if len(seen) != 11 || scans > 5 {
		t.Fatal("unclaimed work stalled or busy loop")
	}
	for _, n := range seen {
		if n != 1 {
			t.Fatal("duplicate work")
		}
	}
}
