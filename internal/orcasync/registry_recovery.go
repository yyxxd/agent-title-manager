package orcasync

import (
	"context"
	"encoding/json"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

type RegistryRecoveryTarget struct {
	Account, File string
}

// Recover only a live local endpoint that still maps to this exact native
// account and handle. A subsequent desktop ingress verifies the mapping again.
func (i *Integration) RegistryRecoveryTarget(ctx context.Context, source engine.SessionSource, item engine.SessionSighting,
	startedAt int64) (RegistryRecoveryTarget, error) {
	if (source.Agent != "claude" && source.Agent != "pi") || source != RegistrySource(source.Agent, source.Entry) {
		return RegistryRecoveryTarget{}, ErrSkipped
	}
	path := orcaDatabase()
	db, err := openOrcaDatabase(path)
	if err != nil {
		return RegistryRecoveryTarget{}, err
	}
	defer db.Close()
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT record_json FROM agent_session_records WHERE session_id=?`, item.SessionID).Scan(&raw); err != nil {
		return RegistryRecoveryTarget{}, err
	}
	var record orcaRegistryRecord
	if json.Unmarshal([]byte(raw), &record) != nil || record.SchemaVersion != 2 ||
		record.SessionID != item.SessionID || record.Provider != source.Agent || record.Location.ExecutionHostID != "local" ||
		record.ConversationNameSource == "user" || record.LastTurn.At < startedAt || record.LastTurn.Outcome != "success" ||
		record.LastTurn.State != "settled" || len(record.ProviderHandleChain) == 0 {
		return RegistryRecoveryTarget{}, ErrNativePending
	}
	handle := record.ProviderHandleChain[len(record.ProviderHandleChain)-1].Handle
	native, scope := i.registryNativeBinding(ctx, path, source.Agent, record, handle)
	if native == "" || scope == "" || native != item.NativeID || scope != item.NativeScope {
		return RegistryRecoveryTarget{}, ErrNativePending
	}
	locator := native
	if source.Agent == "pi" {
		locator = registryPiFile(handle)
	}
	probe := ctx
	if source.Entry == "bot" {
		probe = context.WithValue(ctx, botObservationKey{}, item.SessionID)
	}
	binding, ok := i.resolve(probe, source.Agent, native, locator, item.SessionID, "", []time.Duration{0})
	if !ok || binding.ID != item.SessionID || (binding.Kind == "bot") != (source.Entry == "bot") ||
		source.Entry == "bot" && binding.TargetIdentity == "" ||
		binding.Origin == titleManual || !i.BindingMatchesScope(ctx, source.Agent, native, binding, scope) {
		return RegistryRecoveryTarget{}, ErrNativePending
	}
	if source.Agent == "pi" {
		account, _ := i.piAccount(ctx, item.SessionID, native, locator)
		return RegistryRecoveryTarget{Account: account, File: locator}, nil
	}
	return RegistryRecoveryTarget{Account: record.AccountHome.Path}, nil
}
