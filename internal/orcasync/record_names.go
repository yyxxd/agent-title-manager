package orcasync

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func (i *Integration) RecordNames(ctx context.Context, identities []engine.RecordIdentity) map[string]engine.RecordName {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	allowed := make(map[string]engine.RecordIdentity)
	agents := make(map[string]struct{})
	for _, key := range identities {
		if sessionID.MatchString(key.OrcaID) && i.Active(ctx, key.Agent) {
			allowed[key.OrcaID] = key
			agents[key.Agent] = struct{}{}
		}
	}
	if len(agents) == 0 {
		return nil
	}
	names := make(map[string]engine.RecordName)
	for agent := range agents {
		var local struct {
			Agents []place `json:"agents"`
		}
		run := i.command(agent)
		var wg sync.WaitGroup
		var bots map[string]botChat
		wg.Go(func() { _ = call(ctx, run, &local, "agent", "list") })
		wg.Go(func() { bots, _ = localBotChats(ctx, run, func(id string) bool { return allowed[id].Agent == agent }) })
		wg.Wait()
		for id, chat := range bots {
			if chat.name != "" && allowed[id].Agent == agent && i.Active(ctx, agent) {
				names[id] = engine.RecordName{Kind: "bot", Name: chat.name}
			}
		}
		for _, candidate := range local.Agents {
			id := strings.TrimPrefix(candidate.ID, idPrefix)
			key, ok := allowed[id]
			if !ok || key.Agent != agent || key.Kind == "bot" || candidate.Agent != key.Agent || candidate.HostID != "local" ||
				!i.Active(ctx, agent) || !validRecordName(candidate.Repo) {
				continue
			}
			if _, bot := bots[id]; !bot {
				names[id] = engine.RecordName{Kind: "project", Name: candidate.Repo}
			}
		}
	}
	return names
}

type botChat struct {
	name         string
	title        *string
	explicitNull bool
	owner        string
}

func rosterChat(name, owner string, raw json.RawMessage) botChat {
	chat := botChat{name: name, owner: owner, explicitNull: string(raw) == "null"}
	if len(raw) > 0 && !chat.explicitNull {
		var title string
		if json.Unmarshal(raw, &title) == nil {
			chat.title = &title
		}
	}
	return chat
}

func localBotChats(ctx context.Context, run runCLI, allowed func(string) bool) (map[string]botChat, bool) {
	return localBotChatsForWorkspace(ctx, run, allowed, "")
}

func localBotChatsForWorkspace(ctx context.Context, run runCLI, allowed func(string) bool, workspace string) (map[string]botChat, bool) {
	var roster struct {
		Bots []struct {
			ID, Name string
		}
	}
	if call(ctx, run, &roster, "bot", "list") != nil || roster.Bots == nil || len(roster.Bots) > 12 {
		return nil, false
	}
	var namesMu sync.Mutex
	var workers sync.WaitGroup
	chats := make(map[string]botChat)
	complete := true
	selected := roster.Bots
	if workspace != "" {
		var matches []struct{ ID, Name string }
		for _, bot := range roster.Bots {
			if bot.Name == workspace {
				matches = append(matches, bot)
			}
		}
		if len(matches) == 1 && sessionID.MatchString(matches[0].ID) && validRecordName(matches[0].Name) {
			selected = matches
		}
	}
	if inspectingBot(ctx) {
		seenOwners := make(map[string]bool)
		for _, bot := range selected {
			if seenOwners[bot.ID] {
				return nil, false
			}
			seenOwners[bot.ID] = true
		}
	}
	for _, bot := range selected {
		if !sessionID.MatchString(bot.ID) || !validRecordName(bot.Name) {
			namesMu.Lock()
			complete = false
			namesMu.Unlock()
			continue
		}
		workers.Go(func() {
			var history struct {
				Chats []struct {
					ID    string
					Title json.RawMessage
					BotID string `json:"botId"`
				}
			}
			if call(ctx, run, &history, "bot", "chats", "--bot", bot.ID, "--all") != nil || history.Chats == nil {
				namesMu.Lock()
				complete = false
				namesMu.Unlock()
				return
			}
			namesMu.Lock()
			defer namesMu.Unlock()
			for _, chat := range history.Chats {
				id := strings.TrimPrefix(chat.ID, idPrefix)
				if inspectingBot(ctx) && (!sessionID.MatchString(id) || chat.BotID != "" && chat.BotID != bot.ID || nativeID.MatchString(id) && id != strings.ToLower(id) && allowed(strings.ToLower(id))) {
					complete = false
				}
				if !allowed(id) {
					continue
				}
				if _, found := chats[id]; found {
					chats[id] = botChat{}
				} else {
					chats[id] = rosterChat(bot.Name, bot.ID, chat.Title)
				}
			}
		})
	}
	workers.Wait()
	if workspace != "" && len(chats) == 0 && len(selected) == 1 && len(roster.Bots) > 1 {
		for _, bot := range roster.Bots {
			if bot.ID == selected[0].ID || !sessionID.MatchString(bot.ID) || !validRecordName(bot.Name) {
				continue
			}
			var history struct {
				Chats []struct {
					ID    string
					Title json.RawMessage
				}
			}
			if call(ctx, run, &history, "bot", "chats", "--bot", bot.ID, "--all") != nil || history.Chats == nil {
				complete = false
				continue
			}
			for _, chat := range history.Chats {
				id := strings.TrimPrefix(chat.ID, idPrefix)
				if allowed(id) {
					if _, found := chats[id]; found {
						chats[id] = botChat{}
					} else {
						chats[id] = rosterChat(bot.Name, bot.ID, chat.Title)
					}
				}
			}
		}
	}
	return chats, complete
}

func validRecordName(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= 160 &&
		!strings.ContainsFunc(name, unicode.IsControl)
}
