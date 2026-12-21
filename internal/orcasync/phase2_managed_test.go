package orcasync

import (
	"context"
	"errors"
	"testing"
)

func TestPhase2ManagedConversationUserSourceFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		match  func(context.Context, string, string, string, string, string) (bool, error)
		want   error
		writes int
	}{
		{"nil", nil, ErrSkipped, 0},
		{"false", func(context.Context, string, string, string, string, string) (bool, error) { return false, nil }, ErrSkipped, 0},
		{"error", func(context.Context, string, string, string, string, string) (bool, error) {
			return false, errors.New("ledger unavailable")
		}, ErrSkipped, 0},
		{"managed", func(_ context.Context, agent, native, host, scope, title string) (bool, error) {
			return agent == "antigravity" && native == nativeFixture && host == "codex_chat" && scope == "fixture-scope" && title == "Antigravity Chat", nil
		}, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &cliFixture{t: t, title: "Antigravity Chat", write: true, agent: "antigravity"}
			run := func(ctx context.Context, args ...string) ([]byte, error) {
				if args[0] == "agent" && args[1] == "show" && args[2] == nativeFixture {
					return providerMapping("codex_chat")
				}
				return f.run(ctx, args...)
			}
			err := syncWithChecks(context.Background(), run, "codex_chat", "Antigravity Chat", "规范标题", "antigravity", nativeFixture, nativeFixture, syncChecks{
				read:   func(context.Context, string, string, string) (string, error) { return "规范标题", nil },
				origin: func(context.Context, string, string, string) string { return titleManual },
				scope:  "fixture-scope", matchManaged: tc.match,
			})
			if !errors.Is(err, tc.want) || f.writes != tc.writes {
				t.Fatalf("status %v writes %d want %v %d", err, f.writes, tc.want, tc.writes)
			}
		})
	}
}
