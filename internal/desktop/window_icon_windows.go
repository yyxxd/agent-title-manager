package desktop

import (
	"fmt"
	"log"
	"sync"
	"syscall"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/w32"
)

// windowIconResourceID 与 packaging/windows-icon 写入 .syso 的图标组编号一致。
const windowIconResourceID = 3

// loadImageDefaultColor 即 LR_DEFAULTCOLOR：按图标自身颜色加载，w32 未导出该常量。
const loadImageDefaultColor = 0x00000000

var (
	procLoadImageW = syscall.NewLazyDLL("user32.dll").NewProc("LoadImageW")

	smallIconOnce   sync.Once
	smallIconHandle w32.HICON
	smallIconErr    error
)

// windowSmallIcon 返回进程级缓存的窗口小图标句柄。
// 句柄随窗口存活到进程退出，因此不主动 DestroyIcon，避免窗口仍在使用时被释放。
func windowSmallIcon() (w32.HICON, error) {
	smallIconOnce.Do(func() {
		smallIconHandle, smallIconErr = loadWindowSmallIcon(w32.GetModuleHandle(""))
	})
	return smallIconHandle, smallIconErr
}

// loadWindowSmallIcon 按系统小图标尺寸从可执行文件的图标资源组取帧；
// 测试进程等没有该资源组的二进制退回内嵌 PNG 生成同尺寸句柄。
func loadWindowSmallIcon(instance w32.HINSTANCE) (w32.HICON, error) {
	width, height := smallIconSize()
	handle, _, _ := procLoadImageW.Call(
		uintptr(instance),
		uintptr(windowIconResourceID),
		w32.IMAGE_ICON,
		uintptr(width),
		uintptr(height),
		loadImageDefaultColor,
	)
	if handle != 0 {
		return w32.HICON(handle), nil
	}
	fallback, err := w32.CreateSmallHIconFromImage(icon)
	if err != nil {
		return 0, fmt.Errorf("载入窗口小图标: %w", err)
	}
	if fallback == 0 {
		return 0, fmt.Errorf("载入窗口小图标: 句柄为空")
	}
	return fallback, nil
}

// smallIconSize 取系统小图标度量，异常度量退回 16×16。
func smallIconSize() (int, int) {
	width, height := w32.GetSystemMetrics(w32.SM_CXSMICON), w32.GetSystemMetrics(w32.SM_CYSMICON)
	if width <= 0 || height <= 0 {
		return 16, 16
	}
	return width, height
}

// setWindowSmallIcon 把句柄写入 ICON_SMALL。
func setWindowSmallIcon(hwnd w32.HWND, handle w32.HICON) {
	if hwnd == 0 || handle == 0 {
		return
	}
	w32.SendMessage(hwnd, w32.WM_SETICON, w32.ICON_SMALL, uintptr(handle))
}

// applyWindowSmallIcon 在窗口每次显示后补设 ICON_SMALL：Wails v3 只发送 ICON_BIG，
// 小图标场景（小任务栏按钮、Alt-Tab 预览）会沿用 Shell 缓存里的旧图标。
// 隐藏启动（--background）时首次显示同样经过 WM_SHOWWINDOW，不会漏设。
func applyWindowSmallIcon(window *application.WebviewWindow) {
	window.RegisterHook(events.Windows.WindowShow, func(*application.WindowEvent) {
		handle, err := windowSmallIcon()
		if err != nil {
			log.Printf("设置窗口小图标失败: %T", err)
			return
		}
		setWindowSmallIcon(w32.HWND(uintptr(window.NativeWindow())), handle)
	})
}
