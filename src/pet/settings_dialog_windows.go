//go:build windows

package main

import (
	"fmt"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	procGetClientRect  = modUser32.NewProc("GetClientRect")
	procFillRect       = modUser32.NewProc("FillRect")
	procBeginPaint     = modUser32.NewProc("BeginPaint")
	procEndPaint       = modUser32.NewProc("EndPaint")
	procFrameRect      = modUser32.NewProc("FrameRect")
	procInvalidateRect = modUser32.NewProc("InvalidateRect")
	procSetWindowTextW = modUser32.NewProc("SetWindowTextW")
	procEllipse        = modGdi32.NewProc("Ellipse")
)

const (
	ctrlIDFreqBase  = 3010 // 3010..3013 for quiet/relaxed/normal/lively segmented pills
	ctrlIDFreqHint  = 3019
	ctrlIDVolHint   = 3020
	ctrlIDSelfEdit  = 3002
	ctrlIDUserEdit  = 3003
	ctrlIDBtnSave   = 3004
	ctrlIDBtnCancel = 3005

	dwmwaUseImmersiveDarkMode = 20
	dwmwaCornerPreference     = 33
	dwmwaBorderColor          = 34
	dwmwcpRound               = 2

	wsChild       = 0x40000000
	wsVisible     = 0x10000000
	wsTabStop     = 0x00010000
	wsCaption     = 0x00C00000
	wsSysMenu     = 0x00080000
	esAutoHScroll = 0x0080
	bsOwnerDraw   = 0x0000000B

	emSetLimitText = 0x00C5
	emSetMargins   = 0x00D3
	ecLeftMargin   = 0x0001
	ecRightMargin  = 0x0002
	wmPaint        = 0x000F
	wmEraseBkgnd   = 0x0014
	wmSetFont      = 0x0030
	wmCtlColorDlg  = 0x0136
	wmCtlColorEdit = 0x0133
	wmCtlColorStat = 0x0138
	wmDrawItem     = 0x002B
	wmCommand      = 0x0111
	wmClose        = 0x0010
	wmDestroy      = 0x0002
	wmKeyDown      = 0x0100
	vkEscape       = 0x1B
	vkReturn       = 0x0D
	odsSelected    = 0x0001
)

type drawItemStruct struct {
	CtlType    uint32
	CtlID      uint32
	ItemID     uint32
	ItemAction uint32
	ItemState  uint32
	HwndItem   uintptr
	HDC        uintptr
	RcItem     winRect
	ItemData   uintptr
}

type paintStruct struct {
	HDC        uintptr
	FErase     int32
	RcPaint    winRect
	FRestore   int32
	FIncUpdate int32
	RgbReserve [32]byte
}

var (
	settingsDlgMu    sync.Mutex
	settingsDlgState *settingsDialog
	settingsRegOnce  sync.Once
	settingsClsName  = mustUTF16Ptr("IrisSettingsDialogClass")

	freqKeys        = []string{"quiet", "relaxed", "normal", "lively"}
	freqShortLabels = []string{"很安静", "从容", "适中", "活泼"}
	freqHints       = []string{
		"随机活动频率 · 8–15 分钟",
		"随机活动频率 · 4–8 分钟",
		"随机活动频率 · 2–4 分钟",
		"随机活动频率 · 1–2 分钟",
	}
)

type settingsDialog struct {
	hwnd         uintptr
	dpiScale     float64
	hFreqHint    uintptr
	hFreqBtns    [4]uintptr
	selectedFreq int
	hVolHint     uintptr
	volRect      winRect // interactive slider hit/paint rect
	volume       int     // 0..100
	volDragging  bool
	hEditSelf    uintptr
	hEditUser    uintptr
	hFont        uintptr
	hFontBold    uintptr
	hFontSmall   uintptr
	hBrushBg     uintptr
	hBrushInput  uintptr
	hBrushBorder uintptr
	editSelfRect winRect
	editUserRect winRect
	onSave       func(freq string, volume int, selfName, userName string)
}

func colorRef(r, g, b uint8) uintptr {
	return uintptr(uint32(r) | uint32(g)<<8 | uint32(b)<<16)
}

func formatVolHint(vol int) string {
	if vol <= 0 {
		return "语音提醒音量 · 静音 (0%)"
	}
	return fmt.Sprintf("语音提醒音量 · %d%%", vol)
}

func openSettingsDialog(ownerHwnd uintptr, dpiScale float64, curFreq string, curVol int, curSelf, curUser string, onSave func(freq string, volume int, selfName, userName string)) {
	settingsDlgMu.Lock()
	if settingsDlgState != nil && settingsDlgState.hwnd != 0 {
		h := settingsDlgState.hwnd
		settingsDlgMu.Unlock()
		procSetForegroundWindow.Call(h)
		return
	}
	settingsDlgMu.Unlock()

	if dpiScale < 1.0 {
		dpiScale = 1.0
	}
	curVol = clampInt(curVol, 0, 100)
	sc := func(v int) int32 { return int32(float64(v)*dpiScale + 0.5) }

	hInst, _, _ := procGetModuleHandleW.Call(0)
	hBgClass, _, _ := procCreateSolidBrush.Call(colorRef(20, 18, 36))
	settingsRegOnce.Do(func() {
		wc := wndClassExW{
			CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			LpfnWndProc:   syscall.NewCallback(settingsWndProc),
			HInstance:     hInst,
			HCursor:       loadStandardCursor(idcArrow),
			HbrBackground: hBgClass,
			LpszClassName: settingsClsName,
		}
		procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	})

	dlgW := sc(296)
	dlgH := sc(332)
	wa := getWorkArea()
	x := (wa.Left + wa.Right - dlgW) / 2
	y := (wa.Top + wa.Bottom - dlgH) / 2
	if rc, ok := getWindowRect(ownerHwnd); ok {
		x = (rc.Left+rc.Right)/2 - dlgW/2
		y = (rc.Top+rc.Bottom)/2 - dlgH/2
	}
	x = int32(clampInt(int(x), int(wa.Left)+16, int(wa.Right-dlgW)-16))
	y = int32(clampInt(int(y), int(wa.Top)+16, int(wa.Bottom-dlgH)-16))

	selIdx := 1
	for i, k := range freqKeys {
		if k == curFreq {
			selIdx = i
			break
		}
	}

	dlg := &settingsDialog{
		dpiScale:     dpiScale,
		selectedFreq: selIdx,
		volume:       curVol,
		onSave:       onSave,
	}
	dlg.hBrushBg, _, _ = procCreateSolidBrush.Call(colorRef(20, 18, 36))
	dlg.hBrushInput, _, _ = procCreateSolidBrush.Call(colorRef(34, 31, 58))
	dlg.hBrushBorder, _, _ = procCreateSolidBrush.Call(colorRef(118, 104, 188))
	dlg.hFont = createGdiFont(int32(float64(14)*dpiScale), fwNormal)
	dlg.hFontBold = createGdiFont(int32(float64(14)*dpiScale), fwSemiBold)
	dlg.hFontSmall = createGdiFont(int32(float64(13)*dpiScale), fwNormal)

	settingsDlgMu.Lock()
	settingsDlgState = dlg
	settingsDlgMu.Unlock()

	hwnd, _, _ := procCreateWindowExW.Call(
		wsExTopmost|wsExToolWindow,
		uintptr(unsafe.Pointer(settingsClsName)),
		uintptr(unsafe.Pointer(mustUTF16Ptr("Iris 桌宠偏好设置"))),
		wsPopup|wsCaption|wsSysMenu,
		uintptr(x), uintptr(y), uintptr(dlgW), uintptr(dlgH),
		ownerHwnd, 0, hInst, 0,
	)
	if hwnd == 0 {
		dlg.cleanup()
		return
	}
	dlg.hwnd = hwnd

	dark := uint32(1)
	procDwmSetWindowAttr.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), unsafe.Sizeof(dark))
	corner := uint32(dwmwcpRound)
	procDwmSetWindowAttr.Call(hwnd, dwmwaCornerPreference, uintptr(unsafe.Pointer(&corner)), unsafe.Sizeof(corner))
	rimCol := uint32(colorRef(124, 106, 246))
	procDwmSetWindowAttr.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&rimCol)), unsafe.Sizeof(rimCol))

	var clientRC winRect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&clientRC)))
	pad := sc(16)
	cw := (clientRC.Right - clientRC.Left) - pad*2
	if cw < sc(180) {
		cw = dlgW - pad*2 - sc(16)
	}

	makeCtrl := func(cls, text string, style uintptr, cx, cy, w, h int32, id uintptr, font uintptr) uintptr {
		c, _, _ := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(mustUTF16Ptr(cls))),
			uintptr(unsafe.Pointer(mustUTF16Ptr(text))),
			wsChild|wsVisible|style,
			uintptr(cx), uintptr(cy), uintptr(w), uintptr(h),
			hwnd, id, hInst, 0,
		)
		if c != 0 && font != 0 {
			procSendMessageW.Call(c, wmSetFont, font, 1)
		}
		return c
	}

	curY := sc(14)
	dlg.hVolHint = makeCtrl("STATIC", formatVolHint(curVol), 0, pad, curY, cw, sc(18), ctrlIDVolHint, dlg.hFont)
	curY += sc(22)
	dlg.volRect = winRect{Left: pad, Top: curY, Right: pad + cw, Bottom: curY + sc(22)}

	curY += sc(34)
	dlg.hFreqHint = makeCtrl("STATIC", freqHints[selIdx], 0, pad, curY, cw, sc(18), ctrlIDFreqHint, dlg.hFont)
	curY += sc(22)
	segGap := sc(6)
	segW := (cw - segGap*3) / 4
	segH := sc(28)
	for i := 0; i < 4; i++ {
		dlg.hFreqBtns[i] = makeCtrl("BUTTON", freqShortLabels[i], bsOwnerDraw|wsTabStop, pad+int32(i)*(segW+segGap), curY, segW, segH, uintptr(ctrlIDFreqBase+i), dlg.hFontSmall)
	}

	curY += sc(40)
	makeCtrl("STATIC", "对自己的称谓 (%Self%)", 0, pad, curY, cw, sc(18), 0, dlg.hFont)
	curY += sc(22)
	editH := sc(24)
	dlg.hEditSelf = makeCtrl("EDIT", curSelf, esAutoHScroll|wsTabStop, pad+sc(1), curY+sc(1), cw-sc(2), editH, ctrlIDSelfEdit, dlg.hFont)
	dlg.editSelfRect = winRect{Left: pad, Top: curY, Right: pad + cw, Bottom: curY + editH + sc(2)}
	procSendMessageW.Call(dlg.hEditSelf, emSetLimitText, 16, 0)
	margin := uintptr(sc(6)) | (uintptr(sc(6)) << 16)
	procSendMessageW.Call(dlg.hEditSelf, emSetMargins, ecLeftMargin|ecRightMargin, margin)

	curY += sc(38)
	makeCtrl("STATIC", "对你的称谓 (%User%)", 0, pad, curY, cw, sc(18), 0, dlg.hFont)
	curY += sc(22)
	dlg.hEditUser = makeCtrl("EDIT", curUser, esAutoHScroll|wsTabStop, pad+sc(1), curY+sc(1), cw-sc(2), editH, ctrlIDUserEdit, dlg.hFont)
	dlg.editUserRect = winRect{Left: pad, Top: curY, Right: pad + cw, Bottom: curY + editH + sc(2)}
	procSendMessageW.Call(dlg.hEditUser, emSetLimitText, 16, 0)
	procSendMessageW.Call(dlg.hEditUser, emSetMargins, ecLeftMargin|ecRightMargin, margin)

	curY += sc(40)
	btnGap := sc(12)
	btnW := (cw - btnGap) / 2
	btnH := sc(32)
	makeCtrl("BUTTON", "取消", bsOwnerDraw|wsTabStop, pad, curY, btnW, btnH, ctrlIDBtnCancel, dlg.hFont)
	makeCtrl("BUTTON", "保存", bsOwnerDraw|wsTabStop, pad+btnW+btnGap, curY, btnW, btnH, ctrlIDBtnSave, dlg.hFontBold)

	procShowWindow.Call(hwnd, swShow)
	procSetForegroundWindow.Call(hwnd)
}

func (d *settingsDialog) cleanup() {
	for _, h := range []uintptr{d.hFont, d.hFontBold, d.hFontSmall, d.hBrushBg, d.hBrushInput, d.hBrushBorder} {
		if h != 0 {
			procDeleteObject.Call(h)
		}
	}
	d.hFont, d.hFontBold, d.hFontSmall = 0, 0, 0
	d.hBrushBg, d.hBrushInput, d.hBrushBorder = 0, 0, 0
	settingsDlgMu.Lock()
	if settingsDlgState == d {
		settingsDlgState = nil
	}
	settingsDlgMu.Unlock()
}

func (d *settingsDialog) updateVolumeFromX(mx int32) {
	pad := int32(float64(7)*d.dpiScale + 0.5)
	x0 := d.volRect.Left + pad
	x1 := d.volRect.Right - pad
	span := x1 - x0
	if span < 10 {
		return
	}
	vol := int(float64(mx-x0)/float64(span)*100.0 + 0.5)
	vol = clampInt(vol, 0, 100)
	if vol != d.volume {
		d.volume = vol
		procSetWindowTextW.Call(d.hVolHint, uintptr(unsafe.Pointer(mustUTF16Ptr(formatVolHint(vol)))))
		procInvalidateRect.Call(d.hwnd, uintptr(unsafe.Pointer(&d.volRect)), 0)
		procInvalidateRect.Call(d.hVolHint, 0, 1)
	}
}

func (d *settingsDialog) paintVolumeSlider(hdc uintptr) {
	rc := d.volRect
	if rc.Right <= rc.Left {
		return
	}
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), d.hBrushBg)
	sc := func(v float64) int32 { return int32(v*d.dpiScale + 0.5) }

	pad := sc(7)
	tx0 := rc.Left + pad
	tx1 := rc.Right - pad
	cy := (rc.Top + rc.Bottom) / 2
	th := sc(3)
	if th < 2 {
		th = 2
	}

	// Background track.
	trackBg, _, _ := procCreateSolidBrush.Call(colorRef(54, 50, 82))
	trackPen, _, _ := procCreatePen.Call(0, 1, colorRef(54, 50, 82))
	oldB, _, _ := procSelectObject.Call(hdc, trackBg)
	oldP, _, _ := procSelectObject.Call(hdc, trackPen)
	procRoundRect.Call(hdc, uintptr(tx0), uintptr(cy-th), uintptr(tx1), uintptr(cy+th), uintptr(th*2), uintptr(th*2))
	procSelectObject.Call(hdc, oldB)
	procSelectObject.Call(hdc, oldP)
	procDeleteObject.Call(trackBg)
	procDeleteObject.Call(trackPen)

	// Active purple filled portion.
	knobX := tx0 + int32(float64(tx1-tx0)*float64(d.volume)/100.0+0.5)
	if knobX > tx0+2 {
		fillBg, _, _ := procCreateSolidBrush.Call(colorRef(124, 106, 246))
		fillPen, _, _ := procCreatePen.Call(0, 1, colorRef(124, 106, 246))
		oldB, _, _ = procSelectObject.Call(hdc, fillBg)
		oldP, _, _ = procSelectObject.Call(hdc, fillPen)
		procRoundRect.Call(hdc, uintptr(tx0), uintptr(cy-th), uintptr(knobX), uintptr(cy+th), uintptr(th*2), uintptr(th*2))
		procSelectObject.Call(hdc, oldB)
		procSelectObject.Call(hdc, oldP)
		procDeleteObject.Call(fillBg)
		procDeleteObject.Call(fillPen)
	}

	// Circular white-lavender knob.
	kr := sc(7)
	knobBg, _, _ := procCreateSolidBrush.Call(colorRef(248, 246, 255))
	knobPenCol := colorRef(124, 106, 246)
	if d.volume == 0 {
		knobPenCol = colorRef(140, 134, 172)
	}
	knobPen, _, _ := procCreatePen.Call(0, 2, knobPenCol)
	oldB, _, _ = procSelectObject.Call(hdc, knobBg)
	oldP, _, _ = procSelectObject.Call(hdc, knobPen)
	procEllipse.Call(hdc, uintptr(knobX-kr), uintptr(cy-kr), uintptr(knobX+kr), uintptr(cy+kr))
	procSelectObject.Call(hdc, oldB)
	procSelectObject.Call(hdc, oldP)
	procDeleteObject.Call(knobBg)
	procDeleteObject.Call(knobPen)
}

func getWindowTextString(hwnd uintptr) string {
	buf := make([]uint16, 64)
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return strings.TrimSpace(syscall.UTF16ToString(buf[:n]))
}

func drawDarkPillButton(hdc uintptr, rc winRect, bgBrush, fillCol, borderCol, textCol uintptr, label string) {
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), bgBrush)
	bg, _, _ := procCreateSolidBrush.Call(fillCol)
	pen, _, _ := procCreatePen.Call(0, 1, borderCol)
	oldB, _, _ := procSelectObject.Call(hdc, bg)
	oldP, _, _ := procSelectObject.Call(hdc, pen)
	procRoundRect.Call(hdc, uintptr(rc.Left), uintptr(rc.Top), uintptr(rc.Right), uintptr(rc.Bottom), 12, 12)
	procSelectObject.Call(hdc, oldB)
	procSelectObject.Call(hdc, oldP)
	procDeleteObject.Call(bg)
	procDeleteObject.Call(pen)

	procSetBkMode.Call(hdc, 1)
	procSetTextColor.Call(hdc, textCol)
	u16, _ := syscall.UTF16FromString(label)
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&rc)), 0x25)
}

func settingsWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	settingsDlgMu.Lock()
	dlg := settingsDlgState
	settingsDlgMu.Unlock()

	if dlg != nil && hwnd == dlg.hwnd {
		switch msg {
		case wmEraseBkgnd:
			var rc winRect
			procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			procFillRect.Call(wParam, uintptr(unsafe.Pointer(&rc)), dlg.hBrushBg)
			return 1
		case wmPaint:
			var ps paintStruct
			hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			var rc winRect
			procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), dlg.hBrushBg)
			dlg.paintVolumeSlider(hdc)
			if dlg.editSelfRect.Right > dlg.editSelfRect.Left {
				procFrameRect.Call(hdc, uintptr(unsafe.Pointer(&dlg.editSelfRect)), dlg.hBrushBorder)
			}
			if dlg.editUserRect.Right > dlg.editUserRect.Left {
				procFrameRect.Call(hdc, uintptr(unsafe.Pointer(&dlg.editUserRect)), dlg.hBrushBorder)
			}
			procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			return 0
		case wmLButtonDown:
			mx, my := signedLoHi16(lParam)
			if int32(mx) >= dlg.volRect.Left-4 && int32(mx) <= dlg.volRect.Right+4 &&
				int32(my) >= dlg.volRect.Top-4 && int32(my) <= dlg.volRect.Bottom+4 {
				dlg.volDragging = true
				procSetCapture.Call(hwnd)
				dlg.updateVolumeFromX(int32(mx))
				return 0
			}
		case wmMouseMove:
			if dlg.volDragging {
				mx, _ := signedLoHi16(lParam)
				dlg.updateVolumeFromX(int32(mx))
				return 0
			}
		case wmLButtonUp:
			if dlg.volDragging {
				dlg.volDragging = false
				procReleaseCapture.Call()
				return 0
			}
		case wmCaptureChanged:
			dlg.volDragging = false
			return 0
		case wmCtlColorDlg, wmCtlColorStat:
			procSetTextColor.Call(wParam, colorRef(224, 218, 255))
			procSetBkMode.Call(wParam, 1)
			return dlg.hBrushBg
		case wmCtlColorEdit:
			procSetTextColor.Call(wParam, colorRef(255, 255, 255))
			procSetBkColor.Call(wParam, colorRef(34, 31, 58))
			return dlg.hBrushInput
		case wmDrawItem:
			dis := (*drawItemStruct)(ptrFromUintptr(lParam))
			isDown := (dis.ItemState & odsSelected) != 0

			if dis.CtlID >= ctrlIDFreqBase && dis.CtlID < ctrlIDFreqBase+4 {
				idx := int(dis.CtlID - ctrlIDFreqBase)
				active := idx == dlg.selectedFreq
				fillCol := colorRef(34, 31, 58)
				borderCol := colorRef(92, 82, 140)
				textCol := colorRef(218, 212, 245)
				if active {
					fillCol = colorRef(124, 106, 246)
					borderCol = colorRef(186, 168, 255)
					textCol = colorRef(255, 255, 255)
				} else if isDown {
					fillCol = colorRef(54, 48, 86)
				}
				drawDarkPillButton(dis.HDC, dis.RcItem, dlg.hBrushBg, fillCol, borderCol, textCol, freqShortLabels[idx])
				return 1
			}

			isSave := dis.CtlID == ctrlIDBtnSave
			if isSave {
				fill := colorRef(124, 106, 246)
				if isDown {
					fill = colorRef(104, 86, 224)
				}
				drawDarkPillButton(dis.HDC, dis.RcItem, dlg.hBrushBg, fill, colorRef(176, 156, 255), colorRef(255, 255, 255), "保存")
			} else {
				fill := colorRef(36, 33, 60)
				if isDown {
					fill = colorRef(54, 48, 86)
				}
				drawDarkPillButton(dis.HDC, dis.RcItem, dlg.hBrushBg, fill, colorRef(92, 82, 140), colorRef(238, 234, 255), "取消")
			}
			return 1
		case wmCommand:
			ctrlID := int(uint16(wParam & 0xFFFF))
			if ctrlID >= ctrlIDFreqBase && ctrlID < ctrlIDFreqBase+4 {
				dlg.selectedFreq = ctrlID - ctrlIDFreqBase
				procSetWindowTextW.Call(dlg.hFreqHint, uintptr(unsafe.Pointer(mustUTF16Ptr(freqHints[dlg.selectedFreq]))))
				for i := 0; i < 4; i++ {
					if dlg.hFreqBtns[i] != 0 {
						procInvalidateRect.Call(dlg.hFreqBtns[i], 0, 1)
					}
				}
				procInvalidateRect.Call(dlg.hFreqHint, 0, 1)
				return 0
			}
			if ctrlID == ctrlIDBtnCancel {
				procDestroyWindow.Call(hwnd)
				return 0
			}
			if ctrlID == ctrlIDBtnSave {
				freq := "relaxed"
				if dlg.selectedFreq >= 0 && dlg.selectedFreq < len(freqKeys) {
					freq = freqKeys[dlg.selectedFreq]
				}
				selfName := getWindowTextString(dlg.hEditSelf)
				userName := getWindowTextString(dlg.hEditUser)
				if dlg.onSave != nil {
					dlg.onSave(freq, dlg.volume, selfName, userName)
				}
				procDestroyWindow.Call(hwnd)
				return 0
			}
		case wmKeyDown:
			if wParam == vkEscape {
				procDestroyWindow.Call(hwnd)
				return 0
			}
			if wParam == vkReturn {
				procSendMessageW.Call(hwnd, wmCommand, ctrlIDBtnSave, 0)
				return 0
			}
		case wmClose:
			procDestroyWindow.Call(hwnd)
			return 0
		case wmDestroy:
			dlg.cleanup()
			return 0
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func createGdiFont(pxHeight int32, weight int32) uintptr {
	var lf logFontW
	lf.Height = -pxHeight
	lf.Weight = weight
	lf.CharSet = defaultCharset
	lf.Quality = antialiasedQuality
	face, _ := syscall.UTF16FromString("Microsoft YaHei UI")
	copy(lf.FaceName[:], face)
	h, _, _ := procCreateFontIndirectW.Call(uintptr(unsafe.Pointer(&lf)))
	return h
}
