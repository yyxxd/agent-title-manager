package desktop

import (
	"context"
	"crypto/sha256"
	"log"
	"sync"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func sha256Session(session string) [32]byte { return sha256.Sum256([]byte(session)) }

func (ingress *eventIngress) run(ctx context.Context, backend Backend) {
	defer ingress.workers.Done()
	for event := range ingress.queue {
		session := event.key.agent + "\x00" + event.key.session
		ingress.mutex.Lock()
		lock := ingress.sessionLocks[session]
		if lock == nil {
			lock = &sync.Mutex{}
			ingress.sessionLocks[session] = lock
		}
		ingress.mutex.Unlock()
		lock.Lock()
		if err := event.forward(ctx, backend, ingress.late); err != nil {
			log.Printf("ingress forward failed: agent=%s session_hash=%x err=%v", event.key.agent, sha256Session(event.key.session), err)
			if backend.InboxRetry != nil {
				key := engine.InboxKey(event.key.agent, event.key.session, event.key.revision, event.key.nativeOnly)
				if _, retryErr := backend.InboxRetry(ctx, key, "external_forward_failed", fieldString(event.fields, "currentTitle"), fieldString(event.fields, "titleOrigin"), event.key.revision); retryErr != nil {
					log.Printf("ingress retry update failed: agent=%s session_hash=%x err=%v", event.key.agent, sha256Session(event.key.session), retryErr)
				}
			}
		}
		lock.Unlock()
		ingress.mutex.Lock()
		delete(ingress.pending, event.key)
		ingress.mutex.Unlock()
	}
}
