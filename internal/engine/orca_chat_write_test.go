package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestVerifiedChatFrameDoesNotHoldDatabaseOrOtherTargets(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	entered, release := make(chan struct{}), make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	e.setSyncRetryDelays(nil)
	e.syncer = func(ctx context.Context, _, before, _ string) error {
		intent, _ := OrcaChatSync(ctx)
		_, err := SendOrcaChatWrite(ctx, intent.Target, before, "auto", intent.NativeBefore, false, func() error {
			close(entered)
			select {
			case <-release:
				return ErrSyncReadPending
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		return err
	}
	stageOrcaChat(t, e, "codex", OrcaChatForward)
	done := make(chan error, 1)
	go func() {
		_, err := e.processSync()
		done <- err
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("frame did not start")
	}

	source := SessionSource{"codex", "orca", DigestTitle("host profile")}
	// An independent target can commit while this frame is blocked.
	if err := e.ObserveSessions(ctx, source, []SessionSighting{{
		SessionID: "other-chat", State: "discovered",
	}}, nil); err != nil {
		t.Fatalf("unrelated registry write blocked: %v", err)
	}
	rebound := make(chan error, 1)
	go func() {
		rebound <- e.ObserveSessions(ctx, source, []SessionSighting{{
			SessionID: "host-chat", NativeID: "replacement", NativeScope: DigestTitle("native account"),
			PreviousGeneration: 1, Revision: "new-turn", State: "ready", Verified: true,
		}}, nil)
	}()
	if err := e.CheckSessionBinding(ctx, readChatRegistryKey(t, e), 1, 0, DigestTitle("native account"), event("new-turn", "").SessionID, "new-turn"); err != nil {
		t.Fatalf("binding was retired while its frame was starting: %v", err)
	}
	close(release)
	released = true
	for _, step := range []<-chan error{done, rebound} {
		select {
		case err := <-step:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("frame or same-target rebind did not finish")
		}
	}
	if got := latest(t, e).SyncStatus; got != "readback_required" {
		t.Fatalf("started send lost its uncertainty: %s", got)
	}
	if _, err := orcaChatGeneration(ctx, e.db, "codex", "replacement", "host-chat", DigestTitle("native account"), "new-turn", "new-op", source.id()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("rebind made an unknown send on the same Chat retryable: %v", err)
	}
}

func readChatRegistryKey(t *testing.T, e *Engine) string {
	t.Helper()
	var key string
	if err := e.db.QueryRow("SELECT session_key FROM session_registry WHERE source_session='host-chat'").Scan(&key); err != nil {
		t.Fatal(err)
	}
	return key
}

func stageOrcaChat(t *testing.T, e *Engine, agent string, writer OrcaChatWriter, nativeRow ...bool) {
	t.Helper()
	p := event("new-turn", "")
	p.Agent, p.OrcaID, p.OrcaNativeHandle, p.OrcaOrigin = agent, "host-chat", p.SessionID, "auto"
	old := "Orca baseline"
	p.OrcaTitle = &old
	scope := DigestTitle("native account")
	source := SessionSource{agent, "orca", DigestTitle("host profile")}
	if err := e.ObserveSessions(t.Context(), source, []SessionSighting{{SessionID: p.OrcaID, NativeID: p.SessionID,
		NativeScope: scope, Revision: p.Revision, State: "ready", Verified: true}}, nil); err != nil {
		t.Fatal(err)
	}
	if len(nativeRow) != 0 {
		if err := e.ObserveSessions(t.Context(), SessionSource{agent, "native", scope}, []SessionSighting{{
			SessionID: p.SessionID, Revision: p.Revision, State: "ready", Verified: true,
		}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	e.generate = func(_ context.Context, _ attemptRequest, start func() error) modelResult {
		if err := start(); err != nil {
			t.Error(err)
		}
		return modelResult{status: "completed", decision: decision{Action: "rename", Title: goodTitle}}
	}
	state := call[titleEligibility](t, e, "event.eligibility", sessionRequest{p.Agent, p.SessionID, p.Revision, scope})
	p.Observation = &eventObservation{Version: *state.ObservationVersion, Scope: scope}
	p.ProtectionEpoch = &state.Epoch
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithOrcaIngressBinding(t.Context(), OrcaIngressEvidence{
		Agent: agent, SessionID: p.SessionID, Revision: p.Revision, Scope: scope, OrcaID: p.OrcaID, NativeHandle: p.SessionID,
		Surface: "chat", TargetIdentity: "pinned-target", Instance: "verified-instance", Writer: writer, HostRevision: p.Revision, RegistryScope: source.Scope,
	})
	result, err := e.Handle(ctx, "event.submit", raw)
	if err != nil || !result.(accepted).Accepted {
		t.Fatalf("submission: %+v %v", result, err)
	}
	eventually(t, func() bool { return revisionRecord(t, e, p.Revision).Status == "orca_candidate" })
	claim := call[claimResponse](t, e, "title.claim", scopedClaimRequest{claimRequest: claimRequest{
		Agent: agent, SessionID: p.SessionID, Revision: p.Revision}, SourceScope: scope, NativeWriteProtocol: nativeWriteProtocol})
	if claim.Candidate != nil {
		t.Fatal("native hook could race the Orca writer")
	}
}

func TestVerifiedChatAgYProjectionAlongsideNative(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	e.syncer = func(ctx context.Context, _, before, desired string) error {
		intent, _ := OrcaChatSync(ctx)
		ready, err := SendOrcaChatWrite(ctx, intent.Target, before, "auto", intent.NativeBefore, false, func() error { return nil })
		if !ready || err != nil {
			t.Fatalf("write permit: %t %v", ready, err)
		}
		if err := RecordOrcaChatChange(ctx, intent.Target); err != nil {
			return err
		}
		_, err = InspectOrcaChatEndpoint(ctx, intent.Target, desired, "manual", intent.NativeBefore, false)
		return err
	}
	stageOrcaChat(t, e, "antigravity", OrcaChatOnly, true)
	if worked, err := e.processSync(); !worked || err != nil {
		t.Fatal(worked, err)
	}
	list := call[registryList](t, e, "records.sessions.list", registryListRequest{})
	if len(list.Items) != 2 {
		t.Fatalf("expected both scoped entries: %+v", list.Items)
	}
	for _, row := range list.Items {
		if row.Entry == "orca" && (row.OrcaTitle != goodTitle || row.NativeStatus != "not_synced" || row.OrcaStatus != "synced") ||
			row.Entry == "native" && (row.OrcaTitle != "" || row.NativeStatus == "not_synced" || row.OrcaStatus == "synced") {
			t.Fatalf("status attached to wrong entry: %+v", row)
		}
	}
}

func TestVerifiedChatDoesNotSendWhenOnlyNativeMatches(t *testing.T) {
	e := engineAt(t, t.TempDir(), nil)
	e.syncer = func(ctx context.Context, _, before, desired string) error {
		intent, _ := OrcaChatSync(ctx)
		ready, err := InspectOrcaChatEndpoint(ctx, intent.Target, before, "auto", desired, false)
		if ready || !errors.Is(err, ErrSyncSkipped) {
			t.Fatalf("partial match is not a write permit: %t %v", ready, err)
		}
		return err
	}
	// Model output can't normally match the native baseline. Exercise that
	// case using a persisted candidate, as during an upgrade or recovery.
	stageOrcaChat(t, e, "codex", OrcaChatForward)
	if _, err := e.db.Exec("UPDATE events SET base=? WHERE status='orca_candidate'", goodTitle); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec("UPDATE sessions SET title=?", goodTitle); err != nil {
		t.Fatal(err)
	}
	if worked, err := e.processSync(); !worked || err != nil {
		t.Fatal(worked, err)
	}
}

func TestVerifiedChatDispatchAndReadback(t *testing.T) {
	for _, mode := range []struct {
		agent, nativeStatus string
		writer              OrcaChatWriter
	}{
		{"codex", "confirmed", OrcaChatForward},
		{"antigravity", "not_synced", OrcaChatOnly},
	} {
		t.Run(mode.agent, func(t *testing.T) {
			e := engineAt(t, t.TempDir(), nil)
			writes, reads := 0, 0
			e.syncer = func(ctx context.Context, _, before, desired string) error {
				intent, ok := OrcaChatSync(ctx)
				if !ok || intent.Writer != mode.writer {
					t.Fatal("ordinary sync queue lost the selected writer")
				}
				ready, err := InspectOrcaChatEndpoint(ctx, intent.Target, before, "auto", "", false)
				if !ready || err != nil {
					t.Fatalf("write preparation: %t %v", ready, err)
				}
				if err := BeginSyncWrite(ctx, intent.Target); !errors.Is(err, ErrSyncStale) {
					t.Fatalf("legacy sync could claim the writer: %v", err)
				}
				ready, err = SendOrcaChatWrite(ctx, intent.Target, before, "auto", "", false, func() error { return nil })
				if !ready || err != nil {
					t.Fatalf("write permit: %t %v", ready, err)
				}
				writes++
				if err := RecordOrcaChatChange(ctx, intent.Target); err != nil {
					return err
				}
				if ready, err := SendOrcaChatWrite(ctx, intent.Target, before, "auto", "", false, func() error { return nil }); ready || !errors.Is(err, ErrSyncReadPending) {
					t.Fatalf("write can be sent twice: %v", err)
				}
				native := desired
				if mode.writer == OrcaChatOnly {
					native = ""
				}
				_, err = InspectOrcaChatEndpoint(ctx, intent.Target, desired, "manual", native, false)
				reads++
				return err
			}
			stageOrcaChat(t, e, mode.agent, mode.writer)
			if worked, err := e.processSync(); !worked || err != nil || writes != 1 || reads != 1 {
				t.Fatalf("dispatch worked=%t writes=%d reads=%d error=%v", worked, writes, reads, err)
			}
			list := call[registryList](t, e, "records.sessions.list", registryListRequest{})
			if len(list.Items) != 1 || list.Items[0].OrcaTitle != goodTitle ||
				list.Items[0].OrcaStatus != "synced" || list.Items[0].NativeStatus != mode.nativeStatus {
				t.Fatalf("unexpected current projection: %+v", list.Items)
			}
			if mode.writer == OrcaChatOnly && list.Items[0].Title != "" {
				t.Fatal("Orca-only result replaced the native title")
			}
		})
	}
}

func TestVerifiedChatRefusesWrongTargetOrHandEdit(t *testing.T) {
	for _, name := range []string{"different instance", "hand edit", "native lock", "generation changed"} {
		t.Run(name, func(t *testing.T) {
			e := engineAt(t, t.TempDir(), nil)
			writes := 0
			e.syncer = func(ctx context.Context, _, before, _ string) error {
				intent, _ := OrcaChatSync(ctx)
				target, origin, locked := intent.Target, "auto", false
				switch name {
				case "different instance":
					target = "different-pinned-target"
				case "hand edit":
					before, origin = "user edit", "manual"
				case "native lock":
					locked = true
				case "generation changed":
					if _, err := e.db.Exec("UPDATE session_registry SET generation=generation+1"); err != nil {
						t.Fatal(err)
					}
				}
				if ready, err := InspectOrcaChatEndpoint(ctx, target, before, origin, "", locked); ready && err == nil {
					writes++
				}
				return ErrSyncSkipped
			}
			stageOrcaChat(t, e, "codex", OrcaChatForward)
			if worked, err := e.processSync(); !worked || err != nil || writes != 0 {
				t.Fatalf("unexpected write: worked=%t writes=%d err=%v", worked, writes, err)
			}
		})
	}
}
