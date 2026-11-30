package orcasync

import (
	"context"
	"errors"
	"testing"
)

func TestPhase2ManagedConversationUserSourceFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		match  func(context.Context, string, string, string, string) (bool, error)
		want   error
		writes int
	}{
		{"nil", nil, ErrSkipped, 0},
		{"false", func(context.Context, string, string, string, string) (bool, error) { return false, nil }, ErrSkipped, 0},
		{"error", func(context.Context, string, string, string, string) (bool, error) {
			return false, errors.New("ledger unavailable")
		}, ErrSkipped, 0},
		{"managed", func(context.Context, string, string, string, string) (bool, error) { return true, nil }, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &cliFixture{t: t, title: "Antigravity Chat", write: true, agent: "antigravity"}
			err := syncWithChecks(context.Background(), f.run, "codex_chat", "Antigravity Chat", "规范标题", "antigravity", nativeFixture, nativeFixture, syncChecks{
				read:         func(context.Context, string, string, string) (string, error) { return "规范标题", nil },
				origin:       func(context.Context, string, string, string) string { return titleManual },
				matchManaged: tc.match,
			})
			if !errors.Is(err, tc.want) || f.writes != tc.writes {
				t.Fatalf("status %v writes %d want %v %d", err, f.writes, tc.want, tc.writes)
			}
		})
	}
}
