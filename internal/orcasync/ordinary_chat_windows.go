package orcasync

import (
	"context"
	"path/filepath"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// EnableOrdinaryChat attaches the pinned Windows writer. Each provider has
// to supply a trusted match between the host settlement and its native turn.
type NativeTitleSettlement struct {
	Title, Revision, RoundContent string
	StartedAt, CompletedAt        int64
}

type scopedSettlementReader func(context.Context, string, string, string, string) (NativeTitleSettlement, error)

func (i *Integration) EnableOrdinaryChat(readNative scopedSettlementReader) {
	i.ordinaryNames = &ordinaryNameWatch{}
	i.official = officialCLI
	i.ordinaryPeer = shareCLIHost(func(ctx context.Context) (*authenticatedOrcaPipe, error) {
		return openOrdinaryCLI(ctx, filepath.Dir(orcaDatabase()))
	})
	i.chat = func(ctx context.Context, agent, id, native, handle, scope string) (*verifiedOrcaChatWriter, error) {
		if !engine.RequiresOrcaWriterProof(agent) || !i.Active(ctx, agent) || !validACPDomainID(id) || !nativeID.MatchString(native) || handle != native || scope == "" || readNative == nil {
			return nil, ErrUnverifiedOrcaPeer
		}
		return i.openOrdinaryChat(ctx, agent, id, native, scope, readNative)
	}
}

func (i *Integration) openOrdinaryChat(ctx context.Context, agent, id, native, scope string, readNative scopedSettlementReader) (*verifiedOrcaChatWriter, error) {
	path := orcaDatabase()
	profile := filepath.Dir(path)
	p, err := i.ordinaryPeer(ctx)
	if err != nil {
		return nil, err
	}
	baseline, err := readOrdinaryChatRecord(ctx, path, agent, id, native, scope, p.startedAt)
	if err != nil {
		p.close()
		// 已固定的进程与管道仍须核对工作区。读取失败时让上层有界重验，
		// 不把一次超时解释为永久身份不符。
		if err == ErrUnverifiedOrcaPeer || err == ErrNativeStale {
			return nil, ErrUnverifiedOrcaPeer
		}
		return nil, ErrUnavailable
	}
	physical, instance, err := p.verifyWorkspace(ctx, baseline)
	if err != nil {
		p.close()
		return nil, err
	}
	owner, err := pinBotOwner(ctx, officialCLI, agent, id, baseline)
	if err != nil {
		p.close()
		return nil, err
	}
	target := physical
	if owner != "" {
		target = engine.DigestTitle(physical + "\x00bot\x00" + owner)
	}
	mode := engine.OrcaChatForward
	registryScope, project := nativeScopeDigest(profile), ""
	if agent == "antigravity" {
		mode = engine.OrcaChatOnly
		if owner == "" {
			project = baseline.acpProject(registryScope, instance)
		}
	}
	return &verifiedOrcaChatWriter{pipe: p, mode: mode, acceptMatchingReply: true,
		physical: target, registryScope: registryScope, chatProject: project, activeLink: baseline.ActiveLink,
		readOrca: func(ctx context.Context) (orcaChatTitle, error) {
			if live, _, err := p.verifyWorkspace(ctx, baseline); err != nil || live != physical {
				return orcaChatTitle{}, ErrNativeStale
			}
			row, err := readOrdinaryChatRecord(ctx, path, agent, id, native, scope, p.startedAt)
			if err != nil || row.physicalID() != baseline.physicalID() || row.ActiveLink != baseline.ActiveLink ||
				row.TitleRoot != baseline.TitleRoot || row.TranscriptRoot != baseline.TranscriptRoot ||
				project != "" && row.acpProject(registryScope, instance) != project {
				return orcaChatTitle{}, ErrNativeStale
			}
			origin, title := ordinaryChatName(agent, row.Name, true)
			if owner != "" {
				live, err := readBotOwner(ctx, officialCLI, agent, id)
				if err != nil || live.BotOwner != owner || live.Title == nil {
					return orcaChatTitle{}, ErrNativeStale
				}
				if live.unnamedBot && origin == titleAuto && len(row.Name.ConversationName) == 0 {
					title = ""
				} else if origin != titleManual || title != *live.Title {
					return orcaChatTitle{}, ErrNativeStale
				}
			}
			var providerBaseline string
			if origin == titleUnknown && len(row.Name.ConversationNameSource) == 0 && len(row.Name.CustomLabel) == 0 {
				candidate := row.witnessedName()
				proven, providerProven := i.ordinaryNames.proof(p.incarnation, time.Now(), candidate)
				if proven || row.initialNameProven {
					origin, title = titleAuto, candidate.title
				}
				if (providerProven || row.initialNameProven) && candidate.providerID == native {
					providerBaseline = candidate.providerTitle
				}
			}
			return orcaChatTitle{ID: id, Scope: scope, Revision: row.HostRevision, NativeRevision: row.NativeRevision,
				RoundContent: row.RoundContent, StartedAt: row.StartedAt, CompletedAt: row.LastTurn.At, Title: title, Origin: origin, ProviderBaseline: providerBaseline}, nil
		},
		readNative: func(ctx context.Context) (orcaChatTitle, error) {
			if validateAccountDirectory(baseline.TitleRoot) != nil || agent != "antigravity" && nativeScopeDigest(baseline.TitleRoot) != scope {
				return orcaChatTitle{}, ErrNativeStale
			}
			got, err := readNative(ctx, agent, native, baseline.TitleRoot, baseline.TranscriptRoot)
			if err != nil || !sessionID.MatchString(got.Revision) || !validObservedTitle(got.Title) {
				return orcaChatTitle{}, ErrNativePending
			}
			return orcaChatTitle{ID: native, Scope: scope, Revision: got.Revision, Title: got.Title, RoundContent: got.RoundContent, StartedAt: got.StartedAt, CompletedAt: got.CompletedAt}, nil
		}}, nil
}

func (i *Integration) WatchOrdinaryNames(ctx context.Context) error {
	if i.ordinaryNames == nil || i.ordinaryPeer == nil {
		return ErrUnverifiedOrcaPeer
	}
	path := orcaDatabase()
	p, err := i.ordinaryPeer(ctx)
	if err != nil {
		return err
	}
	defer p.close()
	defer func() { i.ordinaryNames.observe("", time.Now(), nil) }()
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
