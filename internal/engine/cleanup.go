package engine

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/platform"
)

func cleanupExecDirs(dataDir string, now time.Time) error {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return err
	}
	prefixes := []string{"codex-exec-", "claude-exec-", "subscription-catalog-"}
	for _, entry := range entries {
		name := entry.Name()
		matched := false
		for _, p := range prefixes {
			if strings.HasPrefix(name, p) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		path := filepath.Join(dataDir, name)
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || !platform.UnredirectedPath(path, info) {
			continue
		}
		if now.Sub(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(path)
		}
	}
	return nil
}
