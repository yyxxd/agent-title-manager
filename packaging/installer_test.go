package packaging

import (
	"os"
	"strings"
	"testing"
)

func readInstaller(t *testing.T) string {
	t.Helper()
	source, err := os.ReadFile("installer.nsi")
	if err != nil {
		t.Fatalf("读取 installer.nsi: %v", err)
	}
	return string(source)
}

// 覆盖安装后必须同时保留单文件通知并广播全局刷新，否则任务栏与开始菜单会沿用旧图标。
func TestInstallerRefreshesShellIconCache(t *testing.T) {
	script := readInstaller(t)
	for _, want := range []string{
		`System::Call 'shell32::SHChangeNotify(i 0x2000, i 0x5, w "$INSTDIR\AgentTitleManager.exe", p 0)'`,
		`System::Call 'shell32::SHChangeNotify(i 0x2000, i 0x5, w "$SMPROGRAMS\Agent Title Manager.lnk", p 0)'`,
		`Call RefreshShellIconCache`,
		`System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, p 0, p 0)'`,
		`Function RefreshShellIconCache`,
		`IfFileExists "$SYSDIR\ie4uinit.exe" 0 done`,
		`ExecWait '"$SYSDIR\ie4uinit.exe" -show'`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("installer.nsi 缺少 %q", want)
		}
	}
}

// 图标缓存刷新必须在拷贝完新文件后执行，先刷新只会再次缓存旧图标。
func TestInstallerRefreshRunsAfterPayloadCopy(t *testing.T) {
	script := readInstaller(t)
	copyIndex := strings.Index(script, `File "${PAYLOAD}\AgentTitleManager.exe"`)
	refreshIndex := strings.Index(script, "Call RefreshShellIconCache")
	broadcastIndex := strings.Index(script, "0x08000000")
	if copyIndex < 0 || refreshIndex < 0 || broadcastIndex < 0 {
		t.Fatalf("定位刷新顺序失败: copy=%d refresh=%d broadcast=%d", copyIndex, refreshIndex, broadcastIndex)
	}
	if !(copyIndex < refreshIndex && refreshIndex < broadcastIndex) {
		t.Fatalf("刷新顺序错误: copy=%d refresh=%d broadcast=%d", copyIndex, refreshIndex, broadcastIndex)
	}
}

// 图标缓存刷新属于尽力而为，任何失败都不能中断安装。
func TestRefreshShellIconCacheNeverAbortsInstall(t *testing.T) {
	script := readInstaller(t)
	start := strings.Index(script, "Function RefreshShellIconCache")
	end := strings.Index(script[start:], "FunctionEnd")
	if start < 0 || end < 0 {
		t.Fatal("installer.nsi 缺少 RefreshShellIconCache 函数")
	}
	body := script[start : start+end]
	for _, forbidden := range []string{"Abort", "Quit", "SetErrorLevel", "MessageBox"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("RefreshShellIconCache 不应包含 %q", forbidden)
		}
	}
}
