package orcasync

import (
	"context"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"sync/atomic"
	"testing"
)

const autoNativeTitle = "First-round provider title"
const fixtureChatTitle = "🧩 构建｜修复路径"

func TestOrdinaryChatQueueUsesOnePinnedSend(t *testing.T) {
	for _, agent := range []string{"codex", "claude", "antigravity"} {
		cases := []string{"ordinary-bot-null", "ordinary-bot-rebound", "same", "ordinary-match", "ordinary-user-picked-same-name", "ordinary-already-equal", "wrong-runtime", "restarted"}
		if agent == "antigravity" {
			cases = append(cases, "ordinary-auto-drift", "ordinary-native-title-proven", "ordinary-native-title-unproven",
				"ordinary-native-title-moved", "ordinary-native-title-late")
		}
		if agent == "codex" || agent == "claude" {
			cases = append(cases, "ordinary-delayed-native", "ordinary-stale-native", "ordinary-lost-reply", "ordinary-wrong-name",
				"stale-native-readback", "lost-receipt", "unattributed-same-name", "unattributed-change",
				"lock-before-frame", "rebind-before-frame", "lock-before-reply")
		}
		for _, peer := range cases {
			t.Run(agent+"/"+peer, func(t *testing.T) { replayPinnedChat(t, agent, peer) })
		}
	}
}

func TestClaudeManagedBindingNeedsReceiptAndNativeBaseline(t *testing.T) {
	for _, tc := range []struct {
		name, origin, native string
		receipt, want        bool
	}{
		{"confirmed", titleManual, "held", true, true},
		{"same-name-only", titleManual, "held", false, false},
		{"native-edited", titleManual, "other", true, false},
		{"unknown", titleUnknown, "held", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			scope := engine.DigestTitle("account")
			var sends atomic.Int32
			i := Integration{MatchManaged: func(_ context.Context, agent, native, host, account, title string) (bool, error) {
				if agent != "claude" || native != "thread" || host != "host-chat" || account != scope || title != "held" {
					t.Fatal("wrong receipt lookup")
				}
				return tc.receipt, nil
			}}
			i.chat = func(ctx context.Context, _, _, _, _, _ string) (*verifiedOrcaChatWriter, error) {
				pipe, err := fixtureChatPipe(ctx, t, orcaSource{"runtime", "profile"}, &sends, new(atomic.Bool), "ordinary-match", func() {}, new(atomic.Pointer[string]))
				if err != nil {
					return nil, err
				}
				pipe.incarnation = "fixture"
				return &verifiedOrcaChatWriter{pipe: pipe, mode: engine.OrcaChatForward, physical: "workspace",
					readOrca: func(context.Context) (orcaChatTitle, error) {
						return orcaChatTitle{ID: "host-chat", Scope: scope, Revision: "second", NativeRevision: "turn", Title: "held", Origin: tc.origin}, nil
					},
					readNative: func(context.Context) (orcaChatTitle, error) {
						return orcaChatTitle{ID: "thread", Scope: scope, Revision: "turn", Title: tc.native}, nil
					},
				}, nil
			}
			b := Binding{ID: "host-chat", Handle: "thread", Title: "held", Origin: tc.origin}
			i.bindVerifiedChat(ctx, &b, "claude", "thread", scope)
			if (b.ChatWriter == engine.OrcaChatForward) != tc.want || tc.want && b.NativeBaseline != "held" || sends.Load() != 0 {
				t.Fatal(b.ChatWriter, b.NativeBaseline, sends.Load())
			}
		})
	}
}
