package pluginmgr

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/yyxxd/agent-title-manager/internal/platform"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")

var shellExecutable = regexp.MustCompile(`^[A-Za-z]:/[\pL\pN_./-]+$`)

func platformHookEntry(id, node, entry, direct string) (string, error) {
	if id != "codex" && id != "antigravity" {
		return direct, nil
	}
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	powershell := filepath.ToSlash(filepath.Join(systemDir, "WindowsPowerShell", "v1.0", "powershell.exe"))
	if id == "antigravity" {
		if !shellExecutable.MatchString(powershell) || strings.ContainsAny(node+entry, "\"\r\n\x00") {
			return "", fmt.Errorf("Antigravity Hook 路径包含无法安全传给 Windows Shell 的字符")
		}
		if strings.ContainsAny(node+entry, "%!^&()$;<>|") {
			return powershell + antigravityProgressLauncher + antigravityPathLiteral(node) + " " + antigravityPathLiteral(entry) + `"`, nil
		}
		// Invoke Node directly so detached workers cannot inherit PowerShell's
		// progress stream or retain the Hook stdio handles.
		return direct, nil
	}
	if !shellExecutable.MatchString(powershell) || strings.ContainsAny(node+entry, "‘’“”") {
		return "", fmt.Errorf("Codex Hook 路径包含 Windows Shell 无法安全引用的字符")
	}
	// 让 PowerShell 和 cmd.exe 都能启动同一条命令，并在信任界面保留可读的路径。
	node = strings.ReplaceAll(filepath.ToSlash(node), "'", "''")
	entry = strings.ReplaceAll(filepath.ToSlash(entry), "'", "''")
	return powershell + ` -NoProfile -NonInteractive -Command "& '` + node + "' '" + entry + `'"`, nil
}

func antigravityPathLiteral(path string) string {
	// cmd.exe 会在双引号内展开 % 和 !，PowerShell 也会把弯引号解释为引号。
	// 只在 PowerShell 内还原这些字符，其余路径以单引号字面量传递。
	var literal strings.Builder
	literal.WriteString("('")
	for _, r := range path {
		switch r {
		case '%', '!', '\u2018', '\u2019', '\u201a', '\u201b', '\u201c', '\u201d', '\u201e', '\u201f':
			fmt.Fprintf(&literal, "'+[char]%d+'", r)
		case '\'':
			literal.WriteString("''")
		default:
			literal.WriteRune(r)
		}
	}
	literal.WriteString("')")
	return literal.String()
}

func hideProcess(cmd *exec.Cmd) {
	platform.HideProcess(cmd)
}

func isReparse(info fs.FileInfo) bool {
	attr, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return info.Mode()&os.ModeSymlink != 0 || (ok && attr.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0)
}

func replaceFile(from, to string) error {
	src, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	move := kernel.NewProc("MoveFileExW")
	const replaceWriteThrough = 0x1 | 0x8
	ok, _, err := move.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), replaceWriteThrough)
	if ok == 0 {
		return fmt.Errorf("替换文件失败：%w", err)
	}
	return nil
}

func lockRegistry(file *os.File) error {
	var overlapped syscall.Overlapped
	const exclusiveNonBlocking = 0x2 | 0x1
	lock := kernel.NewProc("LockFileEx")
	ok, _, err := lock.Call(file.Fd(), exclusiveNonBlocking, 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
	if ok == 0 {
		return fmt.Errorf("插件设置正在使用：%w", err)
	}
	return nil
}
