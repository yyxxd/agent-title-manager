package engine

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestUnnamedBotAfterThrottledTurn(t *testing.T) {
	for _, mode := range []string{"valid", "readback missing", "not committed", "scope", "conflict", "locked", "epoch", "new applied", "version", "owner", "new receipt", "race", "no receipt", "no proof"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			var writes, calls atomic.Int32
			target := DigestTitle("owner A")
			var e *Engine
			e = engineAt(t, t.TempDir(), func(ctx context.Context, id, expected, title string) error {
				if !IsUnnamedBotSync(ctx) || expected != "" || title != goodTitle {
					t.Error("wrong intent")
				}
				endpoint := target
				if mode == "owner" {
					endpoint = DigestTitle("owner B")
				}
				if err := InspectSyncEndpoint(ctx, endpoint, "", "auto"); err != nil {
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
				if err := BeginSyncWrite(ctx, endpoint); err != nil {
					return err
				}
				writes.Add(1)
				if mode != "no receipt" {
					if err := RecordSyncReceipt(ctx, endpoint); err != nil {
						return err
					}
				}
				return InspectSyncEndpoint(ctx, endpoint, title, "auto")
			})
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
			want, count := "unbound", int32(0)
			switch mode {
			case "valid":
				want, count = "synced", 1
			case "owner", "new receipt", "race":
				want = "stale"
			case "no receipt":
				want, count = "readback_required", 1
			case "no proof":
				want = "blocked"
			}
			eventually(t, func() bool { return revisionRecord(t, e, "first").SyncStatus == want })
			if calls.Load() != 1 || writes.Load() != count {
				t.Fatalf("model=%d writes=%d", calls.Load(), writes.Load())
			}
		})
	}
}
