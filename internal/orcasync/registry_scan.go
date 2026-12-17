package orcasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func RegistrySource(agent, entry string) engine.SessionSource {
	profile := orcaDatabase()
	scope := nativeScopeDigest(filepath.Dir(profile))
	if scope == "" {
		scope = engine.DigestTitle("orca-profile-unavailable")
	}
	return engine.SessionSource{Agent: agent, Entry: entry, Scope: scope}
}

type registryHandle struct {
	Provider, Agent, Transport, NativeID, ThreadID, SessionID, SessionFile, SessionFilePath string
}

type registryAccount struct{ Variable, Path string }

type orcaRegistryRecord struct {
	SchemaVersion                                                 int
	SessionID, Provider, ConversationNameSource, ConversationName string
	Location                                                      struct {
		ExecutionHostID, WorkspaceKind string
		WSLDistro                      *string
	}
	AccountHome         registryAccount
	LaunchedAccount     struct{ AccountHome *registryAccount }
	ProviderHandleChain []struct{ Handle registryHandle }
	LastTurn            struct {
		State, Outcome, ID, TurnID, Prompt, Reply string
		At                                        int64
	}
}

func (i *Integration) ReadRegistryPage(ctx context.Context, core *engine.Engine, source engine.SessionSource,
	page engine.SourceCoverage) ([]engine.SessionSighting, string, error) {
	path := orcaDatabase()
	if source != RegistrySource(source.Agent, source.Entry) {
		return nil, "", fs.ErrPermission
	}
	readPath := path
	if i.RegistrySnapshot != nil {
		var err error
		readPath, err = i.RegistrySnapshot()
		if err != nil || readPath == "" {
			return nil, "", fs.ErrPermission
		}
	}
	db, err := openOrcaDatabase(readPath)
	if err != nil {
		return nil, "", err
	}
	defer db.Close()
	const limit = 24
	rows, err := db.QueryContext(ctx, `SELECT session_id,record_json FROM agent_session_records
		WHERE session_id COLLATE BINARY>? AND length(session_id) BETWEEN 1 AND 128 AND CASE WHEN json_valid(record_json)
			THEN json_extract(record_json,'$.provider')=? ELSE ?='antigravity' END
		ORDER BY session_id COLLATE BINARY LIMIT ?`, page.Checkpoint, source.Agent, source.Agent, limit)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	result := []engine.SessionSighting{}
	var roster map[string]botChat
	loadedRoster, noBots := false, false
	next, count := "", 0
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, "", err
		}
		next, count = id, count+1
		if !sessionID.MatchString(id) {
			continue
		}
		var record orcaRegistryRecord
		if json.Unmarshal([]byte(raw), &record) != nil || record.SchemaVersion != 2 || record.SessionID != id {
			if botOwnsConversation(ctx, readPath, id) == (source.Entry == "bot") {
				result = append(result, engine.SessionSighting{SessionID: id, State: "format_error", Reason: "format_changed", Authoritative: true})
			}
			continue
		}
		bot := botOwnsConversation(ctx, readPath, id)
		if record.Location.WorkspaceKind == "folder" && !bot {
			if i.RegistrySnapshot != nil {
				if !loadedRoster {
					noBots = i.RegistryNoBots != nil && i.RegistryNoBots(ctx)
					loadedRoster = true
				}
				if !noBots {
					if source.Entry == "orca" {
						result = append(result, engine.SessionSighting{SessionID: id, State: "identity_unverified", Reason: "identity_conflict", Authoritative: true})
					}
					continue
				}
			} else {
				// The orchestration ledger omits some direct Bot conversations.
				if !loadedRoster {
					roster, _ = localBotChats(ctx, i.command(source.Agent), func(string) bool { return true })
					loadedRoster = true
				}
				_, bot = roster[id]
			}
		}
		if bot != (source.Entry == "bot") {
			continue
		}
		sighting := i.orcaRegistrySighting(ctx, core, path, source, id, record, page.StartedAt)
		result = append(result, sighting)
	}
	if count < limit {
		next = ""
	}
	return result, next, rows.Err()
}

func (i *Integration) orcaRegistrySighting(ctx context.Context, core *engine.Engine, path string, source engine.SessionSource,
	id string, r orcaRegistryRecord, startedAt int64) engine.SessionSighting {
	p := engine.SessionSighting{SessionID: id, ObservedAt: time.Now().UnixMilli(), Historical: r.LastTurn.At < startedAt, Authoritative: true,
		State: "identity_unverified", Reason: "identity_conflict"}
	chain := r.ProviderHandleChain
	if r.Location.ExecutionHostID != "local" || len(chain) == 0 || r.LaunchedAccount.AccountHome != nil && *r.LaunchedAccount.AccountHome != r.AccountHome {
		return p
	}
	native, scope := i.registryNativeBinding(ctx, path, source.Agent, r, chain[len(chain)-1].Handle)
	if native == "" || scope == "" {
		p.Reason = "path_unverified"
		return p
	}
	prior, priorScope, generation, err := core.RegistryBinding(ctx, source, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p
	}
	if prior != "" && prior != native {
		if len(chain) <= 1 || p.Historical {
			return p
		}
		predecessor, previousScope := i.registryNativeBinding(ctx, path, source.Agent, r, chain[len(chain)-2].Handle)
		if predecessor != prior || previousScope != priorScope || (priorScope != scope && source.Agent != "pi") {
			return p
		}
		p.PreviousGeneration = generation
		p.PreviousNativeScope = previousScope
	} else if prior != "" && priorScope != scope {
		return p
	}
	p.Verified, p.NativeID, p.NativeScope = true, native, scope
	if source.Agent == "pi" && chain[len(chain)-1].Handle.Transport == "jsonl-rpc" {
		// registryNativeBinding 已核验账户目录和其下的会话文件。写入范围仍保留文件摘要。
		p.PiAccount = nativeScopeDigest(r.AccountHome.Path)
	}
	p.State, p.Reason = "awaiting_content", "content_pending"
	if r.ConversationNameSource == "user" && !core.ConfirmedChatTitle(ctx, source, p, r.ConversationName) {
		p.State, p.Reason = "protected", "manual_lock"
		if validTitle(r.ConversationName) && len(r.ConversationName) <= 2048 {
			p.ManualTitle = r.ConversationName
		}
	}
	switch strings.ToLower(r.LastTurn.Outcome) {
	case "cancellation", "cancelled", "canceled", "aborted", "interrupted":
		p.State, p.Reason = "cancelled", "cancelled"
	case "failure", "failed", "error":
		p.State, p.Reason = "failed", "provider_failed"
	case "success":
		if p.State != "protected" && r.LastTurn.State == "settled" {
			p.State, p.Reason = "ready", ""
			if source.Agent == "antigravity" {
				locator, err := locateACPRecord(path, native, true, r)
				switch {
				case errors.Is(err, errACPTranscriptFormat):
					p.State, p.Reason = "format_error", "format_changed"
				case err != nil && !errors.Is(err, fs.ErrNotExist):
					p.State, p.Reason = "identity_unverified", "path_unverified"
				case err != nil || locator.TranscriptFile == "":
					p.State, p.Reason = "awaiting_content", "content_pending"
				case locator.TitleRoot == "":
					p.State, p.Reason = "awaiting_content", "path_unverified"
				}
			}
			if r.LastTurn.At > 0 {
				p.Revision = engine.DigestTitle(strconv.FormatInt(r.LastTurn.At, 10))
			}
		}
	}
	for _, revision := range []string{r.LastTurn.TurnID, r.LastTurn.ID} {
		if sessionID.MatchString(revision) && len(revision) <= 120 {
			p.Revision = revision
			break
		}
	}
	return p
}

func registryNativeID(agent string, h registryHandle) string {
	switch agent {
	case "codex":
		if h.Transport == "codex-app-server" && h.Agent == agent && (h.ThreadID == "" || h.ThreadID == h.NativeID) {
			return h.NativeID
		}
		return h.ThreadID
	case "claude":
		if h.Transport == "claude-sdk" && h.Agent == agent && (h.SessionID == "" || h.SessionID == h.NativeID) {
			return h.NativeID
		}
		return h.SessionID
	case "antigravity":
		return h.NativeID
	case "pi":
		id := h.SessionID
		if id == "" {
			name := filepath.Base(registryPiFile(h))
			if len(name) >= 42 && strings.HasSuffix(name, ".jsonl") {
				id = name[len(name)-42 : len(name)-6]
			}
		}
		return id
	}
	return ""
}

func (i *Integration) registryNativeBinding(ctx context.Context, path, agent string, r orcaRegistryRecord, h registryHandle) (string, string) {
	if allow := i.RegistryAccountAllowed; allow != nil {
		if !allow(r.AccountHome.Path) ||
			r.LaunchedAccount.AccountHome != nil && !allow(r.LaunchedAccount.AccountHome.Path) ||
			agent == "pi" && !allow(registryPiFile(h)) {
			return "", ""
		}
	}
	native := registryNativeID(agent, h)
	if !nativeID.MatchString(native) {
		return "", ""
	}
	if agent == "antigravity" {
		if h.Agent != agent || h.Transport != "acp" {
			return "", ""
		}
		locator, err := locateACPRecord(path, native, false, r)
		if err != nil {
			return "", ""
		}
		return native, locator.Scope
	}
	if h.Provider != agent && h.Agent != agent || h.Agent != "" && h.Agent != agent || h.Provider != "" && h.Provider != agent {
		return "", ""
	}
	if agent == "pi" {
		file := registryPiFile(h)
		if h.Transport == "jsonl-rpc" {
			account := r.AccountHome.Path
			root := filepath.Join(account, "sessions")
			rel, err := filepath.Rel(root, file)
			if r.AccountHome.Variable != "PI_CODING_AGENT_DIR" || !localAccountPath(account) || !localAccountPath(file) ||
				validateAccountDirectory(account) != nil || err != nil || !filepath.IsLocal(rel) || rel == "." ||
				i.ValidatePiAt == nil || !i.ValidatePiAt(ctx, native, file, account) {
				return "", ""
			}
		} else if h.Transport != "" || i.Validate == nil || !i.Validate(ctx, agent, native, file) {
			return "", ""
		}
		return native, nativeScopeDigest(file)
	}
	if h.Transport != "" && (agent == "codex" && h.Transport != "codex-app-server" ||
		agent == "claude" && h.Transport != "claude-sdk" || h.NativeID != native || h.Agent != agent) {
		return "", ""
	}
	variable := map[string]string{"codex": "CODEX_HOME", "claude": "CLAUDE_CONFIG_DIR"}[agent]
	account := r.AccountHome.Path
	if r.AccountHome.Variable != variable || !localAccountPath(account) || validateAccountDirectory(account) != nil {
		return "", ""
	}
	return native, nativeScopeDigest(account)
}

func registryPiFile(h registryHandle) string {
	if h.Transport == "jsonl-rpc" {
		if h.Agent != "pi" || h.NativeID == "" ||
			h.SessionFile != "" && !samePath(h.NativeID, h.SessionFile) ||
			h.SessionFilePath != "" && !samePath(h.NativeID, h.SessionFilePath) {
			return ""
		}
		return h.NativeID
	}
	if h.SessionFile == "" {
		return h.SessionFilePath
	}
	if h.SessionFilePath == "" || samePath(h.SessionFile, h.SessionFilePath) {
		return h.SessionFile
	}
	return ""
}
