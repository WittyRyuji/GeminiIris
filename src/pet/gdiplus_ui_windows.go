//go:build windows

package main

import (
	"fmt"
	"math"
	"sync"
	"syscall"
	"unsafe"
)

var (
	modGdiplus                  = syscall.NewLazyDLL("gdiplus.dll")
	modGdi32                    = syscall.NewLazyDLL("gdi32.dll")
	procGdiplusStartup          = modGdiplus.NewProc("GdiplusStartup")
	procGdiplusShutdown         = modGdiplus.NewProc("GdiplusShutdown")
	procGdipCreateBitmapScan0   = modGdiplus.NewProc("GdipCreateBitmapFromScan0")
	procGdipGetImgGraphicsCtx   = modGdiplus.NewProc("GdipGetImageGraphicsContext")
	procGdipDisposeImage        = modGdiplus.NewProc("GdipDisposeImage")
	procGdipDeleteGraphics      = modGdiplus.NewProc("GdipDeleteGraphics")
	procGdipSetTextHint         = modGdiplus.NewProc("GdipSetTextRenderingHint")
	procGdipSetCompositingMode  = modGdiplus.NewProc("GdipSetCompositingMode")
	procGdipCreateFontLogfontW  = modGdiplus.NewProc("GdipCreateFontFromLogfontW")
	procGdipDeleteFont          = modGdiplus.NewProc("GdipDeleteFont")
	procGdipCreateSolidFill     = modGdiplus.NewProc("GdipCreateSolidFill")
	procGdipDeleteBrush         = modGdiplus.NewProc("GdipDeleteBrush")
	procGdipCreateStringFormat  = modGdiplus.NewProc("GdipCreateStringFormat")
	procGdipDeleteStringFormat  = modGdiplus.NewProc("GdipDeleteStringFormat")
	procGdipSetStrFmtAlign      = modGdiplus.NewProc("GdipSetStringFormatAlign")
	procGdipSetStrFmtLineAlign  = modGdiplus.NewProc("GdipSetStringFormatLineAlign")
	procGdipMeasureString       = modGdiplus.NewProc("GdipMeasureString")
	procGdipDrawString          = modGdiplus.NewProc("GdipDrawString")
	procGetDC                   = modUser32.NewProc("GetDC")
	procReleaseDC               = modUser32.NewProc("ReleaseDC")
)

const (
	pixelFormat32bppPARGB      = 0x000E200B
	textHintAntiAliasGridFit   = 3
	compositingModeSourceOver  = 0
	stringAlignNear            = 0
	stringAlignCenter          = 1
	stringAlignFar             = 2
	fwNormal                   = 400
	fwSemiBold                 = 600
	fwBold                     = 700
	defaultCharset             = 1
	outTTPrecis                = 4
	clipDefaultPrecis          = 0
	antialiasedQuality         = 4
)

type gdiplusStartupInput struct {
	GdiplusVersion           uint32
	DebugEventCallback       uintptr
	SuppressBackgroundThread int32
	SuppressExternalCodecs   int32
}

type rectF struct {
	X, Y, W, H float32
}

type logFontW struct {
	Height         int32
	Width          int32
	Escapement     int32
	Orientation    int32
	Weight         int32
	Italic         byte
	Underline      byte
	StrikeOut      byte
	CharSet        byte
	OutPrecision   byte
	ClipPrecision  byte
	Quality        byte
	PitchAndFamily byte
	FaceName       [32]uint16
}

var (
	gdipInitOnce sync.Once
	gdipToken    uintptr
	gdipInitErr  error
)

func ensureGdiplus() error {
	gdipInitOnce.Do(func() {
		in := gdiplusStartupInput{GdiplusVersion: 1}
		st, _, _ := procGdiplusStartup.Call(uintptr(unsafe.Pointer(&gdipToken)), uintptr(unsafe.Pointer(&in)), 0)
		if st != 0 {
			gdipInitErr = fmt.Errorf("GdiplusStartup status=%d", st)
		}
	})
	return gdipInitErr
}

// argb packs (a, r, g, b) bytes into a GDI+ ARGB uint32.
func argb(a, r, g, b uint8) uint32 {
	return uint32(a)<<24 | uint32(r)<<16 | uint32(g)<<8 | uint32(b)
}

type rgba8 struct {
	R, G, B, A uint8
}

// uiHitRect defines an interactive clickable/hoverable rectangle on the layered window.
type uiHitRect struct {
	ID     string // unique key for hover highlight
	Kind   string // "bubble_close" | "bubble_opt" | "menu_act" | "menu_beh" | "menu_size"
	Action string
	Value  string
	X, Y   int
	W, H   int
}

func (r uiHitRect) contains(px, py int) bool {
	return px >= r.X && px < r.X+r.W && py >= r.Y && py < r.Y+r.H
}

// BubbleState describes the currently visible speech bubble.
type BubbleState struct {
	Visible  bool
	Mode     string // "chat" | "done" | "error" | "asking" | "notice"
	Title    string
	Body     string
	Sub      string
	Options  []string
	Expires  int64 // unix ms; 0 = sticky until closed
}

// ContextMenuState describes the custom starlit-violet right-click menu.
type ContextMenuState struct {
	Open          bool
	AnchorX       int
	AnchorY       int
	AudioEnabled  bool
	AudioVolume   int // 0..100
	StrollEnabled bool
	Pinned        bool
	HoverID       string
}

// SessionNotice represents an unread per-conversation status item for the overhead badge & inbox popover.
type SessionNotice struct {
	ConversationID string   `json:"conversationId"`
	Title          string   `json:"title"`
	State          string   `json:"state"` // "asking" | "error" | "done"
	Detail         string   `json:"detail,omitempty"`
	Question       string   `json:"question,omitempty"`
	Options        []string `json:"options,omitempty"`
	UpdatedAt      int64    `json:"updatedAt"`
}

// UIOverlayInput bundles all state needed to draw speech bubbles, overhead status badges,
// session inbox popovers, and custom context menus onto the BGRA DIBSection.
type UIOverlayInput struct {
	WinW       int
	WinH       int
	DPIScale   float64
	SafeInsets safeInsets
	Behavior   string
	State      string
	CurScale   float64
	Bubble     BubbleState
	Menu       ContextMenuState
	Unread     []SessionNotice
	InboxOpen  bool
	TimeSec    float32
	HoverID    string
}

// blendPremulOver composites straight-alpha (r,g,b,a in 0..1) OVER premultiplied BGRA pixel at dst[off:off+4].
func blendPremulOver(dst []byte, off int, sr, sg, sb, sa float32) {
	if sa <= 0.002 {
		return
	}
	if sa > 1 {
		sa = 1
	}
	inv := 1.0 - sa
	const inv255 = float32(1.0 / 255.0)
	db := float32(dst[off]) * inv255
	dg := float32(dst[off+1]) * inv255
	dr := float32(dst[off+2]) * inv255
	da := float32(dst[off+3]) * inv255

	ob := sb*sa + db*inv
	og := sg*sa + dg*inv
	or := sr*sa + dr*inv
	oa := sa + da*inv
	if oa > 1 {
		oa = 1
	}
	if or > oa {
		or = oa
	}
	if og > oa {
		og = oa
	}
	if ob > oa {
		ob = oa
	}
	dst[off] = uint8(ob*255.0 + 0.5)
	dst[off+1] = uint8(og*255.0 + 0.5)
	dst[off+2] = uint8(or*255.0 + 0.5)
	dst[off+3] = uint8(oa*255.0 + 0.5)
}

func sdRoundBox(px, py, cx, cy, hw, hh, r float32) float32 {
	qx := float32(math.Abs(float64(px-cx))) - hw + r
	qy := float32(math.Abs(float64(py-cy))) - hh + r
	mx := qx
	if mx < 0 {
		mx = 0
	}
	my := qy
	if my < 0 {
		my = 0
	}
	inner := qx
	if qy > inner {
		inner = qy
	}
	if inner > 0 {
		inner = 0
	}
	return float32(math.Sqrt(float64(mx*mx+my*my))) + inner - r
}

// sdDiamond returns exact signed distance to a 45-degree rotated square centered at (cx, cy) with half-diagonal hd.
func sdDiamond(px, py, cx, cy, hd float32) float32 {
	ax := float32(math.Abs(float64(px - cx)))
	ay := float32(math.Abs(float64(py - cy)))
	return (ax + ay - hd) * 0.70710678
}

// drawRoundCardSDF draws an antialiased rounded card with soft drop shadow, fill, 1px crisp border,
// and optional seamless speech-bubble pointer arrow directly into the premultiplied BGRA buffer.
func drawRoundCardSDF(
	dst []byte, winW, winH int,
	x, y, w, h, radius float32,
	fill, border, shadow rgba8,
	shadowOffsetY, shadowSpread float32,
	hasArrow bool, arrowX float32, arrowTop bool, arrowHalfDiag float32,
) {
	cx := x + w*0.5
	cy := y + h*0.5
	hw := w * 0.5
	hh := h * 0.5
	if radius > hw {
		radius = hw
	}
	if radius > hh {
		radius = hh
	}

	arrowCY := y + h
	if arrowTop {
		arrowCY = y
	}

	pad := int(math.Ceil(float64(shadowSpread + shadowOffsetY + arrowHalfDiag + 4)))
	x0 := max(0, int(math.Floor(float64(x)))-pad)
	y0 := max(0, int(math.Floor(float64(y)))-pad)
	x1 := min(winW, int(math.Ceil(float64(x+w)))+pad)
	y1 := min(winH, int(math.Ceil(float64(y+h)))+pad)

	const inv255 = float32(1.0 / 255.0)
	fR, fG, fB, fA := float32(fill.R)*inv255, float32(fill.G)*inv255, float32(fill.B)*inv255, float32(fill.A)*inv255
	bR, bG, bB, bA := float32(border.R)*inv255, float32(border.G)*inv255, float32(border.B)*inv255, float32(border.A)*inv255
	sR, sG, sB, sA := float32(shadow.R)*inv255, float32(shadow.G)*inv255, float32(shadow.B)*inv255, float32(shadow.A)*inv255

	shapeSD := func(px, py float32) float32 {
		d := sdRoundBox(px, py, cx, cy, hw, hh, radius)
		if hasArrow {
			da := sdDiamond(px, py, arrowX, arrowCY, arrowHalfDiag)
			if da < d {
				d = da
			}
		}
		return d
	}

	for py := y0; py < y1; py++ {
		fpy := float32(py) + 0.5
		rowOff := py * winW * 4
		for px := x0; px < x1; px++ {
			fpx := float32(px) + 0.5
			d := shapeSD(fpx, fpy)
			off := rowOff + px*4

			// 1. Soft drop shadow directly under and around the card (no gap between bottom edge and shadow!).
			if sA > 0 && shadowSpread > 0.5 && d > -0.8 {
				ds := shapeSD(fpx, fpy-shadowOffsetY)
				if ds < shadowSpread {
					eff := ds
					if eff < 0 {
						eff = 0
					}
					t := 1.0 - eff/shadowSpread
					shAlpha := sA * t * t * (3.0 - 2.0*t)
					if d < 0.75 {
						shAlpha *= smoothstep32(-0.75, 0.75, d)
					}
					if shAlpha > 0.002 {
						blendPremulOver(dst, off, sR, sG, sB, shAlpha)
					}
				}
			}

			// 2. Interior fill + crisp 1.0px antialiased border.
			if d < 0.85 {
				cov := 1.0 - smoothstep32(-0.6, 0.65, d)
				if cov > 0.002 {
					// Subtle top-to-bottom glassmorphic vertical sheen (+4% highlight at very top).
					vNorm := (fpy - y) / max(1.0, h)
					if vNorm < 0 {
						vNorm = 0
					} else if vNorm > 1 {
						vNorm = 1
					}
					sheen := (1.0 - vNorm) * 0.032
					r := fR + sheen
					g := fG + sheen
					b := fB + sheen*1.4
					if r > 1 {
						r = 1
					}
					if g > 1 {
						g = 1
					}
					if b > 1 {
						b = 1
					}
					blendPremulOver(dst, off, r, g, b, fA*cov)

					// Crisp 1.1px border band strictly inset inside the card (d in [-1.5, -0.05])
					// so light lavender border pixels never spill outside the dark fill onto bright white webpages!
					if bA > 0 && d > -1.55 && d < 0.15 {
						bCov := smoothstep32(-1.55, -0.75, d) * (1.0 - smoothstep32(-0.35, 0.15, d)) * cov
						if bCov > 0.002 {
							blendPremulOver(dst, off, bR, bG, bB, bA*bCov)
						}
					}
				}
			}
		}
	}
}

func drawHLine(dst []byte, winW, winH int, x0, x1, y int, col rgba8) {
	if y < 0 || y >= winH {
		return
	}
	if x0 < 0 {
		x0 = 0
	}
	if x1 > winW {
		x1 = winW
	}
	const inv255 = float32(1.0 / 255.0)
	r, g, b, a := float32(col.R)*inv255, float32(col.G)*inv255, float32(col.B)*inv255, float32(col.A)*inv255
	rowOff := y * winW * 4
	for x := x0; x < x1; x++ {
		blendPremulOver(dst, rowOff+x*4, r, g, b, a)
	}
}

// gdipSurface wraps a GDI+ Graphics context targeting our premultiplied BGRA DIBSection slice directly.
type gdipSurface struct {
	bmp      uintptr
	gfx      uintptr
	screenDC uintptr
}

func openGdipSurface(buf []byte, w, h int) (*gdipSurface, error) {
	if err := ensureGdiplus(); err != nil {
		return nil, err
	}
	if len(buf) < w*h*4 || w <= 0 || h <= 0 {
		return nil, fmt.Errorf("invalid surface %dx%d", w, h)
	}
	var bmp uintptr
	st, _, _ := procGdipCreateBitmapScan0.Call(
		uintptr(w),
		uintptr(h),
		uintptr(w*4),
		uintptr(pixelFormat32bppPARGB),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&bmp)),
	)
	if st != 0 || bmp == 0 {
		return nil, fmt.Errorf("GdipCreateBitmapFromScan0 status=%d", st)
	}
	var gfx uintptr
	st, _, _ = procGdipGetImgGraphicsCtx.Call(bmp, uintptr(unsafe.Pointer(&gfx)))
	if st != 0 || gfx == 0 {
		procGdipDisposeImage.Call(bmp)
		return nil, fmt.Errorf("GdipGetImageGraphicsContext status=%d", st)
	}
	procGdipSetTextHint.Call(gfx, textHintAntiAliasGridFit)
	procGdipSetCompositingMode.Call(gfx, compositingModeSourceOver)
	hdc, _, _ := procGetDC.Call(0)
	return &gdipSurface{bmp: bmp, gfx: gfx, screenDC: hdc}, nil
}

func (s *gdipSurface) close() {
	if s.screenDC != 0 {
		procReleaseDC.Call(0, s.screenDC)
		s.screenDC = 0
	}
	if s.gfx != 0 {
		procGdipDeleteGraphics.Call(s.gfx)
		s.gfx = 0
	}
	if s.bmp != 0 {
		procGdipDisposeImage.Call(s.bmp)
		s.bmp = 0
	}
}

func (s *gdipSurface) createFont(pxHeight int32, weight int32, italic bool) uintptr {
	var lf logFontW
	lf.Height = -pxHeight
	lf.Weight = weight
	if italic {
		lf.Italic = 1
	}
	lf.CharSet = defaultCharset
	lf.OutPrecision = outTTPrecis
	lf.ClipPrecision = clipDefaultPrecis
	lf.Quality = antialiasedQuality
	face, _ := syscall.UTF16FromString("Microsoft YaHei UI")
	copy(lf.FaceName[:], face)
	var font uintptr
	procGdipCreateFontLogfontW.Call(s.screenDC, uintptr(unsafe.Pointer(&lf)), uintptr(unsafe.Pointer(&font)))
	return font
}

func (s *gdipSurface) measureText(text string, font uintptr, maxW float32, hAlign int32) (float32, float32) {
	if text == "" || font == 0 {
		return 0, 0
	}
	u16, err := syscall.UTF16FromString(text)
	if err != nil || len(u16) <= 1 {
		return 0, 0
	}
	var fmtPtr uintptr
	procGdipCreateStringFormat.Call(0, 0, uintptr(unsafe.Pointer(&fmtPtr)))
	if fmtPtr != 0 {
		procGdipSetStrFmtAlign.Call(fmtPtr, uintptr(hAlign))
		defer procGdipDeleteStringFormat.Call(fmtPtr)
	}
	layout := rectF{X: 0, Y: 0, W: maxW, H: 1000}
	var bound rectF
	procGdipMeasureString.Call(
		s.gfx,
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)-1),
		font,
		uintptr(unsafe.Pointer(&layout)),
		fmtPtr,
		uintptr(unsafe.Pointer(&bound)),
		0,
		0,
	)
	return bound.W, bound.H
}

func (s *gdipSurface) drawText(text string, font uintptr, color uint32, box rectF, hAlign, vAlign int32) {
	if text == "" || font == 0 {
		return
	}
	u16, err := syscall.UTF16FromString(text)
	if err != nil || len(u16) <= 1 {
		return
	}
	var brush uintptr
	procGdipCreateSolidFill.Call(uintptr(color), uintptr(unsafe.Pointer(&brush)))
	if brush == 0 {
		return
	}
	defer procGdipDeleteBrush.Call(brush)

	var fmtPtr uintptr
	procGdipCreateStringFormat.Call(0, 0, uintptr(unsafe.Pointer(&fmtPtr)))
	if fmtPtr != 0 {
		procGdipSetStrFmtAlign.Call(fmtPtr, uintptr(hAlign))
		procGdipSetStrFmtLineAlign.Call(fmtPtr, uintptr(vAlign))
		defer procGdipDeleteStringFormat.Call(fmtPtr)
	}
	procGdipDrawString.Call(
		s.gfx,
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)-1),
		font,
		uintptr(unsafe.Pointer(&box)),
		fmtPtr,
		brush,
	)
}

// RenderUIOverlay renders the dark starlit-violet speech bubble and/or custom right-click menu
// onto the premultiplied BGRA buffer, returning all interactive click/hover hit rectangles.
// RenderUIOverlay 在 32bpp 预乘图层上绘制与原版 100% 一致的深紫星夜气泡与自定义右键菜单。
func RenderUIOverlay(dst []byte, in UIOverlayInput) []uiHitRect {
	if !in.Bubble.Visible && !in.Menu.Open && len(in.Unread) == 0 {
		return nil
	}
	surf, err := openGdipSurface(dst, in.WinW, in.WinH)
	if err != nil {
		return nil
	}
	defer surf.close()

	sc := float32(in.DPIScale)
	if sc < 0.85 {
		sc = 1.0
	}
	px := func(v float32) float32 { return v * sc }
	pxI := func(v float32) int { return int(math.Round(float64(v * sc))) }

	var hits []uiHitRect

	// 0. Overhead Anime Vector Emote Badge (✓ Done / ! Error / ? Asking) + expandable Session Inbox Popover.
	if len(in.Unread) > 0 && !in.Menu.Open {
		W := float32(in.WinW)
		H := float32(in.WinH)
		sL := float32(math.Ceil(in.SafeInsets.Left*float64(W))) + px(6)
		sR := float32(math.Ceil(in.SafeInsets.Right*float64(W))) + px(6)
		sT := float32(math.Ceil(in.SafeInsets.Top*float64(H))) + px(6)
		sB := float32(math.Ceil(in.SafeInsets.Bottom*float64(H))) + px(6)

		topState := in.Unread[0].State

		anchorXFrac := float32(0.50)
		headTopFrac := float32(0.164)
		offsetX := px(54)
		switch in.Behavior {
		case "peek_window_top":
			cs := float32(math.Max(0.42, math.Min(1.0, in.CurScale)))
			anchorXFrac = 0.50
			headTopFrac = 0.404 - 0.288*cs
			offsetX = px(48) * cs
		case "peek_bottom":
			anchorXFrac = 0.50
			headTopFrac = 0.627
		case "peek_right":
			anchorXFrac = 0.69
			headTopFrac = 0.261
		case "peek_left":
			anchorXFrac = 0.31
			headTopFrac = 0.261
		default:
			if in.State == "working" {
				headTopFrac = 0.179
			}
		}

		tailOnRight := in.Behavior == "peek_right"
		emoteMargin := px(24)
		cx := anchorXFrac*W + offsetX
		if tailOnRight {
			cx = anchorXFrac*W - px(58)
		}
		cy := headTopFrac*H - px(14)
		if in.Bubble.Visible {
			// Tuck emote neatly beside Iris's right-ear blossom so it never collides with speech bubble.
			cy = headTopFrac*H + px(22)
		}
		if cx+emoteMargin > W-sR {
			cx = W - sR - emoteMargin
		}
		if cx-emoteMargin < sL {
			cx = sL + emoteMargin
		}
		if cy-emoteMargin < sT {
			cy = sT + emoteMargin
		}
		if cy+emoteMargin > H-sB {
			cy = H - sB - emoteMargin
		}

		badgeHit := drawAnimeOverheadEmote(
			dst, in.WinW, in.WinH, surf,
			cx, cy, sc,
			topState, len(in.Unread), in.TimeSec,
			in.HoverID == "badge_toggle", tailOnRight,
		)
		hits = append(hits, badgeHit)

		// Expandable Session Inbox Popover Card when user clicks the overhead emote.
		if in.InboxOpen {
			fHead := surf.createFont(int32(pxI(11.5)), fwSemiBold, false)
			fAct := surf.createFont(int32(pxI(10.0)), fwSemiBold, false)
			fRowT := surf.createFont(int32(pxI(11.0)), fwSemiBold, false)
			fRowD := surf.createFont(int32(pxI(9.8)), fwNormal, false)
			defer procGdipDeleteFont.Call(fHead)
			defer procGdipDeleteFont.Call(fAct)
			defer procGdipDeleteFont.Call(fRowT)
			defer procGdipDeleteFont.Call(fRowD)

			maxRows := len(in.Unread)
			if maxRows > 4 {
				maxRows = 4
			}
			availW := W - sL - sR
			pw := px(198)
			if pw > availW && availW >= px(138) {
				pw = availW
			}
			pad := px(8)
			headH := px(22)
			rowH := px(36)
			rowGap := px(4)
			ph := pad*2 + headH + px(5) + float32(maxRows)*rowH + float32(max(0, maxRows-1))*rowGap

			pxX := anchorXFrac*W - pw*0.5
			if pxX < sL {
				pxX = sL
			} else if pxX+pw > W-sR {
				pxX = W - sR - pw
			}
			pxY := headTopFrac*H - ph - px(8)
			if pxY < sT {
				pxY = min(H-sB-ph, headTopFrac*H+px(38))
			}
			if pxY < sT {
				pxY = sT
			}

			drawRoundCardSDF(
				dst, in.WinW, in.WinH,
				pxX, pxY, pw, ph, px(12),
				rgba8{22, 20, 38, 252},
				rgba8{196, 184, 255, 134},
				rgba8{}, 0, 0,
				false, 0, false, 0,
			)

			innerX := pxX + pad
			innerW := pw - pad*2
			curY := pxY + pad

			surf.drawText(fmt.Sprintf("待查看会话 (%d)", len(in.Unread)), fHead, argb(255, 245, 242, 255), rectF{X: innerX + px(2), Y: curY, W: innerW - px(58), H: headH}, stringAlignNear, stringAlignCenter)

			clrW := px(52)
			clrH := px(18)
			clrX := innerX + innerW - clrW
			clrY := curY + (headH-clrH)*0.5
			clrFill := rgba8{255, 255, 255, 28}
			if in.HoverID == "inbox_clear_all" {
				clrFill = rgba8{139, 124, 246, 150}
			}
			drawRoundCardSDF(dst, in.WinW, in.WinH, clrX, clrY, clrW, clrH, clrH*0.5, clrFill, rgba8{205, 196, 255, 82}, rgba8{}, 0, 0, false, 0, false, 0)
			surf.drawText("全部已读", fAct, argb(245, 244, 240, 255), rectF{X: clrX, Y: clrY - px(0.5), W: clrW, H: clrH}, stringAlignCenter, stringAlignCenter)
			hits = append(hits, uiHitRect{
				ID:     "inbox_clear_all",
				Kind:   "inbox_clear_all",
				Action: "inbox_clear_all",
				X:      int(clrX),
				Y:      int(clrY),
				W:      int(clrW),
				H:      int(clrH),
			})

			curY += headH + px(5)
			for i := 0; i < maxRows; i++ {
				item := in.Unread[i]
				rowID := fmt.Sprintf("inbox_row_%d", i)
				rFill := rgba8{255, 255, 255, 18}
				rBorder := rgba8{205, 196, 255, 50}
				if in.HoverID == rowID {
					rFill = rgba8{139, 124, 246, 108}
					rBorder = rgba8{224, 214, 255, 178}
				}
				drawRoundCardSDF(dst, in.WinW, in.WinH, innerX, curY, innerW, rowH, px(8), rFill, rBorder, rgba8{}, 0, 0, false, 0, false, 0)

				miniR := px(9.5)
				miniCX := innerX + px(6) + miniR
				miniCY := curY + rowH*0.5
				drawMiniAnimeEmote(dst, in.WinW, in.WinH, miniCX, miniCY, miniR, item.State)

				textX := miniCX + miniR + px(7)
				textW := innerW - (textX - innerX) - px(6)
				title := item.Title
				if title == "" {
					title = "新对话"
				}
				sub := item.Detail
				if item.State == "asking" && item.Question != "" {
					sub = item.Question
				}
				if sub == "" {
					switch item.State {
					case "asking":
						sub = "等你拍板 · 点击跳转 AG"
					case "error":
						sub = "遇到异常 · 点击跳转 AG"
					default:
						sub = "已完成 · 点击跳转 AG"
					}
				}
				surf.drawText(title, fRowT, argb(255, 248, 246, 255), rectF{X: textX, Y: curY + px(3), W: textW, H: px(15)}, stringAlignNear, stringAlignNear)
				surf.drawText(sub, fRowD, argb(200, 196, 190, 232), rectF{X: textX, Y: curY + px(18), W: textW, H: px(14)}, stringAlignNear, stringAlignNear)

				hits = append(hits, uiHitRect{
					ID:     rowID,
					Kind:   "inbox_open",
					Action: "inbox_open",
					Value:  item.ConversationID,
					X:      int(innerX),
					Y:      int(curY),
					W:      int(innerW),
					H:      int(rowH),
				})
				curY += rowH + rowGap
			}
		}
	}

	// 1. Speech Bubble (identical style & viewport-safe positioning to pet_ui.html).
	if in.Bubble.Visible && !in.InboxOpen {
		fTitle := surf.createFont(int32(pxI(12.5)), fwSemiBold, false)
		fBody := surf.createFont(int32(pxI(12.0)), fwNormal, false)
		fSub := surf.createFont(int32(pxI(10.5)), fwNormal, true)
		fOpt := surf.createFont(int32(pxI(11.5)), fwNormal, false)
		defer procGdipDeleteFont.Call(fTitle)
		defer procGdipDeleteFont.Call(fBody)
		defer procGdipDeleteFont.Call(fSub)
		defer procGdipDeleteFont.Call(fOpt)

		W := float32(in.WinW)
		H := float32(in.WinH)
		sL := float32(math.Ceil(in.SafeInsets.Left*float64(W))) + px(8)
		sR := float32(math.Ceil(in.SafeInsets.Right*float64(W))) + px(8)
		sT := float32(math.Ceil(in.SafeInsets.Top*float64(H))) + px(6)
		sB := float32(math.Ceil(in.SafeInsets.Bottom*float64(H))) + px(8)

		availW := W - sL - sR
		if availW < px(116) {
			availW = px(116)
		}
		padX := px(11)
		padY := px(8)
		innerMaxW := availW - padX*2
		if innerMaxW < px(80) {
			innerMaxW = px(80)
		}

		isChat := in.Bubble.Mode == "chat"
		var titleW, titleH float32
		if !isChat && in.Bubble.Title != "" {
			titleW, titleH = surf.measureText(in.Bubble.Title, fTitle, innerMaxW-px(18), stringAlignNear)
			titleW += px(20) // room for close ×
		}
		bodyW, bodyH := surf.measureText(in.Bubble.Body, fBody, innerMaxW, stringAlignNear)
		var subW, subH float32
		if in.Bubble.Sub != "" {
			subW, subH = surf.measureText(in.Bubble.Sub, fSub, innerMaxW, stringAlignNear)
		}

		contentW := bodyW
		if titleW > contentW {
			contentW = titleW
		}
		if subW > contentW {
			contentW = subW
		}

		optPadX := px(8)
		optPadY := px(5)
		optGap := px(4)
		optHeights := make([]float32, len(in.Bubble.Options))
		var totalOptH float32
		for i, opt := range in.Bubble.Options {
			ow, oh := surf.measureText(opt, fOpt, innerMaxW-optPadX*2, stringAlignNear)
			if ow+optPadX*2 > contentW {
				contentW = ow + optPadX*2
			}
			ohFull := oh + optPadY*2
			if ohFull < px(24) {
				ohFull = px(24)
			}
			optHeights[i] = ohFull
			totalOptH += ohFull
			if i > 0 {
				totalOptH += optGap
			}
		}

		bw := contentW + padX*2 + px(4)
		if bw < px(92) {
			bw = px(92)
		}
		if bw > availW {
			bw = availW
		}
		// Re-measure body with exact wrapped width so height is exact.
		wrapW := bw - padX*2
		_, bodyH = surf.measureText(in.Bubble.Body, fBody, wrapW, stringAlignNear)
		if in.Bubble.Sub != "" {
			_, subH = surf.measureText(in.Bubble.Sub, fSub, wrapW, stringAlignNear)
		}

		bh := padY*2 + bodyH
		if !isChat && in.Bubble.Title != "" {
			bh += titleH + px(4)
		}
		if in.Bubble.Sub != "" {
			bh += subH + px(3)
		}
		if len(in.Bubble.Options) > 0 {
			bh += px(6) + totalOptH
		}

		// Exact pose anchor math matching pet_ui.html positionBubble().
		anchorXFrac := float32(0.50)
		headTopFrac := float32(0.164)
		bodyBotFrac := float32(0.459)
		preferBelow := false

		switch in.Behavior {
		case "peek_window_top":
			preferBelow = true
			anchorXFrac = 0.50
			cs := float32(math.Max(0.35, math.Min(1.0, in.CurScale)))
			bodyBotFrac = 0.08 + 0.92*(0.352+0.062*cs)
		case "peek_bottom":
			anchorXFrac = 0.50
			headTopFrac = 0.627
		case "peek_right":
			anchorXFrac = 0.69
			headTopFrac = 0.261
		case "peek_left":
			anchorXFrac = 0.31
			headTopFrac = 0.261
		default:
			if in.State == "working" {
				anchorXFrac = 0.50
				headTopFrac = 0.179
			}
		}

		anchorPxX := anchorXFrac * W
		minLeft := sL
		maxLeft := W - sR - bw
		if maxLeft < minLeft {
			maxLeft = minLeft
		}
		left := float32(math.Round(float64(anchorPxX - bw*0.5)))
		if left < minLeft {
			left = minLeft
		} else if left > maxLeft {
			left = maxLeft
		}

		var top float32
		arrowTop := false
		if preferBelow {
			arrowTop = true
			top = float32(math.Round(float64(bodyBotFrac*H + px(10))))
			if top+bh > H-sB {
				top = max(sT, H-sB-bh)
			}
		} else {
			idealTop := float32(math.Round(float64(headTopFrac*H - bh - px(10))))
			if idealTop >= sT {
				top = idealTop
				arrowTop = false
			} else if sT+bh <= headTopFrac*H+px(16) {
				top = sT
				arrowTop = false
			} else {
				arrowTop = true
				top = min(H-sB-bh, float32(math.Round(float64(headTopFrac*H+px(84)))))
			}
		}
		if top < sT {
			top = sT
		}

		arrowX := anchorPxX
		if arrowX < left+px(18) {
			arrowX = left + px(18)
		} else if arrowX > left+bw-px(18) {
			arrowX = left + bw - px(18)
		}

		// Theme palette matching pet_ui.html (crisp glassmorphic indigo, zero muddy drop shadow).
		fill := rgba8{24, 22, 42, 244}
		border := rgba8{204, 194, 255, 122}
		switch in.Bubble.Mode {
		case "error":
			fill = rgba8{42, 24, 24, 246}
			border = rgba8{251, 146, 60, 168}
		case "done":
			border = rgba8{110, 231, 183, 158}
		}

		drawRoundCardSDF(
			dst, in.WinW, in.WinH,
			left, top, bw, bh, px(14),
			fill, border, rgba8{},
			0, 0,
			true, arrowX, arrowTop, px(7.2),
		)

		curY := top + padY
		if !isChat && in.Bubble.Title != "" {
			surf.drawText(in.Bubble.Title, fTitle, argb(255, 255, 255, 255), rectF{X: left + padX, Y: curY, W: wrapW - px(18), H: titleH + px(4)}, stringAlignNear, stringAlignNear)
			closeSize := px(18)
			closeX := left + bw - padX - closeSize + px(2)
			closeCol := argb(175, 230, 225, 255)
			if in.HoverID == "bubble_close" {
				closeCol = argb(255, 255, 255, 255)
			}
			surf.drawText("×", fTitle, closeCol, rectF{X: closeX, Y: curY - px(1), W: closeSize, H: closeSize}, stringAlignCenter, stringAlignCenter)
			hits = append(hits, uiHitRect{
				ID:   "bubble_close",
				Kind: "bubble_close",
				X:    int(closeX),
				Y:    int(curY - px(2)),
				W:    int(closeSize + px(2)),
				H:    int(closeSize + px(2)),
			})
			curY += titleH + px(4)
		}

		bodyCol := argb(242, 246, 244, 255)
		surf.drawText(in.Bubble.Body, fBody, bodyCol, rectF{X: left + padX, Y: curY, W: wrapW + px(2), H: bodyH + px(4)}, stringAlignNear, stringAlignNear)
		curY += bodyH

		if in.Bubble.Sub != "" {
			curY += px(3)
			surf.drawText(in.Bubble.Sub, fSub, argb(214, 196, 181, 253), rectF{X: left + padX, Y: curY, W: wrapW + px(2), H: subH + px(3)}, stringAlignNear, stringAlignNear)
			curY += subH
		}

		if len(in.Bubble.Options) > 0 {
			curY += px(6)
			for i, opt := range in.Bubble.Options {
				oh := optHeights[i]
				optID := fmt.Sprintf("bubble_opt_%d", i)
				optFill := rgba8{139, 124, 246, 66}
				optBorder := rgba8{196, 181, 253, 96}
				if in.HoverID == optID {
					optFill = rgba8{139, 124, 246, 132}
					optBorder = rgba8{224, 214, 255, 192}
				}
				drawRoundCardSDF(
					dst, in.WinW, in.WinH,
					left+padX, curY, wrapW, oh, px(8),
					optFill, optBorder, rgba8{}, 0, 0,
					false, 0, false, 0,
				)
				surf.drawText(opt, fOpt, argb(255, 248, 246, 255), rectF{X: left + padX + optPadX, Y: curY, W: wrapW - optPadX*2, H: oh}, stringAlignNear, stringAlignCenter)
				hits = append(hits, uiHitRect{
					ID:     optID,
					Kind:   "bubble_opt",
					Action: "copy_option",
					Value:  opt,
					X:      int(left + padX),
					Y:      int(curY),
					W:      int(wrapW),
					H:      int(oh),
				})
				curY += oh + optGap
			}
		}
	}

	// 2. Custom Dark Starlit-Violet Right-Click Menu (identical to pet_ui.html .ctx-menu).
	if in.Menu.Open {
		fItem := surf.createFont(int32(pxI(11.5)), fwNormal, false)
		fTag := surf.createFont(int32(pxI(10.0)), fwSemiBold, false)
		fBtn := surf.createFont(int32(pxI(10.5)), fwNormal, false)
		defer procGdipDeleteFont.Call(fItem)
		defer procGdipDeleteFont.Call(fTag)
		defer procGdipDeleteFont.Call(fBtn)

		W := float32(in.WinW)
		H := float32(in.WinH)
		sL := float32(math.Ceil(in.SafeInsets.Left*float64(W))) + px(6)
		sR := float32(math.Ceil(in.SafeInsets.Right*float64(W))) + px(6)
		sT := float32(math.Ceil(in.SafeInsets.Top*float64(H))) + px(6)
		sB := float32(math.Ceil(in.SafeInsets.Bottom*float64(H))) + px(6)

		mw := px(162)
		if maxW := W - sL - sR; mw > maxW && maxW >= px(132) {
			mw = maxW
		}
		pad := px(7)
		volBlockH := px(42)
		itemH := px(25)
		rowH := px(24)
		sepH := px(9)
		gap := px(2.5)

		// 1 volume slider block + 2 toggles + sep + 2 beh rows + sep + 1 size row + 3 action items.
		mh := pad*2 + volBlockH + itemH*5 + rowH*3 + sepH*2 + gap*10

		mx := float32(in.Menu.AnchorX)
		my := float32(in.Menu.AnchorY)
		if mx+mw > W-sR {
			mx = W - sR - mw
		}
		if mx < sL {
			mx = sL
		}
		if my+mh > H-sB {
			my = H - sB - mh
		}
		if my < sT {
			my = sT
		}

		// Menu card background: crisp opaque starlit-indigo with clean lavender rim (zero muddy shadow).
		drawRoundCardSDF(
			dst, in.WinW, in.WinH,
			mx, my, mw, mh, px(12),
			rgba8{22, 20, 38, 251},
			rgba8{196, 184, 255, 118},
			rgba8{},
			0, 0,
			false, 0, false, 0,
		)

		innerX := mx + pad
		innerW := mw - pad*2
		curY := my + pad

		// Volume header (click to quick-mute/unmute) + draggable 0..100% starlit-violet slider bar.
		vol := in.Menu.AudioVolume
		if vol < 0 {
			vol = 0
		} else if vol > 100 {
			vol = 100
		}
		volHeadH := px(21)
		if in.HoverID == "m_audio" {
			drawRoundCardSDF(dst, in.WinW, in.WinH, innerX, curY, innerW, volHeadH, px(6), rgba8{139, 124, 246, 86}, rgba8{}, rgba8{}, 0, 0, false, 0, false, 0)
		}
		surf.drawText("语音音量", fItem, argb(255, 243, 240, 255), rectF{X: innerX + px(7), Y: curY, W: innerW - px(48), H: volHeadH}, stringAlignNear, stringAlignCenter)

		valPillW := px(36)
		valPillH := px(15)
		valPillX := innerX + innerW - valPillW - px(6)
		valPillY := curY + (volHeadH-valPillH)*0.5
		valFill := rgba8{255, 255, 255, 36}
		valTxtCol := argb(200, 235, 232, 255)
		valTxt := "静音"
		if vol > 0 {
			valFill = rgba8{124, 106, 246, 224}
			valTxtCol = argb(255, 255, 255, 255)
			valTxt = fmt.Sprintf("%d%%", vol)
		}
		drawRoundCardSDF(dst, in.WinW, in.WinH, valPillX, valPillY, valPillW, valPillH, valPillH*0.5, valFill, rgba8{}, rgba8{}, 0, 0, false, 0, false, 0)
		surf.drawText(valTxt, fTag, valTxtCol, rectF{X: valPillX, Y: valPillY - px(0.5), W: valPillW, H: valPillH}, stringAlignCenter, stringAlignCenter)
		hits = append(hits, uiHitRect{
			ID: "m_audio", Kind: "menu_act", Action: "toggle_audio",
			X: int(innerX), Y: int(curY), W: int(innerW), H: int(volHeadH),
		})

		// Slider track & thumb knob.
		trackPadX := px(9)
		trackX := innerX + trackPadX
		trackW := innerW - trackPadX*2
		trackH := px(5)
		sliderAreaY := curY + volHeadH + px(2)
		sliderAreaH := volBlockH - volHeadH - px(2)
		trackY := sliderAreaY + (sliderAreaH-trackH)*0.5
		drawRoundCardSDF(dst, in.WinW, in.WinH, trackX, trackY, trackW, trackH, trackH*0.5, rgba8{255, 255, 255, 44}, rgba8{}, rgba8{}, 0, 0, false, 0, false, 0)

		volFrac := float32(vol) / 100.0
		fillW := trackW * volFrac
		if fillW >= px(4) {
			drawRoundCardSDF(dst, in.WinW, in.WinH, trackX, trackY, fillW, trackH, trackH*0.5, rgba8{124, 106, 246, 242}, rgba8{}, rgba8{}, 0, 0, false, 0, false, 0)
		}
		knobD := px(12)
		if in.HoverID == "m_vol_slider" {
			knobD = px(13.5)
		}
		knobX := trackX + trackW*volFrac - knobD*0.5
		knobY := trackY + trackH*0.5 - knobD*0.5
		knobBorder := rgba8{124, 106, 246, 240}
		if vol == 0 {
			knobBorder = rgba8{160, 154, 188, 220}
		}
		drawRoundCardSDF(dst, in.WinW, in.WinH, knobX, knobY, knobD, knobD, knobD*0.5, rgba8{248, 246, 255, 255}, knobBorder, rgba8{}, 0, 0, false, 0, false, 0)

		hits = append(hits, uiHitRect{
			ID: "m_vol_slider", Kind: "menu_vol_slider", Action: "set_volume",
			X: int(trackX), Y: int(sliderAreaY - px(2)), W: int(trackW), H: int(sliderAreaH + px(4)),
		})
		curY += volBlockH + gap

		drawToggleItem := func(id, label, act string, on bool) {
			if in.HoverID == id {
				drawRoundCardSDF(dst, in.WinW, in.WinH, innerX, curY, innerW, itemH, px(7), rgba8{139, 124, 246, 98}, rgba8{}, rgba8{}, 0, 0, false, 0, false, 0)
			}
			surf.drawText(label, fItem, argb(255, 243, 240, 255), rectF{X: innerX + px(7), Y: curY, W: innerW - px(42), H: itemH}, stringAlignNear, stringAlignCenter)

			pillW := px(26)
			pillH := px(16)
			pillX := innerX + innerW - pillW - px(6)
			pillY := curY + (itemH-pillH)*0.5
			pillFill := rgba8{255, 255, 255, 36}
			pillTextCol := argb(200, 235, 232, 255)
			pillTxt := "关"
			if on {
				pillFill = rgba8{124, 106, 246, 224}
				pillTextCol = argb(255, 255, 255, 255)
				pillTxt = "开"
			}
			drawRoundCardSDF(dst, in.WinW, in.WinH, pillX, pillY, pillW, pillH, pillH*0.5, pillFill, rgba8{}, rgba8{}, 0, 0, false, 0, false, 0)
			surf.drawText(pillTxt, fTag, pillTextCol, rectF{X: pillX, Y: pillY - px(0.5), W: pillW, H: pillH}, stringAlignCenter, stringAlignCenter)

			hits = append(hits, uiHitRect{
				ID: id, Kind: "menu_act", Action: act,
				X: int(innerX), Y: int(curY), W: int(innerW), H: int(itemH),
			})
			curY += itemH + gap
		}

		drawPlainItem := func(id, label, act string) {
			if in.HoverID == id {
				drawRoundCardSDF(dst, in.WinW, in.WinH, innerX, curY, innerW, itemH, px(7), rgba8{139, 124, 246, 98}, rgba8{}, rgba8{}, 0, 0, false, 0, false, 0)
			}
			surf.drawText(label, fItem, argb(255, 243, 240, 255), rectF{X: innerX + px(7), Y: curY, W: innerW - px(14), H: itemH}, stringAlignNear, stringAlignCenter)
			hits = append(hits, uiHitRect{
				ID: id, Kind: "menu_act", Action: act,
				X: int(innerX), Y: int(curY), W: int(innerW), H: int(itemH),
			})
			curY += itemH + gap
		}

		type rowBtn struct {
			id, label, kind, val string
		}
		drawBtnRow := func(btns []rowBtn) {
			btnGap := px(4)
			bw := (innerW - px(4) - btnGap*float32(len(btns)-1)) / float32(len(btns))
			bx := innerX + px(2)
			for _, b := range btns {
				bFill := rgba8{255, 255, 255, 28}
				bBorder := rgba8{205, 196, 255, 62}
				if in.HoverID == b.id {
					bFill = rgba8{139, 124, 246, 148}
					bBorder = rgba8{224, 214, 255, 160}
				}
				drawRoundCardSDF(dst, in.WinW, in.WinH, bx, curY, bw, rowH, px(6), bFill, bBorder, rgba8{}, 0, 0, false, 0, false, 0)
				surf.drawText(b.label, fBtn, argb(255, 243, 240, 255), rectF{X: bx, Y: curY, W: bw, H: rowH}, stringAlignCenter, stringAlignCenter)
				hits = append(hits, uiHitRect{
					ID: b.id, Kind: b.kind, Action: b.kind, Value: b.val,
					X: int(bx), Y: int(curY), W: int(bw), H: int(rowH),
				})
				bx += bw + btnGap
			}
			curY += rowH + gap
		}

		drawToggleItem("m_stroll", "遛弯 / 趴边", "toggle_stroll", in.Menu.StrollEnabled)
		drawToggleItem("m_pin", "始终置顶", "toggle_pin", in.Menu.Pinned)

		drawHLine(dst, in.WinW, in.WinH, int(innerX+px(5)), int(innerX+innerW-px(5)), int(curY+sepH*0.5), rgba8{255, 255, 255, 32})
		curY += sepH

		drawBtnRow([]rowBtn{
			{"b_stroll", "遛弯", "menu_beh", "stroll"},
			{"b_side", "趴屏边", "menu_beh", "peek_side"},
			{"b_top", "趴窗顶", "menu_beh", "peek_window_top"},
		})
		drawBtnRow([]rowBtn{
			{"b_bot", "趴任务栏", "menu_beh", "peek_bottom"},
			{"b_home", "回工位", "menu_beh", "home"},
		})

		drawHLine(dst, in.WinW, in.WinH, int(innerX+px(5)), int(innerX+innerW-px(5)), int(curY+sepH*0.5), rgba8{255, 255, 255, 32})
		curY += sepH

		drawBtnRow([]rowBtn{
			{"s_s", "小", "menu_size", "s"},
			{"s_m", "中", "menu_size", "m"},
			{"s_l", "大", "menu_size", "l"},
		})

		drawPlainItem("m_settings", "偏好设置…", "open_settings")
		drawPlainItem("m_hide", "收到托盘", "hide")
		drawPlainItem("m_quit", "退出桌宠", "quit")
	}

	return hits
}
