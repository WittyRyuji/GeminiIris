//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestPrefsPersistenceAndSettings(t *testing.T) {
	tmpDir := t.TempDir()
	p := newPetController(tmpDir, tmpDir, "http://127.0.0.1:47921", 1.25)

	p.executeAction("toggle_audio", "")
	p.executeAction("toggle_stroll", "")
	p.executeAction("toggle_pin", "")
	p.executeAction("toggle_audio", "")

	p2 := newPetController(tmpDir, tmpDir, "http://127.0.0.1:47921", 1.25)
	if !p2.audioEnabled || p2.strollEnabled || p2.pinned {
		t.Fatalf("persisted prefs mismatch: audio=%v stroll=%v pinned=%v", p2.audioEnabled, p2.strollEnabled, p2.pinned)
	}

	p.saveSettings("quiet", 35, "Iris", "指挥官")
	p3 := newPetController(tmpDir, tmpDir, "http://127.0.0.1:47921", 1.25)
	if p3.idleFrequency != "quiet" || p3.audioVolume != 35 || !p3.audioEnabled || p3.selfName != "Iris" || p3.userName != "指挥官" {
		t.Fatalf("persisted settings mismatch: freq=%q vol=%d audio=%v self=%q user=%q", p3.idleFrequency, p3.audioVolume, p3.audioEnabled, p3.selfName, p3.userName)
	}
	// Quick mute & unmute restores remembered non-zero volume (35%).
	p3.executeAction("toggle_audio", "")
	if p3.audioVolume != 0 || p3.audioEnabled {
		t.Fatalf("mute failed: vol=%d en=%v", p3.audioVolume, p3.audioEnabled)
	}
	p3.executeAction("toggle_audio", "")
	if p3.audioVolume != 35 || !p3.audioEnabled {
		t.Fatalf("unmute did not restore 35%%: vol=%d en=%v", p3.audioVolume, p3.audioEnabled)
	}

	gotLine := p3.formatDialogue("%Self%不是在偷看，%User%别误会。")
	if gotLine != "Iris不是在偷看，指挥官别误会。" {
		t.Fatalf("formatDialogue = %q", gotLine)
	}

	p.mu.Lock()
	p.nextAutoAt = time.Now().Add(5 * time.Second)
	p.mu.Unlock()
	p.postponeAutoInteraction(60 * time.Second)
	p.mu.RLock()
	rem := time.Until(p.nextAutoAt)
	p.mu.RUnlock()
	if rem < 58*time.Second {
		t.Fatalf("postponeAutoInteraction did not push nextAutoAt >= 60s (rem=%v)", rem)
	}
}

func TestDetectTouchZone6Zones(t *testing.T) {
	w, h := 300, 538
	toXY := func(u, v float64) (int, int) {
		canvasTop := float64(h) * 0.08
		canvasH := float64(h) - canvasTop
		return int(u * float64(w)), int(canvasTop + v*canvasH)
	}

	cases := []struct {
		name string
		u, v float64
		want string
	}{
		{"left_ear", 0.35, 0.13, "ears_flower"},
		{"right_ear_iris", 0.59, 0.14, "ears_flower"},
		{"headpat_crown", 0.48, 0.22, "headpat"},
		{"chest_bodice", 0.48, 0.36, "chest"},
		{"fluffy_tail", 0.72, 0.70, "tail"},
		{"left_hand_sleeve", 0.25, 0.45, "hands"},
		{"right_thigh_garter", 0.45, 0.75, "legs"},
	}
	for _, tc := range cases {
		x, y := toXY(tc.u, tc.v)
		got := detectTouchZone(x, y, w, h, 1.0, false, "home")
		if got != tc.want {
			t.Fatalf("%s (%.2f,%.2f): got zone %q, want %q", tc.name, tc.u, tc.v, got, tc.want)
		}
	}
	if z := detectTouchZone(150, 200, w, h, 0.7, false, "peek_window_top"); z != "peek_top" {
		t.Fatalf("peek_window_top zone = %q", z)
	}
	if z := detectTouchZone(150, 200, w, h, 1.0, true, "peek_left"); !strings.HasPrefix(z, "peek_side") {
		t.Fatalf("peek_left zone = %q", z)
	}
}

func TestComputeWindowTopPlacementAdaptiveScale(t *testing.T) {
	wa := winRect{Left: 0, Top: 0, Right: 3840, Bottom: 2100}
	physW, physH := 375, 669

	_, ty1, sc1 := computeWindowTopPlacement(winRect{Left: 400, Top: 450, Right: 2400, Bottom: 1600}, wa, physW, physH, 0.62)
	if sc1 != 1.0 {
		t.Fatalf("generous headroom scale = %.3f, want 1.0", sc1)
	}
	ledgeY1 := ty1 + int(float64(physH)*0.404+0.5)
	if absInt(ledgeY1-450) > 1 {
		t.Fatalf("generous headroom ledgeY = %d, want 450", ledgeY1)
	}

	_, ty2, sc2 := computeWindowTopPlacement(winRect{Left: 400, Top: 120, Right: 2400, Bottom: 1600}, wa, physW, physH, 0.62)
	if sc2 < 0.56 || sc2 > 0.68 {
		t.Fatalf("mid headroom scale = %.3f, want ~0.62", sc2)
	}
	ledgeY2 := ty2 + int(float64(physH)*0.404+0.5)
	if absInt(ledgeY2-120) > 2 {
		t.Fatalf("mid headroom ledgeY = %d, want 120", ledgeY2)
	}

	_, ty3, sc3 := computeWindowTopPlacement(winRect{Left: 277, Top: 49, Right: 3840, Bottom: 1639}, wa, physW, physH, 0.62)
	if sc3 != 0.42 {
		t.Fatalf("tight headroom scale = %.3f, want 0.42", sc3)
	}
	earsY3 := ty3 + int(float64(physH)*(0.404-0.288*sc3))
	if earsY3 < -2 {
		t.Fatalf("tight headroom ears clipped off-screen: earsY=%d", earsY3)
	}
}

func TestComputeSafeInsets(t *testing.T) {
	wa := winRect{Left: 0, Top: 0, Right: 3840, Bottom: 2100}
	insL := computeSafeInsets(winRect{Left: -24, Top: 800, Right: 351, Bottom: 1469}, wa)
	if insL.Left < 0.06 || insL.Left > 0.07 || insL.Right != 0 || insL.Top != 0 || insL.Bottom != 0 {
		t.Fatalf("peek_left safeInsets unexpected: %+v", insL)
	}
	insR := computeSafeInsets(winRect{Left: 3489, Top: 800, Right: 3864, Bottom: 1469}, wa)
	if insR.Right < 0.06 || insR.Right > 0.07 || insR.Left != 0 {
		t.Fatalf("peek_right safeInsets unexpected: %+v", insR)
	}
}

func TestWin32ClickTriggersL2DAndContextMenu(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(repoRoot, "assets", "video", "green_touch_headpat.mp4")); err != nil {
		t.Skip("video assets not found")
	}
	tmpDir := t.TempDir()
	p := newPetController(repoRoot, tmpDir, "http://127.0.0.1:47921", 1.25)
	defer p.video.Close()

	pw, ph := p.physicalWindowSize()
	canvasTop := float64(ph) * 0.08
	canvasH := float64(ph) - canvasTop

	// 1. Simulate Win32 WM_LBUTTONDOWN -> WM_LBUTTONUP (onMouseUp BEFORE ReleaseCapture's WM_CAPTURECHANGED).
	headX := int(0.48 * float64(pw))
	headY := int(canvasTop + 0.22*canvasH)
	p.onMouseDown(headX, headY)
	p.onMouseUp(headX, headY)
	p.onMouseCaptureLost()

	// Wait briefly for async handleTouchPoke goroutine to start clip and display chat bubble.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.RLock()
		vis := p.bubble.Visible
		mode := p.bubble.Mode
		p.mu.RUnlock()
		if vis && mode == "chat" && p.video.CurrentClipKey() == "green_touch_headpat" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	p.mu.RLock()
	vis, mode, body := p.bubble.Visible, p.bubble.Mode, p.bubble.Body
	p.mu.RUnlock()
	if !vis || mode != "chat" || body == "" {
		t.Fatalf("headpat click did not open chat bubble: vis=%v mode=%q body=%q", vis, mode, body)
	}
	if got := p.video.CurrentClipKey(); got != "green_touch_headpat" {
		t.Fatalf("headpat click clip = %q, want green_touch_headpat", got)
	}

	// 2. Simulate right-click -> render menu -> click toggle_audio item.
	p.onRightClick(pw/2, ph/2)
	buf := make([]byte, pw*ph*4)
	p.mu.RLock()
	in := UIOverlayInput{WinW: pw, WinH: ph, DPIScale: 1.25, Behavior: p.behavior, State: p.currentState, CurScale: 1.0, Menu: p.menu}
	p.mu.RUnlock()
	hits := RenderUIOverlay(buf, in)
	p.mu.Lock()
	p.hitRects = hits
	beforeAudio := p.audioEnabled
	p.mu.Unlock()

	var audioRect uiHitRect
	for _, h := range hits {
		if h.ID == "m_audio" {
			audioRect = h
			break
		}
	}
	if audioRect.W == 0 {
		t.Fatalf("m_audio hit rect missing from context menu")
	}
	p.onMouseDown(audioRect.X+audioRect.W/2, audioRect.Y+audioRect.H/2)
	p.onMouseUp(audioRect.X+audioRect.W/2, audioRect.Y+audioRect.H/2)
	p.mu.RLock()
	afterAudio := p.audioEnabled
	p.mu.RUnlock()
	if afterAudio == beforeAudio {
		t.Fatalf("clicking m_audio did not toggle audioEnabled (remained %v)", afterAudio)
	}

	// 3. Test dragging the volume slider inside the right-click menu to ~50%.
	var sliderRect uiHitRect
	for _, h := range hits {
		if h.ID == "m_vol_slider" {
			sliderRect = h
			break
		}
	}
	if sliderRect.W <= 10 {
		t.Fatalf("m_vol_slider hit rect missing from context menu")
	}
	midX := sliderRect.X + sliderRect.W/2
	midY := sliderRect.Y + sliderRect.H/2
	p.onMouseDown(midX, midY)
	p.onMouseMove(sliderRect.X+sliderRect.W/4, midY)
	p.onMouseUp(sliderRect.X+sliderRect.W/4, midY)
	p.mu.RLock()
	volGot := p.audioVolume
	p.mu.RUnlock()
	if volGot < 20 || volGot > 30 {
		t.Fatalf("dragging volume slider to 25%% yielded audioVolume=%d, want ~25", volGot)
	}
}

func TestAudioPlayerWAVPlayback(t *testing.T) {
	audioDir := filepath.Join("..", "..", "assets", "audio")
	entries, err := os.ReadDir(audioDir)
	if err != nil {
		t.Skip("audio assets not found")
	}
	count := 0
	for _, e := range entries {
		if !strings.HasSuffix(strings.ToLower(e.Name()), ".wav") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(audioDir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		scaled, dur := scaleWAV16(raw, 0.8)
		if len(scaled) != len(raw) || dur < 100*time.Millisecond {
			t.Fatalf("invalid WAV %s: len=%d dur=%v", e.Name(), len(scaled), dur)
		}
		if count == 0 {
			// Prove PlaySoundW accepts our scaled in-memory PCM WAV on Windows, then stop immediately.
			ret, _, _ := procPlaySoundW.Call(uintptr(unsafe.Pointer(&scaled[0])), 0, sndMemory|sndAsync|sndNoDefault)
			procPlaySoundW.Call(0, 0, 0)
			if ret == 0 {
				t.Fatalf("winmm PlaySoundW returned FALSE for %s", e.Name())
			}
		}
		count++
	}
	if count < 19 {
		t.Fatalf("expected >=19 WAV cues (7 done + 4 asking + 4 error + 4 de), found %d", count)
	}
	if volumeToGain(0) != 0 || volumeToGain(100) != 1.0 || volumeToGain(25) <= 0 || volumeToGain(25) >= 0.25 {
		t.Fatalf("unexpected perceptual volumeToGain curve: 0=%.3f 25=%.3f 100=%.3f", volumeToGain(0), volumeToGain(25), volumeToGain(100))
	}
	ap := newAudioPlayer(filepath.Join("..", ".."))
	if time.Since(ap.lastIdleSighAt) >= time.Minute {
		t.Fatalf("newAudioPlayer must initialize lastIdleSighAt to now so idle sigh does not fire immediately")
	}

	// Verify real repo audio pools (Done=7, Asking=4, Error=4) match title maps and never repeat consecutively.
	poolExpect := []struct {
		base   string
		wantN  int
		titles map[string]string
	}{
		{"zh_v2_done", 7, doneTitleByClip},
		{"zh_v2_asking", 4, askingTitleByClip},
		{"zh_v2_error", 4, errorTitleByClip},
	}
	for _, pe := range poolExpect {
		keys := ap.listPoolKeys(pe.base)
		if len(keys) != pe.wantN {
			t.Fatalf("pool %s: expected %d keys, got %d (%v)", pe.base, pe.wantN, len(keys), keys)
		}
		for _, k := range keys {
			if pe.titles[k] == "" {
				t.Fatalf("pool %s: missing bubble title mapping for clip %q", pe.base, k)
			}
		}
		prev := ""
		for i := 0; i < 20; i++ {
			ap.mu.Lock()
			got := ap.pickVariantKeyLocked(pe.base)
			ap.mu.Unlock()
			if got == prev {
				t.Fatalf("pool %s: pickVariantKeyLocked repeated %q consecutively on iteration %d", pe.base, got, i)
			}
			prev = got
		}
	}
}

func TestManualBehaviorResumesWorkingAfterInteract(t *testing.T) {
	tmpDir := t.TempDir()
	p := newPetController(tmpDir, tmpDir, "http://127.0.0.1:47921", 1.25)

	// 1. Companion puts Iris into active "working" state.
	p.handleCompanionEvent(sseStateEvent{Seq: 1, State: "working", Reason: "pre_tool"})
	p.mu.RLock()
	if p.serverState != "working" || p.currentState != "working" {
		t.Fatalf("expected working state, got server=%q cur=%q", p.serverState, p.currentState)
	}
	p.mu.RUnlock()

	// 2. User manually clicks "peek_window_top" while Working -> serverState MUST stay "working"!
	p.executeAction("behavior", "peek_window_top")
	p.setBehavior("peek_window_top", false, "")
	p.mu.RLock()
	if p.serverState != "working" {
		t.Fatalf("manual behavior clobbered serverState: got %q, want working", p.serverState)
	}
	if p.shouldAutoResumeActiveStateLocked(time.Now()) {
		t.Fatalf("should NOT auto-resume immediately while user just interacted")
	}
	// 3. After 16 seconds with no further interaction -> MUST auto-resume Working!
	if !p.shouldAutoResumeActiveStateLocked(time.Now().Add(16 * time.Second)) {
		t.Fatalf("expected auto-resume after 16s of inactivity while serverState=working")
	}
	p.mu.RUnlock()

	// 4. Returning home restores currentState = "working" immediately!
	p.returnHome(false)
	p.mu.RLock()
	if p.behavior != "home" || p.currentState != "working" {
		t.Fatalf("after returnHome: behavior=%q currentState=%q, want home/working", p.behavior, p.currentState)
	}
	p.mu.RUnlock()

	// 5. While idle, manual dock must NOT auto-resume (respects user pin on window top).
	p.handleCompanionEvent(sseStateEvent{Seq: 2, State: "idle", Reason: "done_settle"})
	p.setBehavior("peek_window_top", false, "")
	p.mu.Lock()
	p.manualDock = true
	resumedIdle := p.shouldAutoResumeActiveStateLocked(time.Now().Add(60 * time.Second))
	p.mu.Unlock()
	if resumedIdle {
		t.Fatalf("manual dock during idle should NOT auto-resume")
	}
}

func TestOverheadBadgesInboxAndWorkingMicroBubbles(t *testing.T) {
	if sz := unsafe.Sizeof(winKeyboardInput{}); sz != 40 {
		t.Fatalf("winKeyboardInput size=%d, want 40 bytes on amd64 Windows", sz)
	}
	winW, winH := 300, 538
	unread := []SessionNotice{
		{ConversationID: "conv-1", Title: "Gemini Iris", State: "asking", Question: "先发 1.2.2 还是直接做 1.3.0？"},
		{ConversationID: "conv-2", Title: "WittyWorkGo", State: "error", Detail: "测试断言失败"},
		{ConversationID: "conv-3", Title: "文档整理", State: "done", Detail: "本轮已完成"},
	}

	// 1. Single Done ✓ badge, Error ! badge, Asking ? badge, and expanded Session Inbox Popover.
	for _, tc := range []struct {
		name      string
		items     []SessionNotice
		inboxOpen bool
		wantHits  int
	}{
		{"single_done_check", unread[2:3], false, 1},
		{"single_error_bang", unread[1:2], false, 1},
		{"multi_asking_inbox", unread, true, 5}, // badge + clear_all + 3 rows
	} {
		buf := make([]byte, winW*winH*4)
		hits := RenderUIOverlay(buf, UIOverlayInput{
			WinW: winW, WinH: winH, DPIScale: 1.25, Behavior: "home", State: "working", CurScale: 1.0,
			Unread:    tc.items,
			InboxOpen: tc.inboxOpen,
			TimeSec:   1.2,
			HoverID:   "inbox_row_0",
		})
		if len(hits) != tc.wantHits {
			t.Fatalf("%s: expected %d hit rects, got %d (%+v)", tc.name, tc.wantHits, len(hits), hits)
		}
	}

	// 2. Working random micro-bubbles fire cleanly when due, never repeat consecutively, and respect inboxOpen.
	tmpDir := t.TempDir()
	p := newPetController(tmpDir, tmpDir, "http://127.0.0.1:47921", 1.25)
	p.handleCompanionEvent(sseStateEvent{Seq: 1, State: "working", Reason: "thinking"})

	prevBody := ""
	for i := 0; i < 6; i++ {
		p.mu.Lock()
		p.bubble = BubbleState{}
		p.nextWorkBubbleAt = time.Now().Add(-time.Second)
		p.mu.Unlock()
		p.maybeTriggerWorkingBubble(time.Now())
		p.mu.RLock()
		vis := p.bubble.Visible
		body := p.bubble.Body
		p.mu.RUnlock()
		if !vis || body == "" {
			t.Fatalf("iter %d: expected working thought micro-bubble to appear", i)
		}
		if body == prevBody {
			t.Fatalf("iter %d: working thought bubble repeated %q consecutively", i, body)
		}
		prevBody = body
	}

	// Inbox open suppresses working micro-bubbles cleanly.
	p.mu.Lock()
	p.bubble = BubbleState{}
	p.inboxOpen = true
	p.nextWorkBubbleAt = time.Now().Add(-time.Second)
	p.mu.Unlock()
	p.maybeTriggerWorkingBubble(time.Now())
	p.mu.RLock()
	if p.bubble.Visible {
		t.Fatalf("working thought bubble should not appear while session inbox popover is open")
	}
	p.mu.RUnlock()

	// 3. Switching from peek/dock (Done/Idle with unread badge from Conv B) to Working on Conv A
	//    MUST preserve Conv B's unread badge across peek, returnHome, and working!
	for _, dock := range []string{"peek_window_top", "peek_right", "peek_bottom"} {
		p2 := newPetController(tmpDir, tmpDir, "http://127.0.0.1:47921", 1.25)
		convB := []SessionNotice{{ConversationID: "conv-b", Title: "Code Localization", State: "done", Detail: "本轮已完成"}}
		p2.handleCompanionEvent(sseStateEvent{Seq: 1, State: "done", Reason: "turn_complete", Unread: convB})
		p2.handleCompanionEvent(sseStateEvent{Seq: 2, State: "idle", Reason: "done_settled", Unread: convB})
		p2.setBehavior(dock, false, "curious")
		// Now Conv A starts Working while Conv B stays unread.
		p2.handleCompanionEvent(sseStateEvent{Seq: 3, State: "working", Reason: "thinking", ConversationID: "conv-a", ActiveCount: 1, Unread: convB})
		p2.mu.RLock()
		gotUnread := len(p2.unreadSessions)
		behNow := p2.behavior
		stNow := p2.currentState
		p2.mu.RUnlock()
		if gotUnread != 1 || p2.unreadSessions[0].ConversationID != "conv-b" {
			t.Fatalf("dock=%s -> working dropped other session unread badge! got=%+v", dock, p2.unreadSessions)
		}
		buf := make([]byte, winW*winH*4)
		hits := RenderUIOverlay(buf, UIOverlayInput{
			WinW: winW, WinH: winH, DPIScale: 1.25, Behavior: behNow, State: stNow, CurScale: 0.65,
			Unread: p2.unreadSessions, TimeSec: 0.5,
		})
		if len(hits) != 1 || hits[0].Kind != "badge_toggle" {
			t.Fatalf("dock=%s -> working failed to render overhead badge_toggle hit rect: %+v", dock, hits)
		}
	}
}

func TestStrollRoamIdlePreservesMemorizedHome(t *testing.T) {
	tmpDir := t.TempDir()
	p := newPetController(tmpDir, tmpDir, "http://127.0.0.1:47921", 1.25)

	// User explicitly dragged Iris to a custom workstation (homeX=320, homeY=410).
	p.mu.Lock()
	p.hasHome = true
	p.homeX = 320
	p.homeY = 410
	p.savePrefsLocked()
	p.mu.Unlock()

	// After strolling finishes, Iris enters "roam_idle" (standing idle away from home, NOT "home").
	p.setBehavior("roam_idle", false, "")
	p.mu.RLock()
	if p.behavior != "roam_idle" || !isStandingFullBody(p.behavior) {
		t.Fatalf("expected roam_idle full-body state, got %q", p.behavior)
	}
	if p.homeX != 320 || p.homeY != 410 {
		t.Fatalf("stroll must never mutate memorized home: got (%d,%d)", p.homeX, p.homeY)
	}
	p.mu.RUnlock()

	// When Working arrives while in roam_idle, behavior transitions back to "home" via returnHome
	// (instead of sitting down on the baroque chair at the stroll spot!).
	p.handleCompanionEvent(sseStateEvent{Seq: 1, State: "working", Reason: "thinking"})
	p.mu.RLock()
	behAfterWork := p.behavior
	hx, hy := p.homeX, p.homeY
	p.mu.RUnlock()
	if behAfterWork != "home" {
		t.Fatalf("expected working during roam_idle to return home, got behavior=%q", behAfterWork)
	}
	if hx != 320 || hy != 410 {
		t.Fatalf("memorized home drifted after returnHome: got (%d,%d), want (320,410)", hx, hy)
	}
}

func TestSSEHandlesCompanionRestartSeqReset(t *testing.T) {
	tmpDir := t.TempDir()
	p := newPetController(tmpDir, tmpDir, "http://127.0.0.1:47921", 1.25)

	// 1. Companion server #1 reaches seq=506 with a stale unread session from yesterday.
	p.handleCompanionEvent(sseStateEvent{
		Seq:       506,
		State:     "idle",
		Reason:    "done_settled",
		Timestamp: 1797341600000,
		Unread:    []SessionNotice{{ConversationID: "old-conv", Title: "Old Session", State: "done"}},
	})
	p.mu.RLock()
	if p.lastStateSeq != 506 || len(p.unreadSessions) != 1 {
		t.Fatalf("unexpected initial state: seq=%d unread=%+v", p.lastStateSeq, p.unreadSessions)
	}
	p.mu.RUnlock()

	// 2. Same-instance exact replay (seq=506, same timestamp) is deduplicated.
	p.handleCompanionEvent(sseStateEvent{
		Seq:       506,
		State:     "working",
		Timestamp: 1797341600000,
	})
	p.mu.RLock()
	if p.serverState != "idle" {
		t.Fatalf("exact duplicate replay should be ignored, got state=%q", p.serverState)
	}
	p.mu.RUnlock()

	// 3. Antigravity restarts iris-companion.exe: seq resets to 1 & 2 with newer timestamps!
	//    Detached iris-pet MUST accept them and clear stale unread from server #1.
	p.handleCompanionEvent(sseStateEvent{
		Seq:       1,
		State:     "idle",
		Reason:    "startup",
		Timestamp: 1797387000000,
	})
	p.handleCompanionEvent(sseStateEvent{
		Seq:            2,
		State:          "working",
		Reason:         "thinking",
		ConversationID: "new-conv",
		Timestamp:      1797387005000,
	})
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.lastStateSeq != 2 || p.serverState != "working" || len(p.unreadSessions) != 0 {
		t.Fatalf("expected pet to resync after companion restart (seq=2 working unread=0), got seq=%d state=%q unread=%+v",
			p.lastStateSeq, p.serverState, p.unreadSessions)
	}
}
