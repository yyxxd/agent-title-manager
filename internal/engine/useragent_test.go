package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUpstreamUserAgent(t *testing.T) {
	t.Cleanup(func() { buildVersion.Store("") })
	for _, tc := range []struct {
		name, version, want string
	}{
		{"plain", "0.5.0", "ATM/0.5.0"},
		{"v prefix", "v0.5.0", "ATM/0.5.0"},
		{"surrounding spaces", "  v0.5.0  ", "ATM/0.5.0"},
		{"empty", "", "ATM/dev"},
		{"only v", "v", "ATM/dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			SetBuildVersion(tc.version)
			if got := upstreamUserAgent(); got != tc.want {
				t.Fatalf("upstreamUserAgent() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUpstreamRequestsSetUserAgent(t *testing.T) {
	SetBuildVersion("v0.5.0")
	t.Cleanup(func() { buildVersion.Store("") })

	var headers []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = append(headers, r.Header.Get("User-Agent"))
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/models":
			_, _ = w.Write([]byte(`{"data":[]}`))
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(modelsDevFixture))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer server.Close()

	ctx := context.Background()
	req, err := encodeAPIRequest(ctx, server.URL, protocolChat, nil, map[string]any{"model": "demo"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := apiClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if _, err := fetchModels(ctx, server.URL+"/models", protocolChat, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := fetchModelsDev(ctx, server.URL); err != nil {
		t.Fatal(err)
	}

	if len(headers) != 3 {
		t.Fatalf("got %d upstream requests, want 3", len(headers))
	}
	for i, header := range headers {
		if header != "ATM/0.5.0" {
			t.Fatalf("request %d User-Agent = %q, want %q", i, header, "ATM/0.5.0")
		}
	}
}
