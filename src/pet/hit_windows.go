//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	modUser32               = syscall.NewLazyDLL("user32.dll")
	modDwmapi               = syscall.NewLazyDLL("dwmapi.dll")
	modWinmm                = syscall.NewLazyDLL("winmm.dll")
	procGetCursorPos        = modUser32.NewProc("GetCursorPos")
	procGetAsyncKeyState    = modUser32.NewProc("GetAsyncKeyState")
	procGetWindowRect       = modUser32.NewProc("GetWindowRect")
	procGetForegroundWindow = modUser32.NewProc("GetForegroundWindow")
	procEnumWindows         = modUser32.NewProc("EnumWindows")
	procGetWindowThreadPID  = modUser32.NewProc("GetWindowThreadProcessId")
	procIsZoomed            = modUser32.NewProc("IsZoomed")
	procIsIconic            = modUser32.NewProc("IsIconic")
	procIsWindow            = modUser32.NewProc("IsWindow")
	procIsWindowVisible     = modUser32.NewProc("IsWindowVisible")
	procGetClassNameW       = modUser32.NewProc("GetClassNameW")
	procGetWindowTextLenW   = modUser32.NewProc("GetWindowTextLengthW")
	procGetWindowLongW      = modUser32.NewProc("GetWindowLongW")
	procSystemParametersInf = modUser32.NewProc("SystemParametersInfoW")
	procSetWindowPos        = modUser32.NewProc("SetWindowPos")
	procDwmGetWindowAttr    = modDwmapi.NewProc("DwmGetWindowAttribute")
	procTimeBeginPeriod     = modWinmm.NewProc("timeBeginPeriod")
	procTimeEndPeriod       = modWinmm.NewProc("timeEndPeriod")
)

const (
	spiGetWorkArea           = 0x0030
	vkLButton                = 0x01
	swpNoSize                = 0x0001
	swpNoZOrder              = 0x0004
	swpNoActivate            = 0x0010
	gwlExStyle               = -20
	wsExToolWindow           = 0x00000080
	dwmwaExtendedFrameBounds = 9
	dwmwaCloaked             = 14
)

type winPoint struct {
	X, Y int32
}

type winRect struct {
	Left, Top, Right, Bottom int32
}

// enableHighResTimer raises Windows timer resolution to 1ms so 60fps window glide/walk never stutters.
func enableHighResTimer() func() {
	procTimeBeginPeriod.Call(1)
	return func() {
		procTimeEndPeriod.Call(1)
	}
}

func getWorkArea() winRect {
	var wa winRect
	r, _, _ := procSystemParametersInf.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
	if r == 0 {
		return winRect{Left: 0, Top: 0, Right: 1920, Bottom: 1040}
	}
	return wa
}

func getCursorPos() (int32, int32, bool) {
	var pt winPoint
	r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	return pt.X, pt.Y, r != 0
}

func isLeftMouseDown() bool {
	r, _, _ := procGetAsyncKeyState.Call(vkLButton)
	return (r & 0x8000) != 0
}

func getWindowRect(hwnd uintptr) (winRect, bool) {
	var rc winRect
	if hwnd == 0 {
		return rc, false
	}
	r, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	return rc, r != 0
}

// getVisibleWindowRect returns the DWM extended frame bounds (excluding invisible Win10/11 shadow margins).
func getVisibleWindowRect(hwnd uintptr) (winRect, bool) {
	var rc winRect
	if hwnd == 0 {
		return rc, false
	}
	hr, _, _ := procDwmGetWindowAttr.Call(hwnd, dwmwaExtendedFrameBounds, uintptr(unsafe.Pointer(&rc)), unsafe.Sizeof(rc))
	if hr == 0 && rc.Right > rc.Left && rc.Bottom > rc.Top {
		return rc, true
	}
	return getWindowRect(hwnd)
}

func isWindowCloaked(hwnd uintptr) bool {
	var cloaked uint32
	hr, _, _ := procDwmGetWindowAttr.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
	return hr == 0 && cloaked != 0
}

func getWindowPID(hwnd uintptr) uint32 {
	var pid uint32
	if hwnd == 0 {
		return 0
	}
	procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}

func moveWindowPhysical(hwnd uintptr, x, y int32) {
	if hwnd == 0 {
		return
	}
	procSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoZOrder|swpNoActivate)
}

func isIgnoredDesktopClass(cls string) bool {
	switch cls {
	case "Shell_TrayWnd", "Shell_SecondaryTrayWnd", "Progman", "WorkerW",
		"Windows.UI.Core.CoreWindow", "DV2ControlHost", "MsgrIMEWindowClass",
		"SysShadow", "NotifyIconOverflowWindow", "TopLevelWindowForOverflowXamlIsland":
		return true
	}
	return false
}

func isWindowAliveAndVisible(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	w, _, _ := procIsWindow.Call(hwnd)
	if w == 0 {
		return false
	}
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	ico, _, _ := procIsIconic.Call(hwnd)
	if vis == 0 || ico != 0 || isWindowCloaked(hwnd) {
		return false
	}
	return true
}

// getPerchableTopWindow finds the frontmost visible, non-minimized desktop application window in Z-order
// (skipping only Iris herself and cloaked/shell/tool windows). It NEVER skips the active frontmost window
// to perch on a buried background window behind it.
// getPerchableTopWindow 按 Z 序直接锁定最靠前的可见普通应用窗口（如当前前台的 Antigravity），绝不跳过前台窗去趴被遮挡的后台窗口。
func getPerchableTopWindow(selfHwnd uintptr, petPhysW, petPhysH int) (uintptr, winRect, bool) {
	selfPID := getWindowPID(selfHwnd)
	wa := getWorkArea()
	minWinW := petPhysW + 40

	var foundHwnd uintptr
	var found winRect
	foundOK := false

	checkCandidate := func(hwnd uintptr) bool {
		if hwnd == 0 || hwnd == selfHwnd {
			return false
		}
		if selfPID != 0 && getWindowPID(hwnd) == selfPID {
			return false
		}
		if !isWindowAliveAndVisible(hwnd) {
			return false
		}
		exIdx := int32(gwlExStyle)
		exStyle, _, _ := procGetWindowLongW.Call(hwnd, uintptr(exIdx))
		if (exStyle & wsExToolWindow) != 0 {
			return false
		}
		titleLen, _, _ := procGetWindowTextLenW.Call(hwnd)
		if titleLen == 0 {
			return false
		}
		buf := make([]uint16, 64)
		n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n > 0 && isIgnoredDesktopClass(syscall.UTF16ToString(buf[:n])) {
			return false
		}
		rc, ok := getVisibleWindowRect(hwnd)
		if !ok {
			return false
		}
		winW := int(rc.Right - rc.Left)
		winH := int(rc.Bottom - rc.Top)
		if winW < minWinW || winH < 180 {
			return false
		}
		// Must overlap horizontally inside work area.
		if rc.Right <= wa.Left+80 || rc.Left >= wa.Right-80 {
			return false
		}
		foundHwnd = hwnd
		found = rc
		foundOK = true
		return true
	}

	// First try current foreground window if it isn't Iris.
	fg, _, _ := procGetForegroundWindow.Call()
	if checkCandidate(fg) {
		return foundHwnd, found, true
	}

	// Otherwise walk top-level windows in Z-order (front to back) to grab the app directly behind Iris.
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		if checkCandidate(hwnd) {
			return 0 // stop enumeration
		}
		return 1 // continue
	})
	procEnumWindows.Call(cb, 0)
	return foundHwnd, found, foundOK
}
