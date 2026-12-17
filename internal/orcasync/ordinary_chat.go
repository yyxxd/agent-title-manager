package orcasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

type ordinaryNameFields struct {
	ConversationName, ConversationNameSource, CustomLabel json.RawMessage
	ProviderConversationTitle                             *struct{ ProviderSessionID, Title string }
}

func ordinaryChatName(agent string, r ordinaryNameFields, fresh bool) (origin, title string) {
	var source, name string
	if json.Unmarshal(r.ConversationNameSource, &source) == nil && source == "user" &&
		json.Unmarshal(r.ConversationName, &name) == nil && validTitle(name) {
		return titleManual, name
	}
	if fresh && len(r.ConversationName) == 0 && len(r.ConversationNameSource) == 0 && len(r.CustomLabel) == 0 {
		return titleAuto, defaultTitles[agent]
	}
	return titleUnknown, ""
}

type ordinaryChatRecord struct {
	orcaRegistryRecord
	Name                                             ordinaryNameFields `json:"-"`
	CreatedAt, StartedAt                             int64
	Turns                                            int
	ProviderContextBoundary, LegacyAlias, ForkedFrom json.RawMessage
	initialNameProven                                bool
	Account, Workspace, Link, HostRevision           string
	NativeRevision, RoundContent                     string
	TitleRoot, TranscriptRoot                        string
}

func (r ordinaryChatRecord) physicalID() string {
	return engine.DigestTitle(r.Account + "\x00" + r.Workspace + "\x00" + r.Link + "\x00" + strconv.FormatInt(r.CreatedAt, 10))
}

func readOrdinaryChatRecord(ctx context.Context, path, agent, id, native, scope string, since int64) (ordinaryChatRecord, error) {
	var r ordinaryChatRecord
	db, err := openOrcaDatabase(path)
	if err != nil {
		return r, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT record_json, `+ordinaryCompletedTurns+` FROM agent_session_records r
		WHERE session_id=? AND length(record_json)<=1048576`, id).Scan(&raw, &r.Turns); err != nil {
		return r, err
	}
	if err := decodeOrdinaryChatRecord(raw, &r, path, agent, id, native, scope, since); err != nil {
		return r, err
	}
	if agent == "antigravity" {
		round, start, err := verifiedACPRound(ctx, tx, id, native, r.LastTurn.At, r.orcaRegistryRecord)
		r.StartedAt = start
		if err != nil {
			return r, err
		}
		if r.StartedAt < r.CreatedAt {
			return r, ErrNativeStale
		}
		r.RoundContent = roundDigest(round.prompt, round.reply)
		r.initialNameProven, err = round.provesInitialName(ctx, tx, r, native)
		if err != nil {
			return r, err
		}
	}
	if agent != "codex" {
		return r, tx.Commit()
	}
	query, args := codexSettlementSQL(since, time.Now().UnixMilli(), "", id, 2)
	var settled codexSettlement
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&settled.orcaID, &settled.nativeID, &settled.revision, &settled.account, &settled.at); err != nil {
		return r, err
	}
	if settled.orcaID != id || settled.nativeID != native || settled.account != r.Account || settled.at != r.LastTurn.At || !sessionID.MatchString(settled.revision) {
		return r, ErrNativeStale
	}
	r.NativeRevision = settled.revision
	if r.Turns > 0 && len(r.Name.ConversationName) > 0 && len(r.Name.ConversationNameSource) == 0 {
		round, err := readJournalRound(ctx, tx, id, r.LastTurn.At)
		if err != nil {
			return r, err
		}
		r.initialNameProven, err = round.provesInitialName(ctx, tx, r, native)
		if err != nil {
			return r, err
		}
	}
	return r, tx.Commit()
}

func decodeOrdinaryChatRecord(raw []byte, r *ordinaryChatRecord, path, agent, id, native, scope string, since int64) error {
	if json.Unmarshal(raw, r) != nil || json.Unmarshal(raw, &r.Name) != nil || r.SchemaVersion != 2 || r.SessionID != id || r.Provider != agent ||
		r.Location.ExecutionHostID != "local" || r.Location.WSLDistro != nil || r.CreatedAt <= since ||
		r.ProviderContextBoundary != nil || r.LegacyAlias != nil || len(r.ProviderHandleChain) != 1 ||
		r.LastTurn.State != "settled" || r.LastTurn.Outcome != "success" || r.LastTurn.At < r.CreatedAt || r.LastTurn.At > time.Now().UnixMilli() {
		return ErrUnverifiedOrcaPeer
	}
	var identity struct {
		Location            struct{ WorkspaceID string }
		ProviderHandleChain []struct{ Origin, LinkID string }
	}
	if json.Unmarshal(raw, &identity) != nil || len(identity.ProviderHandleChain) != 1 {
		return ErrUnverifiedOrcaPeer
	}
	h := r.ProviderHandleChain[0].Handle
	l := identity.ProviderHandleChain[0]
	r.Account, r.Workspace, r.Link = r.AccountHome.Path, identity.Location.WorkspaceID, l.LinkID
	if launched := r.LaunchedAccount.AccountHome; launched != nil && (*launched != r.AccountHome) {
		return ErrNativeStale
	}
	if !ordinaryHandleMatches(agent, native, h) ||
		l.Origin != "created" || !validOrdinaryWorkspace(r.Location.WorkspaceKind, r.Workspace) || !sessionID.MatchString(r.Link) {
		return ErrNativeStale
	}
	if err := r.bindAccount(path, agent, native, scope); err != nil {
		return err
	}
	if agent == "claude" {
		r.RoundContent = roundDigest(r.LastTurn.Prompt, r.LastTurn.Reply)
		if r.RoundContent == "" {
			return ErrNativePending
		}
	}
	r.HostRevision = engine.DigestTitle(strconv.FormatInt(r.LastTurn.At, 10))
	for _, rev := range []string{r.LastTurn.TurnID, r.LastTurn.ID} {
		if len(rev) <= 120 && sessionID.MatchString(rev) {
			r.HostRevision = rev
			break
		}
	}
	return nil
}

func ordinaryHandleMatches(agent, native string, h registryHandle) bool {
	if h.Transport == "" {
		if h.Provider != agent || h.Agent != "" || h.NativeID != "" {
			return false
		}
		switch agent {
		case "codex":
			return h.SessionID == "" && h.ThreadID == native
		case "claude":
			return h.ThreadID == "" && h.SessionID == native
		default:
			return false
		}
	}
	transport := map[string]string{"codex": "codex-app-server", "claude": "claude-sdk", "antigravity": "acp"}[agent]
	return transport != "" && h.Transport == transport && h.Agent == agent && h.NativeID == native && registryNativeID(agent, h) == native
}

func (r *ordinaryChatRecord) bindAccount(path, agent, native, scope string) error {
	if agent == "antigravity" {
		location, err := locateACPRecord(path, native, true, r.orcaRegistryRecord)
		if err != nil || location.Scope != scope || location.TitleRoot == "" || location.TranscriptRoot == "" {
			return ErrNativeStale
		}
		r.TitleRoot, r.TranscriptRoot = location.TitleRoot, location.TranscriptRoot
		return nil
	}
	variable := map[string]string{"codex": "CODEX_HOME", "claude": "CLAUDE_CONFIG_DIR"}[agent]
	if r.AccountHome.Variable != variable || !localAccountPath(r.Account) || validateAccountDirectory(r.Account) != nil || nativeScopeDigest(r.Account) != scope {
		return ErrNativeStale
	}
	r.TitleRoot = r.Account
	return nil
}

func ordinaryFolderID(workspace string) string {
	id, ok := strings.CutPrefix(workspace, "folder:")
	if !ok || !sessionID.MatchString(id) {
		return ""
	}
	return id
}

func (p *authenticatedOrcaPipe) verifyFolder(ctx context.Context, workspace string) error {
	id := ordinaryFolderID(workspace)
	if id == "" {
		return ErrUnverifiedOrcaPeer
	}
	var reply struct {
		FolderWorkspace struct{ ID, FolderWorkspaceID string }
	}
	if err := p.call(ctx, "folderWorkspace.show", map[string]string{"folderWorkspaceId": id}, true, &reply); err != nil {
		return err
	}
	folder := reply.FolderWorkspace
	if folder.ID != "" && folder.ID != id || folder.FolderWorkspaceID != "" && folder.FolderWorkspaceID != id ||
		folder.ID == "" && folder.FolderWorkspaceID == "" {
		return ErrUnverifiedOrcaPeer
	}
	return nil
}
