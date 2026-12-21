package orcasync

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestCodexProbeAtCapacity(t *testing.T) {
	var o codexObservation
	now := time.Unix(1000, 0)
	calls := map[string]int{}
	r := codexBindingRecovery{submit: func(_ context.Context, s codexSettlement) error { calls[s.orcaID]++; return errCodexAckPending }}
	submit := func(id int) {
		_ = o.withProbeBudget(r, now).submit(t.Context(), codexSettlement{account: "owner", orcaID: fmt.Sprint(id), revision: "rev"})
	}
	for j := range 256 {
		submit(j)
	}
	for range 10 {
		submit(256)
	}
	if len(o.probes) > 256 || calls["256"] != 1 {
		t.Fatalf("entries=%d submissions=%d", len(o.probes), calls["256"])
	}
	now = now.Add(3 * time.Second)
	submit(256)
	submit(257)
	if calls["256"] != 2 || calls["257"] != 1 {
		t.Fatal("lost later work")
	}
}
