//go:build windows

package app

import (
	"fmt"
	"syscall"

	"github.com/lxn/win"
)

// 最小化按钮的处理：walk 没有公开拦截 WM_SYSCOMMAND 的办法，而「先最小化成图标、再在
// SizeChanged 里隐藏」会让窗口经历一次客户区 0×0 的布局（walk 用窗口尺寸算布局，
// 最小化/还原期间布局结果容易错位、留下残影）。这里用 comctl32 的子类化接口直接吃掉
// SC_MINIMIZE：窗口从不进入图标状态，只是隐藏到托盘；还原时直接 Show 即可。

var (
	comctl32                 = syscall.NewLazyDLL("comctl32.dll")
	procSetWindowSubclass    = comctl32.NewProc("SetWindowSubclass")
	procRemoveWindowSubclass = comctl32.NewProc("RemoveWindowSubclass")
	procDefSubclassProc      = comctl32.NewProc("DefSubclassProc")

	subclassID    = uintptr(0x4D49) // 'MI'
	onMinimize    func()            // 只有一个主窗口，用包级变量传回调
	subclassProc0 = syscall.NewCallback(subclassProc)
)

func subclassProc(hwnd, msg, wParam, lParam, _, _ uintptr) uintptr {
	if msg == uintptr(win.WM_SYSCOMMAND) && wParam&0xFFF0 == uintptr(win.SC_MINIMIZE) {
		if onMinimize != nil {
			onMinimize()
		}
		return 0
	}
	r, _, _ := procDefSubclassProc.Call(hwnd, msg, wParam, lParam)
	return r
}

// interceptMinimize 让窗口的最小化按钮改为调用 fn（通常是把窗口隐藏到托盘）。
func interceptMinimize(hwnd win.HWND, fn func()) error {
	onMinimize = fn
	r, _, err := procSetWindowSubclass.Call(uintptr(hwnd), subclassProc0, subclassID, 0)
	if r == 0 {
		onMinimize = nil
		return fmt.Errorf("SetWindowSubclass: %w", err)
	}
	return nil
}

func removeMinimizeIntercept(hwnd win.HWND) {
	if onMinimize == nil {
		return
	}
	onMinimize = nil
	procRemoveWindowSubclass.Call(uintptr(hwnd), subclassProc0, subclassID)
}

// redrawAll 让窗口及所有子窗口同步擦除并重绘。walk 的 TabWidget 容器从不擦除背景，
// 页面切换、托盘还原后可能有旧像素残留，整树重绘一次最省事。
func redrawAll(hwnd win.HWND) {
	win.RedrawWindow(hwnd, nil, 0, win.RDW_INVALIDATE|win.RDW_ERASE|win.RDW_ALLCHILDREN|win.RDW_UPDATENOW)
}

// windowGeometry 返回窗口外框与客户区尺寸（物理像素）以及 DPI，用于日志诊断。
func windowGeometry(hwnd win.HWND) (outerW, outerH, clientW, clientH, dpi int) {
	var rc win.RECT
	if win.GetWindowRect(hwnd, &rc) {
		outerW, outerH = int(rc.Right-rc.Left), int(rc.Bottom-rc.Top)
	}
	if win.GetClientRect(hwnd, &rc) {
		clientW, clientH = int(rc.Right-rc.Left), int(rc.Bottom-rc.Top)
	}
	dpi = int(win.GetDpiForWindow(hwnd))
	return
}
