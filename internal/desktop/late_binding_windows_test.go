package desktop

import (
	"testing"
	"time"
)

func TestLateBindingDoesNotShareAnAcknowledgementAcrossAccounts(t *testing.T) {
	l := lateBindings{
		items: map[eventBindingKey]unresolved{
			{"codex", "session", "revision", "account-a"}: {until: time.Now().Add(time.Minute)},
			{"codex", "session", "revision", "account-b"}: {until: time.Now().Add(time.Minute)},
		},
		jobs: make(map[eventBindingKey]lateBinding),
		wake: make(chan struct{}, 1),
	}
	l.enqueue("codex", "session", "revision", "current", "wrong", "Title", "")
	l.enqueue("codex", "session", "revision", "current", "a", "Title", "account-a")
	l.enqueue("codex", "session", "revision", "current", "a", "Title", "account-a")
	l.enqueue("codex", "session", "revision", "current", "b", "Title", "account-b")
	if len(l.jobs) != 2 || l.jobs[eventBindingKey{"codex", "session", "revision", "account-a"}].id != "a" ||
		l.jobs[eventBindingKey{"codex", "session", "revision", "account-b"}].id != "b" {
		t.Fatalf("acknowledgements replaced or crossed accounts: %+v", l.jobs)
	}
}
