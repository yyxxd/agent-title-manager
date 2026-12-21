package orcasync

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func checkChatBarrier(t *testing.T, ctx context.Context, peer, agent, profile, scope, revision string,
	core *engine.Engine, b Binding, call func(context.Context, string, any) []byte, paused, finished <-chan struct{}, resumeSend func(), sends *atomic.Int32) {
	t.Helper()
	orcaID, nativeID := b.ID, b.Handle
	lookup := map[string]string{"agent": agent, "sessionId": nativeID, "revision": revision, "sourceScope": scope}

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
}
