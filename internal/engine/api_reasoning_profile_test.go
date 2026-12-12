package engine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestLiveReasoningKeepsProtocolAndCompleteModel(t *testing.T) {
	const id = "Tenant/Group/PrIvAtE"
	for _, fixture := range protocolFixtures {
		t.Run(fixture.protocol, func(t *testing.T) {
			e := liveReasoningEngine(t, t.TempDir())
			bodies := make(chan map[string]any, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					if fixture.protocol == protocolGemini {
						_, _ = w.Write([]byte(`{"models":[{"name":"models/` + id + `","supported_reasoning_levels":["high"]}]}`))
					} else {
						_, _ = w.Write([]byte(`{"data":[{"id":"` + id + `","supported_reasoning_levels":["high"]}]}`))
					}
					return
				}
				if want := strings.Replace(fixture.generation, "demo", id, 1); r.URL.Path != want {
					t.Errorf("path %q, want %q", r.URL.Path, want)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				bodies <- body
				_, _ = w.Write([]byte(fixture.reply))
			}))
			defer server.Close()
			list := call[modelCatalog](t, e, "providers.models", modelsRequest{
				APIProtocol: fixture.protocol, APIBaseURL: server.URL, Refresh: true,
			})
			if got := list.Items[0]; got.ID != id || got.Reasoning == nil || !slices.Equal(got.Reasoning.Efforts, []string{"high"}) {
				t.Fatalf("list: %+v", got)
			}
			call[Settings](t, e, "settings.save", map[string]string{
				"provider": "api", "apiProtocol": fixture.protocol, "apiBaseUrl": server.URL, "apiModel": id, "apiEffort": "high",
			})
			if result := call[testResult](t, e, "providers.test", providerTest{Provider: "api"}); !result.OK {
				t.Fatal(result)
			}
			body := nextReasoningBody(t, bodies)
			if fixture.protocol != protocolGemini && body["model"] != id {
				t.Fatalf("wire model mismatch: %+v", body)
			}
			switch fixture.protocol {
			case protocolChat:
				requireWireReasoning(t, body, "high", "reasoning_effort")
			case protocolResponses:
				requireWireReasoning(t, body, "high", "reasoning", "effort")
			case protocolAnthropic:
				requireWireReasoning(t, body, "high", "output_config", "effort")
			case protocolGemini:
				requireWireReasoning(t, body, "HIGH", "generationConfig", "thinkingConfig", "thinkingLevel")
			}
		})
	}
}

func requireWireReasoning(t *testing.T, body map[string]any, want string, path ...string) {
	t.Helper()
	var got any = body
	for _, field := range path {
		current, _ := got.(map[string]any)
		got = current[field]
	}
	if got != want {
		t.Fatalf("wire %v = %v, want %s: %+v", path, got, want, body)
	}
}
