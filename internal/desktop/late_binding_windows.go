package desktop

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
)

type eventBindingKey struct{ agent, session, revision, scope string }

type unresolved struct {
	handle, hint string
	until        time.Time
}

type lateBinding struct {
	eventBindingKey
	unresolved
	id, title, sessionRevision string
	due                        time.Time
}

type lateBindings struct {
	mu     sync.Mutex
	items  map[eventBindingKey]unresolved
	jobs   map[eventBindingKey]lateBinding
	wake   chan struct{}
	cancel context.CancelFunc
	done   chan struct{}
}

func startLateBindings(parent context.Context, backend Backend) *lateBindings {
	ctx, cancel := context.WithCancel(parent)
	l := &lateBindings{items: make(map[eventBindingKey]unresolved), jobs: make(map[eventBindingKey]lateBinding),
		wake: make(chan struct{}, 1), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(l.done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-l.wake:
			case <-tick.C:
			}
			if job, ok := l.take(time.Now()); ok {
				completed := l.retry(ctx, backend, job)
				l.mu.Lock()
				if l.jobs[job.eventBindingKey] == job {
					if completed {
						delete(l.jobs, job.eventBindingKey)
						delete(l.items, job.eventBindingKey)
					} else {
						job.due = time.Now().Add(3 * time.Second)
						l.jobs[job.eventBindingKey] = job
					}
				}
				l.mu.Unlock()
			}
		}
	}()
	return l
}

func (l *lateBindings) stop() { l.cancel(); <-l.done }

func (l *lateBindings) remember(event pendingEvent, pending bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := eventBindingKey{event.key.agent, event.key.session, event.key.revision, event.sourceScope()}
	if !pending {
		delete(l.items, key)
		delete(l.jobs, key)
		return
	}
	now := time.Now()
	if item, exists := l.items[key]; exists {
		if item.until.After(now) {
			return
		}
		delete(l.items, key)
		delete(l.jobs, key)
	}
	if len(l.items) >= 256 {
		oldest := key
		for k, item := range l.items {
			if !item.until.After(now) {
				delete(l.items, k)
				delete(l.jobs, k)
			} else if first, ok := l.items[oldest]; !ok || first.until.After(item.until) {
				oldest = k
			}
		}
		if len(l.items) >= 256 {
			delete(l.items, oldest)
			delete(l.jobs, oldest)
		}
	}
	l.items[key] = unresolved{event.handle(), event.hint(), now.Add(10 * time.Minute)}
}

func (l *lateBindings) enqueue(agent, session, revision, sessionRevision, id, title, scope string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := eventBindingKey{agent, session, revision, scope}
	item, ok := l.items[key]
	if !ok || !item.until.After(time.Now()) {
		return
	}
	if previous, exists := l.jobs[key]; exists && previous.id == id {
		return
	}
	l.jobs[key] = lateBinding{key, item, id, title, sessionRevision, time.Now()}
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *lateBindings) take(now time.Time) (lateBinding, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var next lateBinding
	for key, job := range l.jobs {
		if !job.until.After(now) {
			delete(l.jobs, key)
			delete(l.items, key)
		} else if !job.due.After(now) && (next.due.IsZero() || job.due.Before(next.due)) {
			next = job
		}
	}
	return next, !next.due.IsZero()
}

func (l *lateBindings) retry(ctx context.Context, backend Backend, job lateBinding) bool {
	if backend.RetryBinding == nil || backend.AttachBinding == nil || !backend.orcaEnabled(ctx, job.agent) {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	binding, ok := backend.RetryBinding(ctx, job.agent, job.session, job.handle, job.hint)
	if !ok || !orcasync.BindingMatchesScope(ctx, job.agent, job.session, binding, job.scope) || !backend.orcaEnabled(ctx, job.agent) {
		return false
	}
	if err := backend.AttachBinding(ctx, engine.ConfirmedBinding{
		ID: job.id, Agent: job.agent, SessionID: job.session, Revision: job.revision, NativeTitle: job.title,
		SessionRevision: job.sessionRevision,
		OrcaID:          binding.ID, OrcaTitle: binding.Title, Origin: binding.Origin, NativeHandle: binding.Handle,
		Kind: binding.Kind, SourceScope: job.scope,
	}); err != nil {
		log.Print("Orca 补绑写入失败")
		return false
	}
	return true
}
