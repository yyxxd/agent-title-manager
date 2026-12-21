package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/yyxxd/agent-title-manager/internal/desktop"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
	"github.com/yyxxd/agent-title-manager/internal/pluginmgr"
)

func registryPluginHandler(core *engine.Engine, plugins *pluginmgr.Manager, orca *orcasync.Integration, sources []desktop.RegistrySource) func(context.Context, string, json.RawMessage) (any, error) {
	// 插件启用成功返回后，用户可以立即开聊。首次扫描可能要等下一轮定时器。
	return func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		result, err := plugins.Handle(ctx, method, params)
		if err != nil || method != "plugins.enable" {
			return result, err
		}
		item, ok := result.(pluginmgr.Item)
		if !ok || !item.Enabled {
			return result, nil
		}
		for _, source := range sources {
			id := source.Identity
			if id.Agent != item.ID && (item.ID != pluginmgr.OrcaIntegration || id.Entry == "native") {
				continue
			}
			enabled, err := source.Enabled(ctx)
			if err == nil && !enabled {
				continue
			}
			if err == nil && id.Entry == "orca" {
				err = orca.StartSettlement(id.Agent)
			}
			if err == nil {
				_, err = core.SessionSourceCheckpoint(ctx, id)
			}
			if err != nil {
				return nil, fmt.Errorf("插件已启用，但未能登记会话起始时间，请重新启用：%w", err)
			}
		}
		return result, nil
	}
}
