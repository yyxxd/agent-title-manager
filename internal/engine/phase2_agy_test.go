package engine

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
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
	var attempts atomic.Int32
	var persistent atomic.Bool
	e := engineAt(t, t.TempDir(), func(ctx context.Context, _, _, _ string) error {
		attempt := attempts.Add(1)
		if _, ok := SyncTargetFromContext(ctx); !ok {
			t.Error("sync target missing")
		}
		if persistent.Load() || attempt == 3 {
			return errors.New("persistent")
		}
		if attempt == 1 {
			return errors.New("transient")
		}
		return nil
	})
	e.setSyncRetryDelays([]time.Duration{5 * time.Millisecond, 10 * time.Millisecond})
	expected := "旧标题"
	now := time.Now().UnixMilli()
	if _, err := e.db.Exec(`INSERT INTO sessions(agent,session_id,revision,title,manual,orca_id) VALUES(?,?,?,?,?,?)`, "antigravity", "phase2-sync", "r1", "规范标题", 0, "orca-sync"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO events(id,agent,session_id,revision,native_only,base,title,status,orca_id,orca_base,orca_origin,sync_status,created,updated,native_handle) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, "sync-r1", "antigravity", "phase2-sync", "r1", 1, "规范标题", "规范标题", "native", "orca-sync", expected, "auto", "pending", now, now, "phase2-sync"); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		var state string
		return e.db.QueryRow(`SELECT claim_state FROM title_operations WHERE agent=? AND session_id=?`, "antigravity", "phase2-sync").Scan(&state) == nil && state == "committed"
	})
	var surface, claim, ownership string
	var readback int
	if err := e.db.QueryRow(`SELECT surface,claim_state,readback_confirmed,ownership_state FROM title_operations WHERE agent=? AND session_id=?`, "antigravity", "phase2-sync").Scan(&surface, &claim, &readback, &ownership); err != nil {
		t.Fatal(err)
	}
	if surface != "orca" || claim != "committed" || readback != 1 || ownership != "atm_owned" {
		t.Fatalf("ledger %s %s %d %s", surface, claim, readback, ownership)
	}
	persistent.Store(true)
	managed := "规范标题"
	if _, err := e.db.Exec(`UPDATE sessions SET title=?,orca_managed=? WHERE agent=? AND session_id=?`, "再次标题", managed, "antigravity", "phase2-sync"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO events(id,agent,session_id,revision,native_only,base,title,status,orca_id,orca_base,orca_origin,sync_status,created,updated,native_handle) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, "sync-r2", "antigravity", "phase2-sync", "r2", 1, "再次标题", "再次标题", "native", "orca-sync", managed, "auto", "pending", now+1, now+1, "phase2-sync"); err != nil {
		t.Fatal(err)
	}
	var status string
	eventually(t, func() bool {
		return e.db.QueryRow(`SELECT sync_status FROM events WHERE revision='r2'`).Scan(&status) == nil && status == "failed"
	})
	if status != "failed" {
		t.Fatalf("sync status=%s", status)
	}
}

func TestPhase2AGYManagedTurnThenExternalRenameLocks(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	httpProvider(t, e, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(usageReply)) })
	first := event("r1", "初始")
	first.Agent = "antigravity"
	first.TurnCount = 1
	first.TitleOrigin = "unknown"
	if !call[accepted](t, e, "event.submit", first).Accepted {
		t.Fatal("first submit")
	}
	eventually(t, func() bool { return latest(t, e).Status == "candidate" })
	c := call[claimResponse](t, e, "title.claim", claimRequest{Agent: first.Agent, SessionID: first.SessionID, Revision: first.Revision, CurrentTitle: first.CurrentTitle}).Candidate
	if c == nil || !call[accepted](t, e, "title.ack", ackRequest{Agent: first.Agent, SessionID: first.SessionID, ID: c.ID, ObservedTitle: c.Title}).Accepted {
		t.Fatal("first ack")
	}
	managed := c.Title
	second := first
	second.Revision = "r2"
	second.TurnCount = 2
	second.CurrentTitle = managed
	second.TitleOrigin = "auto"
	if !call[accepted](t, e, "event.submit", second).Accepted {
		t.Fatal("managed turn rejected")
	}
	third := second
	third.Revision = "r3"
	third.CurrentTitle = "用户手动改名"
	third.TitleOrigin = "unknown"
	if !call[accepted](t, e, "event.submit", third).Accepted {
		t.Fatal("external rename not accepted")
	}
	var ownership string
	if err := e.db.QueryRow(`SELECT ownership_state FROM title_operations WHERE agent=? AND session_id=? ORDER BY updated_at DESC LIMIT 1`, third.Agent, third.SessionID).Scan(&ownership); err != nil {
		t.Fatal(err)
	}
	if ownership != "user_owned" {
		t.Fatalf("ownership=%s", ownership)
	}
	if _, matched, err := e.MatchManagedOperation(context.Background(), third.Agent, third.SessionID, managed); err != nil || matched {
		t.Fatal("user-owned operation matched")
	}
}
