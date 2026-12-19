package orcasync

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func (i *Integration) handleACP(ctx context.Context, id, method string, fields map[string]json.RawMessage, handle Handler) (any, error) {
	var agent, session string
	if json.Unmarshal(fields["agent"], &agent) != nil || agent != "antigravity" ||
		json.Unmarshal(fields["sessionId"], &session) != nil || !nativeID.MatchString(session) || !i.Active(ctx, agent) {
		return nil, ErrSkipped
	}
	ctx, cancel := context.WithTimeout(ctx, acpBindingTimeout)
	defer cancel()
	switch method {
	case "event.submit":
		bound, ok := i.resolve(context.WithValue(ctx, botObservationKey{}, id), agent, session, session, id, "chat", []time.Duration{0})
		if !ok {
			if ctx.Err() != nil {
				log.Print("ACP 绑定解析失败: orca_binding_timeout")
			} else {
				log.Print("ACP 绑定解析失败: orca_binding_unavailable")
			}
			return map[string]bool{"accepted": false}, nil
		}
		var observation struct {
			Scope string `json:"scope"`
		}
		if wire := fields["observation"]; wire != nil {
			if json.Unmarshal(wire, &observation) != nil || observation.Scope == "" ||
				!i.BindingMatchesScope(ctx, agent, session, bound, observation.Scope) {
				return map[string]bool{"accepted": false}, nil
			}
		}
		if bound.Origin == titleManual {
			if i.MatchManaged == nil || observation.Scope == "" || bound.ID != id {
				return map[string]bool{"accepted": false}, nil
			}
			managed, matchErr := i.MatchManaged(ctx, agent, session, id, observation.Scope, bound.Title)
			if matchErr != nil || !managed {
				return map[string]bool{"accepted": false}, nil
			}
			// 保留宿主的真实 user 来源，交给事务核对最近一次改名回执。
		}
		for key, value := range map[string]string{"orcaSessionId": bound.ID, "orcaNativeHandle": bound.Handle, "orcaTitle": bound.Title, "orcaTitleOrigin": bound.Origin, "sessionKind": bound.Kind} {
			fields[key], _ = json.Marshal(value)
		}
		ctx = acpIngressBinding(ctx, fields["revision"], agent, session, observation.Scope, bound)
	case "event.eligibility", "title.claim", "title.ack":
		locator, err := acpLocation(ctx, id, session)
		var scope string
		if err != nil || locator.TitleRoot == "" || json.Unmarshal(fields["sourceScope"], &scope) != nil || scope == "" || scope != locator.Scope {
			return nil, ErrNativePending
		}
	default:
		return nil, errors.New("Orca Chat 观察器方法无效")
	}
	delete(fields, "ingressKey")
	params, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	result, err := handle(ctx, method, params)
	if method == "event.submit" && err == nil && i.chat != nil {
		// 暂时缺少写入凭据时结束本次探测，保留观察器下轮重验机会。
		// 真正的手改在上面的来源核查即已拒绝。
		if b, ok := engine.OrcaIngressBinding(ctx); engine.EventNeedsWriter(result) || ok && !b.Bot && b.Writer == "" {
			return map[string]bool{"accepted": false}, nil
		}
	}
	return result, err
}

func acpIngressBinding(ctx context.Context, wire json.RawMessage, agent, session, scope string, b Binding) context.Context {
	var revision string
	writer := b.ChatWriter
	if json.Unmarshal(wire, &revision) != nil || revision == "" || revision != b.NativeRevision || scope == "" {
		writer = ""
	}
	return engine.WithOrcaIngressBinding(ctx, engine.OrcaIngressEvidence{
		Agent: agent, SessionID: session, Revision: revision, HostRevision: b.HostRevision, Scope: scope, RegistryScope: b.RegistryScope, ChatProject: b.chatProject,
		OrcaID: b.ID, NativeHandle: b.Handle, Surface: b.Surface,
		TargetIdentity: b.TargetIdentity, Instance: b.RuntimeIdentity, Bot: b.Kind == "bot", UnnamedBot: b.unnamedBot, Writer: writer, NativeBaseline: b.NativeBaseline,
	})
}
