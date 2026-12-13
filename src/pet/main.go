package main

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed tray_icon.png
var trayIconPNG []byte

//go:embed pet_ui.html
var petUIHTML []byte

const (
	hitMaskW = 48
	hitMaskH = 86
)

type petServerInfo struct {
	Addr  string `json:"addr"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

type sseStateEvent struct {
	Seq       uint64   `json:"seq"`
	State     string   `json:"state"`
	Reason    string   `json:"reason,omitempty"`
	ToolName  string   `json:"toolName,omitempty"`
	Detail    string   `json:"detail,omitempty"`
	Question  string   `json:"question,omitempty"`
	Options   []string `json:"options,omitempty"`
	Timestamp int64    `json:"timestamp"`
}

type uiEvent struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type safeInsets struct {
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
}

type petPrefs struct {
	HasHome       bool   `json:"hasHome"`
	HomeX         int    `json:"homeX"`
	HomeY         int    `json:"homeY"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	AudioEnabled  bool   `json:"audioEnabled"`
	StrollEnabled bool   `json:"strollEnabled"`
	Pinned        bool   `json:"pinned"`
	IdleFrequency string `json:"idleFrequency,omitempty"` // "quiet" | "relaxed" | "normal" | "lively"
	SelfName      string `json:"selfName,omitempty"`
	UserName      string `json:"userName,omitempty"`
}

// PetController bridges Wails v3 transparent window physics, autonomous strolling/peeking,
// active window-top perching, remembered home position, click-through hit-testing, tray, and real TCP SSE.
// PetController 负责统筹 Wails v3 透明窗口位移、自主遛弯/趴边/窗口顶栏趴边、记忆工位、像素穿透与实时 SSE 推送。
type PetController struct {
	mu            sync.RWMutex
	app           *application.App
	win           *application.WebviewWindow
	dataDir       string
	pluginRoot    string
	companionURL  string
	petAPIURL     string
	hasHome       bool
	homeX         int
	homeY         int
	width         int
	height        int
	pinned        bool
	ghostMode     bool
	strollEnabled bool
	audioEnabled  bool
	visible       bool
	currentState  string
	lastStateEv   sseStateEvent
	behavior      string // "home" | "stroll" | "peek_right" | "peek_left" | "peek_bottom" | "peek_window_top"
	peekMood      string // "curious" | "impatient" | "bored"
	ignoringMouse   bool
	dragging        bool
	manualDock      bool
	perchTargetHwnd  uintptr
	perchRelX        float64
	renderScale      float64
	lastInsets       safeInsets
	behaviorGen      uint64
	hitMask          []byte
	lastUserDrag     time.Time
	lastUserInteract time.Time
	nextAutoAt       time.Time
	idleFrequency    string
	selfName         string
	userName         string
	rng              *rand.Rand
	uiSubs        map[chan uiEvent]struct{}
	audioMenuItem *application.MenuItem
	strollItem    *application.MenuItem
	pinItem       *application.MenuItem
}

func newPetController(pluginRoot, dataDir, companionURL string) *PetController {
	p := &PetController{
		dataDir:       dataDir,
		pluginRoot:    pluginRoot,
		companionURL:  strings.TrimRight(companionURL, "/"),
		width:         240,
		height:        430,
		pinned:        true,
		ghostMode:     false,
		strollEnabled: true,
		audioEnabled:  true,
		visible:       true,
		currentState:  "idle",
		lastStateEv:   sseStateEvent{Seq: 0, State: "idle", Detail: "待机中"},
		behavior:      "home",
		peekMood:      "curious",
		perchRelX:     0.62,
		renderScale:   1.0,
		idleFrequency: "relaxed",
		selfName:      "我",
		userName:      "Ryuji",
		rng:           rand.New(rand.NewSource(time.Now().UnixNano())),
		uiSubs:        make(map[chan uiEvent]struct{}),
	}
	p.loadPrefs()
	p.scheduleNextAutoLocked(true)
	return p
}

func (p *PetController) prefsPath() string {
	return filepath.Join(p.dataDir, "pet_prefs.json")
}

func (p *PetController) loadPrefs() {
	raw, err := os.ReadFile(p.prefsPath())
	if err != nil {
		return
	}
	var pr petPrefs
	if json.Unmarshal(raw, &pr) != nil {
		return
	}
	if pr.Width >= 140 && pr.Width <= 420 && pr.Height >= 240 && pr.Height <= 760 {
		p.width, p.height = pr.Width, pr.Height
	}
	p.hasHome = pr.HasHome
	p.homeX = pr.HomeX
	p.homeY = pr.HomeY
	p.audioEnabled = pr.AudioEnabled
	p.strollEnabled = pr.StrollEnabled
	p.pinned = pr.Pinned
	if isValidIdleFrequency(pr.IdleFrequency) {
		p.idleFrequency = pr.IdleFrequency
	}
	if s := strings.TrimSpace(pr.SelfName); s != "" {
		p.selfName = s
	}
	if u := strings.TrimSpace(pr.UserName); u != "" {
		p.userName = u
	}
}

func isValidIdleFrequency(f string) bool {
	switch f {
	case "quiet", "relaxed", "normal", "lively":
		return true
	}
	return false
}

func (p *PetController) idleIntervalRangeLocked(atHome bool) (int, int) {
	switch p.idleFrequency {
	case "quiet": // 8 ~ 15 min
		if atHome {
			return 480, 900
		}
		return 300, 600
	case "normal": // 2 ~ 4 min
		if atHome {
			return 120, 240
		}
		return 90, 180
	case "lively": // 1 ~ 2 min
		if atHome {
			return 60, 120
		}
		return 45, 90
	default: // "relaxed" (default): 4 ~ 8 min
		if atHome {
			return 240, 480
		}
		return 150, 300
	}
}

func (p *PetController) scheduleNextAutoLocked(atHome bool) {
	lo, hi := p.idleIntervalRangeLocked(atHome)
	sec := lo
	if hi > lo {
		sec = lo + p.rng.Intn(hi-lo+1)
	}
	p.nextAutoAt = time.Now().Add(time.Duration(sec) * time.Second)
}

func (p *PetController) postponeAutoInteraction(minDelay time.Duration) {
	p.mu.Lock()
	now := time.Now()
	p.lastUserInteract = now
	minTarget := now.Add(minDelay)
	if p.nextAutoAt.Before(minTarget) {
		p.nextAutoAt = minTarget
	}
	p.mu.Unlock()
}

func (p *PetController) savePrefsLocked() {
	if p.dataDir == "" {
		return
	}
	_ = os.MkdirAll(p.dataDir, 0o700)
	pr := petPrefs{
		HasHome:       p.hasHome,
		HomeX:         p.homeX,
		HomeY:         p.homeY,
		Width:         p.width,
		Height:        p.height,
		AudioEnabled:  p.audioEnabled,
		StrollEnabled: p.strollEnabled,
		Pinned:        p.pinned,
		IdleFrequency: p.idleFrequency,
		SelfName:      p.selfName,
		UserName:      p.userName,
	}
	raw, err := json.MarshalIndent(pr, "", "  ")
	if err != nil {
		return
	}
	tmp := p.prefsPath() + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, p.prefsPath())
	}
}

func (p *PetController) prefsSnapshotLocked() map[string]any {
	return map[string]any{
		"audioEnabled":  p.audioEnabled,
		"strollEnabled": p.strollEnabled,
		"pinned":        p.pinned,
		"ghostMode":     p.ghostMode,
		"idleFrequency": p.idleFrequency,
		"selfName":      p.selfName,
		"userName":      p.userName,
	}
}

func (p *PetController) syncTrayCheckboxesLocked() {
	if p.audioMenuItem != nil {
		p.audioMenuItem.SetChecked(p.audioEnabled)
	}
	if p.strollItem != nil {
		p.strollItem.SetChecked(p.strollEnabled)
	}
	if p.pinItem != nil {
		p.pinItem.SetChecked(p.pinned)
	}
}

func (p *PetController) subscribeUI() (<-chan uiEvent, func()) {
	ch := make(chan uiEvent, 16)
	p.mu.Lock()
	p.uiSubs[ch] = struct{}{}
	p.mu.Unlock()
	return ch, func() {
		p.mu.Lock()
		if _, ok := p.uiSubs[ch]; ok {
			delete(p.uiSubs, ch)
			close(ch)
		}
		p.mu.Unlock()
	}
}

// pushUI broadcasts a real-time event over our dedicated local TCP SSE stream (works 100% without Wails JS runtime).
// pushUI 通过独立本地 TCP SSE 流向前端实时广播事件，完全不依赖 Wails JS Runtime 注入。
func (p *PetController) pushUI(evType string, data any) {
	ev := uiEvent{Type: evType, Data: data}
	p.mu.RLock()
	subs := make([]chan uiEvent, 0, len(p.uiSubs))
	for ch := range p.uiSubs {
		subs = append(subs, ch)
	}
	p.mu.RUnlock()

	for _, ch := range subs {
		select {
		case ch <- ev:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
}

// startLocalEventServer starts a real loopback TCP HTTP server for streaming SSE + instant JSON actions.
// startLocalEventServer 启动真实本地回环 TCP HTTP 服务，提供实时 SSE 推送与瞬时菜单切换接口。
func (p *PetController) startLocalEventServer() error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	p.petAPIURL = "http://" + ln.Addr().String()

	mux := http.NewServeMux()
	mux.HandleFunc("/events", p.handleUIEventsSSE)
	mux.HandleFunc("/action", p.handleAction)
	mux.HandleFunc("/drag", p.handleDrag)
	mux.HandleFunc("/hitmask", p.handleHitMask)

	srv := &http.Server{
		Handler:           withLoopbackCORS(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

func withLoopbackCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (p *PetController) handleUIEventsSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := p.subscribeUI()
	defer unsub()

	send := func(ev uiEvent) {
		raw, err := json.Marshal(ev)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
		flusher.Flush()
	}

	// Send immediate live snapshot so the frontend is always 100% synced on connect/reconnect.
	p.mu.RLock()
	stEv := p.lastStateEv
	prefsSnap := p.prefsSnapshotLocked()
	beh := p.behavior
	mood := p.peekMood
	rScale := p.renderScale
	ins := p.lastInsets
	p.mu.RUnlock()

	send(uiEvent{Type: "prefs", Data: prefsSnap})
	send(uiEvent{Type: "scale", Data: map[string]any{"scale": rScale}})
	send(uiEvent{Type: "bounds", Data: ins})
	send(uiEvent{Type: "behavior", Data: map[string]any{"behavior": beh, "flipX": beh == "peek_left", "mood": mood}})
	send(uiEvent{Type: "state", Data: stEv})

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			send(ev)
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (p *PetController) resolveCompanionURL() string {
	p.mu.RLock()
	u := p.companionURL
	dataDir := p.dataDir
	p.mu.RUnlock()
	if dataDir != "" {
		if raw, err := os.ReadFile(filepath.Join(dataDir, "server.json")); err == nil {
			var info petServerInfo
			if json.Unmarshal(raw, &info) == nil && info.Addr != "" {
				return "http://" + info.Addr
			}
		}
	}
	if u != "" {
		return u
	}
	return "http://127.0.0.1:47921"
}

func (p *PetController) physicalWindowSize() (int, int) {
	p.mu.RLock()
	win := p.win
	w, h := p.width, p.height
	p.mu.RUnlock()
	if win != nil {
		if rc, ok := getWindowRect(uintptr(win.NativeWindow())); ok {
			pw := int(rc.Right - rc.Left)
			ph := int(rc.Bottom - rc.Top)
			if pw >= 120 && ph >= 200 {
				return pw, ph
			}
		}
	}
	return w, h
}

func (p *PetController) nextBehaviorGen() uint64 {
	p.mu.Lock()
	p.behaviorGen++
	gen := p.behaviorGen
	p.mu.Unlock()
	return gen
}

func (p *PetController) isGenActive(gen uint64) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.behaviorGen == gen && p.visible && !p.dragging
}

func (p *PetController) defaultCornerPosition() (int, int) {
	wa := getWorkArea()
	w, h := p.physicalWindowSize()
	x := int(wa.Right) - w - 18
	y := int(wa.Bottom) - h
	if x < int(wa.Left) {
		x = int(wa.Left)
	}
	if y < int(wa.Top) {
		y = int(wa.Top)
	}
	return x, y
}

func (p *PetController) homePosition() (int, int) {
	p.mu.RLock()
	has := p.hasHome
	hx, hy := p.homeX, p.homeY
	p.mu.RUnlock()
	if has {
		wa := getWorkArea()
		pw, ph := p.physicalWindowSize()
		hx = clampInt(hx, int(wa.Left)-pw/4, int(wa.Right)-pw*3/4)
		hy = clampInt(hy, int(wa.Top)-ph/6, int(wa.Bottom)-ph*2/3)
		return hx, hy
	}
	return p.defaultCornerPosition()
}

// restoreInitialPosition places the newly created HWND at the exact saved physical (homeX, homeY)
// without Wails logical-DIP multiplication drift across 100%/125%/150%/200% Windows DPI monitors.
// restoreInitialPosition 在窗口句柄创建后按真实物理坐标恢复上次记忆工位，避免 Wails 启动按 DPI 二次缩放导致位置漂移。
func (p *PetController) restoreInitialPosition() {
	for i := 0; i < 60; i++ {
		p.mu.RLock()
		win := p.win
		p.mu.RUnlock()
		if win != nil {
			hwnd := uintptr(win.NativeWindow())
			if hwnd != 0 {
				if rc, ok := getWindowRect(hwnd); ok && (rc.Right-rc.Left) >= 120 {
					hx, hy := p.homePosition()
					moveWindowPhysical(hwnd, int32(hx), int32(hy))
					// Re-assert after WebView2/Wails completes initial DPI show layout.
					for _, delay := range []time.Duration{150 * time.Millisecond, 350 * time.Millisecond} {
						time.Sleep(delay)
						p.mu.RLock()
						beh := p.behavior
						dragging := p.dragging
						p.mu.RUnlock()
						if beh != "home" || dragging {
							return
						}
						hx, hy = p.homePosition()
						moveWindowPhysical(hwnd, int32(hx), int32(hy))
					}
					return
				}
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func (p *PetController) rememberCurrentAsHome() {
	p.mu.RLock()
	win := p.win
	p.mu.RUnlock()
	if win == nil {
		return
	}
	hwnd := uintptr(win.NativeWindow())
	if rc, ok := getWindowRect(hwnd); ok {
		p.mu.Lock()
		p.hasHome = true
		p.homeX = int(rc.Left)
		p.homeY = int(rc.Top)
		p.savePrefsLocked()
		p.mu.Unlock()
	}
}

func (p *PetController) setBehavior(beh string, flipX bool, mood string) {
	p.mu.Lock()
	p.behavior = beh
	if mood != "" {
		p.peekMood = mood
	}
	curMood := p.peekMood
	p.mu.Unlock()
	p.pushUI("behavior", map[string]any{
		"behavior": beh,
		"flipX":    flipX,
		"mood":     curMood,
	})
}

func (p *PetController) setSizePreset(w, h int) {
	p.mu.Lock()
	oldW, oldH := p.width, p.height
	p.width, p.height = w, h
	win := p.win
	if p.hasHome {
		p.homeX += (oldW - w) / 2
		p.homeY += (oldH - h)
	}
	p.savePrefsLocked()
	p.mu.Unlock()
	if win == nil {
		return
	}
	x, y := p.homePosition()
	win.SetSize(w, h)
	moveWindowPhysical(uintptr(win.NativeWindow()), int32(x), int32(y))
}

// glideArcTo moves the window smoothly along a gentle upward Bezier arc (used during starlight orb flight).
// glideArcTo 让窗口沿轻盈抛物线平滑飞抵目标点（用于星光光点瞬移飞行阶段）。
func (p *PetController) glideArcTo(gen uint64, targetX, targetY int, duration time.Duration) bool {
	p.mu.RLock()
	win := p.win
	p.mu.RUnlock()
	if win == nil {
		return false
	}
	hwnd := uintptr(win.NativeWindow())
	rc, ok := getWindowRect(hwnd)
	if !ok {
		return false
	}
	startX, startY := int(rc.Left), int(rc.Top)
	dx := float64(targetX - startX)
	dy := float64(targetY - startY)
	dist := math.Hypot(dx, dy)
	if dist < 4 {
		return true
	}
	if duration <= 0 {
		moveWindowPhysical(hwnd, int32(targetX), int32(targetY))
		return true
	}
	// Slight upward magical arc peaking at midpoint.
	arcLift := math.Min(110.0, dist*0.16)
	midX := (float64(startX) + float64(targetX)) * 0.5
	midY := (float64(startY)+float64(targetY))*0.5 - arcLift

	start := time.Now()
	for {
		if !p.isGenActive(gen) {
			return false
		}
		t := float64(time.Since(start)) / float64(duration)
		if t >= 1.0 {
			moveWindowPhysical(hwnd, int32(targetX), int32(targetY))
			return true
		}
		// Smooth ease-in-out cubic along quadratic Bezier.
		var u float64
		if t < 0.5 {
			u = 4 * t * t * t
		} else {
			u = 1 - math.Pow(-2*t+2, 3)/2
		}
		inv := 1.0 - u
		nx := inv*inv*float64(startX) + 2*inv*u*midX + u*u*float64(targetX)
		ny := inv*inv*float64(startY) + 2*inv*u*midY + u*u*float64(targetY)
		moveWindowPhysical(hwnd, int32(math.Round(nx)), int32(math.Round(ny)))
		time.Sleep(9 * time.Millisecond)
	}
}

func (p *PetController) sleepGen(gen uint64, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if !p.isGenActive(gen) {
			return false
		}
		rem := time.Until(deadline)
		if rem > 16*time.Millisecond {
			rem = 16 * time.Millisecond
		}
		if rem > 0 {
			time.Sleep(rem)
		}
	}
	return p.isGenActive(gen)
}

// teleportTo condenses Iris into a luminous starlight orb, flies cleanly along an arc to (targetX, targetY),
// switches pose while condensed (zero awkward pop), and blooms open at the destination.
// teleportTo 让 Iris 聚成星光光点飞向目标位置并在光点中切换姿势，抵达后绽放展开。
func (p *PetController) teleportTo(gen uint64, targetX, targetY int, targetBeh string, flipX bool, mood string) bool {
	p.mu.RLock()
	win := p.win
	p.mu.RUnlock()
	if win == nil {
		return false
	}
	hwnd := uintptr(win.NativeWindow())
	rc, ok := getWindowRect(hwnd)
	dist := 400.0
	if ok {
		dist = math.Hypot(float64(targetX-int(rc.Left)), float64(targetY-int(rc.Top)))
	}
	// If already right there, just switch pose with a tiny sparkle pulse or directly.
	if dist < 24 {
		p.setBehavior(targetBeh, flipX, mood)
		return true
	}

	// 1. Gather into starlight orb (210ms).
	p.pushUI("warp", map[string]any{"phase": "gather", "ms": 210})
	if !p.sleepGen(gen, 215*time.Millisecond) {
		p.pushUI("warp", map[string]any{"phase": "reset", "ms": 140})
		return false
	}

	// 2. Fly to exact target while condensed as a starlight orb; only commit target pose once arrived!
	flyMs := int(math.Max(260, math.Min(440, dist*0.24)))
	p.pushUI("warp", map[string]any{"phase": "fly", "ms": flyMs})
	if !p.glideArcTo(gen, targetX, targetY, time.Duration(flyMs)*time.Millisecond) {
		p.pushUI("warp", map[string]any{"phase": "reset", "ms": 140})
		return false
	}
	// Firmly lock final physical coordinates and switch pose while still condensed as an orb.
	moveWindowPhysical(hwnd, int32(targetX), int32(targetY))
	p.setBehavior(targetBeh, flipX, mood)
	if !p.sleepGen(gen, 45*time.Millisecond) {
		p.pushUI("warp", map[string]any{"phase": "reset", "ms": 140})
		return false
	}

	// 3. Bloom open out of starlight at the destination (230ms).
	p.pushUI("warp", map[string]any{"phase": "bloom", "ms": 230})
	return true
}

func (p *PetController) setRenderScale(scale float64) {
	if scale < 0.42 {
		scale = 0.42
	}
	if scale > 1.0 {
		scale = 1.0
	}
	p.mu.Lock()
	changed := math.Abs(p.renderScale-scale) >= 0.01
	p.renderScale = scale
	p.mu.Unlock()
	if changed {
		p.pushUI("scale", map[string]any{"scale": scale})
	}
}

// computeWindowTopPlacement calculates exact physical (x, y) and adaptive GPU scale (0.42..1.0)
// so Iris's horizontal forearm/hand ledge (measured at imgY=0.352 -> winY=0.404, head=0.288)
// stays flush on fgRC.Top while her head auto-shrinks gracefully if top headroom is tight.
func computeWindowTopPlacement(fgRC, wa winRect, physW, physH int, relX float64) (int, int, float64) {
	const (
		winLedgeFrac = 0.404 // 0.08 + 0.92 * 0.352 (measured from P_Green_Peek_Top.jpg)
		winHeadFrac  = 0.288 // 0.92 * (0.352 - 0.039)
	)
	if relX < 0.08 {
		relX = 0.08
	}
	if relX > 0.92 {
		relX = 0.92
	}
	headroom := float64(fgRC.Top - wa.Top)
	fullHeadH := winHeadFrac * float64(physH)
	scale := 1.0
	if fullHeadH > 1 {
		scale = headroom / fullHeadH
	}
	if scale < 0.42 {
		scale = 0.42
	}
	if scale > 1.0 {
		scale = 1.0
	}

	visLeft := int(fgRC.Left)
	if visLeft < int(wa.Left) {
		visLeft = int(wa.Left)
	}
	visRight := int(fgRC.Right)
	if visRight > int(wa.Right) {
		visRight = int(wa.Right)
	}
	effHalfW := int(math.Round(float64(physW) * scale * 0.46))
	centerX := visLeft + int(math.Round(float64(visRight-visLeft)*relX))
	centerX = clampInt(centerX, visLeft+effHalfW, visRight-effHalfW)
	targetX := centerX - physW/2

	// Forearm ledge pivot sits at winLedgeFrac (40.4%) of physical window height.
	targetY := int(fgRC.Top) - int(math.Round(float64(physH)*winLedgeFrac))
	minTop := int(wa.Top) - int(math.Round(float64(physH)*(winLedgeFrac-winHeadFrac*scale)))
	if targetY < minTop {
		targetY = minTop
	}
	return targetX, targetY, scale
}

func (p *PetController) trackPerchWindow(gen uint64, targetHwnd uintptr) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	lastX, lastY := math.MinInt32, math.MinInt32
	for range ticker.C {
		p.mu.RLock()
		active := p.behaviorGen == gen && p.behavior == "peek_window_top" && p.visible && p.currentState == "idle"
		dragging := p.dragging
		win := p.win
		relX := p.perchRelX
		p.mu.RUnlock()
		if !active || win == nil {
			return
		}
		if dragging {
			continue
		}
		if !isWindowAliveAndVisible(targetHwnd) {
			p.returnHome(false)
			return
		}
		fgRC, ok := getVisibleWindowRect(targetHwnd)
		if !ok {
			continue
		}
		wa := getWorkArea()
		physW, physH := p.physicalWindowSize()
		tx, ty, scale := computeWindowTopPlacement(fgRC, wa, physW, physH, relX)
		p.setRenderScale(scale)
		if absInt(tx-lastX) >= 1 || absInt(ty-lastY) >= 1 {
			moveWindowPhysical(uintptr(win.NativeWindow()), int32(tx), int32(ty))
			lastX, lastY = tx, ty
		}
	}
}

func (p *PetController) returnHome(resetToCorner bool) {
	p.mu.Lock()
	p.behaviorGen++
	gen := p.behaviorGen
	prev := p.behavior
	p.manualDock = false
	p.perchTargetHwnd = 0
	if resetToCorner {
		p.hasHome = false
		p.savePrefsLocked()
	}
	p.mu.Unlock()
	p.setRenderScale(1.0)
	if resetToCorner || prev != "home" {
		hx, hy := p.homePosition()
		go p.teleportTo(gen, hx, hy, "home", false, "curious")
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 0.65 {
		return 0.65
	}
	return v
}

// computeSafeInsets returns normalized (0..1) fractions of the pet window currently clipped outside the monitor work area.
// computeSafeInsets 计算桌宠窗口当前超出屏幕工作区的四边比例，用于前端气泡/菜单严格避开屏幕裁切。
func computeSafeInsets(rc, wa winRect) safeInsets {
	w := float64(rc.Right - rc.Left)
	h := float64(rc.Bottom - rc.Top)
	if w <= 1 || h <= 1 {
		return safeInsets{}
	}
	return safeInsets{
		Left:   clamp01(float64(wa.Left-rc.Left) / w),
		Right:  clamp01(float64(rc.Right-wa.Right) / w),
		Top:    clamp01(float64(wa.Top-rc.Top) / h),
		Bottom: clamp01(float64(rc.Bottom-wa.Bottom) / h),
	}
}

func (p *PetController) syncSafeInsets(rc winRect) {
	wa := getWorkArea()
	ins := computeSafeInsets(rc, wa)
	p.mu.Lock()
	changed := math.Abs(ins.Left-p.lastInsets.Left) >= 0.004 ||
		math.Abs(ins.Right-p.lastInsets.Right) >= 0.004 ||
		math.Abs(ins.Top-p.lastInsets.Top) >= 0.004 ||
		math.Abs(ins.Bottom-p.lastInsets.Bottom) >= 0.004
	if changed {
		p.lastInsets = ins
	}
	p.mu.Unlock()
	if changed {
		p.pushUI("bounds", ins)
	}
}

func (p *PetController) startHitTestLoop() {
	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()

	for range ticker.C {
		p.mu.RLock()
		win := p.win
		ghost := p.ghostMode
		mask := p.hitMask
		prevIgnore := p.ignoringMouse
		p.mu.RUnlock()
		if win == nil {
			continue
		}

		hwnd := uintptr(win.NativeWindow())
		rc, okRect := getWindowRect(hwnd)
		if okRect {
			p.syncSafeInsets(rc)
		}

		var wantIgnore bool
		if ghost {
			wantIgnore = true
		} else if isLeftMouseDown() {
			wantIgnore = false
		} else if len(mask) == hitMaskW*hitMaskH && okRect {
			cx, cy, okCur := getCursorPos()
			if okCur {
				winW := int(rc.Right - rc.Left)
				winH := int(rc.Bottom - rc.Top)
				if winW > 0 && winH > 0 && cx >= rc.Left && cx < rc.Right && cy >= rc.Top && cy < rc.Bottom {
					relX := float64(cx-rc.Left) / float64(winW)
					relY := float64(cy-rc.Top) / float64(winH)
					mx := int(relX * float64(hitMaskW))
					my := int(relY * float64(hitMaskH))
					if mx >= 0 && mx < hitMaskW && my >= 0 && my < hitMaskH {
						wantIgnore = mask[my*hitMaskW+mx] < 24
					}
				} else {
					wantIgnore = false
				}
			}
		}

		if wantIgnore != prevIgnore {
			p.mu.Lock()
			p.ignoringMouse = wantIgnore
			p.mu.Unlock()
			win.SetIgnoreMouseEvents(wantIgnore)
		}
	}
}

func (p *PetController) randomPeekMood() string {
	moods := []string{"curious", "impatient", "bored"}
	p.mu.Lock()
	defer p.mu.Unlock()
	return moods[p.rng.Intn(len(moods))]
}

func (p *PetController) triggerBehavior(kind string, manual bool) {
	p.mu.RLock()
	win := p.win
	p.mu.RUnlock()
	if win == nil {
		return
	}
	gen := p.nextBehaviorGen()
	wa := getWorkArea()
	physW, physH := p.physicalWindowSize()
	_, homeY := p.homePosition()
	walkY := clampInt(homeY, int(wa.Top), int(wa.Bottom)-physH)
	hwnd := uintptr(win.NativeWindow())

	switch kind {
	case "stroll":
		p.mu.Lock()
		p.manualDock = false
		p.perchTargetHwnd = 0
		p.mu.Unlock()
		p.setRenderScale(1.0)
		minX := int(wa.Left) + int(float64(wa.Right-wa.Left)*0.14)
		maxX := int(wa.Right) - physW - 24
		if maxX <= minX {
			p.setBehavior("home", false, "")
			return
		}
		curX := minX
		if rc, ok := getWindowRect(hwnd); ok {
			curX = int(rc.Left)
		}
		// Pick a clean single-pass strolling distance (~0.9x..1.6x body width) so walking finishes smoothly without loop hitches.
		targetX := minX
		p.mu.Lock()
		for tries := 0; tries < 8; tries++ {
			cand := minX + p.rng.Intn(maxX-minX)
			targetX = cand
			d := absInt(cand - curX)
			if d >= int(float64(physW)*0.9) && d <= int(float64(physW)*1.6) {
				break
			}
		}
		p.mu.Unlock()
		movingRight := targetX > curX
		if p.walkHorizontallyTo(gen, targetX, walkY) && p.isStillIdle(gen) {
			// When walking left (un-mirrored), play exact-seam walk_to_idle; when walking right,
			// crossfade smoothly into un-mirrored idle using independent per-slot flip uniforms.
			if !movingRight && p.hasGreenVideo("green_walk_to_idle") {
				p.setBehavior("stroll_stop", false, "")
				if p.sleepGen(gen, 2400*time.Millisecond) && p.isStillIdle(gen) {
					p.setBehavior("home", false, "")
				}
			} else {
				p.setBehavior("home", false, "")
			}
		}

	case "peek_side":
		// Pick the nearest monitor edge (or toggle to the opposite edge if already side-peeking).
		p.mu.RLock()
		curBeh := p.behavior
		p.mu.RUnlock()
		if curBeh == "peek_right" {
			p.triggerBehavior("peek_left", manual)
			return
		}
		if curBeh == "peek_left" {
			p.triggerBehavior("peek_right", manual)
			return
		}
		curCenter := int(wa.Right)
		if rc, ok := getWindowRect(hwnd); ok {
			curCenter = int(rc.Left+rc.Right) / 2
		}
		midX := int(wa.Left+wa.Right) / 2
		if curCenter < midX {
			p.triggerBehavior("peek_left", manual)
		} else {
			p.triggerBehavior("peek_right", manual)
		}

	case "peek_side_impatient":
		// Triggered after a chest poke finishes: huff and zip to nearest screen edge pouting!
		p.mu.Lock()
		p.manualDock = false
		p.perchTargetHwnd = 0
		p.mu.Unlock()
		p.setRenderScale(1.0)
		curCenter := int(wa.Right)
		if rc, ok := getWindowRect(hwnd); ok {
			curCenter = int(rc.Left+rc.Right) / 2
		}
		midX := int(wa.Left+wa.Right) / 2
		edgeY := clampInt(walkY, int(wa.Top)+20, int(wa.Bottom)-physH)
		if curCenter < midX {
			edgeX := int(wa.Left) - int(math.Round(float64(physW)*0.065))
			p.teleportTo(gen, edgeX, edgeY, "peek_left", true, "impatient")
		} else {
			edgeX := int(wa.Right) - int(math.Round(float64(physW)*0.935))
			p.teleportTo(gen, edgeX, edgeY, "peek_right", false, "impatient")
		}

	case "peek_right":
		p.mu.Lock()
		p.manualDock = manual
		p.perchTargetHwnd = 0
		p.mu.Unlock()
		p.setRenderScale(1.0)
		// Measured flat vertical body cut in P_Green_Peek*.jpg is at imgX = 0.935.
		edgeX := int(wa.Right) - int(math.Round(float64(physW)*0.935))
		edgeY := clampInt(walkY, int(wa.Top)+20, int(wa.Bottom)-physH)
		p.teleportTo(gen, edgeX, edgeY, "peek_right", false, p.randomPeekMood())

	case "peek_left":
		p.mu.Lock()
		p.manualDock = manual
		p.perchTargetHwnd = 0
		p.mu.Unlock()
		p.setRenderScale(1.0)
		// Mirrored flat vertical body cut is at imgX = 0.065 -> flush with monitor left bezel wa.Left.
		edgeX := int(wa.Left) - int(math.Round(float64(physW)*0.065))
		edgeY := clampInt(walkY, int(wa.Top)+20, int(wa.Bottom)-physH)
		p.teleportTo(gen, edgeX, edgeY, "peek_left", true, p.randomPeekMood())

	case "peek_bottom":
		p.mu.Lock()
		p.manualDock = manual
		p.perchTargetHwnd = 0
		p.mu.Unlock()
		p.setRenderScale(1.0)
		minX := int(wa.Left) + 40
		maxX := int(wa.Right) - physW - 40
		targetX := int(wa.Right) - physW - 80
		if maxX > minX {
			p.mu.Lock()
			targetX = minX + p.rng.Intn(maxX-minX)
			p.mu.Unlock()
		}
		// Folded forearms sit at ~94.5% of physical window height -> align flush with top edge of taskbar (wa.Bottom).
		targetY := int(wa.Bottom) - int(math.Round(float64(physH)*0.945))
		p.teleportTo(gen, targetX, targetY, "peek_bottom", false, "")

	case "peek_window_top":
		targetHwnd, fgRC, ok := getPerchableTopWindow(hwnd, physW, physH)
		if !ok {
			if manual {
				p.pushUI("notice", map[string]any{
					"title": "找不到可趴的窗顶哦",
					"body":  "先把一个应用窗口打开到桌面上，我再趴上去~",
				})
				return
			}
			p.triggerBehavior("peek_bottom", false)
			return
		}
		p.mu.Lock()
		p.manualDock = manual
		p.perchTargetHwnd = targetHwnd
		p.perchRelX = 0.62
		p.mu.Unlock()
		targetX, targetY, scale := computeWindowTopPlacement(fgRC, wa, physW, physH, 0.62)
		p.setRenderScale(scale)
		if p.teleportTo(gen, targetX, targetY, "peek_window_top", false, "") {
			go p.trackPerchWindow(gen, targetHwnd)
		}

	case "home":
		p.returnHome(false)
	}
}

// startBehaviorLoop polls every 5s against p.nextAutoAt so user clicks (60s cooldown)
// and runtime idleFrequency changes take effect immediately without stale sleeps.
// startBehaviorLoop 每 5 秒核对 nextAutoAt，确保每次点击延迟 ≥60 秒且设置修改即时生效。
func (p *PetController) startBehaviorLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		now := time.Now()
		p.mu.Lock()
		due := !now.Before(p.nextAutoAt)
		canAct := p.strollEnabled && p.visible && p.currentState == "idle" &&
			!p.manualDock && !p.dragging &&
			now.Sub(p.lastUserDrag) >= 25*time.Second &&
			now.Sub(p.lastUserInteract) >= 60*time.Second
		beh := p.behavior
		if !due {
			p.mu.Unlock()
			continue
		}
		if !canAct {
			// Push slightly forward so we don't fire the instant user finishes interacting.
			if now.Sub(p.lastUserInteract) < 60*time.Second {
				p.nextAutoAt = p.lastUserInteract.Add(60 * time.Second)
			}
			p.mu.Unlock()
			continue
		}
		p.scheduleNextAutoLocked(beh == "home")
		roll := p.rng.Intn(10)
		choices := []string{"stroll", "peek_right", "peek_left", "peek_bottom", "peek_window_top", "home"}
		pick := choices[p.rng.Intn(len(choices))]
		p.mu.Unlock()

		if (beh == "peek_right" || beh == "peek_left") && roll < 5 {
			p.setBehavior(beh, beh == "peek_left", p.randomPeekMood())
			continue
		}
		p.triggerBehavior(pick, false)
	}
}

func (p *PetController) isStillIdle(gen uint64) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.behaviorGen == gen && p.currentState == "idle" && p.visible && !p.dragging
}

func (p *PetController) walkHorizontallyTo(gen uint64, targetX, targetY int) bool {
	p.mu.RLock()
	win := p.win
	p.mu.RUnlock()
	if win == nil {
		return false
	}
	hwnd := uintptr(win.NativeWindow())
	rc, ok := getWindowRect(hwnd)
	if !ok {
		return false
	}
	startX, startY := int(rc.Left), int(rc.Top)
	dx := targetX - startX
	dy := targetY - startY
	if absInt(dx) < 10 && absInt(dy) < 10 {
		return true
	}
	movingRight := dx > 0
	p.setBehavior("stroll", movingRight, "")

	// Match horizontal ground speed 1:1 to green_walk_side.mp4 stride speed (at 1.45x playback):
	// 1 full 2-step cycle (~0.70 * physW) takes 4.0s / 1.45 ≈ 2.76s -> ~0.254 * physW px/s.
	physW := int(rc.Right - rc.Left)
	if physW < 140 {
		physW = 240
	}
	speedPxPerSec := float64(physW) * 0.255
	dist := math.Hypot(float64(dx), float64(dy))
	duration := time.Duration(dist/speedPxPerSec*float64(time.Second))
	if duration < 900*time.Millisecond {
		duration = 900 * time.Millisecond
	}
	start := time.Now()
	lastX, lastY := int32(startX), int32(startY)
	for {
		if !p.isStillIdle(gen) {
			return false
		}
		t := float64(time.Since(start)) / float64(duration)
		if t >= 1.0 {
			if lastX != int32(targetX) || lastY != int32(targetY) {
				moveWindowPhysical(hwnd, int32(targetX), int32(targetY))
			}
			return true
		}
		// Smooth ease-in/out on first & last 12% of walk so start/stop feels grounded, linear stride in middle.
		var u float64
		if t < 0.12 {
			k := t / 0.12
			u = 0.06 * k * k
		} else if t > 0.88 {
			k := (1.0 - t) / 0.12
			u = 1.0 - 0.06*k*k
		} else {
			u = 0.06 + (t-0.12)*(0.88/0.76)
		}
		nx := int32(math.Round(float64(startX) + float64(dx)*u))
		ny := int32(math.Round(float64(startY) + float64(dy)*u))
		if nx != lastX || ny != lastY {
			moveWindowPhysical(hwnd, nx, ny)
			lastX, lastY = nx, ny
		}
		time.Sleep(16 * time.Millisecond)
	}
}

func (p *PetController) hasGreenVideo(name string) bool {
	path := filepath.Join(p.pluginRoot, "assets", "video", name+".mp4")
	_, err := os.Stat(path)
	return err == nil
}

func (p *PetController) startSSEBridge() {
	for {
		baseURL := p.resolveCompanionURL()
		req, err := http.NewRequest(http.MethodGet, baseURL+"/events", nil)
		if err != nil {
			time.Sleep(2 * time.Second)
			continue
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			time.Sleep(1500 * time.Millisecond)
			continue
		}

		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var ev sseStateEvent
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) != nil {
				continue
			}
			p.mu.Lock()
			p.currentState = ev.State
			p.lastStateEv = ev
			beh := p.behavior
			p.mu.Unlock()
			if ev.State != "idle" && beh != "home" {
				p.returnHome(false)
			}
			p.pushUI("state", ev)
		}
		_ = resp.Body.Close()
		time.Sleep(1200 * time.Millisecond)
	}
}

func (p *PetController) sendManualState(state string) {
	baseURL := p.resolveCompanionURL()
	body, _ := json.Marshal(map[string]any{"state": state, "reason": "menu_test", "detail": "手动预览"})
	resp, err := http.Post(baseURL+"/state", "application/json", bytes.NewReader(body))
	if err == nil && resp != nil {
		_ = resp.Body.Close()
	}
}

func (p *PetController) handleDrag(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	p.mu.Lock()
	prevBeh := p.behavior
	isDocked := prevBeh == "peek_right" || prevBeh == "peek_left" || prevBeh == "peek_bottom" || prevBeh == "peek_window_top"
	if !isDocked {
		p.behaviorGen++
		p.behavior = "home"
		p.manualDock = false
		p.perchTargetHwnd = 0
	}
	p.dragging = true
	p.lastUserDrag = time.Now()
	targetWin := p.perchTargetHwnd
	win := p.win
	p.mu.Unlock()

	p.pushUI("warp", map[string]any{"phase": "reset", "ms": 100})
	if !isDocked && prevBeh != "home" {
		p.setRenderScale(1.0)
		p.pushUI("behavior", map[string]any{"behavior": "home", "flipX": false, "mood": "curious"})
	}
	if win != nil {
		hwnd := uintptr(win.NativeWindow())
		rc, okRect := getWindowRect(hwnd)
		sx, sy, okCur := getCursorPos()
		if okRect && okCur {
			offX := sx - rc.Left
			offY := sy - rc.Top
			startLeft, startTop := rc.Left, rc.Top
			physW := int(rc.Right - rc.Left)
			physH := int(rc.Bottom - rc.Top)
			go func() {
				docked := isDocked
				beh := prevBeh
				defer func() {
					p.mu.Lock()
					p.dragging = false
					p.lastUserDrag = time.Now()
					p.mu.Unlock()
					if !docked {
						p.rememberCurrentAsHome()
					}
				}()
				for isLeftMouseDown() {
					cx, cy, ok := getCursorPos()
					if !ok {
						time.Sleep(8 * time.Millisecond)
						continue
					}
					rawX := int(cx - offX)
					rawY := int(cy - offY)

					if docked {
						wa := getWorkArea()
						switch beh {
						case "peek_right", "peek_left":
							// Slide vertically along screen edge; pull decisively inward (>42% width) to detach.
							if absInt(rawX-int(startLeft)) > int(float64(physW)*0.42) {
								docked = false
								p.mu.Lock()
								p.behaviorGen++
								p.behavior = "home"
								p.manualDock = false
								p.mu.Unlock()
								p.setRenderScale(1.0)
								p.pushUI("behavior", map[string]any{"behavior": "home", "flipX": false, "mood": "curious"})
								moveWindowPhysical(hwnd, int32(rawX), int32(rawY))
							} else {
								ny := clampInt(rawY, int(wa.Top), int(wa.Bottom)-physH)
								moveWindowPhysical(hwnd, startLeft, int32(ny))
							}

						case "peek_bottom":
							// Slide horizontally along taskbar; pull decisively upward (>28% height) to detach.
							if int(startTop)-rawY > int(float64(physH)*0.28) {
								docked = false
								p.mu.Lock()
								p.behaviorGen++
								p.behavior = "home"
								p.manualDock = false
								p.mu.Unlock()
								p.setRenderScale(1.0)
								p.pushUI("behavior", map[string]any{"behavior": "home", "flipX": false, "mood": "curious"})
								moveWindowPhysical(hwnd, int32(rawX), int32(rawY))
							} else {
								nx := clampInt(rawX, int(wa.Left), int(wa.Right)-physW)
								moveWindowPhysical(hwnd, int32(nx), startTop)
							}

						case "peek_window_top":
							// Slide horizontally along target window top bar (updating perchRelX); pull downward to detach.
							if rawY-int(startTop) > int(float64(physH)*0.28) {
								docked = false
								p.mu.Lock()
								p.behaviorGen++
								p.behavior = "home"
								p.manualDock = false
								p.perchTargetHwnd = 0
								p.mu.Unlock()
								p.setRenderScale(1.0)
								p.pushUI("behavior", map[string]any{"behavior": "home", "flipX": false, "mood": "curious"})
								moveWindowPhysical(hwnd, int32(rawX), int32(rawY))
							} else if fgRC, okFG := getVisibleWindowRect(targetWin); okFG {
								visLeft := int(fgRC.Left)
								if visLeft < int(wa.Left) {
									visLeft = int(wa.Left)
								}
								visRight := int(fgRC.Right)
								if visRight > int(wa.Right) {
									visRight = int(wa.Right)
								}
								span := math.Max(1.0, float64(visRight-visLeft))
								rel := float64(rawX+physW/2-visLeft) / span
								if rel < 0.08 {
									rel = 0.08
								}
								if rel > 0.92 {
									rel = 0.92
								}
								p.mu.Lock()
								p.perchRelX = rel
								p.mu.Unlock()
								tx, ty, scale := computeWindowTopPlacement(fgRC, wa, physW, physH, rel)
								p.setRenderScale(scale)
								moveWindowPhysical(hwnd, int32(tx), int32(ty))
							} else {
								nx := clampInt(rawX, int(wa.Left), int(wa.Right)-physW)
								moveWindowPhysical(hwnd, int32(nx), startTop)
							}
						}
					} else {
						moveWindowPhysical(hwnd, int32(rawX), int32(rawY))
					}
					time.Sleep(8 * time.Millisecond)
				}
			}()
		} else {
			p.mu.Lock()
			p.dragging = false
			p.mu.Unlock()
		}
	} else {
		p.mu.Lock()
		p.dragging = false
		p.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *PetController) handleAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Action        string `json:"action"`
		Value         string `json:"value"`
		IdleFrequency string `json:"idleFrequency"`
		SelfName      string `json:"selfName"`
		UserName      string `json:"userName"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&req) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch req.Action {
	case "toggle_audio":
		p.mu.Lock()
		p.audioEnabled = !p.audioEnabled
		p.savePrefsLocked()
		p.syncTrayCheckboxesLocked()
		snap := p.prefsSnapshotLocked()
		p.mu.Unlock()
		p.pushUI("prefs", snap)
	case "toggle_stroll":
		p.mu.Lock()
		p.strollEnabled = !p.strollEnabled
		p.savePrefsLocked()
		p.syncTrayCheckboxesLocked()
		en := p.strollEnabled
		snap := p.prefsSnapshotLocked()
		p.mu.Unlock()
		if !en {
			p.returnHome(false)
		}
		p.pushUI("prefs", snap)
	case "toggle_pin":
		p.mu.Lock()
		p.pinned = !p.pinned
		p.savePrefsLocked()
		p.syncTrayCheckboxesLocked()
		pinned := p.pinned
		win := p.win
		snap := p.prefsSnapshotLocked()
		p.mu.Unlock()
		if win != nil {
			win.SetAlwaysOnTop(pinned)
		}
		p.pushUI("prefs", snap)
	case "size":
		switch req.Value {
		case "s":
			p.setSizePreset(190, 340)
		case "l":
			p.setSizePreset(300, 535)
		default:
			p.setSizePreset(240, 430)
		}
	case "touch_interact":
		p.postponeAutoInteraction(60 * time.Second)
	case "save_settings":
		p.mu.Lock()
		if isValidIdleFrequency(req.IdleFrequency) {
			p.idleFrequency = req.IdleFrequency
		}
		if s := strings.TrimSpace(req.SelfName); s != "" {
			if len([]rune(s)) > 16 {
				s = string([]rune(s)[:16])
			}
			p.selfName = s
		}
		if u := strings.TrimSpace(req.UserName); u != "" {
			if len([]rune(u)) > 16 {
				u = string([]rune(u)[:16])
			}
			p.userName = u
		}
		p.scheduleNextAutoLocked(p.behavior == "home")
		p.savePrefsLocked()
		snap := p.prefsSnapshotLocked()
		p.mu.Unlock()
		p.pushUI("prefs", snap)
	case "behavior":
		p.mu.Lock()
		prevSt := p.currentState
		p.currentState = "idle"
		p.mu.Unlock()
		if prevSt != "idle" {
			p.pushUI("state", sseStateEvent{Seq: 0, State: "idle", Reason: "manual_behavior"})
		}
		go p.triggerBehavior(req.Value, true)
	case "reset_corner":
		p.returnHome(true)
	case "test_state":
		p.sendManualState(req.Value)
	case "hide":
		p.mu.Lock()
		p.visible = false
		win := p.win
		p.mu.Unlock()
		if win != nil {
			win.Hide()
		}
	case "quit":
		p.mu.RLock()
		atHome := p.behavior == "home"
		p.mu.RUnlock()
		if atHome {
			p.rememberCurrentAsHome()
		}
		if p.app != nil {
			go p.app.Quit()
		}
	}

	p.mu.RLock()
	resp := p.prefsSnapshotLocked()
	p.mu.RUnlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (p *PetController) handleHitMask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Mask string `json:"mask"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req) == nil && req.Mask != "" {
		if decoded, err := base64.StdEncoding.DecodeString(req.Mask); err == nil && len(decoded) == hitMaskW*hitMaskH {
			p.mu.Lock()
			p.hitMask = decoded
			p.mu.Unlock()
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *PetController) assetHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(petUIHTML)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/api/bootstrap", func(w http.ResponseWriter, _ *http.Request) {
		companionURL := p.resolveCompanionURL()
		videos := p.scanGreenAssets("video", ".mp4")
		anchors := p.scanGreenAssets("anchors", ".jpg")
		audio := p.scanGreenAssets("audio", ".wav")
		p.mu.RLock()
		cfg := map[string]any{
			"companionUrl":  companionURL,
			"petApiUrl":     p.petAPIURL,
			"audioEnabled":  p.audioEnabled,
			"strollEnabled": p.strollEnabled,
			"ghostMode":     p.ghostMode,
			"pinned":        p.pinned,
			"idleFrequency": p.idleFrequency,
			"selfName":      p.selfName,
			"userName":      p.userName,
			"state":         p.currentState,
			"lastEvent":     p.lastStateEv,
			"behavior":      p.behavior,
			"mood":          p.peekMood,
			"videos":        videos,
			"anchors":       anchors,
			"audio":         audio,
		}
		p.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cfg)
	})
	mux.HandleFunc("/api/drag", p.handleDrag)
	mux.HandleFunc("/api/action", p.handleAction)
	mux.HandleFunc("/api/hitmask", p.handleHitMask)
	mux.HandleFunc("/local/", func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, "/local/")
		cleaned := filepath.Clean(filepath.FromSlash(rel))
		if cleaned == "." || strings.HasPrefix(cleaned, "..") || filepath.IsAbs(cleaned) {
			http.NotFound(w, r)
			return
		}
		root := filepath.Join(p.pluginRoot, "assets")
		target := filepath.Join(root, cleaned)
		absRoot, err1 := filepath.Abs(root)
		absTarget, err2 := filepath.Abs(target)
		if err1 != nil || err2 != nil || !strings.HasPrefix(strings.ToLower(absTarget), strings.ToLower(absRoot+string(os.PathSeparator))) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, absTarget)
	})
	return mux
}

func (p *PetController) scanGreenAssets(sub, ext string) map[string]string {
	out := make(map[string]string)
	entries, err := os.ReadDir(filepath.Join(p.pluginRoot, "assets", sub))
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(strings.ToLower(name), ext) {
			key := strings.TrimSuffix(name, filepath.Ext(name))
			out[key] = "/local/" + sub + "/" + name
		}
	}
	return out
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func main() {
	var (
		pluginRoot   string
		dataDir      string
		companionURL string
	)
	flag.StringVar(&pluginRoot, "plugin_root", os.Getenv("PLUGIN_ROOT"), "iris-companion plugin root")
	flag.StringVar(&dataDir, "data_dir", os.Getenv("PLUGIN_DATA"), "iris-companion persistent data dir")
	flag.StringVar(&companionURL, "companion_url", "http://127.0.0.1:47921", "companion loopback base URL")
	flag.Parse()

	if pluginRoot == "" {
		if exe, err := os.Executable(); err == nil {
			pluginRoot = filepath.Dir(filepath.Dir(exe))
		}
	}
	if dataDir == "" {
		home, _ := os.UserHomeDir()
		dataDir = filepath.Join(home, ".gemini", "antigravity", "plugin_data", "iris-companion")
	}

	defer enableHighResTimer()()

	ctrl := newPetController(pluginRoot, dataDir, companionURL)
	if err := ctrl.startLocalEventServer(); err != nil {
		fmt.Fprintf(os.Stderr, "iris-pet event server failed: %v\n", err)
		os.Exit(1)
	}

	app := application.New(application.Options{
		Name:        "Iris Desktop Pet",
		Description: "Transparent frameless 3D cel-shaded desktop mascot for Iris",
		Assets: application.AssetOptions{
			Handler: ctrl.assetHandler(),
		},
	})
	ctrl.app = app

	hx, hy := ctrl.homePosition()
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:                       "iris-pet",
		Title:                      "Iris",
		Width:                      ctrl.width,
		Height:                     ctrl.height,
		InitialPosition:            application.WindowXY,
		X:                          hx,
		Y:                          hy,
		Frameless:                  true,
		AlwaysOnTop:                ctrl.pinned,
		DisableResize:              true,
		DefaultContextMenuDisabled: true,
		BackgroundType:             application.BackgroundTypeTransparent,
		BackgroundColour:           application.NewRGBA(0, 0, 0, 0),
		URL:                        "/",
		Windows: application.WindowsWindow{
			HiddenOnTaskbar:                   true,
			DisableFramelessWindowDecorations: true,
			DisableIcon:                       true,
			DisableMenu:                       true,
		},
	})
	ctrl.win = win

	tray := app.SystemTray.New()
	tray.SetIcon(trayIconPNG)
	tray.SetTooltip("Iris 桌宠")

	menu := app.NewMenu()
	menu.Add("显示 / 隐藏 Iris").OnClick(func(_ *application.Context) {
		ctrl.mu.Lock()
		ctrl.visible = !ctrl.visible
		vis := ctrl.visible
		ctrl.mu.Unlock()
		if vis {
			win.Show()
		} else {
			win.Hide()
		}
	})
	menu.Add("回到记忆工位").OnClick(func(_ *application.Context) {
		ctrl.returnHome(false)
	})
	menu.Add("恢复默认右下角").OnClick(func(_ *application.Context) {
		ctrl.returnHome(true)
	})
	menu.AddSeparator()

	audioItem := menu.AddCheckbox("语音提醒（含德语嘀咕）", ctrl.audioEnabled)
	ctrl.audioMenuItem = audioItem
	audioItem.OnClick(func(_ *application.Context) {
		ctrl.mu.Lock()
		ctrl.audioEnabled = audioItem.Checked()
		ctrl.savePrefsLocked()
		snap := ctrl.prefsSnapshotLocked()
		ctrl.mu.Unlock()
		ctrl.pushUI("prefs", snap)
	})

	strollItem := menu.AddCheckbox("自主遛弯 & 趴边偷看", ctrl.strollEnabled)
	ctrl.strollItem = strollItem
	strollItem.OnClick(func(_ *application.Context) {
		ctrl.mu.Lock()
		ctrl.strollEnabled = strollItem.Checked()
		ctrl.savePrefsLocked()
		en := ctrl.strollEnabled
		snap := ctrl.prefsSnapshotLocked()
		ctrl.mu.Unlock()
		if !en {
			ctrl.returnHome(false)
		}
		ctrl.pushUI("prefs", snap)
	})

	ghostItem := menu.AddCheckbox("完全鼠标穿透", ctrl.ghostMode)
	ghostItem.OnClick(func(_ *application.Context) {
		ctrl.mu.Lock()
		ctrl.ghostMode = ghostItem.Checked()
		ctrl.mu.Unlock()
	})

	pinItem := menu.AddCheckbox("始终置顶", ctrl.pinned)
	ctrl.pinItem = pinItem
	pinItem.OnClick(func(_ *application.Context) {
		ctrl.mu.Lock()
		ctrl.pinned = pinItem.Checked()
		ctrl.savePrefsLocked()
		pinned := ctrl.pinned
		snap := ctrl.prefsSnapshotLocked()
		ctrl.mu.Unlock()
		win.SetAlwaysOnTop(pinned)
		ctrl.pushUI("prefs", snap)
	})

	menu.AddSeparator()
	playSub := menu.AddSubmenu("互动玩法")
	playSub.Add("沿桌面逛一逛").OnClick(func(_ *application.Context) { go ctrl.triggerBehavior("stroll", true) })
	playSub.Add("趴在活动窗口顶上").OnClick(func(_ *application.Context) { go ctrl.triggerBehavior("peek_window_top", true) })
	playSub.Add("趴在任务栏底边").OnClick(func(_ *application.Context) { go ctrl.triggerBehavior("peek_bottom", true) })
	playSub.Add("去屏幕右边偷看").OnClick(func(_ *application.Context) { go ctrl.triggerBehavior("peek_right", true) })
	playSub.Add("去屏幕左边偷看").OnClick(func(_ *application.Context) { go ctrl.triggerBehavior("peek_left", true) })

	sizeSub := menu.AddSubmenu("体型大小")
	sizeSub.Add("小巧 (190×340)").OnClick(func(_ *application.Context) { ctrl.setSizePreset(190, 340) })
	sizeSub.Add("标准 (240×430)").OnClick(func(_ *application.Context) { ctrl.setSizePreset(240, 430) })
	sizeSub.Add("较大 (300×535)").OnClick(func(_ *application.Context) { ctrl.setSizePreset(300, 535) })

	testSub := menu.AddSubmenu("状态动作预览")
	for _, item := range []struct{ label, st string }{
		{"待机 (Idle)", "idle"},
		{"巴洛克宫廷椅施法 (Working)", "working"},
		{"疑问气泡 (Asking)", "asking"},
		{"收椅微笑 (Done)", "done"},
		{"低头扶额 (Error)", "error"},
	} {
		st := item.st
		testSub.Add(item.label).OnClick(func(_ *application.Context) {
			ctrl.sendManualState(st)
		})
	}

	menu.AddSeparator()
	menu.Add("退出桌宠").OnClick(func(_ *application.Context) {
		ctrl.mu.RLock()
		atHome := ctrl.behavior == "home"
		ctrl.mu.RUnlock()
		if atHome {
			ctrl.rememberCurrentAsHome()
		}
		app.Quit()
	})

	tray.SetMenu(menu)
	tray.OnClick(func() {
		ctrl.mu.Lock()
		ctrl.visible = !ctrl.visible
		vis := ctrl.visible
		ctrl.mu.Unlock()
		if vis {
			win.Show()
		} else {
			win.Hide()
		}
	})

	go ctrl.restoreInitialPosition()
	go ctrl.startHitTestLoop()
	go ctrl.startSSEBridge()
	go ctrl.startBehaviorLoop()

	if err := app.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "iris-pet error: %v\n", err)
		os.Exit(1)
	}
}
