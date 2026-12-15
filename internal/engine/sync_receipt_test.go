package engine

import (
	"context"
	"errors"
	"testing"
)

func stageUnconfirmedSync(t *testing.T, e *Engine, receipt bool) (context.Context, int) {
	t.Helper()
	e.setSyncRetryDelays(nil)
	empty := ""
	call[accepted](t, e, "event.submit", submission{Agent: "codex", SessionID: "session", Revision: "native",
		CurrentTitle: "desired", TitleOrigin: "auto", OrcaID: "chat", OrcaTitle: &empty, OrcaOrigin: "auto",
		NativeOnly: true, Turns: []turn{}})
	var send context.Context
	writes := 0
	e.syncer = func(ctx context.Context, _, _, _ string) error {
		if err := InspectSyncEndpoint(ctx, "endpoint", "", "auto"); err != nil {
			return err
		}
		if err := BeginSyncWrite(ctx, "endpoint"); err != nil {
			return err
		}
		writes++
		send = ctx
		if receipt {
			if err := RecordSyncReceipt(ctx, "endpoint"); err != nil {
				return err
			}
		}
		return ErrSyncReadPending
	}
	if worked, err := e.processSync(); !worked || err != nil || latest(t, e).SyncStatus != "readback_required" {
		t.Fatal(worked, err, latest(t, e).SyncStatus)
	}
	if send == nil || send.Err() == nil || writes != 1 {
		t.Fatalf("expected one completed send attempt: writes=%d", writes)
	}
	return send, writes
}

func TestLateSyncReceiptSchedulesReadback(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	send, writes := stageUnconfirmedSync(t, e, false)
	reads := 0
	e.syncer = func(ctx context.Context, _, _, title string) error {
		reads++
		if err := BeginSyncWrite(ctx, "endpoint"); !errors.Is(err, ErrSyncReadPending) {
			t.Fatalf("readback was granted a second send: %v", err)
		}
		return InspectSyncEndpoint(ctx, "endpoint", title, "manual")
	}
	for range 2 {
		if err := RecordSyncReceipt(send, "endpoint"); err != nil {
			t.Fatalf("late receipt for current operation rejected: %v", err)
		}
	}
	if got := latest(t, e).SyncStatus; got != "pending" {
		t.Fatalf("receipt did not schedule readback: %s", got)
	}
	if worked, err := e.processSync(); !worked || err != nil || latest(t, e).SyncStatus != "synced" {
		t.Fatal(worked, err, latest(t, e).SyncStatus)
	}
	if worked, err := e.processSync(); worked || err != nil || reads != 1 || writes != 1 {
		t.Fatalf("duplicate receipt scheduled more work: %t %v, reads=%d writes=%d", worked, err, reads, writes)
	}
	if err := RecordSyncReceipt(send, "endpoint"); !errors.Is(err, ErrSyncStale) {
		t.Fatalf("settled operation accepted another receipt: %v", err)
	}
}

func TestLateSyncReceiptRejectsStaleEvidence(t *testing.T) {
	for _, tc := range []struct{ name, change, endpoint string }{
		{name: "different endpoint", endpoint: "other"},
		{name: "rebound", change: "UPDATE sessions SET orca_id='other'"},
		{name: "manual protection", change: "UPDATE sessions SET manual=1,protection_epoch=protection_epoch+1"},
		{name: "manual title", change: "UPDATE sessions SET title='manual'"},
		{name: "new generation", change: "UPDATE sessions SET revision='newer'"},
		{name: "expired", change: "UPDATE title_operations SET expires_at=1"},
		{name: "newer operative event", change: `INSERT INTO events(id,agent,session_id,revision,base,title,
			status,orca_id,orca_base,orca_origin,sync_status,created,updated)
			SELECT 'newer',agent,session_id,'newer',base,title,'applied',orca_id,orca_base,orca_origin,
				'failed',created,updated FROM events`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engineAt(t, t.TempDir(), nil)
			send, _ := stageUnconfirmedSync(t, e, false)
			target := tc.endpoint
			if target == "" {
				target = "endpoint"
			}
			if tc.change != "" {
				if _, err := e.db.Exec(tc.change); err != nil {
					t.Fatal(err)
				}
			}
			e.syncer = func(context.Context, string, string, string) error {
				t.Fatal("stale receipt reached the worker")
				return nil
			}
			if err := RecordSyncReceipt(send, target); !errors.Is(err, ErrSyncStale) {
				t.Fatalf("stale receipt accepted: %v", err)
			}
			if worked, err := e.processSync(); worked || err != nil {
				t.Fatal(worked, err)
			}
			var status, managed string
			var receipt bool
			err := e.db.QueryRow(`SELECT sync_status,orca_managed,write_receipt FROM events e JOIN sessions USING(agent,session_id)
				JOIN title_operations o ON o.op_id='orca:'||e.id WHERE e.id=?`, getSyncIntent(send).job.id).Scan(&status, &managed, &receipt)
			if err != nil || status != "readback_required" || managed != "" || receipt {
				t.Fatalf("old operation changed: %q %q %t %v", status, managed, receipt, err)
			}
		})
	}
}

func TestSyncRetryWithReceiptOnlyReadsAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		name    string
		matched bool
	}{
		{name: "old title"},
		{name: "matching title", matched: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			before := engineAt(t, dir, nil)
			send, writes := stageUnconfirmedSync(t, before, true)
			id := getSyncIntent(send).job.id
			if err := before.Close(); err != nil {
				t.Fatal(err)
			}
			after := engineAt(t, dir, nil)
			after.setSyncRetryDelays(nil)
			reads := 0
			after.syncer = func(ctx context.Context, _, old, desired string) error {
				reads++
				if err := BeginSyncWrite(ctx, "endpoint"); !errors.Is(err, ErrSyncReadPending) {
					t.Fatalf("recovery authorized another send: %v", err)
				}
				if tc.matched {
					return InspectSyncEndpoint(ctx, "endpoint", desired, "manual")
				}
				return InspectSyncEndpoint(ctx, "endpoint", old, "auto")
			}
			list := call[registryList](t, after, "records.sessions.list", registryListRequest{})
			if len(list.Items) != 1 || len(list.Items[0].Actions) != 1 ||
				list.Items[0].Actions[0] != (registryAction{Kind: "retry", EventID: id}) {
				t.Fatalf("readback path missing from registry: %+v", list.Items)
			}
			if !call[accepted](t, after, "sync.retry", idRequest{ID: id}).Accepted ||
				call[accepted](t, after, "sync.retry", idRequest{ID: id}).Accepted {
				t.Fatal("readback retry admission was not idempotent")
			}
			if worked, err := after.processSync(); !worked || err != nil {
				t.Fatal(worked, err)
			}
			want := "readback_required"
			if tc.matched {
				want = "synced"
			}
			if got := latest(t, after).SyncStatus; got != want || writes != 1 || reads != 1 {
				t.Fatalf("status=%s, want %s, writes=%d reads=%d", got, want, writes, reads)
			}
		})
	}
}
