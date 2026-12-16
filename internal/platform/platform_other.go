//go:build !windows

package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func HideProcess(cmd *exec.Cmd) {}

func HasSingleFileLink(file *os.File) bool {
	info, err := file.Stat()
	if err != nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}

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
