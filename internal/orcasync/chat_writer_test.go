package orcasync

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

const fixtureChatTitle = "🧩 构建｜修复路径"

func TestOrdinaryChatQueueUsesOnePinnedSend(t *testing.T) {
	for _, agent := range []string{"codex", "claude", "antigravity"} {
		cases := []string{"same", "wrong-runtime", "restarted"}
		if agent == "codex" {
			cases = append(cases, "stale-native-readback", "lost-receipt")
		}
		for _, peer := range cases {
			t.Run(agent+"/"+peer, func(t *testing.T) { replayPinnedChat(t, agent, peer) })
		}
	}
}

func replayPinnedChat(t *testing.T, agent, peer string) {
	t.Helper()
	const orcaID, nativeID, revision = "host-chat", "native-session", "current-turn"
	scope, profile := engine.DigestTitle("fixture account"), engine.DigestTitle("fixture profile")
	mode := engine.OrcaChatForward
	wantNative := "confirmed"
	if agent == "antigravity" {
		mode = engine.OrcaChatOnly
		wantNative = "not_synced"
	}
	var opens, sends, orcaReads, nativeReads, modelCalls atomic.Int32
	var changed atomic.Bool
	integration := &Integration{Enabled: func(context.Context, string) (bool, error) { return true, nil }}
	integration.chat = func(ctx context.Context, _, _, _, _, _ string) (*verifiedOrcaChatWriter, error) {
		source := orcaSource{"runtime-fixture", profile}
		reconnect := opens.Add(1) > 1
		if reconnect && peer == "wrong-runtime" {
			source.RuntimeID = "other-runtime"
		}
		pipe, err := fixtureChatPipe(ctx, t, source, &sends, &changed, peer == "lost-receipt")
		if err != nil {
			return nil, err
		}
		pipe.incarnation = "fixture-profile+process+artifact"
		if reconnect && peer == "restarted" {
			pipe.incarnation = "fixture-profile+new-process+artifact"
		}
		return &verifiedOrcaChatWriter{pipe: pipe, mode: mode,
			readOrca: func(context.Context) (orcaChatTitle, error) {
				orcaReads.Add(1)
				o := orcaChatTitle{ID: orcaID, Scope: scope, Revision: revision, Title: "Orca baseline", Origin: "auto"}
				if changed.Load() {
					o.Title, o.Origin = fixtureChatTitle, "manual"
				}
				return o, nil
			},
			readNative: func(context.Context) (orcaChatTitle, error) {
				nativeReads.Add(1)
				n := orcaChatTitle{ID: nativeID, Scope: scope, Revision: revision}
				if changed.Load() && mode == engine.OrcaChatForward && peer != "stale-native-readback" {
					n.Title = fixtureChatTitle
				}
				return n, nil
			}}, nil
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		modelCalls.Add(1)
		content, _ := json.Marshal(map[string]string{"action": "rename", "reason": "goal", "title": fixtureChatTitle})
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(content)}}}})
	}))
	defer api.Close()
	core, err := engine.Open(t.TempDir(), func(ctx context.Context, id, before, title string) error {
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
			Revision: revision, State: "ready", Verified: true}}, nil); err != nil {
		t.Fatal(err)
	}
	b := Binding{ID: orcaID, Handle: nativeID, Title: "Orca baseline", Origin: "auto", Surface: "chat"}
	integration.bindVerifiedChat(ctx, &b, agent, nativeID, scope)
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
		TargetIdentity: b.TargetIdentity, Instance: b.RuntimeIdentity, Writer: b.ChatWriter})
	var result struct{ Accepted bool }
	err = json.Unmarshal(call(bound, "event.submit", map[string]any{"agent": agent, "sessionId": nativeID, "revision": revision,
		"currentTitle": "", "titleOrigin": "auto", "orcaSessionId": b.ID, "orcaNativeHandle": b.Handle, "orcaTitle": b.Title, "orcaTitleOrigin": b.Origin,
		"originalGoal": "Fix a synthetic build path", "turns": []map[string]string{
			{"role": "user", "text": "Fix the synthetic build path"}, {"role": "assistant", "text": "I located the bad path."},
		}, "protectionEpoch": eligibility.Epoch, "observation": map[string]string{"version": eligibility.ObservationVersion, "scope": scope},
	}), &result)
	if err != nil || !result.Accepted {
		t.Fatalf("event submission: %+v %v", result, err)
	}
	for {
		var records struct {
			Items []struct{ OrcaStatus, NativeStatus, OrcaTitle string }
		}
		_ = json.Unmarshal(call(ctx, "records.sessions.list", struct{}{}), &records)
		if len(records.Items) == 1 {
			r := records.Items[0]
			if (peer == "wrong-runtime" || peer == "restarted") && r.OrcaStatus == "skipped" {
				if sends.Load() != 0 || r.OrcaTitle != "" {
					t.Fatal("wrong instance was attributed a write")
				}
				return
			}
			if (peer == "stale-native-readback" || peer == "lost-receipt") &&
				nativeReads.Load() >= 3 && r.OrcaStatus == "pending" {
				if sends.Load() != 1 || r.OrcaTitle != "" || r.NativeStatus == "confirmed" {
					t.Fatalf("unconfirmed write became attributed: %+v, sends=%d", r, sends.Load())
				}
				return
			}
			if peer == "same" && r.OrcaStatus == "synced" {
				if sends.Load() != 1 || orcaReads.Load() != 3 || nativeReads.Load() != 3 ||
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

func fixtureChatPipe(ctx context.Context, t *testing.T, source orcaSource, sends *atomic.Int32, changed *atomic.Bool, loseReceipt bool) (*authenticatedOrcaPipe, error) {
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		dec, enc := json.NewDecoder(server), json.NewEncoder(server)
		for {
			var req struct {
				ID, Method, AuthToken string
				ExpectedRuntimeSource *orcaSource
				Params                map[string]any
			}
			if dec.Decode(&req) != nil {
				return
			}
			result := map[string]any{"runtimeId": source.RuntimeID, "hostDescriptor": map[string]string{"installationId": source.SourceID}}
			switch req.Method {
			case "status.get":
			case "agentSession.rename":
				if req.AuthToken != "fixture-auth" || req.ExpectedRuntimeSource == nil || *req.ExpectedRuntimeSource != source ||
					req.Params["sessionId"] != "host-chat" || req.Params["expectedName"] != "Orca baseline" || req.Params["name"] != fixtureChatTitle {
					t.Error("rename was not addressed to the observed peer and baseline")
					return
				}
				sends.Add(1)
				changed.Store(true)
				if loseReceipt {
					return
				}
				result = map[string]any{"applied": true, "name": fixtureChatTitle}
			default:
				t.Errorf("unexpected pipe method: %s", req.Method)
				return
			}
			if enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": result}) != nil {
				return
			}
		}
	}()
	return authenticateOrcaPipe(ctx, client, source, "fixture-auth", func() bool { return true })
}
