package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func sha256Session(session string) [32]byte { return sha256.Sum256([]byte(session)) }

func (ingress *eventIngress) pump(ctx context.Context, backend Backend) {
	defer close(ingress.pumpDone)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ingress.replayDue(ctx, backend); err != nil {
			log.Printf("inbox pump failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (ingress *eventIngress) replayDue(ctx context.Context, backend Backend) error {
	entries, err := backend.InboxClaimDue(ctx, 16)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(entry.PayloadJSON, &fields); err != nil {
			_ = backend.InboxUpdate(ctx, entry.IdempotencyKey, engine.InboxTerminalFailed, "invalid_payload", false)
			continue
		}
		event := pendingEvent{key: eventKey{agent: entry.Agent, session: entry.SessionID, revision: fieldString(fields, "revision"), nativeOnly: string(fields["nativeTitleOnly"]) == "true"}, fields: fields}
		event.probe = event.needsBinding() && backend.orcaEnabled(ctx, entry.Agent)
		ingress.mutex.Lock()
		if _, exists := ingress.pending[event.key]; exists {
			ingress.mutex.Unlock()
			continue
		}
		select {
		case ingress.queue <- event:
			ingress.pending[event.key] = struct{}{}
			ingress.mutex.Unlock()
		default:
			ingress.mutex.Unlock()
			if backend.InboxUpdate != nil {
				_ = backend.InboxUpdate(ctx, entry.IdempotencyKey, engine.InboxQueued, "", false)
			}
		}
	}
	return nil
}

func (ingress *eventIngress) run(ctx context.Context, backend Backend) {
	defer ingress.workers.Done()
	for event := range ingress.queue {
		if event.ready != nil {
			<-event.ready
		}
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
		} else if backend.InboxUpdate != nil {
			key := engine.InboxKey(event.key.agent, event.key.session, event.key.revision, event.key.nativeOnly)
			if updateErr := backend.InboxUpdate(ctx, key, engine.InboxApplied, "", false); updateErr != nil {
				log.Printf("inbox applied update failed: agent=%s session_hash=%x err=%v", event.key.agent, sha256Session(event.key.session), updateErr)
			}
		}
		lock.Unlock()
		if event.complete != nil {
			close(event.complete)
		}
		ingress.mutex.Lock()
		delete(ingress.pending, event.key)
		ingress.mutex.Unlock()
	}
}
