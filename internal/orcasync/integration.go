package orcasync

import (
	"context"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

type Gate func(context.Context, string) (bool, error)

type Integration struct {
	Enabled                Gate
	Changes                func() <-chan struct{}
	Validate               NativeHandleValidator
	ValidatePiAt           func(context.Context, string, string, string) bool
	ReadPiAt               func(context.Context, string, string, string) (string, error)
	ReadNative             NativeTitleReader
	ReadNativeAt           NativeTitleReader
	ReadAntigravityAt      func(context.Context, string, string, string) (string, error)
	ReadNativeInScope      func(context.Context, string, string, string, string) (string, error)
	MatchManaged           func(context.Context, string, string, string, string, string) (bool, error)
	RegisterChat           func(context.Context, engine.SessionSource, engine.SessionSighting, int64) error
	ProtectChat            func(context.Context, engine.SessionSource, engine.SessionSighting) error
	ObserverProfile        string
	RegistryAccountAllowed func(string) bool
	RegistryNoBots         func(context.Context) bool
	RegistrySnapshot       func() (string, error)

	official      runCLI
	run           runCLI
	origin        func(context.Context, string, string, string) string
	chat          openOrcaChatWriter
	ordinaryPeer  func(context.Context) (*authenticatedOrcaPipe, error)
	ordinaryNames *ordinaryNameWatch
}

func (i *Integration) Active(ctx context.Context, agent string) bool {
	if ctx.Err() != nil || i.Enabled == nil {
		return false
	}
	enabled, err := i.Enabled(ctx, agent)
	return ctx.Err() == nil && err == nil && enabled
}

func (i *Integration) NativeTitleMatches(ctx context.Context, agent, session, handle, title string) (bool, error) {
	if !i.Active(ctx, agent) || i.ReadNative == nil {
		return false, nil
	}
	ctx, cancel := i.operation(ctx, agent)
	defer cancel()
	current, err := i.ReadNative(ctx, agent, session, handle)
	return current == title && i.Active(ctx, agent), err
}

// 每次外部操作前重新读取开关，配置变动也会取消已启动的命令。
func (i *Integration) operation(parent context.Context, agent string) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	if i.Changes != nil {
		changed := i.Changes()
		go func() {
			for {
				if !i.Active(ctx, agent) {
					cancel()
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-changed:
					changed = i.Changes()
				}
			}
		}()
	}
	return ctx, cancel
}

func (i *Integration) command(agent string) runCLI {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		if !i.Active(ctx, agent) {
			return nil, ErrSkipped
		}
		if i.run != nil {
			return i.run(ctx, args...)
		}
		if i.official != nil && engine.RequiresOrcaWriterProof(agent) {
			return i.official(ctx, args...)
		}
		return localCLI(ctx, args...)
	}
}

func databaseOrigin(ctx context.Context, agent, id, title string) string {
	return titleOrigin(ctx, orcaDatabase(), agent, id, title)
}

func (i *Integration) titleOrigin(ctx context.Context, agent, id, title string) string {
	if !i.Active(ctx, agent) {
		return titleUnknown
	}
	if i.origin != nil {
		return i.origin(ctx, agent, id, title)
	}
	return databaseOrigin(ctx, agent, id, title)
}

func (i *Integration) ResolveTitleOrigin(ctx context.Context, agent, session, handle, hint string) (Binding, bool) {
	kind := ""
	if agent == "antigravity" && handle == "" {
		return Binding{}, false
	}
	if engine.RequiresOrcaWriterProof(agent) {
		ctx = context.WithValue(ctx, botObservationKey{}, true)
	}
	return i.resolve(ctx, agent, session, handle, hint, kind, []time.Duration{0})
}

func (i *Integration) RetryBinding(ctx context.Context, agent, session, handle, hint string) (Binding, bool) {
	kind := ""
	if agent == "antigravity" && handle == "" {
		return Binding{}, false
	}
	return i.resolve(ctx, agent, session, handle, hint, kind, []time.Duration{0, 250 * time.Millisecond, 750 * time.Millisecond, 1500 * time.Millisecond})
}

func (i *Integration) resolve(ctx context.Context, agent, session, handle, hint, kind string, delays []time.Duration) (Binding, bool) {
	if !i.Active(ctx, agent) {
		return Binding{}, false
	}
	if handle == "" && agent != "pi" {
		handle = session
	}
	ctx, cancel := i.operation(ctx, agent)
	defer cancel()
	validate := i.Validate
	if agent == "pi" && i.ValidatePiAt != nil && hint != "" {
		validate = i.piValidator(hint)
	}
	at, ok := discover(ctx, i.command(agent), validate, agent, session, handle, hint, kind, delays)
	if !ok {
		return Binding{}, false
	}
	if agent == "antigravity" && at.Kind == "chat" {
		if _, err := acpRoot(ctx, at.ID, session); err != nil {
			return Binding{}, false
		}
	}
	origin := resolvePlaceOrigin(ctx, at, i.titleOrigin)
	if agent == "codex" && at.Kind == "chat" && origin == titleUnknown {
		// Orca 可能在读取列表与读取来源之间把首句占位替换为自动标题。
		refreshed, verified := discover(ctx, i.command(agent), i.Validate, agent, session, handle, at.ID, at.Kind, []time.Duration{0})
		if !verified {
			return Binding{}, false
		}
		at = refreshed
		origin = resolvePlaceOrigin(ctx, at, i.titleOrigin)
	}
	if !i.Active(ctx, agent) {
		return Binding{}, false
	}
	id := strings.TrimPrefix(at.ID, idPrefix)
	category := ""
	if at.Bot {
		category = "bot"
	} else if at.Kind == "chat" && agent == "codex" {
		category = codexSessionKind(ctx, id)
	}
	identity := at.BotOwner
	if at.Kind == "terminal" {
		identity = at.PaneKey + "/" + at.Handle
	} else if at.Kind == "chat" && !at.Bot {
		identity = endpointDigest(at, agent, session, handle, "", "")
	}
	bound := Binding{ID: id, Title: *at.Title, Origin: origin, Handle: handle, Kind: category, Surface: at.Kind, TargetIdentity: identity, unnamedBot: at.unnamedBot}
	if i.chat != nil && bound.Surface == "chat" && (!at.Bot || at.unnamedBot) {
		if agent == "antigravity" {
			locator, err := acpLocation(ctx, id, session)
			if err == nil {
				i.bindVerifiedChat(ctx, &bound, agent, session, locator.Scope)
			}
		} else if account, err := NativeNamingScope(ctx, agent, session, bound); err == nil {
			i.bindVerifiedChat(ctx, &bound, agent, session, nativeScopeDigest(account))
		}
	}
	// Protection compares Binding by value. Keep ordinary bindings unchanged;
	// the title is already captured by value, never retain its pointer.
	if inspectingBot(ctx) {
		at.Title = nil
		bound.location = at
	}
	return bound, true
}

func (i *Integration) SyncVerified(ctx context.Context, id, expected, title, agent, session, handle string) error {
	if !i.Active(ctx, agent) {
		return ErrSkipped
	}
	ctx, cancel := i.operation(ctx, agent)
	defer cancel()
	if intent, ok := engine.OrcaChatSync(ctx); ok {
		return i.syncVerifiedChat(ctx, id, expected, title, agent, session, handle, intent)
	}
	scope, durable := engine.SyncIntentScope(ctx)
	if !durable {
		lock.Lock()
		defer lock.Unlock()
	}
	validate, reader := i.Validate, i.ReadNative
	// 已有原生回执的旧 Bot 补同步仍核对原锁和目标。启用受信写入后也要发送条件请求。
	var botPipe *authenticatedOrcaPipe
	if engine.IsUnnamedBotSync(ctx) && i.chat != nil {
		if i.ordinaryPeer == nil || agent != "codex" || expected != "" || !durable || scope == "" {
			return ErrSkipped
		}
		var err error
		botPipe, err = i.ordinaryPeer(ctx)
		if err != nil || botPipe == nil {
			return ErrSkipped
		}
		defer botPipe.close()
	}
	var beforeWrite preflight
	if i.run == nil && engine.RequiresOrcaWriterProof(agent) {
		beforeWrite = requireVerifiedChatWriter
	}
	if agent == "pi" && i.ValidatePiAt != nil && i.ReadPiAt != nil {
		validate = i.piValidator(id)
		reader = func(ctx context.Context, agent, native, handle string) (string, error) {
			if account, known := i.piAccount(ctx, id, native, handle); known {
				if account == "" {
					return "", ErrNativePending
				}
				return i.ReadPiAt(ctx, native, handle, account)
			}
			return i.ReadNative(ctx, agent, native, handle)
		}
	}
	return syncWithChecks(ctx, i.command(agent), id, expected, title, agent, session, handle, syncChecks{
		validate: validate, read: reader, readAt: i.ReadNativeAt, origin: i.titleOrigin, matchManaged: i.MatchManaged,
		beforeWrite: beforeWrite, botPipe: botPipe,
		scope: scope, readScoped: i.readScopedTerminal,
		account: func(ctx context.Context, at place) (string, error) {
			if scope == "" || at.Kind == "terminal" {
				return "", nil
			}
			binding := Binding{ID: strings.TrimPrefix(at.ID, idPrefix), Surface: at.Kind, Handle: handle}
			account, err := NativeNamingScope(ctx, agent, session, binding)
			if err != nil || account == "" && agent != "pi" {
				return "", ErrNativePending
			}
			proven := account
			if agent == "antigravity" {
				locator, err := acpLocation(ctx, binding.ID, session)
				if err != nil || locator.Scope != scope {
					return "", ErrNativeStale
				}
				return account, nil
			}
			if agent == "pi" {
				proven = handle
			}
			if nativeScopeDigest(proven) != scope {
				return "", ErrNativeStale
			}
			return account, nil
		},
		readChat: func(ctx context.Context, _, session, _ string) (string, error) {
			if !i.Active(ctx, agent) {
				return "", ErrSkipped
			}
			return i.readAntigravityChatTitle(ctx, id, session)
		},
	})
}

func requireVerifiedChatWriter(ctx context.Context, at place) error {
	// 旧版原生回执补同步有独立的写入凭据。普通自动命名不能走这条路径。
	if at.Kind == "chat" && (!at.Bot || at.unnamedBot && !engine.IsUnnamedBotSync(ctx)) {
		return ErrSkipped
	}
	return nil
}
