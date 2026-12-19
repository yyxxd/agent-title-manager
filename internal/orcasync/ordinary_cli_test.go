package orcasync

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
)

func TestOfficialChatCLIContract(t *testing.T) {
	const id = "50442164-1afb-475a-842a-9d9030a1cf93"
	for _, tc := range []struct {
		name, reply string
		want        bool
	}{
		{"success", `{"ok":true,"result":{"applied":true,"name":"topic"},"_meta":{"runtimeId":"runtime"}}`, true},
		{"wrong-host", `{"ok":true,"result":{"applied":true,"name":"topic"},"_meta":{"runtimeId":"other"}}`, false},
		{"refused", `{"ok":true,"result":{"applied":false,"name":"topic"},"_meta":{"runtimeId":"runtime"}}`, false},
		{"missing", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			inLock := false
			p := &authenticatedOrcaPipe{source: orcaSource{RuntimeID: "runtime"}, current: func() bool { return true }}
			p.cli = &ordinaryCLI{start: immediateCLI(func(ctx context.Context, args ...string) (cliWait, error) {
				calls++
				if !inLock || !slices.Equal(args, []string{"chat", "rename", "--session", id, "--name", "topic", "--environment", "local", "--json"}) {
					t.Fatalf("unsafe invocation %v", args)
				}
				return func() ([]byte, error) {
					if inLock {
						t.Fatal("waiting in write lock")
					}
					return []byte(tc.reply), nil
				}, nil
			})}
			send := func(f func() error) error { inLock = true; defer func() { inLock = false }(); return f() }
			if _, err := p.renameChat(t.Context(), "", "old", "topic", true, send); err == nil || calls != 0 {
				t.Fatal("default target")
			}
			_, err := p.renameChat(t.Context(), id, "old", "topic", true, send)
			if (err == nil) != tc.want || calls != 1 {
				t.Fatalf("got %v calls %d", err, calls)
			}
		})
	}
}

func TestOfficialWorkspaceCLIRejectsAmbiguity(t *testing.T) {
	const folder = "folder:50442164-1afb-475a-842a-9d9030a1cf93"
	for _, host := range []string{"local", "other"} {
		p := &authenticatedOrcaPipe{source: orcaSource{RuntimeID: "runtime"}, current: func() bool { return true }}
		p.cli = &ordinaryCLI{run: func(_ context.Context, args ...string) ([]byte, error) {
			if args[3] != folder {
				return nil, errors.New("wrong selector")
			}
			return json.Marshal(map[string]any{"ok": true, "_meta": map[string]string{"runtimeId": "runtime"}, "result": map[string]any{"worktree": worktreeProof{ID: folder, HostID: host}}})
		}}
		var r ordinaryChatRecord
		r.Workspace = folder
		r.Location.WorkspaceKind = "folder"
		_, _, err := p.verifyWorkspace(t.Context(), r)
		if (err == nil) != (host == "local") {
			t.Fatal(host, err)
		}
	}
}

// 重用真实提交、发送锁、持久回执和重验队列；仅替换外部 CLI。
func TestCLIQueueRechecksAndNeverResends(t *testing.T) {
	for _, agent := range []string{"codex", "claude", "antigravity"} {
		for _, peer := range []string{"ordinary-match", "ordinary-bot-null", "ordinary-bot-rebound", "ordinary-lost-reply", "ordinary-wrong-name", "ordinary-already-equal", "ordinary-delayed-native"} {
			if agent == "antigravity" && peer == "ordinary-delayed-native" {
				continue
			}
			t.Run(agent+"/"+peer, func(t *testing.T) { replayPinnedChat(t, agent, "cli:"+peer) })
		}
	}
}

func fixtureCLI(t *testing.T, source orcaSource, sends *atomic.Int32, changed *atomic.Bool, peer string) *authenticatedOrcaPipe {
	return &authenticatedOrcaPipe{source: source, current: func() bool { return true }, cli: &ordinaryCLI{start: immediateCLI(func(_ context.Context, args ...string) (cliWait, error) {
		if !slices.Equal(args, []string{"chat", "rename", "--session", "host-chat", "--name", fixtureChatTitle, "--environment", "local", "--json"}) {
			t.Error("unexpected command", args)
			return nil, ErrSkipped
		}
		sends.Add(1)
		changed.Store(true)
		return func() ([]byte, error) {
			if peer == "ordinary-lost-reply" {
				return nil, context.DeadlineExceeded
			}
			name := fixtureChatTitle
			if peer == "ordinary-wrong-name" {
				name = "unrelated"
			}
			return json.Marshal(map[string]any{"ok": true, "_meta": map[string]string{"runtimeId": source.RuntimeID}, "result": map[string]any{"name": name, "applied": true}})
		}, nil
	})}}
}

func TestCLIExactIDBothDirections(t *testing.T) {
	ids := []string{"50442164-1afb-475a-842a-9d9030a1cf93", "60442164-1afb-475a-842a-9d9030a1cf93"}
	for j, target := range ids {
		titles := map[string]string{ids[0]: "same", ids[1]: "same"}
		writes := map[string]int{}
		peer := &authenticatedOrcaPipe{source: orcaSource{RuntimeID: "runtime"}, current: func() bool { return true }}
		peer.cli = &ordinaryCLI{start: immediateCLI(func(_ context.Context, args ...string) (cliWait, error) {
			id, title := args[3], args[5]
			writes[id]++
			titles[id] = title
			return func() ([]byte, error) {
				return json.Marshal(map[string]any{"ok": true, "_meta": map[string]string{"runtimeId": "runtime"}, "result": map[string]any{"name": title, "applied": true}})
			}, nil
		})}
		for n, title := range []string{"first", "second"} {
			if _, err := peer.renameChat(t.Context(), target, titles[target], title, true, func(send func() error) error { return send() }); err != nil {
				t.Fatal(err)
			}
			other := ids[1-j]
			if writes[target] != n+1 || writes[other] != 0 || titles[other] != "same" || titles[target] != title || len(writes) != 1 {
				t.Fatal(writes, titles)
			}
		}
	}
}
func immediateCLI(start func(context.Context, ...string) (cliWait, error)) func(context.Context, cliPermit, ...string) (cliWait, error) {
	return func(ctx context.Context, permit cliPermit, args ...string) (cliWait, error) {
		var wait cliWait
		err := permit(func() error { var err error; wait, err = start(ctx, args...); return err })
		return wait, err
	}
}
