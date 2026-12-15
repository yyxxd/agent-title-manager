package orcasync

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// CanaryEndpoint knows exactly one local session and profile. Its Run must
// already be pinned to the verified runtime and never launch another host.
type CanaryEndpoint struct {
	Run                                                                                                      func(context.Context, ...string) ([]byte, error)
	Validate                                                                                                 NativeHandleValidator
	Agent, NativeID, NativeHandle, OrcaID, Surface, Workspace, Handle, PaneKey, BotOwner, RuntimeID, Profile string
	PID                                                                                                      uint32
}

func (c CanaryEndpoint) observe(ctx context.Context) (place, error) {
	var status struct {
		OK     bool
		Result struct {
			App     struct{ PID uint32 }
			Runtime struct {
				Reachable bool
				RuntimeID string
			}
		}
	}
	if c.Run == nil || c.Validate == nil || c.RuntimeID == "" || c.PID == 0 {
		return place{}, ErrSkipped
	}
	wire, err := c.Run(ctx, "status", "--environment", "local", "--json")
	if err != nil || json.Unmarshal(wire, &status) != nil || !status.OK ||
		!status.Result.Runtime.Reachable || status.Result.Runtime.RuntimeID != c.RuntimeID || status.Result.App.PID != c.PID {
		return place{}, ErrSkipped
	}
	if c.BotOwner != "" {
		ctx = context.WithValue(ctx, botObservationKey{}, true)
	}
	at, bound := discover(ctx, c.Run, c.Validate, c.Agent, c.NativeID, c.NativeHandle, c.OrcaID, c.Surface, []time.Duration{0})
	if bound && c.Surface == "terminal" {
		location, err := showAgentPlace(ctx, c.Run, c.OrcaID)
		if err != nil || location.Kind != at.Kind || location.Agent != at.Agent || location.PaneKey != at.PaneKey {
			return place{}, ErrSkipped
		}
		at.Workspace = location.Workspace
	}
	if !bound || !readablePlaceTitle(at) || strings.TrimPrefix(at.ID, idPrefix) != c.OrcaID || at.Kind != c.Surface || at.Workspace != c.Workspace ||
		at.BotOwner != c.BotOwner || at.PaneKey != c.PaneKey || c.Surface == "terminal" && (at.Handle != c.Handle || at.Handle == "") {
		return place{}, ErrSkipped
	}
	return at, nil
}

func (c CanaryEndpoint) approvedOrigin(ctx context.Context, at place) string {
	if at.Kind == "terminal" && *at.Title == "" {
		return titleAuto
	}
	if at.Kind == "chat" {
		return titleOrigin(ctx, filepath.Join(c.Profile, "agent-session-domain.db"), c.Agent, c.OrcaID, *at.Title)
	}
	return titleUnknown
}

func (c CanaryEndpoint) Binding(ctx context.Context) (Binding, bool) {
	at, err := c.observe(ctx)
	if err != nil || c.approvedOrigin(ctx, at) != titleAuto {
		return Binding{}, false
	}
	kind := "project"
	if c.BotOwner != "" {
		kind = "bot"
	}
	return Binding{ID: c.OrcaID, Handle: c.NativeHandle, Title: *at.Title, Origin: titleAuto, Kind: kind, Surface: c.Surface}, true
}

func (c CanaryEndpoint) Writer() engine.CanaryOrcaWriter {
	return engine.CanaryOrcaWriter{
		TerminalLabel: c.Surface == "terminal",
		Read: func(ctx context.Context) (string, error) {
			at, err := c.observe(ctx)
			if err != nil {
				return "", err
			}
			return *at.Title, nil
		},
		Rename: func(ctx context.Context, expected, desired string) error {
			at, err := c.observe(ctx)
			if err != nil || *at.Title != expected || c.approvedOrigin(ctx, at) != titleAuto {
				return ErrSkipped
			}
			if at.Kind == "terminal" {
				return call(ctx, c.Run, nil, "terminal", "rename", "--terminal", c.Handle, "--title", desired)
			}
			return call(ctx, c.Run, nil, "chat", "rename", "--session", c.OrcaID, "--name", desired)
		},
	}
}
