//go:build windows

package main

import (
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	procPrintWindow            = modUser32.NewProc("PrintWindow")
	procCreateCompatibleBitmap = modGdi32.NewProc("CreateCompatibleBitmap")

	freezeOverlayClassOnce sync.Once
	freezeOverlayClassOK   bool
	freezeOverlayMu        sync.Mutex
	activeFreezeClose      func()
)

const (
	pwRenderFullContent           = 0x00000002
	swpShowWindow                 = 0x0040
	dwmwaTransitionsForceDisabled = 3
)

func computeFreezeCropRect(winRC, visRC winRect) (dstX, dstY, srcX, srcY, w, h int32, ok bool) {
	winW := winRC.Right - winRC.Left
	winH := winRC.Bottom - winRC.Top
	visW := visRC.Right - visRC.Left
	visH := visRC.Bottom - visRC.Top
	if winW <= 0 || winH <= 0 || visW <= 0 || visH <= 0 {
		return 0, 0, 0, 0, 0, 0, false
	}
	sx := visRC.Left - winRC.Left
	sy := visRC.Top - winRC.Top
	dx := visRC.Left
	dy := visRC.Top
	if sx < 0 {
		dx -= sx
		visW += sx
		sx = 0
	}
	if sy < 0 {
		dy -= sy
		visH += sy
		sy = 0
	}
	if sx+visW > winW {
		visW = winW - sx
	}
	if sy+visH > winH {
		visH = winH - sy
	}
	if visW <= 0 || visH <= 0 {
		return 0, 0, 0, 0, 0, 0, false
	}
	return dx, dy, sx, sy, visW, visH, true
}

func ensureFreezeOverlayClass() bool {
	freezeOverlayClassOnce.Do(func() {
		hInst, _, _ := procGetModuleHandleW.Call(0)
		clsName := mustUTF16Ptr("IrisFreezeOverlayClass")
		var wc wndClassExW
		wc.CbSize = uint32(unsafe.Sizeof(wc))
		wc.LpfnWndProc = procDefWindowProcW.Addr()
		wc.HInstance = hInst
		wc.LpszClassName = clsName
		atom, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		freezeOverlayClassOK = atom != 0
	})
	return freezeOverlayClassOK
}

// captureWindowSnapshot captures targetHwnd (including DirectComposition / Electron surfaces)
// into a compatible GDI memory DC using PW_RENDERFULLCONTENT, automatically excluding any
// overlapping windows such as the Iris desktop pet itself.
func captureWindowSnapshot(targetHwnd uintptr) (memDC, bmp, oldBmp uintptr, dstX, dstY, srcX, srcY, w, h int32, ok bool) {
	winRC, okW := getWindowRect(targetHwnd)
	if !okW {
		return 0, 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	visRC, okV := getVisibleWindowRect(targetHwnd)
	if !okV {
		visRC = winRC
	}
	dx, dy, sx, sy, vw, vh, okRect := computeFreezeCropRect(winRC, visRC)
	if !okRect {
		return 0, 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	winW := winRC.Right - winRC.Left
	winH := winRC.Bottom - winRC.Top

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return 0, 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	defer procReleaseDC.Call(0, screenDC)

	mDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if mDC == 0 {
		return 0, 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	hBmp, _, _ := procCreateCompatibleBitmap.Call(screenDC, uintptr(winW), uintptr(winH))
	if hBmp == 0 {
		procDeleteDC.Call(mDC)
		return 0, 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	prev, _, _ := procSelectObject.Call(mDC, hBmp)
	printed, _, _ := procPrintWindow.Call(targetHwnd, mDC, pwRenderFullContent)
	if printed == 0 {
		procSelectObject.Call(mDC, prev)
		procDeleteObject.Call(hBmp)
		procDeleteDC.Call(mDC)
		return 0, 0, 0, 0, 0, 0, 0, 0, 0, false
	}
	return mDC, hBmp, prev, dx, dy, sx, sy, vw, vh, true
}

func freeWindowSnapshot(memDC, bmp, oldBmp uintptr) {
	if memDC != 0 {
		if oldBmp != 0 {
			procSelectObject.Call(memDC, oldBmp)
		}
		if bmp != 0 {
			procDeleteObject.Call(bmp)
		}
		procDeleteDC.Call(memDC)
	}
}

// showWindowFreezeOverlay places a transient click-through, non-activating static snapshot
// directly over targetHwnd (and just beneath Iris when pinned) so Antigravity's Ctrl+K search
// palette is completely invisible during conversation switching. Guaranteed to auto-dismiss
// within maxLife.
// showWindowFreezeOverlay 在目标窗口正上方（置顶桌宠正下方）盖一层短暂的无焦点穿透快照，
// 让 Ctrl+K 搜索切页过程对肉眼完全不可见，并在 maxLife 内强制销毁兜底。
func showWindowFreezeOverlay(ui *NativePetWindow, targetHwnd, petHwnd uintptr, petPinned bool, maxLife time.Duration) func() {
	noop := func() {}
	if ui == nil || ui.HWND() == 0 || targetHwnd == 0 {
		return noop
	}
	if maxLife <= 0 || maxLife > 1600*time.Millisecond {
		maxLife = 1200 * time.Millisecond
	}

	// Cancel any prior freeze overlay before creating a new one.
	freezeOverlayMu.Lock()
	prevClose := activeFreezeClose
	activeFreezeClose = nil
	freezeOverlayMu.Unlock()
	if prevClose != nil {
		prevClose()
	}

	memDC, bmp, oldBmp, dstX, dstY, srcX, srcY, w, h, ok := captureWindowSnapshot(targetHwnd)
	if !ok {
		return noop
	}

	var overlayHwnd uintptr
	ready := make(chan struct{})
	ui.RunOnUI(func() {
		defer close(ready)
		defer freeWindowSnapshot(memDC, bmp, oldBmp)

		if !ensureFreezeOverlayClass() {
			return
		}
		hInst, _, _ := procGetModuleHandleW.Call(0)
		exStyle := uintptr(wsExLayered | wsExTransparent | wsExNoActivate | wsExToolWindow | wsExTopmost)
		hwnd, _, _ := procCreateWindowExW.Call(
			exStyle,
			uintptr(unsafe.Pointer(mustUTF16Ptr("IrisFreezeOverlayClass"))),
			0,
			wsPopup,
			uintptr(dstX), uintptr(dstY), uintptr(w), uintptr(h),
			0, 0, hInst, 0,
		)
		if hwnd == 0 {
			return
		}

		// Disable Windows 10/11 open/close DWM animation so appear/disappear is crisp in 1 frame.
		var disableAnim int32 = 1
		procDwmSetWindowAttr.Call(hwnd, dwmwaTransitionsForceDisabled, uintptr(unsafe.Pointer(&disableAnim)), unsafe.Sizeof(disableAnim))

		screenDC, _, _ := procGetDC.Call(0)
		if screenDC == 0 {
			procDestroyWindow.Call(hwnd)
			return
		}
		dstPt := winPoint{X: dstX, Y: dstY}
		srcPt := winPoint{X: srcX, Y: srcY}
		sz := winSize{CX: w, CY: h}
		// AlphaFormat = 0 treats the captured GDI bitmap as opaque BGR with constant alpha 255.
		bf := blendFunction{BlendOp: acSrcOver, SourceConstantAlpha: 255, AlphaFormat: 0}
		updated, _, _ := procUpdateLayeredWindow.Call(
			hwnd,
			screenDC,
			uintptr(unsafe.Pointer(&dstPt)),
			uintptr(unsafe.Pointer(&sz)),
			memDC,
			uintptr(unsafe.Pointer(&srcPt)),
			0,
			uintptr(unsafe.Pointer(&bf)),
			ulwAlpha,
		)
		procReleaseDC.Call(0, screenDC)
		if updated == 0 {
			procDestroyWindow.Call(hwnd)
			return
		}

		after := hwndTopmost
		if petPinned && petHwnd != 0 {
			after = petHwnd
		}
		procSetWindowPos.Call(hwnd, after, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpShowWindow)
		overlayHwnd = hwnd
	})
	<-ready

	if overlayHwnd == 0 {
		return noop
	}

	var once sync.Once
	var watchdog *time.Timer
	destroyImmediate := func() {
		once.Do(func() {
			if watchdog != nil {
				watchdog.Stop()
			}
			freezeOverlayMu.Lock()
			activeFreezeClose = nil
			freezeOverlayMu.Unlock()
			ui.RunOnUI(func() {
				procDestroyWindow.Call(overlayHwnd)
			})
		})
	}
	// Smooth ~48ms cross-dissolve (4 alpha steps via DWM-cached surface, zero bitmap re-upload)
	// so the old conversation melts cleanly into the target conversation instead of popping after a freeze.
	fadeAndClose := func() {
		once.Do(func() {
			if watchdog != nil {
				watchdog.Stop()
			}
			freezeOverlayMu.Lock()
			activeFreezeClose = nil
			freezeOverlayMu.Unlock()
			steps := [3]byte{192, 118, 48}
			for _, a := range steps {
				alpha := a
				doneStep := make(chan struct{})
				ui.RunOnUI(func() {
					defer close(doneStep)
					bf := blendFunction{BlendOp: acSrcOver, SourceConstantAlpha: alpha, AlphaFormat: 0}
					procUpdateLayeredWindow.Call(overlayHwnd, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&bf)), ulwAlpha)
				})
				<-doneStep
				time.Sleep(14 * time.Millisecond)
			}
			ui.RunOnUI(func() {
				procDestroyWindow.Call(overlayHwnd)
			})
		})
	}
	watchdog = time.AfterFunc(maxLife, destroyImmediate)

	freezeOverlayMu.Lock()
	activeFreezeClose = destroyImmediate
	freezeOverlayMu.Unlock()
	return fadeAndClose
}

// computePostEnterSettle caps the final settle delay after Enter so the whole jump flow
// stays strictly under maxBudget while still leaving enough frames for the modal to dismiss.
func computePostEnterSettle(elapsed, desired, minSettle, maxBudget time.Duration) time.Duration {
	rem := maxBudget - elapsed
	if rem > desired {
		rem = desired
	}
	if rem < minSettle {
		return minSettle
	}
	return rem
}

// Ensure syscall import is used even if signatures evolve.
var _ = syscall.UTF16FromString
