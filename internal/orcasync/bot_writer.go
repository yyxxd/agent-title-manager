package orcasync

import (
	"context"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

type botWriterKey struct{}

func pinBotOwner(ctx context.Context, run runCLI, agent, id string, r ordinaryChatRecord) (string, error) {
	expected, requested := ctx.Value(botWriterKey{}).(string)
	intent, sync := engine.OrcaChatSync(ctx)
	if !requested && !(sync && intent.Bot) {
		return "", nil
	}
	if r.Location.WorkspaceKind != "folder" {
		return "", ErrNativeStale
	}
	at, err := readBotOwner(ctx, run, agent, id)
	if err != nil || requested && (!at.unnamedBot || expected != at.BotOwner) {
		return "", ErrNativeStale
	}
	return at.BotOwner, nil
}

func readBotOwner(ctx context.Context, run runCLI, agent, id string) (place, error) {
	probe := context.WithValue(ctx, botObservationKey{}, id)
	at, err := mappedPlace(probe, run, agent, id)
	if err != nil || !at.Bot || !sessionID.MatchString(at.BotOwner) || at.Kind != "chat" {
		return place{}, ErrNativeStale
	}
	return at, nil
}
