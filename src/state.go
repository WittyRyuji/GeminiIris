package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CompanionState identifies Iris's high-level AnimGraph state.
// CompanionState 表示 Iris 动画状态机的高层运行状态。
type CompanionState string

const (
	StateIdle    CompanionState = "idle"
	StateWorking CompanionState = "working"
	StateAsking  CompanionState = "asking"
	StateDone    CompanionState = "done"
	StateError   CompanionState = "error"
)

// StateEvent represents a broadcast state transition driven by lifecycle hooks or UI actions.
// StateEvent 表示由生命周期 Hook 或界面手动触发的状态变更事件。
type StateEvent struct {
	Seq       uint64         `json:"seq"`
	State     CompanionState `json:"state"`
	Reason    string         `json:"reason,omitempty"`
	ToolName  string         `json:"toolName,omitempty"`
	Detail    string         `json:"detail,omitempty"`
	Question  string         `json:"question,omitempty"`
	Options   []string       `json:"options,omitempty"`
	Timestamp int64          `json:"timestamp"`
}

// UserPrefs stores companion playback preferences persisted in PLUGIN_DATA.
// UserPrefs 保存持久化在 PLUGIN_DATA 中的伴随窗播放偏好。
type UserPrefs struct {
	AudioEnabled   bool    `json:"audioEnabled"`
	WhisperEnabled bool    `json:"whisperEnabled"`
	Volume         float64 `json:"volume"`
}

// AssetManifest describes available local video clips, anchors, and audio cues.
// AssetManifest 描述本地已就绪的视频片段、静态锚点图和双语音频资源。
type AssetManifest struct {
	BaseURL string            `json:"baseUrl"`
	Videos  map[string]string `json:"videos"`
	Anchors map[string]string `json:"anchors"`
	Audio   map[string]string `json:"audio"`
}

// CompanionHub coordinates live companion state, preferences, history, and SSE subscribers.
// CompanionHub 协调伴随窗实时状态、用户偏好、历史记录与 SSE 订阅者分发。
type CompanionHub struct {
	mu               sync.RWMutex
	current          StateEvent
	history          []StateEvent
	doneTimer        *time.Timer
	pendingDoneTimer *time.Timer
	doneSettleIn     time.Duration
	doneDebounceIn   time.Duration
	activeConvs      map[string]bool
	prefs            UserPrefs
	prefsPath        string
	pluginRoot       string
	subs             map[chan StateEvent]struct{}
}

// NewCompanionHub initializes a hub rooted at pluginRoot with persistent state under dataDir.
// NewCompanionHub 初始化以 pluginRoot 为资源根、dataDir 为持久化目录的状态中枢。
func NewCompanionHub(pluginRoot, dataDir string) *CompanionHub {
	initial := StateEvent{
		Seq:       1,
		State:     StateIdle,
		Reason:    "startup",
		Detail:    "待机中",
		Timestamp: time.Now().UnixMilli(),
	}
	h := &CompanionHub{
		current:        initial,
		history:        []StateEvent{initial},
		doneSettleIn:   4800 * time.Millisecond,
		doneDebounceIn: 1800 * time.Millisecond,
		activeConvs:    make(map[string]bool),
		prefs: UserPrefs{
			AudioEnabled:   true,
			WhisperEnabled: true,
			Volume:         0.85,
		},
		prefsPath:  filepath.Join(dataDir, "prefs.json"),
		pluginRoot: pluginRoot,
		subs:       make(map[chan StateEvent]struct{}),
	}
	h.loadPrefs()
	return h
}

func (h *CompanionHub) loadPrefs() {
	if h.prefsPath == "" {
		return
	}
	raw, err := os.ReadFile(h.prefsPath)
	if err != nil {
		return
	}
	var loaded UserPrefs
	if json.Unmarshal(raw, &loaded) == nil {
		if loaded.Volume <= 0 || loaded.Volume > 1 {
			loaded.Volume = 0.85
		}
		h.prefs = loaded
	}
}

func (h *CompanionHub) savePrefsLocked() {
	if h.prefsPath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(h.prefsPath), 0o700)
	raw, err := json.MarshalIndent(h.prefs, "", "  ")
	if err != nil {
		return
	}
	tmp := h.prefsPath + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, h.prefsPath)
	}
}

// Current returns the latest state event snapshot.
// Current 返回当前最新的状态事件快照。
func (h *CompanionHub) Current() StateEvent {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.current
}

// History returns a copy of recent state transitions for diagnostics.
// History 返回近期状态变迁的副本，便于排障验证。
func (h *CompanionHub) History() []StateEvent {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]StateEvent, len(h.history))
	copy(out, h.history)
	return out
}

// Prefs returns a copy of current playback preferences.
// Prefs 返回当前播放偏好的副本。
func (h *CompanionHub) Prefs() UserPrefs {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.prefs
}

// SetPrefs updates and persists playback preferences.
// SetPrefs 更新并持久化播放偏好设置。
func (h *CompanionHub) SetPrefs(p UserPrefs) UserPrefs {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p.Volume <= 0 || p.Volume > 1 {
		p.Volume = 0.85
	}
	h.prefs = p
	h.savePrefsLocked()
	return h.prefs
}

// Publish transitions the hub state and notifies all connected SSE clients without blocking.
// Publish 切换状态并向所有已连接的 SSE 客户端非阻塞广播。
func (h *CompanionHub) Publish(state CompanionState, reason, toolName, detail string) StateEvent {
	return h.PublishWithAsk(state, reason, toolName, detail, "", nil)
}

// PublishWithAsk transitions state with optional interactive question & choices for the pet speech bubble.
// PublishWithAsk 切换状态，并可选附带供桌宠气泡展示的提问与候选项。
func (h *CompanionHub) PublishWithAsk(state CompanionState, reason, toolName, detail, question string, options []string) StateEvent {
	h.mu.Lock()
	if h.doneTimer != nil {
		h.doneTimer.Stop()
		h.doneTimer = nil
	}
	if h.pendingDoneTimer != nil {
		h.pendingDoneTimer.Stop()
		h.pendingDoneTimer = nil
	}
	ev := StateEvent{
		Seq:       h.current.Seq + 1,
		State:     state,
		Reason:    reason,
		ToolName:  toolName,
		Detail:    detail,
		Question:  question,
		Options:   options,
		Timestamp: time.Now().UnixMilli(),
	}
	h.current = ev
	h.history = append(h.history, ev)
	if len(h.history) > 30 {
		h.history = h.history[len(h.history)-30:]
	}
	if state == StateDone && h.doneSettleIn > 0 {
		seqAtDone := ev.Seq
		h.doneTimer = time.AfterFunc(h.doneSettleIn, func() {
			h.settleDoneToIdle(seqAtDone)
		})
	}
	subs := make([]chan StateEvent, 0, len(h.subs))
	for ch := range h.subs {
		subs = append(subs, ch)
	}
	h.mu.Unlock()

	h.broadcast(subs, ev)
	return ev
}

func (h *CompanionHub) settleDoneToIdle(expectedSeq uint64) {
	h.mu.Lock()
	if h.current.Seq != expectedSeq || h.current.State != StateDone {
		h.mu.Unlock()
		return
	}
	ev := StateEvent{
		Seq:       h.current.Seq + 1,
		State:     StateIdle,
		Reason:    "done_settled",
		Detail:    "待机中",
		Timestamp: time.Now().UnixMilli(),
	}
	h.current = ev
	h.history = append(h.history, ev)
	if len(h.history) > 30 {
		h.history = h.history[len(h.history)-30:]
	}
	h.doneTimer = nil
	subs := make([]chan StateEvent, 0, len(h.subs))
	for ch := range h.subs {
		subs = append(subs, ch)
	}
	h.mu.Unlock()

	h.broadcast(subs, ev)
}

func (h *CompanionHub) broadcast(subs []chan StateEvent, ev StateEvent) {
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

// Subscribe registers a buffered SSE event channel and returns an unsubscribe function.
// Subscribe 注册一个带缓冲的 SSE 通道并返回取消订阅回调。
func (h *CompanionHub) Subscribe() (<-chan StateEvent, func()) {
	ch := make(chan StateEvent, 8)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
}

// ScanManifest dynamically discovers local video, anchor, and audio assets under pluginRoot/assets.
// ScanManifest 动态扫描 pluginRoot/assets 下可用的视频、锚点图与音频资源。
func (h *CompanionHub) ScanManifest(baseURL string) AssetManifest {
	m := AssetManifest{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Videos:  make(map[string]string),
		Anchors: make(map[string]string),
		Audio:   make(map[string]string),
	}
	assetsRoot := filepath.Join(h.pluginRoot, "assets")

	scanDir := func(sub string, exts []string, target map[string]string) {
		entries, err := os.ReadDir(filepath.Join(assetsRoot, sub))
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			lower := strings.ToLower(name)
			matched := false
			for _, ext := range exts {
				if strings.HasSuffix(lower, ext) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			key := strings.TrimSuffix(name, filepath.Ext(name))
			target[key] = m.BaseURL + "/assets/" + sub + "/" + name
		}
	}

	scanDir("video", []string{".mp4", ".webm"}, m.Videos)
	scanDir("anchors", []string{".jpg", ".jpeg", ".png", ".webp"}, m.Anchors)
	scanDir("audio", []string{".wav", ".mp3", ".ogg"}, m.Audio)
	return m
}

// HookPayload captures relevant camelCase fields from Antigravity lifecycle hook stdin JSON.
// HookPayload 提取 Antigravity 生命周期 Hook 标准输入中的关键 camelCase 字段。
type HookPayload struct {
	ConversationID     string `json:"conversationId"`
	HookEventName      string `json:"hookEventName"`
	TerminationReason  string `json:"terminationReason"`
	Error              string `json:"error"`
	FullyIdle          bool   `json:"fullyIdle"`
	ContinuationActive bool   `json:"continuationActive"`
	ToolCall           *struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args,omitempty"`
	} `json:"toolCall"`
}

// ExtractAskQuestion parses the first question and options from an ask_question tool call's arguments.
// ExtractAskQuestion 从 ask_question 工具参数中提取首个问题文本和可点选项。
func ExtractAskQuestion(payload HookPayload) (string, []string) {
	if payload.ToolCall == nil || len(payload.ToolCall.Args) == 0 {
		return "", nil
	}
	var args struct {
		Questions []struct {
			Question string   `json:"question"`
			Options  []string `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(payload.ToolCall.Args, &args) != nil || len(args.Questions) == 0 {
		return "", nil
	}
	q := truncateDetail(args.Questions[0].Question, 90)
	opts := make([]string, 0, len(args.Questions[0].Options))
	for _, o := range args.Questions[0].Options {
		if len(opts) >= 4 {
			break
		}
		opts = append(opts, truncateDetail(o, 42))
	}
	return q, opts
}

// MapHookToState translates a lifecycle hook event name and payload into a companion transition.
// MapHookToState 将生命周期 Hook 事件和负载映射为伴随窗状态迁移。
func MapHookToState(eventName string, payload HookPayload) (CompanionState, string, string, string, bool) {
	ev := eventName
	if ev == "" {
		ev = payload.HookEventName
	}
	toolName := ""
	if payload.ToolCall != nil {
		toolName = payload.ToolCall.Name
	}

	switch ev {
	case "SessionStart":
		return StateIdle, "session_start", "", "会话已就绪", true
	case "PreInvocation":
		return StateWorking, "thinking", "", "正在推演", true
	case "PreToolUse":
		if strings.EqualFold(toolName, "ask_question") {
			return StateAsking, "ask_question", toolName, "等你决定", true
		}
		return StateWorking, "tool_running", toolName, "执行 " + toolName, true
	case "PostToolUse":
		if strings.TrimSpace(payload.Error) != "" {
			return StateError, "tool_error", toolName, truncateDetail(payload.Error, 96), true
		}
		return StateWorking, "tool_ok", toolName, "", false
	case "Stop":
		if strings.TrimSpace(payload.Error) != "" || strings.EqualFold(payload.TerminationReason, "ERROR") {
			return StateError, "stop_error", "", truncateDetail(payload.Error, 96), true
		}
		if strings.EqualFold(payload.TerminationReason, "USER_CANCELED") {
			return StateIdle, "user_canceled", "", "已取消", true
		}
		// If background tasks or subagents are still running (fullyIdle == false), stay Working instead of prematurely saying Done!
		// 当存在后台任务或子代理仍在运行（fullyIdle == false）时，保持推演态而非误报本轮完成。
		if !payload.FullyIdle {
			return StateWorking, "background_running", "", "后台任务执行中…", true
		}
		return StateDone, "turn_complete", "", "本轮已完成", true
	default:
		return "", "", "", "", false
	}
}

// ApplyHook processes a lifecycle hook with multi-conversation tracking and Done debouncing so
// mid-turn progress updates or subagent completions never trigger a premature "Done" animation.
// ApplyHook 结合多会话活跃跟踪与 1.8s 完成防抖处理 Hook，防止流式中途汇报或子代理收尾误触「做好啦」。
func (h *CompanionHub) ApplyHook(eventName string, payload HookPayload) (StateEvent, bool) {
	st, reason, toolName, detail, ok := MapHookToState(eventName, payload)
	if !ok {
		return h.Current(), false
	}

	convKey := strings.TrimSpace(payload.ConversationID)
	if convKey == "" {
		convKey = "_default"
	}

	switch st {
	case StateWorking:
		h.mu.Lock()
		h.activeConvs[convKey] = true
		if h.pendingDoneTimer != nil {
			h.pendingDoneTimer.Stop()
			h.pendingDoneTimer = nil
		}
		alreadyWorking := h.current.State == StateWorking && (reason == "thinking" || reason == "background_running")
		cur := h.current
		h.mu.Unlock()
		if alreadyWorking {
			return cur, false
		}
		return h.Publish(StateWorking, reason, toolName, detail), true

	case StateAsking:
		q, opts := ExtractAskQuestion(payload)
		return h.PublishWithAsk(StateAsking, reason, toolName, detail, q, opts), true

	case StateError:
		h.mu.Lock()
		delete(h.activeConvs, convKey)
		h.mu.Unlock()
		return h.Publish(StateError, reason, toolName, detail), true

	case StateIdle:
		h.mu.Lock()
		delete(h.activeConvs, convKey)
		h.mu.Unlock()
		return h.Publish(StateIdle, reason, toolName, detail), true

	case StateDone:
		h.mu.Lock()
		delete(h.activeConvs, convKey)
		stillActive := len(h.activeConvs) > 0
		if h.pendingDoneTimer != nil {
			h.pendingDoneTimer.Stop()
			h.pendingDoneTimer = nil
		}
		debounce := h.doneDebounceIn
		cur := h.current
		if stillActive {
			h.mu.Unlock()
			return cur, false
		}
		if debounce <= 0 {
			h.mu.Unlock()
			return h.Publish(StateDone, reason, toolName, detail), true
		}
		h.pendingDoneTimer = time.AfterFunc(debounce, func() {
			h.mu.RLock()
			busy := len(h.activeConvs) > 0 || h.current.State != StateWorking
			h.mu.RUnlock()
			if busy {
				return
			}
			h.Publish(StateDone, reason, toolName, detail)
		})
		h.mu.Unlock()
		return cur, false
	}

	return h.Publish(st, reason, toolName, detail), true
}

func truncateDetail(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max-1]) + "…"
}

// ParseState validates an externally supplied state string.
// ParseState 校验外部传入的状态字符串是否合法。
func ParseState(raw string) (CompanionState, bool) {
	switch CompanionState(strings.ToLower(strings.TrimSpace(raw))) {
	case StateIdle:
		return StateIdle, true
	case StateWorking:
		return StateWorking, true
	case StateAsking:
		return StateAsking, true
	case StateDone:
		return StateDone, true
	case StateError:
		return StateError, true
	default:
		return "", false
	}
}
