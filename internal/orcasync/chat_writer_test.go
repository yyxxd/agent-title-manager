package orcasync

import (
	"context"
	"encoding/json"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func replayPinnedChat(t *testing.T, agent, peer string, hostRevisions ...string) {
	t.Helper()
	const orcaID, nativeID = "host-chat", "native-session"
	namedNative := strings.HasPrefix(peer, "ordinary-native-title-")
	revision, hostRevision := "current-turn", "current-turn"
	if len(hostRevisions) != 0 {
		hostRevision = hostRevisions[0]
		revision = engine.DigestTitle("native transcript round " + hostRevision)
	}
	scope, profile := engine.DigestTitle("fixture account"), engine.DigestTitle("fixture profile")
	mode := engine.OrcaChatForward
	wantNative := "confirmed"
	if agent == "antigravity" {
		mode = engine.OrcaChatOnly
		wantNative = "not_synced"
	}
	var opens, sends, orcaReads, nativeReads, modelCalls atomic.Int32
	var changed atomic.Bool
	paused, resume := make(chan struct{}), make(chan struct{})
	finished := make(chan struct{}, 1)
	resumeSend := sync.OnceFunc(func() { close(resume) })
	defer resumeSend()
	integration := &Integration{Enabled: func(context.Context, string) (bool, error) { return true, nil }}
	integration.chat = func(ctx context.Context, _, _, _, _, _ string) (*verifiedOrcaChatWriter, error) {
		source := orcaSource{"runtime-fixture", profile}
		reconnect := opens.Add(1) > 1
		if reconnect && peer == "wrong-runtime" {
			source.RuntimeID = "other-runtime"
		}
		beforeReply := func() {}
		if reconnect && peer == "lock-before-reply" {
			beforeReply = func() {
				close(paused)
				select {
				case <-resume:
				case <-ctx.Done():
				}
			}
		}
		var attested atomic.Pointer[string]
		pipe, err := fixtureChatPipe(ctx, t, source, &sends, &changed, peer, beforeReply, &attested)
		if err != nil {
			return nil, err
		}
		pipe.incarnation = "fixture-profile+process+artifact"
		if reconnect && peer == "restarted" {
			pipe.incarnation = "fixture-profile+new-process+artifact"
		}
		if reconnect && (peer == "lock-before-frame" || peer == "rebind-before-frame") {
			pipe.conn = &pausedChatDeadline{Conn: pipe.conn, ctx: ctx, paused: paused, resume: resume}
		}
		w := &verifiedOrcaChatWriter{pipe: pipe, mode: mode,
			readOrca: func(context.Context) (orcaChatTitle, error) {
				orcaReads.Add(1)
				o := orcaChatTitle{ID: orcaID, Scope: scope, Revision: hostRevision, Title: "Orca baseline", Origin: "auto"}
				if namedNative {
					o.NativeRevision = revision
					if peer != "ordinary-native-title-unproven" {
						o.ProviderBaseline = autoNativeTitle
					}
				}
				if reconnect && peer == "host-turn-moved" {
					o.Revision = "other-host-turn"
				}
				if reconnect && peer == "ordinary-auto-drift" {
					o.Title = "New automatic baseline"
				}
				if changed.Load() || reconnect && peer == "ordinary-already-equal" {
					o.Title, o.Origin = fixtureChatTitle, "manual"
				}
				return o, nil
			},
			readNative: func(context.Context) (orcaChatTitle, error) {
				reads := nativeReads.Add(1)
				n := orcaChatTitle{ID: nativeID, Scope: scope, Revision: revision}
				if namedNative {
					n.Title = autoNativeTitle
					if peer == "ordinary-native-title-moved" && reads >= 3 || peer == "ordinary-native-title-late" && changed.Load() {
						n.Title = "Hand edited native title"
					}
				}
				if reconnect && peer == "native-turn-moved" {
					n.Revision = "other-native-turn"
				}
				if changed.Load() && mode == engine.OrcaChatForward && peer != "stale-native-readback" && peer != "ordinary-stale-native" {
					if peer != "ordinary-delayed-native" || reads >= 4 {
						n.Title = fixtureChatTitle
					}
				}
				return n, nil
			},
			changed: func(_ context.Context, request string) (bool, error) {
				id := attested.Load()
				return id != nil && *id == request, nil
			}}
		if strings.HasPrefix(peer, "ordinary-") {
			w.changed = nil
			w.acceptMatchingReply = true
		}
		if namedNative {
			w.physical = "physical fixture"
		}
		return w, nil
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		modelCalls.Add(1)
		content, _ := json.Marshal(map[string]string{"action": "rename", "reason": "goal", "title": fixtureChatTitle})
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(content)}}}})
	}))
	defer api.Close()
	core, err := engine.Open(t.TempDir(), func(ctx context.Context, id, before, title string) error {
		defer func() {
			select {
			case finished <- struct{}{}:
			default:
			}
		}()
		target, _ := engine.SyncTargetFromContext(ctx)
		return integration.SyncVerified(ctx, id, before, title, target.Agent, target.SessionID, target.NativeHandle)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	call := func(ctx context.Context, method string, params any) []byte {
		t.Helper()
		raw, _ := json.Marshal(params)
		result, err := core.Handle(ctx, method, raw)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		wire, _ := json.Marshal(result)
		return wire
	}
	call(ctx, "settings.save", map[string]string{"provider": "api", "apiBaseUrl": api.URL + "/v1", "apiModel": "fixture"})
	if err := core.ObserveSessions(ctx, engine.SessionSource{Agent: agent, Entry: "orca", Scope: profile},
		[]engine.SessionSighting{{SessionID: orcaID, NativeID: nativeID, NativeScope: scope,
			Revision: hostRevision, State: "ready", Verified: true}}, nil); err != nil {
		t.Fatal(err)
	}
	b := Binding{ID: orcaID, Handle: nativeID, Title: "Orca baseline", Origin: "auto", Surface: "chat"}
	integration.bindVerifiedChat(ctx, &b, agent, nativeID, scope)
	if peer == "ordinary-native-title-unproven" {
		if b.ChatWriter != "" || sends.Load() != 0 {
			t.Fatal("named native title without first-round proof became writable")
		}
		return
	}
	if b.ChatWriter != mode {
		t.Fatal("same-connection binding did not retain the capability")
	}
	var eligibility struct {
		Epoch              int64
		ObservationVersion string
	}
	lookup := map[string]string{"agent": agent, "sessionId": nativeID, "revision": revision}
	if err := json.Unmarshal(call(ctx, "event.eligibility", lookup), &eligibility); err != nil {
		t.Fatal(err)
	}
	bound := engine.WithOrcaIngressBinding(ctx, engine.OrcaIngressEvidence{Agent: agent, SessionID: nativeID,
		Revision: revision, Scope: scope, OrcaID: b.ID, NativeHandle: b.Handle, Surface: b.Surface,
		TargetIdentity: b.TargetIdentity, Instance: b.RuntimeIdentity, Writer: b.ChatWriter, HostRevision: hostRevision,
		RegistryScope: profile, NativeBaseline: b.NativeBaseline})
	origin := "auto"
	if namedNative {
		origin = "unknown" // The native hook supplies the title without inferring its source.
	}
	var result struct{ Accepted bool }
	err = json.Unmarshal(call(bound, "event.submit", map[string]any{"agent": agent, "sessionId": nativeID, "revision": revision,
		"currentTitle": b.NativeBaseline, "titleOrigin": origin, "orcaSessionId": b.ID, "orcaNativeHandle": b.Handle, "orcaTitle": b.Title, "orcaTitleOrigin": b.Origin,
		"originalGoal": "Fix a synthetic build path", "turns": []map[string]string{
			{"role": "user", "text": "Fix the synthetic build path"}, {"role": "assistant", "text": "I located the bad path."},
		}, "protectionEpoch": eligibility.Epoch, "observation": map[string]string{"version": eligibility.ObservationVersion, "scope": scope},
	}), &result)
	if err != nil || !result.Accepted {
		t.Fatalf("event submission: %+v %v", result, err)
	}
	if peer == "native-turn-moved" || peer == "host-turn-moved" || peer == "ordinary-native-title-moved" {
		assertMovedRoundUnsent(t, ctx, finished, &sends)
		return
	}
	switch peer {
	case "lock-before-frame", "rebind-before-frame", "lock-before-reply":
		select {
		case <-paused:
		case <-ctx.Done():
			t.Fatal("chat did not reach the send barrier")
		}
		if peer == "rebind-before-frame" {
			if err := core.ObserveSessions(ctx, engine.SessionSource{Agent: agent, Entry: "orca", Scope: profile},
				[]engine.SessionSighting{{SessionID: orcaID, NativeID: "replacement-native", NativeScope: scope,
					Revision: revision, State: "ready", Verified: true, PreviousGeneration: 1}}, nil); err != nil {
				t.Fatal(err)
			}
		} else {
			call(ctx, "event.submit", map[string]any{"agent": agent, "sessionId": nativeID, "revision": revision,
				"currentTitle": "Hand edited native title", "titleOrigin": "manual", "nativeTitleOnly": true, "sourceScope": scope,
				"orcaSessionId": orcaID, "orcaNativeHandle": nativeID, "orcaTitle": b.Title, "orcaTitleOrigin": b.Origin, "turns": []any{}})
			var protection struct{ Locked bool }
			if err := json.Unmarshal(call(ctx, "event.eligibility", lookup), &protection); err != nil || !protection.Locked {
				t.Fatalf("manual protection did not commit while transport was paused: %s", peer)
			}
		}
		resumeSend()
		select {
		case <-finished:
		case <-ctx.Done():
			t.Fatal("send did not finish after the barrier")
		}
		want := int32(0)
		if peer == "lock-before-reply" {
			want = 1
		}
		if sends.Load() != want {
			t.Fatalf("write crossed the protection boundary: sends=%d, want %d", sends.Load(), want)
		}
		if peer != "rebind-before-frame" {
			var protection struct{ Locked bool }
			if err := json.Unmarshal(call(ctx, "event.eligibility", lookup), &protection); err != nil || !protection.Locked {
				t.Fatal("late transport result displaced the local manual lock")
			}
		}
		return
	}
	for {
		var records struct {
			Items []struct{ OrcaStatus, NativeStatus, OrcaTitle string }
		}
		_ = json.Unmarshal(call(ctx, "records.sessions.list", struct{}{}), &records)
		if len(records.Items) == 1 {
			r := records.Items[0]
			if peer == "ordinary-already-equal" && (r.OrcaStatus == "unchanged" || r.OrcaStatus == "skipped") {
				if sends.Load() != 0 || r.OrcaTitle != "" {
					t.Fatalf("preexisting name was attributed: %+v", r)
				}
				return
			}
			ambiguous := peer == "unattributed-same-name" || peer == "unattributed-change"
			if ambiguous && r.OrcaStatus == "synced" {
				t.Fatalf("same-name acknowledgement was credited: %+v", r)
			}
			if ambiguous && r.OrcaStatus == "pending" && orcaReads.Load() >= 3 {
				if sends.Load() != 1 || r.OrcaTitle != "" {
					t.Fatalf("same-name acknowledgement was credited or retried: %+v", r)
				}
				return
			}
			if (peer == "wrong-runtime" || peer == "restarted") && r.OrcaStatus == "skipped" {
				if sends.Load() != 0 || r.OrcaTitle != "" {
					t.Fatal("wrong instance was attributed a write")
				}
				return
			}
			if (peer == "stale-native-readback" || peer == "lost-receipt" || peer == "ordinary-stale-native" ||
				peer == "ordinary-lost-reply" || peer == "ordinary-wrong-name" || peer == "ordinary-native-title-late") &&
				nativeReads.Load() >= 3 && (r.OrcaStatus == "pending" || peer == "ordinary-native-title-late" && r.OrcaStatus == "readback_required") {
				if sends.Load() != 1 || r.OrcaTitle != "" || r.NativeStatus == "confirmed" {
					t.Fatalf("unconfirmed write became attributed: %+v, sends=%d", r, sends.Load())
				}
				return
			}
			if (peer == "same" || peer == "ordinary-match" || peer == "ordinary-user-picked-same-name" ||
				peer == "ordinary-auto-drift" || peer == "ordinary-delayed-native" || peer == "ordinary-native-title-proven") && r.OrcaStatus == "synced" {
				wantReads := int32(3)
				if peer == "ordinary-delayed-native" || namedNative {
					wantReads = 4
				}
				if sends.Load() != 1 || orcaReads.Load() != wantReads || nativeReads.Load() != wantReads ||
					modelCalls.Load() != 1 || r.OrcaTitle != fixtureChatTitle || r.NativeStatus != wantNative {
					t.Fatalf("wrong replay result: %+v, sends=%d, reads=%d/%d, models=%d",
						r, sends.Load(), orcaReads.Load(), nativeReads.Load(), modelCalls.Load())
				}
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("queue failed to settle: %+v; opens=%d sends=%d models=%d", records, opens.Load(), sends.Load(), modelCalls.Load())
		case <-time.After(20 * time.Millisecond):
		}
	}
}
