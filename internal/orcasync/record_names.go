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
	// The local CLI exposes one global roster, irrespective of provider. Only
	// share it inside this read-only request, with an unchanged set of gates.
	allowed := make(map[string]engine.RecordIdentity)
	conflicted := make(map[string]bool)
	for _, key := range identities {
		if !sessionID.MatchString(key.OrcaID) || !i.Active(ctx, key.Agent) || conflicted[key.OrcaID] {
			continue
		}
		if prior, ok := allowed[key.OrcaID]; ok && (prior.Agent != key.Agent || prior.Kind != key.Kind) {
			delete(allowed, key.OrcaID)
			conflicted[key.OrcaID] = true
			continue
		}
		allowed[key.OrcaID] = key
	}
	if len(allowed) == 0 {
		return nil
	}
	var changed <-chan struct{}
	if i.Changes != nil {
		changed = i.Changes()
	}
	current := func() bool {
		select {
		case <-changed:
			return false
		default:
		}
		return ctx.Err() == nil
	}
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		if !current() {
			return nil, ErrSkipped
		}
		for _, key := range allowed {
			if i.Active(ctx, key.Agent) {
				return i.command(key.Agent)(ctx, args...)
			}
		}
		return nil, ErrSkipped
	}
	var local struct {
		Agents    []place `json:"agents"`
		Truncated bool    `json:"truncated"`
	}
	var wg sync.WaitGroup
	var bots map[string]botChat
	var complete bool
	var listErr error
	wg.Go(func() { listErr = call(ctx, completeRosterCLI(run), &local, "agent", "list") })
	wg.Go(func() {
		bots, complete = localBotChats(ctx, run, func(id string) bool { _, ok := allowed[id]; return ok })
	})
	wg.Wait()
	if !current() || !complete {
		return nil
	}
	names := make(map[string]engine.RecordName)
	for id, chat := range bots {
		if chat.name != "" && i.Active(ctx, allowed[id].Agent) {
			names[id] = engine.RecordName{Kind: "bot", Name: chat.name}
		}
	}
	if listErr == nil && !local.Truncated {
		seen := make(map[string]bool)
		for _, candidate := range local.Agents {
			id := strings.TrimPrefix(candidate.ID, idPrefix)
			key, ok := allowed[id]
			if !ok || key.Kind == "bot" || candidate.HostID != "local" {
				continue
			}
			if _, bot := bots[id]; bot {
				continue
			}
			if seen[id] {
				delete(names, id)
				continue
			}
			seen[id] = true
			if candidate.Agent == key.Agent && i.Active(ctx, key.Agent) && validRecordName(candidate.Repo) {
				names[id] = engine.RecordName{Kind: "project", Name: candidate.Repo}
			}
		}
	}
	if !current() {
		return nil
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
	run = completeRosterCLI(run)
	var roster struct {
		Bots []struct {
			ID, Name string
		}
	}
	if call(ctx, run, &roster, "bot", "list") != nil || roster.Bots == nil {
		return nil, false
	}
	var namesMu sync.Mutex
	var workers sync.WaitGroup
	chats := make(map[string]botChat)
	complete := true
	seenOwners := make(map[string]bool)
	for _, bot := range roster.Bots {
		if seenOwners[bot.ID] || !sessionID.MatchString(bot.ID) || !validRecordName(bot.Name) {
			return nil, false
		}
		seenOwners[bot.ID] = true
	}
	// A workspace name cannot prove that another owner lacks this chat.
	slots := make(chan struct{}, 12)
	for _, bot := range roster.Bots {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			workers.Wait()
			return nil, false
		}
		workers.Go(func() {
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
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
				if !sessionID.MatchString(id) || chat.BotID != "" && chat.BotID != bot.ID || nativeID.MatchString(id) && id != strings.ToLower(id) && allowed(strings.ToLower(id)) {
					complete = false
				}
				if !allowed(id) {
					continue
				}
				if _, found := chats[id]; found {
					// A fully read roster can still have a conflict for this ID.
					chats[id] = botChat{}
				} else {
					chats[id] = rosterChat(bot.Name, bot.ID, chat.Title)
				}
			}
		})
	}
	workers.Wait()
	return chats, complete && ctx.Err() == nil
}

func validRecordName(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= 160 &&
		!strings.ContainsFunc(name, unicode.IsControl)
}
