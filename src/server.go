package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const preferredLoopbackAddr = "127.0.0.1:47921"

// ServerInfo is written atomically to PLUGIN_DATA/server.json so short-lived hook CLIs can locate the server.
// ServerInfo 会原子写入 PLUGIN_DATA/server.json，供短生命周期 Hook CLI 定位本地回环服务。
type ServerInfo struct {
	Addr  string `json:"addr"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

// LocalServer serves companion SSE streams, hook notifications, desktop pet controls, and local media assets.
// LocalServer 通过本地回环 HTTP 提供伴随窗 SSE 事件流、Hook 推送、桌宠窗口控制与本地媒体服务。
type LocalServer struct {
	hub        *CompanionHub
	pet        *PetWindow
	pluginRoot string
	dataDir    string
	info       ServerInfo
	listener   net.Listener
	httpSrv    *http.Server
}

// StartLocalServer binds preferred loopback port (falling back to :0), writes server.json, and serves HTTP.
// StartLocalServer 优先绑定固定回环端口（被占则回退随机端口），写入 server.json 并启动 HTTP 服务。
func StartLocalServer(hub *CompanionHub, pluginRoot, dataDir string) (*LocalServer, error) {
	return startLocalServerWithAddr(hub, pluginRoot, dataDir, preferredLoopbackAddr)
}

func startLocalServerWithAddr(hub *CompanionHub, pluginRoot, dataDir, addr string) (*LocalServer, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil && addr != "127.0.0.1:0" {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return nil, fmt.Errorf("listen loopback: %w", err)
	}
	token, err := randomHex(16)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	ls := &LocalServer{
		hub:        hub,
		pet:        NewPetWindow(pluginRoot, dataDir),
		pluginRoot: pluginRoot,
		dataDir:    dataDir,
		info: ServerInfo{
			Addr:  ln.Addr().String(),
			Token: token,
			PID:   os.Getpid(),
		},
		listener: ln,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", ls.handleHealth)
	mux.HandleFunc("/state", ls.handleState)
	mux.HandleFunc("/history", ls.handleHistory)
	mux.HandleFunc("/prefs", ls.handlePrefs)
	mux.HandleFunc("/manifest", ls.handleManifest)
	mux.HandleFunc("/events", ls.handleSSE)
	mux.HandleFunc("/hook", ls.handleHook)
	mux.HandleFunc("/sessions/read", ls.handleSessionsRead)
	mux.HandleFunc("/pet", ls.handlePetHTML)
	mux.HandleFunc("/pet/open", ls.handlePetOpen)
	mux.HandleFunc("/pet/drag", ls.handlePetDrag)
	mux.HandleFunc("/pet/size", ls.handlePetSize)
	mux.HandleFunc("/pet/pin", ls.handlePetPin)
	mux.HandleFunc("/pet/close", ls.handlePetClose)
	mux.HandleFunc("/assets/", ls.handleAssets)

	ls.httpSrv = &http.Server{
		Handler:           withCORS(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := ls.writeServerInfo(); err != nil {
		_ = ln.Close()
		return nil, err
	}
	hub.StartReconciler(5 * time.Second)
	go func() {
		_ = ls.httpSrv.Serve(ln)
	}()
	return ls, nil
}

// Origin returns the bare http://127.0.0.1:<port> origin for MCP App CSP allowlisting.
// Origin 返回供 MCP App CSP 放行的裸 http://127.0.0.1:<port> 源地址。
func (ls *LocalServer) Origin() string {
	return "http://" + ls.info.Addr
}

// OpenPet opens or focuses the native floating desktop pet window.
// OpenPet 启动或聚焦原生桌面悬浮桌宠窗口。
func (ls *LocalServer) OpenPet() error {
	return ls.pet.Open(ls.Origin())
}

// Close shuts down the HTTP server and removes server.json if owned by this process.
// Close 关闭本地 HTTP 服务并清理归属本进程的 server.json。
func (ls *LocalServer) Close() {
	ls.hub.Close()
	_ = ls.httpSrv.Close()
	if ls.dataDir != "" {
		infoPath := filepath.Join(ls.dataDir, "server.json")
		if raw, err := os.ReadFile(infoPath); err == nil {
			var cur ServerInfo
			if json.Unmarshal(raw, &cur) == nil && cur.PID == os.Getpid() {
				_ = os.Remove(infoPath)
			}
		}
	}
}

func (ls *LocalServer) writeServerInfo() error {
	if ls.dataDir == "" {
		return nil
	}
	if err := os.MkdirAll(ls.dataDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(ls.info, "", "  ")
	if err != nil {
		return err
	}
	dst := filepath.Join(ls.dataDir, "server.json")
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Iris-Token")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (ls *LocalServer) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pid": ls.info.PID, "addr": ls.info.Addr})
}

func (ls *LocalServer) handleHistory(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"history": ls.hub.History()})
}

func (ls *LocalServer) handlePrefs(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		cur := ls.hub.Prefs()
		var req struct {
			AudioEnabled   *bool    `json:"audioEnabled"`
			WhisperEnabled *bool    `json:"whisperEnabled"`
			Volume         *float64 `json:"volume"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
			return
		}
		if req.AudioEnabled != nil {
			cur.AudioEnabled = *req.AudioEnabled
		}
		if req.WhisperEnabled != nil {
			cur.WhisperEnabled = *req.WhisperEnabled
		}
		if req.Volume != nil {
			cur.Volume = *req.Volume
		}
		saved := ls.hub.SetPrefs(cur)
		writeJSON(w, http.StatusOK, map[string]any{"prefs": saved})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"prefs": ls.hub.Prefs()})
}

func (ls *LocalServer) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var req struct {
			State  string `json:"state"`
			Reason string `json:"reason"`
			Detail string `json:"detail"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
			return
		}
		st, ok := ParseState(req.State)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid state"})
			return
		}
		ev := ls.hub.Publish(st, req.Reason, "", req.Detail)
		writeJSON(w, http.StatusOK, ev)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"serverOrigin": ls.Origin(),
		"event":        ls.hub.Current(),
		"prefs":        ls.hub.Prefs(),
		"manifest":     ls.hub.ScanManifest(ls.Origin()),
		"pinned":       ls.pet.Pinned(),
	})
}

func (ls *LocalServer) handleManifest(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, ls.hub.ScanManifest(ls.Origin()))
}

func (ls *LocalServer) handleHook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("X-Iris-Token") != ls.info.Token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var req struct {
		Event     string      `json:"event"`
		Payload   HookPayload `json:"payload"`
		LSAddr    string      `json:"lsAddr,omitempty"`
		CSRFToken string      `json:"csrfToken,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid payload"})
		return
	}
	if req.LSAddr != "" && req.CSRFToken != "" {
		ls.hub.SetAntigravityLS(req.LSAddr, req.CSRFToken)
		targetConv, _ := canonicalConvKey(req.Payload)
		if targetConv != "" && targetConv != "_default" {
			ls.hub.ResolveConversationTitleAsync(targetConv, req.LSAddr, req.CSRFToken)
		}
	}
	ev, changed := ls.hub.ApplyHook(req.Event, req.Payload)
	if !changed {
		writeJSON(w, http.StatusOK, map[string]any{"ignored": true, "state": ev.State})
		return
	}
	writeJSON(w, http.StatusOK, ev)
}

func (ls *LocalServer) handleSessionsRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ConversationID string `json:"conversationId"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req)
	ev := ls.hub.MarkRead(req.ConversationID)
	writeJSON(w, http.StatusOK, ev)
}

func (ls *LocalServer) handlePetHTML(w http.ResponseWriter, _ *http.Request) {
	htmlPath := os.Getenv("IRIS_APP_HTML")
	if htmlPath == "" {
		htmlPath = filepath.Join(ls.pluginRoot, "assets", "companion.html")
	}
	raw, err := os.ReadFile(htmlPath)
	if err != nil {
		http.Error(w, "companion.html missing", http.StatusInternalServerError)
		return
	}
	// Give standalone pet window a unique title so Win32 EnumWindows locates it cleanly.
	// 为独立桌宠窗口注入唯一标题，确保 Win32 EnumWindows 精确锁定该窗口。
	page := strings.Replace(string(raw), "<title>Iris Companion</title>", "<title>Iris Desktop Pet</title>", 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(page))
}

func (ls *LocalServer) handlePetOpen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := ls.OpenPet(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": ls.Origin() + "/pet"})
}

func (ls *LocalServer) handlePetDrag(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": ls.pet.StartDrag()})
}

func (ls *LocalServer) handlePetSize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	preset := r.URL.Query().Get("preset")
	width, height, ok := ls.pet.SetSize(preset)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "width": width, "height": height})
}

func (ls *LocalServer) handlePetPin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pinned": ls.pet.TogglePin()})
}

func (ls *LocalServer) handlePetClose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ls.pet.Close()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (ls *LocalServer) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := ls.hub.Subscribe()
	defer unsub()

	sendEvent := func(ev StateEvent) {
		raw, err := json.Marshal(ev)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "event: state\ndata: %s\n\n", raw)
		flusher.Flush()
	}

	sendEvent(ls.hub.Current())

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			sendEvent(ev)
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (ls *LocalServer) handleAssets(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, "/assets/")
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if cleaned == "." || strings.HasPrefix(cleaned, "..") || filepath.IsAbs(cleaned) {
		http.NotFound(w, r)
		return
	}
	assetsRoot := filepath.Join(ls.pluginRoot, "assets")
	fullPath := filepath.Join(assetsRoot, cleaned)
	absRoot, err1 := filepath.Abs(assetsRoot)
	absTarget, err2 := filepath.Abs(fullPath)
	if err1 != nil || err2 != nil || !strings.HasPrefix(strings.ToLower(absTarget), strings.ToLower(absRoot+string(os.PathSeparator))) {
		http.NotFound(w, r)
		return
	}
	info, err := os.Stat(absTarget)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, absTarget)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
