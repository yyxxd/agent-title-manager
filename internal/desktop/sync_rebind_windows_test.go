package desktop

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
)

func TestServiceRebindSync(t *testing.T) {
	const id = "record-1"
	target := engine.UnboundRetryTarget{
		ID: id, Agent: "codex", SessionID: "native", Revision: "r", Title: "规范标题",
		SessionRevision: "r", ProtectionEpoch: 2,
	}
	binding := orcasync.Binding{ID: "chat", Title: "旧标题", Origin: "auto", Handle: "native"}

	t.Run("resolvesAndQueues", func(t *testing.T) {
		var attached engine.ConfirmedBinding
		s := Service{backend: testRebindBackend(target, binding, "pending", &attached)}
		result, err := s.Call(t.Context(), "sync.bind", `{"id":"record-1"}`)
		if err != nil {
			t.Fatal(err)
		}
		accepted, ok := result.(map[string]bool)
		if !ok || !accepted["accepted"] {
			t.Fatalf("unexpected result: %v", result)
		}
		if attached.ID != id || attached.OrcaID != binding.ID || attached.OrcaTitle != binding.Title ||
			attached.Origin != binding.Origin || attached.NativeTitle != target.Title ||
			attached.SessionRevision != target.SessionRevision || attached.ProtectionEpoch != target.ProtectionEpoch {
			t.Fatalf("wrong binding: %+v", attached)
		}
	})

	t.Run("resolutionFailureKeepsRecord", func(t *testing.T) {
		calls := 0
		backend := testRebindBackend(target, binding, "pending", nil)
		backend.VerifyRebind = func(context.Context, engine.UnboundRetryTarget) (engine.RebindEvidence, error) {
			calls++
			return engine.RebindEvidence{}, errors.New("unavailable")
		}
		backend.QueueRebind = func(context.Context, engine.UnboundRetryTarget, engine.RebindEvidence) (string, error) {
			t.Error("解析失败时不得写入绑定")
			return "", nil
		}
		s := Service{backend: backend}
		_, err := s.Call(t.Context(), "sync.bind", `{"id":"record-1"}`)
		if err == nil || !strings.Contains(err.Error(), "未能重新解析") {
			t.Fatalf("应给出明确提示: %v", err)
		}
		if calls != 1 {
			t.Fatalf("unexpected resolution calls: %d", calls)
		}
	})

	t.Run("protectedTitleIsNotQueued", func(t *testing.T) {
		s := Service{backend: testRebindBackend(target, binding, "protected", nil)}
		_, err := s.Call(t.Context(), "sync.bind", `{"id":"record-1"}`)
		if err == nil || !strings.Contains(err.Error(), "受保护") {
			t.Fatalf("受保护标题应被拦截: %v", err)
		}
	})

	t.Run("disabledOrca", func(t *testing.T) {
		backend := testRebindBackend(target, binding, "pending", nil)
		backend.OrcaEnabled = func(context.Context, string) bool { return false }
		s := Service{backend: backend}
		_, err := s.Call(t.Context(), "sync.bind", `{"id":"record-1"}`)
		if err == nil || !strings.Contains(err.Error(), "记录未修改") {
			t.Fatalf("未启用 Orca 应明确拒绝: %v", err)
		}
	})

	t.Run("invalidID", func(t *testing.T) {
		s := Service{backend: testRebindBackend(target, binding, "pending", nil)}
		if _, err := s.Call(t.Context(), "sync.bind", `{}`); err == nil {
			t.Fatal("空记录 ID 应被拒绝")
		}
	})
}

func testRebindBackend(target engine.UnboundRetryTarget, binding orcasync.Binding, status string, attached *engine.ConfirmedBinding) Backend {
	return Backend{
		OrcaEnabled: func(context.Context, string) bool { return true },
		UnboundRetryTarget: func(_ context.Context, id string) (engine.UnboundRetryTarget, error) {
			if id != target.ID {
				return engine.UnboundRetryTarget{}, errors.New("记录不存在")
			}
			return target, nil
		},
		VerifyRebind: func(context.Context, engine.UnboundRetryTarget) (engine.RebindEvidence, error) {
			return engine.RebindEvidence{ID: binding.ID, Title: binding.Title, Origin: binding.Origin, Handle: binding.Handle}, nil
		},
		QueueRebind: func(_ context.Context, p engine.UnboundRetryTarget, b engine.RebindEvidence) (string, error) {
			if attached != nil {
				*attached = engine.ConfirmedBinding{ID: p.ID, OrcaID: b.ID, OrcaTitle: b.Title, NativeTitle: p.Title, SessionRevision: p.SessionRevision, ProtectionEpoch: p.ProtectionEpoch, Origin: b.Origin}
			}
			return status, nil
		},
	}
}

func TestServiceRebindSyncUsesNativeHandle(t *testing.T) {
	target := engine.UnboundRetryTarget{ID: "record", Agent: "pi", SessionID: "native", Title: "规范标题", NativeHandle: "C:\\session.jsonl"}
	var gotHandle string
	backend := testRebindBackend(target, orcasync.Binding{ID: "chat", Title: "旧标题", Origin: "auto", Handle: "C:\\session.jsonl"}, "unchanged", nil)
	backend.VerifyRebind = func(_ context.Context, p engine.UnboundRetryTarget) (engine.RebindEvidence, error) {
		gotHandle = p.NativeHandle
		return engine.RebindEvidence{ID: "chat", Handle: p.NativeHandle}, nil
	}
	s := Service{backend: backend}
	if _, err := s.Call(t.Context(), "sync.bind", `{"id":"record"}`); err != nil {
		t.Fatal(err)
	}
	if gotHandle != target.NativeHandle {
		t.Fatalf("native handle lost: %q", gotHandle)
	}
}
