package ipc

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
)

func TestPipeAllowlist(t *testing.T) {
	scope := fmt.Sprintf(".test-%d", os.Getpid())
	listener, err := Listen(scope)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); listener.Close() })
	var calls atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, listener, func(_ context.Context, method string, p json.RawMessage) (any, error) {
			calls.Add(1)
			if method != "title.claim" || !strings.Contains(string(p), "中文") {
				t.Error("request changed")
			}
			return map[string]string{"title": "标题"}, nil
		})
	}()
	request := Request{V: 1, Method: "title.claim", Params: json.RawMessage(`{"currentTitle":"中文"}`)}
	response, err := Call(ctx, scope, request)
	if err != nil || !response.OK || string(response.Result) != `{"title":"标题"}` {
		t.Fatalf("%+v, %v", response, err)
	}
	testBlockedPipe(t, ctx, scope)
	if calls.Load() != 1 {
		t.Fatal("untrusted method reached handler")
	}
	listener.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func testBlockedPipe(t *testing.T, parent context.Context, scope string) {
	t.Helper()
	name, _, err := identity(scope)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"settings.get", "settings.save", "providers.test", "plugins.install", "sync.adopt", "records.sources.health", "records.reconcile"} {
		ctx, cancel := context.WithTimeout(parent, time.Second)
		conn, err := winio.DialPipeContext(ctx, name)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(time.Second))
		fmt.Fprintf(conn, "{\"v\":1,\"method\":%q,\"params\":{}}\n", method)
		line, err := bufio.NewReader(conn).ReadBytes('\n')
		conn.Close()
		if err != nil || !strings.Contains(string(line), `"ok":false`) {
			t.Fatalf("%s: %q, %v", method, line, err)
		}
	}
}

func TestCanaryPipeRecordsAndManualWriteBoundary(t *testing.T) {
	scope := ".test-" + rand.Text()
	listener, err := Listen(scope)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		done <- ServeCanary(t.Context(), listener, func(_ context.Context, method string, _ json.RawMessage) (any, error) {
			if method != "records.sources.health" {
				t.Errorf("unexpected method reached canary handler: %s", method)
			}
			return []string{}, nil
		})
	}()
	for _, test := range []struct {
		method string
		ok     bool
	}{{"records.sources.health", true}, {"sync.retry", false}, {"records.releaseProtection", false}} {
		r, err := Call(t.Context(), scope, Request{V: 2, Method: test.method, Params: json.RawMessage(`{}`)})
		if err != nil || r.OK != test.ok {
			t.Fatalf("%s: %+v %v", test.method, r, err)
		}
	}
	r, err := Call(t.Context(), scope, Request{V: 1, Method: "session.observe", Params: json.RawMessage(`{}`)})
	if err != nil || r.OK {
		t.Fatalf("formal protocol reached the canary handler: %+v %v", r, err)
	}
	listener.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
