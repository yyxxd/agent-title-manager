package pluginmgr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/platform"
)

// ReadPiTitle mirrors Pi's session manager: the latest session_info entry in
// file order supplies the name, including an explicit empty name.
func ReadPiTitle(ctx context.Context, id, handle string) (string, error) {
	host, err := resolveHost("pi")
	if err != nil {
		return "", err
	}
	return ReadPiTitleAt(ctx, id, handle, host.dir)
}

func ReadPiTitleAt(ctx context.Context, id, handle, account string) (string, error) {
	return readPiTitleAt(ctx, id, handle, account, "", 0)
}

func ReadCanaryPiTitle(ctx context.Context, id, handle, account, project string, createdAfter int64) (string, error) {
	if !filepath.IsAbs(project) || createdAfter <= 0 {
		return "", ErrNativePending
	}
	return readPiTitleAt(ctx, id, handle, account, project, createdAfter)
}

func readPiTitleAt(ctx context.Context, id, handle, account, project string, createdAfter int64) (string, error) {
	file, err := openPiSessionAt(ctx, id, handle, account)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	header, err := readPiHeader(file)
	if err != nil || header.Version != 3 || header.ID != id || header.Type != "session" {
		return "", ErrNativePending
	}
	if project != "" {
		var cwd string
		var created time.Time
		if info.Size() > 16<<20 || !platform.HasSingleFileLink(file) || json.Unmarshal(header.CWD, &cwd) != nil ||
			!filepath.IsAbs(cwd) || !platform.SamePath(project, cwd) || json.Unmarshal(header.Timestamp, &created) != nil ||
			created.IsZero() || created.UnixMilli() < createdAfter || created.After(time.Now()) {
			return "", ErrNativePending
		}
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], info.Size()-1); err != nil || last[0] != '\n' {
		return "", ErrNativePending
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	scanner := bufio.NewScanner(io.LimitReader(file, info.Size()))
	scanner.Buffer(make([]byte, 32<<10), 8<<20)
	title := ""
	for scanner.Scan() {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var entry struct {
			Type string
			Name *string
		}
		if json.Unmarshal(line, &entry) != nil || entry.Type == "" {
			return "", ErrNativePending
		}
		if entry.Type == "session_info" {
			if entry.Name == nil {
				return "", ErrNativePending
			}
			title = strings.TrimSpace(*entry.Name)
		}
	}
	after, err := file.Stat()
	if scanner.Err() != nil || err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) || ctx.Err() != nil {
		return "", ErrNativePending
	}
	return title, nil
}

func readPiHeader(file *os.File) (piHeader, error) {
	var header piHeader
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return header, err
	}
	wire, err := readFirstLine(file)
	if err != nil {
		return header, err
	}
	return header, json.Unmarshal(wire, &header)
}

type piHeader struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Version   int             `json:"version"`
	CWD       json.RawMessage `json:"cwd"`
	Timestamp json.RawMessage `json:"timestamp"`
}

var piSessionID = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

func (m *Manager) ValidateNativeHandle(ctx context.Context, agent, id, handle string) bool {
	if agent != "pi" {
		return id == handle
	}
	file, err := openPiSession(ctx, id, handle)
	if err != nil {
		return false
	}
	return file.Close() == nil
}

func openPiSession(ctx context.Context, id, handle string) (*os.File, error) {
	host, err := resolveHost("pi")
	if err != nil {
		return nil, err
	}
	return openPiSessionAt(ctx, id, handle, host.dir)
}

func (m *Manager) ValidatePiAt(ctx context.Context, id, handle, account string) bool {
	file, err := openPiSessionAt(ctx, id, handle, account)
	if err != nil {
		return false
	}
	defer file.Close()
	header, err := readPiHeader(file)
	return err == nil && header.Version == 3
}

func openPiSessionAt(ctx context.Context, id, handle, account string) (*os.File, error) {
	if ctx.Err() != nil || !piSessionID.MatchString(id) || !filepath.IsAbs(handle) ||
		!filepath.IsAbs(account) || !strings.HasSuffix(filepath.Base(handle), "_"+id+".jsonl") {
		return nil, ErrNativePending
	}
	sessionRoot := filepath.Join(account, "sessions")
	rel, err := filepath.Rel(sessionRoot, handle)
	if err != nil || !filepath.IsAbs(sessionRoot) || !filepath.IsLocal(rel) {
		return nil, ErrNativePending
	}
	if info, err := os.Lstat(sessionRoot); err != nil || !info.IsDir() || !platform.UnredirectedPath(sessionRoot, info) {
		return nil, ErrNativePending
	}
	root, err := os.OpenRoot(sessionRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() || !platform.UnredirectedPath(handle, info) {
		return nil, ErrNativePending
	}
	file, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		file.Close()
		return nil, ErrNativePending
	}
	header, err := readPiHeader(file)
	if err != nil || header.Type != "session" || header.ID != id {
		file.Close()
		return nil, ErrNativePending
	}
	return file, nil
}

func locatePiTitleSession(ctx context.Context, id string) (string, error) {
	if !piSessionID.MatchString(id) {
		return "", ErrNativePending
	}
	host, err := resolveHost("pi")
	if err != nil {
		return "", err
	}
	dir := filepath.Join(host.dir, "sessions")
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", ErrNativePending
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return "", ErrNativePending
	}
	var found string
	accept := func(group string, file fs.DirEntry) bool {
		if !strings.HasSuffix(file.Name(), "_"+id+".jsonl") {
			return true
		}
		if found != "" || !file.Type().IsRegular() {
			return false
		}
		found = filepath.Join(dir, group, file.Name())
		return true
	}
	for _, entry := range entries {
		if ctx.Err() != nil || !accept("", entry) {
			return "", ErrNativePending
		}
		if !entry.IsDir() {
			continue
		}
		files, err := fs.ReadDir(root.FS(), entry.Name())
		if err != nil {
			return "", ErrNativePending
		}
		for _, file := range files {
			if !accept(entry.Name(), file) {
				return "", ErrNativePending
			}
		}
	}
	if found == "" {
		return "", ErrNativePending
	}
	return found, nil
}

func readFirstLine(file *os.File) ([]byte, error) {
	return bufio.NewReader(io.LimitReader(file, 64<<10)).ReadBytes('\n')
}
