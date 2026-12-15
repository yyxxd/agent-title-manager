package pluginmgr

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yyxxd/agent-title-manager/internal/platform"
)

//go:embed registry-recovery.mjs
var registryRecoveryScript string
var ErrRegistryTranscriptFormat = errors.New("会话正文格式未通过核验")

func (m *Manager) RecoverRegistryItem(ctx context.Context, root NativeRegistryRoot, item NativeRegistryItem, startedAt int64, token string) (bool, error) {
	dir, err := m.observerPackage(ctx, root.Agent)
	if err != nil || dir == "" {
		return false, err
	}
	if item.Path == "" {
		return false, errors.New("缺少已核验的记录文件")
	}
	home, path, err := registryRecoveryInput(root.Home, item.Path)
	if err != nil {
		return false, err
	}
	cmd, err := m.NodeCommand(ctx, "--input-type=module", "-e", registryRecoveryScript, dir, root.Agent, home,
		item.SessionID, path, strconv.FormatInt(startedAt, 10), token)
	if err != nil {
		return false, err
	}
	env := cmd.Env[:0]
	for _, raw := range cmd.Env {
		key, _, _ := strings.Cut(raw, "=")
		key = strings.ToUpper(key)
		if strings.HasPrefix(key, "ORCA_") || strings.HasPrefix(key, "ANTIGRAVITY_LS_") || key == "ANTIGRAVITY_CSRF_TOKEN" ||
			key == "CODEX_HOME" || key == "CLAUDE_CONFIG_DIR" || key == "PI_CODING_AGENT_DIR" || key == "GEMINI_HOME" {
			continue
		}
		env = append(env, raw)
	}
	cmd.Env = env
	if root.Agent == "codex" {
		cmd.Env = append(cmd.Env, "CODEX_HOME="+home)
	}
	if item.OrcaID != "" {
		cmd.Env = append(cmd.Env, "ORCA_AGENT_SESSION_ID="+item.OrcaID)
	}
	output, err := cmd.Output()
	if err != nil {
		return false, err
	}
	var result struct {
		Done  bool
		Issue string
	}
	err = json.Unmarshal(output, &result)
	if err == nil && result.Issue == "format_changed" {
		return false, ErrRegistryTranscriptFormat
	}
	return result.Done, err
}

// Pass the verified long spelling without accepting symlinks, junctions,
// hard-linked transcripts, or paths outside the owning profile.
func registryRecoveryInput(home, path string) (string, string, error) {
	for _, name := range []string{home, path} {
		if !filepath.IsAbs(name) || strings.HasPrefix(filepath.ToSlash(name), "//") {
			return "", "", os.ErrPermission
		}
	}
	root, err := os.Lstat(home)
	if err != nil || !root.IsDir() || !platform.UnredirectedPath(home, root) {
		return "", "", os.ErrPermission
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !platform.UnredirectedPath(path, info) {
		return "", "", os.ErrPermission
	}
	h, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", "", err
	}
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", err
	}
	rel, err := filepath.Rel(h, p)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return "", "", os.ErrPermission
	}
	f, err := os.Open(p)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || !platform.HasSingleFileLink(f) {
		return "", "", os.ErrPermission
	}
	return h, p, nil
}

func RegistryRecoveryFile(agent, id, account, file string) (NativeRegistryRoot, string, error) {
	if !piSessionID.MatchString(id) {
		return NativeRegistryRoot{}, "", ErrNativePending
	}
	if agent == "pi" {
		host, err := resolveHost("pi")
		if err != nil {
			return NativeRegistryRoot{}, "", err
		}
		if account == "" {
			account = host.dir
		}
		return NativeRegistryRoot{agent, account, filepath.Join(account, "sessions")}, file, nil
	}
	if agent != "claude" || !filepath.IsAbs(account) {
		return NativeRegistryRoot{}, "", ErrNativePending
	}
	dir := filepath.Join(account, "projects")
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !platform.UnredirectedPath(dir, info) {
		return NativeRegistryRoot{}, "", ErrNativePending
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return NativeRegistryRoot{}, "", err
	}
	var found string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		parent := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(parent)
		if err != nil || !platform.UnredirectedPath(parent, info) {
			continue
		}
		path := filepath.Join(parent, id+".jsonl")
		info, err = os.Lstat(path)
		if err == nil && info.Mode().IsRegular() && platform.UnredirectedPath(path, info) {
			if found != "" {
				return NativeRegistryRoot{}, "", ErrNativePending
			}
			found = path
		}
	}
	if found == "" {
		return NativeRegistryRoot{}, "", ErrNativePending
	}
	return NativeRegistryRoot{agent, account, dir}, found, nil
}
