package orcasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestLocalBotChatsChecksAllOwnersAfterMatch(t *testing.T) {
	var calls []string
	var mu sync.Mutex
	run := func(_ context.Context, args ...string) ([]byte, error) {
		mu.Lock()
		calls = append(calls, strings.Join(args, " "))
		mu.Unlock()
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
	got, complete := localBotChats(context.Background(), run, func(id string) bool { return id != "" })
	if !complete || len(got) != 1 || len(calls) != 3 || !strings.Contains(strings.Join(calls, " "), "bot-a") {
		t.Fatalf("got=%v complete=%v calls=%v", got, complete, calls)
	}
}

func TestLocalBotChatsChecksLastOwner(t *testing.T) {
	var calls []string
	var mu sync.Mutex
	run := func(_ context.Context, args ...string) ([]byte, error) {
		mu.Lock()
		calls = append(calls, strings.Join(args, " "))
		mu.Unlock()
		if len(args) >= 2 && args[0] == "bot" && args[1] == "list" {
			return envelope(map[string]any{"bots": []map[string]string{{"id": "bot-a", "name": "哈基米"}, {"id": "bot-b", "name": "其他"}}}), nil
		}
		if args[3] == "bot-a" {
			return envelope(map[string]any{"chats": []any{}}), nil
		}
		return envelope(map[string]any{"chats": []map[string]string{{"id": "11111111-1111-1111-1111-111111111111", "title": "标题"}}}), nil
	}
	got, complete := localBotChats(context.Background(), run, func(id string) bool { return id != "" })
	if !complete || len(got) != 1 || len(calls) != 3 {
		t.Fatalf("fallback got=%v calls=%v", got, calls)
	}
}

func envelope(v any) []byte { b, _ := json.Marshal(map[string]any{"ok": true, "result": v}); return b }

func rosterEnvelope(names ...string) []byte {
	bots := make([]map[string]string, len(names))
	for i, name := range names {
		bots[i] = map[string]string{"id": fmt.Sprintf("bot-%02d", i), "name": name}
	}
	return envelope(map[string]any{"bots": bots})
}

// folderBotFixture 准备一条 folder 工作区会话记录与空的 Bot 账本，返回账本库用于补充归属。
func folderBotFixture(t *testing.T, agent string) *sql.DB {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", root)
	records := makeACPDatabase(t, root)
	record := fmt.Sprintf(`{"schemaVersion":2,"sessionId":%q,"provider":%q,"location":{"executionHostId":"local","workspaceKind":"folder"}}`, acpChat, agent)
	if _, err := records.Exec(`INSERT INTO agent_session_records VALUES (?,?)`, acpChat, record); err != nil {
		t.Fatal(err)
	}
	bots, err := sql.Open("sqlite", filepath.Join(root, "orchestration.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bots.Close() })
	if _, err := bots.Exec(`CREATE TABLE bot_conversation_acts_for(session_id TEXT)`); err != nil {
		t.Fatal(err)
	}
	return bots
}

func botChatsEnvelope(id, title string) []byte {
	return envelope(map[string]any{"chats": []map[string]string{{"id": id, "title": title}}})
}

func TestBotTitlePlaceKeepsPlainFolderTitleWhenRosterIsUnavailable(t *testing.T) {
	folderBotFixture(t, "codex")
	run := func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] != "bot" || args[1] != "list" {
			return nil, fmt.Errorf("unexpected command %v", args)
		}
		names := []string{"Bot 00", "Bot 01", "Bot 02", "Bot 03", "Bot 04", "Bot 05", "Bot 06",
			"Bot 07", "Bot 08", "Bot 09", "Bot 10", "Bot 11", "Bot 12"}
		return rosterEnvelope(names...), nil
	}
	title := "My Project"
	at := place{ID: acpChat, Agent: "codex", Kind: "chat", HostID: "local", Workspace: "my-folder", Title: &title}
	got, err := botTitlePlace(context.Background(), run, at)
	if err != nil || got.Title == nil || *got.Title != title {
		t.Fatalf("普通文件夹标题不应受 Bot 名册不可用影响: %+v, %v", got, err)
	}
}

func TestBotTitlePlaceUsesFoundChatWhenAnotherBotFails(t *testing.T) {
	for _, ledger := range []bool{false, true} {
		t.Run(fmt.Sprintf("ledger=%v", ledger), func(t *testing.T) {
			bots := folderBotFixture(t, "codex")
			if ledger {
				if _, err := bots.Exec(`INSERT INTO bot_conversation_acts_for VALUES (?)`, acpChat); err != nil {
					t.Fatal(err)
				}
			}
			found := "🧩 真实标题"
			run := func(_ context.Context, args ...string) ([]byte, error) {
				switch {
				case args[0] == "bot" && args[1] == "list":
					return envelope(map[string]any{"bots": []map[string]string{
						{"id": "bot-a", "name": "创作助手"}, {"id": "bot-b", "name": "其他"},
					}}), nil
				case args[0] == "bot" && args[1] == "chats" && args[3] == "bot-a":
					return botChatsEnvelope(acpChat, found), nil
				case args[0] == "bot" && args[1] == "chats":
					return nil, errors.New("bot unavailable")
				}
				return nil, fmt.Errorf("unexpected command %v", args)
			}
			placeholder := "创作助手"
			at := place{ID: acpChat, Agent: "codex", Kind: "chat", HostID: "local", Workspace: "renamed-workspace", Title: &placeholder}
			got, err := botTitlePlace(context.Background(), run, at)
			if err != nil || got.Title == nil || *got.Title != found {
				t.Fatalf("已找到的 Bot 话题不应被其它 Bot 读取失败否决: %+v, %v", got, err)
			}
		})
	}
}

func TestBotTitlePlaceRejectsUnresolvedBotPlaceholder(t *testing.T) {
	folderBotFixture(t, "codex")
	run := func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] != "bot" || args[1] != "list" {
			return nil, fmt.Errorf("unexpected command %v", args)
		}
		names := []string{"创作助手", "Bot 01", "Bot 02", "Bot 03", "Bot 04", "Bot 05", "Bot 06",
			"Bot 07", "Bot 08", "Bot 09", "Bot 10", "Bot 11", "Bot 12"}
		return rosterEnvelope(names...), nil
	}
	placeholder := "创作助手"
	at := place{ID: acpChat, Agent: "codex", Kind: "chat", HostID: "local", Workspace: placeholder, Title: &placeholder}
	if _, err := botTitlePlace(context.Background(), run, at); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("未核对的 Bot 占位名必须拒绝: %v", err)
	}
}

func TestBotTitlePlaceUsesExactChatEvenWhenPositionLooksDefault(t *testing.T) {
	folderBotFixture(t, "codex")
	for _, tc := range []struct {
		wire, want string
		unreadable bool
	}{
		{`"Only this chat title"`, "Only this chat title", false},
		{`""`, "", false},
		{`null`, "", true},
	} {
		run := func(_ context.Context, args ...string) ([]byte, error) {
			if args[1] == "list" {
				return rosterEnvelope("Bot position"), nil
			}
			return []byte(fmt.Sprintf(`{"ok":true,"result":{"chats":[{"id":%q,"title":%s}]}}`, acpChat, tc.wire)), nil
		}
		position := "Codex Chat"
		got, err := botTitlePlace(t.Context(), run, place{ID: acpChat, Agent: "codex", Kind: "chat", HostID: "local", Title: &position})
		if tc.unreadable {
			if !errors.Is(err, ErrUnavailable) {
				t.Errorf("null title returned as readable: %+v, %v", got, err)
			}
		} else if err != nil || got.Title == nil || *got.Title != tc.want {
			t.Errorf("bot title %s: %+v, %v", tc.wire, got, err)
		}
	}
}
