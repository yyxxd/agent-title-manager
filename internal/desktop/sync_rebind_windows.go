package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// rebindSync 为仍匹配当前会话的记录重新解析 Orca 绑定，再经引擎安全校验入队。
func (s *Service) rebindSync(ctx context.Context, body json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &p); err != nil || p.ID == "" || len(p.ID) > 128 {
		return nil, errors.New("记录 ID 无效")
	}
	if s.backend.UnboundRetryTarget == nil || s.backend.QueueRebind == nil || s.backend.VerifyRebind == nil {
		return nil, errors.New("Orca 补绑定不可用")
	}
	target, err := s.backend.UnboundRetryTarget(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if !s.backend.orcaEnabled(ctx, target.Agent) {
		return nil, errors.New("Orca 绑定不可用，记录未修改")
	}
	bindingCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	binding, err := s.backend.VerifyRebind(bindingCtx, target)
	if err != nil || bindingCtx.Err() != nil || !s.backend.orcaEnabled(ctx, target.Agent) {
		return nil, errors.New("未能重新解析 Orca 会话绑定，请确认目标、原生标题和账号仍匹配")
	}
	status, err := s.backend.QueueRebind(bindingCtx, target, binding)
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
