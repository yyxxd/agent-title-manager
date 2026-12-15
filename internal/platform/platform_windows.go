//go:build windows

package platform

import (
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func HideProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

func HasSingleFileLink(file *os.File) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info) == nil && info.NumberOfLinks == 1
}

func UnredirectedPath(path string, info os.FileInfo) bool {
	for current := path; ; {
		attr, ok := info.Sys().(*syscall.Win32FileAttributeData)
		if !ok || attr.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return false
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		var err error
		info, err = os.Lstat(parent)
		if err != nil {
			return false
		}
		current = parent
	}
	resolved, err := filepath.EvalSymlinks(path)
	return err == nil && SamePath(path, resolved)
}

func SamePath(a, b string) bool {
	a = filepath.Clean(filepath.FromSlash(strings.ReplaceAll(a, "\\", "/")))
	b = filepath.Clean(filepath.FromSlash(strings.ReplaceAll(b, "\\", "/")))
	if strings.EqualFold(a, b) {
		return true
	}
	la, ea := longPath(a)
	lb, eb := longPath(b)
	return ea == nil && eb == nil && strings.EqualFold(la, lb)
}
func longPath(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_PATH)
	n, err := windows.GetLongPathName(p, &buf[0], uint32(len(buf)))
	if err == nil && n >= uint32(len(buf)) {
		buf = make([]uint16, n)
		n, err = windows.GetLongPathName(p, &buf[0], uint32(len(buf)))
	}
	if err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}
