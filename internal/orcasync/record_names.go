package orcasync

import (
	"context"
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
	name  string
	title *string
	owner string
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
					Title *string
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
				if !allowed(id) {
					continue
				}
				if _, found := chats[id]; found {
					chats[id] = botChat{}
				} else {
					chats[id] = botChat{name: bot.Name, title: chat.Title, owner: bot.ID}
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
					Title *string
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
						chats[id] = botChat{name: bot.Name, title: chat.Title, owner: bot.ID}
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
