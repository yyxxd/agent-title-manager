package canary

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/yyxxd/agent-title-manager/internal/platform"
)

type NativeAdapter struct {
	Directory, Node, Codex, AGYAddress, AGYSecretFile string
	AGYProcess                                        platform.LocalProcess
}

func (c Config) NativeHome() string {
	switch c.Target.Agent {
	case "pi":
		return os.Getenv("PI_CODING_AGENT_DIR")
	case "codex":
		return os.Getenv("CODEX_HOME")
	case "claude":
		return os.Getenv("CLAUDE_CONFIG_DIR")
	case "antigravity":
		return os.Getenv("ANTIGRAVITY_DATA_DIR")
	}
	return ""
}

func (c Config) AllowsNativeSession() bool {
	project, home, file := c.Target.ProjectDir, c.NativeHome(), c.NativeWriteFile
	if !within(filepath.Join(c.Root, "projects"), project) || !c.allowsDirectory(project) ||
		!c.allowsDirectory(home) || !c.Allows(file) || !strings.EqualFold(filepath.Ext(file), ".jsonl") {
		return false
	}
	id, scopePath := c.Target.NativeID, home
	switch c.Target.Agent {
	case "pi", "codex":
		if !within(filepath.Join(home, "sessions"), file) || !strings.HasSuffix(filepath.Base(file), "_"+id+".jsonl") &&
			!(c.Target.Agent == "codex" && strings.HasSuffix(filepath.Base(file), "-"+id+".jsonl")) {
			return false
		}
		if c.Target.Agent == "pi" {
			scopePath = file
		}
	case "claude":
		if !within(filepath.Join(home, "projects"), file) || filepath.Base(file) != id+".jsonl" {
			return false
		}
	case "antigravity":
		logs := filepath.Join(home, "brain", id, ".system_generated", "logs")
		if !platform.SamePath(file, filepath.Join(logs, "transcript.jsonl")) {
			return false
		}
	default:
		return false
	}
	canonical, err := filepath.EvalSymlinks(scopePath)
	if err != nil {
		return false
	}
	digest := sha256.Sum256([]byte(strings.ToLower(canonical)))
	return c.Target.NativeScope == hex.EncodeToString(digest[:])
}

func (c Config) allowsDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && c.Allows(path)
}

func (c Config) AllowsNativeAdapter() bool {
	a := c.NativeAdapter
	if c.Target.Agent == "pi" {
		return a == (NativeAdapter{})
	}
	if !c.allowsDirectory(a.Directory) || !c.allowsExecutable(a.Node) {
		return false
	}
	var modules []string
	switch c.Target.Agent {
	case "codex":
		if !c.allowsExecutable(a.Codex) {
			return false
		}
		modules = []string{"app-server.mjs"}
	case "claude":
		modules = []string{"transcript.mjs", "client.mjs"}
	case "antigravity":
		if !c.Allows(a.AGYSecretFile) || !privateRoot(a.AGYSecretFile) ||
			!c.allowsExecutable(a.AGYProcess.Image) || !platform.LocalTCPProcess(a.AGYAddress, a.AGYProcess) {
			return false
		}
		modules = []string{"transcript.mjs", "annotations.mjs", "paths.mjs", "summaries.mjs", "diagnostics.mjs", "client.mjs"}
	default:
		return false
	}
	for _, module := range modules {
		file := filepath.Join(a.Directory, module)
		info, err := os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() || !c.Allows(file) {
			return false
		}
	}
	return true
}

func (c Config) allowsExecutable(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && strings.EqualFold(filepath.Ext(path), ".exe") && c.Allows(path)
}

func (c Config) AGYSecret() ([]byte, error) {
	if !c.AllowsNativeAdapter() || c.Target.Agent != "antigravity" {
		return nil, errConfig
	}
	return fileBytes(c.NativeAdapter.AGYSecretFile)
}
