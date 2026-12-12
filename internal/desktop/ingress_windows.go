package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
	"sync"
	"time"
)

type eventKey struct {
	agent, session, revision string
	nativeOnly               bool
	inbox                    string
}
type pendingEvent struct {
	key             eventKey
	fields          map[string]json.RawMessage
	probe           bool
	ready, complete chan struct{}
}
type eventIngress struct {
	done         chan struct{}
	queue        chan pendingEvent
	mutex        sync.Mutex
	pending      map[eventKey]struct{}
	sessionTails map[string]chan struct{}
	late         *lateBindings
	workers      sync.WaitGroup
	pumpCancel   context.CancelFunc
	pumpDone     chan struct{}
	pumpWake     chan struct{}
}

func startIngress(parent context.Context, backend Backend) *eventIngress {
	pumpCtx, pumpCancel := context.WithCancel(parent)
	ingress := &eventIngress{
		done: make(chan struct{}), queue: make(chan pendingEvent, 24),
		pending: make(map[eventKey]struct{}), sessionTails: make(map[string]chan struct{}), late: startLateBindings(parent, backend),
		pumpCancel: pumpCancel, pumpDone: make(chan struct{}), pumpWake: make(chan struct{}, 1),
	}
	workerCount := 1
	if backend.InboxEnqueue != nil {
		workerCount = 4
	}
	for i := 0; i < workerCount; i++ {
		ingress.workers.Add(1)
		go ingress.run(context.WithoutCancel(parent), backend)
	}
	go func() { ingress.workers.Wait(); close(ingress.done) }()
	if backend.InboxClaimDue != nil {
		go ingress.pump(pumpCtx, backend)
	} else {
		close(ingress.pumpDone)
	}
	return ingress
}
func (ingress *eventIngress) stop() {
	ingress.pumpCancel()
	<-ingress.pumpDone
	close(ingress.queue)
	<-ingress.done
	ingress.late.stop()
}
func (s *Service) pluginEvent(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if method == "hook.observed" {
		if s.backend.ObserveCodexHook == nil {
			return nil, errors.New("Codex Hook 状态不可用")
		}
		return s.backend.ObserveCodexHook(ctx, params)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return nil, errors.New("事件 JSON 无效")
	}
	agent := fieldString(fields, "agent")
	if !s.pluginEnabled(ctx, agent) {
		return nil, errors.New("Agent 插件未启用或目前不可用")
	}
	if method == "event.eligibility" {
		canonical, err := canonicalParams(fields, "agent", "sessionId", "revision")
		if err != nil {
			return nil, err
		}
		return s.backend.Engine(ctx, method, canonical)
	}
	if method != "event.submit" {
		if method == "title.claim" {
			session := fieldString(fields, "sessionId")
			pending := false
			if s.backend.InboxPending != nil {
				var err error
				pending, err = s.backend.InboxPending(ctx, agent, session, fieldString(fields, "revision"))
				if err != nil {
					return nil, err
				}
			} else {
				pending = s.ingress.sessionPending(agent, session)
			}
			if pending {
				return map[string]any{"candidate": nil, "status": "ingress_pending"}, nil
			}
		}
		canonical, err := canonicalParams(fields, "agent", "sessionId", "currentTitle", "revision", "id", "observedTitle", "sourceScope", "writeToken", "nativeWriteProtocol")
		if err != nil {
			return nil, err
		}
		result, err := s.backend.Engine(ctx, method, canonical)
		if err == nil && method == "title.ack" && s.backend.orcaEnabled(ctx, agent) {
			if eventRevision, sessionRevision, unbound := engine.UnboundAckRevisions(result); unbound {
				s.ingress.late.enqueue(agent, fieldString(fields, "sessionId"), eventRevision, sessionRevision,
					fieldString(fields, "id"), fieldString(fields, "observedTitle"), fieldString(fields, "sourceScope"))
			}
		}
		return result, err
	}
	key := eventKey{agent: agent, session: fieldString(fields, "sessionId"), revision: fieldString(fields, "revision"), nativeOnly: string(fields["nativeTitleOnly"]) == "true"}
	if key.session == "" || key.revision == "" {
		return nil, errors.New("缺少会话 ID 或版本")
	}
	event := pendingEvent{key: key, fields: fields}
	event.probe = event.needsBinding() && s.backend.orcaEnabled(ctx, agent)
	delete(fields, "ingressKey")
	if key.nativeOnly && !event.probe {
		return map[string]bool{"accepted": true}, nil
	}
	if s.backend.InboxEnqueue != nil {
		entry, duplicate, err := s.backend.InboxEnqueue(ctx, engine.SubmissionInboxKey(key.agent, key.session, key.revision, key.nativeOnly, fields), key.agent, key.session, fields)
		if err != nil {
			return nil, err
		}
		if duplicate {
			return map[string]any{"accepted": entry.Status != engine.InboxTerminalFailed, "status": entry.Status, "duplicate": true}, nil
		}
		event.key.inbox = entry.IdempotencyKey
		if s.backend.InboxClaimDue != nil {
			select {
			case s.ingress.pumpWake <- struct{}{}:
			default:
			}
			return map[string]any{"accepted": true, "status": "ingress_pending"}, nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	queued, duplicate, err := s.ingress.add(event)
	if err != nil {
		return nil, err
	}
	if queued {
		return map[string]any{"accepted": true, "status": "ingress_pending", "duplicate": duplicate}, nil
	}
	body, err := event.params(false)
	if err != nil {
		return nil, err
	}
	return s.backend.Engine(ctx, method, body)
}
func (s *Service) pluginEnabled(ctx context.Context, id string) bool {
	if id == "" {
		return false
	}
	enabled, err := s.backend.Enabled(ctx, id)
	return err == nil && enabled
}
func (ingress *eventIngress) add(event pendingEvent) (queued, duplicate bool, err error) {
	ingress.mutex.Lock()
	defer ingress.mutex.Unlock()
	if _, found := ingress.pending[event.key]; found {
		return true, true, nil
	}
	if event.key.inbox == "" && !event.probe && !ingress.hasSession(event.key) {
		return false, false, nil
	}
	session := event.key.agent + "\x00" + event.key.session
	event.ready = ingress.sessionTails[session]
	if event.ready == nil {
		event.ready = make(chan struct{})
		close(event.ready)
	}
	event.complete = make(chan struct{})
	select {
	case ingress.queue <- event:
		ingress.sessionTails[session] = event.complete
		ingress.pending[event.key] = struct{}{}
		return true, false, nil
	default:
		return false, false, errors.New("ingress_busy: 事件核验队列已满，请重试")
	}
}
func (ingress *eventIngress) hasSession(key eventKey) bool {
	for pending := range ingress.pending {
		if key.agent == pending.agent && key.session == pending.session {
			return true
		}
	}
	return false
}
func (ingress *eventIngress) sessionPending(agent, session string) bool {
	ingress.mutex.Lock()
	defer ingress.mutex.Unlock()
	return ingress.hasSession(eventKey{agent: agent, session: session})
}
func (backend Backend) orcaEnabled(ctx context.Context, agent string) bool {
	return backend.OrcaEnabled != nil && backend.OrcaEnabled(ctx, agent)
}
func (event pendingEvent) forward(ctx context.Context, backend Backend, late *lateBindings) error {
	agent := event.key.agent
	var bound bool
	if event.probe && backend.orcaEnabled(ctx, agent) && backend.ResolveTitleOrigin != nil {
		timeout := 4 * time.Second
		resolve := backend.ResolveTitleOrigin
		if event.key.nativeOnly && backend.RetryBinding != nil {
			timeout, resolve = 8*time.Second, backend.RetryBinding
		}
		bindingCtx, cancel := context.WithTimeout(ctx, timeout)
		binding, approved := resolve(bindingCtx, agent, event.key.session, event.handle(), event.hint())
		bound = approved && backend.bindingMatchesScope(bindingCtx, agent, event.key.session, binding, event.sourceScope())
		cancel()
		bound = bound && backend.orcaEnabled(ctx, agent)
		if bound {
			event.setBinding(binding)
		}
	}
	if event.key.nativeOnly {
		if !bound || backend.NativeTitleMatches == nil || !backend.orcaEnabled(ctx, agent) {
			return nil
		}
		readCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
		match, err := backend.NativeTitleMatches(readCtx, agent, event.key.session,
			fieldString(event.fields, "orcaNativeHandle"), fieldString(event.fields, "currentTitle"))
		cancel()
		if err != nil || !match || !backend.orcaEnabled(ctx, agent) {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	enabled, err := backend.Enabled(ctx, agent)
	if err != nil || !enabled {
		return err
	}
	params, err := event.params(bound)
	if err != nil {
		return err
	}
	result, err := backend.Engine(ctx, "event.submit", params)
	if err == nil && !event.key.nativeOnly && engine.EventWasAccepted(result) {
		late.remember(event, event.probe && !bound && backend.orcaEnabled(ctx, agent))
	}
	return err
}
func (backend Backend) bindingMatchesScope(ctx context.Context, agent, session string, binding orcasync.Binding, scope string) bool {
	return scope == "" || backend.BindingMatchesScope != nil && backend.BindingMatchesScope(ctx, agent, session, binding, scope)
}
func (event pendingEvent) handle() string { return fieldString(event.fields, "nativeHandle") }
func (event pendingEvent) sourceScope() string {
	if event.key.nativeOnly {
		return fieldString(event.fields, "sourceScope")
	}
	var observation struct {
		Scope string `json:"scope"`
	}
	_ = json.Unmarshal(event.fields["observation"], &observation)
	return observation.Scope
}
func (event pendingEvent) hint() string {
	wire, ok := event.fields["hostSessionHint"]
	if !ok {
		return ""
	}
	var hint string
	if json.Unmarshal(wire, &hint) != nil || hint == "" {
		// 绑定无效时仍允许原生会话走普通命名流程。
		return "\x00"
	}
	return hint
}
func (event pendingEvent) needsBinding() bool {
	// Antigravity Desktop 不上报 locator。Pi 只有文件路径能反查。
	switch event.key.agent {
	case "codex", "claude":
		return true
	case "pi", "antigravity":
		return event.handle() != ""
	}
	return false
}
func (event pendingEvent) setBinding(binding orcasync.Binding) {
	for key, value := range map[string]string{
		"orcaSessionId": binding.ID, "orcaTitle": binding.Title,
		"orcaTitleOrigin": binding.Origin, "orcaNativeHandle": binding.Handle, "sessionKind": binding.Kind,
	} {
		event.fields[key], _ = json.Marshal(value)
	}
}
