package orcasync

import (
	"context"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestOrcaChatSeparateSettledRevisions(t *testing.T) {
	for index := range 8 {
		// Cold records carry millisecond settlement times and omit a turn ID.
		hostRevision := engine.DigestTitle(strconv.FormatInt(1786250468000+int64(index)*1053, 10))
		t.Run(strconv.Itoa(index), func(t *testing.T) {
			replayPinnedChat(t, "antigravity", "ordinary-match", hostRevision)
		})
	}
	for _, peer := range []string{"native-turn-moved", "host-turn-moved"} {
		t.Run(peer, func(t *testing.T) { replayPinnedChat(t, "antigravity", peer, engine.DigestTitle("1786250468000")) })
	}
}

func assertMovedRoundUnsent(t *testing.T, ctx context.Context, finished <-chan struct{}, sends *atomic.Int32) {
	t.Helper()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("revision change was not checked")
	}
	if sends.Load() != 0 {
		t.Fatalf("changed revision received %d frames", sends.Load())
	}
}
