package desktop

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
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
	failures                   int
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

		for {
			select {
			case <-ctx.Done():
				return
			case <-l.wake:
			case <-l.nextDue():
			}
			if job, ok := l.take(time.Now()); ok {
				completed := l.retry(ctx, backend, job)
				l.mu.Lock()
				if l.jobs[job.eventBindingKey] == job {
					if completed {
						delete(l.jobs, job.eventBindingKey)
						delete(l.items, job.eventBindingKey)
					} else {
						now := time.Now()
						job.due = now.Add((3 * time.Second) << job.failures)
						// Leave one final probe inside the window, then sleep until expiry.
						if !job.due.Before(job.until) {
							job.due = job.until
							if last := job.until.Add(-3 * time.Second); now.Before(last) {
								job.due = last
							}
						}
						job.failures = min(job.failures+1, 5)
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
	l.jobs[key] = lateBinding{eventBindingKey: key, unresolved: item, id: id, title: title, sessionRevision: sessionRevision, due: time.Now()}
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *lateBindings) nextDue() <-chan time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	var due time.Time
	for _, job := range l.jobs {
		if due.IsZero() || job.due.Before(due) {
			due = job.due
		}
	}
	if due.IsZero() {
		return nil
	}
	return time.After(time.Until(due))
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
	ctx, cancel := context.WithTimeout(ctx, min(8*time.Second, time.Until(job.until)))
	defer cancel()
	binding, ok := backend.RetryBinding(ctx, job.agent, job.session, job.handle, job.hint)
	if !ok || !backend.bindingMatchesScope(ctx, job.agent, job.session, binding, job.scope) || !backend.orcaEnabled(ctx, job.agent) {
		return false
	}
	l.mu.Lock()
	current := l.jobs[job.eventBindingKey] == job
	l.mu.Unlock()
	if !current || ctx.Err() != nil || !time.Now().Before(job.until) {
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
