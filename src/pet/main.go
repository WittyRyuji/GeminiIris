//go:build windows

package main

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

//go:embed tray_icon.png
var trayIconPNG []byte

type petServerInfo struct {
	Addr  string `json:"addr"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

type sseStateEvent struct {
	Seq            uint64          `json:"seq"`
	State          string          `json:"state"`
	Reason         string          `json:"reason,omitempty"`
	ToolName       string          `json:"toolName,omitempty"`
	Detail         string          `json:"detail,omitempty"`
	Question       string          `json:"question,omitempty"`
	Options        []string        `json:"options,omitempty"`
	ConversationID string          `json:"conversationId,omitempty"`
	ActiveCount    int             `json:"activeCount"`
	Unread         []SessionNotice `json:"unread,omitempty"`
	Timestamp      int64           `json:"timestamp"`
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
	AudioVolume   *int   `json:"audioVolume,omitempty"` // 0..100; nil falls back to AudioEnabled (85 or 0)
	StrollEnabled bool   `json:"strollEnabled"`
	Pinned        bool   `json:"pinned"`
	IdleFrequency string `json:"idleFrequency,omitempty"` // "quiet" | "relaxed" | "normal" | "lively"
	SelfName      string `json:"selfName,omitempty"`
	UserName      string `json:"userName,omitempty"`
}

type touchLine struct {
	Body string
	Sub  string
}

var zoneReactionClip = map[string]string{
	"ears_flower": "green_touch_ears",
	"headpat":     "green_touch_headpat",
	"chest":       "green_touch_chest",
	"hands":       "green_touch_hands",
	"tail":        "green_touch_tail",
	"legs":        "green_touch_legs",
}

var touchLines = map[string][]touchLine{
	"ears_flower": {
		{"耳朵和发饰别突然碰，很让%Self%分心。", "…nicht einfach an die Ohren fassen."},
		{"这朵白鸢尾花弄歪了可不好看，%User%把手收回去。", "…pass auf die Iris auf."},
		{"……行了，就这一次，%User%别得寸进尺。", "…nur dieses eine Mal."},
	},
	"headpat": {
		{"……别把%Self%当小孩子摸头啊，%User%。", "…ich bin kein Kind."},
		{"手法倒是挺轻的……咳，头发别给%Self%揉乱了。", "…eigentlich gar nicht so schlecht."},
		{"方案还没定稿就来摸头，想敷衍%Self%吗，%User%？", "…du Schlawiner."},
	},
	"chest": {
		{"……%User%，你的光标放哪儿呢？给我移开。", "…was fällt dir ein?!"},
		{"再点一下，今晚的代码评审%Self%可不会手软。", "…unverschämt."},
		{"收敛一点，%User%！别把场面搞得这么难看。", "…reiß dich zusammen!"},
	},
	"hands": {
		{"有需要讨论的设计%User%直接开口就行，不用拉袖子。", "…brauchst du meine Hilfe?"},
		{"写久了记得活动一下手腕，%Self%可不想看你累垮。", "…mach kurz eine Pause."},
	},
	"tail": {
		{"尾巴是禁区，%User%把手拿开。", "…Finger weg vom Schwanz."},
		{"再碰%Self%的尾巴，接下来半小时你自己查日志。", "…hmph, gemein."},
	},
	"legs": {
		{"视线抬高一点，%User%，代码在屏幕上不在%Self%腿环上。", "…guck auf den Bildschirm."},
		{"别往奇怪的地方点，你的测试都跑绿了吗，%User%？", "…konzentrier dich."},
	},
	"peek_top": {
		{"趴在窗顶视野刚好，能盯着%User%有没有偷偷留坑。", "…ich sehe alles."},
		{"别戳%Self%啦，差点从窗沿滑下去。", "…vorsichtig."},
		{"有活要交给%Self%直接说就好，%User%。", "…sag einfach Bescheid."},
	},
	"peek_side": {
		{"%Self%不是在偷看，只是例行巡检进度。", "…nur eine Routinekontrolle."},
		{"再戳%Self%就缩回屏幕外面不管你了哦，%User%。", "…ich verstecke mich gleich."},
		{"%User%，你这一段还要写多久？%Self%都快等困了。", "…wie lange dauert das noch?"},
	},
	"peek_bottom": {
		{"搁在任务栏上待命挺省力的，%User%继续忙。", "…ganz gemütlich hier."},
		{"%Self%是在待命，不是在摸鱼。", "…ich bin im Bereitschaftsmodus."},
	},
	"overpoked": {
		{"%User%……别老是戳%Self%玩啦！正经点，脸都被你弄烫了……%Self%先躲到边上冷静一下！", "…hör endlich auf, mir ist schon ganz heiß…"},
	},
}

// workingThoughtLines are occasional quiet micro-bubbles popped during long Working tasks.
var workingThoughtLines = []touchLine{
	{"……", ""},
	{"hmm……", ""},
	{"好麻烦……算了，还是老老实实拆开看。", "…so umständlich."},
	{"这一段逻辑有点绕，容%Self%再理一遍。", "…Moment, kurz nachdenken."},
	{"先顺着调用链往下摸，应该快到根因了。", "…gleich hab ich's."},
	{"嗯……这里藏了个不起眼的边界条件。", "…aha, da versteckt sich was."},
	{"星盘转得挺顺，再给%Self%一点时间。", "…läuft ganz gut."},
	{"进度推进中，%User%可以先喝口水。", "…mach kurz Pause."},
}

// PetController coordinates the pure-Go native Win32 layered window, Media Foundation video engine,
// real-time chroma-key & starlight orb renderer, dark glassmorphic GDI+ UI, L2D touch reactions,
// autonomous strolling/peeking/window-top perching, audio cues, and Antigravity SSE bridge.
// PetController 统一驱动纯 Go 原生透明窗体、Media Foundation 解码、实时抠像、深紫玻璃气泡菜单与全套桌宠状态机。
type PetController struct {
	mu           sync.RWMutex
	win          *NativePetWindow
	video        *VideoEngine
	audio        *AudioPlayer
	dataDir      string
	pluginRoot   string
	companionURL string
	videos       map[string]string
	anchors      map[string]string

	hasHome       bool
	homeX         int
	homeY         int
	width         int // logical width (scaled by dpiScale for physical DIB)
	height        int // logical height
	dpiScale      float64
	pinned        bool
	ghostMode     bool
	strollEnabled  bool
	audioEnabled   bool
	audioVolume    int // 0..100
	lastNonZeroVol int // remembered volume for 1-click mute/unmute
	visible        bool
	idleFrequency string
	selfName      string
	userName      string

	serverState      string // true Antigravity agent state from SSE ("idle"|"working"|"asking"|"error"|"done")
	currentState     string // active display state (temporarily "idle" during manual stroll/peek)
	currentPose      string
	lastStateSeq     uint64
	lastStateEv      sseStateEvent
	behavior         string // "home" | "roam_idle" | "stroll" | "stroll_stop" | "peek_right" | "peek_left" | "peek_bottom" | "peek_window_top"
	peekMood         string // "curious" | "impatient" | "bored"
	flipX            bool
	manualDock       bool
	perchTargetHwnd  uintptr
	perchRelX        float64
	curScale         float64
	targetScale      float64
	lastInsets       safeInsets
	behaviorGen      uint64
	lastUserDrag     time.Time
	lastUserInteract time.Time
	nextAutoAt       time.Time
	rng              *rand.Rand

	// Starlight magic orb & L2D bounce animation state.
	warpVal       float64
	warpFrom      float64
	warpTo        float64
	warpStart     time.Time
	warpDur       time.Duration
	warpAnimating bool
	bounceStart   time.Time
	bounceActive  bool
	startTime     time.Time

	// Speech bubble, custom right-click menu, multi-session inbox, and interactive hit rectangles.
	bubble            BubbleState
	menu              ContextMenuState
	unreadSessions    []SessionNotice
	inboxOpen         bool
	workingStartedAt  time.Time
	nextWorkBubbleAt  time.Time
	lastWorkBubbleIdx int
	hoverID           string
	hitRects          []uiHitRect
	uiDirty           bool

	// L2D touch interaction state.
	touchIdx          map[string]int
	inTouchReaction   bool
	pokeTimestamps    []time.Time
	reactionExitTimer *time.Timer

	// Native mouse drag / click state (owned on Win32 UI thread + protected by mu for dragging flag).
	dragging          bool
	ptrDown           bool
	ptrHandledUI      bool
	ptrDragActive     bool
	draggingVolSlider bool
	volSliderRect     uiHitRect
	ptrDownClientX    int
	ptrDownClientY   int
	ptrDownAt        time.Time
	dragOffX         int32
	dragOffY         int32
	dragStartLeft    int32
	dragStartTop     int32
	dragDocked       bool
	dragBeh          string
	dragPerchTarget  uintptr

	stopCh chan struct{}
}

func newPetController(pluginRoot, dataDir, companionURL string, dpiScale float64) *PetController {
	if dpiScale < 0.85 {
		dpiScale = 1.0
	}
	p := &PetController{
		dataDir:       dataDir,
		pluginRoot:    pluginRoot,
		companionURL:  strings.TrimRight(companionURL, "/"),
		video:         newVideoEngine(),
		audio:         newAudioPlayer(pluginRoot),
		width:         240,
		height:        430,
		dpiScale:      dpiScale,
		pinned:         true,
		strollEnabled:  true,
		audioEnabled:   true,
		audioVolume:    85,
		lastNonZeroVol: 85,
		visible:        true,
		serverState:   "idle",
		currentState:  "idle",
		currentPose:   "idle",
		lastStateEv:   sseStateEvent{Seq: 0, State: "idle", Detail: "待机中"},
		behavior:      "home",
		peekMood:      "curious",
		perchRelX:     0.62,
		curScale:      1.0,
		targetScale:   1.0,
		idleFrequency: "relaxed",
		selfName:      "我",
		userName:      "Ryuji",
		rng:           rand.New(rand.NewSource(time.Now().UnixNano())),
		touchIdx:          make(map[string]int),
		lastWorkBubbleIdx: -1,
		startTime:         time.Now(),
		uiDirty:       true,
		stopCh:        make(chan struct{}),
	}
	p.videos = p.scanAssets("video", ".mp4")
	p.anchors = p.scanAssets("anchors", ".jpg")
	p.loadPrefs()
	p.scheduleNextAutoLocked(true)
	return p
}

func (p *PetController) scanAssets(sub, ext string) map[string]string {
	out := make(map[string]string)
	dir := filepath.Join(p.pluginRoot, "assets", sub)
	entries, err := os.ReadDir(dir)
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
			out[key] = filepath.Join(dir, name)
		}
	}
	return out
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
	if pr.AudioVolume != nil {
		v := clampInt(*pr.AudioVolume, 0, 100)
		p.audioVolume = v
		p.audioEnabled = v > 0
		if v > 0 {
			p.lastNonZeroVol = v
		}
	} else {
		p.audioEnabled = pr.AudioEnabled
		if pr.AudioEnabled {
			p.audioVolume = 85
			p.lastNonZeroVol = 85
		} else {
			p.audioVolume = 0
		}
	}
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

func (p *PetController) savePrefsLocked() {
	if p.dataDir == "" {
		return
	}
	_ = os.MkdirAll(p.dataDir, 0o700)
	vol := p.audioVolume
	pr := petPrefs{
		HasHome:       p.hasHome,
		HomeX:         p.homeX,
		HomeY:         p.homeY,
		Width:         p.width,
		Height:        p.height,
		AudioEnabled:  vol > 0,
		AudioVolume:   &vol,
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

func isValidIdleFrequency(f string) bool {
	switch f {
	case "quiet", "relaxed", "normal", "lively":
		return true
	}
	return false
}

func (p *PetController) idleIntervalRangeLocked(atHome bool) (int, int) {
	switch p.idleFrequency {
	case "quiet":
		if atHome {
			return 480, 900
		}
		return 300, 600
	case "normal":
		if atHome {
			return 120, 240
		}
		return 90, 180
	case "lively":
		if atHome {
			return 60, 120
		}
		return 45, 90
	default:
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

func (p *PetController) physicalWindowSize() (int, int) {
	p.mu.RLock()
	lw, lh, sc := p.width, p.height, p.dpiScale
	p.mu.RUnlock()
	pw := int(math.Round(float64(lw) * sc))
	ph := int(math.Round(float64(lh) * sc))
	if pw < 120 {
		pw = 120
	}
	if ph < 200 {
		ph = 200
	}
	return pw, ph
}

func (p *PetController) homePositionForSize(pw, ph int) (int, int) {
	p.mu.RLock()
	has := p.hasHome
	hx, hy := p.homeX, p.homeY
	p.mu.RUnlock()
	wa := getWorkArea()
	if has {
		hx = clampInt(hx, int(wa.Left)-pw/4, int(wa.Right)-pw*3/4)
		hy = clampInt(hy, int(wa.Top)-ph/6, int(wa.Bottom)-ph*2/3)
		return hx, hy
	}
	x := int(wa.Right) - pw - 18
	y := int(wa.Bottom) - ph
	if x < int(wa.Left) {
		x = int(wa.Left)
	}
	if y < int(wa.Top) {
		y = int(wa.Top)
	}
	return x, y
}

func (p *PetController) homePosition() (int, int) {
	pw, ph := p.physicalWindowSize()
	return p.homePositionForSize(pw, ph)
}

func (p *PetController) rememberCurrentAsHome() {
	if p.win == nil || p.win.HWND() == 0 {
		return
	}
	if rc, ok := getWindowRect(p.win.HWND()); ok {
		p.mu.Lock()
		p.hasHome = true
		p.homeX = int(rc.Left)
		p.homeY = int(rc.Top)
		p.savePrefsLocked()
		p.mu.Unlock()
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

func (p *PetController) formatDialogue(tpl string) string {
	if tpl == "" {
		return ""
	}
	p.mu.RLock()
	selfLabel := strings.TrimSpace(p.selfName)
	userLabel := strings.TrimSpace(p.userName)
	p.mu.RUnlock()
	if selfLabel == "" {
		selfLabel = "我"
	}
	if userLabel == "" {
		userLabel = "Ryuji"
	}
	s := strings.ReplaceAll(tpl, "%Self%", selfLabel)
	return strings.ReplaceAll(s, "%User%", userLabel)
}

func (p *PetController) setAudioVolume(vol int, persist bool) {
	vol = clampInt(vol, 0, 100)
	p.mu.Lock()
	p.audioVolume = vol
	p.audioEnabled = vol > 0
	if vol > 0 {
		p.lastNonZeroVol = vol
	}
	p.menu.AudioVolume = vol
	p.menu.AudioEnabled = vol > 0
	if persist {
		p.savePrefsLocked()
	}
	p.uiDirty = true
	p.mu.Unlock()
	if vol == 0 {
		p.audio.Stop()
	}
}

func (p *PetController) saveSettings(freq string, volume int, selfName, userName string) {
	p.mu.Lock()
	if isValidIdleFrequency(freq) {
		p.idleFrequency = freq
	}
	volume = clampInt(volume, 0, 100)
	p.audioVolume = volume
	p.audioEnabled = volume > 0
	if volume > 0 {
		p.lastNonZeroVol = volume
	}
	p.menu.AudioVolume = volume
	p.menu.AudioEnabled = volume > 0
	if s := strings.TrimSpace(selfName); s != "" {
		rs := []rune(s)
		if len(rs) > 16 {
			s = string(rs[:16])
		}
		p.selfName = s
	}
	if u := strings.TrimSpace(userName); u != "" {
		ru := []rune(u)
		if len(ru) > 16 {
			u = string(ru[:16])
		}
		p.userName = u
	}
	p.scheduleNextAutoLocked(p.behavior == "home")
	p.savePrefsLocked()
	p.uiDirty = true
	p.mu.Unlock()
	if volume == 0 {
		p.audio.Stop()
	}
}

func (p *PetController) openSettingsUI() {
	if p.win == nil {
		return
	}
	p.mu.Lock()
	p.menu.Open = false
	p.hoverID = ""
	p.uiDirty = true
	freq, vol, selfN, userN, sc := p.idleFrequency, p.audioVolume, p.selfName, p.userName, p.dpiScale
	p.mu.Unlock()

	p.win.RunOnUI(func() {
		openSettingsDialog(p.win.HWND(), sc, freq, vol, selfN, userN, func(nf string, nv int, ns, nu string) {
			p.saveSettings(nf, nv, ns, nu)
		})
	})
}

func (p *PetController) toggleVisible() {
	p.mu.Lock()
	p.visible = !p.visible
	vis := p.visible
	p.menu.Open = false
	p.uiDirty = true
	p.mu.Unlock()
	p.video.SetPaused(!vis)
	if p.win != nil {
		p.win.SetVisible(vis)
	}
}

func (p *PetController) toggleGhostMode() {
	p.mu.Lock()
	p.ghostMode = !p.ghostMode
	g := p.ghostMode
	p.menu.Open = false
	p.uiDirty = true
	p.mu.Unlock()
	if p.win != nil {
		p.win.SetGhostMode(g)
	}
}

func (p *PetController) setSizePreset(lw, lh int) {
	p.mu.Lock()
	oldPW := int(math.Round(float64(p.width) * p.dpiScale))
	oldPH := int(math.Round(float64(p.height) * p.dpiScale))
	p.width, p.height = lw, lh
	newPW := int(math.Round(float64(lw) * p.dpiScale))
	newPH := int(math.Round(float64(lh) * p.dpiScale))
	if p.hasHome {
		p.homeX += (oldPW - newPW) / 2
		p.homeY += (oldPH - newPH)
	}
	p.savePrefsLocked()
	p.uiDirty = true
	p.mu.Unlock()

	if p.win != nil && p.win.HWND() != 0 {
		hx, hy := p.homePosition()
		p.win.RunOnUI(func() {
			procSetWindowPos.Call(p.win.HWND(), 0, uintptr(hx), uintptr(hy), uintptr(newPW), uintptr(newPH), swpNoZOrder|swpNoActivate)
		})
	}
}

func (p *PetController) executeAction(action, value string) {
	switch action {
	case "toggle_audio":
		p.mu.Lock()
		if p.audioVolume > 0 {
			p.lastNonZeroVol = p.audioVolume
			p.audioVolume = 0
		} else {
			if p.lastNonZeroVol <= 0 {
				p.lastNonZeroVol = 80
			}
			p.audioVolume = p.lastNonZeroVol
		}
		p.audioEnabled = p.audioVolume > 0
		p.menu.AudioVolume = p.audioVolume
		p.menu.AudioEnabled = p.audioEnabled
		en := p.audioEnabled
		p.savePrefsLocked()
		p.uiDirty = true
		p.mu.Unlock()
		if !en {
			p.audio.Stop()
		}
	case "toggle_stroll":
		p.mu.Lock()
		p.strollEnabled = !p.strollEnabled
		en := p.strollEnabled
		p.menu.StrollEnabled = en
		p.savePrefsLocked()
		p.uiDirty = true
		p.mu.Unlock()
		if !en {
			p.returnHome(false)
		}
	case "toggle_pin":
		p.mu.Lock()
		p.pinned = !p.pinned
		pin := p.pinned
		p.menu.Pinned = pin
		p.savePrefsLocked()
		p.uiDirty = true
		p.mu.Unlock()
		if p.win != nil {
			p.win.SetAlwaysOnTop(pin)
		}
	case "size":
		switch value {
		case "s":
			p.setSizePreset(190, 340)
		case "l":
			p.setSizePreset(300, 535)
		default:
			p.setSizePreset(240, 430)
		}
	case "behavior":
		p.mu.Lock()
		p.lastUserInteract = time.Now()
		prevSt := p.currentState
		if value == "home" {
			if p.serverState != "" && p.serverState != "done" {
				p.currentState = p.serverState
			} else {
				p.currentState = "idle"
			}
			p.mu.Unlock()
			go p.returnHome(false)
			return
		}
		// Temporarily enter idle display mode for manual stroll/peek WITHOUT clobbering p.serverState!
		p.currentState = "idle"
		p.mu.Unlock()
		if prevSt != "idle" {
			p.hideBubble()
		}
		go p.triggerBehavior(value, true)
	case "open_settings":
		p.openSettingsUI()
	case "hide":
		p.mu.Lock()
		p.visible = false
		p.menu.Open = false
		p.uiDirty = true
		p.mu.Unlock()
		p.video.SetPaused(true)
		if p.win != nil {
			p.win.SetVisible(false)
		}
	case "quit":
		p.mu.RLock()
		atHome := p.behavior == "home"
		p.mu.RUnlock()
		if atHome {
			p.rememberCurrentAsHome()
		}
		p.audio.Stop()
		p.video.Close()
		if p.win != nil {
			p.win.Quit()
		}
	}
}

// --- Starlight Warp, Scale, Bubble, and Animation Graph ---

func (p *PetController) startWarp(target float64, dur time.Duration) {
	if dur < 60*time.Millisecond {
		dur = 60 * time.Millisecond
	}
	p.mu.Lock()
	p.warpFrom = p.warpVal
	p.warpTo = target
	p.warpStart = time.Now()
	p.warpDur = dur
	p.warpAnimating = true
	p.uiDirty = true
	p.mu.Unlock()
}

func (p *PetController) setWarpImmediate(val float64) {
	p.mu.Lock()
	p.warpVal = val
	p.warpAnimating = false
	p.uiDirty = true
	p.mu.Unlock()
}

func (p *PetController) triggerTouchBounce() {
	p.mu.Lock()
	p.bounceStart = time.Now()
	p.bounceActive = true
	p.uiDirty = true
	p.mu.Unlock()
}

func (p *PetController) setRenderScale(scale float64) {
	if scale < 0.42 {
		scale = 0.42
	}
	if scale > 1.0 {
		scale = 1.0
	}
	p.mu.Lock()
	if math.Abs(p.targetScale-scale) >= 0.01 {
		p.targetScale = scale
		p.uiDirty = true
	}
	p.mu.Unlock()
}

func (p *PetController) hideBubble() {
	p.mu.Lock()
	if p.bubble.Visible {
		p.bubble = BubbleState{}
		p.uiDirty = true
	}
	p.mu.Unlock()
}

func (p *PetController) showChatBubble(bodyTpl, subText string, dur time.Duration) {
	body := p.formatDialogue(bodyTpl)
	p.mu.Lock()
	showDe := p.rng.Float64() < 0.10
	sub := ""
	if showDe {
		sub = subText
	}
	p.bubble = BubbleState{
		Visible: true,
		Mode:    "chat",
		Body:    body,
		Sub:     sub,
		Expires: time.Now().Add(dur).UnixMilli(),
	}
	p.uiDirty = true
	p.mu.Unlock()
}

func (p *PetController) showNoticeBubble(title, body string, dur time.Duration) {
	p.mu.Lock()
	p.bubble = BubbleState{
		Visible: true,
		Mode:    "notice",
		Title:   title,
		Body:    body,
		Expires: time.Now().Add(dur).UnixMilli(),
	}
	p.uiDirty = true
	p.mu.Unlock()
}

var doneTitleByClip = map[string]string{
	"zh_v2_done":   "做好啦~",
	"zh_v2_done_2": "嗯，这一步处理完了。",
	"zh_v2_done_3": "好啦，没出什么岔子。",
	"zh_v2_done_4": "都跑绿了，可以继续下一步。",
	"zh_v2_done_5": "整理完毕，比预想的还顺手。",
	"zh_v2_done_6": "好了，剩下的细节我也顺手收尾了。",
	"zh_v2_done_7": "嗯哼，全部搞定，辛苦你验收咯。",
}

var askingTitleByClip = map[string]string{
	"zh_v2_asking":   "选哪个好呢？",
	"zh_v2_asking_2": "嗯，选哪个好呢？",
	"zh_v2_asking_3": "这里有两个方向，你来拍板吧。",
	"zh_v2_asking_4": "稍微停一下，这件事得听你的意见。",
}

var errorTitleByClip = map[string]string{
	"zh_v2_error":   "这里报错咯",
	"zh_v2_error_2": "稍微有点棘手，刚刚那一步没通过。",
	"zh_v2_error_3": "糟了，这里冒出来个异常。",
	"zh_v2_error_4": "失策，刚才的改动触发了报错。",
}

var doneGermanByClip = map[string]string{
	"de_done":   "…lob mich doch ein bisschen.",
	"de_done_2": "…war doch gar nicht so schwer.",
	"de_done_3": "…verlass dich ruhig auf mich.",
}

func (p *PetController) pickTitle(clipKey string, byClip map[string]string, fallback []string) string {
	if t := byClip[clipKey]; t != "" {
		return t
	}
	if len(fallback) == 0 {
		return ""
	}
	p.mu.Lock()
	t := fallback[p.rng.Intn(len(fallback))]
	p.mu.Unlock()
	return t
}

func (p *PetController) showStateBubble(ev sseStateEvent, showGerman bool, zhKey, deKey string) {
	switch ev.State {
	case "done":
		title := p.pickTitle(zhKey, doneTitleByClip, []string{
			"做好啦~", "嗯，这一步处理完了。", "好啦，没出什么岔子。",
			"都跑绿了，可以继续下一步。", "整理完毕，比预想的还顺手。",
			"好了，剩下的细节我也顺手收尾了。", "嗯哼，全部搞定，辛苦你验收咯。",
		})
		body := ev.Detail
		if body == "" {
			body = "本轮任务已完成"
		}
		sub := ""
		if showGerman {
			sub = doneGermanByClip[deKey]
			if sub == "" {
				sub = "…lob mich doch ein bisschen."
			}
		}
		p.mu.Lock()
		p.bubble = BubbleState{
			Visible: true, Mode: "done", Title: title, Body: body, Sub: sub,
			Expires: time.Now().Add(5600 * time.Millisecond).UnixMilli(),
		}
		p.uiDirty = true
		p.mu.Unlock()
	case "error":
		title := p.pickTitle(zhKey, errorTitleByClip, []string{
			"这里报错咯", "稍微有点棘手，刚刚那一步没通过。",
			"糟了，这里冒出来个异常。", "失策，刚才的改动触发了报错。",
		})
		body := ev.Detail
		if body == "" {
			body = "检测到工具或执行异常"
		}
		sub := ""
		if showGerman {
			sub = "…oh nein, wie peinlich."
		}
		p.mu.Lock()
		p.bubble = BubbleState{
			Visible: true, Mode: "error", Title: title, Body: body, Sub: sub,
			Expires: time.Now().Add(9000 * time.Millisecond).UnixMilli(),
		}
		p.uiDirty = true
		p.mu.Unlock()
	case "asking":
		title := p.pickTitle(zhKey, askingTitleByClip, []string{
			"选哪个好呢？", "嗯，选哪个好呢？",
			"这里有两个方向，你来拍板吧。", "稍微停一下，这件事得听你的意见。",
		})
		body := ev.Question
		if body == "" {
			body = ev.Detail
		}
		if body == "" {
			body = "等你拍板中…"
		}
		sub := ""
		if showGerman {
			sub = "…welches magst du?"
		}
		opts := append([]string(nil), ev.Options...)
		p.mu.Lock()
		p.bubble = BubbleState{
			Visible: true, Mode: "asking", Title: title, Body: body, Sub: sub, Options: opts,
			Expires: 0,
		}
		p.uiDirty = true
		p.mu.Unlock()
	default:
		p.hideBubble()
	}
}

func (p *PetController) playVideoClip(clipKey string, loop bool, speed float64, flipX bool, onEnd func()) bool {
	path, ok := p.videos[clipKey]
	if !ok || path == "" {
		return false
	}
	isGreen := strings.HasPrefix(clipKey, "green_")
	return p.video.PlayClip(clipKey, path, loop, speed, flipX, isGreen, onEnd)
}

func isStandingFullBody(beh string) bool {
	return beh == "home" || beh == "roam_idle"
}

func (p *PetController) applyAnimGraph() {
	p.mu.Lock()
	st := p.currentState
	beh := p.behavior
	mood := p.peekMood
	flip := p.flipX
	pose := p.currentPose
	p.mu.Unlock()

	if st == "idle" && beh != "home" {
		p.mu.Lock()
		p.currentPose = "other"
		p.mu.Unlock()
		switch beh {
		case "stroll":
			p.video.SetMixDuration(260 * time.Millisecond)
			if p.playVideoClip("green_walk_side", true, 1.45, flip, nil) {
				return
			}
		case "roam_idle":
			p.mu.Lock()
			p.currentPose = "idle"
			p.flipX = false
			p.mu.Unlock()
			p.video.SetMixDuration(220 * time.Millisecond)
			if p.playVideoClip("green_idle_loop", true, 1.0, false, nil) {
				return
			}
		case "stroll_stop":
			p.video.SetMixDuration(220 * time.Millisecond)
			if p.playVideoClip("green_walk_to_idle", false, 1.65, false, func() {
				p.mu.Lock()
				p.behavior = "roam_idle"
				p.currentPose = "idle"
				p.flipX = false
				activeServer := p.serverState != "" && p.serverState != "done" && p.serverState != "idle"
				p.mu.Unlock()
				if activeServer {
					go p.returnHome(false)
				} else {
					p.playVideoClip("green_idle_loop", true, 1.0, false, nil)
				}
			}) {
				return
			}
			p.mu.Lock()
			p.behavior = "roam_idle"
			activeServer := p.serverState != "" && p.serverState != "done" && p.serverState != "idle"
			p.mu.Unlock()
			if activeServer {
				go p.returnHome(false)
				return
			}
		case "peek_right", "peek_left":
			p.video.SetMixDuration(180 * time.Millisecond)
			if mood == "" {
				mood = "curious"
			}
			isLeft := beh == "peek_left"
			if p.playVideoClip("green_peek_"+mood, true, 1.0, isLeft, nil) ||
				p.playVideoClip("green_peek_curious", true, 1.0, isLeft, nil) {
				return
			}
		case "peek_bottom":
			p.video.SetMixDuration(180 * time.Millisecond)
			if p.playVideoClip("green_peek_bottom", true, 1.0, false, nil) {
				return
			}
		case "peek_window_top":
			p.video.SetMixDuration(180 * time.Millisecond)
			if p.playVideoClip("green_peek_window_top", true, 1.0, false, nil) {
				return
			}
		}
	}

	p.mu.Lock()
	p.flipX = false
	p.mu.Unlock()
	p.video.SetMixDuration(260 * time.Millisecond)

	switch st {
	case "working":
		if p.video.IsClipPlaying("green_idle_to_working") {
			return
		}
		if pose == "idle" {
			if p.playVideoClip("green_idle_to_working", false, 1.45, false, func() {
				p.mu.Lock()
				p.currentPose = "working"
				curSt := p.currentState
				p.mu.Unlock()
				if curSt == "working" {
					p.playVideoClip("green_working_baroque_loop", true, 1.0, false, nil)
				} else {
					p.applyAnimGraph()
				}
			}) {
				p.mu.Lock()
				p.currentPose = "working"
				p.mu.Unlock()
				return
			}
		}
		p.mu.Lock()
		p.currentPose = "working"
		p.mu.Unlock()
		if p.playVideoClip("green_working_baroque_loop", true, 1.0, false, nil) {
			return
		}
	case "done":
		if p.playVideoClip("green_working_to_done_idle", false, 1.25, false, func() {
			p.mu.Lock()
			p.currentPose = "idle"
			if p.serverState == "done" {
				p.serverState = "idle"
			}
			p.currentState = p.serverState
			if p.currentState == "" {
				p.currentState = "idle"
			}
			stNow := p.currentState
			p.mu.Unlock()
			if stNow == "idle" {
				p.playVideoClip("green_idle_loop", true, 1.0, false, nil)
			} else {
				p.applyAnimGraph()
			}
		}) {
			p.mu.Lock()
			p.currentPose = "idle"
			p.mu.Unlock()
			return
		}
		p.mu.Lock()
		p.currentPose = "idle"
		if p.serverState == "done" {
			p.serverState = "idle"
		}
		p.currentState = p.serverState
		if p.currentState == "" {
			p.currentState = "idle"
		}
		p.mu.Unlock()
	case "asking":
		if p.video.IsClipPlaying("green_idle_to_asking") {
			return
		}
		if pose == "idle" {
			if p.playVideoClip("green_idle_to_asking", false, 1.45, false, func() {
				p.mu.Lock()
				p.currentPose = "asking"
				curSt := p.currentState
				p.mu.Unlock()
				if curSt == "asking" {
					p.playVideoClip("green_asking_loop", true, 1.0, false, nil)
				} else {
					p.applyAnimGraph()
				}
			}) {
				p.mu.Lock()
				p.currentPose = "asking"
				p.mu.Unlock()
				return
			}
		}
		p.mu.Lock()
		p.currentPose = "asking"
		p.mu.Unlock()
		if p.playVideoClip("green_asking_loop", true, 1.0, false, nil) {
			return
		}
	case "error":
		if p.video.IsClipPlaying("green_idle_to_error") {
			return
		}
		if pose == "idle" {
			if p.playVideoClip("green_idle_to_error", false, 1.45, false, func() {
				p.mu.Lock()
				p.currentPose = "error"
				curSt := p.currentState
				p.mu.Unlock()
				if curSt == "error" {
					p.playVideoClip("green_error_loop", true, 1.0, false, nil)
				} else {
					p.applyAnimGraph()
				}
			}) {
				p.mu.Lock()
				p.currentPose = "error"
				p.mu.Unlock()
				return
			}
		}
		p.mu.Lock()
		p.currentPose = "error"
		p.mu.Unlock()
		if p.playVideoClip("green_error_loop", true, 1.0, false, nil) {
			return
		}
	case "idle":
		if p.video.IsClipPlaying("green_working_to_done_idle") || p.video.IsClipPlaying("green_walk_to_idle") {
			return
		}
		if pose == "asking" {
			if p.playVideoClip("green_asking_to_idle", false, 1.45, false, func() {
				p.mu.Lock()
				p.currentPose = "idle"
				idleHome := p.currentState == "idle" && p.behavior == "home"
				p.mu.Unlock()
				if idleHome {
					p.playVideoClip("green_idle_loop", true, 1.0, false, nil)
				} else {
					p.applyAnimGraph()
				}
			}) {
				p.mu.Lock()
				p.currentPose = "idle"
				p.mu.Unlock()
				return
			}
		}
		if pose == "error" {
			if p.playVideoClip("green_error_to_idle", false, 1.45, false, func() {
				p.mu.Lock()
				p.currentPose = "idle"
				idleHome := p.currentState == "idle" && p.behavior == "home"
				p.mu.Unlock()
				if idleHome {
					p.playVideoClip("green_idle_loop", true, 1.0, false, nil)
				} else {
					p.applyAnimGraph()
				}
			}) {
				p.mu.Lock()
				p.currentPose = "idle"
				p.mu.Unlock()
				return
			}
		}
		if pose == "working" {
			if p.playVideoClip("green_working_to_done_idle", false, 1.45, false, func() {
				p.mu.Lock()
				p.currentPose = "idle"
				idleHome := p.currentState == "idle" && p.behavior == "home"
				p.mu.Unlock()
				if idleHome {
					p.playVideoClip("green_idle_loop", true, 1.0, false, nil)
				} else {
					p.applyAnimGraph()
				}
			}) {
				p.mu.Lock()
				p.currentPose = "idle"
				p.mu.Unlock()
				return
			}
		}
		p.mu.Lock()
		p.currentPose = "idle"
		p.mu.Unlock()
		if p.playVideoClip("green_idle_loop", true, 1.0, false, nil) {
			return
		}
	}

	if anchorPath, ok := p.anchors["P_Green_Idle"]; ok {
		p.video.ShowAnchor("P_Green_Idle", anchorPath, true)
	}
}

// --- Autonomous Behavior, Starlight Teleport, Strolling, and 40Hz Window-Top Perch ---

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

func (p *PetController) isStillIdle(gen uint64) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.behaviorGen == gen && p.currentState == "idle" && p.visible && !p.dragging
}

func (p *PetController) setBehavior(beh string, flipX bool, mood string) {
	p.mu.Lock()
	p.behavior = beh
	p.flipX = flipX
	if mood != "" {
		p.peekMood = mood
	}
	// Returning home always restores the live Antigravity server state (e.g. resume Working!).
	if beh == "home" && p.serverState != "" && p.serverState != "done" {
		p.currentState = p.serverState
	}
	p.uiDirty = true
	p.mu.Unlock()
	p.applyAnimGraph()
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

func (p *PetController) glideArcTo(gen uint64, targetX, targetY int, duration time.Duration) bool {
	if p.win == nil || p.win.HWND() == 0 {
		return false
	}
	hwnd := p.win.HWND()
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

func (p *PetController) teleportTo(gen uint64, targetX, targetY int, targetBeh string, flipX bool, mood string) bool {
	if p.win == nil || p.win.HWND() == 0 {
		return false
	}
	hwnd := p.win.HWND()
	rc, ok := getWindowRect(hwnd)
	dist := 400.0
	if ok {
		dist = math.Hypot(float64(targetX-int(rc.Left)), float64(targetY-int(rc.Top)))
	}
	if dist < 24 {
		p.setBehavior(targetBeh, flipX, mood)
		return true
	}

	// 1. Gather into starlight orb (210ms).
	p.startWarp(1.0, 210*time.Millisecond)
	if !p.sleepGen(gen, 215*time.Millisecond) {
		p.startWarp(0.0, 140*time.Millisecond)
		return false
	}

	// 2. Fly to target while condensed as a luminous orb.
	flyMs := int(math.Max(260, math.Min(440, dist*0.24)))
	p.setWarpImmediate(1.0)
	if !p.glideArcTo(gen, targetX, targetY, time.Duration(flyMs)*time.Millisecond) {
		p.startWarp(0.0, 140*time.Millisecond)
		return false
	}
	moveWindowPhysical(hwnd, int32(targetX), int32(targetY))
	p.setBehavior(targetBeh, flipX, mood)
	if !p.sleepGen(gen, 45*time.Millisecond) {
		p.startWarp(0.0, 140*time.Millisecond)
		return false
	}

	// 3. Bloom open out of starlight (230ms).
	p.startWarp(0.0, 230*time.Millisecond)
	return true
}

// computeWindowTopPlacement calculates exact physical (x, y) and adaptive scale (0.42..1.0)
// so Iris's horizontal forearm/hand ledge (imgY=0.352 -> winY=0.404, head=0.288)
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
		relX := p.perchRelX
		p.mu.RUnlock()
		if !active || p.win == nil || p.win.HWND() == 0 {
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
			moveWindowPhysical(p.win.HWND(), int32(tx), int32(ty))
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
	if p.serverState != "" && p.serverState != "done" {
		p.currentState = p.serverState
	}
	if resetToCorner {
		p.hasHome = false
		p.savePrefsLocked()
	}
	p.mu.Unlock()
	p.setRenderScale(1.0)
	if resetToCorner || prev != "home" {
		if p.win != nil && p.win.HWND() != 0 {
			hx, hy := p.homePosition()
			go p.teleportTo(gen, hx, hy, "home", false, "curious")
			return
		}
		p.setBehavior("home", false, "curious")
		return
	}
	p.applyAnimGraph()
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

func (p *PetController) randomPeekMood() string {
	moods := []string{"curious", "impatient", "bored"}
	p.mu.Lock()
	defer p.mu.Unlock()
	return moods[p.rng.Intn(len(moods))]
}

func (p *PetController) walkHorizontallyTo(gen uint64, targetX, targetY int) bool {
	if p.win == nil || p.win.HWND() == 0 {
		return false
	}
	hwnd := p.win.HWND()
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

func (p *PetController) triggerBehavior(kind string, manual bool) {
	if p.win == nil || p.win.HWND() == 0 {
		return
	}
	gen := p.nextBehaviorGen()
	wa := getWorkArea()
	physW, physH := p.physicalWindowSize()
	_, homeY := p.homePosition()
	walkY := clampInt(homeY, int(wa.Top), int(wa.Bottom)-physH)
	hwnd := p.win.HWND()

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
			if _, ok := p.videos["green_walk_to_idle"]; !movingRight && ok {
				p.setBehavior("stroll_stop", false, "")
				if p.sleepGen(gen, 2400*time.Millisecond) && p.isStillIdle(gen) {
					p.setBehavior("roam_idle", false, "")
				}
			} else {
				p.setBehavior("roam_idle", false, "")
			}
		}

	case "peek_side":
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
		if curCenter < int(wa.Left+wa.Right)/2 {
			p.triggerBehavior("peek_left", manual)
		} else {
			p.triggerBehavior("peek_right", manual)
		}

	case "peek_side_impatient":
		p.mu.Lock()
		p.manualDock = false
		p.perchTargetHwnd = 0
		p.mu.Unlock()
		p.setRenderScale(1.0)
		curCenter := int(wa.Right)
		if rc, ok := getWindowRect(hwnd); ok {
			curCenter = int(rc.Left+rc.Right) / 2
		}
		edgeY := clampInt(walkY, int(wa.Top)+20, int(wa.Bottom)-physH)
		if curCenter < int(wa.Left+wa.Right)/2 {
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
		edgeX := int(wa.Right) - int(math.Round(float64(physW)*0.935))
		edgeY := clampInt(walkY, int(wa.Top)+20, int(wa.Bottom)-physH)
		p.teleportTo(gen, edgeX, edgeY, "peek_right", false, p.randomPeekMood())

	case "peek_left":
		p.mu.Lock()
		p.manualDock = manual
		p.perchTargetHwnd = 0
		p.mu.Unlock()
		p.setRenderScale(1.0)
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
		targetY := int(wa.Bottom) - int(math.Round(float64(physH)*0.945))
		p.teleportTo(gen, targetX, targetY, "peek_bottom", false, "")

	case "peek_window_top":
		targetHwnd, fgRC, ok := getPerchableTopWindow(hwnd, physW, physH)
		if !ok {
			if manual {
				p.showNoticeBubble("找不到可趴的窗顶哦", "先把一个应用窗口打开到桌面上，我再趴上去~", 3000*time.Millisecond)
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

// shouldAutoResumeActiveStateLocked reports whether a temporary manual dock/peek during an
// active Antigravity state (working/asking/error) should automatically teleport back home
// once the user stops interacting for >= 15 seconds.
func (p *PetController) shouldAutoResumeActiveStateLocked(now time.Time) bool {
	activeServer := p.serverState == "working" || p.serverState == "asking" || p.serverState == "error"
	if !activeServer || p.behavior == "home" || !p.visible || p.dragging || p.menu.Open {
		return false
	}
	return now.Sub(p.lastUserInteract) >= 15*time.Second && now.Sub(p.lastUserDrag) >= 15*time.Second
}

func (p *PetController) startBehaviorLoop() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
		}
		now := time.Now()
		p.mu.Lock()
		// 1. If Antigravity is still actively Working/Asking/Error and the user temporarily
		//    docked/played with Iris, return home & resume the active state 15s after interaction stops!
		if p.shouldAutoResumeActiveStateLocked(now) {
			p.mu.Unlock()
			p.returnHome(false)
			continue
		}

		// 2. Otherwise handle normal autonomous idle behaviors when serverState == "idle".
		due := !now.Before(p.nextAutoAt)
		canAct := p.strollEnabled && p.visible && p.serverState == "idle" && p.currentState == "idle" &&
			!p.manualDock && !p.dragging && !p.menu.Open &&
			now.Sub(p.lastUserDrag) >= 25*time.Second &&
			now.Sub(p.lastUserInteract) >= 60*time.Second
		beh := p.behavior
		if !due {
			p.mu.Unlock()
			continue
		}
		if !canAct {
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

// --- 6-Zone L2D Touch Interaction ---

func (p *PetController) clearReactionExitTimer() {
	p.mu.Lock()
	if p.reactionExitTimer != nil {
		p.reactionExitTimer.Stop()
		p.reactionExitTimer = nil
	}
	p.mu.Unlock()
}

func (p *PetController) pickTouchLine(zone string) touchLine {
	bank, ok := touchLines[zone]
	if !ok || len(bank) == 0 {
		bank = touchLines["headpat"]
	}
	p.mu.Lock()
	idx := p.touchIdx[zone] % len(bank)
	p.touchIdx[zone] = idx + 1
	p.mu.Unlock()
	return bank[idx]
}

// detectTouchZone maps window-local (clientX, clientY) to exact measured UV zones from P_Green_Idle.jpg.
func detectTouchZone(clientX, clientY, winW, winH int, curScale float64, flipActive bool, behavior string) string {
	canvasTop := float64(winH) * 0.08
	canvasH := math.Max(1, float64(winH)-canvasTop)
	u := float64(clientX) / math.Max(1, float64(winW))
	v := (float64(clientY) - canvasTop) / canvasH

	sc := math.Max(0.35, math.Min(1.0, curScale))
	if sc < 0.999 {
		u = 0.5 + (u-0.5)/sc
		v = 0.352 + (v-0.352)/sc
	}
	if flipActive {
		u = 1.0 - u
	}

	switch behavior {
	case "peek_window_top":
		return "peek_top"
	case "peek_bottom":
		return "peek_bottom"
	case "peek_right", "peek_left":
		return "peek_side"
	}

	// 1. Cat ears & white iris flower.
	if v >= 0.07 && v <= 0.195 && u >= 0.30 && u <= 0.405 {
		return "ears_flower"
	}
	if v >= 0.07 && v <= 0.205 && u >= 0.515 && u <= 0.67 {
		return "ears_flower"
	}
	// 2. Head crown hair & face.
	if v >= 0.08 && v <= 0.285 && u >= 0.32 && u <= 0.65 {
		return "headpat"
	}
	// 3. Chest bodice.
	if v > 0.285 && v <= 0.44 && u >= 0.37 && u <= 0.60 {
		return "chest"
	}
	// 4. Fluffy tail (checked BEFORE legs!).
	if v >= 0.61 && v <= 0.79 && u >= 0.56 && u <= 0.86 {
		return "tail"
	}
	// 5. Sleeves / hands / long side hair.
	if v > 0.285 && v <= 0.60 && (u < 0.37 || u > 0.60) {
		return "hands"
	}
	return "legs"
}

func (p *PetController) triggerHuffFleeToEdge(followUpTpl, followUpGerman string) {
	p.mu.Lock()
	p.inTouchReaction = false
	p.mu.Unlock()
	go func() {
		p.triggerBehavior("peek_side_impatient", false)
		time.Sleep(680 * time.Millisecond)
		p.mu.RLock()
		ok := p.currentState == "idle" && (p.behavior == "peek_left" || p.behavior == "peek_right")
		p.mu.RUnlock()
		if ok {
			p.showChatBubble(followUpTpl, followUpGerman, 3600*time.Millisecond)
		}
	}()
}

func (p *PetController) handleTouchPoke(clientX, clientY int) {
	p.triggerTouchBounce()
	p.mu.RLock()
	st := p.currentState
	beh := p.behavior
	sc := p.curScale
	p.mu.RUnlock()
	if st == "asking" || st == "error" {
		return
	}
	p.clearReactionExitTimer()

	physW, physH := p.physicalWindowSize()
	zone := detectTouchZone(clientX, clientY, physW, physH, sc, p.video.ActiveFlipX(), beh)
	now := time.Now()

	// Sliding 60s click history for all non-chest interactions (60s auto-cooldown + 15-click shy flee).
	if zone != "chest" {
		p.postponeAutoInteraction(60 * time.Second)
		p.mu.Lock()
		p.pokeTimestamps = append(p.pokeTimestamps, now)
		kept := p.pokeTimestamps[:0]
		for _, ts := range p.pokeTimestamps {
			if now.Sub(ts) <= 60*time.Second {
				kept = append(kept, ts)
			}
		}
		p.pokeTimestamps = kept
		overpoked := len(p.pokeTimestamps) >= 15
		if overpoked {
			p.pokeTimestamps = nil
		}
		p.mu.Unlock()

		if overpoked {
			ln := touchLines["overpoked"][0]
			p.showChatBubble(ln.Body, ln.Sub, 4800*time.Millisecond)
			if _, hasClip := p.videos["green_touch_ears"]; st == "idle" && isStandingFullBody(beh) && hasClip {
				p.mu.Lock()
				p.inTouchReaction = true
				p.mu.Unlock()
				p.video.SetMixDuration(180 * time.Millisecond)
				p.playVideoClip("green_touch_ears", false, 1.0, false, nil)
				t := time.AfterFunc(2600*time.Millisecond, func() {
					p.mu.RLock()
					ok := p.currentState == "idle" && isStandingFullBody(p.behavior)
					p.mu.RUnlock()
					if ok {
						p.triggerHuffFleeToEdge("哼……%User%再乱戳%Self%，今天就只在这里盯着你干活了。", "…lass mich kurz in Ruhe.")
					}
				})
				p.mu.Lock()
				p.reactionExitTimer = t
				p.mu.Unlock()
			} else {
				p.triggerHuffFleeToEdge("哼……%User%别老是逗%Self%玩啦。", "…lass mich kurz in Ruhe.")
			}
			return
		}
	}

	ln := p.pickTouchLine(zone)
	if st == "idle" && isStandingFullBody(beh) {
		if clipKey, ok := zoneReactionClip[zone]; ok {
			if _, exists := p.videos[clipKey]; exists {
				p.mu.Lock()
				p.inTouchReaction = true
				p.mu.Unlock()
				p.video.SetMixDuration(180 * time.Millisecond)
				if zone == "chest" {
					// Play protective blush-glare up to climax (~4.35s), then immediately zip to screen edge!
					p.playVideoClip(clipKey, false, 1.0, false, nil)
					t := time.AfterFunc(4350*time.Millisecond, func() {
						p.mu.RLock()
						ok := p.currentState == "idle" && isStandingFullBody(p.behavior)
						p.mu.RUnlock()
						if ok {
							p.triggerHuffFleeToEdge("哼，离%User%远点。反省好了再叫%Self%。", "…Idiot.")
						}
					})
					p.mu.Lock()
					p.reactionExitTimer = t
					p.mu.Unlock()
				} else {
					p.playVideoClip(clipKey, false, 1.0, false, func() {
						p.mu.Lock()
						p.inTouchReaction = false
						idleStanding := p.currentState == "idle" && isStandingFullBody(p.behavior)
						p.mu.Unlock()
						if idleStanding {
							p.video.SetMixDuration(200 * time.Millisecond)
							p.playVideoClip("green_idle_loop", true, 1.0, false, nil)
						} else {
							p.applyAnimGraph()
						}
					})
				}
			}
		}
	} else if st == "idle" && (beh == "peek_right" || beh == "peek_left") {
		order := []string{"curious", "impatient", "bored"}
		p.mu.Lock()
		idx := 0
		for i, m := range order {
			if m == p.peekMood {
				idx = (i + 1) % len(order)
				break
			}
		}
		p.peekMood = order[idx]
		mood := p.peekMood
		p.mu.Unlock()
		p.video.SetMixDuration(180 * time.Millisecond)
		p.playVideoClip("green_peek_"+mood, true, 1.0, beh == "peek_left", nil)
	}

	p.showChatBubble(ln.Body, ln.Sub, 4600*time.Millisecond)
}

// --- Native Mouse Handling (UI overlays + constrained edge-sliding drag + L2D clicks) ---

func (p *PetController) hitTestUI(x, y int) (uiHitRect, bool) {
	p.mu.RLock()
	rects := p.hitRects
	p.mu.RUnlock()
	// Check reverse order so top-most card (context menu above bubble) wins.
	for i := len(rects) - 1; i >= 0; i-- {
		if rects[i].contains(x, y) {
			return rects[i], true
		}
	}
	return uiHitRect{}, false
}

func (p *PetController) isHoveringInteractive() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.hoverID != ""
}

func (p *PetController) onRightClick(x, y int) {
	p.mu.Lock()
	p.inboxOpen = false
	p.menu = ContextMenuState{
		Open:          true,
		AnchorX:       x,
		AnchorY:       y,
		AudioEnabled:  p.audioVolume > 0,
		AudioVolume:   p.audioVolume,
		StrollEnabled: p.strollEnabled,
		Pinned:        p.pinned,
	}
	p.hoverID = ""
	p.uiDirty = true
	p.mu.Unlock()
}

func (p *PetController) updateMenuSliderFromX(x int, persist bool) {
	r := p.volSliderRect
	if r.W <= 4 {
		return
	}
	vol := int(math.Round(float64(x-r.X) / float64(r.W) * 100.0))
	p.setAudioVolume(vol, persist)
}

func (p *PetController) onMouseDown(x, y int) {
	if hr, ok := p.hitTestUI(x, y); ok {
		p.ptrDown = true
		p.ptrHandledUI = true
		if hr.Kind == "menu_vol_slider" {
			p.draggingVolSlider = true
			p.volSliderRect = hr
			p.updateMenuSliderFromX(x, false)
			return
		}
		p.handleUIClick(hr)
		return
	}

	p.mu.Lock()
	wasMenuOpen := p.menu.Open
	wasInboxOpen := p.inboxOpen
	if wasMenuOpen {
		p.menu.Open = false
		p.hoverID = ""
		p.uiDirty = true
	}
	if wasInboxOpen {
		p.inboxOpen = false
		p.hoverID = ""
		p.uiDirty = true
	}
	p.mu.Unlock()
	if wasMenuOpen || wasInboxOpen {
		p.ptrDown = true
		p.ptrHandledUI = true
		return
	}

	p.clearReactionExitTimer()
	p.ptrDown = true
	p.ptrHandledUI = false
	p.ptrDragActive = false
	p.ptrDownClientX = x
	p.ptrDownClientY = y
	p.ptrDownAt = time.Now()
}

func (p *PetController) handleUIClick(hr uiHitRect) {
	switch hr.Kind {
	case "badge_toggle":
		p.mu.Lock()
		p.inboxOpen = !p.inboxOpen
		p.menu.Open = false
		p.hoverID = ""
		p.uiDirty = true
		p.mu.Unlock()
	case "inbox_open":
		convID := hr.Value
		var title string
		p.mu.Lock()
		next := p.unreadSessions[:0]
		for _, item := range p.unreadSessions {
			if item.ConversationID == convID {
				title = item.Title
				continue
			}
			next = append(next, item)
		}
		p.unreadSessions = append([]SessionNotice(nil), next...)
		p.inboxOpen = false
		pinned := p.pinned
		p.hoverID = ""
		p.uiDirty = true
		p.mu.Unlock()
		var petHwnd uintptr
		if p.win != nil {
			petHwnd = p.win.HWND()
		}
		go focusAntigravityAndJump(p.win, petHwnd, pinned, convID, title)
		go p.markSessionRead(convID)
	case "inbox_clear_all":
		p.mu.Lock()
		p.unreadSessions = nil
		p.inboxOpen = false
		p.hoverID = ""
		p.uiDirty = true
		p.mu.Unlock()
		go p.markSessionRead("")
	case "bubble_close":
		p.hideBubble()
	case "bubble_opt":
		setClipboardTextW(hr.Value)
		p.mu.Lock()
		p.bubble.Body = fmt.Sprintf("已复制「%s」，切回对话确认即可", hr.Value)
		p.bubble.Options = nil
		p.bubble.Expires = time.Now().Add(2600 * time.Millisecond).UnixMilli()
		p.hoverID = ""
		p.uiDirty = true
		p.mu.Unlock()
	case "menu_act":
		p.executeAction(hr.Action, hr.Value)
		if hr.Action == "hide" || hr.Action == "quit" || hr.Action == "open_settings" {
			p.mu.Lock()
			p.menu.Open = false
			p.hoverID = ""
			p.uiDirty = true
			p.mu.Unlock()
		}
	case "menu_beh":
		p.mu.Lock()
		p.menu.Open = false
		p.hoverID = ""
		p.uiDirty = true
		p.mu.Unlock()
		p.executeAction("behavior", hr.Value)
	case "menu_size":
		p.mu.Lock()
		p.menu.Open = false
		p.hoverID = ""
		p.uiDirty = true
		p.mu.Unlock()
		p.executeAction("size", hr.Value)
	}
}

func (p *PetController) onMouseMove(x, y int) {
	if !p.ptrDown {
		// Hover hit-testing for bubble buttons & custom right-click menu items.
		newHover := ""
		if hr, ok := p.hitTestUI(x, y); ok {
			newHover = hr.ID
		}
		p.mu.Lock()
		if p.hoverID != newHover {
			p.hoverID = newHover
			p.uiDirty = true
		}
		p.mu.Unlock()
		return
	}
	if p.draggingVolSlider {
		p.updateMenuSliderFromX(x, false)
		return
	}
	if p.ptrHandledUI {
		return
	}

	if !p.ptrDragActive {
		if math.Hypot(float64(x-p.ptrDownClientX), float64(y-p.ptrDownClientY)) < 5 {
			return
		}
		p.beginNativeDrag()
	}

	if p.ptrDragActive && p.win != nil && p.win.HWND() != 0 {
		p.updateNativeDrag()
	}
}

func (p *PetController) beginNativeDrag() {
	if p.win == nil || p.win.HWND() == 0 {
		return
	}
	hwnd := p.win.HWND()
	rc, okR := getWindowRect(hwnd)
	cx, cy, okC := getCursorPos()
	if !okR || !okC {
		return
	}
	p.ptrDragActive = true
	p.dragOffX = cx - rc.Left
	p.dragOffY = cy - rc.Top
	p.dragStartLeft = rc.Left
	p.dragStartTop = rc.Top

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
	p.dragDocked = isDocked
	p.dragBeh = prevBeh
	p.dragPerchTarget = p.perchTargetHwnd
	p.mu.Unlock()

	p.startWarp(0.0, 100*time.Millisecond)
	if !isDocked && prevBeh != "home" {
		p.setRenderScale(1.0)
		p.setBehavior("home", false, "curious")
	}
}

func (p *PetController) updateNativeDrag() {
	cx, cy, ok := getCursorPos()
	if !ok {
		return
	}
	hwnd := p.win.HWND()
	physW, physH := p.physicalWindowSize()
	rawX := int(cx - p.dragOffX)
	rawY := int(cy - p.dragOffY)

	if !p.dragDocked {
		moveWindowPhysical(hwnd, int32(rawX), int32(rawY))
		return
	}

	wa := getWorkArea()
	detach := func() {
		p.dragDocked = false
		p.mu.Lock()
		p.behaviorGen++
		p.behavior = "home"
		p.manualDock = false
		p.perchTargetHwnd = 0
		p.mu.Unlock()
		p.setRenderScale(1.0)
		p.setBehavior("home", false, "curious")
		moveWindowPhysical(hwnd, int32(rawX), int32(rawY))
	}

	switch p.dragBeh {
	case "peek_right", "peek_left":
		if absInt(rawX-int(p.dragStartLeft)) > int(float64(physW)*0.42) {
			detach()
		} else {
			ny := clampInt(rawY, int(wa.Top), int(wa.Bottom)-physH)
			moveWindowPhysical(hwnd, p.dragStartLeft, int32(ny))
		}
	case "peek_bottom":
		if int(p.dragStartTop)-rawY > int(float64(physH)*0.28) {
			detach()
		} else {
			nx := clampInt(rawX, int(wa.Left), int(wa.Right)-physW)
			moveWindowPhysical(hwnd, int32(nx), p.dragStartTop)
		}
	case "peek_window_top":
		if rawY-int(p.dragStartTop) > int(float64(physH)*0.28) {
			detach()
		} else if fgRC, okFG := getVisibleWindowRect(p.dragPerchTarget); okFG {
			visLeft := max(int(fgRC.Left), int(wa.Left))
			visRight := min(int(fgRC.Right), int(wa.Right))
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
			tx, ty, sc := computeWindowTopPlacement(fgRC, wa, physW, physH, rel)
			p.setRenderScale(sc)
			moveWindowPhysical(hwnd, int32(tx), int32(ty))
		} else {
			nx := clampInt(rawX, int(wa.Left), int(wa.Right)-physW)
			moveWindowPhysical(hwnd, int32(nx), p.dragStartTop)
		}
	}
}

func (p *PetController) finishNativeDrag() {
	if !p.ptrDragActive {
		return
	}
	wasDocked := p.dragDocked
	p.ptrDragActive = false
	p.mu.Lock()
	p.dragging = false
	p.lastUserDrag = time.Now()
	p.mu.Unlock()
	if !wasDocked {
		p.rememberCurrentAsHome()
	}
}

func (p *PetController) onMouseUp(x, y int) {
	if !p.ptrDown {
		return
	}
	if p.draggingVolSlider {
		p.draggingVolSlider = false
		p.updateMenuSliderFromX(x, true)
		p.ptrDown = false
		p.ptrHandledUI = false
		return
	}
	wasUI := p.ptrHandledUI
	wasDrag := p.ptrDragActive
	dt := time.Since(p.ptrDownAt)
	p.ptrDown = false
	p.ptrHandledUI = false
	if wasDrag {
		p.finishNativeDrag()
		return
	}
	if !wasUI && dt < 420*time.Millisecond {
		go p.handleTouchPoke(x, y)
	}
}

func (p *PetController) onMouseCaptureLost() {
	if p.draggingVolSlider {
		p.draggingVolSlider = false
		p.mu.Lock()
		p.savePrefsLocked()
		p.mu.Unlock()
	}
	p.ptrDown = false
	p.ptrHandledUI = false
	p.finishNativeDrag()
}

func (p *PetController) onMouseLeave() {
	p.mu.Lock()
	if p.hoverID != "" {
		p.hoverID = ""
		p.uiDirty = true
	}
	p.mu.Unlock()
}

// --- Companion SSE Client ---

func (p *PetController) handleCompanionEvent(ev sseStateEvent) {
	now := time.Now()
	p.mu.Lock()
	// Deduplicate exact replays and stale out-of-order events from the SAME companion server
	// instance, while ALWAYS accepting events when iris-companion.exe restarts and resets Seq
	// back to 1 with a newer Timestamp (detached iris-pet survives MCP/Antigravity restarts!).
	sameInstanceDup := ev.Seq > 0 && ev.Seq == p.lastStateSeq &&
		(ev.Timestamp == 0 || p.lastStateEv.Timestamp == 0 || ev.Timestamp == p.lastStateEv.Timestamp)
	staleSameInstance := ev.Seq > 0 && ev.Seq < p.lastStateSeq &&
		((ev.Timestamp == 0 && p.lastStateEv.Timestamp == 0) ||
			(ev.Timestamp > 0 && p.lastStateEv.Timestamp > 0 && ev.Timestamp <= p.lastStateEv.Timestamp))
	if sameInstanceDup || staleSameInstance {
		p.mu.Unlock()
		return
	}
	if ev.Seq > 0 {
		p.lastStateSeq = ev.Seq
	}
	st := ev.State
	if st == "" {
		st = "idle"
	}
	prevSt := p.currentState
	p.serverState = st
	p.currentState = st
	p.lastStateEv = ev
	p.unreadSessions = append([]SessionNotice(nil), ev.Unread...)
	if len(p.unreadSessions) == 0 {
		p.inboxOpen = false
	}
	if st == "working" {
		if p.workingStartedAt.IsZero() {
			p.workingStartedAt = now
			p.nextWorkBubbleAt = now.Add(time.Duration(14+p.rng.Intn(11)) * time.Second)
		}
	} else {
		p.workingStartedAt = time.Time{}
		p.nextWorkBubbleAt = time.Time{}
	}
	p.uiDirty = true
	beh := p.behavior
	vol := p.audioVolume
	// Unified 10% German whisper easter egg for Done/Asking/Error (synced between subtitle & WAV!).
	playGerman := p.rng.Float64() < 0.10
	p.mu.Unlock()

	// Background session notification while a higher-priority session owns the body animation:
	// do NOT interrupt the active body animation; chime + brief toast + overhead badge!
	if ev.Reason == "session_done_bg" || ev.Reason == "session_error_bg" || ev.Reason == "session_asking_bg" {
		bgKind := "done"
		switch ev.Reason {
		case "session_error_bg":
			bgKind = "error"
		case "session_asking_bg":
			bgKind = "asking"
		}
		zhKey, deKey := p.audio.PlayBackgroundCue(bgKind, vol, playGerman)
		toastEv := ev
		toastEv.State = bgKind
		p.showStateBubble(toastEv, playGerman, zhKey, deKey)
		return
	}

	// Quiet unread-list updates (read/dismiss or async title resolution): no sound chime.
	if ev.Reason == "session_read" || ev.Reason == "session_title_updated" {
		if st != prevSt {
			if st == "idle" || st == "working" {
				p.hideBubble()
			}
			p.applyAnimGraph()
		}
		return
	}

	if st != "idle" {
		p.clearReactionExitTimer()
		if beh != "home" {
			p.returnHome(false)
		}
	}
	if ev.Reason != "manual_behavior" {
		zhKey, deKey := p.audio.HandleState(st, vol, playGerman)
		p.showStateBubble(ev, playGerman, zhKey, deKey)
	}
	// When already docked/peeking, returnHome() -> teleportTo() -> setBehavior("home") invokes
	// applyAnimGraph() cleanly upon landing, avoiding a mid-perch video morph before warping!
	if beh == "home" || st == "idle" {
		p.applyAnimGraph()
	}
}

func (p *PetController) markSessionRead(convID string) {
	baseURL := p.resolveCompanionURL()
	body, _ := json.Marshal(map[string]string{"conversationId": convID})
	resp, err := http.Post(baseURL+"/sessions/read", "application/json", bytes.NewReader(body))
	if err == nil && resp != nil {
		_ = resp.Body.Close()
	}
}

func (p *PetController) maybeTriggerWorkingBubble(now time.Time) {
	p.mu.Lock()
	eligible := p.currentState == "working" &&
		p.behavior == "home" &&
		!p.dragging &&
		!p.menu.Open &&
		!p.inboxOpen &&
		!p.bubble.Visible &&
		!p.workingStartedAt.IsZero() &&
		!p.nextWorkBubbleAt.IsZero() &&
		now.After(p.nextWorkBubbleAt)
	if !eligible {
		p.mu.Unlock()
		return
	}
	idx := p.rng.Intn(len(workingThoughtLines))
	if len(workingThoughtLines) > 1 && idx == p.lastWorkBubbleIdx {
		idx = (idx + 1 + p.rng.Intn(len(workingThoughtLines)-1)) % len(workingThoughtLines)
	}
	p.lastWorkBubbleIdx = idx
	line := workingThoughtLines[idx]
	p.nextWorkBubbleAt = now.Add(time.Duration(24+p.rng.Intn(19)) * time.Second)
	p.mu.Unlock()

	p.showChatBubble(line.Body, line.Sub, 3800*time.Millisecond)
}

func (p *PetController) startSSEBridge() {
	for {
		select {
		case <-p.stopCh:
			return
		default:
		}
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
			p.handleCompanionEvent(ev)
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

// --- Adaptive 24/60 FPS Pure-Go Render Loop ---

func (p *PetController) startRenderLoop() {
	var frameBuf []byte
	var cachedWA winRect
	var lastWACheck time.Time
	for {
		select {
		case <-p.stopCh:
			return
		default:
		}

		now := time.Now()
		p.mu.RLock()
		vis := p.visible
		p.mu.RUnlock()
		if !vis || p.win == nil || p.win.HWND() == 0 {
			time.Sleep(80 * time.Millisecond)
			continue
		}

		if now.Sub(lastWACheck) > 1500*time.Millisecond || cachedWA.Right == 0 {
			cachedWA = getWorkArea()
			lastWACheck = now
		}

		// Sync safeInsets if window moved near monitor edges.
		if rc, ok := getWindowRect(p.win.HWND()); ok {
			ins := computeSafeInsets(rc, cachedWA)
			p.mu.Lock()
			if math.Abs(ins.Left-p.lastInsets.Left) >= 0.004 ||
				math.Abs(ins.Right-p.lastInsets.Right) >= 0.004 ||
				math.Abs(ins.Top-p.lastInsets.Top) >= 0.004 ||
				math.Abs(ins.Bottom-p.lastInsets.Bottom) >= 0.004 {
				p.lastInsets = ins
				if p.bubble.Visible || p.menu.Open || len(p.unreadSessions) > 0 {
					p.uiDirty = true
				}
			}
			p.mu.Unlock()
		}

		videoDirty, cbs := p.video.Tick(now)
		for _, cb := range cbs {
			go cb()
		}

		p.maybeTriggerWorkingBubble(now)

		// Step scale, warp, bounce, and bubble expiration.
		p.mu.Lock()
		dirty := videoDirty || p.uiDirty
		p.uiDirty = false
		highFPS := false

		if p.bubble.Visible && p.bubble.Expires > 0 && now.UnixMilli() >= p.bubble.Expires {
			p.bubble = BubbleState{}
			dirty = true
		}

		if math.Abs(p.curScale-p.targetScale) > 0.002 {
			p.curScale += (p.targetScale - p.curScale) * 0.24
			if math.Abs(p.curScale-p.targetScale) <= 0.002 {
				p.curScale = p.targetScale
			}
			dirty = true
			highFPS = true
		}

		if p.warpAnimating {
			t := math.Min(1.0, float64(now.Sub(p.warpStart))/float64(p.warpDur))
			ease := -(math.Cos(math.Pi*t) - 1.0) * 0.5
			p.warpVal = p.warpFrom + (p.warpTo-p.warpFrom)*ease
			if t >= 1.0 {
				p.warpVal = p.warpTo
				p.warpAnimating = false
			}
			dirty = true
			highFPS = true
		} else if p.warpVal > 0.001 {
			dirty = true
			highFPS = true
		}

		var bounceVal float32
		if p.bounceActive {
			bt := float64(now.Sub(p.bounceStart)) / float64(280*time.Millisecond)
			if bt >= 1.0 {
				p.bounceActive = false
			} else {
				bounceVal = float32(math.Sin(bt*math.Pi*2.2) * math.Exp(-bt*4.2))
				highFPS = true
			}
			dirty = true
		}

		curScale := p.curScale
		warpVal := p.warpVal
		timeSec := float32(now.Sub(p.startTime).Seconds())
		unreadSnap := append([]SessionNotice(nil), p.unreadSessions...)
		overlayIn := UIOverlayInput{
			DPIScale:   p.dpiScale,
			SafeInsets: p.lastInsets,
			Behavior:   p.behavior,
			State:      p.currentState,
			CurScale:   curScale,
			Bubble:     p.bubble,
			Menu:       p.menu,
			Unread:     unreadSnap,
			InboxOpen:  p.inboxOpen,
			TimeSec:    timeSec,
			HoverID:    p.hoverID,
		}
		p.mu.Unlock()

		if dirty {
			winW, winH := p.physicalWindowSize()
			if len(frameBuf) != winW*winH*4 {
				frameBuf = make([]byte, winW*winH*4)
			}
			var isMixing bool
			p.video.WithFrames(now, func(snap renderSnapshot) {
				isMixing = snap.isMixing
				RenderCharacterLayer(frameBuf, winW, winH, snap, RenderParams{
					Scale:   float32(curScale),
					Bounce:  bounceVal,
					Warp:    float32(warpVal),
					TimeSec: timeSec,
				})
			})
			if isMixing {
				highFPS = true
			}

			overlayIn.WinW = winW
			overlayIn.WinH = winH
			hits := RenderUIOverlay(frameBuf, overlayIn)
			p.mu.Lock()
			p.hitRects = hits
			p.mu.Unlock()

			p.win.SubmitFrame(frameBuf, winW, winH)
		}

		if highFPS {
			time.Sleep(16 * time.Millisecond)
		} else {
			time.Sleep(41 * time.Millisecond)
		}
	}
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

type petLaunchHandoff struct {
	PluginRoot   string `json:"pluginRoot"`
	DataDir      string `json:"dataDir"`
	CompanionURL string `json:"companionUrl"`
}

func loadPetLaunchHandoff() petLaunchHandoff {
	base := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if base == "" {
		base, _ = os.UserCacheDir()
	}
	if base == "" {
		return petLaunchHandoff{}
	}
	raw, err := os.ReadFile(filepath.Join(base, "GeminiIris", "launch.json"))
	if err != nil {
		return petLaunchHandoff{}
	}
	var h petLaunchHandoff
	if json.Unmarshal(raw, &h) != nil {
		return petLaunchHandoff{}
	}
	return h
}

func isLoopbackOrigin(u string) bool {
	lu := strings.ToLower(strings.TrimSpace(u))
	return strings.HasPrefix(lu, "http://127.0.0.1:") || strings.HasPrefix(lu, "http://localhost:")
}

func main() {
	var (
		pluginRoot   string
		dataDir      string
		companionURL string
	)
	flag.StringVar(&pluginRoot, "plugin_root", os.Getenv("PLUGIN_ROOT"), "iris-companion plugin root")
	flag.StringVar(&dataDir, "data_dir", os.Getenv("PLUGIN_DATA"), "iris-companion persistent data dir")
	flag.StringVar(&companionURL, "companion_url", "", "companion loopback base URL")
	flag.Parse()

	if pluginRoot == "" {
		if exe, err := os.Executable(); err == nil {
			pluginRoot = filepath.Dir(filepath.Dir(exe))
		}
	}
	if dataDir == "" || companionURL == "" {
		handoff := loadPetLaunchHandoff()
		if dataDir == "" && strings.TrimSpace(handoff.DataDir) != "" {
			dataDir = filepath.Clean(handoff.DataDir)
		}
		if companionURL == "" && isLoopbackOrigin(handoff.CompanionURL) {
			companionURL = strings.TrimSpace(handoff.CompanionURL)
		}
	}
	if dataDir == "" {
		home, _ := os.UserHomeDir()
		dataDir = filepath.Join(home, ".gemini", "antigravity", "plugin_data", "iris-companion")
	}
	if companionURL == "" {
		companionURL = "http://127.0.0.1:47921"
	}

	dpiScale := enablePerMonitorDPIv2()
	defer enableHighResTimer()()

	// Cap Go scheduler P count & heap so high-core desktops stay ultra-lean in both threads and RAM.
	if runtime.GOMAXPROCS(0) > 4 {
		runtime.GOMAXPROCS(4)
	}
	debug.SetGCPercent(50)
	debug.SetMemoryLimit(64 << 20)

	ctrl := newPetController(pluginRoot, dataDir, companionURL, dpiScale)
	win := newNativePetWindow(ctrl, dpiScale)
	ctrl.win = win

	err := win.Run(func() {
		ctrl.applyAnimGraph()
		go ctrl.startRenderLoop()
		go ctrl.startSSEBridge()
		go ctrl.startBehaviorLoop()
	})
	close(ctrl.stopCh)
	ctrl.audio.Stop()
	ctrl.video.Close()
	if err != nil {
		fmt.Fprintf(os.Stderr, "iris-pet native window error: %v\n", err)
		os.Exit(1)
	}
}
