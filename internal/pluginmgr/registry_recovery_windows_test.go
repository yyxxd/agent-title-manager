package pluginmgr

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestRegistryRecoveryCanonicalGuard(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "Long recovery source")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "Long transcript name.jsonl")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	h, p, err := registryRecoveryInput(home, path)
	if err != nil || !strings.EqualFold(filepath.Dir(p), h) {
		t.Fatalf("canonical recovery rejected: %v", err)
	}
	if _, _, err := registryRecoveryInput(t.TempDir(), path); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("outside profile accepted: %v", err)
	}
	t.Run("8.3", func(t *testing.T) {
		ptr, err := windows.UTF16PtrFromString(p)
		if err != nil {
			t.Fatal(err)
		}
		buffer := make([]uint16, 32768)
		size, err := windows.GetShortPathName(ptr, &buffer[0], uint32(len(buffer)))
		if err != nil || size == 0 || size >= uint32(len(buffer)) {
			t.Skip("NTFS short names unavailable")
		}
		short := windows.UTF16ToString(buffer[:size])
		if strings.EqualFold(short, p) {
			t.Skip("volume does not assign an alias to this fixture")
		}
		shortHome, shortFile, err := registryRecoveryInput(filepath.Dir(short), short)
		if err != nil || !strings.EqualFold(shortHome, h) || !strings.EqualFold(shortFile, p) ||
			registryPathScope(short) != registryPathScope(p) || registryPathScope(filepath.Dir(short)) != registryPathScope(h) {
			t.Fatalf("short spelling differs from canonical recovery identity: %v", err)
		}
	})
	link := filepath.Join(home, "hardlink.jsonl")
	if err := os.Link(p, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := registryRecoveryInput(home, link); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("hard link accepted: %v", err)
	}
}
