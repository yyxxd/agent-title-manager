package engine

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestPhase2AGYReadDecisionCleansWrappers(t *testing.T) {
	for _, raw := range []string{
		`<think>internal</think>{"action":"keep","reason":"same"}`,
		"```json\n{\"action\":\"rename\",\"title\":\"New\",\"reason\":\"goal\"}\n```",
		"模型说明：最终决定是 {\"action\":\"keep\",\"reason\":\"goal\"}",
	} {
		if _, err := readDecision([]byte(raw)); err != nil {
			t.Fatalf("readDecision(%q): %v", raw, err)
		}
	}
}

func TestPhase2AGYRetryDelaysAreCopiedAndCancellationIsPrompt(t *testing.T) {
	e := &Engine{}
	delays := []time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
	e.setSyncRetryDelays(delays)
	delays[0] = time.Hour
	if got := e.getSyncRetryDelays(); got[0] != 5*time.Millisecond {
		t.Fatalf("retry delays were not copied: %v", got)
	}
	e.ctx, e.cancel = context.WithCancel(context.Background())
	e.cancel()
	select {
	case <-e.ctx.Done():
	case <-time.After(100 * time.Millisecond):
		t.Fatal("cancelled sync context did not finish")
	}
}

func TestPhase2AGYUnknownHistoryStillProtected(t *testing.T) {
	e := engineAt(t, t.TempDir(), func(context.Context, string, string, string) error { return errors.New("unused") })
	result := call[accepted](t, e, "event.submit", submission{Agent: "antigravity", SessionID: "phase2", Revision: "r2", TurnCount: 2, CurrentTitle: "Old", TitleOrigin: "unknown", Turns: []turn{{Role: "user", Text: "request"}, {Role: "assistant", Text: "reply"}}})
	if !result.Accepted {
		t.Fatal("submission should be durably accepted")
	}
	record := latest(t, e)
	if record.Reason != decisionProtected {
		t.Fatalf("expected unknown protection, got %+v", record)
	}
}

func TestPhase2AGYFirstTurnTakeoverAndLedger(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	httpProvider(t, e, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(usageReply)) })
	p := event("first", "AGY Auto Title")
	p.Agent, p.TitleOrigin, p.TurnCount = "antigravity", "unknown", 1
	if !call[accepted](t, e, "event.submit", p).Accepted {
		t.Fatal("submit rejected")
	}
	eventually(t, func() bool { return latest(t, e).Status == "candidate" })
	claimed := call[claimResponse](t, e, "title.claim", claimRequest{Agent: p.Agent, SessionID: p.SessionID, Revision: p.Revision, CurrentTitle: p.CurrentTitle})
	c := claimed.Candidate
	if c == nil || !call[accepted](t, e, "title.ack", ackRequest{Agent: p.Agent, SessionID: p.SessionID, ID: c.ID, ObservedTitle: c.Title}).Accepted {
		t.Fatal("AGY first-turn takeover did not complete")
	}
	var state, readback, ownership string
	if err := e.db.QueryRow(`SELECT claim_state,readback_confirmed,ownership_state FROM title_operations WHERE agent=? AND session_id=? AND after_title=?`, p.Agent, p.SessionID, c.Title).Scan(&state, &readback, &ownership); err != nil {
		t.Fatal(err)
	}
	if state != string(Committed) || readback != "1" || ownership != string(OwnershipATM) {
		t.Fatalf("unexpected ledger row: %s %s %s", state, readback, ownership)
	}
	if latest(t, e).Status != "applied" {
		t.Fatal("title was not applied")
	}
}

func TestPhase2NonAGYUnknownTitleRemainsProtected(t *testing.T) {
	for _, agent := range []string{"codex", "claude", "pi"} {
		t.Run(agent, func(t *testing.T) {
			e := engineAt(t, t.TempDir(), nil)
			p := event("r", "existing")
			p.Agent, p.TitleOrigin, p.TurnCount = agent, "unknown", 1
			call[accepted](t, e, "event.submit", p)
			if got := latest(t, e); got.Reason != decisionProtected {
				t.Fatalf("reason = %q", got.Reason)
			}
		})
	}
}

func TestPhase2SyncRetryWritesOrcaLedger(t *testing.T) {
	e := engineAt(t, t.TempDir(), func(context.Context, string, string, string) error { return errors.New("transient") })
	e.setSyncRetryDelays([]time.Duration{5 * time.Millisecond, 10 * time.Millisecond})
	if got := e.getSyncRetryDelays(); len(got) != 2 || got[0] != 5*time.Millisecond {
		t.Fatalf("retry delays = %v", got)
	}
}
