package engine

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestUnnamedBotAfterThrottledTurn(t *testing.T) {
	for _, mode := range []string{"valid", "queued kept", "queued gap", "kept before permit", "kept before receipt", "kept before readback", "kept before finish", "restart null", "restart unknown", "restart confirmed", "queued epoch", "queued version", "queued manual", "queued scope", "queued conflict", "readback missing", "not committed", "scope", "conflict", "locked", "epoch", "new applied", "version", "owner", "new receipt", "race", "no receipt", "no proof"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			var writes, calls atomic.Int32
			target := DigestTitle("owner A")
			dir := t.TempDir()
			e := engineAt(t, dir, nil)
			submitKept := func(revision string) {
				obs, err := observationState(t.Context(), e.db, "codex", "session-test")
				if err != nil {
					t.Fatal(err)
				}
				zero := int64(0)
				p := event(revision, goodTitle)
				p.Observation = &obs
				p.ProtectionEpoch = &zero
				p.Turns = []turn{}
				call[accepted](t, e, "event.submit", p)
				if r := revisionRecord(t, e, revision); r.Status != "kept" {
					t.Fatalf("followup: %+v", r)
				}
			}
			syncer := func(ctx context.Context, id, expected, title string) error {
				if !IsUnnamedBotSync(ctx) || expected != "" || title != goodTitle {
					t.Error("wrong intent")
				}
				endpoint := target
				if mode == "owner" {
					endpoint = DigestTitle("owner B")
				}
				if mode == "restart confirmed" || mode == "restart unknown" {
					return inspectFreshEndpoint(ctx, endpoint, title, "auto")
				}
				if err := inspectFreshEndpoint(ctx, endpoint, "", "auto"); err != nil {
					return err
				}
				if mode == "new receipt" {
					if _, err := e.db.Exec(`INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,claim_state,readback_confirmed,created_at,updated_at) SELECT 'event:newer',agent,session_id,surface,policy_id,ownership_state,'committed',1,created_at,updated_at FROM title_operations WHERE surface='native'`); err != nil {
						return err
					}
				}
				if mode == "race" {
					if _, err := e.db.Exec("UPDATE title_operations SET readback_confirmed=0 WHERE surface='native'"); err != nil {
						return err
					}
				}
				if mode == "kept before permit" {
					submitKept("before-permit")
				}
				if err := BeginSyncWrite(ctx, endpoint); err != nil {
					return err
				}
				writes.Add(1)
				if mode == "kept before receipt" {
					submitKept("before-receipt")
				}
				if mode != "no receipt" {
					if err := RecordSyncReceipt(ctx, endpoint); err != nil {
						return err
					}
				}
				if mode == "kept before readback" {
					submitKept("before-readback")
				}
				err := inspectFreshEndpoint(ctx, endpoint, title, "auto")
				if mode == "kept before finish" {
					submitKept("before-finish")
				}
				return err
			}
			proof := throttledBotProof(t, e, &calls)
			mutations := map[string]string{
				"readback missing": "UPDATE title_operations SET readback_confirmed=0",
				"not committed":    "UPDATE title_operations SET claim_state='failed'",
				"scope":            "UPDATE title_operations SET source_scope='different'",
				"conflict":         "UPDATE sessions SET orca_id='elsewhere'",
				"locked":           "UPDATE sessions SET manual=1",
				"epoch":            "UPDATE sessions SET protection_epoch=1",
				"new applied":      "UPDATE events SET status='applied' WHERE revision='followup'",
				"version":          "UPDATE ingress_observations SET version='different'",
			}
			if sql := mutations[mode]; sql != "" {
				if _, err := e.db.Exec(sql); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			for range 2 {
				if mode == "no proof" {
					err = e.AttachBinding(ctx, proof)
				} else {
					_, err = e.AttachUnnamedCodexBot(ctx, proof, target)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if strings.HasPrefix(mode, "queued") {
				submitKept("queued-1")
				if mode == "queued gap" {
					if _, err := e.db.Exec("UPDATE ingress_observations SET version='gap'"); err != nil {
						t.Fatal(err)
					}
				}
				submitKept("queued-2")
				mut := map[string]string{
					"queued epoch":    "UPDATE sessions SET protection_epoch=1",
					"queued version":  "UPDATE ingress_observations SET version='unknown'",
					"queued manual":   "UPDATE sessions SET manual=1",
					"queued scope":    "UPDATE ingress_observations SET scope='foreign'",
					"queued conflict": "UPDATE sessions SET orca_id='elsewhere'"}
				if sql := mut[mode]; sql != "" {
					if _, err := e.db.Exec(sql); err != nil {
						t.Fatal(err)
					}
				}
			}
			if strings.HasPrefix(mode, "restart") {
				job, err := e.nextSync()
				if err != nil || job == nil {
					t.Fatal(job, err)
				}
				intent := syncIntent{engine: e, job: *job}
				run := context.WithValue(ctx, syncTargetKey{}, syncTargetState{intent: &intent, check: func(ctx context.Context, _, _ string) error { return job.check(ctx, e.db) }})
				if err := BeginSyncWrite(run, target); err != nil {
					t.Fatal(err)
				}
				writes.Add(1)
				if mode == "restart confirmed" {
					if err := RecordSyncReceipt(run, target); err != nil {
						t.Fatal(err)
					}
				}
				if err := BeginSyncWrite(run, target); !errors.Is(err, ErrSyncReadPending) {
					t.Errorf("duplicate permit: %v", err)
				}
				submitKept("after-write-before-crash")
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				e = engineAt(t, dir, nil)
			}
			e.syncer = syncer
			if _, err := e.processSync(); err != nil {
				t.Fatal(err)
			}
			want, count := "unbound", int32(0)
			switch mode {
			case "valid", "queued kept", "kept before permit", "kept before receipt", "kept before readback", "kept before finish", "restart confirmed":
				want, count = "synced", 1
			case "owner", "queued gap", "queued epoch", "queued version", "queued manual", "queued scope", "queued conflict", "new receipt", "race":
				want = "stale"
			case "no receipt", "restart null", "restart unknown":
				want, count = "readback_required", 1
			case "no proof":
				want = "blocked"
			}
			if got := revisionRecord(t, e, "first").SyncStatus; got != want {
				t.Errorf("status=%s want %s", got, want)
			}
			if calls.Load() != 1 || writes.Load() != count {
				t.Fatalf("model=%d writes=%d", calls.Load(), writes.Load())
			}
		})
	}
}

func throttledBotProof(t *testing.T, e *Engine, calls *atomic.Int32) ConfirmedBinding {
	t.Helper()
	ctx := t.Context()
	httpProvider(t, e, func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); _, _ = w.Write([]byte(usageReply)) })
	zero := int64(0)
	p := event("first", "")
	p.Project = "C:/fixture/project"
	p.Observation = &eventObservation{Scope: "account"}
	p.ProtectionEpoch = &zero
	call[accepted](t, e, "event.submit", p)
	eventually(t, func() bool { return latest(t, e).Status == "candidate" })
	req := claimRequest{p.Agent, p.SessionID, "", p.Revision}
	c, err := e.claimScoped(ctx, req, "account")
	if err != nil || c.Candidate == nil {
		t.Fatal(c, err)
	}
	id, token := c.Candidate.ID, c.Candidate.WriteToken
	if auth, err := e.authorizeNativeWrite(ctx, scopedClaimRequest{claimRequest: req, ID: id, SourceScope: "account", WriteToken: token}); err != nil || auth.Status != "authorized" {
		t.Fatal(auth, err)
	}
	if ack, err := e.ackScoped(ctx, ackRequest{p.Agent, p.SessionID, id, goodTitle}, "account", token); err != nil || ack.SyncStatus != "unbound" {
		t.Fatal(ack, err)
	}
	p.CurrentTitle = goodTitle
	p.Revision = "followup"
	p.Turns = append(p.Turns, turn{"user", "follow up"}, turn{"assistant", "ok"})
	obs, err := observationState(ctx, e.db, p.Agent, p.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	p.Observation = &obs
	call[accepted](t, e, "event.submit", p)
	if r := revisionRecord(t, e, p.Revision); r.Status != "kept" || r.Reason != decisionThrottle {
		t.Fatalf("not throttled: %+v", r)
	}
	proof, err := e.UnboundAppliedTitle(ctx, p.Agent, p.SessionID, p.Revision)
	if err != nil || proof.ID != id {
		t.Fatal(proof, err)
	}
	proof.OrcaID, proof.NativeHandle, proof.Kind, proof.Origin, proof.ReadbackOnly = "chat", p.SessionID, "bot", "auto", true
	return proof
}
