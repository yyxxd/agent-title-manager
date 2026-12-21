package orcasync

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestACPObserverRecoversWriterWithoutNewTurn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", home)
	t.Setenv("NODE_TEST_CONTEXT", "isolated-acp-fixture")
	account := filepath.Join(home, "antigravity-chat")
	data := filepath.Join(account, "antigravity-acp")
	db := makeACPDatabase(t, home)
	ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
	defer cancel()
	var calls, sends, offers atomic.Int32
	var changed atomic.Bool
	var revision atomic.Pointer[string]
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		content, _ := json.Marshal(map[string]string{"action": "rename", "reason": "goal", "title": fixtureChatTitle})
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(content)}}}})
	}))
	defer api.Close()
	i := &Integration{Enabled: alwaysEnabled, ObserverProfile: t.TempDir()}
	core, err := engine.Open(t.TempDir(), func(ctx context.Context, id, old, title string) error {
		target, ok := engine.SyncTargetFromContext(ctx)
		if !ok || id != acpChat || target.Agent != "antigravity" || target.SessionID != acpNative || target.NativeHandle != acpNative {
			t.Error("wrong target")
			return ErrSkipped
		}
		return i.SyncVerified(ctx, id, old, title, target.Agent, target.SessionID, target.NativeHandle)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	if _, err := core.Handle(ctx, "settings.save", json.RawMessage(fmt.Sprintf(`{"provider":"api","apiBaseUrl":%q,"apiModel":"fixture"}`, api.URL+"/v1"))); err != nil {
		t.Fatal(err)
	}
	source := RegistrySource("antigravity", "orca")
	page, err := core.SessionSourceCheckpoint(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	i.RegisterChat = core.RegisterVerifiedChat
	time.Sleep(25 * time.Millisecond)
	now := time.Now()
	if now.UnixMilli() <= page.StartedAt {
		t.Fatal("checkpoint")
	}
	putACPFixture(t, db, data, account, acpChat, acpNative, "", now)
	putACPFixture(t, db, data, account, manualChat, manualNative, "user", now)
	if _, err := settlementStart(i.ObserverProfile, "acp", orcaDatabase(), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	title := "Orca baseline"
	i.run = func(_ context.Context, args ...string) ([]byte, error) {
		at := place{ID: acpChat, Agent: "antigravity", Kind: "chat", HostID: "local", Title: &title}
		switch strings.Join(args[:2], " ") {
		case "agent show":
			if args[2] == acpNative {
				return providerMapping(acpChat)
			}
			if args[2] == idPrefix+acpChat {
				return replyPlace(at)
			}
		case "agent list":
			return json.Marshal(map[string]any{"ok": true, "result": map[string]any{"agents": []place{at}, "truncated": false}})
		}
		return nil, fmt.Errorf("unexpected command %v", args)
	}
	i.origin = func(context.Context, string, string, string) string { return titleAuto }
	i.chat = func(ctx context.Context, agent, host, native, handle, scope string) (*verifiedOrcaChatWriter, error) {
		rev := revision.Load()
		if rev == nil {
			return nil, ErrUnavailable
		}
		if host != acpChat || native != acpNative || scope != nativeScopeDigest(data) {
			t.Error("foreign binding")
			return nil, ErrSkipped
		}
		pipe, err := fixtureChatPipe(ctx, t, orcaSource{"runtime", source.Scope}, &sends, &changed, "acp-recovery", func() {}, new(atomic.Pointer[string]))
		if err != nil {
			return nil, err
		}
		pipe.incarnation = "fixture"
		return &verifiedOrcaChatWriter{pipe: pipe, physical: "fixture", registryScope: source.Scope, mode: engine.OrcaChatOnly, acceptMatchingReply: true,
			readOrca: func(context.Context) (orcaChatTitle, error) {
				o := orcaChatTitle{ID: host, Scope: scope, Revision: "host-rev", NativeRevision: *rev, Title: title, Origin: titleAuto, CompletedAt: now.UnixMilli()}
				if changed.Load() {
					o.Title, o.Origin = fixtureChatTitle, titleManual
				}
				return o, nil
			},
			readNative: func(context.Context) (orcaChatTitle, error) {
				return orcaChatTitle{ID: native, Scope: scope, Revision: *rev}, nil
			},
		}, nil
	}
	handler := func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		result, err := core.Handle(ctx, method, raw)
		if method == "event.submit" {
			var p struct{ Revision, SessionID string }
			if json.Unmarshal(raw, &p) != nil || p.SessionID != acpNative || p.Revision == "" {
				t.Error("unexpected submission")
				return nil, ErrSkipped
			}
			b, _ := engine.OrcaIngressBinding(ctx)
			n := offers.Add(1)
			t.Logf("offer %d writer=%q result=%v err=%v", n, b.Writer, result, err)
			if n == 1 {
				if err != nil || !engine.EventNeedsWriter(result) || calls.Load() != 0 || sends.Load() != 0 {
					t.Error("weak writer was not protected")
				}
				revision.Store(&p.Revision)
			} else if p.Revision != *revision.Load() || b.Writer != engine.OrcaChatOnly {
				t.Error("retry lacked proof for original turn")
			}
		}
		return result, err
	}
	plugin, err := filepath.Abs("../../plugins/antigravity")
	if err != nil {
		t.Fatal(err)
	}
	launch := func(ctx context.Context, args ...string) (*exec.Cmd, error) {
		cmd := exec.CommandContext(ctx, "node", args...)
		cmd.Stderr = os.Stderr
		return cmd, nil
	}
	done := make(chan error, 1)
	go func() { done <- i.RunACPObserver(ctx, plugin, launch, handler) }()
	item := engine.SessionSighting{SessionID: acpChat, NativeID: acpNative, NativeScope: nativeScopeDigest(data)}
	for !core.ConfirmedChatTitle(ctx, source, item, fixtureChatTitle) {
		select {
		case err := <-done:
			t.Fatalf("observer exited: %v offers=%d calls=%d sends=%d", err, offers.Load(), calls.Load(), sends.Load())
		case <-ctx.Done():
			<-done
			t.Fatalf("no receipt: offers=%d calls=%d sends=%d", offers.Load(), calls.Load(), sends.Load())
		case <-time.After(30 * time.Millisecond):
		}
	}
	cancel()
	<-done
	if offers.Load() != 2 || calls.Load() != 1 || sends.Load() != 1 || !changed.Load() {
		t.Fatal(offers.Load(), calls.Load(), sends.Load())
	}
}
