//go:build windows

package main

import (
	"runtime"
	"testing"
	"time"
	"unsafe"
)

func TestFreezeOverlayUpdateLayeredWindowOpaque(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if !ensureFreezeOverlayClass() {
		t.Fatal("ensureFreezeOverlayClass failed")
	}
	hInst, _, _ := procGetModuleHandleW.Call(0)
	exStyle := uintptr(wsExLayered | wsExTransparent | wsExNoActivate | wsExToolWindow)
	hwnd, _, _ := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(mustUTF16Ptr("IrisFreezeOverlayClass"))),
		0,
		wsPopup,
		0, 0, 64, 64,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		t.Fatal("CreateWindowExW failed")
	}
	defer procDestroyWindow.Call(hwnd)

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		t.Fatal("GetDC(0) failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		t.Fatal("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(memDC)

	bmp, _, _ := procCreateCompatibleBitmap.Call(screenDC, 64, 64)
	if bmp == 0 {
		t.Fatal("CreateCompatibleBitmap failed")
	}
	oldBmp, _, _ := procSelectObject.Call(memDC, bmp)
	defer func() {
		procSelectObject.Call(memDC, oldBmp)
		procDeleteObject.Call(bmp)
	}()

	dstPt := winPoint{X: 0, Y: 0}
	srcPt := winPoint{X: 0, Y: 0}
	sz := winSize{CX: 64, CY: 64}
	bf := blendFunction{BlendOp: acSrcOver, SourceConstantAlpha: 255, AlphaFormat: 0}
	updated, _, err := procUpdateLayeredWindow.Call(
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
	if updated == 0 {
		t.Fatalf("UpdateLayeredWindow with opaque compatible bitmap failed: %v", err)
	}
	// Verify opacity-only crossfade update (hdcSrc = 0) works on the cached DWM surface.
	bfFade := blendFunction{BlendOp: acSrcOver, SourceConstantAlpha: 128, AlphaFormat: 0}
	faded, _, errFade := procUpdateLayeredWindow.Call(hwnd, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&bfFade)), ulwAlpha)
	if faded == 0 {
		t.Fatalf("UpdateLayeredWindow alpha-only fade failed: %v", errFade)
	}
}

func TestComputeFreezeCropRectAndBudget(t *testing.T) {
	// Standard Windows 11 window with 7px invisible resize shadow on left/right/bottom.
	winRC := winRect{Left: 93, Top: 50, Right: 1707, Bottom: 957}
	visRC := winRect{Left: 100, Top: 50, Right: 1700, Bottom: 950}
	dx, dy, sx, sy, w, h, ok := computeFreezeCropRect(winRC, visRC)
	if !ok {
		t.Fatal("expected valid freeze crop rect")
	}
	if dx != 100 || dy != 50 || sx != 7 || sy != 0 || w != 1600 || h != 900 {
		t.Fatalf("unexpected crop rect: dst=(%d,%d) src=(%d,%d) size=%dx%d", dx, dy, sx, sy, w, h)
	}

	// Ensure post-Enter settle stays strictly inside the <500ms budget.
	sFast := computePostEnterSettle(295*time.Millisecond, 110*time.Millisecond, 35*time.Millisecond, 460*time.Millisecond)
	if sFast != 110*time.Millisecond {
		t.Fatalf("expected full 110ms settle when elapsed=295ms, got %v", sFast)
	}
	sTight := computePostEnterSettle(400*time.Millisecond, 110*time.Millisecond, 35*time.Millisecond, 460*time.Millisecond)
	if sTight != 60*time.Millisecond {
		t.Fatalf("expected trimmed 60ms settle when elapsed=400ms, got %v", sTight)
	}
	sOver := computePostEnterSettle(455*time.Millisecond, 110*time.Millisecond, 35*time.Millisecond, 460*time.Millisecond)
	if sOver != 35*time.Millisecond {
		t.Fatalf("expected min 35ms settle when elapsed=455ms, got %v", sOver)
	}
}

func TestWindowTitleMatchesConversation(t *testing.T) {
	cases := []struct {
		winTitle    string
		targetTitle string
		want        bool
	}{
		// Exact reproduction of the reported bug: AG truncates long titles at 25 chars ("..."),
		// while SessionNotice truncates at 28 chars ("…").
		{"Code Localization And Err...", "Code Localization And Error…", true},
		{"Code Localization And Err...", "Code Localization And Error Handling", true},
		{"Gemini Iris - WittyWorkGo...", "Gemini Iris", true},
		{"Gemini Iris - WittyWorkGo...", "Gemini Iris 2", false},
		{"Code Localization And Err...", "Gemini Iris", false},
		{"Gemini Iris - WittyWorkGo...", "Code Localization And Error…", false},
		{"Antigravity", "Gemini Iris", false},
		{"中文特别长的对话标题截断测试...", "中文特别长的对话标题截断测试完整版…", true},
		{"MCP Iris Session Switchin... - A...", "MCP Iris Session Switching …", true},
	}
	for _, tc := range cases {
		if got := windowTitleMatchesConversation(tc.winTitle, tc.targetTitle); got != tc.want {
			t.Errorf("windowTitleMatchesConversation(%q, %q) = %v, want %v", tc.winTitle, tc.targetTitle, got, tc.want)
		}
	}
}

func TestClipboardSnapshotRestoreRoundTrip(t *testing.T) {
	orig := snapshotClipboard()
	defer restoreClipboardSnapshot(orig)

	const marker = "IrisClipboardRoundTrip测试_12345"
	if !setClipboardTextRetry(marker) {
		t.Skip("clipboard unavailable in headless/locked test session")
	}
	snap := snapshotClipboard()
	if !snap.ok || len(snap.items) == 0 {
		t.Fatalf("expected non-empty clipboard snapshot, got %+v", snap)
	}
	if !setClipboardTextRetry("temporary-jump-query") {
		t.Fatal("failed to write temporary clipboard text")
	}
	restoreClipboardSnapshot(snap)

	after := snapshotClipboard()
	if !after.ok || len(after.items) == 0 {
		t.Fatalf("expected restored clipboard snapshot, got %+v", after)
	}
	var found bool
	for _, it := range after.items {
		if it.format == cfUnicodeText && len(it.data) >= 2 {
			u16 := make([]uint16, len(it.data)/2)
			for i := range u16 {
				u16[i] = uint16(it.data[2*i]) | uint16(it.data[2*i+1])<<8
			}
			// strip trailing NUL
			for len(u16) > 0 && u16[len(u16)-1] == 0 {
				u16 = u16[:len(u16)-1]
			}
			if string(utf16DecodeTest(u16)) == marker {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("restored clipboard did not contain marker %q", marker)
	}
}

func utf16DecodeTest(u []uint16) []rune {
	out := make([]rune, 0, len(u))
	for _, c := range u {
		out = append(out, rune(c))
	}
	return out
}

func TestUIAConversationMatchingHelpers(t *testing.T) {
	if !uiaURLMatchesSuffix("http://127.0.0.1:55729/c/c6fc379a-aa8f-4e77-89e4-951c35e84766", "/c/c6fc379a-aa8f-4e77-89e4-951c35e84766") {
		t.Fatal("expected exact UUID suffix match")
	}
	if !uiaURLMatchesSuffix("http://127.0.0.1:55729/c/abc123?tab=1", "/c/abc123") {
		t.Fatal("expected UUID match with query string")
	}
	if uiaURLMatchesSuffix("http://127.0.0.1:55729/c/abc12345", "/c/abc123") {
		t.Fatal("must not prefix-match a different UUID")
	}
	if !uiaLinkNameMatchesTitle("MCP Iris Session Switching Bug", "MCP Iris Session Switching …") {
		t.Fatal("expected truncated title prefix match against full UIA link name")
	}
	if uiaLinkNameMatchesTitle("Gemini Iris", "Gemini Iris 2") {
		t.Fatal("must not match distinct titles")
	}
}
