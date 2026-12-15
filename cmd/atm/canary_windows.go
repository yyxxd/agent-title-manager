package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/canary"
	"github.com/yyxxd/agent-title-manager/internal/desktop"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/ipc"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
	"github.com/yyxxd/agent-title-manager/internal/pluginmgr"
)

func runCanary() error {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("atm-canary " + desktop.BuildVersion())
		return nil
	}
	if len(os.Args) != 2 || os.Args[1] != "--canary" && os.Args[1] != "--canary-health" && os.Args[1] != "--canary-revoke" {
		return engine.ErrCanaryWriteBlocked
	}
	cfg, err := canary.Load(os.Getenv("ATM_CANARY_CONFIG"))
	if err != nil {
		return err
	}
	if os.Args[1] == "--canary-revoke" {
		return cfg.Revoke()
	}
	nonce := canary.NewNonce()
	scope, err := cfg.Scope(nonce)
	if err != nil {
		return err
	}
	if os.Args[1] == "--canary-health" {
		core, err := engine.OpenCanary(cfg.DataDir, engine.CanaryTarget{}, nil, nil)
		if err != nil {
			return err
		}
		defer core.Close()
		value, err := core.Handle(context.Background(), "records.sources.health", nil)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(value)
	}
	if cfg.Mode == "migrate" {
		if err := cfg.Consume(); err != nil {
			return err
		}
		return engine.MigrateCanary(cfg.DataDir, cfg.PreviousSchema)
	}
	if err := checkCanarySourceRoots(cfg); err != nil {
		return err
	}
	return serveCanary(cfg, scope, nonce)
}

func checkCanarySourceRoots(cfg canary.Config) error {
	for _, name := range strings.Fields("HOME USERPROFILE APPDATA LOCALAPPDATA TEMP TMP ORCA_E2E_HOME_DIR") {
		if !cfg.Allows(os.Getenv(name)) {
			return fmt.Errorf("canary root rejected: %s", name)
		}
	}
	for _, name := range strings.Fields("ORCA_USER_DATA_PATH CODEX_HOME CLAUDE_CONFIG_DIR PI_CODING_AGENT_DIR " +
		"ANTIGRAVITY_CONFIG_DIR ANTIGRAVITY_DATA_DIR ANTIGRAVITY_APP_DATA_DIR GEMINI_HOME") {
		if !cfg.AllowsRead(os.Getenv(name)) {
			return fmt.Errorf("canary source rejected: %s", name)
		}
	}
	for _, key := range []string{"ORCA_AGENT_SESSION_ID", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN",
		"ANTIGRAVITY_LS_ADDRESS", "ANTIGRAVITY_CSRF_TOKEN", "ORCA_CLI_COMMAND", "ORCA_PAIRING_CODE", "ORCA_ENVIRONMENT"} {
		if os.Getenv(key) != "" {
			return fmt.Errorf("canary inherited provider or connection: %s", key)
		}
	}
	return nil
}

func serveCanary(cfg canary.Config, scope, nonce string) error {
	var active func() bool
	var write func(context.Context, string, string, string) error
	var readNative func(context.Context) (string, error)
	if cfg.Mode == "allow-live" {
		// No direct/default CLI is allowed to reach a real Orca profile.
		// Enable a dual target only once its checked transport can be wired.
		if cfg.Target.OrcaID != "" || cfg.Target.Agent != "pi" {
			return fmt.Errorf("%w: no verified writable host transport", engine.ErrCanaryWriteBlocked)
		}
		readNative = func(ctx context.Context) (string, error) {
			if !cfg.AllowsNativeSession() {
				return "", engine.ErrCanaryWriteBlocked
			}
			return pluginmgr.ReadCanaryPiTitle(ctx, cfg.Target.NativeID, cfg.NativeWriteFile,
				os.Getenv("PI_CODING_AGENT_DIR"), cfg.Target.ProjectDir, cfg.Target.CreatedAfter)
		}
		if before, err := readNative(context.Background()); err != nil || before != cfg.Target.BeforeTitle {
			return fmt.Errorf("%w: native session baseline unavailable", engine.ErrCanaryWriteBlocked)
		}
	}
	if cfg.Mode == "allow-test" || cfg.Mode == "allow-live" {
		if err := cfg.Consume(); err != nil {
			return err
		}
		active = cfg.Live
		if cfg.OrcaTitleFile != "" {
			write = cfg.WriteFixtureOrca
		}
	}
	core, err := engine.OpenCanary(cfg.DataDir, cfg.Target, active, write)
	if err != nil {
		return err
	}
	defer core.Close()
	core.SetCanaryProof(cfg.Proof)
	listener, err := ipc.Listen(scope)
	if err != nil {
		return err
	}
	defer listener.Close()

	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithDeadline(signalCtx, cfg.Expires)
	defer cancel()
	handler := core.Handle
	if cfg.Mode == "allow-live" {
		core.SetCanaryNativeReadback(readNative)
		if err := core.StartCanaryModel(cfg.Model); err != nil {
			return err
		}
		var stopIngress func()
		handler, stopIngress = desktop.StartCanaryIngress(ctx, desktop.Backend{
			Engine: core.Handle,
			Enabled: func(_ context.Context, agent string) (bool, error) {
				return agent == cfg.Target.Agent && cfg.Live(), nil
			},
			InboxEnqueue: core.EnqueueInbox, InboxClaimDue: core.ClaimDueInbox,
			InboxUpdate: core.UpdateInbox, InboxRetry: core.MarkInboxRetry,
		})
		defer stopIngress()
	}
	var workers sync.WaitGroup
	workers.Go(func() {
		<-ctx.Done()
		core.RevokeCanary()
		_ = listener.Close()
	})
	workers.Go(func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !cfg.Live() {
					cancel()
					return
				}
			}
		}
	})
	workers.Go(func() { desktop.RunRegistrySources(ctx, core, canarySources(cfg, core)) })
	core.PumpCanarySync()
	err = json.NewEncoder(os.Stdout).Encode(map[string]string{"mode": cfg.Mode, "pipeNonce": nonce})
	if err == nil {
		err = ipc.ServeCanary(ctx, listener, handler)
	}
	cancel()
	workers.Wait()
	return err
}

func canarySources(cfg canary.Config, core *engine.Engine) []desktop.RegistrySource {
	var sources []desktop.RegistrySource
	enabled := func(context.Context) (bool, error) {
		return true, nil
	}
	seen := make(map[engine.SessionSource]bool)
	roots := pluginmgr.NativeRegistryRoots()
	if cfg.Mode == "observe-real" {
		// Resolve the legacy desktop source separately from standalone AGY.
		// checkCanarySourceRoots and the read path validate this explicit root.
		isolatedDesktop := filepath.Join(os.Getenv("USERPROFILE"), ".gemini", "antigravity")
		desktopRoot := os.Getenv("ANTIGRAVITY_APP_DATA_DIR")
		for index, source := range roots {
			if source.Agent == "antigravity" && source.Home == isolatedDesktop {
				roots[index].Home = desktopRoot
				roots[index].Path = filepath.Join(desktopRoot, "brain")
			}
		}
	}
	for _, root := range roots {
		id := engine.SessionSource{Agent: root.Agent, Entry: "native", Scope: root.Scope()}
		if seen[id] {
			continue
		}
		seen[id] = true
		scanner := pluginmgr.NativeRegistryScanner{Root: root, AllowFile: cfg.AllowsRead}
		sources = append(sources, desktop.RegistrySource{Identity: id, Enabled: enabled,
			ReadPage: func(ctx context.Context, page engine.SourceCoverage) ([]engine.SessionSighting, string, error) {
				if !cfg.AllowsRead(root.Home) || !cfg.AllowsRead(root.Path) {
					return nil, "", os.ErrPermission
				}
				items, next, err := scanner.ReadPage(ctx, page.Checkpoint, page.StartedAt)
				out := make([]engine.SessionSighting, 0, len(items))
				for _, item := range items {
					out = append(out, registrySighting(item))
				}
				return out, next, err
			}})
	}
	m := pluginmgr.New(cfg.DataDir, "")
	orca := &orcasync.Integration{RegistryAccountAllowed: cfg.AllowsRead, ValidatePiAt: m.ValidatePiAt}
	if cfg.RealSources() {
		orca.RegistrySnapshot = cfg.OrcaReadSnapshot
	}
	for _, agent := range []string{"codex", "claude", "pi", "antigravity"} {
		for _, entry := range []string{"orca", "bot"} {
			id := orcasync.RegistrySource(agent, entry)
			sources = append(sources, desktop.RegistrySource{Identity: id, Enabled: enabled,
				ReadPage: func(ctx context.Context, page engine.SourceCoverage) ([]engine.SessionSighting, string, error) {
					if cfg.RealSources() {
						return orca.ReadRegistryPage(ctx, core, id, page)
					}
					path := filepath.Join(os.Getenv("ORCA_USER_DATA_PATH"), "agent-session-domain.db")
					if !cfg.Allows(path) {
						return nil, "", errors.New("canary Orca fixture unavailable")
					}
					for _, suffix := range []string{"-wal", "-shm", "-journal"} {
						if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) && !cfg.Allows(path+suffix) {
							return nil, "", os.ErrPermission
						}
					}
					return orca.ReadRegistryPage(ctx, core, id, page)
				}})
		}
	}
	return sources
}
