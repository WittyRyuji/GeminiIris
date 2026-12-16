package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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

// SessionNotice represents an unread per-conversation status item (asking, error, or done)
// shown on the pet's overhead badge and session inbox popover.
// SessionNotice 表示单个会话的未读状态条目（待拍板 / 报错 / 已完成），用于桌宠头顶徽章与会话列表弹窗。
type SessionNotice struct {
	ConversationID string         `json:"conversationId"`
	Title          string         `json:"title"`
	State          CompanionState `json:"state"` // "asking" | "error" | "done"
	Detail         string         `json:"detail,omitempty"`
	Question       string         `json:"question,omitempty"`
	Options        []string       `json:"options,omitempty"`
	UpdatedAt      int64          `json:"updatedAt"`
}

// StateEvent represents a broadcast state transition driven by lifecycle hooks or UI actions.
// StateEvent 表示由生命周期 Hook 或界面手动触发的状态变更事件。
type StateEvent struct {
	Seq            uint64          `json:"seq"`
	State          CompanionState  `json:"state"`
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

type sessionEntry struct {
	id                 string
	title              string
	titleAuthoritative bool // true only once resolved from pbtxt title or LS annotations.title
	state              CompanionState // live execution state
	unread             bool
	unreadState        CompanionState // orthogonal badge state ("error" | "asking" | "done"); only cleared on read/new user turn
	detail             string
	question           string
	options            []string
	updatedAt          int64
	resolving          bool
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
	mu                sync.RWMutex
	current           StateEvent
	history           []StateEvent
	doneTimer         *time.Timer
	pendingDoneTimers map[string]*time.Timer
	doneSettleIn      time.Duration
	doneDebounceIn    time.Duration
	staleWorkingTTL   time.Duration
	activeConvs       map[string]bool
	sessions          map[string]*sessionEntry
	lsAddr            string
	csrfToken         string
	appDataDir        string
	stopCh            chan struct{}
	stopOnce          sync.Once
	prefs             UserPrefs
	prefsPath         string
	pluginRoot        string
	subs              map[chan StateEvent]struct{}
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
		current:           initial,
		history:           []StateEvent{initial},
		doneSettleIn:      4800 * time.Millisecond,
		doneDebounceIn:    1800 * time.Millisecond,
		staleWorkingTTL:   6 * time.Minute,
		activeConvs:       make(map[string]bool),
		sessions:          make(map[string]*sessionEntry),
		pendingDoneTimers: make(map[string]*time.Timer),
		stopCh:            make(chan struct{}),
		appDataDir:        inferAntigravityAppDataDir(dataDir),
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

// Close stops background reconcilers and timers cleanly.
func (h *CompanionHub) Close() {
	h.stopOnce.Do(func() {
		close(h.stopCh)
	})
}

// SetAntigravityLS stores the loopback Antigravity Language Server address & CSRF token
// for title resolution and authoritative RUN_STATE_IDLE reconciliation.
func (h *CompanionHub) SetAntigravityLS(lsAddr, csrfToken string) {
	addr := strings.TrimSpace(lsAddr)
	token := strings.TrimSpace(csrfToken)
	if addr == "" || token == "" {
		return
	}
	lower := strings.ToLower(addr)
	if !strings.HasPrefix(lower, "localhost:") && !strings.HasPrefix(lower, "127.0.0.1:") {
		return
	}
	h.mu.Lock()
	h.lsAddr = addr
	h.csrfToken = token
	h.mu.Unlock()
}

// StartReconciler runs a lightweight 5-second watchdog while any conversation is marked active,
// querying Antigravity's authoritative ConversationService so a missed Stop hook (e.g. browser takeover
// or hard cancel) can NEVER leave Iris permanently stuck in Working.
func (h *CompanionHub) StartReconciler(interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	go func() {
		tk := time.NewTicker(interval)
		defer tk.Stop()
		for {
			select {
			case <-h.stopCh:
				return
			case <-tk.C:
				h.reconcileActiveSessionsOnce(4 * time.Second)
			}
		}
	}()
}

// localConversationLastWriteMs returns the latest mtime (UnixMilli) across Antigravity's local
// transcript and conversation DB files for convID, so long-running legitimate turns stay active
// while dead/timed-out/interrupted conversations without Stop hooks are detected even without LS creds.
func localConversationLastWriteMs(appDataDir, convID string) int64 {
	if appDataDir == "" || convID == "" || convID == "_default" || strings.ContainsAny(convID, `/\..`) {
		return 0
	}
	candidates := []string{
		filepath.Join(appDataDir, "brain", convID, ".system_generated", "logs", "transcript.jsonl"),
		filepath.Join(appDataDir, "conversations", convID+".db"),
		filepath.Join(appDataDir, "conversations", convID+".db-wal"),
	}
	var latest int64
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			if ms := st.ModTime().UnixMilli(); ms > latest {
				latest = ms
			}
		}
	}
	return latest
}

func (h *CompanionHub) reapStaleActiveSessionsOnce(nowMs int64) {
	h.mu.RLock()
	ttlMs := h.staleWorkingTTL.Milliseconds()
	appDir := h.appDataDir
	if ttlMs <= 0 || len(h.activeConvs) == 0 {
		h.mu.RUnlock()
		return
	}
	type cand struct {
		id        string
		updatedAt int64
	}
	cands := make([]cand, 0, len(h.activeConvs))
	for id := range h.activeConvs {
		var upd int64
		if s, ok := h.sessions[id]; ok {
			upd = s.updatedAt
		}
		cands = append(cands, cand{id: id, updatedAt: upd})
	}
	h.mu.RUnlock()

	var staleIDs []string
	for _, c := range cands {
		lastMs := c.updatedAt
		if fms := localConversationLastWriteMs(appDir, c.id); fms > lastMs {
			lastMs = fms
		}
		if lastMs > 0 && nowMs-lastMs >= ttlMs {
			staleIDs = append(staleIDs, c.id)
		}
	}
	if len(staleIDs) == 0 {
		return
	}

	h.mu.Lock()
	reapedAny := false
	for _, id := range staleIDs {
		if !h.activeConvs[id] {
			continue
		}
		// Re-check updatedAt under write lock in case a fresh hook just arrived.
		if s, ok := h.sessions[id]; ok && nowMs-s.updatedAt < ttlMs {
			continue
		}
		delete(h.activeConvs, id)
		h.cancelPendingDoneLocked(id)
		if s, ok := h.sessions[id]; ok && s.state == StateWorking {
			s.state = StateIdle
			s.detail = "待机中"
		}
		reapedAny = true
	}
	if !reapedAny {
		h.mu.Unlock()
		return
	}
	stillActive := len(h.activeConvs) > 0
	otherErr := h.firstUnreadByStateLocked(StateError)
	otherAsk := h.firstUnreadByStateLocked(StateAsking)
	h.mu.Unlock()

	if otherErr != nil {
		h.publishFull(StateError, "stale_reaped", "", otherErr.detail, "", nil, otherErr.id)
	} else if otherAsk != nil {
		h.publishFull(StateAsking, "stale_reaped", "", otherAsk.detail, otherAsk.question, otherAsk.options, otherAsk.id)
	} else if stillActive {
		h.publishFull(StateWorking, "stale_reaped", "", "正在推演", "", nil, "")
	} else {
		h.publishFull(StateIdle, "stale_reaped", "", "待机中", "", nil, "")
	}
}

func (h *CompanionHub) reconcileActiveSessionsOnce(grace time.Duration) {
	nowMs := time.Now().UnixMilli()
	graceMs := grace.Milliseconds()

	// 1. Local activity-aware TTL zombie reaper: works even when hooks lack ANTIGRAVITY_LS_ADDRESS.
	h.reapStaleActiveSessionsOnce(nowMs)

	// 2. Authoritative ConversationService RPC reconciliation when LS credentials are present.
	h.mu.RLock()
	addr, token := h.lsAddr, h.csrfToken
	if addr == "" || token == "" || len(h.activeConvs) == 0 {
		h.mu.RUnlock()
		return
	}
	var checkIDs []string
	for id := range h.activeConvs {
		if id == "" || id == "_default" {
			continue
		}
		if s, ok := h.sessions[id]; ok && nowMs-s.updatedAt < graceMs {
			continue
		}
		checkIDs = append(checkIDs, id)
	}
	h.mu.RUnlock()

	if len(checkIDs) == 0 {
		return
	}

	client := &http.Client{Timeout: 800 * time.Millisecond}
	for _, id := range checkIDs {
		reqBody, _ := json.Marshal(map[string]string{"conversationId": id})
		req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/product.v1.ConversationService/GetConversation", bytes.NewReader(reqBody))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connect-Protocol-Version", "1")
		req.Header.Set("x-antigravity-csrf-token", token)
		resp, err := client.Do(req)
		if err != nil || resp == nil {
			continue
		}
		statusCode := resp.StatusCode
		var parsed struct {
			Metadata struct {
				ParentConversationID string `json:"parentConversationId"`
			} `json:"metadata"`
			Annotations struct {
				Title string `json:"title"`
			} `json:"annotations"`
			State struct {
				Summary  string `json:"summary"`
				RunState string `json:"runState"`
			} `json:"state"`
		}
		okDecode := statusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&parsed) == nil
		_ = resp.Body.Close()

		// Reap deleted conversations (404) cleanly to Idle instead of leaking forever.
		if statusCode == http.StatusNotFound {
			h.mu.Lock()
			if h.activeConvs[id] {
				delete(h.activeConvs, id)
				h.cancelPendingDoneLocked(id)
				delete(h.sessions, id)
				stillActive := len(h.activeConvs) > 0
				otherErr := h.firstUnreadByStateLocked(StateError)
				otherAsk := h.firstUnreadByStateLocked(StateAsking)
				h.mu.Unlock()
				if otherErr != nil {
					h.publishFull(StateError, "reconciled_deleted", "", otherErr.detail, "", nil, otherErr.id)
				} else if otherAsk != nil {
					h.publishFull(StateAsking, "reconciled_deleted", "", otherAsk.detail, otherAsk.question, otherAsk.options, otherAsk.id)
				} else if !stillActive {
					h.publishFull(StateIdle, "reconciled_deleted", "", "待机中", "", nil, "")
				}
			} else {
				h.mu.Unlock()
			}
			continue
		}
		if !okDecode {
			continue
		}

		// Update cached title opportunistically; prefer authoritative annotations.title over summary fallback.
		authTitle := strings.TrimSpace(parsed.Annotations.Title)
		resolvedTitle := authTitle
		isAuth := authTitle != ""
		if resolvedTitle == "" {
			resolvedTitle = strings.TrimSpace(parsed.State.Summary)
		}
		if resolvedTitle != "" {
			resolvedTitle = truncateDetail(resolvedTitle, 28)
		}

		if parsed.State.RunState == "RUN_STATE_RUNNING" || parsed.State.RunState == "" {
			if resolvedTitle != "" {
				h.mu.Lock()
				if s, ok := h.sessions[id]; ok && (isAuth || !s.titleAuthoritative) {
					s.title = resolvedTitle
					if isAuth {
						s.titleAuthoritative = true
					}
				}
				h.mu.Unlock()
			}
			continue
		}

		// Authoritatively idle! Reap from activeConvs.
		isSubagent := strings.TrimSpace(parsed.Metadata.ParentConversationID) != ""
		h.mu.Lock()
		if !h.activeConvs[id] {
			h.mu.Unlock()
			continue
		}
		delete(h.activeConvs, id)
		h.cancelPendingDoneLocked(id)
		s := h.ensureSessionLocked(id)
		if resolvedTitle != "" && (isAuth || !s.titleAuthoritative) {
			s.title = resolvedTitle
			if isAuth {
				s.titleAuthoritative = true
			}
		}
		if isSubagent {
			// Subagents never spawn standalone unread badges.
			delete(h.sessions, id)
		} else {
			s.state = StateDone
			s.unread = true
			if sessionStatePriority(StateDone) >= sessionStatePriority(s.unreadState) {
				s.unreadState = StateDone
			}
			s.detail = "本轮已完成"
			s.updatedAt = time.Now().UnixMilli()
		}
		title := s.title
		stillActive := len(h.activeConvs) > 0
		otherErr := h.firstUnreadByStateLocked(StateError)
		otherAsk := h.firstUnreadByStateLocked(StateAsking)
		h.mu.Unlock()

		if otherErr != nil {
			if !isSubagent {
				h.publishFull(StateError, "session_done_bg", "", title+" 已完成", "", nil, id)
			}
		} else if otherAsk != nil {
			if !isSubagent {
				h.publishFull(StateAsking, "session_done_bg", "", title+" 已完成", otherAsk.question, otherAsk.options, id)
			}
		} else if stillActive {
			if !isSubagent {
				h.publishFull(StateWorking, "session_done_bg", "", title+" 已完成", "", nil, id)
			}
		} else if isSubagent {
			h.publishFull(StateIdle, "reconciled_idle", "", "待机中", "", nil, "")
		} else {
			h.publishFull(StateDone, "turn_complete_reconciled", "", "本轮已完成", "", nil, id)
		}
	}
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

func sessionStatePriority(st CompanionState) int {
	switch st {
	case StateError:
		return 3
	case StateAsking:
		return 2
	case StateDone:
		return 1
	default:
		return 0
	}
}

func inferAntigravityAppDataDir(dataDir string) string {
	if dataDir != "" {
		// Standard PLUGIN_DATA is ~/.gemini/antigravity/plugin_data/iris-companion
		parent := filepath.Dir(filepath.Dir(filepath.Clean(dataDir)))
		if st, err := os.Stat(filepath.Join(parent, "annotations")); err == nil && st.IsDir() {
			return parent
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cand := filepath.Join(home, ".gemini", "antigravity")
		if st, err := os.Stat(filepath.Join(cand, "annotations")); err == nil && st.IsDir() {
			return cand
		}
	}
	return ""
}

func inferAppDataFromTranscript(transcriptPath string) string {
	if transcriptPath == "" {
		return ""
	}
	p := filepath.Clean(transcriptPath)
	// Walk up until we see a sibling "annotations" directory (max 6 levels).
	for i := 0; i < 6; i++ {
		if st, err := os.Stat(filepath.Join(p, "annotations")); err == nil && st.IsDir() {
			return p
		}
		next := filepath.Dir(p)
		if next == p {
			break
		}
		p = next
	}
	return ""
}

// parsePbtxtTitle extracts and unescapes `title:"..."` from an Antigravity annotation .pbtxt file.
// Handles both raw UTF-8 and protobuf text-format octal byte escapes (e.g. \345\257\271).
func parsePbtxtTitle(raw string) string {
	idx := strings.Index(raw, `title:`)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimLeft(raw[idx+len("title:"):], " \t")
	if len(rest) == 0 || rest[0] != '"' {
		return ""
	}
	var out []byte
	for i := 1; i < len(rest); i++ {
		c := rest[i]
		if c == '"' {
			return strings.TrimSpace(string(out))
		}
		if c == '\\' && i+1 < len(rest) {
			n := rest[i+1]
			switch {
			case n >= '0' && n <= '7':
				// Up to 3 octal digits representing one raw UTF-8 byte.
				end := i + 2
				for end < len(rest) && end < i+4 && rest[end] >= '0' && rest[end] <= '7' {
					end++
				}
				if v, err := strconv.ParseUint(rest[i+1:end], 8, 8); err == nil {
					out = append(out, byte(v))
				}
				i = end - 1
			case n == 'x' && i+3 < len(rest):
				if v, err := strconv.ParseUint(rest[i+2:i+4], 16, 8); err == nil {
					out = append(out, byte(v))
				}
				i += 3
			case n == 'u' && i+5 < len(rest):
				if v, err := strconv.ParseUint(rest[i+2:i+6], 16, 32); err == nil {
					out = append(out, []byte(string(rune(v)))...)
				}
				i += 5
			case n == 'n':
				out = append(out, ' ')
				i++
			case n == 't':
				out = append(out, ' ')
				i++
			default:
				out = append(out, n)
				i++
			}
			continue
		}
		out = append(out, c)
	}
	return ""
}

func readConversationTitleFromPbtxt(appDataDir, convID string) string {
	if appDataDir == "" || convID == "" || convID == "_default" {
		return ""
	}
	if strings.ContainsAny(convID, `/\..`) {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(appDataDir, "annotations", convID+".pbtxt"))
	if err != nil {
		return ""
	}
	t := parsePbtxtTitle(string(raw))
	if t == "" {
		return ""
	}
	return truncateDetail(t, 28)
}

func defaultSessionTitle(convID string) string {
	return "新对话"
}

func isPlaceholderTitle(t string) bool {
	t = strings.TrimSpace(t)
	return t == "" || t == "新对话" || t == "当前对话" || strings.HasPrefix(t, "对话 #")
}

func (h *CompanionHub) refreshSessionTitleLocked(s *sessionEntry, payload HookPayload) {
	if s == nil {
		return
	}
	appDir := h.appDataDir
	if payload.TranscriptPath != "" {
		if d := inferAppDataFromTranscript(payload.TranscriptPath); d != "" {
			appDir = d
			h.appDataDir = d
		}
	}
	// 1. Authoritative local Antigravity annotation title (instant <0.1ms, works even in Hooks without LS env!).
	if t := readConversationTitleFromPbtxt(appDir, s.id); t != "" {
		s.title = t
		s.titleAuthoritative = true
		return
	}
	if s.titleAuthoritative || !isPlaceholderTitle(s.title) {
		return
	}
	// 2. Fallback: first 18 chars of user's latest prompt in this conversation.
	if prompt := strings.TrimSpace(payload.LastUserInput); prompt != "" {
		s.title = truncateDetail(prompt, 18)
		return
	}
	// 3. Fallback: workspace folder name.
	if len(payload.WorkspacePaths) > 0 && strings.TrimSpace(payload.WorkspacePaths[0]) != "" {
		base := filepath.Base(strings.TrimRight(payload.WorkspacePaths[0], `/\`))
		if base != "" && base != "." {
			s.title = truncateDetail(base, 24)
		}
	}
}

func (h *CompanionHub) ensureSessionLocked(convID string) *sessionEntry {
	if s, ok := h.sessions[convID]; ok {
		return s
	}
	s := &sessionEntry{
		id:        convID,
		title:     defaultSessionTitle(convID),
		state:     StateIdle,
		updatedAt: time.Now().UnixMilli(),
	}
	h.sessions[convID] = s
	// Prune oldest read/idle sessions if map grows large.
	if len(h.sessions) > 24 {
		var oldestKey string
		var oldestTs int64 = 1<<62 - 1
		for k, v := range h.sessions {
			if k == convID || v.unread || h.activeConvs[k] {
				continue
			}
			if v.updatedAt < oldestTs {
				oldestTs = v.updatedAt
				oldestKey = k
			}
		}
		if oldestKey != "" {
			delete(h.sessions, oldestKey)
		}
	}
	return s
}

func (h *CompanionHub) unreadSnapshotLocked() []SessionNotice {
	var out []SessionNotice
	for _, s := range h.sessions {
		if !s.unread {
			continue
		}
		badgeSt := s.unreadState
		if badgeSt == "" {
			badgeSt = s.state
		}
		if badgeSt != StateAsking && badgeSt != StateError && badgeSt != StateDone {
			continue
		}
		title := strings.TrimSpace(s.title)
		if title == "" {
			title = defaultSessionTitle(s.id)
		}
		out = append(out, SessionNotice{
			ConversationID: s.id,
			Title:          title,
			State:          badgeSt,
			Detail:         s.detail,
			Question:       s.question,
			Options:        append([]string(nil), s.options...),
			UpdatedAt:      s.updatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		pi, pj := sessionStatePriority(out[i].State), sessionStatePriority(out[j].State)
		if pi != pj {
			return pi > pj
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

func (h *CompanionHub) firstUnreadByStateLocked(want CompanionState) *sessionEntry {
	var best *sessionEntry
	for _, s := range h.sessions {
		badgeSt := s.unreadState
		if badgeSt == "" {
			badgeSt = s.state
		}
		if !s.unread || badgeSt != want {
			continue
		}
		if best == nil || s.updatedAt > best.updatedAt {
			best = s
		}
	}
	return best
}

func (h *CompanionHub) cancelPendingDoneLocked(convKey string) {
	if convKey == "" {
		for k, t := range h.pendingDoneTimers {
			t.Stop()
			delete(h.pendingDoneTimers, k)
		}
		return
	}
	if t, ok := h.pendingDoneTimers[convKey]; ok {
		t.Stop()
		delete(h.pendingDoneTimers, convKey)
	}
}

// Publish transitions the hub state and notifies all connected SSE clients without blocking.
// Publish 切换状态并向所有已连接的 SSE 客户端非阻塞广播。
func (h *CompanionHub) Publish(state CompanionState, reason, toolName, detail string) StateEvent {
	return h.publishFull(state, reason, toolName, detail, "", nil, "")
}

// PublishWithAsk transitions state with optional interactive question & choices for the pet speech bubble.
// PublishWithAsk 切换状态，并可选附带供桌宠气泡展示的提问与候选项。
func (h *CompanionHub) PublishWithAsk(state CompanionState, reason, toolName, detail, question string, options []string) StateEvent {
	return h.publishFull(state, reason, toolName, detail, question, options, "")
}

func (h *CompanionHub) publishFull(state CompanionState, reason, toolName, detail, question string, options []string, convID string) StateEvent {
	h.mu.Lock()
	if h.doneTimer != nil {
		h.doneTimer.Stop()
		h.doneTimer = nil
	}
	// Never cancel other conversations' pending Done debounce timers here!
	if convID != "" && state == StateWorking {
		h.cancelPendingDoneLocked(convID)
	}
	ev := StateEvent{
		Seq:            h.current.Seq + 1,
		State:          state,
		Reason:         reason,
		ToolName:       toolName,
		Detail:         detail,
		Question:       question,
		Options:        append([]string(nil), options...),
		ConversationID: convID,
		ActiveCount:    len(h.activeConvs),
		Unread:         h.unreadSnapshotLocked(),
		Timestamp:      time.Now().UnixMilli(),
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
		Seq:         h.current.Seq + 1,
		State:       StateIdle,
		Reason:      "done_settled",
		Detail:      "待机中",
		ActiveCount: len(h.activeConvs),
		Unread:      h.unreadSnapshotLocked(),
		Timestamp:   time.Now().UnixMilli(),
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

// MarkRead clears unread status for one conversation (or all conversations when convID is empty)
// and re-evaluates the aggregate display state cleanly.
// MarkRead 将指定会话（或传空时全部会话）标记为已读，并平滑重新计算全局展示状态。
func (h *CompanionHub) MarkRead(convID string) StateEvent {
	id := strings.TrimSpace(convID)
	h.mu.Lock()
	if id == "" {
		for _, s := range h.sessions {
			s.unread = false
			s.unreadState = ""
			if s.state == StateAsking || s.state == StateError || s.state == StateDone {
				s.state = StateIdle
			}
		}
	} else if s, ok := h.sessions[id]; ok {
		s.unread = false
		s.unreadState = ""
		if s.state == StateAsking || s.state == StateError || s.state == StateDone {
			s.state = StateIdle
		}
	}

	nextState := h.current.State
	nextReason := "session_read"
	nextDetail := h.current.Detail
	nextQ := ""
	var nextOpts []string
	nextConv := id

	if errEntry := h.firstUnreadByStateLocked(StateError); errEntry != nil {
		nextState = StateError
		nextDetail = errEntry.detail
		nextConv = errEntry.id
	} else if ask := h.firstUnreadByStateLocked(StateAsking); ask != nil {
		nextState = StateAsking
		nextDetail = ask.detail
		nextQ = ask.question
		nextOpts = ask.options
		nextConv = ask.id
	} else if len(h.activeConvs) > 0 {
		nextState = StateWorking
		nextDetail = "正在推演"
	} else if h.current.State == StateAsking || h.current.State == StateError {
		nextState = StateIdle
		nextDetail = "待机中"
	}
	h.mu.Unlock()

	return h.publishFull(nextState, nextReason, "", nextDetail, nextQ, nextOpts, nextConv)
}

// ResolveConversationTitleAsync queries the local Antigravity ConversationService (loopback only)
// once per unknown conversation ID to replace the fallback short ID with the real conversation title.
// ResolveConversationTitleAsync 异步查询本机 Antigravity ConversationService 获取真实会话标题并缓存。
func (h *CompanionHub) ResolveConversationTitleAsync(convID, lsAddr, csrfToken string) {
	id := strings.TrimSpace(convID)
	addr := strings.TrimSpace(lsAddr)
	token := strings.TrimSpace(csrfToken)
	if id == "" || id == "_default" || addr == "" || token == "" {
		return
	}
	lowerAddr := strings.ToLower(addr)
	if !strings.HasPrefix(lowerAddr, "localhost:") && !strings.HasPrefix(lowerAddr, "127.0.0.1:") {
		return
	}
	h.mu.Lock()
	s := h.ensureSessionLocked(id)
	if s.resolving || s.titleAuthoritative {
		h.mu.Unlock()
		return
	}
	s.resolving = true
	h.mu.Unlock()

	go func() {
		defer func() {
			h.mu.Lock()
			if cur, ok := h.sessions[id]; ok {
				cur.resolving = false
			}
			h.mu.Unlock()
		}()
		reqBody, _ := json.Marshal(map[string]string{"conversationId": id})
		req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/product.v1.ConversationService/GetConversation", bytes.NewReader(reqBody))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connect-Protocol-Version", "1")
		req.Header.Set("x-antigravity-csrf-token", token)
		client := &http.Client{Timeout: 800 * time.Millisecond}
		resp, err := client.Do(req)
		if err != nil || resp == nil {
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return
		}
		var parsed struct {
			Annotations struct {
				Title string `json:"title"`
			} `json:"annotations"`
			State struct {
				Summary string `json:"summary"`
			} `json:"state"`
		}
		if json.NewDecoder(resp.Body).Decode(&parsed) != nil {
			return
		}
		authTitle := strings.TrimSpace(parsed.Annotations.Title)
		title := authTitle
		isAuth := authTitle != ""
		if title == "" {
			title = strings.TrimSpace(parsed.State.Summary)
		}
		if title == "" {
			return
		}
		title = truncateDetail(title, 28)

		h.mu.Lock()
		cur, ok := h.sessions[id]
		if !ok || (!isAuth && cur.titleAuthoritative) {
			h.mu.Unlock()
			return
		}
		changedTitle := cur.title != title
		cur.title = title
		if isAuth {
			cur.titleAuthoritative = true
		}
		if !changedTitle {
			h.mu.Unlock()
			return
		}
		isUnread := cur.unread
		curEv := h.current
		h.mu.Unlock()

		if isUnread {
			h.publishFull(curEv.State, "session_title_updated", curEv.ToolName, curEv.Detail, curEv.Question, curEv.Options, id)
		}
	}()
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
	ConversationID     string   `json:"conversationId"`
	RootConversationID string   `json:"rootConversationId"`
	HookEventName      string   `json:"hookEventName"`
	TranscriptPath     string   `json:"transcriptPath"`
	LastUserInput      string   `json:"lastUserInput"`
	WorkspacePaths     []string `json:"workspacePaths"`
	TerminationReason  string   `json:"terminationReason"`
	Error              string   `json:"error"`
	FullyIdle          bool     `json:"fullyIdle"`
	ContinuationActive bool     `json:"continuationActive"`
	ToolCall           *struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args,omitempty"`
	} `json:"toolCall"`
}

// canonicalConvKey rolls child subagent hooks up under their top-level rootConversationId so
// paused/taken-over subagents can never leave orphan zombie entries in activeConvs.
func canonicalConvKey(payload HookPayload) (convKey string, isSubagent bool) {
	conv := strings.TrimSpace(payload.ConversationID)
	root := strings.TrimSpace(payload.RootConversationID)
	if root != "" {
		return root, (conv != "" && conv != root)
	}
	if conv != "" {
		return conv, false
	}
	return "_default", false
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
		upperReason := strings.ToUpper(strings.TrimSpace(payload.TerminationReason))
		if strings.Contains(upperReason, "CANCEL") || strings.Contains(upperReason, "ABORT") || strings.Contains(upperReason, "INTERRUPT") {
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

	convKey, isSubagent := canonicalConvKey(payload)

	// Subagent Stop/Idle/Error hooks must NEVER prematurely mark or clear the parent conversation!
	if isSubagent && (st == StateDone || st == StateIdle || st == StateError) {
		return h.Current(), false
	}

	switch st {
	case StateWorking:
		h.mu.Lock()
		h.activeConvs[convKey] = true
		h.cancelPendingDoneLocked(convKey)
		s := h.ensureSessionLocked(convKey)
		h.refreshSessionTitleLocked(s, payload)
		wasUnread := s.unread
		s.state = StateWorking
		// Only auto-clear THIS conversation's unread badge when the user starts a fresh top-level turn
		// (PreInvocation, not subagent wakeups or background_running); NEVER touch other conversations' badges!
		if !isSubagent && reason == "thinking" {
			s.unread = false
			s.unreadState = ""
		}
		s.detail = detail
		s.question = ""
		s.options = nil
		s.updatedAt = time.Now().UnixMilli()

		// Strict multi-session priority: Error > Ask > Working > Done.
		// Never let a background Working event clobber an unread Error or Asking session!
		otherErr := h.firstUnreadByStateLocked(StateError)
		otherAsk := h.firstUnreadByStateLocked(StateAsking)
		alreadyWorking := h.current.State == StateWorking && (reason == "thinking" || reason == "background_running")
		cur := h.current
		h.mu.Unlock()
		if otherErr != nil {
			if wasUnread && !s.unread {
				return h.publishFull(StateError, "session_active_bg", "", otherErr.detail, "", nil, otherErr.id), true
			}
			return cur, false
		}
		if otherAsk != nil {
			if wasUnread && !s.unread {
				return h.publishFull(StateAsking, "session_active_bg", "", otherAsk.detail, otherAsk.question, otherAsk.options, otherAsk.id), true
			}
			return cur, false
		}
		if alreadyWorking && !(wasUnread && !s.unread) {
			return cur, false
		}
		return h.publishFull(StateWorking, reason, toolName, detail, "", nil, convKey), true

	case StateAsking:
		q, opts := ExtractAskQuestion(payload)
		h.mu.Lock()
		delete(h.activeConvs, convKey)
		h.cancelPendingDoneLocked(convKey)
		s := h.ensureSessionLocked(convKey)
		h.refreshSessionTitleLocked(s, payload)
		s.state = StateAsking
		s.unread = true
		s.unreadState = StateAsking
		s.detail = detail
		s.question = q
		s.options = append([]string(nil), opts...)
		s.updatedAt = time.Now().UnixMilli()
		title := s.title
		otherErr := h.firstUnreadByStateLocked(StateError)
		h.mu.Unlock()
		if otherErr != nil {
			// Error > Ask: keep Error display state, play Asking background cue & update unread badge.
			return h.publishFull(StateError, "session_asking_bg", toolName, title+" 等你拍板", q, opts, convKey), true
		}
		return h.publishFull(StateAsking, reason, toolName, detail, q, opts, convKey), true

	case StateError:
		// Highest priority: Error overrides Ask, Working, Done, and Idle!
		h.mu.Lock()
		delete(h.activeConvs, convKey)
		h.cancelPendingDoneLocked(convKey)
		s := h.ensureSessionLocked(convKey)
		h.refreshSessionTitleLocked(s, payload)
		s.state = StateError
		s.unread = true
		s.unreadState = StateError
		s.detail = detail
		s.updatedAt = time.Now().UnixMilli()
		h.mu.Unlock()
		return h.publishFull(StateError, reason, toolName, detail, "", nil, convKey), true

	case StateIdle:
		h.mu.Lock()
		delete(h.activeConvs, convKey)
		h.cancelPendingDoneLocked(convKey)
		s := h.ensureSessionLocked(convKey)
		s.state = StateIdle
		// Only clear unread if this conversation explicitly canceled; never touch other conversations!
		if reason == "user_canceled" {
			s.unread = false
			s.unreadState = ""
		}
		s.updatedAt = time.Now().UnixMilli()
		stillActive := len(h.activeConvs) > 0
		otherErr := h.firstUnreadByStateLocked(StateError)
		otherAsk := h.firstUnreadByStateLocked(StateAsking)
		h.mu.Unlock()
		if otherErr != nil {
			return h.publishFull(StateError, "session_idle_bg", "", otherErr.detail, "", nil, otherErr.id), true
		}
		if otherAsk != nil {
			return h.publishFull(StateAsking, "session_idle_bg", "", otherAsk.detail, otherAsk.question, otherAsk.options, otherAsk.id), true
		}
		if stillActive {
			return h.publishFull(StateWorking, "session_idle_bg", "", "仍有会话执行中", "", nil, convKey), true
		}
		return h.publishFull(StateIdle, reason, toolName, detail, "", nil, convKey), true

	case StateDone:
		h.mu.Lock()
		delete(h.activeConvs, convKey)
		h.cancelPendingDoneLocked(convKey)
		debounce := h.doneDebounceIn
		cur := h.current
		completeSession := func() StateEvent {
			h.mu.Lock()
			if h.activeConvs[convKey] {
				c := h.current
				h.mu.Unlock()
				return c
			}
			delete(h.pendingDoneTimers, convKey)
			s := h.ensureSessionLocked(convKey)
			h.refreshSessionTitleLocked(s, payload)
			s.state = StateDone
			s.unread = true
			s.unreadState = StateDone
			s.detail = detail
			s.updatedAt = time.Now().UnixMilli()
			title := s.title
			stillActive := len(h.activeConvs) > 0
			otherErr := h.firstUnreadByStateLocked(StateError)
			otherAsk := h.firstUnreadByStateLocked(StateAsking)
			h.mu.Unlock()

			if otherErr != nil {
				return h.publishFull(StateError, "session_done_bg", "", title+" 已完成", "", nil, convKey)
			}
			if otherAsk != nil {
				return h.publishFull(StateAsking, "session_done_bg", "", title+" 已完成", otherAsk.question, otherAsk.options, convKey)
			}
			if stillActive {
				return h.publishFull(StateWorking, "session_done_bg", "", title+" 已完成", "", nil, convKey)
			}
			return h.publishFull(StateDone, reason, toolName, detail, "", nil, convKey)
		}
		if debounce <= 0 {
			h.mu.Unlock()
			return completeSession(), true
		}
		h.pendingDoneTimers[convKey] = time.AfterFunc(debounce, func() {
			completeSession()
		})
		h.mu.Unlock()
		return cur, false
	}

	return h.publishFull(st, reason, toolName, detail, "", nil, convKey), true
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
