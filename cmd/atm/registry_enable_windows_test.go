package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/desktop"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
	"github.com/yyxxd/agent-title-manager/internal/pluginmgr"
)

func TestFirstEnablePrecedesDeferredRegistryScan(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(dir, "isolated"))
	core, err := engine.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	ctx := t.Context()
	plugins := pluginmgr.New(dir, filepath.Join(dir, "bundled"))
	orca := &orcasync.Integration{ObserverProfile: dir}
	src := orcasync.RegistrySource("codex", "orca")
	sources := []desktop.RegistrySource{{Identity: src, Enabled: func(ctx context.Context) (bool, error) {
		return plugins.IntegrationEnabled(ctx, pluginmgr.OrcaIntegration)
	}}}
	handler := registryPluginHandler(core, plugins, orca, sources)
	before := time.Now().UnixMilli()
	if _, err := handler(ctx, "plugins.enable", json.RawMessage(`{"id":"orca"}`)); err != nil {
		t.Fatal(err)
	}
	enabled := time.Now().UnixMilli()
	// 模拟首轮先于第一次扫描结束。启用前的会话不能通过现场登记。
	row := engine.SessionSighting{SessionID: "new", NativeID: "native", NativeScope: engine.DigestTitle("account"), Revision: "turn", State: "ready", Verified: true, ObservedAt: enabled + 3}
	if err := core.RegisterVerifiedChat(ctx, src, row, before); !errors.Is(err, engine.ErrRegistrationStale) {
		t.Fatal("old completion admitted", err)
	}
	if err := core.RegisterVerifiedChat(ctx, src, row, enabled+1); err != nil {
		t.Fatal("missed new chat before first scan", err)
	}
	first, err := core.SessionSourceCheckpoint(ctx, src)
	if err != nil || first.StartedAt < before || first.StartedAt > enabled {
		t.Fatalf("wrong first cutover: %v %v", first, err)
	}
	if _, err := handler(ctx, "plugins.enable", json.RawMessage(`{"id":"orca"}`)); err != nil {
		t.Fatal(err)
	}
	later, err := core.SessionSourceCheckpoint(ctx, src)
	if err != nil || later.StartedAt != first.StartedAt {
		t.Fatal("first cutover moved", err)
	}
}
