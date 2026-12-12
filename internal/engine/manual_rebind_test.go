package engine

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
)

func staleBot(t *testing.T, e *Engine) ConfirmedBinding {
	t.Helper()
	var calls atomic.Int32
	p := throttledBotProof(t, e, &calls)
	if ok, err := e.AttachUnnamedCodexBot(t.Context(), p, DigestTitle("old")); !ok || err != nil {
		t.Fatal(ok, err)
	}
	job, err := e.nextSync()
	if err != nil || job == nil {
		t.Fatal(job, err)
	}
	if _, err = e.finishSync(t.Context(), *job, ErrSyncStale); err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 5; n++ {
		submitBotObservation(t, e, fmt.Sprintf("kept-%d", n), "unbound")
	}
	return p
}

func checkRebindButton(t *testing.T, e *Engine, id string, want bool) {
	t.Helper()
	for _, grouped := range []bool{false, true} {
		page := call[recordList](t, e, "records.list", listRequest{Grouped: grouped, Filter: "all", Limit: 50})
		seen := 0
		for _, row := range page.Items {
			if row.CanRebind {
				if row.SyncRebindID != id {
					t.Fatal(row.SyncRebindID)
				}
				seen++
			}
		}
		if (seen == 1) != want || seen > 1 {
			t.Errorf("grouped=%v button count=%d want=%v", grouped, seen, want)
		}
	}
}

func TestStaleBotRebindButtons(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	p := staleBot(t, e)
	checkRebindButton(t, e, p.ID, true)
	if _, err := e.UnboundRetryTarget(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRebindRefusesConflicts(t *testing.T) {
	for mode, sql := range map[string]string{
		"write started":    "UPDATE title_operations SET write_started=1 WHERE surface='orca'",
		"receipt":          "UPDATE title_operations SET write_receipt=1 WHERE surface='orca'",
		"confirmed":        "UPDATE title_operations SET readback_confirmed=1 WHERE surface='orca'",
		"lost native":      "UPDATE title_operations SET readback_confirmed=0 WHERE surface='native'",
		"unknown":          "UPDATE events SET sync_status='readback_required' WHERE status='applied'",
		"manual":           "UPDATE sessions SET manual=1",
		"epoch":            "UPDATE sessions SET protection_epoch=protection_epoch+1",
		"scope":            "UPDATE ingress_observations SET scope='other'",
		"different target": "UPDATE sessions SET orca_id='other'",
		"missing anchor":   "UPDATE title_operations SET source_revision='missing' WHERE surface='orca'",
		"new decision":     "UPDATE events SET status='manual_change' WHERE revision='kept-3'",
		"broken chain":     "UPDATE events SET base='other' WHERE revision='kept-0'",
		"new receipt": `INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,claim_state,readback_confirmed,created_at,updated_at)
  SELECT 'other',agent,session_id,surface,policy_id,ownership_state,'committed',1,created_at,updated_at FROM title_operations WHERE surface='native'`,
		"new write unknown": `INSERT INTO title_operations(op_id,agent,session_id,surface,policy_id,ownership_state,claim_state,write_started,created_at,updated_at)
  SELECT 'other',agent,session_id,surface,policy_id,ownership_state,'invalidated',1,created_at,updated_at FROM title_operations WHERE surface='native'`,
	} {
		t.Run(mode, func(t *testing.T) {
			e := engineAt(t, t.TempDir(), nil)
			p := staleBot(t, e)
			target, err := e.UnboundRetryTarget(t.Context(), p.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.db.Exec(sql); err != nil {
				t.Fatal(err)
			}
			checkRebindButton(t, e, p.ID, false)
			if _, err = e.QueueRebind(t.Context(), target, botEvidence(p)); err == nil {
				t.Fatal("accepted conflicting evidence")
			}
		})
	}
}
func botEvidence(p ConfirmedBinding) RebindEvidence {
	return RebindEvidence{ID: p.OrcaID, Handle: p.NativeHandle, Origin: "auto", Kind: "bot", Endpoint: DigestTitle("new"), LegacyEndpoint: DigestTitle("old")}
}
func TestManualRebindSnapshotAndRestart(t *testing.T) {
	for _, ordinary := range []bool{true, false} {
		t.Run(fmt.Sprint(ordinary), func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			e := engineAt(t, dir, nil)
			p := staleBot(t, e)
			b := botEvidence(p)
			if ordinary {
				if _, err := e.db.Exec("UPDATE events SET orca_base='base' WHERE status='applied';UPDATE title_operations SET policy_id='orca_sync',before_title_digest=? WHERE surface='orca'", DigestTitle("base")); err != nil {
					t.Fatal(err)
				}
				b.Title = "base"
			}
			target, err := e.UnboundRetryTarget(ctx, p.ID)
			if err != nil {
				t.Fatal(err)
			}
			other := b
			other.LegacyEndpoint = DigestTitle("different owner")
			if _, err = e.QueueRebind(ctx, target, other); err == nil {
				t.Fatal("owner mismatch")
			}
			if ordinary {
				if _, err = e.QueueRebind(ctx, target, b); err == nil {
					t.Fatal("legacy exception used for ordinary chat")
				}
				b.Endpoint = DigestTitle("old")
			}
			submitBotObservation(t, e, "after-click", "unbound")
			if _, err = e.QueueRebind(ctx, target, b); err == nil {
				t.Fatal("stale click accepted")
			}
			target, err = e.UnboundRetryTarget(ctx, p.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.QueueRebind(ctx, target, b); err != nil {
				t.Fatal(err)
			}
			if _, err = e.QueueRebind(ctx, target, b); err == nil {
				t.Fatal("duplicate claim")
			}
			job, err := e.nextSync()
			if err != nil || job == nil {
				t.Fatal(job, err)
			}
			run := context.WithValue(ctx, syncTargetKey{}, syncTargetState{intent: &syncIntent{engine: e, job: *job}, check: func(ctx context.Context, _, _ string) error { return job.checkLive(ctx, e.db) }})
			if err := inspectFreshEndpoint(run, b.Endpoint, b.Title, "auto"); err != nil {
				t.Fatal(err)
			}
			if err := BeginSyncWrite(run, b.Endpoint); err != nil {
				t.Fatal(err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = engineAt(t, dir, nil)
			e.syncer = func(run context.Context, _, _, _ string) error {
				if err := BeginSyncWrite(run, b.Endpoint); !errors.Is(err, ErrSyncReadPending) {
					t.Fatalf("replay allowed: %v", err)
				}
				return inspectFreshEndpoint(run, b.Endpoint, b.Title, "auto")
			}
			if worked, err := e.processSync(); !worked || err != nil {
				t.Fatal(worked, err)
			}
			if got := revisionRecord(t, e, "first").SyncStatus; got != "readback_required" {
				t.Fatal(got)
			}
		})
	}
}
