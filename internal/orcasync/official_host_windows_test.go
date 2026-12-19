package orcasync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestOfficialStatusScopeAndCapability(t *testing.T) {
	const runtime = "50442164-1afb-475a-842a-9d9030a1cf93"
	for _, tc := range []struct {
		kind, meta, cap string
		want            error
	}{
		{"local", runtime, "agent-session.structured.rename.v1", nil},
		{"remote", runtime, "agent-session.structured.rename.v1", ErrUnverifiedOrcaPeer},
		{"local", "other", "agent-session.structured.rename.v1", ErrUnverifiedOrcaPeer},
		{"local", runtime, "agent-session.rename.phone.v1", ErrOrcaCapability},
	} {
		run := func(_ context.Context, args ...string) ([]byte, error) {
			if len(args) != 4 || args[0] != "status" || args[1] != "--environment" || args[2] != "local" || args[3] != "--json" {
				t.Fatal(args)
			}
			return json.Marshal(map[string]any{"ok": true, "_meta": map[string]string{"runtimeId": tc.meta}, "result": map[string]any{"target": map[string]string{"kind": tc.kind}, "app": map[string]any{"running": true, "pid": 13}, "runtime": map[string]any{"runtimeId": runtime, "reachable": true, "capabilities": []string{tc.cap}}}})
		}
		pid, id, err := cliStatus(t.Context(), run)
		if !errors.Is(err, tc.want) || err == nil && (pid != 13 || id != runtime) {
			t.Fatal(tc, err)
		}
	}
}

func TestSharedCLIHostDoesNotPollOrSharePrivateConnections(t *testing.T) {
	var scans atomic.Int32
	generation := 1
	open := shareCLIHost(func(context.Context) (*authenticatedOrcaPipe, error) {
		scans.Add(1)
		n := generation
		return &authenticatedOrcaPipe{cli: &ordinaryCLI{}, current: func() bool { return generation == n }}, nil
	})
	first, err := open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for range 60 {
		if !first.current() {
			t.Fatal("early invalidation")
		}
	}
	for range 4 {
		p, err := open(t.Context())
		if err != nil || p != first {
			t.Fatal("host not shared")
		}
		p.close()
	}
	if scans.Load() != 1 {
		t.Fatal("idle status queries")
	}
	generation++
	next, err := open(t.Context())

	if err != nil || next == first || first.current() || scans.Load() != 2 {
		t.Fatal("stale host")
	}
	private := shareCLIHost(func(context.Context) (*authenticatedOrcaPipe, error) {
		return &authenticatedOrcaPipe{current: func() bool { return true }}, nil
	})
	a, _ := private(t.Context())
	b, _ := private(t.Context())
	if a == b {
		t.Fatal("private connection shared")
	}
}

func TestCLIWorktreeRecreationChangesIdentity(t *testing.T) {
	var r ordinaryChatRecord
	r.Workspace = "50442164-1afb-475a-842a-9d9030a1cf93::C:/fixture"
	r.Location.WorkspaceKind = "git-worktree"
	first := ""
	for _, id := range []string{"50442164-1afb-475a-842a-9d9030a1cf93", "60442164-1afb-475a-842a-9d9030a1cf93"} {
		p := &authenticatedOrcaPipe{current: func() bool { return true }, source: orcaSource{RuntimeID: "fixture"}, cli: &ordinaryCLI{run: func(ctx context.Context, args ...string) ([]byte, error) {
			if args[3] != "id:"+r.Workspace {
				t.Fatal(args)
			}
			w := worktreeProof{HostID: "local", ID: r.Workspace, RepoID: r.Workspace[:36], Path: "C:/fixture", InstanceID: id}
			w.Identity.Key = "wt2:local:" + id
			w.Identity.ExecutionHostID = "local"
			w.Identity.InstanceID = id
			return json.Marshal(map[string]any{"ok": true, "_meta": map[string]string{"runtimeId": "fixture"}, "result": map[string]any{"worktree": w}})
		}}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		hash, instance, err := p.verifyWorkspace(ctx, r)
		cancel()
		if err != nil || instance != id || first == hash {
			t.Fatal("instance not pinned", err)
		}
		first = hash
	}
}

func TestCanceledCLIWithInheritedOutput(t *testing.T) {
	const key = "ATM_TEST_CLI_STDOUT"
	switch os.Getenv(key) {
	case "holder":
		if err := os.WriteFile(os.Getenv("ATM_TEST_READY"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(650 * time.Millisecond)
		if marker := os.Getenv("ATM_TEST_LATE_MARKER"); marker != "" {
			if err := os.WriteFile(marker, []byte("late"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		return
	case "launcher":
		child := exec.Command(os.Args[0], "-test.run=^TestCanceledCLIWithInheritedOutput$")
		child.Env = append(os.Environ(), key+"=holder")
		child.Stdout = os.Stdout
		hideWindow(child)
		if err := child.Run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, rename := range []bool{false, true} {
		t.Run(map[bool]string{false: "read", true: "rename"}[rename], func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ready := filepath.Join(t.TempDir(), "ready")
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCanceledCLIWithInheritedOutput$")
			cmd.Env = append(os.Environ(), key+"=launcher", "ATM_TEST_READY="+ready)
			hideWindow(cmd)
			var wait cliWait
			var err error
			marker := ready + ".late"
			if rename {
				cmd.Env = append(cmd.Env, "ATM_TEST_LATE_MARKER="+marker)
				var out bytes.Buffer
				cmd.Stdout = &out
				wait, err = startRenameJob(cmd, &out)
			} else {
				wait, err = startCLIOutput(cmd)
			}
			if err != nil {
				t.Fatal(err)
			}
			limit := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(limit) {
					cancel()
					_, _ = wait()
					t.Fatal("stdout holder not ready")
				}
				time.Sleep(5 * time.Millisecond)
			}
			start := time.Now()
			cancel()
			_, err = wait()
			elapsed := time.Since(start)
			t.Log("cancel to return", elapsed, err)
			if err == nil || elapsed >= 150*time.Millisecond {
				t.Fatal("canceled CLI consumed IPC reply reserve")
			}
			if rename {
				time.Sleep(800 * time.Millisecond)
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatalf("late descendant write after cancellation: %v", err)
				}
			}
		})
	}
}

func TestCLIInheritedOutputOnExit(t *testing.T) {
	const stage = "ATM_TEST_OUTPUT_EXIT"
	switch os.Getenv(stage) {
	case "hold":
		time.Sleep(450 * time.Millisecond)
		return
	case "launch":
		child := exec.Command(os.Args[0], "-test.run=^TestCLIInheritedOutputOnExit$")
		child.Env = append(os.Environ(), stage+"=hold")
		child.Stdout = os.Stdout
		hideWindow(child)
		if child.Start() != nil {
			os.Exit(2)
		}
		if _, err := os.Stdout.WriteString(os.Getenv("ATM_TEST_OUTPUT")); err != nil {
			os.Exit(2)
		}
		if os.Getenv("ATM_TEST_NONZERO") == "yes" {
			os.Exit(1)
		}
		os.Exit(0)
	}
	const full = `{"ok":true,"result":{"applied":true,"name":"topic"},"_meta":{"runtimeId":"fixture"}}`
	for _, tc := range []struct {
		name, body, nonzero string
		want                bool
	}{
		{"full", full, "", true}, {"truncated", full[:len(full)-1], "", false}, {"extra", full + "{", "", false}, {"nonzero", full, "yes", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCLIInheritedOutputOnExit$")
			cmd.Env = append(os.Environ(), stage+"=launch", "ATM_TEST_OUTPUT="+tc.body, "ATM_TEST_NONZERO="+tc.nonzero)
			hideWindow(cmd)
			wait, err := startCLIOutput(cmd)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := wait()
			if (err == nil) != tc.want || string(raw) != tc.body {
				t.Fatalf("output %q err %v", raw, err)
			}
		})
	}
}
