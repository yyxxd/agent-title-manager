package canary

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/yyxxd/agent-title-manager/internal/platform"
)

func (c Config) RealSources() bool { return c.Mode == "observe-real" || c.Mode == "allow-live" }

func (c Config) validateReadSources() error {
	if len(c.ReadRoots) == 0 || len(c.ReadRoots) > 24 {
		return errConfig
	}
	for _, root := range c.ReadRoots {
		info, err := os.Lstat(root)
		if !localPath(root) || root == filepath.VolumeName(root)+`\` ||
			err != nil || !info.IsDir() || !safeLocalObject(root) {
			return errConfig
		}
	}
	if c.OrcaSnapshot != "" && (!c.Allows(c.OrcaSnapshot) || filepath.Base(c.OrcaSnapshot) != "agent-session-domain.db") {
		return errConfig
	}
	return nil
}

func (c Config) AllowsRead(path string) bool {
	if !localPath(path) {
		return false
	}
	if c.Allows(path) {
		return true
	}
	for _, root := range c.ReadRoots {
		if (platform.SamePath(root, path) || within(root, path)) && safeLocalObject(path) {
			return true
		}
	}
	return false
}

func (c Config) validPiWriteFile() bool {
	path := c.NativeWriteFile
	home := os.Getenv("PI_CODING_AGENT_DIR")
	if c.Target.Agent != "pi" || c.Target.Entry != "native" || !c.Allows(home) || !c.Allows(path) ||
		!within(filepath.Join(home, "sessions"), path) || !strings.EqualFold(filepath.Ext(path), ".jsonl") {
		return false
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	digest := sha256.Sum256([]byte(strings.ToLower(canonical)))
	return c.Target.NativeScope == hex.EncodeToString(digest[:])
}

func (c Config) AllowsNativeSession() bool {
	project := c.Target.ProjectDir
	if !c.validPiWriteFile() || !within(filepath.Join(c.Root, "projects"), project) || !c.Allows(project) {
		return false
	}
	info, err := os.Stat(project)
	return err == nil && info.IsDir()
}

// OrcaReadSnapshot permits SQLite to open only private snapshot files. The
// profile identity and host account roots are checked separately.
func (c Config) OrcaReadSnapshot() (string, error) {
	path := c.OrcaSnapshot
	if path == "" || !c.Allows(path) {
		return "", errConfig
	}
	bot := filepath.Join(filepath.Dir(path), "orchestration.db")
	if !c.Allows(bot) {
		return "", errConfig
	}
	for _, base := range []string{path, bot} {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			file := base + suffix
			if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) && !c.Allows(file) {
				return "", errConfig
			}
		}
	}
	return path, nil
}
