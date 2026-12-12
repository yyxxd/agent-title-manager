package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

const liveReasoningFixture = `{"openai":{"npm":"@ai-sdk/openai","models":{
	"hy4-flash":{"reasoning":true,"reasoning_options":[{"type":"effort","values":["none","high"]}]}
}}}`

func liveReasoningEngine(t *testing.T, dir string) *Engine {
	t.Helper()
	e := engineAt(t, dir, nil)
	index, err := trimModelsDev([]byte(liveReasoningFixture))
	if err != nil {
		t.Fatal(err)
	}
	e.reasoningCatalog.fetch = func(context.Context) (reasoningSnapshot, error) {
		return reasoningSnapshot{Providers: index}, nil
	}
	return e
}

func TestLiveGroupReasoningListSaveReopenAndSend(t *testing.T) {
	const id = "group/hy4-flash"
	var levels atomic.Value
	levels.Store(`[{"effort":"high"}]`)
	bodies := make(chan map[string]any, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			raw := levels.Load().(string)
			if raw == "" {
				_, _ = w.Write([]byte(`{"data":[{"name":"group/hy4-flash"}]}`))
				return
			}
			if raw == "flat" {
				_, _ = w.Write([]byte(`{"data":[{"id":"group/hy4-flash","reasoning_levels":["high"]}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"group/hy4-flash","supported_reasoning_levels":` + raw + `}]}`))
		case http.MethodPost:
			var body map[string]any
			if r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&body) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			bodies <- body
			_, _ = w.Write([]byte(usageReply))
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	e := liveReasoningEngine(t, dir)
	listRequest := modelsRequest{APIProtocol: protocolChat, APIBaseURL: server.URL, Refresh: true}
	for _, raw := range []string{`[{"effort":"high"}]`, `["high"]`, "flat"} {
		levels.Store(raw)
		list := call[modelCatalog](t, e, "providers.models", listRequest)
		got := list.Items[0].Reasoning
		if list.Items[0].ID != id || got == nil || !slices.Equal(got.Efforts, []string{"high"}) {
			t.Fatalf("raw %s: %+v", raw, got)
		}
	}
	call[Settings](t, e, "settings.save", map[string]any{
		"provider": "api", "apiProtocol": protocolChat, "apiBaseUrl": server.URL, "apiModel": id, "apiEffort": "high",
	})
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = liveReasoningEngine(t, dir)
	lookup := call[reasoningResponse](t, e, "providers.reasoning", map[string]string{
		"apiProtocol": protocolChat, "apiBaseUrl": server.URL, "apiModel": id,
	})
	if !slices.Equal(lookup.Reasoning.Efforts, []string{"high"}) {
		t.Fatalf("reopened: %+v", lookup.Reasoning)
	}
	result := call[testResult](t, e, "providers.test", providerTest{Provider: "api"})
	body := nextReasoningBody(t, bodies)
	if !result.OK || body["model"] != id || body["reasoning_effort"] != "high" {
		t.Fatalf("result %+v, body %+v", result, body)
	}
	call[accepted](t, e, "event.submit", event("r-live-group", ""))
	if body := nextReasoningBody(t, bodies); body["model"] != id || body["reasoning_effort"] != "high" {
		t.Fatalf("background naming: %+v", body)
	}
	eventually(t, func() bool { return latest(t, e).Status == "candidate" })
	for _, raw := range []string{"", `[]`, `{"invalid":true}`} {
		levels.Store(raw)
		list := call[modelCatalog](t, e, "providers.models", listRequest)
		if got := list.Items[0].Reasoning; got == nil || got.Confidence != confidenceInferred ||
			!slices.Equal(got.Efforts, []string{"none", "high"}) {
			t.Fatalf("unusable levels %q must borrow: %+v", raw, got)
		}
	}
	call[Settings](t, e, "settings.save", map[string]string{"apiEffort": ""})
	call[testResult](t, e, "providers.test", providerTest{Provider: "api"})
	if body := nextReasoningBody(t, bodies); body["model"] != id || body["reasoning_effort"] != nil {
		t.Fatalf("follow default: %+v", body)
	}
}

func nextReasoningBody(t *testing.T, bodies <-chan map[string]any) map[string]any {
	t.Helper()
	select {
	case body := <-bodies:
		return body
	case <-time.After(5 * time.Second):
		t.Fatal("no generation request")
		return nil
	}
}
