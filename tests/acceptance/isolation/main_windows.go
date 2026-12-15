package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yyxxd/agent-title-manager/internal/ipc"
	"github.com/yyxxd/agent-title-manager/internal/platform"
)

func main() {
	if err := prove(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("isolated Go home, Agent roots, fixture-only Orca, and scoped ATM pipe verified")
}

func prove() error {
	root := os.Getenv("ATM_TEST_ISOLATION_ROOT")
	if !filepath.IsAbs(root) || filepath.VolumeName(root) != filepath.VolumeName(os.Getenv("USERPROFILE")) {
		return fmt.Errorf("missing isolated root")
	}
	names := strings.Fields("HOME USERPROFILE APPDATA LOCALAPPDATA TEMP TMP GOPATH GOMODCACHE GOCACHE GOTMPDIR " +
		"CODEX_HOME CLAUDE_CONFIG_DIR PI_CODING_AGENT_DIR ANTIGRAVITY_CONFIG_DIR ANTIGRAVITY_DATA_DIR " +
		"ANTIGRAVITY_APP_DATA_DIR GEMINI_HOME ORCA_USER_DATA_PATH ORCA_E2E_HOME_DIR ATM_DATA_DIR ATM_INSTALL_DIR")
	for _, name := range names {
		path := os.Getenv(name)
		if !safeFixtureDir(root, path) {
			return fmt.Errorf("isolation root verification failed for %s", name)
		}
		if err := os.Unsetenv(name); err != nil {
			return err
		}
		acceptedMissing := safeFixtureDir(root, os.Getenv(name))
		if err := os.Setenv(name, path); err != nil {
			return err
		}
		if acceptedMissing {
			return fmt.Errorf("missing override accepted for %s", name)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || home != os.Getenv("HOME") || home != os.Getenv("HOMEDRIVE")+os.Getenv("HOMEPATH") ||
		!platform.SamePath(os.TempDir(), os.Getenv("TEMP")) {
		return fmt.Errorf("effective Go home or temp escaped")
	}
	stub := os.Getenv("ORCA_CLI_COMMAND")
	if !inside(root, stub) || !platform.SamePath(filepath.Dir(stub), root) {
		return fmt.Errorf("Orca executable escaped the fixture")
	}
	if _, err := os.Lstat(stub); !os.IsNotExist(err) {
		return fmt.Errorf("Orca executable must be explicitly unavailable in fixture mode")
	}
	for _, name := range []string{"ORCA_AGENT_SESSION_ID", "OPENAI_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTIGRAVITY_LS_ADDRESS", "ANTIGRAVITY_CSRF_TOKEN"} {
		if _, found := os.LookupEnv(name); found {
			return fmt.Errorf("runtime environment inherited: %s", name)
		}
	}
	return provePipe(root)
}

func safeFixtureDir(root, path string) bool {
	if !inside(root, path) {
		return false
	}
	rel, _ := filepath.Rel(root, path)
	current := root
	for _, part := range append([]string{"."}, strings.Split(rel, string(filepath.Separator))...) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil || !info.IsDir() || !platform.UnredirectedPath(current, info) {
			return false
		}
	}
	return true
}

func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return filepath.IsAbs(path) && err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func provePipe(root string) error {
	dir, scope, err := ipc.Profile()
	if err != nil || !inside(root, dir) || scope == "" {
		return fmt.Errorf("ATM pipe would use an unscoped profile")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener, err := ipc.Listen(scope)
	if err != nil {
		return err
	}
	defer listener.Close()
	go ipc.Serve(ctx, listener, func(context.Context, string, json.RawMessage) (any, error) {
		return filepath.Base(root), nil
	})
	request := ipc.Request{V: 1, Method: "session.observe", Params: json.RawMessage(`{}`)}
	got, err := ipc.Call(ctx, scope, request)
	var nonce string
	if err != nil || !got.OK || json.Unmarshal(got.Result, &nonce) != nil || nonce != filepath.Base(root) {
		return fmt.Errorf("isolated ATM pipe round-trip failed")
	}
	if err := os.Setenv("ATM_DATA_DIR", filepath.Join(root, "sibling-atm")); err != nil {
		return err
	}
	defer os.Setenv("ATM_DATA_DIR", dir)
	_, sibling, err := ipc.Profile()
	if err != nil || sibling == "" || sibling == scope {
		return fmt.Errorf("sibling fixture did not derive a distinct ATM scope")
	}
	if running, err := ipc.IsRunning(sibling); err != nil || running {
		return fmt.Errorf("cross-profile pipe isolation failed")
	}
	return nil
}
