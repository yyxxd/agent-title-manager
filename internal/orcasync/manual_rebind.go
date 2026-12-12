package orcasync

import (
	"context"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// VerifyRebind never writes. Only the desktop's explicit sync.bind request
// probes an unbound record for a complete roster with an explicit null.
func (i *Integration) VerifyRebind(ctx context.Context, t engine.UnboundRetryTarget) (engine.RebindEvidence, error) {
	var none engine.RebindEvidence
	handle := t.NativeHandle
	if handle == "" && t.Agent != "pi" {
		handle = t.SessionID
	}
	if !i.Active(ctx, t.Agent) || (t.Agent == "antigravity" && t.NativeHandle == "") || !validLocator(ctx, i.Validate, t.Agent, t.SessionID, handle) {
		return none, ErrSkipped
	}
	probe := context.WithValue(ctx, botObservationKey{}, t.OrcaID)
	if t.Policy == "" && t.Agent != "codex" {
		probe = ctx
	}
	bound, ok := i.resolve(probe, t.Agent, t.SessionID, handle, t.OrcaID, "", []time.Duration{0, 250 * time.Millisecond, 750 * time.Millisecond, 1500 * time.Millisecond})
	if !ok {
		return none, ErrUnavailable
	}
	b := engine.RebindEvidence{ID: bound.ID, Title: bound.Title, Origin: bound.Origin, Handle: handle, Kind: bound.Kind}
	if t.Policy == "" && !bound.unnamedBot {
		return b, nil
	}
	if t.SourceScope == "" || bound.Origin != titleAuto || bound.Title != t.Expected || (t.OrcaID != "" && t.OrcaID != bound.ID) ||
		(t.Policy != "" && (t.Policy == "orca_unnamed_bot") != bound.unnamedBot) {
		return none, ErrSkipped
	}
	at := bound.location
	scope, err := i.rebindNative(probe, t, bound)
	if err != nil {
		return none, err
	}
	live, ok := i.resolve(probe, t.Agent, t.SessionID, handle, bound.ID, bound.Surface, []time.Duration{0})
	if !ok || live.Origin != bound.Origin || live.Title != bound.Title || live.Kind != bound.Kind || live.unnamedBot != bound.unnamedBot || !i.Active(ctx, t.Agent) {
		return none, ErrSkipped
	}
	current := live.location
	digest := func(p place) string { return endpointDigest(p, t.Agent, t.SessionID, handle, scope, t.SourceScope) }
	if digest(at) != digest(current) || !sameSyncPlace(at, current) || at.PaneTitle != current.PaneTitle {
		return none, ErrSkipped
	}
	if checked, err := i.rebindNative(probe, t, live); err != nil || checked != scope {
		return none, ErrSkipped
	}
	b.Endpoint = digest(current)
	if bound.unnamedBot && current.PaneKey != "" && current.Handle == "" && current.BotOwner != "" && strings.TrimPrefix(current.ID, idPrefix) == bound.ID {
		// v0.9.1 omitted paneKey when pinning a chat. This comparison cannot
		// establish the historical pane, only the identity of today's owner.
		current.PaneKey = ""
		b.LegacyEndpoint = digest(current)
	}
	return b, nil
}

func (i *Integration) rebindNative(ctx context.Context, t engine.UnboundRetryTarget, b Binding) (string, error) {
	var scope, title string
	var err error
	switch {
	case b.Surface == "terminal":
		title, err = i.readScopedTerminal(ctx, t.Agent, t.SessionID, b.Handle, t.SourceScope)
	case t.Agent == "pi":
		if nativeScopeDigest(b.Handle) != t.SourceScope || i.ReadNative == nil {
			return "", ErrSkipped
		}
		title, err = i.ReadNative(ctx, t.Agent, t.SessionID, b.Handle)
	default:
		account, scopeErr := NativeNamingScope(ctx, t.Agent, t.SessionID, b)
		if scopeErr != nil || nativeScopeDigest(account) != t.SourceScope || i.ReadNativeAt == nil {
			return "", ErrSkipped
		}
		scope = t.SourceScope
		title, err = i.ReadNativeAt(ctx, t.Agent, t.SessionID, account)
	}
	if err != nil || title != t.Title {
		return "", ErrNativeStale
	}
	return scope, nil
}
