package orcasync

import (
	"context"
	_ "embed"
	"encoding/json"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

//go:embed codex-recovery.mjs
var codexRecoveryScript string

func (i *Integration) restoreCodexOrcaTurn(ctx context.Context, core *engine.Engine, dir string, node NodeCommand,
	current func(context.Context, codexSettlement) (bool, error), row codexSettlement) error {
	if !localAccountPath(row.account) || validateAccountDirectory(row.account) != nil {
		return ErrNativePending
	}
	probe := context.WithValue(ctx, botObservationKey{}, row.orcaID)
	binding, ok := i.resolve(probe, "codex", row.nativeID, row.nativeID, row.orcaID, "chat", []time.Duration{0})
	if !ok || binding.ID != row.orcaID {
		return ErrNativePending
	}
	if binding.Origin == titleManual && (binding.Kind == "bot" || binding.ChatWriter != engine.OrcaChatForward) {
		return errCodexProtected
	}
	scope := nativeScopeDigest(row.account)
	if scope == "" || !i.BindingMatchesScope(ctx, "codex", row.nativeID, binding, scope) {
		return ErrNativePending
	}
	matched, err := current(ctx, row)
	if err != nil || !matched {
		return err
	}
	entry := "orca"
	if binding.Kind == "bot" {
		entry = "bot"
	}
	source := RegistrySource("codex", entry)
	// 登记表用宿主版本。原生 turn ID 只核对恢复请求，不覆盖宿主版本。
	revision := binding.HostRevision
	verifiedChat := i.chat != nil && (binding.Kind != "bot" || binding.unnamedBot)
	if verifiedChat {
		if revision == "" || binding.NativeRevision != row.revision || !binding.ChatWriter.Covers("codex") {
			return ErrNativePending
		}
	} else {
		revision = row.revision
	}
	item := engine.SessionSighting{SessionID: row.orcaID, NativeID: row.nativeID, NativeScope: scope,
		State: "ready", Revision: revision, Verified: true, Authoritative: true, ObservedAt: time.Now().UnixMilli()}
	// 现场登记已检查来源启用时间、保护状态和当前绑定。恢复时不能再覆盖它。
	if !verifiedChat || i.RegisterChat == nil {
		if err := core.ObserveSessions(ctx, source, []engine.SessionSighting{item}, nil); err != nil {
			return err
		}
	}
	if verifiedChat && entry == "orca" && binding.Origin == titleAuto {
		handled, err := core.RecheckCodexChat(ctx, engine.OrcaIngressEvidence{
			Agent: "codex", SessionID: row.nativeID, NativeHandle: binding.Handle, Revision: row.revision, Scope: scope, OrcaID: binding.ID,
			Writer: binding.ChatWriter, RegistryScope: binding.RegistryScope, HostRevision: revision,
			Surface: binding.Surface, Instance: binding.RuntimeIdentity, TargetIdentity: binding.TargetIdentity,
		}, binding.Title, binding.Kind)
		if err != nil || handled {
			return err
		}
	}
	available, err := core.StartRegistryRecovery(ctx, source, &item)
	if err != nil || !available {
		return err
	}
	token, err := core.RegistryRecoveryToken(ctx, source, item)
	if err != nil || token == "" {
		return err
	}
	done, err := runCodexRecovery(ctx, dir, node, row, scope, token)
	if finishErr := core.FinishRegistryRecovery(ctx, source, item, done); err == nil {
		err = finishErr
	}
	return err
}

func runCodexRecovery(ctx context.Context, dir string, node NodeCommand, row codexSettlement, scope, token string) (bool, error) {
	cmd, err := node(ctx, "--input-type=module", "-e", codexRecoveryScript, dir, row.account, row.nativeID, row.revision, row.orcaID, scope, token)
	if err != nil {
		return false, err
	}
	raw, err := cmd.Output()
	if err != nil {
		return false, err
	}
	var done bool
	err = json.Unmarshal(raw, &done)
	return done, err
}
