package orcasync

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func botTitlePlace(ctx context.Context, run runCLI, at place) (place, error) {
	id := strings.TrimPrefix(at.ID, idPrefix)
	if at.Kind != "chat" || !nativeID.MatchString(id) {
		return at, nil
	}
	// The orchestration ledger intentionally does not contain every handoff or
	// newly-created Bot chat. The local Bot roster is the authoritative fallback.
	isFolder, inLedger := folderBotState(ctx, id, at.Agent)
	if !isFolder {
		return at, nil
	}
	if inspectingBot(ctx) || engine.IsManualRetry(ctx) {
		run = completeRosterCLI(run)
	}
	chats, complete := localBotChats(ctx, run, func(candidate string) bool { return candidate == id })
	if match, found := chats[id]; found {
		// 已有标题可独立展示。未命名话题的写入和回读都要求全名册可核对。
		if (inspectingBot(ctx) || engine.IsManualRetry(ctx)) && !complete {
			return place{}, ErrUnavailable
		}
		if match.explicitNull && complete && inspectingBot(ctx) && engine.RequiresOrcaWriterProof(at.Agent) && at.HostID == "local" && match.name != "" && sessionID.MatchString(match.owner) && unnamedFolder(ctx, id, at.Agent) {
			at.Title = new(string)
			at.Bot, at.BotOwner, at.unnamedBot = true, match.owner, true
			return at, nil
		}
		if match.name == "" || match.title == nil || *match.title == "" && strictRoster(ctx) || !validObservedTitle(*match.title) {
			return place{}, errors.Join(ErrUnavailable, errors.New("无法核对 Bot 话题标题"))
		}
		at.Title = match.title
		at.Bot = true
		at.BotOwner = match.owner
		return at, nil
	}
	// 编排账本记录为 Bot 会话，或 Orca 仍在显示 Bot 工作区名时，必须经名册核对，
	// 不得把占位名当作真实标题放行；普通文件夹会话不受 Bot 名册读取失败影响。
	placeholder := at.Workspace != "" && at.Title != nil && *at.Title == at.Workspace
	if inLedger || placeholder {
		return place{}, errors.Join(ErrUnavailable, errors.New("无法核对 Bot 话题标题"))
	}
	at.TitleUnverified = !complete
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
	isFolder = folderSessionWithDB(ctx, records, id, agent)
	bots, err := openOrcaDatabase(filepath.Join(filepath.Dir(domain), "orchestration.db"))
	if err != nil {
		return isFolder, false
	}
	defer bots.Close()
	var owned bool
	err = bots.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM bot_conversation_acts_for WHERE session_id=? OR session_id=?)`, id, idPrefix+id).Scan(&owned)
	return isFolder || owned, err == nil && owned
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
