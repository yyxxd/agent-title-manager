package engine

import (
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

// The same fixture can run on the baseline using a Go overlay. Include
// duplicate delivery, generation, write authorization and verified replies.
func TestReceiptLatencyFixture(t *testing.T) {
	if os.Getenv("ATM_RECEIPT_BENCH") != "1" {
		t.Skip("opt-in receipt timing")
	}
	e, calls := chatTestEngine(t)
	var samples []time.Duration
	for round := range 33 {
		label := fmt.Sprintf("timing-%d", round)
		p, b := chatFixture(t, e, "codex", label, label)
		start := time.Now()
		submitProven(t, e, p, b)
		submitProven(t, e, p, b)
		for {
			var status string
			err := e.reader().QueryRow("SELECT status FROM events WHERE revision=?", p.Revision).Scan(&status)
			if err != nil {
				t.Fatal(err)
			}
			if status == "orca_candidate" {
				break
			}
			if time.Since(start) > 5*time.Second {
				t.Fatal("candidate missing", status)
			}
			time.Sleep(time.Millisecond)
		}
		if ok, err := e.processSync(); err != nil || !ok {
			t.Fatal(ok, err)
		}
		src := SessionSource{p.Agent, "orca", b.RegistryScope}
		item := SessionSighting{SessionID: p.OrcaID, NativeID: p.SessionID, NativeScope: p.SourceScope}
		if !e.ConfirmedChatTitle(t.Context(), src, item, goodTitle) {
			t.Fatal("unconfirmed title", round)
		}
		if round >= 3 {
			samples = append(samples, time.Since(start))
		}
	}
	var receipts int
	err := e.reader().QueryRow(`SELECT count(*) FROM title_operations WHERE policy_id='orca_chat_forward'
 AND claim_state='committed' AND write_started=1 AND write_receipt IN (2,3) AND readback_confirmed=1`).Scan(&receipts)
	if err != nil || receipts != 33 || calls.Load() != 33 {
		t.Fatal(err, receipts, calls.Load())
	}
	slices.Sort(samples)
	t.Logf("after 3 warmups n=%d p50=%v p95=%v model=%d receipts=%d", len(samples), samples[14], samples[28], calls.Load(), receipts)
}
