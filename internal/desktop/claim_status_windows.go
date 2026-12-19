package desktop

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func (s *Service) pendingClaim(ctx context.Context, agent string, fields map[string]json.RawMessage) (any, error) {
	session, revision := fieldString(fields, "sessionId"), fieldString(fields, "revision")
	scope := fieldString(fields, "sourceScope")
	if s.backend.InboxPending == nil {
		if s.ingress.sessionPending(agent, session, revision, scope) {
			return map[string]any{"candidate": nil, "status": "pending"}, nil
		}
		return nil, nil
	}
	pending, err := s.backend.InboxPending(engine.WithInboxScope(ctx, scope), agent, session, revision)
	if err != nil {
		return nil, err
	}
	if pending {
		return map[string]any{"candidate": nil, "status": "pending"}, nil
	}
	if !engine.RequiresOrcaWriterProof(agent) || revision == "" || scope == "" || !s.backend.orcaEnabled(ctx, agent) {
		return nil, nil
	}
	params, err := canonicalParams(fields, "agent", "sessionId", "revision", "sourceScope")
	if err != nil {
		return nil, err
	}
	result, err := s.backend.Engine(ctx, "title.orcaStatus", params)
	if err != nil {
		return nil, err
	}
	status, _ := result.(string)
	if status == "" {
		return nil, nil
	}
	reply := map[string]any{"candidate": nil, "status": status}
	if status == "needs_review" {
		reply["reason"] = "conditional_write_unavailable"
	}
	return reply, nil
}

type claimProofs struct {
	active  atomic.Int32
	workers sync.WaitGroup
}

func (s *Service) claimNeedsOrcaProof(ctx context.Context, agent string, fields map[string]json.RawMessage) bool {
	backend := s.backend
	if !engine.RequiresOrcaWriterProof(agent) || !backend.orcaEnabled(ctx, agent) {
		return false
	}
	session, scope := fieldString(fields, "sessionId"), fieldString(fields, "sourceScope")
	if backend.ResolveTitleOrigin == nil || session == "" || scope == "" {
		return true
	}
	// 冷启动审计可由其他请求复用。给管道留出返回保护结果的时间，
	// 避免调用方先断线；收件箱仍按原计划复核同一轮。
	budget := 4 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)-150*time.Millisecond)
		if budget <= 0 {
			return true
		}
	}
	resolve, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// 槽位归当前服务所有，直到只读探测真正结束才释放。迟到结果不能进入领取或写入。
	if s.proofs.active.Add(1) > 4 {
		s.proofs.active.Add(-1)
		return true
	}
	result := make(chan bool, 1)
	s.proofs.workers.Go(func() {
		defer s.proofs.active.Add(-1)
		binding, verified := backend.ResolveTitleOrigin(resolve, agent, session, session, "")
		result <- resolve.Err() == nil && verified && binding.TargetIdentity != "" &&
			!binding.UnnamedBot() && (binding.Kind == "bot" || binding.Surface == "terminal") &&
			backend.bindingMatchesScope(resolve, agent, session, binding, scope)
	})
	select {
	case ok := <-result:
		return !ok || resolve.Err() != nil
	case <-resolve.Done():
		return true
	}
}
