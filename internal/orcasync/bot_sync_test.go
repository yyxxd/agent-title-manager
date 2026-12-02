package orcasync

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestLocalBotChatsForWorkspace(t *testing.T) {
	var calls []string
	run := func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if len(args) >= 2 && args[0] == "bot" && args[1] == "list" {
			return envelope(map[string]any{"bots": []map[string]string{{"id": "bot-a", "name": "哈基米"}, {"id": "bot-b", "name": "其他"}}}), nil
		}
		if len(args) >= 2 && args[0] == "bot" && args[1] == "chats" {
			if args[3] == "bot-a" {
				return envelope(map[string]any{"chats": []map[string]string{{"id": "11111111-1111-1111-1111-111111111111", "title": "创作助手"}}}), nil
			}
			return envelope(map[string]any{"chats": []any{}}), nil
		}
		return envelope(map[string]any{}), nil
	}
	got, complete := localBotChatsForWorkspace(context.Background(), run, func(id string) bool { return id != "" }, "哈基米")
	if !complete || len(got) != 1 || len(calls) != 2 || !strings.Contains(calls[1], "bot-a") {
		t.Fatalf("got=%v complete=%v calls=%v", got, complete, calls)
	}
}

func TestLocalBotChatsForWorkspaceFallback(t *testing.T) {
	var calls []string
	run := func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if len(args) >= 2 && args[0] == "bot" && args[1] == "list" {
			return envelope(map[string]any{"bots": []map[string]string{{"id": "bot-a", "name": "哈基米"}, {"id": "bot-b", "name": "其他"}}}), nil
		}
		if args[3] == "bot-a" {
			return envelope(map[string]any{"chats": []any{}}), nil
		}
		return envelope(map[string]any{"chats": []map[string]string{{"id": "11111111-1111-1111-1111-111111111111", "title": "标题"}}}), nil
	}
	got, complete := localBotChatsForWorkspace(context.Background(), run, func(id string) bool { return id != "" }, "哈基米")
	if !complete || len(got) != 1 || len(calls) != 3 {
		t.Fatalf("fallback got=%v calls=%v", got, calls)
	}
}

func envelope(v any) []byte { b, _ := json.Marshal(map[string]any{"ok": true, "result": v}); return b }
