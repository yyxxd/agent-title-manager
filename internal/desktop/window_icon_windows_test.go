package desktop

import (
	"runtime"
	"syscall"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

// 测试进程没有图标资源组，退回内嵌 PNG 后句柄依然有效。
func TestWindowSmallIconFallsBackToEmbeddedPNG(t *testing.T) {
	handle, err := loadWindowSmallIcon(w32.GetModuleHandle(""))
	if err != nil {
		t.Fatalf("载入窗口小图标: %v", err)
	}
	if handle == 0 {
		t.Fatal("窗口小图标句柄为空")
	}
	w32.DestroyIcon(handle)
}

// 句柄按 SM_CXSMICON / SM_CYSMICON 尺寸生成，度量异常时才退回 16×16。
func TestSmallIconSizeMatchesSystemMetric(t *testing.T) {
	width, height := smallIconSize()
	if width <= 0 || height <= 0 {
		t.Fatalf("小图标尺寸非法: %dx%d", width, height)
	}
	if want := w32.GetSystemMetrics(w32.SM_CXSMICON); want > 0 && width != want {
		t.Fatalf("宽 = %d, 期望 %d", width, want)
	}
	if want := w32.GetSystemMetrics(w32.SM_CYSMICON); want > 0 && height != want {
		t.Fatalf("高 = %d, 期望 %d", height, want)
	}
}

// 窗口小图标必须真正写入 ICON_SMALL 槽位，空句柄不得覆盖已有图标。
func TestSetWindowSmallIconWritesIconSmall(t *testing.T) {
	handle, err := loadWindowSmallIcon(w32.GetModuleHandle(""))
	if err != nil {
		t.Fatalf("载入窗口小图标: %v", err)
	}
	defer w32.DestroyIcon(handle)

	className, err := syscall.UTF16PtrFromString("STATIC")
	if err != nil {
		t.Fatalf("准备窗口类名: %v", err)
	}
	// 窗口创建、消息投递与销毁必须在同一线程完成，否则跨线程 SendMessage 会永久阻塞。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd := w32.CreateWindowEx(0, className, nil, 0, 0, 0, 0, 0, 0, 0, w32.GetModuleHandle(""), nil)
	if hwnd == 0 {
		t.Fatal("创建测试窗口失败")
	}
	defer w32.DestroyWindow(hwnd)

	setWindowSmallIcon(hwnd, handle)
	if got := w32.SendMessage(hwnd, w32.WM_GETICON, w32.ICON_SMALL, 0); got != uintptr(handle) {
		t.Fatalf("ICON_SMALL = %#x, 期望 %#x", got, handle)
	}
	setWindowSmallIcon(hwnd, 0)
	if got := w32.SendMessage(hwnd, w32.WM_GETICON, w32.ICON_SMALL, 0); got != uintptr(handle) {
		t.Fatalf("空句柄覆盖了已有图标: %#x", got)
	}
}

// 显示钩子复用同一句柄，避免每次显示都新申请 ICON 资源。
func TestWindowSmallIconIsCached(t *testing.T) {
	first, err := windowSmallIcon()
	if err != nil {
		t.Fatalf("载入窗口小图标: %v", err)
	}
	second, err := windowSmallIcon()
	if err != nil {
		t.Fatalf("载入窗口小图标: %v", err)
	}
	if first == 0 || first != second {
		t.Fatalf("句柄未缓存: %#x / %#x", first, second)
	}
}
