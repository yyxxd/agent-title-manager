package pluginmgr

import (
	"os"
	"path/filepath"
	"regexp"
	"time"
)

var orphanPackageName = regexp.MustCompile(`^pkg-[0-9]{8}-[0-9]+$`)

func cleanOrphanPackages(parent string, state registry, now time.Time) error {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	active := map[string]bool{}
	for _, item := range state.Items {
		if item.Dir != "" {
			active[item.Dir] = true
		}
	}
	for _, entry := range entries {
		if !orphanPackageName.MatchString(entry.Name()) || active[entry.Name()] || !entry.IsDir() {
			continue
		}
		path := filepath.Join(parent, entry.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if now.Sub(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(path)
		}
	}
	return nil
}
