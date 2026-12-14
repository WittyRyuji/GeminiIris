//go:build windows

package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

func currentWorkingSetMB() float64 {
	psapi := syscall.NewLazyDLL("psapi.dll")
	k32 := syscall.NewLazyDLL("kernel32.dll")
	curProc, _, _ := k32.NewProc("GetCurrentProcess").Call()
	var pmc processMemoryCounters
	pmc.cb = uint32(unsafe.Sizeof(pmc))
	psapi.NewProc("GetProcessMemoryInfo").Call(curProc, uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.cb))
	return float64(pmc.workingSetSize) / (1024 * 1024)
}

func saveBGRAAsPNG(path string, buf []byte, w, h int, checkerboard bool) error {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := (y*w + x) * 4
			pb, pg, pr, pa := buf[off], buf[off+1], buf[off+2], buf[off+3]
			if checkerboard {
				bg := uint8(34)
				if ((x/12)+(y/12))%2 == 0 {
					bg = 48
				}
				invA := 255 - int(pa)
				r := uint8(min(255, int(pr)+(int(bg)*invA)/255))
				g := uint8(min(255, int(pg)+(int(bg)*invA)/255))
				b := uint8(min(255, int(pb)+(int(bg)*invA)/255))
				img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
			} else {
				var r, g, b uint8
				if pa > 0 {
					r = uint8(min(255, int(pr)*255/int(pa)))
					g = uint8(min(255, int(pg)*255/int(pa)))
					b = uint8(min(255, int(pb)*255/int(pa)))
				}
				img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: pa})
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func TestMFVideoReaderBenchmark(t *testing.T) {
	mp4 := filepath.Join("..", "..", "assets", "video", "green_idle_loop.mp4")
	if _, err := os.Stat(mp4); err != nil {
		t.Skipf("sample mp4 not found: %v", err)
	}
	rd, err := openMFVideoReader(mp4)
	if err != nil {
		t.Fatalf("openMFVideoReader: %v", err)
	}
	defer rd.Close()

	t0 := time.Now()
	frames := 0
	var lastBuf []byte
	for i := 0; i < 48; i++ {
		buf, _, eof, err := rd.NextFrame()
		if err != nil {
			t.Fatalf("NextFrame #%d: %v", i, err)
		}
		if eof {
			if err := rd.Rewind(); err != nil {
				t.Fatalf("Rewind: %v", err)
			}
			continue
		}
		frames++
		lastBuf = buf
	}
	elapsed := time.Since(t0)
	if frames < 24 || len(lastBuf) == 0 {
		t.Fatalf("unexpected decoded frames=%d", frames)
	}
	// Check exact corner green pixel Y, U, V for BT.709 vs BT.601 verification.
	if rd.isNV12 {
		uvOff := rd.stride * rd.height
		cy, cu, cv := lastBuf[10*rd.stride+10], lastBuf[uvOff+5*rd.stride+10], lastBuf[uvOff+5*rd.stride+11]
		fmt.Printf("Corner green NV12 pixel (10,10): Y=%d U=%d V=%d (BT.709 pure #00FF00 ~= 173,42,26 | BT.601 ~= 145,54,34)\n", cy, cu, cv)
	}
	fmt.Printf("MF decoded %d frames (%dx%d, fps=%.2f, isNV12=%v, stride=%d) in %v (%.2f ms/frame) | Process RAM = %.1f MB\n",
		frames, rd.width, rd.height, rd.fps, rd.isNV12, rd.stride, elapsed,
		float64(elapsed.Milliseconds())/float64(frames), currentWorkingSetMB())

	// Benchmark parallel chroma-key render at 300x538 (standard 125% DPI size).
	winW, winH := 300, 538
	dst := make([]byte, winW*winH*4)
	fr := VideoFrame{Width: rd.width, Height: rd.height, Stride: rd.stride, IsNV12: rd.isNV12, Data: lastBuf}
	snap := renderSnapshot{frameA: &fr, keyA: true}

	t1 := time.Now()
	for i := 0; i < 60; i++ {
		RenderCharacterLayer(dst, winW, winH, snap, RenderParams{Scale: 1.0})
	}
	renderElapsed := time.Since(t1)
	fmt.Printf("RenderCharacterLayer 60 frames (%dx%d) in %v (%.2f ms/frame) | Process RAM = %.1f MB\n",
		winW, winH, renderElapsed, float64(renderElapsed.Microseconds())/60000.0, currentWorkingSetMB())

	// Verify corner is fully transparent (alpha=0) and center character is opaque (alpha>200).
	cornerAlpha := dst[(winH/2)*winW*4+4*4+3]
	centerAlpha := dst[(winH/2)*winW*4+(winW/2)*4+3]
	if cornerAlpha != 0 {
		t.Fatalf("expected corner green-screen alpha=0, got %d", cornerAlpha)
	}
	if centerAlpha < 200 {
		t.Fatalf("expected center character alpha>=200, got %d", centerAlpha)
	}

	// Save visual inspection samples into t.TempDir() to keep repo tests portable and hermetic.
	scratchDir := t.TempDir()
	_ = saveBGRAAsPNG(filepath.Join(scratchDir, "native_keyed_idle.png"), dst, winW, winH, true)

	// Render composite with chat bubble + German whisper.
	dstBubble := append([]byte(nil), dst...)
	RenderUIOverlay(dstBubble, UIOverlayInput{
		WinW: winW, WinH: winH, DPIScale: 1.25, Behavior: "home", State: "idle", CurScale: 1.0,
		Bubble: BubbleState{
			Visible: true, Mode: "chat",
			Body: "手法倒是挺轻的……咳，头发别给我揉乱了。",
			Sub:  "…eigentlich gar nicht so schlecht.",
		},
	})
	_ = saveBGRAAsPNG(filepath.Join(scratchDir, "native_ui_bubble.png"), dstBubble, winW, winH, true)

	// Render composite with custom dark right-click menu + hover highlight.
	dstMenu := append([]byte(nil), dst...)
	hits := RenderUIOverlay(dstMenu, UIOverlayInput{
		WinW: winW, WinH: winH, DPIScale: 1.25, Behavior: "home", State: "idle", CurScale: 1.0,
		HoverID: "m_stroll",
		Menu: ContextMenuState{
			Open: true, AnchorX: 95, AnchorY: 140,
			AudioEnabled: true, AudioVolume: 45, StrollEnabled: true, Pinned: false,
		},
	})
	if len(hits) < 12 {
		t.Fatalf("expected >=12 menu hit rects, got %d", len(hits))
	}
	_ = saveBGRAAsPNG(filepath.Join(scratchDir, "native_ui_menu.png"), dstMenu, winW, winH, true)

	// Render composite with Asking options bubble.
	dstAsk := append([]byte(nil), dst...)
	RenderUIOverlay(dstAsk, UIOverlayInput{
		WinW: winW, WinH: winH, DPIScale: 1.25, Behavior: "home", State: "asking", CurScale: 1.0,
		HoverID: "bubble_opt_0",
		Bubble: BubbleState{
			Visible: true, Mode: "asking",
			Title:   "选哪个好呢？",
			Body:    "内存优化方案已就绪，要直接切纯 Go 原生引擎吗？",
			Sub:     "…welches magst du?",
			Options: []string{"直接上纯 Go 原生版 (<100MB)", "先保留 WebView2 备选"},
		},
	})
	_ = saveBGRAAsPNG(filepath.Join(scratchDir, "native_ui_asking.png"), dstAsk, winW, winH, true)

	// Save 3x zoomed close-up crop of Iris's legs over WHITE background to verify zero jaggedness/fringe!
	saveZoomedLegs := func(path string, bgRGB uint8) {
		cropX, cropY, cropW, cropH := 65, 340, 170, 165
		zoom := 3
		img := image.NewNRGBA(image.Rect(0, 0, cropW*zoom, cropH*zoom))
		for y := 0; y < cropH; y++ {
			for x := 0; x < cropW; x++ {
				off := ((cropY+y)*winW + (cropX + x)) * 4
				pb, pg, pr, pa := dst[off], dst[off+1], dst[off+2], dst[off+3]
				invA := 255 - int(pa)
				r := uint8(min(255, int(pr)+(int(bgRGB)*invA)/255))
				g := uint8(min(255, int(pg)+(int(bgRGB)*invA)/255))
				b := uint8(min(255, int(pb)+(int(bgRGB)*invA)/255))
				c := color.NRGBA{R: r, G: g, B: b, A: 255}
				for zy := 0; zy < zoom; zy++ {
					for zx := 0; zx < zoom; zx++ {
						img.SetNRGBA(x*zoom+zx, y*zoom+zy, c)
					}
				}
			}
		}
		if f, err := os.Create(path); err == nil {
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}
	saveZoomedLegs(filepath.Join(scratchDir, "native_legs_zoom_white.png"), 250)

	RenderCharacterLayer(dst, winW, winH, snap, RenderParams{Scale: 1.0, Warp: 0.62, TimeSec: 1.4})
	_ = saveBGRAAsPNG(filepath.Join(scratchDir, "native_warp_orb.png"), dst, winW, winH, true)
}

func currentMemoryMB() (wsMB, privMB, goHeapMB float64) {
	psapi := syscall.NewLazyDLL("psapi.dll")
	k32 := syscall.NewLazyDLL("kernel32.dll")
	curProc, _, _ := k32.NewProc("GetCurrentProcess").Call()
	var pmc processMemoryCounters
	pmc.cb = uint32(unsafe.Sizeof(pmc))
	psapi.NewProc("GetProcessMemoryInfo").Call(curProc, uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.cb))
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return float64(pmc.workingSetSize) / (1024 * 1024),
		float64(pmc.pagefileUsage) / (1024 * 1024),
		float64(ms.HeapSys) / (1024 * 1024)
}

func TestMFLeakCheck(t *testing.T) {
	clips := []string{
		"green_idle_loop.mp4",
		"green_working_baroque_loop.mp4",
		"green_working_to_done_idle.mp4",
		"green_asking_loop.mp4",
		"green_error_loop.mp4",
	}
	dir := filepath.Join("..", "..", "assets", "video")
	if _, err := os.Stat(filepath.Join(dir, clips[0])); err != nil {
		t.Skip("video assets not found")
	}
	for round := 0; round < 15; round++ {
		p := filepath.Join(dir, clips[round%len(clips)])
		rd, err := openMFVideoReader(p)
		if err != nil {
			t.Fatalf("round %d open: %v", round, err)
		}
		for f := 0; f < 5; f++ {
			_, _, eof, err := rd.NextFrame()
			if err != nil || eof {
				break
			}
		}
		rd.Close()
		if round == 0 || round == 4 || round == 9 || round == 14 {
			ws, priv, gh := currentMemoryMB()
			fmt.Printf("Round %2d (no GC):   WS=%5.1f MB  Priv=%5.1f MB  GoHeapSys=%4.1f MB\n", round+1, ws, priv, gh)
		}
	}
	debug.FreeOSMemory()
	ws, priv, gh := currentMemoryMB()
	fmt.Printf("After FreeOSMemory: WS=%5.1f MB  Priv=%5.1f MB  GoHeapSys=%4.1f MB\n", ws, priv, gh)
	if priv > 120 {
		t.Fatalf("possible memory leak after 15 open/close cycles: Priv=%.1f MB", priv)
	}
}

func TestVideoEngineWorkingTransitionAndLoop(t *testing.T) {
	dir := filepath.Join("..", "..", "assets", "video")
	idleToWork := filepath.Join(dir, "green_idle_to_working.mp4")
	workLoop := filepath.Join(dir, "green_working_baroque_loop.mp4")
	workToDone := filepath.Join(dir, "green_working_to_done_idle.mp4")
	if _, err := os.Stat(idleToWork); err != nil {
		t.Skip("video assets not found")
	}

	eng := newVideoEngine()
	defer eng.Close()

	// 1. Play green_idle_to_working at speed=1.45 (exact production speed) and simulate 41ms ticks.
	//    Previously, when the last frame decoded (changed=true) AND the next catch-up step hit EOF
	//    in the same Tick, `else if cb != nil` silently dropped onEnd and froze the pet!
	transitionFired := false
	if !eng.PlayClip("green_idle_to_working", idleToWork, false, 1.45, false, true, func() {
		transitionFired = true
		eng.PlayClip("green_working_baroque_loop", workLoop, true, 1.0, false, true, nil)
	}) {
		t.Fatalf("failed to open green_idle_to_working")
	}

	simNow := time.Now()
	for i := 0; i < 300 && !transitionFired; i++ {
		simNow = simNow.Add(41 * time.Millisecond)
		_, cbs := eng.Tick(simNow)
		for _, cb := range cbs {
			cb()
		}
	}
	if !transitionFired {
		t.Fatalf("green_idle_to_working onEnd NEVER fired at 1.45x speed (animation froze on last frame!)")
	}
	if got := eng.CurrentClipKey(); got != "green_working_baroque_loop" {
		t.Fatalf("expected green_working_baroque_loop after transition, got %q", got)
	}

	// 2. Simulate 20 seconds of green_working_baroque_loop (multiple full loops) and verify frames keep advancing!
	//    Also call PlayClip(same loop key) mid-mix and mid-loop (simulating repeated SSE "working" events).
	framesAdvanced := 0
	for i := 0; i < 480; i++ {
		simNow = simNow.Add(41 * time.Millisecond)
		if i == 2 || i == 100 || i == 250 {
			if !eng.PlayClip("green_working_baroque_loop", workLoop, true, 1.0, false, true, nil) {
				t.Fatalf("repeated PlayClip(green_working_baroque_loop) failed at tick %d", i)
			}
		}
		dirty, cbs := eng.Tick(simNow)
		for _, cb := range cbs {
			cb()
		}
		if dirty {
			framesAdvanced++
		}
	}
	if framesAdvanced < 300 {
		t.Fatalf("green_working_baroque_loop stalled during 20s loop simulation: only %d/480 ticks advanced", framesAdvanced)
	}

	// 3. Also verify green_working_to_done_idle at speed=1.25 fires onEnd reliably.
	doneFired := false
	if !eng.PlayClip("green_working_to_done_idle", workToDone, false, 1.25, false, true, func() {
		doneFired = true
	}) {
		t.Fatalf("failed to open green_working_to_done_idle")
	}
	for i := 0; i < 300 && !doneFired; i++ {
		simNow = simNow.Add(41 * time.Millisecond)
		_, cbs := eng.Tick(simNow)
		for _, cb := range cbs {
			cb()
		}
	}
	if !doneFired {
		t.Fatalf("green_working_to_done_idle onEnd NEVER fired at 1.25x speed")
	}
}
