package orcasync

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestPhase2ManagedConversationUserSourceFailsClosed(t *testing.T) {
	const id, current, target = "phase2-chat", "old title", "new title"
	placeTitle := current
	run := func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) < 2 {
			return nil, errors.New("missing command")
		}
		var result any
		switch args[0] + " " + args[1] {
		case "agent show":
			if args[2] == idPrefix+id {
				result = map[string]any{"orcaSessionId": idPrefix + id, "kind": "chat", "places": []place{{ID: idPrefix + id, Agent: "antigravity", Kind: "chat", HostID: "local", Title: &placeTitle}}}
			} else {
				return nil, errors.New("provider lookup")
			}
		case "agent list":
			result = map[string]any{"agents": []place{{ID: idPrefix + id, Agent: "antigravity", Kind: "chat", HostID: "local", Title: &placeTitle}}, "truncated": false}
		case "chat rename":
			if len(args) != 9 || args[2] != "--session" || args[3] != idPrefix+id || args[4] != "--name" || args[6] != "--environment" || args[7] != "local" || args[8] != "--json" {
				return nil, errors.New("invalid rename")
			}
			placeTitle = args[5]
		default:
			return nil, errors.New("unexpected command")
		}
		return json.Marshal(map[string]any{"ok": true, "result": result})
	}
	for _, tc := range []struct {
		name  string
		match func(context.Context, string, string, string, string) (bool, error)
		want  error
	}{
		{"nil", nil, ErrSkipped},
		{"false", func(context.Context, string, string, string, string) (bool, error) { return false, nil }, ErrSkipped},
		{"error", func(context.Context, string, string, string, string) (bool, error) {
			return false, errors.New("ledger unavailable")
		}, ErrSkipped},
		{"true", func(context.Context, string, string, string, string) (bool, error) { return true, nil }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := syncWithChecks(context.Background(), run, id, current, target, "antigravity", id, id, syncChecks{
				read:         func(context.Context, string, string, string) (string, error) { return target, nil },
				origin:       func(context.Context, string, string, string) string { return titleManual },
				matchManaged: tc.match,
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("syncWithChecks error = %v, want %v", err, tc.want)
			}
		})
	}
}
