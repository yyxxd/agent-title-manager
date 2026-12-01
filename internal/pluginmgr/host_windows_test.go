package pluginmgr

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestCodexHookCommandWindowsShells(t *testing.T) {
	node, err := exec.LookPath("node.exe")
	if err != nil {
		t.Skip("Node.js is unavailable")
	}
	dir := filepath.Join(t.TempDir(), "Hook's package & runtime")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(dir, "stop hook.mjs")
	writeFixture(t, entry, `process.stdout.write(process.argv[2] + ":"); process.stdin.pipe(process.stdout)`)
	prefix, err := hookEntry("codex", node, entry)
	if err != nil {
		t.Fatal(err)
	}
	command := prefix + " stop"
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	const input = `{"hook_event_name":"Stop","turn_id":"isolated-turn"}`
	for _, shell := range []string{"cmd.exe", "WindowsPowerShell/v1.0/powershell.exe"} {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			program := filepath.Join(systemDir, filepath.FromSlash(shell))
			cmd := exec.Command(program, "-NoProfile", "-Command", command)
			hideProcess(cmd)
			if shell == "cmd.exe" {
				cmd = exec.Command(program)
				hideProcess(cmd)
				cmd.SysProcAttr.CmdLine = `"` + program + `" /D /C "` + command + `"`
			}
			cmd.Stdin = strings.NewReader(input)
			out, err := cmd.CombinedOutput()
			if err != nil || string(out) != "stop:"+input {
				t.Fatalf("hook did not receive its mode and stdin: %q (%v)", out, err)
			}
		})
	}
}

func TestAntigravityHookThroughRealCmd(t *testing.T) {
	node, err := exec.LookPath("node.exe")
	if err != nil {
		t.Skip("Node.js is unavailable")
	}
	dir := filepath.Join(t.TempDir(), "AGY %TEMP% !TEMP! ^& (Hook's \u2018package\u2019) $value; sample")
	entry := filepath.Join(dir, "index 中文.mjs")
	writeFixture(t, entry, `process.stdout.write(process.argv[2] + ":"); process.stdin.pipe(process.stdout)`)
	prefix, err := hookEntry("antigravity", node, entry)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prefix, "Base64") || !strings.Contains(prefix, "Hook''s") || !strings.Contains(prefix, "$ProgressPreference='SilentlyContinue';") {
		t.Fatalf("expected a plain-text launch command, got %q", prefix)
	}
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	cmdPath := filepath.Join(systemDir, "cmd.exe")
	const input = `{"hookEventName":"Stop","conversationId":"isolated-turn"}`
	for _, command := range []string{prefix + " stop", `"` + prefix + ` stop"`} {
		cmd := exec.Command(cmdPath)
		hideProcess(cmd)
		cmd.SysProcAttr.CmdLine = `"` + cmdPath + `" /d /v:on /c ` + command
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != "stop:"+input {
			t.Fatalf("Antigravity hook failed through cmd.exe: %q (%v)", out, err)
		}
	}
}

func TestAntigravityDirectHookQuotesWindowsPathsAndClosesPipes(t *testing.T) {
	node, err := exec.LookPath("node.exe")
	if err != nil {
		t.Skip("Node.js is unavailable")
	}
	base := filepath.Join(t.TempDir(), "hook.mjs")
	withSpace := filepath.Join(t.TempDir(), "Program Files", "hook.mjs")
	for _, entry := range []string{base, withSpace} {
		if err := os.MkdirAll(filepath.Dir(entry), 0700); err != nil {
			t.Fatal(err)
		}
		writeFixture(t, entry, `process.stdout.write(process.argv[2] + ":"); process.stdin.pipe(process.stdout)`)
		prefix, err := hookEntry("antigravity", node, entry)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(prefix, "powershell.exe") || strings.Contains(prefix, `\\`) {
			t.Fatalf("ordinary path used an unsafe wrapper or doubled slash: %q", prefix)
		}
		cmdPath := filepath.Join(mustSystemDir(t), "cmd.exe")
		cmd := exec.Command(cmdPath)
		hideProcess(cmd)
		cmd.SysProcAttr.CmdLine = `"` + cmdPath + `" /D /C "` + prefix + ` stop"`
		cmd.Stdin = strings.NewReader(`{"hookEventName":"Stop"}`)
		cmd.WaitDelay = 250 * time.Millisecond
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != `stop:{"hookEventName":"Stop"}` {
			t.Fatalf("direct hook failed for %q: %q (%v)", entry, out, err)
		}
	}
}

func mustSystemDir(t *testing.T) string {
	t.Helper()
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
