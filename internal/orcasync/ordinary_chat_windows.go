package orcasync

import (
	"context"
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// EnableOrdinaryChat attaches the pinned Windows writer. Each provider has
// to supply a trusted match between the host settlement and its native turn.
type NativeTitleSettlement struct {
	Title, Revision, RoundContent string
	CompletedAt                   int64
}

type scopedSettlementReader func(context.Context, string, string, string, string) (NativeTitleSettlement, error)

func (i *Integration) EnableOrdinaryChat(readNative scopedSettlementReader) {
	i.ordinaryNames = &ordinaryNameWatch{}
	i.chat = func(ctx context.Context, agent, id, native, handle, scope string) (*verifiedOrcaChatWriter, error) {
		if !engine.RequiresOrcaWriterProof(agent) || !i.Active(ctx, agent) || !validACPDomainID(id) || !nativeID.MatchString(native) || handle != native || scope == "" || readNative == nil {
			return nil, ErrUnverifiedOrcaPeer
		}
		return openOrdinaryChat(ctx, agent, id, native, scope, i.ordinaryNames, readNative)
	}
}

func openOrdinaryChat(ctx context.Context, agent, id, native, scope string, names *ordinaryNameWatch, readNative scopedSettlementReader) (*verifiedOrcaChatWriter, error) {
	path := orcaDatabase()
	profile := filepath.Dir(path)
	p, err := openOrdinaryOrcaPipe(ctx, profile)
	if err != nil {
		return nil, err
	}
	baseline, err := readOrdinaryChatRecord(ctx, path, agent, id, native, scope, p.startedAt)
	if err != nil {
		p.close()
		return nil, ErrUnverifiedOrcaPeer
	}
	physical := baseline.physicalID()
	mode := engine.OrcaChatForward
	if agent == "antigravity" {
		mode = engine.OrcaChatOnly
	}
	return &verifiedOrcaChatWriter{pipe: p, mode: mode, acceptMatchingReply: true,
		physical: physical, registryScope: nativeScopeDigest(profile),
		readOrca: func(ctx context.Context) (orcaChatTitle, error) {
			if err := p.verifyFolder(ctx, baseline.Workspace); err != nil {
				return orcaChatTitle{}, err
			}
			row, err := readOrdinaryChatRecord(ctx, path, agent, id, native, scope, p.startedAt)
			if err != nil || row.physicalID() != physical || row.TitleRoot != baseline.TitleRoot || row.TranscriptRoot != baseline.TranscriptRoot {
				return orcaChatTitle{}, ErrNativeStale
			}
			origin, title := ordinaryChatName(agent, row.Name, true)
			var providerBaseline string
			if origin == titleUnknown && len(row.Name.ConversationNameSource) == 0 && len(row.Name.CustomLabel) == 0 {
				candidate := row.witnessedName()
				proven, providerProven := names.proof(p.incarnation, time.Now(), candidate)
				if proven {
					origin, title = titleAuto, candidate.title
				}
				if providerProven && candidate.providerID == native {
					providerBaseline = candidate.providerTitle
				}
			}
			return orcaChatTitle{ID: id, Scope: scope, Revision: row.HostRevision, NativeRevision: row.NativeRevision,
				RoundContent: row.RoundContent, CompletedAt: row.LastTurn.At, Title: title, Origin: origin, ProviderBaseline: providerBaseline}, nil
		},
		readNative: func(ctx context.Context) (orcaChatTitle, error) {
			if validateAccountDirectory(baseline.TitleRoot) != nil || agent != "antigravity" && nativeScopeDigest(baseline.TitleRoot) != scope {
				return orcaChatTitle{}, ErrNativeStale
			}
			got, err := readNative(ctx, agent, native, baseline.TitleRoot, baseline.TranscriptRoot)
			if err != nil || !sessionID.MatchString(got.Revision) || !validObservedTitle(got.Title) {
				return orcaChatTitle{}, ErrNativePending
			}
			return orcaChatTitle{ID: native, Scope: scope, Revision: got.Revision, Title: got.Title, RoundContent: got.RoundContent, CompletedAt: got.CompletedAt}, nil
		}}, nil
}

func (i *Integration) WatchOrdinaryNames(ctx context.Context) error {
	if i.ordinaryNames == nil {
		return ErrUnverifiedOrcaPeer
	}
	path := orcaDatabase()
	p, err := openOrdinaryOrcaPipe(ctx, filepath.Dir(path))
	if err != nil {
		return err
	}
	defer p.close()
	defer func() { i.ordinaryNames.observe("", time.Now(), nil) }()
	var result struct{ FolderWorkspaces []json.RawMessage }
	if err := p.call(ctx, "folderWorkspace.list", struct{}{}, true, &result); err != nil {
		return err
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if !p.current() {
			return ErrUnverifiedOrcaPeer
		}
		now := time.Now()
		rows, err := readOrdinaryNameObservations(ctx, path, p.startedAt, now)
		if err != nil {
			return err
		}
		i.ordinaryNames.observe(p.incarnation, now, rows)
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}
