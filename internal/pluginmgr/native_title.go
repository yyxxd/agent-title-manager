package pluginmgr

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

//go:embed read-native-title.mjs
var nativeTitleScript string

//go:embed read-canary-title.mjs
var canaryTitleScript string

type CanaryNativeReader struct {
	Agent, ID, Directory, Home, Transcript, Project, Codex, AGYAddress string
	CreatedAfter                                                       int64
}

func (r CanaryNativeReader) Read(ctx context.Context, node string, secret []byte) (string, error) {
	request, err := json.Marshal(struct {
		CanaryNativeReader
		Secret string
	}{r, string(secret)})
	if err != nil {
		return "", err
	}
	defer clear(request)
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "--input-type=module", "-e", canaryTitleScript)
	hideProcess(cmd)
	cmd.Dir = r.Project
	cmd.Stdin = bytes.NewReader(request)
	cmd.Env = withoutNodeInjection(cmd.Environ())
	return nativeTitleResult(cmd)
}

var ErrNativePending = errors.New("暂时无法读取原生会话标题")

func (m *Manager) ReadNativeTitle(ctx context.Context, agent, sessionID, handle string) (string, error) {
	return m.ReadNativeTitleInScope(ctx, agent, sessionID, handle, "")
}

func (m *Manager) ReadNativeTitleInScope(ctx context.Context, agent, sessionID, handle, scope string) (string, error) {
	enabled, err := m.Enabled(ctx, agent)
	if err != nil {
		return "", err
	}
	if !enabled {
		return "", ErrNativePending
	}
	if agent == "pi" {
		if handle == "" {
			handle, err = locatePiTitleSession(ctx, sessionID)
			if err != nil {
				return "", err
			}
		}
		if scope != "" {
			canonical, err := filepath.EvalSymlinks(handle)
			if err != nil {
				return "", ErrNativePending
			}
			if runtime.GOOS == "windows" {
				canonical = strings.ToLower(canonical)
			}
			hash := sha256.Sum256([]byte(canonical))
			if hex.EncodeToString(hash[:]) != scope {
				return "", ErrNativePending
			}
		}
		return ReadPiTitle(ctx, sessionID, handle)
	}
	if agent != "codex" && agent != "claude" && agent != "antigravity" {
		return "", ErrNativePending
	}
	if agent == "antigravity" && handle != "" && sessionID != handle {
		return "", ErrNativePending
	}
	state, err := m.load()
	if err != nil {
		return "", err
	}
	r := state.Items[agent]
	if !r.Enabled || r.Dir == "" || r.Manifest.ID != agent || state.Pending != nil && state.Pending.ID == agent {
		return "", ErrNativePending
	}
	node, err := m.findExecutable("node.exe", true)
	if err != nil {
		return "", err
	}
	h, err := resolveHost(agent)
	if err != nil {
		return "", err
	}
	return adapterTitle(ctx, node, agent, sessionID, m.packageDir(r.release), h.dir, "", scope)
}

func (m *Manager) ReadNativeTitleAt(ctx context.Context, agent, id, root string) (string, error) {
	return m.readNativeTitleAt(ctx, agent, id, root, "")
}

func (m *Manager) ReadAntigravityTitleAt(ctx context.Context, id, titleRoot, transcriptRoot string) (string, error) {
	if !filepath.IsAbs(transcriptRoot) {
		return "", ErrNativePending
	}
	return m.readNativeTitleAt(ctx, "antigravity", id, titleRoot, transcriptRoot)
}

func (m *Manager) readNativeTitleAt(ctx context.Context, agent, id, root, transcriptRoot string) (string, error) {
	if !filepath.IsAbs(root) || (agent != "codex" && agent != "claude" && agent != "antigravity") {
		return "", ErrNativePending
	}
	dir, err := m.observerPackage(ctx, agent)
	if err != nil {
		return "", err
	}
	if dir == "" {
		return "", ErrNativePending
	}
	node, err := m.findExecutable("node.exe", true)
	if err != nil {
		return "", err
	}
	return adapterTitle(ctx, node, agent, id, dir, "", root, "", transcriptRoot)
}

type SettledNativeTitle struct {
	Title, Revision, RoundContent string
	CompletedAt                   int64
}

func (m *Manager) ReadSettledTitleAt(ctx context.Context, agent, id, root, transcriptRoot string) (SettledNativeTitle, error) {
	if (agent != "codex" && agent != "claude" && agent != "antigravity") || !filepath.IsAbs(root) ||
		agent == "antigravity" && !filepath.IsAbs(transcriptRoot) {
		return SettledNativeTitle{}, ErrNativePending
	}
	dir, err := m.observerPackage(ctx, agent)
	if err != nil || dir == "" {
		return SettledNativeTitle{}, ErrNativePending
	}
	node, err := m.findExecutable("node.exe", true)
	if err != nil {
		return SettledNativeTitle{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := nativeTitleCommand(ctx, node, agent, id, dir, "", root, "", transcriptRoot, "evidence")
	return readNativeTitleResult(cmd)
}

func adapterTitle(ctx context.Context, node, agent, sessionID, adapterDir, hostDir string, scope ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	return nativeTitleResult(nativeTitleCommand(ctx, node, agent, sessionID, adapterDir, hostDir, scope...))
}

func nativeTitleCommand(ctx context.Context, node, agent, sessionID, adapterDir, hostDir string, scope ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, node, append([]string{"--input-type=module", "-e", nativeTitleScript, agent, sessionID, adapterDir, hostDir}, scope...)...)
	hideProcess(cmd)
	cmd.Env = withoutNodeInjection(cmd.Environ())
	return cmd
}

func nativeTitleResult(cmd *exec.Cmd) (string, error) {
	result, err := readNativeTitleResult(cmd)
	return result.Title, err
}

func readNativeTitleResult(cmd *exec.Cmd) (SettledNativeTitle, error) {
	wire, err := cmd.Output()
	if err != nil {
		return SettledNativeTitle{}, ErrNativePending
	}
	var reply struct {
		Title *string `json:"title"`
		SettledNativeTitle
	}
	if len(wire) > 8192 || !utf8.Valid(wire) || json.Unmarshal(wire, &reply) != nil || reply.Title == nil ||
		len(*reply.Title) > 2048 || !utf8.ValidString(*reply.Title) || strings.IndexFunc(*reply.Title, unicode.IsControl) >= 0 {
		return SettledNativeTitle{}, errors.New("原生适配器未返回已核验标题")
	}
	reply.SettledNativeTitle.Title = *reply.Title
	return reply.SettledNativeTitle, nil
}

func withoutNodeInjection(env []string) []string {
	out := env[:0]
	for _, item := range env {
		name, _, _ := strings.Cut(item, "=")
		if !strings.EqualFold(name, "NODE_OPTIONS") && !strings.EqualFold(name, "NODE_PATH") {
			out = append(out, item)
		}
	}
	return out
}
