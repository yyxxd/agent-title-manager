package canary

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	o := c.orcaEndpoint()
	if !c.Live() || !c.allowsOrcaCLI(o) || !c.allowsExecutable(o.Process.Image) ||
		!c.allowsDirectory(o.Profile) || !platform.SamePath(o.Profile, os.Getenv("ORCA_USER_DATA_PATH")) ||
		!o.Process.Matches() {
		return false
	}
	switch c.Mode {
	case "observe-real":
		if !o.validObserver() {
			return false
		}
	case "allow-live":
		if !o.validTarget(c.Target.Entry) {
			return false
		}
	default:
		return false
	}
	if o.Surface == "chat" && !c.allowsOrcaDatabases(o) {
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

func (c Config) orcaEndpoint() OrcaWriter {
	if c.Mode == "observe-real" {
		return c.OrcaObserver
	}
	return c.OrcaWriter
}

func (c Config) allowsOrcaCLI(o OrcaWriter) bool {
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

func (c Config) allowsOrcaDatabases(o OrcaWriter) bool {
	for _, base := range []string{"agent-session-domain.db", "orchestration.db"} {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			path := filepath.Join(o.Profile, base+suffix)
			info, err := os.Lstat(path)
			if os.IsNotExist(err) && (suffix != "" || base == "orchestration.db" && o.BotOwner == "") {
				continue
			}
			if err != nil || !info.Mode().IsRegular() || !c.Allows(path) {
				return false
			}
		}
	}
	return true
}

func (o OrcaWriter) validObserver() bool {
	return o.Surface == "chat" && o.Workspace == "" && o.Handle == "" && o.PaneKey == "" && o.BotOwner == "" &&
		len(o.RuntimeID) == 36 && !strings.ContainsAny(o.RuntimeID[:4], `\/: `)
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
	if c.Mode == "observe-real" && !orcaReadOnlyCommand(args) {
		return nil, errConfig
	}
	if !c.OrcaRuntimeMatches() {
		return nil, errConfig
	}
	ctx, cancel := context.WithTimeout(ctx, min(5*time.Second, time.Until(c.Expires)))
	defer cancel()
	o := c.orcaEndpoint()
	if entry := o.CLIEntry; entry != "" {
		args = append([]string{entry}, args...)
	}
	cmd := exec.CommandContext(ctx, o.CLI, args...)
	platform.HideProcess(cmd)
	cmd.Dir = c.Target.ProjectDir
	if c.Mode == "observe-real" {
		cmd.Dir = o.Profile
	}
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
	cmd.Env = append(cmd.Env, "ORCA_USER_DATA_PATH="+o.Profile)
	out, err := cmd.Output()
	if !c.OrcaRuntimeMatches() {
		return nil, errConfig
	}
	return out, err
}

func orcaReadOnlyCommand(args []string) bool {
	return slices.Equal(args, []string{"status", "--environment", "local", "--json"}) ||
		slices.Equal(args, []string{"bot", "list", "--environment", "local", "--json"})
}

// OrcaNoBots verifies that a private runtime has an empty, complete Bot roster.
// A missing ownership database alone cannot prove that a folder chat is unowned.
func (c Config) OrcaNoBots(ctx context.Context) bool {
	o := c.orcaEndpoint()
	if o.Surface != "chat" || o.BotOwner != "" {
		return false
	}
	var status struct {
		OK     bool
		Result struct {
			App     struct{ PID uint32 }
			Runtime struct {
				Reachable bool
				RuntimeID string
			}
		}
	}
	wire, err := c.RunOrca(ctx, "status", "--environment", "local", "--json")
	if err != nil || json.Unmarshal(wire, &status) != nil || !status.OK || !status.Result.Runtime.Reachable ||
		status.Result.Runtime.RuntimeID != o.RuntimeID || status.Result.App.PID != o.Process.PID {
		return false
	}
	wire, err = c.RunOrca(ctx, "bot", "list", "--environment", "local", "--json")
	return err == nil && emptyOrcaRoster(wire)
}

func emptyOrcaRoster(wire []byte) bool {
	var roster struct {
		OK     bool
		Result struct{ Bots, Unreachable []json.RawMessage }
	}
	return json.Unmarshal(wire, &roster) == nil && roster.OK &&
		roster.Result.Bots != nil && len(roster.Result.Bots) == 0 &&
		roster.Result.Unreachable != nil && len(roster.Result.Unreachable) == 0
}
