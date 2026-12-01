package pluginmgr

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCleanupOrphanPackagesWhitelistAndAge(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-25 * time.Hour)
	state := registry{Items: map[string]record{"active": {release: release{Dir: "pkg-20260101-2"}}}}
	for _, name := range []string{"pkg-20260101-1", "pkg-20260101-2"} {
		p := filepath.Join(root, name)
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	fresh := filepath.Join(root, "pkg-20260101-3")
	if err := os.Mkdir(fresh, 0700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "other")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	if err := cleanOrphanPackages(root, state, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "pkg-20260101-1")); !os.IsNotExist(err) {
		t.Fatal("orphan retained")
	}
	for _, name := range []string{"pkg-20260101-2", "pkg-20260101-3", "other"} {
		if _, err := os.Lstat(filepath.Join(root, name)); err != nil {
			t.Fatalf("%s removed: %v", name, err)
		}
	}
	link := filepath.Join(root, "pkg-20260101-4")
	if err := os.Symlink(fresh, link); err == nil {
		if err := cleanOrphanPackages(root, state, time.Now().Add(48*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(link); err != nil {
			t.Fatal("symlink removed")
		}
	}
}
