package orcasync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/platform"
	"golang.org/x/sys/windows"
)

// 校验安装位置和 Windows 认可的发布者。仅复用同一文件对象的签名结果。
var signedOrcaFiles struct {
	sync.Mutex
	files map[string]os.FileInfo
}

func signedOrcaFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !platform.UnredirectedPath(path, info) {
		return nil, ErrUnverifiedOrcaPeer
	}
	signedOrcaFiles.Lock()
	defer signedOrcaFiles.Unlock()
	if before := signedOrcaFiles.files[path]; before != nil && sameOrcaArtifact(before, info) {
		return info, nil
	}
	if platform.AuthenticodeSignerSHA256(path) != desktopSigner {
		return nil, ErrUnverifiedOrcaPeer
	}
	after, err := os.Lstat(path)
	if err != nil || !sameOrcaArtifact(info, after) {
		return nil, ErrUnverifiedOrcaPeer
	}
	if signedOrcaFiles.files == nil {
		signedOrcaFiles.files = make(map[string]os.FileInfo)
	}
	signedOrcaFiles.files[path] = info
	return info, nil
}

func officialPath(profile string) (string, error) {
	local, e := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	roaming, err := windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0)
	if e != nil || err != nil || !platform.SamePath(profile, filepath.Join(roaming, "Orca")) || os.Getenv("ORCA_CLI_COMMAND") != "" {
		return "", ErrUnverifiedOrcaPeer
	}
	return filepath.Join(local, "Programs", "orca", "resources", "bin", "orca.exe"), nil
}

func startOfficialCLI(ctx context.Context, permit cliPermit, args ...string) (cliWait, error) {
	profile := filepath.Dir(orcaDatabase())
	path, err := officialPath(profile)
	if err != nil {
		return nil, err
	}
	if _, err := signedOrcaFile(path); err != nil {
		return nil, err
	}
	// Windows 启动器会调用同一安装目录下的桌面程序。
	if _, err := signedOrcaFile(filepath.Join(filepath.Dir(path), "..", "..", "Orca.exe")); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = filepath.Dir(path)
	for _, key := range []string{"SystemRoot", "WINDIR", "SystemDrive", "USERPROFILE", "TEMP", "TMP", "LOCALAPPDATA", "APPDATA", "ProgramData", "PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS", "OS"} {
		if v := os.Getenv(key); v != "" {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	cmd.Env = append(cmd.Env, "ORCA_USER_DATA_PATH="+profile, "PATH="+filepath.Join(os.Getenv("SystemRoot"), "System32"))
	hideWindow(cmd)
	return startPermittedCLI(cmd, permit)
}

func startCLIOutput(cmd *exec.Cmd) (cliWait, error) { return startPermittedCLI(cmd, nil) }
func startPermittedCLI(cmd *exec.Cmd, permit cliPermit) (cliWait, error) {
	// 启动器退出后，子进程可能仍持有 stdout。限制管道排空时间，保留 IPC 回包余量。
	// Allow a launched helper a bounded handoff window to close inherited
	// stdout. This is per-command and does not extend the RPC deadline.
	cmd.WaitDelay = 500 * time.Millisecond
	var out bytes.Buffer
	cmd.Stdout = &out
	if len(cmd.Args) >= 3 && cmd.Args[1] == "chat" && cmd.Args[2] == "rename" {
		return startRenameWithPermit(cmd, &out, permit)
	}
	if permit != nil {
		return nil, ErrUnverifiedOrcaPeer
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() ([]byte, error) { return waitCLIOutput(cmd, &out) }, nil
}

func officialCLI(ctx context.Context, args ...string) ([]byte, error) {
	wait, err := startOfficialCLI(ctx, nil, args...)
	if err != nil {
		return nil, err
	}
	return wait()
}

func cliStatus(ctx context.Context, run runCLI) (uint32, string, error) {
	var status struct {
		Target struct{ Kind string }
		App    struct {
			Running bool
			PID     uint32
		}
		Runtime struct {
			RuntimeID    string
			Reachable    bool
			Capabilities []string
		}
	}
	raw, err := run(ctx, "status", "--environment", "local", "--json")
	if err != nil {
		return 0, "", ErrUnavailable
	}
	var envelope struct{ Result json.RawMessage }
	if json.Unmarshal(raw, &envelope) != nil || json.Unmarshal(envelope.Result, &status) != nil ||
		!nativeID.MatchString(status.Runtime.RuntimeID) || cliResult(raw, status.Runtime.RuntimeID, &status) != nil ||
		status.Target.Kind != "local" || !status.App.Running || status.App.PID == 0 || !status.Runtime.Reachable {
		return 0, "", ErrUnverifiedOrcaPeer
	}
	if !slices.Contains(status.Runtime.Capabilities, "agent-session.structured.rename.v1") {
		return 0, "", ErrOrcaCapability
	}
	return status.App.PID, status.Runtime.RuntimeID, nil
}

func openOrdinaryCLI(ctx context.Context, profile string) (*authenticatedOrcaPipe, error) {
	path, err := officialPath(profile)
	if err != nil {
		return nil, err
	}
	cliInfo, err := signedOrcaFile(path)
	if err != nil {
		return nil, err
	}
	metadata := filepath.Join(profile, "orca-runtime.json")
	stamp, err := os.Lstat(metadata)
	if err != nil || !stamp.Mode().IsRegular() || !platform.UnredirectedPath(metadata, stamp) {
		return nil, ErrUnverifiedOrcaPeer
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pid, runtimeID, err := cliStatus(probe, officialCLI)
	if err != nil {
		return nil, err
	}
	process, entry, started, err := pinnedOrcaProcess(pid)
	if err != nil {
		return nil, err
	}
	if entry != ordinaryDesktopEntry {
		// 独立 Node 宿主仍使用完整的旧验证链，不在命令失败后切换写入方式。
		return openOrdinaryOrcaPipe(ctx, profile)
	}
	image, err := signedOrcaFile(process.Image)
	if err != nil || !desktopFileExisted(image, started) || image.ModTime().After(started) {
		return nil, ErrUnverifiedOrcaPeer
	}
	installation := filepath.Join(profile, "host-installation.json")
	identity, err := os.Lstat(installation)
	if err != nil {
		return nil, ErrUnverifiedOrcaPeer
	}
	var install struct{ InstallationID string }
	if readPinnedProfileJSON(profile, "host-installation.json", &install) != nil || !nativeID.MatchString(install.InstallationID) {
		return nil, ErrUnverifiedOrcaPeer
	}
	current := func() bool {
		if !process.Matches() || !platform.SamePath(filepath.Dir(orcaDatabase()), profile) {
			return false
		}
		for name, prior := range map[string]os.FileInfo{metadata: stamp, installation: identity, path: cliInfo, process.Image: image} {
			now, err := os.Lstat(name)
			if err != nil || !sameOrcaArtifact(prior, now) {
				return false
			}
		}
		return true
	}
	if !current() {
		return nil, ErrUnverifiedOrcaPeer
	}
	incarnation := engine.DigestTitle(strings.Join([]string{strings.ToLower(profile), install.InstallationID, runtimeID, fmt.Sprint(pid), started.UTC().Format(time.RFC3339Nano)}, "\x00"))
	return &authenticatedOrcaPipe{source: orcaSource{RuntimeID: runtimeID, SourceID: install.InstallationID}, startedAt: started.UnixMilli(), incarnation: incarnation, current: current, cli: &ordinaryCLI{run: officialCLI, start: startOfficialCLI}}, nil
}
