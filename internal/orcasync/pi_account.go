package orcasync

import (
	"context"
	"encoding/json"
	"strings"
)

func (i *Integration) piValidator(orcaID string) NativeHandleValidator {
	return func(ctx context.Context, agent, id, handle string) bool {
		if account, known := i.piAccount(ctx, orcaID, id, handle); known {
			return account != ""
		}
		return i.Validate != nil && i.Validate(ctx, agent, id, handle)
	}
}

func (i *Integration) piAccount(ctx context.Context, orcaID, native, file string) (account string, known bool) {
	db, err := openOrcaDatabase(orcaDatabase())
	if err != nil {
		return "", false
	}
	defer db.Close()
	orcaID = strings.TrimPrefix(orcaID, idPrefix)
	var raw []byte
	if db.QueryRowContext(ctx, `SELECT record_json FROM agent_session_records WHERE session_id=?`, orcaID).Scan(&raw) != nil {
		return "", false
	}
	var row orcaRegistryRecord
	if json.Unmarshal(raw, &row) != nil || row.Provider != "pi" || row.SchemaVersion != 2 || row.SessionID != orcaID ||
		row.Location.ExecutionHostID != "local" || len(row.ProviderHandleChain) == 0 {
		return "", true
	}
	h := row.ProviderHandleChain[len(row.ProviderHandleChain)-1].Handle
	if h.Transport != "jsonl-rpc" {
		return "", false
	}
	id, _ := i.registryNativeBinding(ctx, orcaDatabase(), "pi", row, h)
	if id != native || !samePath(file, registryPiFile(h)) {
		return "", true
	}
	return row.AccountHome.Path, true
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
