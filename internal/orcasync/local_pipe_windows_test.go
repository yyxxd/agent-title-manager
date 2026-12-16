package orcasync

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
	"github.com/yyxxd/agent-title-manager/internal/platform"
	"golang.org/x/sys/windows"
)

func TestPinnedOrcaWindowsPipeChecksTheHandleItAuthenticates(t *testing.T) {
	var bytes [2]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		t.Fatal(err)
	}
	source := orcaSource{fmt.Sprintf("%xaaaa-0000-4000-8000-000000000000", bytes), "fixture-source"}
	pid := uint32(os.Getpid())
	name := fmt.Sprintf(`\\.\pipe\orca-%d-%s`, pid, source.RuntimeID[:4])
	server, err := winio.ListenPipe(name, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := server.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
		for _, method := range []string{"status.get", "worktree.list"} {
			var req struct {
				ID, Method, AuthToken string
				ExpectedRuntimeSource *orcaSource
			}
			if err := dec.Decode(&req); err != nil {
				done <- err
				return
			}
			if req.Method != method || req.AuthToken != "fixture-token" ||
				method == "worktree.list" && (req.ExpectedRuntimeSource == nil || *req.ExpectedRuntimeSource != source) {
				done <- ErrUnverifiedOrcaPeer
				return
			}
			result := map[string]any{"runtimeId": source.RuntimeID, "hostDescriptor": map[string]string{"installationId": source.SourceID}}
			if err := enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": result}); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	profile := t.TempDir()
	meta, err := json.Marshal(map[string]any{"pid": pid, "runtimeId": source.RuntimeID, "startedAt": time.Now().UnixMilli(),
		"authToken": "fixture-token", "transports": []map[string]string{{"kind": "named-pipe", "endpoint": name}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "orca-runtime.json"), meta, 0600); err != nil {
		t.Fatal(err)
	}
	image, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var started, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &started, &exited, &kernel, &user); err != nil {
		t.Fatal(err)
	}
	pin := localOrcaPin{profile: profile, source: source, artifactProof: func() bool { return true },
		process: platform.LocalProcess{Image: image, PID: pid, Started: uint64(started.HighDateTime)<<32 | uint64(started.LowDateTime)}}
	stale := pin
	stale.process.Started++
	if c, err := openPinnedOrcaPipe(t.Context(), stale); err != ErrUnverifiedOrcaPeer || c != nil {
		t.Fatal("stale process identity used the live pipe")
	}
	c, err := openPinnedOrcaPipe(t.Context(), pin)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	if err := c.listWorktrees(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
