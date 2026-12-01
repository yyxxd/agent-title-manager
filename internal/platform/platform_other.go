//go:build !windows

package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func HideProcess(cmd *exec.Cmd) {}

func UnredirectedPath(path string, info os.FileInfo) bool {
	if info == nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	return err == nil && SamePath(path, resolved)
}

func SamePath(a, b string) bool {
	return filepath.Clean(filepath.FromSlash(strings.ReplaceAll(a, "\\", "/"))) == filepath.Clean(filepath.FromSlash(strings.ReplaceAll(b, "\\", "/")))
}
