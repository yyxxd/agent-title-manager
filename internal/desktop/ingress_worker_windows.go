package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func sha256Session(session string) [32]byte { return sha256.Sum256([]byte(session)) }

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

func (event pendingEvent) params(bound bool) (json.RawMessage, error) {
	fields := []string{"agent", "sessionId", "revision", "currentTitle", "titleOrigin", "nativeTitleOnly", "originalGoal", "confirmationOnly", "substantiveActivity", "project", "turns", "protectionEpoch", "observation", "sourceScope", "turnCount", "turnId", "surface"}
	params := make(map[string]json.RawMessage, len(fields)+6)
	if bound {
		fields = append(fields, "orcaSessionId", "orcaTitle", "orcaTitleOrigin", "orcaNativeHandle", "sessionKind")
	}
	for _, field := range fields {
		if value, ok := event.fields[field]; ok {
			params[field] = value
		}
	}
	if event.key.inbox != "" {
		params["ingressKey"], _ = json.Marshal(event.key.inbox)
	}
	if bound && event.key.nativeOnly {
		identity, err := json.Marshal([]string{event.key.revision, fieldString(event.fields, "orcaSessionId"), fieldString(event.fields, "orcaTitle")})
		if err != nil {
			return nil, err
		}
		params["revision"], _ = json.Marshal(fmt.Sprintf("%x", sha256.Sum256(identity)))
	}
	return json.Marshal(params)
}

func fieldString(fields map[string]json.RawMessage, key string) string {
	var value string
	if json.Unmarshal(fields[key], &value) != nil || strings.TrimSpace(value) == "" {
		return ""
	}
	return value
}

func canonicalParams(fields map[string]json.RawMessage, allow ...string) (json.RawMessage, error) {
	result := make(map[string]json.RawMessage, len(allow))
	for _, field := range allow {
		if value, ok := fields[field]; ok {
			result[field] = value
		}
	}
	return json.Marshal(result)
}

func (ingress *eventIngress) pump(ctx context.Context, backend Backend) {
	defer close(ingress.pumpDone)
	if backend.OnChange != nil {
		remove := backend.OnChange(func(event engine.ChangeEvent) {
			if event.Reason == "records.evidence" {
				ingress.wakePump()
			}
		})
		defer remove()
	}
	for ctx.Err() == nil {
		wait := 30 * time.Second
		if len(ingress.queue) == cap(ingress.queue) {
			wait = time.Second
		} else if err := ingress.replayDue(engine.WithInboxSchedule(ctx, &wait), backend); err != nil {
			wait = time.Second
			if ctx.Err() == nil {
				log.Printf("inbox pump failed: %T", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		case <-ingress.pumpWake:
		}
	}
}

func (ingress *eventIngress) wakePump() {
	select {
	case ingress.pumpWake <- struct{}{}:
	default:
	}
}

func (ingress *eventIngress) replayDue(ctx context.Context, backend Backend) error {
	limit := 16
	if ingress.queue != nil {
		limit = min(limit, cap(ingress.queue)-len(ingress.queue))
	}
	entries, err := backend.InboxClaimDue(ctx, limit)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(entry.PayloadJSON, &fields); err != nil {
			_ = backend.InboxUpdate(ctx, entry.IdempotencyKey, engine.InboxTerminalFailed, "invalid_payload", false)
			continue
		}
		event := pendingEvent{key: eventKey{agent: entry.Agent, session: entry.SessionID, revision: fieldString(fields, "revision"), nativeOnly: string(fields["nativeTitleOnly"]) == "true", inbox: entry.IdempotencyKey}, fields: fields}
		event.probe = event.needsBinding() && backend.orcaEnabled(ctx, entry.Agent)
		if _, _, err := ingress.add(event); err != nil {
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
		session := event.key.owner()
		key := event.key.inbox
		if key == "" {
			key = engine.SubmissionInboxKey(event.key.agent, event.key.session, event.key.revision, event.key.nativeOnly, event.fields)
		}
		if err := event.forward(ctx, backend, ingress.late); err != nil {
			log.Printf("ingress forward failed: session_hash=%x error_type=%T", sha256Session(event.key.session), err)
			if backend.InboxRetry != nil {
				if _, retryErr := backend.InboxRetry(ctx, key, "external_forward_failed", fieldString(event.fields, "currentTitle"), fieldString(event.fields, "titleOrigin"), event.key.revision); retryErr != nil {
					log.Printf("ingress retry update failed: session_hash=%x error_type=%T", sha256Session(event.key.session), retryErr)
				}
			}
		} else if backend.InboxUpdate != nil {
			if updateErr := backend.InboxUpdate(ctx, key, engine.InboxApplied, "", false); updateErr != nil {
				log.Printf("inbox applied update failed: session_hash=%x error_type=%T", sha256Session(event.key.session), updateErr)
			}
		}
		ingress.mutex.Lock()
		delete(ingress.pending, event.key)
		if ingress.sessionTails[session] == event.complete {
			delete(ingress.sessionTails, session)
		}
		close(event.complete)
		ingress.mutex.Unlock()
		// Retry and evidence deadlines become visible only after the commit.
		if backend.InboxClaimDue != nil {
			ingress.wakePump()
		}
	}
}

func (event pendingEvent) forward(ctx context.Context, backend Backend, late *lateBindings) error {
	agent := event.key.agent
	var bound bool
	evidence := engine.OrcaIngressEvidence{Agent: agent, SessionID: event.key.session, Revision: event.key.revision, Scope: event.sourceScope()}
	if event.probe && backend.orcaEnabled(ctx, agent) && backend.ResolveTitleOrigin != nil {
		timeout := 4 * time.Second
		resolve := backend.ResolveTitleOrigin
		// 已核验的聊天恢复还需重读宿主、原生端和工作区。与 ACP 现场核验使用相同预算。
		if fieldString(event.fields, "recoveryToken") != "" && event.hint() != "" && agent == "codex" {
			timeout = 15 * time.Second
		}
		if event.key.nativeOnly && backend.RetryBinding != nil {
			timeout, resolve = 8*time.Second, backend.RetryBinding
		}
		bindingCtx, cancel := context.WithTimeout(ctx, timeout)
		binding, approved := resolve(bindingCtx, agent, event.key.session, event.handle(), event.hint())
		bound = approved && backend.bindingMatchesScope(bindingCtx, agent, event.key.session, binding, event.sourceScope())
		cancel()
		bound = bound && backend.orcaEnabled(ctx, agent)
		if bound {
			evidence = event.setBinding(binding)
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
	needsBinding := fieldString(event.fields, "recoveryToken") != "" && event.hint() != ""
	if !bound && !needsBinding && event.key.inbox != "" && backend.RegistryNeedsBinding != nil {
		var err error
		needsBinding, err = backend.RegistryNeedsBinding(ctx, event.key.inbox)
		if err != nil {
			return err
		}
	}
	if !bound && needsBinding {
		return errors.New("恢复任务的 Orca 归属尚未核验")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	enabled, err := backend.Enabled(ctx, agent)
	if err != nil || !enabled {
		if err == nil && fieldString(event.fields, "recoveryToken") != "" {
			return errors.New("恢复任务的 Agent 当前不可用")
		}
		return err
	}
	params, err := event.params(bound)
	if err != nil {
		return err
	}
	if event.probe && engine.RequiresOrcaWriterProof(agent) {
		ctx = engine.WithOrcaIngressBinding(ctx, evidence)
	}
	result, err := backend.Engine(ctx, "event.submit", params)
	if err == nil && !event.key.nativeOnly && engine.EventWasAccepted(result) {
		late.remember(event, event.probe && !bound && backend.orcaEnabled(ctx, agent))
	}
	return err
}
