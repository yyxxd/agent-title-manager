package canary

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/yyxxd/agent-title-manager/internal/platform"
	"golang.org/x/sys/windows"
)

type OrcaWriter struct {
	CLI, Profile, RuntimeID, Surface, Workspace, Handle, PaneKey, BotOwner string
	CLIEntry                                                               string
	Process                                                                platform.LocalProcess
}

var pipeServerPID = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetNamedPipeServerProcessId")

func (c Config) OrcaRuntimeMatches() bool {
	o := c.OrcaWriter
	if !c.Live() || !c.allowsOrcaCLI() || !c.allowsExecutable(o.Process.Image) ||
		!c.allowsDirectory(o.Profile) || !platform.SamePath(o.Profile, os.Getenv("ORCA_USER_DATA_PATH")) ||
		!o.Process.Matches() || !o.validTarget(c.Target.Entry) {
		return false
	}
	if o.Surface == "chat" && !c.allowsOrcaDatabases() {
		return false
	}
	path := filepath.Join(o.Profile, "orca-runtime.json")
	if !c.Allows(path) {
		return false
	}
	wire, err := fileBytes(path)
	defer clear(wire)
	var runtime struct {
		RuntimeID  string
		PID        uint32
		StartedAt  int64
		Transports []struct{ Kind, Endpoint string }
	}
	if err != nil || json.Unmarshal(wire, &runtime) != nil || runtime.RuntimeID != o.RuntimeID || runtime.PID != o.Process.PID {
		return false
	}
	created := windows.Filetime{LowDateTime: uint32(o.Process.Started), HighDateTime: uint32(o.Process.Started >> 32)}
	if runtime.StartedAt < time.Unix(0, created.Nanoseconds()).UnixMilli() || runtime.StartedAt > time.Now().UnixMilli() {
		return false
	}
	wanted := fmt.Sprintf(`\\.\pipe\orca-%d-%s`, runtime.PID, runtime.RuntimeID[:4])
	count := 0
	for _, transport := range runtime.Transports {
		if transport.Kind == "named-pipe" {
			if transport.Endpoint != wanted {
				return false
			}
			count++
		}
	}
	if count != 1 {
		return false
	}
	name, err := windows.UTF16PtrFromString(wanted)
	if err != nil {
		return false
	}
	pipe, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(pipe)
	var pid uint32
	ok, _, _ := pipeServerPID.Call(uintptr(pipe), uintptr(unsafe.Pointer(&pid)))
	return ok != 0 && pid == runtime.PID && o.Process.Matches()
}

func (c Config) allowsOrcaCLI() bool {
	o := c.OrcaWriter
	if !c.allowsExecutable(o.CLI) {
		return false
	}
	if o.CLIEntry == "" {
		return true
	}
	// A headless Orca bundle can expose its official CLI as a Node entry point.
	// Use only the same private Node executable as the verified runtime.
	if o.Surface != "chat" || o.BotOwner != "" || !platform.SamePath(o.CLI, o.Process.Image) ||
		!strings.EqualFold(filepath.Base(o.CLI), "node.exe") ||
		!strings.EqualFold(filepath.Base(o.CLIEntry), "index.js") ||
		!strings.EqualFold(filepath.Base(filepath.Dir(o.CLIEntry)), "cli") {
		return false
	}
	info, err := os.Lstat(o.CLIEntry)
	return err == nil && info.Mode().IsRegular() && c.Allows(o.CLIEntry)
}

func (c Config) allowsOrcaDatabases() bool {
	for _, base := range []string{"agent-session-domain.db", "orchestration.db"} {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			path := filepath.Join(c.OrcaWriter.Profile, base+suffix)
			info, err := os.Lstat(path)
			if os.IsNotExist(err) && (suffix != "" || base == "orchestration.db" && c.OrcaWriter.BotOwner == "") {
				continue
			}
			if err != nil || !info.Mode().IsRegular() || !c.Allows(path) {
				return false
			}
		}
	}
	return true
}

func (o OrcaWriter) validTarget(entry string) bool {
	if len(o.RuntimeID) != 36 || strings.ContainsAny(o.RuntimeID[:4], `\/:`) || o.Workspace == "" ||
		(entry == "bot") != (o.BotOwner != "") {
		return false
	}
	switch o.Surface {
	case "chat":
		return o.Handle == ""
	case "terminal":
		return entry == "orca" && o.Handle != "" && o.PaneKey != ""
	}
	return false
}

func (c Config) RunOrca(ctx context.Context, args ...string) ([]byte, error) {
	if !c.OrcaRuntimeMatches() {
		return nil, errConfig
	}
	ctx, cancel := context.WithTimeout(ctx, min(5*time.Second, time.Until(c.Expires)))
	defer cancel()
	if entry := c.OrcaWriter.CLIEntry; entry != "" {
		args = append([]string{entry}, args...)
	}
	cmd := exec.CommandContext(ctx, c.OrcaWriter.CLI, args...)
	platform.HideProcess(cmd)
	cmd.Dir = c.Target.ProjectDir
	// The explicit private locator must be the only runtime-selecting input.
	for _, key := range []string{"SYSTEMROOT", "WINDIR", "COMSPEC"} {
		if value := os.Getenv(key); value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	for _, key := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "TEMP", "TMP", "ORCA_E2E_HOME_DIR"} {
		if value := os.Getenv(key); value != "" {
			if !c.allowsDirectory(value) {
				return nil, errConfig
			}
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Env = append(cmd.Env, "ORCA_USER_DATA_PATH="+c.OrcaWriter.Profile)
	out, err := cmd.Output()
	if !c.OrcaRuntimeMatches() {
		return nil, errConfig
	}
	return out, err
}
