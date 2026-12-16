package engine

import (
	"encoding/json"
	"testing"
)

func TestOrcaIngressRejectsUnverifiedWriterEvenWithHookSurface(t *testing.T) {
	for _, tc := range []struct {
		name, surface, scope string
		bot                  bool
		blocked              bool
	}{
		{name: "unknown", blocked: true},
		{name: "chat", surface: "chat", blocked: true},
		{name: "wrong scope", surface: "terminal", scope: "other", blocked: true},
		{name: "terminal", surface: "terminal"},
		{name: "bot", surface: "chat", bot: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engineAt(t, t.TempDir(), nil)
			base := "original"
			p := submission{Agent: "codex", SessionID: "native", Revision: "turn", Turns: []turn{},
				OrcaID: "orca", OrcaNativeHandle: "native", OrcaTitle: &base, Surface: "terminal"}
			raw, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			ctx := WithOrcaIngressBinding(t.Context(), OrcaIngressEvidence{
				Agent: p.Agent, SessionID: p.SessionID, Revision: p.Revision, Scope: tc.scope, OrcaID: p.OrcaID,
				NativeHandle: p.OrcaNativeHandle, Surface: tc.surface, Bot: tc.bot, TargetIdentity: "verified-target",
			})
			got, err := e.Handle(ctx, "event.submit", raw)
			if err != nil {
				t.Fatal(err)
			}
			if blocked := got.(accepted).Status == InboxSkippedProtected; blocked != tc.blocked {
				t.Fatalf("protected=%v want %v", blocked, tc.blocked)
			}
			if tc.blocked {
				var code string
				err := e.db.QueryRow("SELECT error_code FROM event_inbox").Scan(&code)
				if err != nil || code != orcaWriterUnverified {
					t.Fatalf("expected visible protection: %q %v", code, err)
				}
			}
		})
	}
}
