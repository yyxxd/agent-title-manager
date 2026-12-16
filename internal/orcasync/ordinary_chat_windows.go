package orcasync

import (
	"context"
	"path/filepath"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// EnableOrdinaryChat attaches the pinned Windows writer. Each provider has
// to supply a trusted match between the host settlement and its native turn.
func (i *Integration) EnableOrdinaryChat(readNative func(context.Context, string, string, string) (string, string, error)) {
	i.chat = func(ctx context.Context, agent, id, native, handle, scope string) (*verifiedOrcaChatWriter, error) {
		if agent != "codex" || !i.Active(ctx, agent) || !nativeID.MatchString(id) || !nativeID.MatchString(native) || handle != native || scope == "" || readNative == nil {
			return nil, ErrUnverifiedOrcaPeer
		}
		return openOrdinaryCodex(ctx, id, native, scope, readNative)
	}
}

func openOrdinaryCodex(ctx context.Context, id, native, scope string, readNative func(context.Context, string, string, string) (string, string, error)) (*verifiedOrcaChatWriter, error) {
	path := orcaDatabase()
	profile := filepath.Dir(path)
	p, err := openOrdinaryOrcaPipe(ctx, profile)
	if err != nil {
		return nil, err
	}
	baseline, err := readOrdinaryCodexRecord(ctx, path, id, native, scope, p.startedAt)
	if err != nil {
		p.close()
		return nil, ErrUnverifiedOrcaPeer
	}
	physical := baseline.physicalID()
	return &verifiedOrcaChatWriter{pipe: p, mode: engine.OrcaChatForward, acceptMatchingReply: true,
		physical: physical, registryScope: nativeScopeDigest(profile),
		readOrca: func(ctx context.Context) (orcaChatTitle, error) {
			if err := p.verifyFolder(ctx, baseline.Workspace); err != nil {
				return orcaChatTitle{}, err
			}
			row, err := readOrdinaryCodexRecord(ctx, path, id, native, scope, p.startedAt)
			if err != nil || row.physicalID() != physical {
				return orcaChatTitle{}, ErrNativeStale
			}
			origin, title := ordinaryChatName("codex", row.Name, true)
			return orcaChatTitle{ID: id, Scope: scope, Revision: row.HostRevision, NativeRevision: row.NativeRevision, Title: title, Origin: origin}, nil
		},
		readNative: func(ctx context.Context) (orcaChatTitle, error) {
			if validateAccountDirectory(baseline.Account) != nil || nativeScopeDigest(baseline.Account) != scope {
				return orcaChatTitle{}, ErrNativeStale
			}
			title, rev, err := readNative(ctx, "codex", native, baseline.Account)
			if err != nil || !sessionID.MatchString(rev) || !validObservedTitle(title) {
				return orcaChatTitle{}, ErrNativePending
			}
			return orcaChatTitle{ID: native, Scope: scope, Revision: rev, Title: title}, nil
		}}, nil
}
