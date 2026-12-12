package engine

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const modelsDevFixture = `{
 "openai":{"npm":"@ai-sdk/openai","models":{
   "gpt-5":{"reasoning":true,"reasoning_options":[{"type":"effort","values":["minimal","low","medium","high","high","--bad"],"default":"medium"}],"description":"DO_NOT_CACHE"},
   "plain":{"reasoning":false},"gpt-5.2":{"reasoning":true,"reasoning_options":[{"type":"toggle"}]}}},
 "relay":{"api":"https://relay.test/api/v1/","npm":"@ai-sdk/openai-compatible","models":{
   "gpt-5":{"reasoning":true,"reasoning_options":[{"type":"effort","values":["low","high","xhigh"],"default":"high"}]},
   "openai/fixture":{"reasoning":true,"canonical_model_id":"openai/fixture","reasoning_options":[{"type":"effort","values":["custom_level"]}]}}},
 "google":{"npm":"@ai-sdk/google","models":{"gemini-2.5-pro":{"reasoning":true,"reasoning_options":[{"type":"budget_tokens","min":128}]}}}
}`

func TestReasoningCatalogMatching(t *testing.T) {
	index, err := trimModelsDev([]byte(modelsDevFixture))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, protocol, base, model string
		mode                        ReasoningMode
		confidence                  ReasoningConfidence
		efforts, sources            []string
		defaultEffort               string
	}{
		{"official", protocolChat, "https://API.OPENAI.COM:443/v1/chat/completions/", "GPT-5", reasoningEffort, confidenceExact, []string{"minimal", "low", "medium", "high"}, []string{"openai"}, "medium"},
		{"known relay", protocolChat, "https://relay.test/api/v1/", "gpt-5", reasoningEffort, confidenceExact, []string{"low", "high", "xhigh"}, []string{"relay"}, "high"},
		{"maker before resellers", protocolChat, "https://unknown.test/", "gpt-5", reasoningEffort, confidenceInferred, []string{"minimal", "low", "medium", "high"}, []string{"openai"}, ""},
		{"borrowed Responses", protocolResponses, "https://unknown.test/", "gpt-5", reasoningEffort, confidenceInferred, []string{"minimal", "low", "medium", "high"}, []string{"openai"}, ""},
		{"known wrong protocol", protocolResponses, "https://relay.test/api/v1", "gpt-5", reasoningNone, confidenceNone, nil, nil, ""},
		{"provider prefix", protocolChat, "https://api.openai.com/v1", "openai/gpt-5", reasoningEffort, confidenceExact, []string{"minimal", "low", "medium", "high"}, []string{"openai"}, "medium"},
		{"explicit ID before alias", protocolChat, "https://unknown.test", "openai/fixture", reasoningEffort, confidenceInferred, []string{"custom_level"}, []string{"relay"}, ""},
		{"unqualified alias", protocolChat, "https://unknown.test", "fixture", reasoningEffort, confidenceInferred, []string{"custom_level"}, []string{"relay"}, ""},
		{"borrow from slashed ID", protocolChat, "https://unknown.test", "wrong/gpt-5", reasoningEffort, confidenceInferred, []string{"minimal", "low", "medium", "high"}, []string{"openai"}, ""},
		{"explicit none", protocolChat, "https://api.openai.com", "plain", reasoningNone, confidenceExact, nil, []string{"openai"}, ""},
		{"budget only", protocolGemini, "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-pro:generateContent", "gemini-2.5-pro", reasoningBudget, confidenceExact, nil, []string{"google"}, ""},
		{"toggle", protocolChat, "https://api.openai.com", "gpt-5.2", reasoningToggle, confidenceExact, []string{"off"}, []string{"openai"}, ""},
		{"builtin OpenAI", protocolChat, "https://api.openai.com", "o4-mini", reasoningEffort, confidenceBuiltin, []string{"low", "medium", "high"}, []string{"openai"}, ""},
		{"builtin Claude", protocolAnthropic, "https://api.anthropic.com/v1", "claude-sonnet-4-5", reasoningBudget, confidenceBuiltin, nil, []string{"anthropic"}, ""},
		{"builtin Gemini", protocolGemini, "https://generativelanguage.googleapis.com", "gemini-3-pro-preview", reasoningEffort, confidenceBuiltin, []string{"low", "high"}, []string{"google"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := index.resolve(tc.protocol, tc.base, tc.model)
			if c.Mode != tc.mode || c.Confidence != tc.confidence || c.Conflict || !slices.Equal(c.Efforts, tc.efforts) || !slices.Equal(c.Sources, tc.sources) || c.DefaultEffort != tc.defaultEffort {
				t.Fatalf("%+v", c)
			}
		})
	}
}

func TestReasoningCacheRoundTripAndRefresh(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", "fixture-v2")
		hits.Add(1)
		_, _ = w.Write([]byte(modelsDevFixture))
	}))
	defer server.Close()
	e := engineAt(t, t.TempDir(), nil)
	e.reasoningCatalog.fetch = func(ctx context.Context) (reasoningSnapshot, error) { return fetchModelsDev(ctx, server.URL) }
	path := filepath.Join(e.dir, reasoningCacheFile)
	if _, err := os.Stat(path); !os.IsNotExist(err) || hits.Load() != 0 {
		t.Fatalf("cache fetched during startup: %v", err)
	}
	_, status := e.catalogForQuery(context.Background(), true)
	if status.Source != "models.dev" || status.Stale || status.Refreshing || status.FetchedAt == nil || hits.Load() != 1 {
		t.Fatalf("%+v, requests=%d", status, hits.Load())
	}
	snap, err := readReasoningCache(e.dir)
	if err != nil || snap.SourceVersion != "fixture-v2" {
		t.Fatalf("%+v %v", snap, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "DO_NOT_CACHE") || strings.Contains(string(raw), "reasoning_options") || len(raw) >= len(modelsDevFixture) {
		t.Fatalf("cache wasn't trimmed: %s, %v", raw, err)
	}
	_, _ = e.catalogForQuery(context.Background(), true)
	if hits.Load() != 2 {
		t.Fatal(hits.Load())
	}
	files, err := filepath.Glob(filepath.Join(e.dir, "api-reasoning-*.tmp"))
	if err != nil || len(files) != 0 {
		t.Fatalf("leftover temp files: %v %v", files, err)
	}
	snap.Version++
	if err := writeReasoningCache(e.dir, snap); err != nil {
		t.Fatal(err)
	}
	if _, err := readReasoningCache(e.dir); err == nil {
		t.Fatal("invalid cache schema accepted")
	}
}

func TestReasoningRPCAndModelList(t *testing.T) {
	index, err := trimModelsDev([]byte(modelsDevFixture))
	if err != nil {
		t.Fatal(err)
	}
	e := engineAt(t, t.TempDir(), nil)
	e.reasoningCatalog.fetch = func(context.Context) (reasoningSnapshot, error) {
		return reasoningSnapshot{Providers: index}, nil
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5"},{"id":"unknown"}]}`))
	}))
	defer server.Close()
	lookup := call[reasoningResponse](t, e, "providers.reasoning", map[string]any{
		"apiProtocol": "chat", "apiBaseUrl": server.URL, "apiModel": "gpt-5", "refresh": true,
	})
	if lookup.Catalog.Source != "models.dev" || lookup.Reasoning.Confidence != confidenceInferred {
		t.Fatalf("%+v", lookup)
	}
	list := call[modelCatalog](t, e, "providers.models", modelsRequest{APIProtocol: protocolChat, APIBaseURL: server.URL})
	if list.Catalog.Source != lookup.Catalog.Source || len(list.Items) != 2 || list.Items[0].Reasoning == nil || list.Items[1].Reasoning != nil {
		t.Fatalf("%+v", list)
	}
	if !slices.Equal(list.Items[0].Reasoning.Efforts, lookup.Reasoning.Efforts) {
		t.Fatalf("list and lookup disagree: %+v %+v", list.Items[0].Reasoning, lookup.Reasoning)
	}
}

func TestReasoningCacheStaleAndRefreshDedup(t *testing.T) {
	dir := t.TempDir()
	index, err := trimModelsDev([]byte(modelsDevFixture))
	if err != nil {
		t.Fatal(err)
	}
	// 恰好达到有效期即过期。
	now := time.Now().UTC()
	if err := writeReasoningCache(dir, reasoningSnapshot{Version: reasoningCacheVersion, FetchedAt: now.Add(-reasoningCacheTTL), Providers: index}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{dir: dir, ctx: ctx}
	e.setTestClock(func() time.Time { return now })
	defer e.closeReasoningCatalog()
	defer cancel()
	var hits atomic.Int32
	release := make(chan struct{})
	e.reasoningCatalog.fetch = func(ctx context.Context) (reasoningSnapshot, error) {
		hits.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return reasoningSnapshot{}, errors.New("offline")
	}
	stale, status := e.catalogForQuery(ctx, false)
	if len(stale) == 0 || status.Source != "models.dev" || !status.Stale || !status.Refreshing {
		t.Fatalf("%+v", status)
	}
	done := e.startReasoningRefresh(false)
	if next := e.startReasoningRefresh(true); done == nil || next != done {
		t.Fatal("concurrent requests did not share a refresh")
	}
	close(release)
	<-done
	stale, status = e.catalogForQuery(ctx, false)
	if len(stale) == 0 || !status.Stale || status.Refreshing || hits.Load() != 1 {
		t.Fatalf("%+v, requests=%d", status, hits.Load())
	}
}
