//go:build windows

package main

import (
	"bytes"
	"image"
	_ "image/png"
	"math"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	modKernel32                 = syscall.NewLazyDLL("kernel32.dll")
	modShell32                  = syscall.NewLazyDLL("shell32.dll")
	procGetModuleHandleW        = modKernel32.NewProc("GetModuleHandleW")
	procGetCurrentThreadId      = modKernel32.NewProc("GetCurrentThreadId")
	procOpenProcess             = modKernel32.NewProc("OpenProcess")
	procCloseHandle             = modKernel32.NewProc("CloseHandle")
	procQueryFullProcImgNameW   = modKernel32.NewProc("QueryFullProcessImageNameW")
	procGlobalAlloc             = modKernel32.NewProc("GlobalAlloc")
	procGlobalLock              = modKernel32.NewProc("GlobalLock")
	procGlobalUnlock            = modKernel32.NewProc("GlobalUnlock")
	procGlobalSize              = modKernel32.NewProc("GlobalSize")
	procSetProcessDpiAwareCtx   = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procGetDpiForSystem         = modUser32.NewProc("GetDpiForSystem")
	procRegisterClassExW        = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW         = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow           = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW          = modUser32.NewProc("DefWindowProcW")
	procShowWindow              = modUser32.NewProc("ShowWindow")
	procSetForegroundWindow     = modUser32.NewProc("SetForegroundWindow")
	procBringWindowToTop        = modUser32.NewProc("BringWindowToTop")
	procAttachThreadInput       = modUser32.NewProc("AttachThreadInput")
	procAllowSetForegroundWin   = modUser32.NewProc("AllowSetForegroundWindow")
	procGetForegroundWindowWin  = modUser32.NewProc("GetForegroundWindow")
	procIsWindowVisibleWin      = modUser32.NewProc("IsWindowVisible")
	procSendInput               = modUser32.NewProc("SendInput")
	procGetMessageW             = modUser32.NewProc("GetMessageW")
	procTranslateMessage        = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW        = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage         = modUser32.NewProc("PostQuitMessage")
	procPostMessageW            = modUser32.NewProc("PostMessageW")
	procSendMessageW            = modUser32.NewProc("SendMessageW")
	procUpdateLayeredWindow     = modUser32.NewProc("UpdateLayeredWindow")
	procSetWindowLongPtrW       = modUser32.NewProc("SetWindowLongPtrW")
	procGetWindowLongPtrW       = modUser32.NewProc("GetWindowLongPtrW")
	procLoadCursorW             = modUser32.NewProc("LoadCursorW")
	procSetCursor               = modUser32.NewProc("SetCursor")
	procSetCapture              = modUser32.NewProc("SetCapture")
	procReleaseCapture          = modUser32.NewProc("ReleaseCapture")
	procTrackMouseEvent         = modUser32.NewProc("TrackMouseEvent")
	procGetWindowTextW          = modUser32.NewProc("GetWindowTextW")
	procDrawTextW               = modUser32.NewProc("DrawTextW")
	procCreatePopupMenu         = modUser32.NewProc("CreatePopupMenu")
	procDestroyMenu             = modUser32.NewProc("DestroyMenu")
	procAppendMenuW             = modUser32.NewProc("AppendMenuW")
	procTrackPopupMenuEx        = modUser32.NewProc("TrackPopupMenuEx")
	procCreateIconIndirect      = modUser32.NewProc("CreateIconIndirect")
	procDestroyIcon             = modUser32.NewProc("DestroyIcon")
	procOpenClipboard           = modUser32.NewProc("OpenClipboard")
	procEmptyClipboard          = modUser32.NewProc("EmptyClipboard")
	procGetClipboardData        = modUser32.NewProc("GetClipboardData")
	procSetClipboardData        = modUser32.NewProc("SetClipboardData")
	procCloseClipboard          = modUser32.NewProc("CloseClipboard")
	procEnumClipboardFormats    = modUser32.NewProc("EnumClipboardFormats")
	procGetClipboardFormatNameW = modUser32.NewProc("GetClipboardFormatNameW")
	procShellNotifyIconW        = modShell32.NewProc("Shell_NotifyIconW")
	procShellExecuteW           = modShell32.NewProc("ShellExecuteW")
	procDwmSetWindowAttr        = modDwmapi.NewProc("DwmSetWindowAttribute")
	procCreateCompatibleDC      = modGdi32.NewProc("CreateCompatibleDC")
	procDeleteDC                = modGdi32.NewProc("DeleteDC")
	procCreateDIBSection        = modGdi32.NewProc("CreateDIBSection")
	procCreateBitmap            = modGdi32.NewProc("CreateBitmap")
	procSelectObject            = modGdi32.NewProc("SelectObject")
	procDeleteObject            = modGdi32.NewProc("DeleteObject")
	procCreateSolidBrush        = modGdi32.NewProc("CreateSolidBrush")
	procCreatePen               = modGdi32.NewProc("CreatePen")
	procRoundRect               = modGdi32.NewProc("RoundRect")
	procCreateFontIndirectW     = modGdi32.NewProc("CreateFontIndirectW")
	procSetTextColor            = modGdi32.NewProc("SetTextColor")
	procSetBkColor              = modGdi32.NewProc("SetBkColor")
	procSetBkMode               = modGdi32.NewProc("SetBkMode")
)

const (
	wsPopup          = 0x80000000
	wsExLayered      = 0x00080000
	wsExTopmost      = 0x00000008
	wsExTransparent  = 0x00000020
	wsExNoActivate   = 0x08000000
	swHide           = 0
	swShow           = 5
	swShowNA         = 8
	hwndTopmost      = ^uintptr(0)     // -1
	hwndNoTopmost    = ^uintptr(1)     // -2
	swpNoMove        = 0x0002
	ulwAlpha         = 0x00000002
	acSrcOver        = 0x00
	acSrcAlpha       = 0x01
	biRGB            = 0
	dibRGBColors     = 0
	idcArrow         = 32512
	idcHand          = 32649
	wmMouseMove      = 0x0200
	wmLButtonDown    = 0x0201
	wmLButtonUp      = 0x0202
	wmRButtonUp      = 0x0205
	wmMouseLeave     = 0x02A3
	wmCaptureChanged = 0x0215
	wmSetCursor      = 0x0020
	wmAppRun         = 0x8001
	wmAppTray        = 0x8002
	wmAppPresent     = 0x8003
	wmAppQuit        = 0x8004
	tmeLeave         = 0x00000002

	nimAdd           = 0x00000000
	nimModify        = 0x00000001
	nimDelete        = 0x00000002
	nifMessage       = 0x00000001
	nifIcon          = 0x00000002
	nifTip           = 0x00000004
	mfString         = 0x00000000
	mfChecked        = 0x00000008
	mfPopup          = 0x00000010
	mfSeparator      = 0x00000800
	tpmRightButton   = 0x0002
	tpmReturnCmd     = 0x0100
	tpmBottomAlign   = 0x0020
	gmemMoveable     = 0x0002
	cfUnicodeText    = 13
)

const (
	trayCmdToggleVis = 1001
	trayCmdHome      = 1002
	trayCmdCorner    = 1003
	trayCmdAudio     = 1004
	trayCmdStroll    = 1005
	trayCmdGhost     = 1006
	trayCmdPin       = 1007
	trayCmdSettings  = 1008
	trayCmdBehStroll = 1010
	trayCmdBehTop    = 1011
	trayCmdBehBot    = 1012
	trayCmdBehRight  = 1013
	trayCmdBehLeft   = 1014
	trayCmdSizeS     = 1020
	trayCmdSizeM     = 1021
	trayCmdSizeL     = 1022
	trayCmdStateIdle = 1030
	trayCmdStateWork = 1031
	trayCmdStateAsk  = 1032
	trayCmdStateDone = 1033
	trayCmdStateErr  = 1034
	trayCmdQuit      = 1099
)

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

type winSize struct {
	CX, CY int32
}

type blendFunction struct {
	BlendOp             byte
	BlendFlags          byte
	SourceConstantAlpha byte
	AlphaFormat         byte
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type bitmapInfo struct {
	BmiHeader bitmapInfoHeader
	BmiColors [1]uint32
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type notifyIconDataW struct {
	CbSize           uint32
	Hwnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
}

type trackMouseEventStruct struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

func mustUTF16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func enablePerMonitorDPIv2() float64 {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (DPI_AWARENESS_CONTEXT)-4
	const dpiAwarePMv2 = ^uintptr(3)
	procSetProcessDpiAwareCtx.Call(dpiAwarePMv2)
	dpi, _, _ := procGetDpiForSystem.Call()
	if dpi < 96 || dpi > 480 {
		return 1.0
	}
	return float64(dpi) / 96.0
}

func loadStandardCursor(id uintptr) uintptr {
	h, _, _ := procLoadCursorW.Call(0, id)
	return h
}

func openExternalURI(uri string) bool {
	if uri == "" {
		return false
	}
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return false
	}
	target, err := syscall.UTF16PtrFromString(uri)
	if err != nil {
		return false
	}
	ret, _, _ := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, 1)
	return ret > 32
}

func processImageNameForPID(pid uint32) string {
	const processQueryLimitedInfo = 0x1000
	h, _, _ := procOpenProcess.Call(processQueryLimitedInfo, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	var buf [512]uint16
	sz := uint32(len(buf))
	ok, _, _ := procQueryFullProcImgNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz)))
	if ok == 0 || sz == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:sz])
}

func windowTitleW(hwnd uintptr) string {
	var buf [256]uint16
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

// winKeyboardInput matches Win32 INPUT (with KEYBDINPUT union) on amd64: exact size = 40 bytes.
type winKeyboardInput struct {
	Type      uint32
	_         uint32
	WVk       uint16
	WScan     uint16
	DwFlags   uint32
	Time      uint32
	_         uint32
	ExtraInfo uintptr
	_         [8]byte // union padding to match MOUSEINPUT (32 bytes payload -> 40 bytes total)
}

func sendKeyInputs(inputs []winKeyboardInput) {
	if len(inputs) == 0 {
		return
	}
	procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
}

func sendVirtualKeyChord(modVK, keyVK uint16) {
	const (
		inputKeyboard = 1
		keyeventfUp   = 0x0002
	)
	var seq []winKeyboardInput
	if modVK != 0 {
		seq = append(seq, winKeyboardInput{Type: inputKeyboard, WVk: modVK})
	}
	seq = append(seq,
		winKeyboardInput{Type: inputKeyboard, WVk: keyVK},
		winKeyboardInput{Type: inputKeyboard, WVk: keyVK, DwFlags: keyeventfUp},
	)
	if modVK != 0 {
		seq = append(seq, winKeyboardInput{Type: inputKeyboard, WVk: modVK, DwFlags: keyeventfUp})
	}
	sendKeyInputs(seq)
}

func sendUnicodeText(text string) {
	const (
		inputKeyboard    = 1
		keyeventfKeyUp   = 0x0002
		keyeventfUnicode = 0x0004
	)
	units := utf16.Encode([]rune(text))
	if len(units) == 0 {
		return
	}
	seq := make([]winKeyboardInput, 0, len(units)*2)
	for _, u := range units {
		seq = append(seq,
			winKeyboardInput{Type: inputKeyboard, WScan: u, DwFlags: keyeventfUnicode},
			winKeyboardInput{Type: inputKeyboard, WScan: u, DwFlags: keyeventfUnicode | keyeventfKeyUp},
		)
	}
	sendKeyInputs(seq)
}

func bringWindowToForeground(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	const swRestore = 9
	const swShow = 5
	const vkMenu = 0x12
	ico, _, _ := procIsIconic.Call(hwnd)
	if ico != 0 {
		procShowWindow.Call(hwnd, swRestore)
	} else {
		procShowWindow.Call(hwnd, swShow)
	}
	fgHwnd, _, _ := procGetForegroundWindowWin.Call()
	if fgHwnd == hwnd {
		return true
	}
	curTid, _, _ := procGetCurrentThreadId.Call()
	var fgPid uint32
	fgTid, _, _ := procGetWindowThreadPID.Call(fgHwnd, uintptr(unsafe.Pointer(&fgPid)))
	var targetPid uint32
	targetTid, _, _ := procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&targetPid)))

	if fgTid != 0 && fgTid != curTid {
		procAttachThreadInput.Call(curTid, fgTid, 1)
		defer procAttachThreadInput.Call(curTid, fgTid, 0)
	}
	if targetTid != 0 && targetTid != curTid && targetTid != fgTid {
		procAttachThreadInput.Call(curTid, targetTid, 1)
		defer procAttachThreadInput.Call(curTid, targetTid, 0)
	}
	procAllowSetForegroundWin.Call(uintptr(targetPid))
	procBringWindowToTop.Call(hwnd)
	procSetForegroundWindow.Call(hwnd)

	fgNow, _, _ := procGetForegroundWindowWin.Call()
	if fgNow != hwnd {
		// Standard Win32 fallback when called from WS_EX_NOACTIVATE: brief Alt tap releases foreground lock.
		sendVirtualKeyChord(0, vkMenu)
		time.Sleep(20 * time.Millisecond)
		procBringWindowToTop.Call(hwnd)
		procSetForegroundWindow.Call(hwnd)
		fgNow, _, _ = procGetForegroundWindowWin.Call()
	}
	return fgNow == hwnd
}

// windowTitleMatchesConversation checks whether an Antigravity desktop window's Win32 title
// is already displaying targetTitle, accounting for Antigravity's ~25-char "..." title truncation
// (e.g. "Code Localization And Err..." vs "Code Localization And Error…") as well as the
// "<Conversation> - <Workspace>..." format (e.g. "Gemini Iris - WittyWorkGo...").
func windowTitleMatchesConversation(winTitle, targetTitle string) bool {
	wt := strings.TrimSpace(strings.ToLower(winTitle))
	rawTarget := strings.TrimSpace(targetTitle)
	want := strings.TrimSpace(strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(rawTarget, "…"), "...")))
	if wt == "" || want == "" {
		return false
	}
	if wt == want {
		return true
	}
	if idx := strings.Index(wt, " - "); idx > 0 {
		convPart := strings.TrimSpace(wt[:idx])
		if convPart == want {
			return true
		}
		if (strings.HasSuffix(rawTarget, "…") || strings.HasSuffix(rawTarget, "...")) &&
			len([]rune(want)) >= 8 && strings.HasPrefix(convPart, want) {
			return true
		}
		if strings.HasSuffix(convPart, "...") || strings.HasSuffix(convPart, "…") {
			convStem := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(convPart, "..."), "…"))
			if len([]rune(convStem)) >= 8 && (strings.HasPrefix(want, convStem) || strings.HasPrefix(convStem, want)) {
				return true
			}
		}
		return false
	}
	if strings.HasSuffix(wt, "...") || strings.HasSuffix(wt, "…") {
		wtStem := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(wt, "..."), "…"))
		if len([]rune(wtStem)) >= 8 && (strings.HasPrefix(want, wtStem) || strings.HasPrefix(wtStem, want)) {
			return true
		}
	}
	return false
}

// focusAntigravityAndJump brings the Antigravity desktop window cleanly to the foreground and,
// if Antigravity is currently viewing a different conversation, switches directly to `title`
// via Antigravity's official Ctrl+K conversation search palette under a brief (<500ms) visual
// freeze overlay so the search palette flicker is completely hidden.
func focusAntigravityAndJump(ui *NativePetWindow, petHwnd uintptr, petPinned bool, convID, title string) {
	cleanTitle := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(title), "…"))
	if cleanTitle == "新对话" || cleanTitle == "当前对话" || strings.HasPrefix(cleanTitle, "对话 #") {
		cleanTitle = ""
	}

	var exactHwnd, anyAgHwnd uintptr

	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		vis, _, _ := procIsWindowVisibleWin.Call(hwnd)
		if vis == 0 {
			return 1
		}
		var pid uint32
		procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == 0 {
			return 1
		}
		img := strings.ToLower(processImageNameForPID(pid))
		if !strings.HasSuffix(img, `\antigravity.exe`) {
			return 1
		}
		wt := windowTitleW(hwnd)
		if wt == "" {
			return 1
		}
		if anyAgHwnd == 0 {
			anyAgHwnd = hwnd
		}
		if cleanTitle != "" && windowTitleMatchesConversation(wt, title) {
			exactHwnd = hwnd
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)

	target := exactHwnd
	if target == 0 {
		target = anyAgHwnd
	}
	if target == 0 {
		if convID != "" && convID != "_default" {
			openExternalURI("antigravity://conversation/" + convID)
		}
		return
	}

	fgBefore, _, _ := procGetForegroundWindowWin.Call()
	wasFG := fgBefore == target
	if !bringWindowToForeground(target) {
		return
	}
	// If Antigravity is already displaying the target conversation, no switch needed!
	if exactHwnd != 0 {
		return
	}

	// Tier 1 (Primary): Direct pure-Go UI Automation hyperlink invocation matched by exact
	// conversation UUID (/c/<convID>) or link name. ~35ms total, 100% deterministic, zero
	// keystrokes, zero clipboard touch, zero Ctrl+K flicker, works even before AI title loads.
	if invokeConversationLinkUIA(target, convID, title) {
		return
	}

	// Tier 2 (Fallback when sidebar is collapsed or conversation is not listed in sidebar):
	// Ctrl+K search palette with atomic clipboard paste + debounce + title verification.
	if cleanTitle == "" {
		return
	}

	tStart := time.Now()
	if !wasFG {
		time.Sleep(25 * time.Millisecond)
	}

	// Capture & show a click-through, non-activating freeze snapshot over Antigravity
	// (watchdog ceiling covers primary Ctrl+K paste + optional self-healing retry;
	// defer closeFreeze() dissolves immediately once the target window title appears).
	closeFreeze := showWindowFreezeOverlay(ui, target, petHwnd, petPinned, 1400*time.Millisecond)
	defer closeFreeze()

	// Verify Antigravity still owns foreground before every step so no key ever leaks elsewhere.
	const (
		vkControl = 0x11
		vkKeyA    = 0x41
		vkKeyK    = 0x4B
		vkKeyV    = 0x56
		vkReturn  = 0x0D
	)

	// Snapshot the user's clipboard and inject cleanTitle via Ctrl+A + Ctrl+V instead of
	// per-character SendInput. Atomic paste clears any residual text, avoids resetting the
	// search debounce on every character, and never interleaves with concurrent typing/IME.
	clipSnap := snapshotClipboard()
	pastedViaClip := setClipboardTextRetry(cleanTitle)
	if pastedViaClip {
		defer restoreClipboardSnapshot(clipSnap)
	}

	trySwitch := func(afterPalette, afterPaste, pollMax time.Duration) bool {
		if fg, _, _ := procGetForegroundWindowWin.Call(); fg != target {
			return false
		}
		sendVirtualKeyChord(vkControl, vkKeyK)

		time.Sleep(afterPalette)
		if fg, _, _ := procGetForegroundWindowWin.Call(); fg != target {
			return false
		}
		if pastedViaClip {
			sendVirtualKeyChord(vkControl, vkKeyA)
			time.Sleep(15 * time.Millisecond)
			if fg, _, _ := procGetForegroundWindowWin.Call(); fg != target {
				return false
			}
			sendVirtualKeyChord(vkControl, vkKeyV)
		} else {
			sendUnicodeText(cleanTitle)
		}

		// Antigravity's Ctrl+K conversation search uses a ~250-300ms filter debounce;
		// waiting >=330ms guarantees the filtered target item is ranked #1 before Enter.
		time.Sleep(afterPaste)
		if fg, _, _ := procGetForegroundWindowWin.Call(); fg != target {
			return false
		}
		sendVirtualKeyChord(0, vkReturn)

		deadline := time.Now().Add(pollMax)
		for time.Now().Before(deadline) {
			time.Sleep(15 * time.Millisecond)
			if windowTitleMatchesConversation(windowTitleW(target), title) {
				return true
			}
		}
		return windowTitleMatchesConversation(windowTitleW(target), title)
	}

	afterPalette := 95 * time.Millisecond
	afterPaste := 330 * time.Millisecond
	if !wasFG {
		afterPalette = 115 * time.Millisecond
		afterPaste = 350 * time.Millisecond
	}

	switched := trySwitch(afterPalette, afterPaste, 240*time.Millisecond)
	if !switched {
		// One conservative self-healing retry if Electron hit a transient GC/load spike.
		if fg, _, _ := procGetForegroundWindowWin.Call(); fg == target && !windowTitleMatchesConversation(windowTitleW(target), title) {
			if pastedViaClip {
				_ = setClipboardTextRetry(cleanTitle)
			}
			switched = trySwitch(140*time.Millisecond, 420*time.Millisecond, 260*time.Millisecond)
		}
	}

	if switched {
		// Brief settle for target chat paint before smooth 45ms cross-dissolve.
		time.Sleep(20 * time.Millisecond)
	} else {
		settle := computePostEnterSettle(time.Since(tStart), 55*time.Millisecond, 25*time.Millisecond, 900*time.Millisecond)
		time.Sleep(settle)
	}
}

type savedClipboardItem struct {
	format uint32
	data   []byte
}

type clipboardSnapshot struct {
	ok    bool
	items []savedClipboardItem
}

func isSafeHGlobalClipboardFormat(format uint32) bool {
	const (
		cfText        = 1
		cfOEMText     = 7
		cfDIB         = 8
		cfUnicodeText = 13
		cfHDROP       = 15
		cfDIBV5       = 17
	)
	switch format {
	case cfText, cfOEMText, cfDIB, cfUnicodeText, cfHDROP, cfDIBV5:
		return true
	}
	if format < 0xC000 {
		return false
	}
	var nameBuf [128]uint16
	n, _, _ := procGetClipboardFormatNameW.Call(uintptr(format), uintptr(unsafe.Pointer(&nameBuf[0])), uintptr(len(nameBuf)))
	if n == 0 {
		return false
	}
	switch strings.ToLower(syscall.UTF16ToString(nameBuf[:n])) {
	case "html format", "rich text format", "png", "text/html", "uniformresourcelocatorw":
		return true
	}
	return false
}

func openClipboardWithRetry() bool {
	for i := 0; i < 6; i++ {
		if r, _, _ := procOpenClipboard.Call(0); r != 0 {
			return true
		}
		time.Sleep(8 * time.Millisecond)
	}
	return false
}

func snapshotClipboard() clipboardSnapshot {
	if !openClipboardWithRetry() {
		return clipboardSnapshot{}
	}
	defer procCloseClipboard.Call()

	const maxTotalBytes = 32 * 1024 * 1024
	var total int
	var items []savedClipboardItem
	var fmtID uintptr
	for {
		fmtID, _, _ = procEnumClipboardFormats.Call(fmtID)
		if fmtID == 0 {
			break
		}
		f := uint32(fmtID)
		if !isSafeHGlobalClipboardFormat(f) {
			continue
		}
		h, _, _ := procGetClipboardData.Call(fmtID)
		if h == 0 {
			continue
		}
		sz, _, _ := procGlobalSize.Call(h)
		if sz == 0 || total+int(sz) > maxTotalBytes {
			continue
		}
		ptr, _, _ := procGlobalLock.Call(h)
		if ptr == 0 {
			continue
		}
		cp := make([]byte, int(sz))
		copy(cp, unsafe.Slice((*byte)(ptrFromUintptr(ptr)), int(sz)))
		procGlobalUnlock.Call(h)
		items = append(items, savedClipboardItem{format: f, data: cp})
		total += int(sz)
	}
	return clipboardSnapshot{ok: true, items: items}
}

func restoreClipboardSnapshot(snap clipboardSnapshot) {
	if !snap.ok {
		return
	}
	if !openClipboardWithRetry() {
		return
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	for _, it := range snap.items {
		if len(it.data) == 0 {
			continue
		}
		hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, uintptr(len(it.data)))
		if hMem == 0 {
			continue
		}
		ptr, _, _ := procGlobalLock.Call(hMem)
		if ptr == 0 {
			continue
		}
		copy(unsafe.Slice((*byte)(ptrFromUintptr(ptr)), len(it.data)), it.data)
		procGlobalUnlock.Call(hMem)
		procSetClipboardData.Call(uintptr(it.format), hMem)
	}
}

func setClipboardTextRetry(text string) bool {
	u16, err := syscall.UTF16FromString(text)
	if err != nil || len(u16) == 0 {
		return false
	}
	if !openClipboardWithRetry() {
		return false
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()

	byteLen := uintptr(len(u16) * 2)
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return false
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return false
	}
	dst := unsafe.Slice((*uint16)(ptrFromUintptr(ptr)), len(u16))
	copy(dst, u16)
	procGlobalUnlock.Call(hMem)
	ret, _, _ := procSetClipboardData.Call(cfUnicodeText, hMem)
	return ret != 0
}

func setClipboardTextW(text string) {
	u16, err := syscall.UTF16FromString(text)
	if err != nil || len(u16) == 0 {
		return
	}
	r, _, _ := procOpenClipboard.Call(0)
	if r == 0 {
		return
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()

	byteLen := uintptr(len(u16) * 2)
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return
	}
	dst := unsafe.Slice((*uint16)(ptrFromUintptr(ptr)), len(u16))
	copy(dst, u16)
	procGlobalUnlock.Call(hMem)
	procSetClipboardData.Call(cfUnicodeText, hMem)
}

func createIconFromPNG(pngBytes []byte) uintptr {
	img, _, err := image.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return 0
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return 0
	}
	screenDC, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, screenDC)

	var bi bitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(w)
	bi.BmiHeader.BiHeight = -int32(h)
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = biRGB

	var bits unsafe.Pointer
	hColor, _, _ := procCreateDIBSection.Call(screenDC, uintptr(unsafe.Pointer(&bi)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hColor == 0 || bits == nil {
		return 0
	}
	defer procDeleteObject.Call(hColor)

	dst := unsafe.Slice((*byte)(bits), w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			off := (y*w + x) * 4
			dst[off] = byte(bl >> 8)
			dst[off+1] = byte(g >> 8)
			dst[off+2] = byte(r >> 8)
			dst[off+3] = byte(a >> 8)
		}
	}
	hMask, _, _ := procCreateBitmap.Call(uintptr(w), uintptr(h), 1, 1, 0)
	if hMask == 0 {
		return 0
	}
	defer procDeleteObject.Call(hMask)

	ii := iconInfo{FIcon: 1, HbmMask: hMask, HbmColor: hColor}
	hIcon, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	return hIcon
}

// NativePetWindow owns the Win32 WS_EX_LAYERED HWND, 32bpp PARGB DIBSection, and system tray icon.
// NativePetWindow 托管原生 Win32 透明分层窗口、32bpp 预乘 DIB 画布与系统托盘图标。
type NativePetWindow struct {
	ctrl         *PetController
	hwnd         uintptr
	hIcon        uintptr
	dpiScale     float64
	trackingLeave bool

	// DIB surface owned by UI thread; stagingBuf written by render goroutine under bufMu.
	bufMu      sync.Mutex
	stagingW   int
	stagingH   int
	stagingBuf []byte

	memDC     uintptr
	dibBmp    uintptr
	oldBmp    uintptr
	dibBits   []byte
	dibW      int
	dibH      int

	uiQueueMu sync.Mutex
	uiQueue   []func()
}

var (
	activeNativeWinMu sync.RWMutex
	activeNativeWin   *NativePetWindow
	petWndRegOnce     sync.Once
	petWndClsName     = mustUTF16Ptr("IrisNativeDesktopPetClass")
)

func newNativePetWindow(ctrl *PetController, dpiScale float64) *NativePetWindow {
	return &NativePetWindow{
		ctrl:     ctrl,
		dpiScale: dpiScale,
	}
}

func (w *NativePetWindow) HWND() uintptr {
	return w.hwnd
}

func (w *NativePetWindow) LogicalToPhysical(lw, lh int) (int, int) {
	pw := int(math.Round(float64(lw) * w.dpiScale))
	ph := int(math.Round(float64(lh) * w.dpiScale))
	if pw < 120 {
		pw = 120
	}
	if ph < 200 {
		ph = 200
	}
	return pw, ph
}

func (w *NativePetWindow) RunOnUI(fn func()) {
	if fn == nil || w.hwnd == 0 {
		return
	}
	w.uiQueueMu.Lock()
	w.uiQueue = append(w.uiQueue, fn)
	w.uiQueueMu.Unlock()
	procPostMessageW.Call(w.hwnd, wmAppRun, 0, 0)
}

func (w *NativePetWindow) drainUIQueue() {
	for {
		w.uiQueueMu.Lock()
		if len(w.uiQueue) == 0 {
			w.uiQueueMu.Unlock()
			return
		}
		batch := w.uiQueue
		w.uiQueue = nil
		w.uiQueueMu.Unlock()
		for _, fn := range batch {
			fn()
		}
	}
}

// SubmitFrame copies a rendered BGRA frame into staging and schedules UpdateLayeredWindow on the UI thread.
func (w *NativePetWindow) SubmitFrame(buf []byte, width, height int) {
	if w.hwnd == 0 || len(buf) < width*height*4 {
		return
	}
	w.bufMu.Lock()
	need := width * height * 4
	if len(w.stagingBuf) != need {
		w.stagingBuf = make([]byte, need)
	}
	copy(w.stagingBuf, buf[:need])
	w.stagingW = width
	w.stagingH = height
	w.bufMu.Unlock()
	procPostMessageW.Call(w.hwnd, wmAppPresent, 0, 0)
}

func (w *NativePetWindow) ensureDIB(width, height int) bool {
	if w.memDC != 0 && w.dibBmp != 0 && w.dibW == width && w.dibH == height {
		return true
	}
	w.destroyDIB()
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return false
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return false
	}
	var bi bitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(width)
	bi.BmiHeader.BiHeight = -int32(height) // top-down DIB
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = biRGB

	var bits unsafe.Pointer
	bmp, _, _ := procCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bi)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		procDeleteDC.Call(memDC)
		return false
	}
	oldBmp, _, _ := procSelectObject.Call(memDC, bmp)
	w.memDC = memDC
	w.dibBmp = bmp
	w.oldBmp = oldBmp
	w.dibBits = unsafe.Slice((*byte)(bits), width*height*4)
	w.dibW = width
	w.dibH = height
	return true
}

func (w *NativePetWindow) destroyDIB() {
	if w.memDC != 0 {
		if w.oldBmp != 0 {
			procSelectObject.Call(w.memDC, w.oldBmp)
			w.oldBmp = 0
		}
		if w.dibBmp != 0 {
			procDeleteObject.Call(w.dibBmp)
			w.dibBmp = 0
		}
		procDeleteDC.Call(w.memDC)
		w.memDC = 0
	}
	w.dibBits = nil
	w.dibW, w.dibH = 0, 0
}

func (w *NativePetWindow) presentStagingOnUI() {
	w.bufMu.Lock()
	sw, sh := w.stagingW, w.stagingH
	if sw <= 0 || sh <= 0 || len(w.stagingBuf) < sw*sh*4 {
		w.bufMu.Unlock()
		return
	}
	if !w.ensureDIB(sw, sh) {
		w.bufMu.Unlock()
		return
	}
	copy(w.dibBits, w.stagingBuf[:sw*sh*4])
	w.bufMu.Unlock()

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return
	}
	defer procReleaseDC.Call(0, screenDC)

	sz := winSize{CX: int32(sw), CY: int32(sh)}
	ptSrc := winPoint{X: 0, Y: 0}
	bf := blendFunction{BlendOp: acSrcOver, SourceConstantAlpha: 255, AlphaFormat: acSrcAlpha}
	procUpdateLayeredWindow.Call(
		w.hwnd,
		screenDC,
		0, // preserve current window screen (x, y)
		uintptr(unsafe.Pointer(&sz)),
		w.memDC,
		uintptr(unsafe.Pointer(&ptSrc)),
		0,
		uintptr(unsafe.Pointer(&bf)),
		ulwAlpha,
	)
}

func (w *NativePetWindow) SetAlwaysOnTop(pinned bool) {
	w.RunOnUI(func() {
		after := hwndNoTopmost
		if pinned {
			after = hwndTopmost
		}
		procSetWindowPos.Call(w.hwnd, after, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	})
}

func (w *NativePetWindow) SetGhostMode(ghost bool) {
	w.RunOnUI(func() {
		idx := int32(gwlExStyle)
		ex, _, _ := procGetWindowLongPtrW.Call(w.hwnd, uintptr(idx))
		if ghost {
			ex |= wsExTransparent
		} else {
			ex &^= wsExTransparent
		}
		procSetWindowLongPtrW.Call(w.hwnd, uintptr(idx), ex)
	})
}

func (w *NativePetWindow) SetVisible(vis bool) {
	w.RunOnUI(func() {
		if vis {
			procShowWindow.Call(w.hwnd, swShowNA)
		} else {
			procShowWindow.Call(w.hwnd, swHide)
		}
	})
}

func (w *NativePetWindow) Quit() {
	if w.hwnd != 0 {
		procPostMessageW.Call(w.hwnd, wmAppQuit, 0, 0)
	}
}

func (w *NativePetWindow) addTrayIcon() {
	w.hIcon = createIconFromPNG(trayIconPNG)
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = w.hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmAppTray
	nid.HIcon = w.hIcon
	tip, _ := syscall.UTF16FromString("Iris 桌宠")
	copy(nid.SzTip[:], tip)
	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
}

func (w *NativePetWindow) removeTrayIcon() {
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = w.hwnd
	nid.UID = 1
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	if w.hIcon != 0 {
		procDestroyIcon.Call(w.hIcon)
		w.hIcon = 0
	}
}

func (w *NativePetWindow) showTrayMenu() {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	addItem := func(m uintptr, flags uintptr, id uintptr, label string) {
		procAppendMenuW.Call(m, flags, id, uintptr(unsafe.Pointer(mustUTF16Ptr(label))))
	}
	addSep := func(m uintptr) {
		procAppendMenuW.Call(m, mfSeparator, 0, 0)
	}
	chk := func(on bool) uintptr {
		if on {
			return mfString | mfChecked
		}
		return mfString
	}

	c := w.ctrl
	c.mu.RLock()
	audioOn := c.audioEnabled
	strollOn := c.strollEnabled
	ghostOn := c.ghostMode
	pinOn := c.pinned
	c.mu.RUnlock()

	addItem(hMenu, mfString, trayCmdToggleVis, "显示 / 隐藏 Iris")
	addItem(hMenu, mfString, trayCmdHome, "回到记忆工位")
	addItem(hMenu, mfString, trayCmdCorner, "恢复默认右下角")
	addSep(hMenu)
	addItem(hMenu, chk(audioOn), trayCmdAudio, "语音提醒（含德语嘀咕）")
	addItem(hMenu, chk(strollOn), trayCmdStroll, "自主遛弯 & 趴边偷看")
	addItem(hMenu, chk(ghostOn), trayCmdGhost, "完全鼠标穿透")
	addItem(hMenu, chk(pinOn), trayCmdPin, "始终置顶")
	addItem(hMenu, mfString, trayCmdSettings, "偏好设置…")
	addSep(hMenu)

	playSub, _, _ := procCreatePopupMenu.Call()
	addItem(playSub, mfString, trayCmdBehStroll, "沿桌面逛一逛")
	addItem(playSub, mfString, trayCmdBehTop, "趴在活动窗口顶上")
	addItem(playSub, mfString, trayCmdBehBot, "趴在任务栏底边")
	addItem(playSub, mfString, trayCmdBehRight, "去屏幕右边偷看")
	addItem(playSub, mfString, trayCmdBehLeft, "去屏幕左边偷看")
	addItem(hMenu, mfPopup, playSub, "互动玩法")

	sizeSub, _, _ := procCreatePopupMenu.Call()
	addItem(sizeSub, mfString, trayCmdSizeS, "小巧 (190×340)")
	addItem(sizeSub, mfString, trayCmdSizeM, "标准 (240×430)")
	addItem(sizeSub, mfString, trayCmdSizeL, "较大 (300×535)")
	addItem(hMenu, mfPopup, sizeSub, "体型大小")

	testSub, _, _ := procCreatePopupMenu.Call()
	addItem(testSub, mfString, trayCmdStateIdle, "待机 (Idle)")
	addItem(testSub, mfString, trayCmdStateWork, "巴洛克宫廷椅施法 (Working)")
	addItem(testSub, mfString, trayCmdStateAsk, "疑问气泡 (Asking)")
	addItem(testSub, mfString, trayCmdStateDone, "收椅微笑 (Done)")
	addItem(testSub, mfString, trayCmdStateErr, "低头扶额 (Error)")
	addItem(hMenu, mfPopup, testSub, "状态动作预览")

	addSep(hMenu)
	addItem(hMenu, mfString, trayCmdQuit, "退出桌宠")

	cx, cy, _ := getCursorPos()
	procSetForegroundWindow.Call(w.hwnd)
	cmd, _, _ := procTrackPopupMenuEx.Call(hMenu, tpmRightButton|tpmReturnCmd|tpmBottomAlign, uintptr(cx), uintptr(cy), w.hwnd, 0)
	switch cmd {
	case trayCmdToggleVis:
		c.toggleVisible()
	case trayCmdHome:
		c.returnHome(false)
	case trayCmdCorner:
		c.returnHome(true)
	case trayCmdAudio:
		c.executeAction("toggle_audio", "")
	case trayCmdStroll:
		c.executeAction("toggle_stroll", "")
	case trayCmdGhost:
		c.toggleGhostMode()
	case trayCmdPin:
		c.executeAction("toggle_pin", "")
	case trayCmdSettings:
		c.openSettingsUI()
	case trayCmdBehStroll:
		c.executeAction("behavior", "stroll")
	case trayCmdBehTop:
		c.executeAction("behavior", "peek_window_top")
	case trayCmdBehBot:
		c.executeAction("behavior", "peek_bottom")
	case trayCmdBehRight:
		c.executeAction("behavior", "peek_right")
	case trayCmdBehLeft:
		c.executeAction("behavior", "peek_left")
	case trayCmdSizeS:
		c.executeAction("size", "s")
	case trayCmdSizeM:
		c.executeAction("size", "m")
	case trayCmdSizeL:
		c.executeAction("size", "l")
	case trayCmdStateIdle:
		go c.sendManualState("idle")
	case trayCmdStateWork:
		go c.sendManualState("working")
	case trayCmdStateAsk:
		go c.sendManualState("asking")
	case trayCmdStateDone:
		go c.sendManualState("done")
	case trayCmdStateErr:
		go c.sendManualState("error")
	case trayCmdQuit:
		c.executeAction("quit", "")
	}
}

// Run creates the Win32 layered window on a locked OS thread and executes the Windows message loop.
func (w *NativePetWindow) Run(onReady func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	petWndRegOnce.Do(func() {
		wc := wndClassExW{
			CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			LpfnWndProc:   syscall.NewCallback(petWndProc),
			HInstance:     hInst,
			HCursor:       loadStandardCursor(idcArrow),
			LpszClassName: petWndClsName,
		}
		procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	})

	activeNativeWinMu.Lock()
	activeNativeWin = w
	activeNativeWinMu.Unlock()

	physW, physH := w.LogicalToPhysical(w.ctrl.width, w.ctrl.height)
	hx, hy := w.ctrl.homePositionForSize(physW, physH)

	exStyle := uintptr(wsExLayered | wsExToolWindow | wsExNoActivate)
	if w.ctrl.pinned {
		exStyle |= wsExTopmost
	}
	hwnd, _, _ := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(petWndClsName)),
		uintptr(unsafe.Pointer(mustUTF16Ptr("Iris"))),
		wsPopup,
		uintptr(hx), uintptr(hy), uintptr(physW), uintptr(physH),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return syscall.GetLastError()
	}
	w.hwnd = hwnd
	w.addTrayIcon()
	procShowWindow.Call(hwnd, swShowNA)

	if onReady != nil {
		onReady()
	}

	var msg winMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	w.removeTrayIcon()
	w.destroyDIB()
	return nil
}

func signedLoHi16(lp uintptr) (int, int) {
	x := int(int16(lp & 0xFFFF))
	y := int(int16((lp >> 16) & 0xFFFF))
	return x, y
}

func petWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	activeNativeWinMu.RLock()
	w := activeNativeWin
	activeNativeWinMu.RUnlock()

	if w != nil && (w.hwnd == 0 || hwnd == w.hwnd) {
		switch msg {
		case wmAppRun:
			w.drainUIQueue()
			return 0
		case wmAppPresent:
			w.presentStagingOnUI()
			return 0
		case wmAppQuit:
			procDestroyWindow.Call(hwnd)
			return 0
		case wmDestroy:
			procPostQuitMessage.Call(0)
			return 0
		case wmAppTray:
			if lParam == wmLButtonUp {
				w.ctrl.toggleVisible()
			} else if lParam == wmRButtonUp {
				w.showTrayMenu()
			}
			return 0
		case wmLButtonDown:
			x, y := signedLoHi16(lParam)
			procSetCapture.Call(hwnd)
			w.ctrl.onMouseDown(x, y)
			return 0
		case wmMouseMove:
			x, y := signedLoHi16(lParam)
			if !w.trackingLeave {
				tme := trackMouseEventStruct{
					CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
					DwFlags:   tmeLeave,
					HwndTrack: hwnd,
				}
				procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
				w.trackingLeave = true
			}
			w.ctrl.onMouseMove(x, y)
			return 0
		case wmLButtonUp:
			x, y := signedLoHi16(lParam)
			// Must dispatch onMouseUp BEFORE ReleaseCapture, because ReleaseCapture synchronously
			// sends WM_CAPTURECHANGED which clears ptrDown!
			w.ctrl.onMouseUp(x, y)
			procReleaseCapture.Call()
			return 0
		case wmCaptureChanged:
			w.ctrl.onMouseCaptureLost()
			return 0
		case wmMouseLeave:
			w.trackingLeave = false
			w.ctrl.onMouseLeave()
			return 0
		case wmRButtonUp:
			x, y := signedLoHi16(lParam)
			w.ctrl.onRightClick(x, y)
			return 0
		case wmSetCursor:
			if w.ctrl.isHoveringInteractive() {
				procSetCursor.Call(loadStandardCursor(idcHand))
			} else {
				procSetCursor.Call(loadStandardCursor(idcArrow))
			}
			return 1
		}
	}

	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}
