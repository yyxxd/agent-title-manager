package main

import (
	"context"
	"strings"

	"github.com/yyxxd/agent-title-manager/internal/canary"
	"github.com/yyxxd/agent-title-manager/internal/desktop"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
	"github.com/yyxxd/agent-title-manager/internal/platform"
	"github.com/yyxxd/agent-title-manager/internal/pluginmgr"
)

func canaryEndpoints(cfg canary.Config) (func(context.Context) (string, error), *orcasync.CanaryEndpoint, error) {
	t := cfg.Target
	read := func(ctx context.Context) (string, error) {
		if !cfg.AllowsNativeSession() || !cfg.AllowsNativeAdapter() {
			return "", engine.ErrCanaryWriteBlocked
		}
		if t.Agent == "pi" {
			return pluginmgr.ReadCanaryPiTitle(ctx, t.NativeID, cfg.NativeWriteFile, cfg.NativeHome(), t.ProjectDir, t.CreatedAfter)
		}
		a := cfg.NativeAdapter
		var secret []byte
		if t.Agent == "antigravity" {
			var err error
			secret, err = cfg.AGYSecret()
			if err != nil {
				return "", err
			}
			defer clear(secret)
		}
		reader := pluginmgr.CanaryNativeReader{Agent: t.Agent, ID: t.NativeID, Directory: a.Directory, Home: cfg.NativeHome(),
			Transcript: cfg.NativeWriteFile, Project: t.ProjectDir, CreatedAfter: t.CreatedAfter, Codex: a.Codex, AGYAddress: a.AGYAddress}
		title, err := reader.Read(ctx, a.Node, secret)
		if err == nil && !cfg.AllowsNativeAdapter() {
			return "", engine.ErrCanaryWriteBlocked
		}
		return title, err
	}
	if t.OrcaID == "" {
		if cfg.OrcaWriter != (canary.OrcaWriter{}) {
			return nil, nil, engine.ErrCanaryWriteBlocked
		}
		return read, nil, nil
	}
	if !cfg.OrcaRuntimeMatches() {
		return nil, nil, engine.ErrCanaryWriteBlocked
	}
	proof := cfg.OrcaWriter
	handle := t.NativeID
	if t.Agent == "pi" {
		handle = cfg.NativeWriteFile
	}
	endpoint := &orcasync.CanaryEndpoint{Run: cfg.RunOrca, Agent: t.Agent, NativeID: t.NativeID, NativeHandle: handle,
		OrcaID: t.OrcaID, Surface: proof.Surface, Workspace: proof.Workspace, Handle: proof.Handle, PaneKey: proof.PaneKey,
		BotOwner: proof.BotOwner, RuntimeID: proof.RuntimeID, Profile: proof.Profile, PID: proof.Process.PID,
		CreatedAfter: t.CreatedAfter, NativeBeforeTitle: t.BeforeTitle,
		Validate: func(_ context.Context, agent, session, locator string) bool {
			return agent == t.Agent && session == t.NativeID && (locator == handle ||
				t.Agent == "pi" && platform.SamePath(locator, handle)) && cfg.AllowsNativeSession()
		},
	}
	binding, ok := endpoint.Binding(context.Background())
	if !ok || binding.Title != t.OrcaBeforeTitle {
		return nil, nil, engine.ErrCanaryWriteBlocked
	}
	return read, endpoint, nil
}

func canaryOrcaIngress(cfg canary.Config, endpoint *orcasync.CanaryEndpoint, backend *desktop.Backend) {
	t := cfg.Target
	backend.OrcaEnabled = func(_ context.Context, agent string) bool { return agent == t.Agent && cfg.Live() }
	backend.ResolveTitleOrigin = func(ctx context.Context, agent, id, handle, hint string) (orcasync.Binding, bool) {
		if agent != t.Agent || id != t.NativeID || hint != "" && strings.TrimPrefix(hint, "orca_session_id:") != t.OrcaID ||
			handle != "" && !endpoint.Validate(ctx, agent, id, handle) {
			return orcasync.Binding{}, false
		}
		return endpoint.Binding(ctx)
	}
	backend.BindingMatchesScope = func(_ context.Context, agent, id string, binding orcasync.Binding, scope string) bool {
		return agent == t.Agent && id == t.NativeID && scope == t.NativeScope && binding.ID == t.OrcaID
	}
}
