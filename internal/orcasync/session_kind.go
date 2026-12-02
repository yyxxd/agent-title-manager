package orcasync

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

func botTitlePlace(ctx context.Context, run runCLI, at place) (place, error) {
	id := strings.TrimPrefix(at.ID, idPrefix)
	if at.Kind != "chat" || !nativeID.MatchString(id) {
		return at, nil
	}
	if at.Title != nil && *at.Title == defaultTitles[at.Agent] {
		return at, nil
	}
	// The orchestration ledger intentionally does not contain every handoff or
	// newly-created Bot chat. The local Bot roster is the authoritative fallback.
	isFolder, inLedger := folderBotState(ctx, id, at.Agent)
	if !isFolder {
		return at, nil
	}
	chats, complete := botChatsForPlace(ctx, run, at, id)
	if !complete {
		return place{}, errors.Join(ErrUnavailable, errors.New("无法核对 Bot 话题标题"))
	}
	if !inLedger {
		if _, ok := chats[id]; !ok {
			return at, nil
		}
	}
	match := chats[id]
	if match.name == "" {
		return place{}, errors.Join(ErrUnavailable, errors.New("无法核对 Bot 话题标题"))
	}
	at.Title = match.title
	if at.Title == nil {
		empty := ""
		at.Title = &empty
	}
	return at, nil
}

func folderBotState(ctx context.Context, id, agent string) (isFolder, inLedger bool) {
	ctx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	domain := orcaDatabase()
	records, err := openOrcaDatabase(domain)
	if err != nil {
		return false, false
	}
	defer records.Close()
	if !folderSessionWithDB(ctx, records, id, agent) {
		return false, false
	}
	bots, err := openOrcaDatabase(filepath.Join(filepath.Dir(domain), "orchestration.db"))
	if err != nil {
		return true, false
	}
	defer bots.Close()
	var owned bool
	err = bots.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM bot_conversation_acts_for WHERE session_id=? OR session_id=?)`, id, idPrefix+id).Scan(&owned)
	return true, err == nil && owned
}

func botChatsForPlace(ctx context.Context, run runCLI, at place, id string) (map[string]botChat, bool) {
	if at.Workspace != "" {
		var roster struct {
			Bots []struct{ ID, Name string }
		}
		if call(ctx, run, &roster, "bot", "list") == nil {
			match := ""
			for _, bot := range roster.Bots {
				if bot.Name == at.Workspace {
					if match != "" {
						match = ""
						break
					}
					match = bot.ID
				}
			}
			if match != "" {
				return localBotChatsSelected(ctx, run, func(candidate string) bool { return candidate == id }, match)
			}
		}
	}
	return localBotChats(ctx, run, func(candidate string) bool { return candidate == id })
}

func botFolder(ctx context.Context, id, agent string) bool {
	ctx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	domain := orcaDatabase()
	records, err := openOrcaDatabase(domain)
	if err != nil {
		return false
	}
	defer records.Close()
	if !folderSessionWithDB(ctx, records, id, agent) {
		return false
	}
	return botOwnsConversation(ctx, domain, id)
}

func folderSession(ctx context.Context, id, agent string) bool {
	domain := orcaDatabase()
	records, err := openOrcaDatabase(domain)
	if err != nil {
		return false
	}
	defer records.Close()
	return folderSessionWithDB(ctx, records, id, agent)
}

func folderSessionWithDB(ctx context.Context, records *sql.DB, id, agent string) bool {
	var folder bool
	if err := records.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_session_records WHERE session_id=?
		AND json_extract(record_json,'$.schemaVersion')=2 AND json_extract(record_json,'$.sessionId')=session_id
		AND json_extract(record_json,'$.location.executionHostId')='local'
		AND json_extract(record_json,'$.provider')=? AND json_extract(record_json,'$.location.workspaceKind')='folder')`, id, agent).
		Scan(&folder); err != nil || !folder {
		return false
	}
	return true
}

func botOwnsConversation(ctx context.Context, domain, id string) bool {
	bots, err := openOrcaDatabase(filepath.Join(filepath.Dir(domain), "orchestration.db"))
	if err != nil {
		return false
	}
	defer bots.Close()
	var bot bool
	err = bots.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM bot_conversation_acts_for WHERE session_id=?
		OR session_id=?)`, id, idPrefix+id).Scan(&bot)
	return err == nil && bot
}

func codexSessionKind(ctx context.Context, id string) string {
	path := orcaDatabase()
	if path == "" || !nativeID.MatchString(id) {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	if botOwnsConversation(ctx, path, id) {
		return "bot"
	}
	records, err := openOrcaDatabase(path)
	if err != nil {
		return ""
	}
	defer records.Close()
	var project bool
	if err := records.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_session_records WHERE session_id=?
		AND json_extract(record_json,'$.schemaVersion')=2
		AND json_extract(record_json,'$.provider')='codex'
		AND json_extract(record_json,'$.location.workspaceKind')='git-worktree')`, id).Scan(&project); err == nil && project {
		return "project"
	}
	return ""
}
