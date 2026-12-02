package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

// rebindSync 为仍匹配当前会话的未绑定记录重新解析 Orca 绑定，再经引擎安全校验入队。
func (s *Service) rebindSync(ctx context.Context, body json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &p); err != nil || p.ID == "" || len(p.ID) > 128 {
		return nil, errors.New("记录 ID 无效")
	}
	if s.backend.UnboundRetryTarget == nil || s.backend.RetryUnbound == nil || s.backend.RetryBinding == nil {
		return nil, errors.New("Orca 补绑定不可用")
	}
	target, err := s.backend.UnboundRetryTarget(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if !s.backend.orcaEnabled(ctx, target.Agent) {
		return nil, errors.New("Orca 绑定不可用，记录未修改")
	}
	handle := target.NativeHandle
	if handle == "" && target.Agent != "pi" {
		handle = target.SessionID
	}
	bindingCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	binding, ok := s.backend.RetryBinding(bindingCtx, target.Agent, target.SessionID, handle, target.OrcaID)
	if !ok || !s.backend.orcaEnabled(ctx, target.Agent) {
		return nil, errors.New("未能重新解析 Orca 会话绑定，请确认会话仍在运行后重试")
	}
	status, err := s.backend.RetryUnbound(ctx, engine.ConfirmedBinding{
		ID: target.ID, Agent: target.Agent, SessionID: target.SessionID, Revision: target.Revision,
		NativeTitle: target.Title, SessionRevision: target.SessionRevision, ProtectionEpoch: target.ProtectionEpoch,
		OrcaID: binding.ID, OrcaTitle: binding.Title, Origin: binding.Origin, NativeHandle: binding.Handle, Kind: binding.Kind,
	})
	if err != nil {
		return nil, err
	}
	switch status {
	case "pending", "unchanged":
		return map[string]bool{"accepted": true}, nil
	case "protected":
		return nil, errors.New("Orca 标题受保护，未覆盖")
	default:
		return nil, errors.New("记录状态已更新，请刷新后查看")
	}
}
