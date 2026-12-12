package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestReasoningFallbackHTTP(t *testing.T) {
	for _, tc := range []struct {
		name             string
		status           int
		body, effort     string
		retry, failAgain bool
	}{
		{"400", 400, `{"error":{"code":"unsupported_parameter","param":"reasoning_effort"}}`, "high", true, false},
		{"422", 422, `{"detail":[{"loc":["body","reasoning_effort"],"type":"extra_forbidden"}]}`, "high", true, false},
		{"retry capped", 400, `{"error":{"message":"Unknown parameter: 'reasoning_effort'."}}`, "high", true, true},
		{"other 400", 400, `{"error":{"message":"Unsupported parameter: 'temperature'; reasoning_effort = high"}}`, "high", false, false},
		{"401", 401, "Unknown parameter: reasoning_effort", "high", false, false},
		{"403", 403, "Unknown parameter: reasoning_effort", "high", false, false},
		{"429", 429, "Unknown parameter: reasoning_effort", "high", false, false},
		{"500", 500, "Unknown parameter: reasoning_effort", "high", false, false},
		{"default", 400, "Unknown parameter: reasoning_effort", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hit := hits.Add(1)
				var data map[string]any
				if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
					t.Error(err)
				}
				if data["model"] != "Org/group/hy4-flash" {
					t.Errorf("request %d changed the API model ID: %+v", hit, data)
				}
				_, exists := data["reasoning_effort"]
				if exists != (hit == 1 && tc.effort != "") {
					t.Errorf("request %d: %v", hit, data)
				}
				if hit == 1 || tc.failAgain {
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
					return
				}
				_, _ = w.Write([]byte(chatTestSuccess))
			}))
			defer server.Close()
			count := 0
			s := Settings{APIProtocol: protocolChat, APIBaseURL: server.URL, APIModel: "Org/group/hy4-flash", APIEffort: tc.effort}
			cap := newReasoningLookup(nil).resolveLive(s.APIProtocol, s.APIBaseURL, s.APIModel, liveReasoning{Levels: []string{"high"}})
			result := runAPI(context.Background(), s, nil, "p", nil, func() error { count++; return nil }, cap)
			wantHits := int32(1)
			wantStatus := "failed"
			if tc.retry {
				wantHits = 2
				if !tc.failAgain {
					wantStatus = "completed"
				}
			}
			if hits.Load() != wantHits || count != 1 || result.status != wantStatus {
				t.Fatalf("calls=%d attempts=%d %+v", hits.Load(), count, result)
			}
			if tc.retry && (result.EffortSource == nil || *result.EffortSource != effortFallback || *result.ActualEffort != "") {
				t.Fatal(result.attemptEffort)
			}
		})
	}
}

const chatTestSuccess = `{"choices":[{"message":{"content":"{\"action\":\"keep\",\"title\":\"\",\"reason\":\"\"}"}}]}`

func TestReasoningFallbackTimeout(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(400)
		w.(http.Flusher).Flush()
		<-release
	}))
	defer server.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	s := Settings{APIProtocol: protocolChat, APIBaseURL: server.URL, APIModel: "gpt-5", APIEffort: "high"}
	result := runAPI(ctx, s, nil, "p", nil, func() error { return nil }, builtinReasoning.resolve(s.APIProtocol, s.APIBaseURL, s.APIModel))
	if hits.Load() != 1 || result.EffortSource == nil || *result.EffortSource != effortCatalog {
		t.Fatalf("calls=%d %+v", hits.Load(), result)
	}
}

func TestReasoningRejectionPatterns(t *testing.T) {
	for _, tc := range []struct {
		protocol, body string
		want           bool
	}{
		{protocolResponses, `{"error":{"message":"Unsupported value: 'reasoning.effort' does not support 'high'."}}`, true},
		{protocolAnthropic, `{"error":{"message":"output_config: Extra inputs are not permitted"}}`, false},
		{protocolAnthropic, `{"error":{"message":"output_config is not supported"}}`, true},
		{protocolGemini, `{"error":{"message":"Invalid JSON payload received. Unknown name "thinkingConfig" at 'generation_config': Cannot find field."}}`, true},
		{protocolChat, `{"error":{"param":"temperature","code":"invalid_value","message":"Unsupported parameter: reasoning_effort"}}`, false},
		{protocolChat, `{"detail":[{"loc":["body","reasoning_effort"],"type":"extra_forbidden"},{"loc":["body","model"],"type":"missing"}]}`, false},
		{protocolChat, `{"detail":[{"loc":[{},"reasoning_effort"],"type":"extra_forbidden"}]}`, false},
		{protocolChat, `{"choices":[{"message":"Unknown parameter: reasoning_effort"}]}`, false},
		{protocolChat, "<html>Unknown parameter: reasoning_effort</html>", false},
	} {
		if got := rejectsReasoning(tc.protocol, []byte(tc.body)); got != tc.want {
			t.Errorf("%s: %v", tc.body, got)
		}
	}
}

func TestProviderTestReportsEffortAndFallback(t *testing.T) {
	var reject atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if reject.Load() && body["reasoning_effort"] != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"unsupported_parameter","param":"reasoning_effort"}}`))
			return
		}
		_, _ = w.Write([]byte(chatTestSuccess))
	}))
	defer server.Close()

	e := engineAt(t, t.TempDir(), nil)
	protocol, base, model, effort := protocolChat, server.URL, "gpt-5", "high"
	draft := providerTest{Provider: "api", APIProtocol: &protocol, APIBaseURL: &base, APIModel: &model, APIEffort: &effort}

	ok := call[testResult](t, e, "providers.test", draft)
	if !ok.OK || ok.RequestedEffort == nil || *ok.RequestedEffort != "high" || ok.ActualEffort == nil || *ok.ActualEffort != "high" ||
		ok.EffortSource == nil || *ok.EffortSource != effortCatalog || ok.EffortFallbackReason != "" {
		t.Fatalf("catalog test result: %+v", ok)
	}

	reject.Store(true)
	fb := call[testResult](t, e, "providers.test", draft)
	if !fb.OK || fb.RequestedEffort == nil || *fb.RequestedEffort != "high" || fb.ActualEffort == nil || *fb.ActualEffort != "" ||
		fb.EffortSource == nil || *fb.EffortSource != effortFallback || fb.EffortFallbackReason != reasoningFallbackReason {
		t.Fatalf("fallback test result: %+v", fb)
	}
}
