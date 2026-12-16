package orcasync

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"testing"
)

func TestPinnedPipeDoesNotSendWhenPeerIsRejected(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	_, err := authenticateOrcaPipe(t.Context(), client, orcaSource{"runtime-a", "source-a"}, "fixture-auth", func() bool { return false })
	if !errors.Is(err, ErrUnverifiedOrcaPeer) {
		t.Fatal(err)
	}
	buffer := make([]byte, 1)
	if n, err := server.Read(buffer); n != 0 || err == nil {
		t.Fatalf("unverified peer received %d bytes: %v", n, err)
	}
}

func TestPinnedPipeUsesOneConnectionAndRejectsAnIdentityChange(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	calls := make(chan string, 2)
	go func() {
		defer close(calls)
		dec := json.NewDecoder(bufio.NewReader(server))
		enc := json.NewEncoder(server)
		for _, wanted := range []string{"status.get", "worktree.list"} {
			var request struct {
				ID, Method, AuthToken string
				ExpectedRuntimeSource *orcaSource
			}
			if dec.Decode(&request) != nil {
				return
			}
			if request.Method != wanted || request.AuthToken != "fixture-auth" ||
				wanted == "worktree.list" && (request.ExpectedRuntimeSource == nil || request.ExpectedRuntimeSource.SourceID != "source-a") {
				t.Error("unexpected allowlisted request")
				return
			}
			calls <- request.Method
			result := map[string]any{"runtimeId": "runtime-a", "hostDescriptor": map[string]string{"installationId": "source-a"}}
			if enc.Encode(map[string]any{"id": request.ID, "ok": true, "result": result}) != nil {
				return
			}
		}
	}()
	valid := true
	c, err := authenticateOrcaPipe(t.Context(), client, orcaSource{"runtime-a", "source-a"}, "fixture-auth", func() bool { return valid })
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	if err := c.listWorktrees(t.Context()); err != nil {
		t.Fatal(err)
	}
	valid = false
	if err := c.listWorktrees(t.Context()); !errors.Is(err, ErrUnverifiedOrcaPeer) {
		t.Fatal(err)
	}
	if <-calls != "status.get" || <-calls != "worktree.list" {
		t.Fatal("wrong request order")
	}
}

func TestPinnedPipeIgnoresFieldsFromUnmatchedReply(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() {
		var req struct{ ID string }
		if json.NewDecoder(server).Decode(&req) != nil {
			return
		}
		enc := json.NewEncoder(server)
		_ = enc.Encode(map[string]any{"id": "another-request", "ok": true,
			"result": map[string]any{"applied": true, "name": "candidate"}})
		_ = enc.Encode(map[string]any{"id": req.ID})
	}()
	p := &authenticatedOrcaPipe{conn: client, reader: bufio.NewScanner(client), current: func() bool { return true }}
	_, err := p.renameChat(t.Context(), "session", "before", "candidate", func(write func() error) error { return write() })
	if !errors.Is(err, ErrUnverifiedOrcaPeer) {
		t.Fatalf("an incomplete response acquired another request's result: %v", err)
	}
}
