package desktop

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func (s *Service) unlockRecord(ctx context.Context, params json.RawMessage) (any, error) {
	value, err := s.backend.Engine(ctx, "records.protectionTarget", params)
	if err != nil {
		return nil, err
	}
	target, ok := value.(engine.ProtectionTarget)
	if !ok {
		return nil, errors.New("无法确认会话及原生标题")
	}
	var native string
	var orcaTitle *string
	switch {
	case s.backend.ReadScopedProtectionTitles != nil:
		native, orcaTitle, err = s.backend.ReadScopedProtectionTitles(ctx, target.Agent, target.SessionID, target.NativeHandle, target.OrcaID, target.SourceScope)
	case target.SourceScope == "" && s.backend.ReadProtectionTitles != nil:
		native, orcaTitle, err = s.backend.ReadProtectionTitles(ctx, target.Agent, target.SessionID, target.NativeHandle, target.OrcaID)
	default:
		return nil, errors.New("无法核对原生会话账号")
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	request, err := json.Marshal(struct {
		engine.ProtectionTarget
		NativeTitle string
		OrcaTitle   *string
	}{target, native, orcaTitle})
	if err != nil {
		return nil, err
	}
	return s.backend.Engine(ctx, "records.releaseProtection", request)
}
