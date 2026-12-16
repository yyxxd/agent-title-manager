package pluginmgr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/platform"
)

type NativeRegistryRoot struct {
	Agent, Home, Path string
}

func NativeRegistryRoots() []NativeRegistryRoot {
	var roots []NativeRegistryRoot
	for _, agent := range []string{"codex", "claude", "pi"} {
		h, err := resolveHost(agent)
		if err != nil {
			roots = append(roots, NativeRegistryRoot{Agent: agent})
			continue
		}
		dir := "sessions"
		if agent == "claude" {
			dir = "projects"
		}
		if agent == "codex" {
			dir = "."
		}
		roots = append(roots, NativeRegistryRoot{agent, h.dir, filepath.Join(h.dir, dir)})
	}
	home, _ := os.UserHomeDir()
	cli := os.Getenv("ANTIGRAVITY_DATA_DIR")
	if cli == "" && home != "" {
		cli = filepath.Join(home, ".gemini", "antigravity-cli")
	}
	for _, dir := range []string{cli, filepath.Join(home, ".gemini", "antigravity")} {
		roots = append(roots, NativeRegistryRoot{"antigravity", dir, filepath.Join(dir, "brain")})
	}
	return roots
}

func registryPathScope(path string) string {
	path = filepath.Clean(path)
	if info, err := os.Lstat(path); err == nil && platform.UnredirectedPath(path, info) {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
	}
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	hash := sha256.Sum256([]byte(path))
	return hex.EncodeToString(hash[:])
}

func (r NativeRegistryRoot) Scope() string {
	scope := r.Home
	if !filepath.IsAbs(scope) {
		scope = "unconfigured-" + r.Agent
	}
	return registryPathScope(scope)
}

type NativeRegistryItem struct {
	SessionID, NativeID, NativeScope, Revision, State, Reason, Path, OrcaID string
	Historical, Verified                                                    bool
	ObservedAt                                                              int64
}

type NativeRegistryScanner struct {
	Root      NativeRegistryRoot
	AllowFile func(string) bool
	seen      map[string]registryFileCache
}

type registryFileCache struct {
	info os.FileInfo
	item NativeRegistryItem
}

var errRegistryPageFull = errors.New("registry page full")

func (r NativeRegistryRoot) ReadPage(ctx context.Context, after string, startedAt int64) ([]NativeRegistryItem, string, error) {
	return (&NativeRegistryScanner{Root: r}).ReadPage(ctx, after, startedAt)
}

func (scanner *NativeRegistryScanner) ReadPage(ctx context.Context, after string, startedAt int64) ([]NativeRegistryItem, string, error) {
	r := scanner.Root
	if scanner.seen == nil {
		scanner.seen = make(map[string]registryFileCache)
	}
	if !filepath.IsAbs(r.Path) || strings.HasPrefix(r.Path, `\\`) || strings.HasPrefix(r.Path, "//") {
		return nil, "", os.ErrPermission
	}
	info, err := os.Lstat(r.Path)
	if err != nil || !info.IsDir() || !platform.UnredirectedPath(r.Path, info) {
		if err == nil {
			err = os.ErrPermission
		}
		return nil, "", err
	}
	root, err := os.OpenRoot(r.Path)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	var items []NativeRegistryItem
	next, visited := "", 0
	err = fs.WalkDir(root.FS(), ".", func(rel string, entry fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if r.Agent == "codex" && rel != "." && rel != "sessions" && rel != "archived_sessions" &&
				!strings.HasPrefix(rel, "sessions/") && !strings.HasPrefix(rel, "archived_sessions/") {
				return fs.SkipDir
			}
			if (r.Agent == "claude" || r.Agent == "pi") && strings.Contains(rel, "/") {
				return fs.SkipDir
			}
			if rel != "." && after >= rel && !strings.HasPrefix(after, rel+"/") {
				return fs.SkipDir
			}
			path := filepath.Join(r.Path, filepath.FromSlash(rel))
			info, err := os.Lstat(path)
			if err != nil || !platform.UnredirectedPath(path, info) {
				return fs.SkipDir
			}
			if r.Agent == "antigravity" && piSessionID.MatchString(rel) && rel > after {
				transcript := filepath.Join(path, ".system_generated", "logs", "transcript.jsonl")
				if _, err := os.Lstat(transcript); errors.Is(err, os.ErrNotExist) {
					items = append(items, NativeRegistryItem{SessionID: rel, State: "awaiting_content", Reason: "content_pending",
						ObservedAt: time.Now().UnixMilli(), Historical: info.ModTime().UnixMilli() < startedAt})
					if len(items) >= 24 {
						next = rel
						return errRegistryPageFull
					}
				}
			}
			return nil
		}
		if rel <= after {
			return nil
		}
		if r.Agent == "codex" && !strings.Contains(rel, "/") {
			return nil
		}
		next, visited = rel, visited+1
		path := filepath.Join(r.Path, filepath.FromSlash(rel))
		if id := registryFilenameID(r.Agent, rel); id != "" {
			item := scanner.readRegistryItem(root, rel, path, id, startedAt)
			items = append(items, item)
		}
		if len(items) >= 24 || visited >= 192 {
			return errRegistryPageFull
		}
		return nil
	})
	if errors.Is(err, errRegistryPageFull) {
		return items, next, nil
	}
	return items, "", err
}

func registryFilenameID(agent, rel string) string {
	parts := strings.Split(rel, "/")
	name := filepath.Base(rel)
	switch agent {
	case "antigravity":
		if len(parts) == 4 && strings.Join(parts[1:], "/") == ".system_generated/logs/transcript.jsonl" &&
			piSessionID.MatchString(parts[0]) {
			return parts[0]
		}
	case "claude":
		id := strings.TrimSuffix(name, ".jsonl")
		if len(parts) == 2 && name == id+".jsonl" && piSessionID.MatchString(id) {
			return id
		}
	case "codex", "pi":
		if len(name) >= 43 && strings.HasSuffix(name, ".jsonl") {
			id := name[len(name)-42 : len(name)-6]
			if piSessionID.MatchString(id) {
				return id
			}
		}
	}
	return ""
}

func (scanner *NativeRegistryScanner) readRegistryItem(root *os.Root, rel, path, id string, startedAt int64) NativeRegistryItem {
	r := scanner.Root
	p := NativeRegistryItem{SessionID: id, State: "identity_unverified", Reason: "path_unverified", Historical: true}
	if scanner.AllowFile != nil && !scanner.AllowFile(path) {
		return p
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || !platform.UnredirectedPath(path, before) {
		return p
	}
	p.ObservedAt = time.Now().UnixMilli()
	p.Historical = before.ModTime().UnixMilli() < startedAt || strings.HasPrefix(rel, "archived_sessions/")
	if prev, found := scanner.seen[rel]; found && os.SameFile(prev.info, before) &&
		prev.info.Size() == before.Size() && prev.info.ModTime().Equal(before.ModTime()) {
		item := prev.item
		item.ObservedAt, item.Historical = p.ObservedAt, p.Historical
		return item
	}
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return p
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(before, info) {
		return p
	}
	p.State, p.Reason = "awaiting_content", "content_pending"
	record, turn, err := readRegistryContent(r.Agent, id, f, info.Size())
	if err != nil {
		p.State, p.Reason = "format_error", "format_changed"
		return p
	}
	if !record {
		return p
	}
	after, err := f.Stat()
	if err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return p
	}
	p.NativeID, p.NativeScope, p.Verified = id, registryPathScope(r.Home), true
	if r.Agent == "pi" {
		p.NativeScope = registryPathScope(path)
	}
	if turn.state != "" {
		p.Revision, p.State, p.Reason = turn.revision, turn.state, turn.reason
	}
	p.Path = path
	if len(scanner.seen) >= 4096 {
		clear(scanner.seen)
	}
	scanner.seen[rel] = registryFileCache{info: before, item: p}
	return p
}
