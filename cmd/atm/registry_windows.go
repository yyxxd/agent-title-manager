package main

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/desktop"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
	"github.com/yyxxd/agent-title-manager/internal/pluginmgr"
)

func startSessionRegistry(ctx context.Context, core *engine.Engine, plugins *pluginmgr.Manager, orca *orcasync.Integration) {
	sources := []desktop.RegistrySource{}
	seen := make(map[engine.SessionSource]bool)
	for _, root := range pluginmgr.NativeRegistryRoots() {
		source := engine.SessionSource{Agent: root.Agent, Entry: "native", Scope: root.Scope()}
		if seen[source] {
			continue
		}
		seen[source] = true
		sources = append(sources, nativeRegistrySource(core, plugins, root, source))
	}
	for _, agent := range []string{"codex", "claude", "pi", "antigravity"} {
		for _, entry := range []string{"orca", "bot"} {
			source := orcasync.RegistrySource(agent, entry)
			sources = append(sources, orcaRegistrySource(core, plugins, orca, source))
		}
	}
	desktop.RunRegistrySources(ctx, core, sources)
}

func orcaRegistrySource(core *engine.Engine, plugins *pluginmgr.Manager, orca *orcasync.Integration,
	source engine.SessionSource) desktop.RegistrySource {
	var items []engine.SessionSighting
	return desktop.RegistrySource{
		Identity: source,
		Enabled:  func(ctx context.Context) (bool, error) { return orca.Enabled(ctx, source.Agent) },
		ReadPage: func(ctx context.Context, page engine.SourceCoverage) ([]engine.SessionSighting, string, error) {
			var next string
			var err error
			items, next, err = orca.ReadRegistryPage(ctx, core, source, page)
			return items, next, err
		},
		AfterPage: func(ctx context.Context, page engine.SourceCoverage) {
			if source.Agent != "claude" && source.Agent != "pi" {
				return
			}
			attempts := 0
			for _, p := range items {
				if ctx.Err() != nil || attempts >= 2 {
					return
				}
				if available, _ := core.StartRegistryRecovery(ctx, source, p); !available {
					continue
				}
				attempts++
				probe, cancel := context.WithTimeout(ctx, 10*time.Second)
				token, _ := core.RegistryRecoveryToken(probe, source, p)
				var done bool
				var err error
				if token != "" {
					done, err = restoreOrcaRegistryItem(probe, plugins, orca, source, p, page.StartedAt, token)
				}
				cancel()
				finishRegistryProbe(ctx, core, source, p, done, err)
			}
		},
	}
}

func restoreOrcaRegistryItem(ctx context.Context, plugins *pluginmgr.Manager, orca *orcasync.Integration,
	source engine.SessionSource, p engine.SessionSighting, startedAt int64, token string) (bool, error) {
	target, err := orca.RegistryRecoveryTarget(ctx, source, p, startedAt)
	if err != nil {
		return false, err
	}
	root, path, err := pluginmgr.RegistryRecoveryFile(source.Agent, p.NativeID, target.Account, target.File)
	if err != nil {
		return false, err
	}
	done, err := plugins.RecoverRegistryItem(ctx, root, pluginmgr.NativeRegistryItem{
		SessionID: p.NativeID, Path: path, OrcaID: p.SessionID,
	}, startedAt, token)
	return err == nil && done, err
}

func nativeRegistrySource(core *engine.Engine, plugins *pluginmgr.Manager, root pluginmgr.NativeRegistryRoot, source engine.SessionSource) desktop.RegistrySource {
	var items []pluginmgr.NativeRegistryItem
	scanner := pluginmgr.NativeRegistryScanner{Root: root}
	return desktop.RegistrySource{
		Identity: source,
		Enabled:  func(ctx context.Context) (bool, error) { return plugins.Enabled(ctx, root.Agent) },
		ReadPage: func(ctx context.Context, page engine.SourceCoverage) ([]engine.SessionSighting, string, error) {
			var next string
			var err error
			items, next, err = scanner.ReadPage(ctx, page.Checkpoint, page.StartedAt)
			out := make([]engine.SessionSighting, 0, len(items))
			for _, item := range items {
				out = append(out, registrySighting(item))
			}
			return out, next, err
		},
		AfterPage: func(ctx context.Context, page engine.SourceCoverage) {
			attempted := 0
			for _, item := range items {
				if ctx.Err() != nil || attempted >= 2 {
					return
				}
				sighting := registrySighting(item)
				if available, _ := core.StartRegistryRecovery(ctx, source, sighting); !available {
					continue
				}
				attempted++
				probe, cancel := context.WithTimeout(ctx, 10*time.Second)
				token, err := core.RegistryRecoveryToken(probe, source, sighting)
				var done bool
				if err == nil && token != "" {
					done, err = plugins.RecoverRegistryItem(probe, root, item, page.StartedAt, token)
				}
				cancel()
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					log.Printf("Session registry recovery (%s) failed: %T", root.Agent, err)
				}
				finishRegistryProbe(ctx, core, source, sighting, done, err)
			}
		},
	}
}

func finishRegistryProbe(ctx context.Context, core *engine.Engine, source engine.SessionSource, item engine.SessionSighting, done bool, err error) {
	if errors.Is(err, pluginmgr.ErrRegistryTranscriptFormat) {
		_ = core.ReportRegistryRecoveryFormat(ctx, source, item)
		return
	}
	_ = core.FinishRegistryRecovery(ctx, source, item, done)
}

func registrySighting(item pluginmgr.NativeRegistryItem) engine.SessionSighting {
	return engine.SessionSighting{SessionID: item.SessionID, NativeID: item.NativeID, NativeScope: item.NativeScope,
		Revision: item.Revision, State: item.State, Reason: item.Reason, Historical: item.Historical, Verified: item.Verified,
		ObservedAt: item.ObservedAt, Authoritative: true}
}
