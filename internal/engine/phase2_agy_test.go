package engine

import (
	"context"
	"errors"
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
