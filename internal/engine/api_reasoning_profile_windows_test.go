package engine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLiveReasoningAccountSwitchAndRetraction(t *testing.T) {
	const id = "Tenant/Group/PrIvAtE"
	alice, bob := "fixture-alice", "fixture-bob"
	var retract atomic.Bool
	bodies := make(chan map[string]any, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			levels := `["none","high"]`
			if r.Header.Get("Authorization") == "Bearer "+bob {
				levels = `["xhigh"]`
				if retract.Load() {
					levels = `{"unusable":true}`
				}
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"` + id + `","supported_reasoning_levels":` + levels + `}]}`))
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies <- body
		_, _ = w.Write([]byte(chatTestSuccess))
	}))
	defer server.Close()
	dir := t.TempDir()
	e := liveReasoningEngine(t, dir)
	listAlice := modelsRequest{APIProtocol: protocolChat, APIBaseURL: server.URL, APIKey: &alice}
	listBob := modelsRequest{APIProtocol: protocolChat, APIBaseURL: server.URL, APIKey: &bob}
	if got := call[modelCatalog](t, e, "providers.models", listAlice).Items[0].Reasoning; got == nil || !slices.Equal(got.Efforts, []string{"none", "high"}) {
		t.Fatalf("Alice: %+v", got)
	}
	call[modelCatalog](t, e, "providers.models", listBob)
	aliceDraft := reasoningRequest{endpointRequest: endpointRequest{protocolChat, server.URL, id}, APIKey: &alice}
	if got := call[reasoningResponse](t, e, "providers.reasoning", aliceDraft).Reasoning; !slices.Equal(got.Efforts, []string{"none", "high"}) {
		t.Fatalf("Bob's list replaced Alice's draft facts: %+v", got)
	}
	call[Settings](t, e, "settings.save", map[string]string{
		"provider": "api", "apiProtocol": protocolChat, "apiBaseUrl": server.URL, "apiKey": alice, "apiModel": id, "apiEffort": "none",
	})
	call[testResult](t, e, "providers.test", providerTest{Provider: "api"})
	requireWireReasoning(t, nextReasoningBody(t, bodies), "none", "reasoning_effort")

	request := func(protocol, base, model string, key *string) reasoningRequest {
		return reasoningRequest{endpointRequest: endpointRequest{protocol, base, model}, APIKey: key}
	}
	for _, query := range []reasoningRequest{
		request(protocolResponses, server.URL, id, nil),
		request(protocolChat, server.URL+"/different", id, nil),
		request(protocolChat, server.URL, strings.ToLower(id), nil),
	} {
		if got := call[reasoningResponse](t, e, "providers.reasoning", query).Reasoning; len(got.Efforts) != 0 {
			t.Fatalf("crossed scope: %+v", got)
		}
	}
	if got := call[reasoningResponse](t, e, "providers.reasoning", request(protocolChat, server.URL, id, nil)).Reasoning; !slices.Equal(got.Efforts, []string{"none", "high"}) {
		t.Fatalf("Bob's list leaked into the saved account: %+v", got)
	}
	call[modelCatalog](t, e, "providers.models", listBob)
	if got := call[reasoningResponse](t, e, "providers.reasoning", request(protocolChat, server.URL, id, &bob)).Reasoning; !slices.Equal(got.Efforts, []string{"xhigh"}) {
		t.Fatalf("Bob draft: %+v", got)
	}
	call[Settings](t, e, "settings.save", map[string]string{"apiKey": bob, "apiEffort": "xhigh"})
	retract.Store(true)
	call[modelCatalog](t, e, "providers.models", listBob)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = liveReasoningEngine(t, dir)
	if got := call[reasoningResponse](t, e, "providers.reasoning", request(protocolChat, server.URL, id, nil)).Reasoning; len(got.Efforts) != 0 {
		t.Fatalf("retracted metadata survived restart: %+v", got)
	}
	call[testResult](t, e, "providers.test", providerTest{Provider: "api"})
	body := nextReasoningBody(t, bodies)
	if body["model"] != id || body["reasoning_effort"] != nil {
		t.Fatalf("a revoked effort was sent: %+v", body)
	}
}
