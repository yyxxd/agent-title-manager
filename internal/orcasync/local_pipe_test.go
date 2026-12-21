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

func TestChatRenamePinsExpectedNameAndSource(t *testing.T) {
	for _, managed := range []bool{false, true} {
		client, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		p := &authenticatedOrcaPipe{conn: client, reader: bufio.NewScanner(client), current: func() bool { return true }}
		send := func(write func() error) error { return write() }
		if _, err := p.renameChat(t.Context(), "session", "", "candidate", true, send); !errors.Is(err, ErrSkipped) {
			t.Fatal(err)
		}
		if _, err := p.renameChat(t.Context(), "session", "before", "candidate", true, nil); !errors.Is(err, ErrSkipped) {
			t.Fatal(err)
		}
		got := make(chan map[string]any, 1)
		go func() {
			var req struct {
				ID     string
				Params map[string]any
			}
			if json.NewDecoder(server).Decode(&req) != nil {
				return
			}
			got <- req.Params
			_ = json.NewEncoder(server).Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{"applied": true, "name": "candidate"}})
		}()
		if _, err := p.renameChat(t.Context(), "session", "before", "candidate", managed, send); err != nil {
			t.Fatal(err)
		}
		fields := <-got
		src, ok := fields["expectedNameSource"]
		if !ok || fields["expectedName"] != "before" || managed && src != "user" || !managed && src != nil {
			t.Fatal(fields)
		}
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
	_, err := p.renameChat(t.Context(), "session", "before", "candidate", false, func(write func() error) error { return write() })
	if !errors.Is(err, ErrUnverifiedOrcaPeer) {
		t.Fatalf("an incomplete response acquired another request's result: %v", err)
	}
}

func TestPinnedPipeRejectsStatusFromAnotherProfileOrRuntime(t *testing.T) {
	source := orcaSource{"runtime-a", "source-a"}
	for _, tc := range []struct {
		name  string
		reply orcaSource
	}{
		{"profile", orcaSource{source.RuntimeID, "source-b"}},
		{"runtime", orcaSource{"runtime-b", source.SourceID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			done := make(chan error, 1)
			go func() {
				var req struct{ ID, Method string }
				if err := json.NewDecoder(server).Decode(&req); err != nil {
					done <- err
					return
				}
				if req.Method != "status.get" {
					done <- errors.New("unexpected RPC before profile validation")
					return
				}
				result := map[string]any{"runtimeId": tc.reply.RuntimeID,
					"hostDescriptor": map[string]string{"installationId": tc.reply.SourceID}}
				done <- json.NewEncoder(server).Encode(map[string]any{"id": req.ID, "ok": true, "result": result})
			}()
			pipe, err := authenticateOrcaPipe(t.Context(), client, source, "fixture-token", func() bool { return true })
			if pipe != nil {
				pipe.close()
			}
			if !errors.Is(err, ErrUnverifiedOrcaPeer) {
				t.Fatalf("wrong instance acquired a pipe: %v", err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPinnedPipeRefusesWrongFolderForPinnedSource(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	source := orcaSource{"runtime-a", "source-a"}
	p := &authenticatedOrcaPipe{conn: client, reader: bufio.NewScanner(client), source: source,
		current: func() bool { return true }}
	defer p.close()
	done := make(chan error, 1)
	go func() {
		var req struct {
			ID, Method            string
			Params                struct{ FolderWorkspaceID string }
			ExpectedRuntimeSource *orcaSource
		}
		if err := json.NewDecoder(server).Decode(&req); err != nil {
			done <- err
			return
		}
		if req.Method != "folderWorkspace.show" || req.Params.FolderWorkspaceID != "folder-fixture" ||
			req.ExpectedRuntimeSource == nil || *req.ExpectedRuntimeSource != source {
			done <- errors.New("folder proof was sent without its expected scope")
			return
		}
		result := map[string]any{"folderWorkspace": map[string]string{"id": "another-folder"}}
		done <- json.NewEncoder(server).Encode(map[string]any{"id": req.ID, "ok": true, "result": result})
	}()
	err := p.verifyFolder(t.Context(), "folder:folder-fixture")
	if !errors.Is(err, ErrUnverifiedOrcaPeer) {
		t.Fatalf("wrong folder was accepted: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
