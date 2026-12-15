package desktop

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/ipc"
)

func TestRegistryBridgeAndDesktopRecordsUseOneEngine(t *testing.T) {
	e, err := engine.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	s := Service{backend: Backend{Engine: e.Handle, Enabled: func(_ context.Context, agent string) (bool, error) {
		return agent == "claude", nil
	}}}
	scope := strings.Repeat("f", 64)
	body := `{"agent":"claude","sourceScope":"` + scope + `","sessionId":"fresh","state":"awaiting_content","entry":"bot","verified":true}`
	encoded, _ := json.Marshal(ipc.Request{V: 1, Method: "session.observe", Params: json.RawMessage(body)})
	in, err := ipc.Parse(strings.NewReader(string(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pluginEvent(t.Context(), in.Method, in.Params); err != nil {
		t.Fatal(err)
	}
	if _, err := ipc.Parse(strings.NewReader(`{"v":1,"method":"records.reconcile","params":{}}`)); err == nil {
		t.Fatal("bridge allowed a desktop-only request")
	}
	v, err := s.Call(t.Context(), "records.sessions.list", `{"agent":"claude"}`)
	out, marshalErr := json.Marshal(v)
	if err != nil || marshalErr != nil || !strings.Contains(string(out), `"entry":"native"`) ||
		!strings.Contains(string(out), `"verified":false`) || strings.Contains(string(out), scope) {
		t.Fatalf("untrusted bridge data accepted or scope exposed: %s %v %v", out, err, marshalErr)
	}
}
