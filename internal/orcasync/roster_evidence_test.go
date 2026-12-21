package orcasync

import (
	"context"
	"testing"
)

func TestTruncatedBotRosterCannotProveUniqueness(t *testing.T) {
	for _, part := range []string{"list", "chats"} {
		run := func(_ context.Context, args ...string) ([]byte, error) {
			raw := `"bots":[{"id":"bot1","name":"Demo"}]`
			if args[1] == "chats" {
				raw = `"chats":[{"id":"abc","title":"title"}]`
			}
			if args[1] == part {
				raw += `,"truncated":true`
			}
			return []byte(`{"ok":true,"result":{` + raw + `}}`), nil
		}
		if _, ok := localBotChats(t.Context(), run, func(string) bool { return true }); ok {
			t.Errorf("%s treated as complete", part)
		}
	}
}
