package orcasync

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func mockACPTitleService(t *testing.T, id string) func() string {
	t.Helper()
	var nativeTitle atomic.Value
	nativeTitle.Store("")
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			ConversationID string `json:"conversationId"`
			Annotations    struct{ Title string }
		}
		if r.Method != http.MethodPost || r.Header.Get("x-antigravity-csrf-token") != "fixture-csrf" ||
			json.NewDecoder(r.Body).Decode(&p) != nil || p.ConversationID != id {
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/product.v1.ConversationService/UpdateConversation":
			nativeTitle.Store(p.Annotations.Title)
		case "/product.v1.ConversationService/GetConversation":
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"conversationId": p.ConversationID,
			"annotations":    map[string]string{"title": nativeTitle.Load().(string)},
		})
	}))
	t.Cleanup(service.Close)
	t.Setenv("ANTIGRAVITY_LS_ADDRESS", service.URL)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "fixture-csrf")
	return func() string { return nativeTitle.Load().(string) }
}
