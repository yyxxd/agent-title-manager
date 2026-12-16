package engine

import (
	"context"
	"errors"
	"testing"
)

func TestVerifiedChatLateReceiptAndReadOnlyRetry(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	e.setSyncRetryDelays(nil)
	var sent context.Context
	writes, reads := 0, 0
	e.syncer = func(ctx context.Context, _, before, _ string) error {
		intent, _ := OrcaChatSync(ctx)
		ready, err := SendOrcaChatWrite(ctx, intent.Target, before, "auto", intent.NativeBefore, false, func() error { return nil })
		if !ready || err != nil {
			t.Fatalf("write permit: %t %v", ready, err)
		}
		writes++
		sent = ctx
		return ErrSyncReadPending
	}
	stageOrcaChat(t, e, "codex", OrcaChatForward)
	if worked, err := e.processSync(); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if got := latest(t, e).SyncStatus; got != "readback_required" {
		t.Fatalf("unconfirmed send: %s", got)
	}
	intent, _ := OrcaChatSync(sent)
	if err := RecordOrcaChatChange(sent, "wrong-instance"); !errors.Is(err, ErrSyncStale) {
		t.Fatalf("receipt from a different peer: %v", err)
	}
	if err := RecordSyncReceipt(sent, intent.Target); !errors.Is(err, ErrSyncStale) {
		t.Fatalf("ordinary receipt accepted as a Chat change: %v", err)
	}
	if worked, err := e.processSync(); worked || err != nil {
		t.Fatal(worked, err)
	}
	e.syncer = func(ctx context.Context, _, before, desired string) error {
		ready, err := SendOrcaChatWrite(ctx, intent.Target, before, "auto", intent.NativeBefore, false, func() error { return nil })
		if ready || !errors.Is(err, ErrSyncReadPending) {
			t.Fatalf("old title reopened send: %t %v", ready, err)
		}
		reads++
		_, err = InspectOrcaChatEndpoint(ctx, intent.Target, desired, "manual", desired, false)
		return err
	}
	for range 2 {
		if err := RecordOrcaChatChange(sent, intent.Target); err != nil {
			t.Fatal(err)
		}
	}
	if worked, err := e.processSync(); !worked || err != nil || latest(t, e).SyncStatus != "synced" {
		t.Fatal(worked, err, latest(t, e).SyncStatus)
	}
	if worked, err := e.processSync(); worked || err != nil || writes != 1 || reads != 1 {
		t.Fatalf("duplicate reply caused work: worked=%t writes=%d reads=%d err=%v", worked, writes, reads, err)
	}
}

func TestVerifiedChatRestartDoesNotReissueUnknownSend(t *testing.T) {
	dir := t.TempDir()
	e := engineAt(t, dir, nil)
	var sends int
	e.syncer = func(ctx context.Context, _, before, _ string) error {
		intent, _ := OrcaChatSync(ctx)
		ready, err := SendOrcaChatWrite(ctx, intent.Target, before, "auto", intent.NativeBefore, false, func() error { return nil })
		if !ready || err != nil {
			t.Fatalf("write permit: %t %v", ready, err)
		}
		sends++
		if _, err := e.db.Exec("UPDATE title_operations SET write_receipt=1 WHERE op_id=?", getSyncIntent(ctx).job.operationID()); err != nil {
			t.Fatal(err)
		}
		// A pre-upgrade acknowledgement survives the restart without proof
		// that this request changed the title.
		e.cancel()
		return ErrSyncReadPending
	}
	stageOrcaChat(t, e, "codex", OrcaChatForward)
	if worked, err := e.processSync(); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := engineAt(t, dir, nil)
	reopened.setSyncRetryDelays(nil)
	reads := 0
	reopened.syncer = func(ctx context.Context, _, _, desired string) error {
		intent, _ := OrcaChatSync(ctx)
		ready, err := SendOrcaChatWrite(ctx, intent.Target, desired, "manual", desired, false, func() error { return nil })
		if ready || !errors.Is(err, ErrSyncReadPending) {
			t.Fatalf("matching titles without a receipt proved a write: %t %v", ready, err)
		}
		reads++
		return err
	}
	if worked, err := reopened.processSync(); err != nil {
		t.Fatal(worked, err)
	}
	if got := latest(t, reopened); got.SyncStatus != "readback_required" ||
		call[accepted](t, reopened, "sync.retry", idRequest{ID: got.ID}).Accepted {
		t.Fatalf("unknown operation became retryable: %+v", got)
	}
	if worked, err := reopened.processSync(); worked || err != nil || sends != 1 || reads > 1 {
		t.Fatalf("recovery was not read-only: worked=%t sends=%d reads=%d err=%v", worked, sends, reads, err)
	}
}
