package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegistryRecoveredInboxAndTwoIndependentReadbacks(t *testing.T) {
	for _, loseOrcaResponse := range []bool{false, true} {
		name := "confirmed"
		if loseOrcaResponse {
			name = "lost-orca-receipt"
		}
		t.Run(name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			scope := strings.Repeat("a", 64)
			source := SessionSource{"codex", "orca", strings.Repeat("b", 64)}
			item := SessionSighting{SessionID: "orca-test", NativeID: "native-test", NativeScope: scope,
				State: "ready", Revision: "fingerprint", Verified: true}
			e := engineAt(t, dir, nil)
			if err := e.ObserveSessions(ctx, source, []SessionSighting{item}, nil); err != nil {
				t.Fatal(err)
			}
			if started, err := e.StartRegistryRecovery(ctx, source, &item); err != nil || !started {
				t.Fatalf("claim recovery: %v %v", started, err)
			}
			token, err := e.RegistryRecoveryToken(ctx, source, item)
			if err != nil || token == "" {
				t.Fatalf("no persisted recovery token: %v", err)
			}
			empty, zero := "", int64(0)
			p := submission{Agent: source.Agent, SessionID: item.NativeID, Revision: "native-turn", TitleOrigin: "auto",
				Observation: &eventObservation{Scope: scope}, ProtectionEpoch: &zero,
				Turns: []turn{{Role: "user", Text: "检查构建路径"}, {Role: "assistant", Text: "完成检查"}}}
			meta, _ := json.Marshal(p)
			var body map[string]any
			_ = json.Unmarshal(meta, &body)
			body["hostSessionHint"] = item.SessionID
			if loseOrcaResponse {
				body["recoveryToken"] = token
			}
			first, duplicate, err := e.EnqueueInbox(ctx, "initial", p.Agent, p.SessionID, body)
			if err != nil || duplicate || first.Status != InboxReceived {
				t.Fatalf("queue acceptance: %+v %v %v", first, duplicate, err)
			}
			body["recoveryToken"] = token
			if !loseOrcaResponse {
				linked, duplicate, err := e.EnqueueInbox(ctx, "recover-live-hook", p.Agent, p.SessionID, body)
				if err != nil || !duplicate || linked.IdempotencyKey != first.IdempotencyKey {
					t.Fatalf("recovery failed to claim the existing Hook: %+v %v %v", linked, duplicate, err)
				}
			}
			if needsBinding, err := e.RegistryNeedsBinding(ctx, first.IdempotencyKey); err != nil || !needsBinding {
				t.Fatalf("delivery lost its Orca binding requirement: %v %v", needsBinding, err)
			}
			if err := e.FinishRegistryRecovery(ctx, source, item, true); err != nil {
				t.Fatal(err)
			}
			assertRegistryPhase(t, e, source, item, "queued")
			if status, err := e.MarkInboxRetry(ctx, first.IdempotencyKey, "external_forward_failed", "", "", p.Revision); err != nil || status != InboxRetryableFailed {
				t.Fatalf("delivery failure: %q %v", status, err)
			}
			assertRegistryPhase(t, e, source, item, "delivery_retry")
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = engineAt(t, dir, nil)
			httpProvider(t, e, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(usageReply)) })
			next, duplicate, err := e.EnqueueInbox(ctx, "new-version-from-resume", p.Agent, p.SessionID, body)
			if err != nil || !duplicate || next.IdempotencyKey != first.IdempotencyKey {
				t.Fatalf("duplicated queue on restart: %+v %v %v", next, duplicate, err)
			}
			if _, err := e.db.Exec(`UPDATE event_inbox SET next_retry_at=1 WHERE idempotency_key=?`, next.IdempotencyKey); err != nil {
				t.Fatal(err)
			}
			claim, err := e.ClaimDueInbox(ctx, 1)
			if err != nil || len(claim) != 1 || claim[0].IdempotencyKey != next.IdempotencyKey {
				t.Fatalf("retry not claimed: %+v %v", claim, err)
			}
			p.IngressKey, p.OrcaID, p.OrcaTitle, p.OrcaOrigin, p.OrcaNativeHandle = next.IdempotencyKey, item.SessionID, &empty, "auto", item.NativeID
			if result := call[accepted](t, e, "event.submit", p); !result.Accepted {
				t.Fatalf("retry did not reach engine: %+v", result)
			}
			eventually(t, func() bool {
				phase, _, _ := e.refreshRegistryRecovery(ctx, source, item)
				return phase == "awaiting_native_host"
			})
			request := scopedClaimRequest{claimRequest: claimRequest{Agent: p.Agent, SessionID: p.SessionID, Revision: p.Revision}, SourceScope: scope, NativeWriteProtocol: 1}
			res := call[claimResponse](t, e, "title.claim", request)
			if res.Candidate == nil {
				t.Fatalf("no native permit: %+v", res)
			}
			request.ID, request.WriteToken = res.Candidate.ID, res.Candidate.WriteToken
			if permitted := call[claimResponse](t, e, "title.claim", request); permitted.Status != "authorized" {
				t.Fatalf("native permission: %+v", permitted)
			}
			nativeFile, orcaFile := filepath.Join(dir, "native-title"), filepath.Join(dir, "orca-title")
			// Two separate on-disk fixture hosts. No success is recorded until each is read again.
			if err := os.WriteFile(nativeFile, []byte(res.Candidate.Title), 0600); err != nil {
				t.Fatal(err)
			}
			observed, err := os.ReadFile(nativeFile)
			if err != nil {
				t.Fatal(err)
			}
			unscoped := request
			unscoped.ID, unscoped.WriteToken = "", ""
			unscoped.CurrentTitle = string(observed)
			if lost := call[claimResponse](t, e, "title.claim", unscoped); lost.Status != "readback_pending" || lost.Candidate != nil {
				t.Fatalf("lost native receipt allowed another write: %+v", lost)
			}
			assertRegistryPhase(t, e, source, item, "native_readback_pending")
			ack := scopedAckRequest{ackRequest: ackRequest{Agent: p.Agent, SessionID: p.SessionID, ID: request.ID,
				ObservedTitle: string(observed)}, SourceScope: scope, WriteToken: request.WriteToken}
			for range 2 {
				if got := call[accepted](t, e, "title.ack", ack); !got.Accepted {
					t.Fatalf("native receipt rejected: %+v", got)
				}
			}
			assertRegistryPhase(t, e, source, item, "orca_readback_pending")
			job, err := e.nextSync()
			if err != nil || job == nil {
				t.Fatalf("missing Orca intent: %v", err)
			}
			intent := &syncIntent{engine: e, job: *job}
			write := context.WithValue(ctx, syncTargetKey{}, syncTargetState{intent: intent,
				check: func(ctx context.Context, _, _ string) error { return job.check(ctx, e.db) }})
			if err := InspectSyncEndpoint(write, "isolated-orca", "", "auto"); err != nil {
				t.Fatal(err)
			}
			if err := BeginSyncWrite(write, "isolated-orca"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(orcaFile, observed, 0600); err != nil {
				t.Fatal(err)
			}
			if err := BeginSyncWrite(write, "isolated-orca"); !errors.Is(err, ErrSyncReadPending) {
				t.Fatalf("second Orca write granted: %v", err)
			}
			if !loseOrcaResponse {
				if err := RecordSyncReceipt(write, "isolated-orca"); err != nil {
					t.Fatal(err)
				}
			}
			separate, err := os.ReadFile(orcaFile)
			if err != nil || string(separate) != string(observed) {
				t.Fatalf("fixture title mismatch: %q %v", separate, err)
			}
			read := InspectSyncEndpoint(write, "isolated-orca", string(separate), "auto")
			if _, err := e.finishSync(ctx, *job, read); err != nil {
				t.Fatal(err)
			}
			phase := "completed"
			if loseOrcaResponse {
				phase = "orca_readback_pending"
			}
			if _, err := e.refreshRegistryReceiptPage(ctx, 0); err != nil {
				t.Fatal(err)
			}
			var persisted string
			if err := e.db.QueryRow(`SELECT phase FROM session_recovery_attempts WHERE token=?`, token).Scan(&persisted); err != nil || persisted != phase {
				t.Fatalf("receipt phase without a fresh scan = %q, want %q: %v", persisted, phase, err)
			}
			assertRegistryPhase(t, e, source, item, phase)
			var count int
			if err := e.db.QueryRow(`SELECT count(*) FROM event_inbox`).Scan(&count); err != nil || count != 1 {
				t.Fatalf("more than one intake: %d, %v", count, err)
			}
			if started, err := e.StartRegistryRecovery(ctx, source, &item); err != nil || started {
				t.Fatalf("unexpected repeat after readback: %v %v", started, err)
			}
		})
	}
}

func assertRegistryPhase(t *testing.T, e *Engine, source SessionSource, item SessionSighting, want string) {
	t.Helper()
	phase, _, err := e.refreshRegistryRecovery(t.Context(), source, item)
	if err != nil || phase != want {
		t.Fatalf("recovery phase %q (want %q): %v", phase, want, err)
	}
}
