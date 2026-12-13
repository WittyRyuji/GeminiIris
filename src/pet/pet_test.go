package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLocalEventServerSSEAndActionToggles(t *testing.T) {
	tmpDir := t.TempDir()
	p := newPetController(tmpDir, tmpDir, "http://127.0.0.1:47921")
	if err := p.startLocalEventServer(); err != nil {
		t.Fatalf("startLocalEventServer failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.petAPIURL+"/events", nil)
	if err != nil {
		t.Fatalf("new request failed: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("connect /events failed: %v", err)
	}
	defer resp.Body.Close()

	eventsCh := make(chan uiEvent, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var ev uiEvent
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) == nil {
				eventsCh <- ev
			}
		}
	}()

	// 1. Expect initial 5 snapshot events: prefs, scale, bounds, behavior, state.
	gotTypes := map[string]bool{}
	for i := 0; i < 5; i++ {
		select {
		case ev := <-eventsCh:
			gotTypes[ev.Type] = true
		case <-time.After(1500 * time.Millisecond):
			t.Fatalf("timed out waiting for initial SSE snapshot #%d (got=%v)", i+1, gotTypes)
		}
	}
	for _, want := range []string{"prefs", "scale", "bounds", "behavior", "state"} {
		if !gotTypes[want] {
			t.Fatalf("missing initial SSE event type %q (got=%v)", want, gotTypes)
		}
	}

	// 2. Push working -> done -> idle state transitions and confirm live delivery.
	for idx, st := range []string{"working", "done", "idle"} {
		p.pushUI("state", sseStateEvent{Seq: uint64(idx + 1), State: st})
		select {
		case ev := <-eventsCh:
			if ev.Type != "state" {
				t.Fatalf("expected state event, got %q", ev.Type)
			}
			m, ok := ev.Data.(map[string]any)
			if !ok || m["state"] != st {
				t.Fatalf("expected state %q, got %#v", st, ev.Data)
			}
		case <-time.After(1500 * time.Millisecond):
			t.Fatalf("timed out waiting for state %q over SSE", st)
		}
	}

	// 3. Test POST /action toggles for audio, stroll, pin + JSON response + SSE broadcast + disk persistence.
	tests := []struct {
		action string
		field  string
		want   bool
	}{
		{"toggle_audio", "audioEnabled", false},
		{"toggle_stroll", "strollEnabled", false},
		{"toggle_pin", "pinned", false},
		{"toggle_audio", "audioEnabled", true},
	}
	for _, tc := range tests {
		body, _ := json.Marshal(map[string]string{"action": tc.action})
		postResp, err := http.Post(p.petAPIURL+"/action", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("POST /action %s failed: %v", tc.action, err)
		}
		var out map[string]any
		if err := json.NewDecoder(postResp.Body).Decode(&out); err != nil {
			_ = postResp.Body.Close()
			t.Fatalf("decode /action %s response failed: %v", tc.action, err)
		}
		_ = postResp.Body.Close()
		if got, ok := out[tc.field].(bool); !ok || got != tc.want {
			t.Fatalf("POST /action %s: field %s = %#v, want %v", tc.action, tc.field, out[tc.field], tc.want)
		}
	}

	// Verify prefs persisted cleanly to pet_prefs.json.
	p2 := newPetController(tmpDir, tmpDir, "http://127.0.0.1:47921")
	if !p2.audioEnabled || p2.strollEnabled || p2.pinned {
		t.Fatalf("persisted prefs mismatch: audio=%v stroll=%v pinned=%v", p2.audioEnabled, p2.strollEnabled, p2.pinned)
	}

	// 4. Verify /api/bootstrap returns petApiUrl cleanly without lock contention.
	rr := httptest.NewRecorder()
	p.assetHandler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/bootstrap", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/bootstrap status = %d", rr.Code)
	}
	var bootCfg map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &bootCfg); err != nil {
		t.Fatalf("decode /api/bootstrap failed: %v", err)
	}
	if bootCfg["petApiUrl"] != p.petAPIURL {
		t.Fatalf("bootstrap petApiUrl = %#v, want %q", bootCfg["petApiUrl"], p.petAPIURL)
	}

	// 5. Verify save_settings persistence + touch_interact 60s postponement.
	setBody, _ := json.Marshal(map[string]string{
		"action":        "save_settings",
		"idleFrequency": "quiet",
		"selfName":      "Iris",
		"userName":      "指挥官",
	})
	setResp, err := http.Post(p.petAPIURL+"/action", "application/json", bytes.NewReader(setBody))
	if err != nil {
		t.Fatalf("POST /action save_settings failed: %v", err)
	}
	var setOut map[string]any
	_ = json.NewDecoder(setResp.Body).Decode(&setOut)
	_ = setResp.Body.Close()
	if setOut["idleFrequency"] != "quiet" || setOut["selfName"] != "Iris" || setOut["userName"] != "指挥官" {
		t.Fatalf("save_settings mismatch: %#v", setOut)
	}
	p3 := newPetController(tmpDir, tmpDir, "http://127.0.0.1:47921")
	if p3.idleFrequency != "quiet" || p3.selfName != "Iris" || p3.userName != "指挥官" {
		t.Fatalf("persisted settings mismatch: freq=%q self=%q user=%q", p3.idleFrequency, p3.selfName, p3.userName)
	}

	p.mu.Lock()
	p.nextAutoAt = time.Now().Add(5 * time.Second)
	p.mu.Unlock()
	touchBody, _ := json.Marshal(map[string]string{"action": "touch_interact"})
	touchResp, err := http.Post(p.petAPIURL+"/action", "application/json", bytes.NewReader(touchBody))
	if err != nil {
		t.Fatalf("POST /action touch_interact failed: %v", err)
	}
	_ = touchResp.Body.Close()
	p.mu.RLock()
	rem := time.Until(p.nextAutoAt)
	p.mu.RUnlock()
	if rem < 58*time.Second {
		t.Fatalf("touch_interact did not postpone nextAutoAt >= 60s (rem=%v)", rem)
	}
}

func TestComputeWindowTopPlacementAdaptiveScale(t *testing.T) {
	wa := winRect{Left: 0, Top: 0, Right: 3840, Bottom: 2100}
	physW, physH := 375, 669

	// Case 1: Generous headroom -> full scale 1.0, ledge glued to fgRC.Top (450).
	_, ty1, sc1 := computeWindowTopPlacement(winRect{Left: 400, Top: 450, Right: 2400, Bottom: 1600}, wa, physW, physH, 0.62)
	if sc1 != 1.0 {
		t.Fatalf("generous headroom scale = %.3f, want 1.0", sc1)
	}
	ledgeY1 := ty1 + int(float64(physH)*0.404+0.5)
	if absInt(ledgeY1-450) > 1 {
		t.Fatalf("generous headroom ledgeY = %d, want 450", ledgeY1)
	}

	// Case 2: Mid headroom (120px) -> shrinks proportionally (~0.62), ledge still glued to 120.
	_, ty2, sc2 := computeWindowTopPlacement(winRect{Left: 400, Top: 120, Right: 2400, Bottom: 1600}, wa, physW, physH, 0.62)
	if sc2 < 0.56 || sc2 > 0.68 {
		t.Fatalf("mid headroom scale = %.3f, want ~0.62", sc2)
	}
	ledgeY2 := ty2 + int(float64(physH)*0.404+0.5)
	if absInt(ledgeY2-120) > 2 {
		t.Fatalf("mid headroom ledgeY = %d, want 120", ledgeY2)
	}

	// Case 3: Tight headroom (49px, e.g. Antigravity near top) -> clamps smoothly to minScale 0.42, ears stay on-screen.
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
	// peek_left sits at Left=-24 -> Left inset should be ~24/375 = 0.064, others 0.
	insL := computeSafeInsets(winRect{Left: -24, Top: 800, Right: 351, Bottom: 1469}, wa)
	if insL.Left < 0.06 || insL.Left > 0.07 || insL.Right != 0 || insL.Top != 0 || insL.Bottom != 0 {
		t.Fatalf("peek_left safeInsets unexpected: %+v", insL)
	}
	// peek_right sits at Right=3864 -> Right inset should be ~24/375 = 0.064.
	insR := computeSafeInsets(winRect{Left: 3489, Top: 800, Right: 3864, Bottom: 1469}, wa)
	if insR.Right < 0.06 || insR.Right > 0.07 || insR.Left != 0 {
		t.Fatalf("peek_right safeInsets unexpected: %+v", insR)
	}
}
