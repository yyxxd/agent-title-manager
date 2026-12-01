package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCleanupExecDirsWhitelistAndAge(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-25 * time.Hour)
	for _, name := range []string{"codex-exec-old", "claude-exec-old", "subscription-catalog-old"} {
		p := filepath.Join(root, name)
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	fresh := filepath.Join(root, "codex-exec-fresh")
	if err := os.Mkdir(fresh, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "codex-exec-file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cleanupExecDirs(root, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex-exec-old", "claude-exec-old", "subscription-catalog-old"} {
		if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("%s retained", name)
		}
	}
	for _, name := range []string{"codex-exec-fresh", "codex-exec-file"} {
		if _, err := os.Lstat(filepath.Join(root, name)); err != nil {
			t.Fatalf("%s removed: %v", name, err)
		}
	}
	link := filepath.Join(root, "codex-exec-link")
	if err := os.Symlink(fresh, link); err == nil {
		if err := cleanupExecDirs(root, time.Now().Add(48*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(link); err != nil {
			t.Fatal("symlink removed")
		}
	}
}
