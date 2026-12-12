package engine

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// Match pendingEvent.setBinding and params. The desktop does not include
// the physical Bot owner, so an echo cannot replace endpoint inspection.
func submitBotObservation(t *testing.T, e *Engine, revision, variant string) {
	t.Helper()
	ctx := t.Context()
	p := event(revision, goodTitle)
	p.Turns = []turn{}
	obs, err := observationState(ctx, e.db, p.Agent, p.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	p.Observation, p.ProtectionEpoch = &obs, &zero
	if variant != "unbound" {
		p.OrcaID, p.OrcaTitle, p.OrcaOrigin, p.OrcaNativeHandle, p.SessionKind = "chat", ptrString(goodTitle), "manual", p.SessionID, "bot"
		switch variant {
		case "auto":
			p.OrcaOrigin = "auto"
		case "unknown":
			p.OrcaOrigin = "unknown"
		case "handle":
			p.OrcaNativeHandle = "different"
		case "id":
			p.OrcaID = "different"
		case "kind":
			p.SessionKind = "project"
		case "manual change":
			p.OrcaTitle = ptrString("my edit")
		}
	}
	result := call[accepted](t, e, "event.submit", p)
	if variant == "epoch change" {
		if result.Status != InboxSkippedProtected {
			t.Fatal(result)
		}
		return
	}
	if variant == "early manual" || variant == "manual change" {
		return
	}
	var status, base, title, id, origin, handle, kind, syncStatus string
	var orcaTitle *string
	err = e.db.QueryRow(`SELECT e.status,e.base,e.title,e.orca_id,e.orca_base,e.orca_origin,e.native_handle,s.session_kind,e.sync_status
 FROM events e JOIN sessions s USING(agent,session_id) WHERE e.revision=?`, revision).Scan(&status, &base, &title, &id, &orcaTitle, &origin, &handle, &kind, &syncStatus)
	if err != nil || status != "kept" || syncStatus != "" || base != goodTitle || title != goodTitle || id != p.OrcaID || origin != p.OrcaOrigin || handle != p.OrcaNativeHandle ||
		(variant != "unbound" && (kind != p.SessionKind || orcaTitle == nil || *orcaTitle != goodTitle)) || variant == "unbound" && orcaTitle != nil {
		t.Fatalf("unexpected persisted %s: %q %q %q %q %q %q %v", revision, status, id, origin, handle, kind, syncStatus, err)
	}
}

func TestBotEchoReconciliation(t *testing.T) {
	for _, mode := range []string{
		"before receipt", "before readback", "before finish", "mixed", "during read", "during read new owner",
		"restart receipt", "restart unknown", "restart history mismatch", "owner changed", "before write",
		"handle", "id", "kind", "unknown", "manual change", "version gap", "scope change", "epoch change",
	} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			e := engineAt(t, dir, nil)
			var calls atomic.Int32
			p := throttledBotProof(t, e, &calls)
			target := DigestTitle("owner A")
			if ok, err := e.AttachUnnamedCodexBot(ctx, p, target); err != nil || !ok {
				t.Fatal(ok, err)
			}
			job, err := e.nextSync()
			if err != nil || job == nil {
				t.Fatal(job, err)
			}
			run := context.WithValue(ctx, syncTargetKey{}, syncTargetState{intent: &syncIntent{engine: e, job: *job}, check: func(ctx context.Context, _, _ string) error { return job.checkLive(ctx, e.db) }})
			if err := InspectSyncEndpoint(run, target, goodTitle, "manual"); !errors.Is(err, ErrSyncStale) {
				t.Fatal("missing snapshot", err)
			}
			if err := inspectFreshEndpoint(run, target, "", "auto"); err != nil {
				t.Fatal(err)
			}
			if mode == "before write" {
				submitBotObservation(t, e, "early", "early manual")
				if s, err := loadSession(ctx, e.db, p.Agent, p.SessionID); err != nil || !s.manual {
					t.Error("manual title before write not protected", err)
				}
				if err := BeginSyncWrite(run, target); !errors.Is(err, ErrSyncStale) {
					t.Fatalf("premature echo authorized: %v", err)
				}
				return
			}
			if err := BeginSyncWrite(run, target); err != nil {
				t.Fatal(err)
			}
			writes := 1
			if mode == "before receipt" || mode == "mixed" || mode == "restart unknown" {
				submitBotObservation(t, e, "echo-1", "manual")
				var receipt, confirmed bool
				if err := e.db.QueryRow("SELECT write_receipt,readback_confirmed FROM title_operations WHERE op_id=?", job.operationID()).Scan(&receipt, &confirmed); err != nil || receipt || confirmed {
					t.Fatal(receipt, confirmed, err)
				}
			}
			if mode != "restart unknown" {
				if err := RecordSyncReceipt(run, target); err != nil {
					t.Fatal("receipt", err)
				}
			}
			switch mode {
			case "handle", "id", "kind", "unknown", "manual change", "version gap", "scope change", "epoch change":
				mutations := map[string]string{"version gap": "UPDATE ingress_observations SET version='gap'", "scope change": "UPDATE ingress_observations SET scope='other'", "epoch change": "UPDATE sessions SET protection_epoch=1"}
				if query := mutations[mode]; query != "" {
					if _, err := e.db.Exec(query); err != nil {
						t.Fatal(err)
					}
				}
				submitBotObservation(t, e, "invalid", mode)
				if err := inspectFreshEndpoint(run, target, goodTitle, "manual"); !errors.Is(err, ErrSyncStale) {
					t.Fatalf("unsafe echo: %v", err)
				}
				if mode == "manual change" {
					s, err := loadSession(ctx, e.db, p.Agent, p.SessionID)
					if err != nil || !s.manual {
						t.Fatal("missing manual protection", err)
					}
				}
				return
			case "before readback", "restart receipt", "restart history mismatch":
				submitBotObservation(t, e, "echo-2", "manual")
			case "mixed":
				submitBotObservation(t, e, "unbound-1", "unbound")
				submitBotObservation(t, e, "echo-2", "auto")
			}
			restart := mode == "restart receipt" || mode == "restart unknown" || mode == "restart history mismatch"
			during := mode == "during read" || mode == "during read new owner"
			late := during || mode == "before finish" || mode == "mixed" || mode == "owner changed"
			if restart {
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				e = engineAt(t, dir, nil)
				if mode == "restart history mismatch" {
					if _, err := e.db.Exec("UPDATE events SET native_handle='other' WHERE revision='echo-2'"); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				readCtx, readErr := BeginSyncRead(run)
				if readErr != nil {
					t.Fatal(readErr)
				}
				observed := target
				if during {
					submitBotObservation(t, e, "during", "manual")
				}
				readErr = InspectSyncEndpoint(readCtx, observed, goodTitle, "manual")
				if during {
					var confirmed, receipt bool
					if err := e.db.QueryRow("SELECT readback_confirmed,write_receipt FROM title_operations WHERE op_id=?", job.operationID()).Scan(&confirmed, &receipt); err != nil || confirmed || !receipt || !errors.Is(readErr, ErrSyncReadPending) {
						t.Fatalf("old observation accepted: confirmed=%v receipt=%v readErr=%v err=%v", confirmed, receipt, readErr, err)
					}
				} else if readErr != nil {
					t.Fatal("readback", readErr)
				}
				if late {
					if !during {
						submitBotObservation(t, e, "echo-3", "manual")
					}
					if mode == "mixed" {
						submitBotObservation(t, e, "unbound-2", "unbound")
					}
					e.setSyncRetryDelays([]time.Duration{0})
				}
				if _, err := e.finishSync(ctx, *job, readErr); err != nil {
					t.Fatal(err)
				}
			}
			if restart || late {
				raceAgain := mode == "restart receipt" || mode == "during read new owner"
				if raceAgain {
					e.setSyncRetryDelays([]time.Duration{0, 0})
					e.syncer = func(run context.Context, _, _, title string) error {
						read, err := BeginSyncRead(run)
						if err != nil {
							return err
						}
						submitBotObservation(t, e, "retry-echo", "manual")
						return InspectSyncEndpoint(read, target, title, "manual")
					}
					if worked, err := e.processSync(); err != nil || !worked {
						t.Fatal(worked, err)
					}
					var managed string
					var confirmed, receipt bool
					if err := e.db.QueryRow("SELECT orca_managed,readback_confirmed,write_receipt FROM sessions JOIN title_operations USING(agent,session_id) WHERE op_id=?", job.operationID()).Scan(&managed, &confirmed, &receipt); err != nil || confirmed || !receipt || managed != "" || revisionRecord(t, e, "first").SyncStatus != "pending" {
						t.Fatal("stale read after retry", managed, confirmed, receipt, err)
					}
				}
				e.syncer = func(run context.Context, _, _, title string) error {
					endpoint := target
					if mode == "during read new owner" || mode == "owner changed" {
						endpoint = DigestTitle("owner B")
					}
					if err := BeginSyncWrite(run, target); err == nil {
						writes++
						t.Error("echo permitted a second write")
					}
					return inspectFreshEndpoint(run, endpoint, title, "manual")
				}
				if worked, err := e.processSync(); err != nil || !worked {
					t.Fatalf("expected endpoint reconciliation: %v %v", worked, err)
				}
			}
			want := "synced"
			if mode == "during read new owner" || mode == "owner changed" || mode == "restart history mismatch" {
				want = "stale"
			}
			if mode == "restart unknown" {
				want = "readback_required"
			}
			var managed string
			var confirmed bool
			if err := e.db.QueryRow(`SELECT s.orca_managed,o.readback_confirmed FROM sessions s JOIN title_operations o USING(agent,session_id) WHERE o.op_id=?`, job.operationID()).Scan(&managed, &confirmed); err != nil {
				t.Fatal(err)
			}
			if got := revisionRecord(t, e, "first").SyncStatus; got != want || writes != 1 || calls.Load() != 1 || confirmed != (want == "synced") || (managed == goodTitle) != (want == "synced") {
				t.Fatalf("got=%s want=%s writes=%d calls=%d confirmed=%t managed=%q", got, want, writes, calls.Load(), confirmed, managed)
			}
		})
	}
}

func TestOrdinarySyncCannotAdvanceOnBotEcho(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	var calls atomic.Int32
	p := throttledBotProof(t, e, &calls)
	p.ReadbackOnly = false
	if err := e.AttachBinding(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	job, err := e.nextSync()
	if err != nil || job == nil || job.unnamedBot {
		t.Fatal(job, err)
	}
	run := context.WithValue(t.Context(), syncTargetKey{}, syncTargetState{intent: &syncIntent{engine: e, job: *job}, check: func(ctx context.Context, _, _ string) error { return job.checkLive(ctx, e.db) }})
	if err := InspectSyncEndpoint(run, "ordinary", "", "auto"); err != nil {
		t.Fatal(err)
	}
	if err := BeginSyncWrite(run, "ordinary"); err != nil {
		t.Fatal(err)
	}
	submitBotObservation(t, e, "ordinary-echo", "manual")
	if err := RecordSyncReceipt(run, "ordinary"); !errors.Is(err, ErrSyncStale) {
		t.Fatalf("ordinary intent inherited a later generation: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate inference")
	}
}
