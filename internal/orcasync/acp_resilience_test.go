package orcasync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
)

func TestACPResolveKeepsSevenSecondProbeBudget(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", home)
	account := filepath.Join(home, "gemini")
	root := filepath.Join(account, "antigravity-cli")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	db := makeACPDatabase(t, home)
	putACPFixture(t, db, root, account, acpChat, nativeFixture, "", time.Now())
	var remaining time.Duration
	title := "原生标题"
	i := Integration{Enabled: alwaysEnabled, origin: func(context.Context, string, string, string) string { return titleAuto }}
	i.run = func(ctx context.Context, args ...string) ([]byte, error) {
		if len(args) < 3 || args[0] != "agent" || args[1] != "show" {
			return nil, errors.New("unexpected CLI command")
		}
		if args[2] == nativeFixture {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Error("ACP 探测未设置截止时间")
			} else {
				remaining = time.Until(deadline)
			}
			return providerMapping(acpChat)
		}
		if args[2] != idPrefix+acpChat {
			return nil, errors.New("unverified chat lookup")
		}
		return replyPlace(place{ID: acpChat, Agent: "antigravity", Kind: "chat", HostID: "local", Title: &title})
	}
	fields := map[string]json.RawMessage{
		"agent":     json.RawMessage(`"antigravity"`),
		"sessionId": json.RawMessage(`"` + nativeFixture + `"`),
		"revision":  json.RawMessage(`"observed-turn"`),
	}
	handled := false
	result, err := i.handleACP(t.Context(), acpChat, "event.submit", fields,
		func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
			handled = true
			proof, ok := engine.OrcaIngressBinding(ctx)
			if !ok || proof.Agent != "antigravity" || proof.SessionID != nativeFixture || proof.OrcaID != acpChat ||
				proof.Revision != "observed-turn" || proof.Writer != "" {
				t.Fatalf("ACP submission did not carry its unprivileged binding: %+v", proof)
			}
			return map[string]bool{"accepted": true}, nil
		})
	if err != nil || !handled {
		t.Fatalf("合法 ACP 事件应解析到绑定: %v, handled=%v", err, handled)
	}
	accepted, ok := result.(map[string]bool)
	if !ok || !accepted["accepted"] {
		t.Fatalf("unexpected result: %v", result)
	}
	if remaining < 7*time.Second-50*time.Millisecond || remaining > acpBindingTimeout {
		t.Fatalf("ACP 解析预算不足: %v", remaining)
	}
}

func TestACPResolveFailureLogsFixedReason(t *testing.T) {
	const sensitive = "私密标题/路径 sk-secret-value"
	for _, tc := range []struct {
		name, code string
		cancel     bool
	}{
		{"timeout", "orca_binding_timeout", true},
		{"unavailable", "orca_binding_unavailable", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			i := Integration{Enabled: alwaysEnabled}
			i.run = func(context.Context, ...string) ([]byte, error) {
				if tc.cancel {
					cancel()
				}
				return nil, errors.New("CLI 失败 " + sensitive)
			}
			var output bytes.Buffer
			previous := log.Writer()
			log.SetOutput(&output)
			t.Cleanup(func() { log.SetOutput(previous) })
			fields := map[string]json.RawMessage{
				"agent":     json.RawMessage(`"antigravity"`),
				"sessionId": json.RawMessage(`"` + nativeFixture + `"`),
			}
			result, err := i.handleACP(parent, acpChat, "event.submit", fields,
				func(context.Context, string, json.RawMessage) (any, error) {
					t.Error("绑定失败时不得交给引擎")
					return nil, nil
				})
			if err != nil {
				t.Fatal(err)
			}
			accepted, ok := result.(map[string]bool)
			if !ok || accepted["accepted"] {
				t.Fatalf("unexpected result: %v", result)
			}
			line := output.String()
			if !strings.Contains(line, tc.code) {
				t.Fatalf("缺少固定原因码 %s: %q", tc.code, line)
			}
			for _, secret := range []string{sensitive, nativeFixture, acpChat, "sk-secret-value"} {
				if strings.Contains(line, secret) {
					t.Fatalf("日志包含敏感信息 %q: %q", secret, line)
				}
			}
		})
	}
}
