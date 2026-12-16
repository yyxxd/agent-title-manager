package orcasync

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

type ordinaryNameFields struct {
	ConversationName, ConversationNameSource, CustomLabel json.RawMessage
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

type ordinaryCodexRecord struct {
	orcaRegistryRecord
	Name                                   ordinaryNameFields `json:"-"`
	CreatedAt                              int64
	ProviderContextBoundary, LegacyAlias   json.RawMessage
	Account, Workspace, Link, HostRevision string
	NativeRevision                         string
}

func (r ordinaryCodexRecord) physicalID() string {
	return engine.DigestTitle(r.Account + "\x00" + r.Workspace + "\x00" + r.Link + "\x00" + strconv.FormatInt(r.CreatedAt, 10))
}

func readOrdinaryCodexRecord(ctx context.Context, path, id, native, scope string, since int64) (ordinaryCodexRecord, error) {
	var r ordinaryCodexRecord
	db, err := openOrcaDatabase(path)
	if err != nil {
		return r, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT record_json FROM agent_session_records WHERE session_id=? AND length(record_json)<=1048576`, id).Scan(&raw); err != nil {
		return r, err
	}
	if err := decodeOrdinaryCodexRecord(raw, &r, id, native, scope, since); err != nil {
		return r, err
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
	return r, tx.Commit()
}

func decodeOrdinaryCodexRecord(raw []byte, r *ordinaryCodexRecord, id, native, scope string, since int64) error {
	if json.Unmarshal(raw, r) != nil || json.Unmarshal(raw, &r.Name) != nil || r.SchemaVersion != 2 || r.SessionID != id || r.Provider != "codex" ||
		r.Location.ExecutionHostID != "local" || r.Location.WorkspaceKind != "folder" || r.CreatedAt <= since ||
		r.ProviderContextBoundary != nil || r.LegacyAlias != nil || len(r.ProviderHandleChain) != 1 ||
		r.AccountHome.Variable != "CODEX_HOME" || r.LastTurn.State != "settled" || r.LastTurn.Outcome != "success" || r.LastTurn.At < r.CreatedAt {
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
	if h.Transport != "codex-app-server" || h.Agent != "codex" || h.NativeID != native || registryNativeID("codex", h) != native ||
		l.Origin != "created" || !sessionID.MatchString(r.Workspace) || !sessionID.MatchString(r.Link) ||
		!localAccountPath(r.Account) || validateAccountDirectory(r.Account) != nil || nativeScopeDigest(r.Account) != scope {
		return ErrNativeStale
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

func (p *authenticatedOrcaPipe) verifyFolder(ctx context.Context, workspace string) error {
	if !sessionID.MatchString(workspace) {
		return ErrUnverifiedOrcaPeer
	}
	var reply struct {
		FolderWorkspace struct{ ID, FolderWorkspaceID string }
	}
	if err := p.call(ctx, "folderWorkspace.show", map[string]string{"folderWorkspaceId": workspace}, true, &reply); err != nil {
		return err
	}
	folder := reply.FolderWorkspace
	if folder.ID != "" && folder.ID != workspace || folder.FolderWorkspaceID != "" && folder.FolderWorkspaceID != workspace ||
		folder.ID == "" && folder.FolderWorkspaceID == "" {
		return ErrUnverifiedOrcaPeer
	}
	return nil
}
