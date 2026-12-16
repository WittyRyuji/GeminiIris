package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMapHookToState(t *testing.T) {
	cases := []struct {
		name      string
		event     string
		payload   HookPayload
		wantState CompanionState
		wantOK    bool
	}{
		{name: "session_start_idle", event: "SessionStart", wantState: StateIdle, wantOK: true},
		{name: "pre_invocation_working", event: "PreInvocation", wantState: StateWorking, wantOK: true},
		{
			name:  "pre_tool_ask_question",
			event: "PreToolUse",
			payload: HookPayload{
				ToolCall: &struct {
					Name string          `json:"name"`
					Args json.RawMessage `json:"args,omitempty"`
				}{Name: "ask_question"},
			},
			wantState: StateAsking,
			wantOK:    true,
		},
		{
			name:  "post_tool_error",
			event: "PostToolUse",
			payload: HookPayload{
				Error: "exit status 1",
				ToolCall: &struct {
					Name string          `json:"name"`
					Args json.RawMessage `json:"args,omitempty"`
				}{Name: "run_command"},
			},
			wantState: StateError,
			wantOK:    true,
		},
		{
			name:  "post_tool_ok_ignored",
			event: "PostToolUse",
			payload: HookPayload{
				ToolCall: &struct {
					Name string          `json:"name"`
					Args json.RawMessage `json:"args,omitempty"`
				}{Name: "read_file"},
			},
			wantState: StateWorking,
			wantOK:    false,
		},
		{name: "stop_normal_done", event: "Stop", payload: HookPayload{TerminationReason: "NO_TOOL_CALL", FullyIdle: true}, wantState: StateDone, wantOK: true},
		{name: "stop_background_running_stays_working", event: "Stop", payload: HookPayload{TerminationReason: "NO_TOOL_CALL", FullyIdle: false}, wantState: StateWorking, wantOK: true},
		{name: "stop_error", event: "Stop", payload: HookPayload{TerminationReason: "ERROR", Error: "boom"}, wantState: StateError, wantOK: true},
		{name: "stop_user_canceled", event: "Stop", payload: HookPayload{TerminationReason: "USER_CANCELED"}, wantState: StateIdle, wantOK: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, _, _, _, ok := MapHookToState(tc.event, tc.payload)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v, want %v", ok, tc.wantOK)
			}
			if ok && st != tc.wantState {
				t.Fatalf("state=%q, want %q", st, tc.wantState)
			}
		})
	}
}

func TestApplyHookPreventsPrematureDone(t *testing.T) {
	hub := NewCompanionHub(t.TempDir(), t.TempDir())
	hub.doneDebounceIn = 70 * time.Millisecond
	hub.doneSettleIn = 200 * time.Millisecond

	// 1. Mid-turn progress message while background tasks run (fullyIdle=false) must NOT trigger Done.
	hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "main"})
	if hub.Current().State != StateWorking {
		t.Fatalf("expected working, got %s", hub.Current().State)
	}
	hub.ApplyHook("Stop", HookPayload{ConversationID: "main", TerminationReason: "NO_TOOL_CALL", FullyIdle: false})
	time.Sleep(110 * time.Millisecond)
	if hub.Current().State != StateWorking {
		t.Fatalf("fullyIdle=false Stop prematurely left working: got %s", hub.Current().State)
	}

	// 2. Subagent Stop while main conversation is still active must NOT trigger Done.
	hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "sub-1"})
	hub.ApplyHook("Stop", HookPayload{ConversationID: "sub-1", TerminationReason: "NO_TOOL_CALL", FullyIdle: true})
	time.Sleep(110 * time.Millisecond)
	if hub.Current().State != StateWorking {
		t.Fatalf("subagent Stop while main active prematurely left working: got %s", hub.Current().State)
	}

	// 3. Stop followed rapidly by PreInvocation within debounce window cancels pending Done silently.
	hub.ApplyHook("Stop", HookPayload{ConversationID: "main", TerminationReason: "NO_TOOL_CALL", FullyIdle: true})
	time.Sleep(25 * time.Millisecond)
	hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "main"})
	time.Sleep(110 * time.Millisecond)
	if hub.Current().State != StateWorking {
		t.Fatalf("debounced Stop was not cancelled by immediate PreInvocation: got %s", hub.Current().State)
	}

	// 4. Genuine final Stop (fullyIdle=true, no active convs, quiet past debounce) transitions cleanly to Done.
	hub.ApplyHook("Stop", HookPayload{ConversationID: "main", TerminationReason: "NO_TOOL_CALL", FullyIdle: true})
	time.Sleep(120 * time.Millisecond)
	if hub.Current().State != StateDone {
		t.Fatalf("final Stop did not transition to Done after debounce: got %s", hub.Current().State)
	}
}

func TestDoneAutoSettlesToIdle(t *testing.T) {
	hub := NewCompanionHub(t.TempDir(), t.TempDir())
	hub.doneSettleIn = 60 * time.Millisecond

	ch, unsub := hub.Subscribe()
	defer unsub()

	hub.Publish(StateWorking, "thinking", "", "")
	hub.Publish(StateDone, "turn_complete", "", "")

	deadline := time.After(500 * time.Millisecond)
	var seenDone, seenIdle bool
	for !(seenDone && seenIdle) {
		select {
		case ev := <-ch:
			if ev.State == StateDone {
				seenDone = true
			}
			if seenDone && ev.State == StateIdle && ev.Reason == "done_settled" {
				seenIdle = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for Done->Idle settle (done=%v, idle=%v, cur=%v)", seenDone, seenIdle, hub.Current())
		}
	}
}

func TestLocalServerHookSSEPetAndAssets(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	assetsDir := filepath.Join(root, "assets")
	for _, sub := range []string{"anchors", "audio", "video"} {
		if err := os.MkdirAll(filepath.Join(assetsDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "companion.html"), []byte("<!doctype html><title>Iris Companion</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "anchors", "P_Idle_1.jpg"), []byte("jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "audio", "zh_v2_done.wav"), []byte("wav"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "video", "working_loop.mp4"), []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}

	hub := NewCompanionHub(root, dataDir)
	srv, err := startLocalServerWithAddr(hub, root, dataDir, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("startLocalServerWithAddr: %v", err)
	}
	defer srv.Close()

	// Verify /pet serves standalone desktop pet page with unique title.
	petRes, err := http.Get(srv.Origin() + "/pet")
	if err != nil {
		t.Fatal(err)
	}
	petBody, _ := io.ReadAll(petRes.Body)
	_ = petRes.Body.Close()
	if petRes.StatusCode != http.StatusOK || !strings.Contains(string(petBody), "<title>Iris Desktop Pet</title>") {
		t.Fatalf("/pet unexpected status=%d body=%q", petRes.StatusCode, string(petBody))
	}

	// Verify unauthorized hook is rejected.
	res, err := http.Post(srv.Origin()+"/hook", "application/json", strings.NewReader(`{"event":"PreInvocation"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthorized status=%d, want 401", res.StatusCode)
	}

	// Open SSE stream and verify live hook delivery.
	sseResp, err := http.Get(srv.Origin() + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	lineCh := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "data: ") {
				lineCh <- strings.TrimPrefix(sc.Text(), "data: ")
			}
		}
	}()

	select {
	case raw := <-lineCh:
		var ev StateEvent
		if err := json.Unmarshal([]byte(raw), &ev); err != nil || ev.State != StateIdle {
			t.Fatalf("initial SSE event=%s err=%v", raw, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial SSE snapshot")
	}

	forwardHook("PreToolUse", HookPayload{
		ToolCall: &struct {
			Name string          `json:"name"`
			Args json.RawMessage `json:"args,omitempty"`
		}{Name: "ask_question"},
	}, dataDir)

	select {
	case raw := <-lineCh:
		var ev StateEvent
		if err := json.Unmarshal([]byte(raw), &ev); err != nil || ev.State != StateAsking {
			t.Fatalf("forwarded SSE event=%s err=%v", raw, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for forwarded asking SSE event")
	}

	// Verify asset serving and path traversal rejection.
	okRes, err := http.Get(srv.Origin() + "/assets/video/working_loop.mp4")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(okRes.Body)
	_ = okRes.Body.Close()
	if okRes.StatusCode != http.StatusOK || string(body) != "mp4" {
		t.Fatalf("asset response status=%d body=%q", okRes.StatusCode, string(body))
	}

	badRes, err := http.Get(srv.Origin() + "/assets/../plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	_ = badRes.Body.Close()
	if badRes.StatusCode != http.StatusNotFound {
		t.Fatalf("traversal status=%d, want 404", badRes.StatusCode)
	}
}

func TestMCPStdioContract(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(filepath.Join(root, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "assets", "companion.html"), []byte("<!doctype html><html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	hub := NewCompanionHub(root, dataDir)
	srv, err := startLocalServerWithAddr(hub, root, dataDir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	mcp := NewMCPServer(hub, srv, root)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"open_iris_companion","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"ui://iris/companion.html"}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := mcp.ServeStdio(strings.NewReader(in), &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d responses, want 4:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[1], `"open_iris_pet"`) || !strings.Contains(lines[1], `"aux_pane"`) {
		t.Fatalf("tools/list missing open_iris_pet or aux_pane: %s", lines[1])
	}
	if !strings.Contains(lines[2], `"serverOrigin":"`+srv.Origin()+`"`) {
		t.Fatalf("open_iris_companion missing serverOrigin: %s", lines[2])
	}
	if !strings.Contains(lines[3], appMimeType) || !strings.Contains(lines[3], srv.Origin()) {
		t.Fatalf("resources/read missing mimeType or CSP origin: %s", lines[3])
	}
}

func TestMultiSessionUnreadBadgesAndReadFlow(t *testing.T) {
	hub := NewCompanionHub(t.TempDir(), t.TempDir())
	hub.doneDebounceIn = 40 * time.Millisecond
	hub.doneSettleIn = 60 * time.Millisecond

	// 1. Conv A & Conv B both start Working -> ActiveCount=2.
	ev, _ := hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "conv-alpha-111"})
	if ev.State != StateWorking || ev.ActiveCount != 1 {
		t.Fatalf("conv A start: got state=%s active=%d", ev.State, ev.ActiveCount)
	}
	_, _ = hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "conv-beta-222"})
	hub.mu.RLock()
	if len(hub.activeConvs) != 2 {
		t.Fatalf("expected 2 active convs, got %d", len(hub.activeConvs))
	}
	hub.mu.RUnlock()

	// 2. Conv A finishes while Conv B is still Working -> stays Working with session_done_bg + Unread[conv-alpha-111]!
	_, _ = hub.ApplyHook("Stop", HookPayload{ConversationID: "conv-alpha-111", FullyIdle: true})
	time.Sleep(100 * time.Millisecond)
	cur := hub.Current()
	if cur.State != StateWorking || cur.Reason != "session_done_bg" || cur.ActiveCount != 1 {
		t.Fatalf("expected bg done while B working: got state=%s reason=%s active=%d", cur.State, cur.Reason, cur.ActiveCount)
	}
	if len(cur.Unread) != 1 || cur.Unread[0].ConversationID != "conv-alpha-111" || cur.Unread[0].State != StateDone {
		t.Fatalf("expected unread done for conv-alpha-111, got %+v", cur.Unread)
	}

	// 3. Conv B asks a question while Conv C starts Working -> Asking takes top priority and is NOT clobbered by C!
	evAsk, _ := hub.ApplyHook("PreToolUse", HookPayload{
		ConversationID: "conv-beta-222",
		ToolCall: &struct {
			Name string          `json:"name"`
			Args json.RawMessage `json:"args,omitempty"`
		}{Name: "ask_question", Args: json.RawMessage(`{"questions":[{"question":"用哪个方案？","options":["方案 A","方案 B"]}]}`)},
	})
	if evAsk.State != StateAsking || len(evAsk.Unread) != 2 || evAsk.Unread[0].State != StateAsking {
		t.Fatalf("expected Asking prioritized first in Unread, got state=%s unread=%+v", evAsk.State, evAsk.Unread)
	}
	_, _ = hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "conv-gamma-333"})
	if hub.Current().State != StateAsking {
		t.Fatalf("background Conv C PreInvocation clobbered Conv B Asking! got %s", hub.Current().State)
	}

	// 4. Conv D hits Error -> Error > Ask > Working > Done! Overrides Asking AND sorts #1 in Unread!
	evErr, _ := hub.ApplyHook("Stop", HookPayload{ConversationID: "conv-delta-444", TerminationReason: "ERROR", Error: "build failed"})
	if evErr.State != StateError || len(evErr.Unread) != 3 || evErr.Unread[0].State != StateError || evErr.Unread[1].State != StateAsking || evErr.Unread[2].State != StateDone {
		t.Fatalf("expected Error > Asking > Done priority order, got state=%s unread=%+v", evErr.State, evErr.Unread)
	}
	// Background Working on Conv C must NOT clobber Conv D Error!
	_, _ = hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "conv-gamma-333"})
	if hub.Current().State != StateError {
		t.Fatalf("background Working clobbered top-priority Error! got %s", hub.Current().State)
	}

	// 5. MarkRead cascade: read Conv D (Error) -> falls cleanly to Conv B (Asking)!
	evAfterErr := hub.MarkRead("conv-delta-444")
	if evAfterErr.State != StateAsking || len(evAfterErr.Unread) != 2 || evAfterErr.Unread[0].ConversationID != "conv-beta-222" {
		t.Fatalf("expected cascade Error -> Asking, got state=%s unread=%+v", evAfterErr.State, evAfterErr.Unread)
	}

	// 6. User replies in Conv A -> auto-clears Conv A from Unread!
	_, _ = hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "conv-alpha-111"})
	cur = hub.Current()
	if len(cur.Unread) != 1 || cur.Unread[0].ConversationID != "conv-beta-222" {
		t.Fatalf("expected Conv A auto-read on PreInvocation, remaining unread=%+v", cur.Unread)
	}

	// 7. Mark Conv B (Asking) read -> cascades cleanly to Working (Conv A & C active)!
	evRead := hub.MarkRead("conv-beta-222")
	if evRead.State != StateWorking || len(evRead.Unread) != 0 {
		t.Fatalf("expected Working with 0 unread after reading Conv B, got state=%s unread=%+v", evRead.State, evRead.Unread)
	}

	// 8. Both Conv A & C finish -> Done settles to Idle while PRESERVING unread ✓ badges!
	_, _ = hub.ApplyHook("Stop", HookPayload{ConversationID: "conv-alpha-111", FullyIdle: true})
	_, _ = hub.ApplyHook("Stop", HookPayload{ConversationID: "conv-gamma-333", FullyIdle: true})
	time.Sleep(180 * time.Millisecond)
	settled := hub.Current()
	if settled.State != StateIdle {
		t.Fatalf("expected settled Idle after Done, got %s", settled.State)
	}
	if len(settled.Unread) != 2 {
		t.Fatalf("expected 2 unread Done badges preserved after settling to Idle, got %+v", settled.Unread)
	}

	// 9. Clear all unread via MarkRead("")!
	cleared := hub.MarkRead("")
	if len(cleared.Unread) != 0 {
		t.Fatalf("expected 0 unread after MarkRead all, got %+v", cleared.Unread)
	}
}

func TestSubagentRollupAndReconcilerCuresZombieWorking(t *testing.T) {
	hub := NewCompanionHub(t.TempDir(), t.TempDir())
	hub.doneDebounceIn = 30 * time.Millisecond
	hub.doneSettleIn = 200 * time.Millisecond

	// 1. Parent starts working, then browser subagent fires PreInvocation with rootConversationId=parent.
	_, _ = hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "conv-root-1", RootConversationID: "conv-root-1"})
	_, _ = hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "sub-browser-1", RootConversationID: "conv-root-1"})
	hub.mu.RLock()
	if len(hub.activeConvs) != 1 || !hub.activeConvs["conv-root-1"] {
		t.Fatalf("subagent should roll up into conv-root-1 without creating orphan slot: %+v", hub.activeConvs)
	}
	hub.mu.RUnlock()

	// 2. Subagent Stop is ignored (never prematurely completes parent); parent Stop completes cleanly even
	//    if subagent was user-taken-over and never fired Stop!
	_, changed := hub.ApplyHook("Stop", HookPayload{ConversationID: "sub-browser-1", RootConversationID: "conv-root-1", FullyIdle: true})
	if changed || hub.Current().State != StateWorking {
		t.Fatalf("subagent Stop should not disturb parent Working state: changed=%v state=%s", changed, hub.Current().State)
	}
	_, _ = hub.ApplyHook("Stop", HookPayload{ConversationID: "conv-root-1", RootConversationID: "conv-root-1", FullyIdle: true})
	time.Sleep(80 * time.Millisecond)
	if hub.Current().State != StateDone {
		t.Fatalf("parent Stop should reach StateDone with zero zombie subagent lock, got %s", hub.Current().State)
	}

	// 3. Authoritative ConversationService reconciler reaps a zombie active conversation whose Stop hook was missed!
	mockLS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/product.v1.ConversationService/GetConversation" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"id":"conv-zombie-9","annotations":{"title":"Gemini Iris"},"state":{"runState":"RUN_STATE_IDLE"}}`))
	}))
	defer mockLS.Close()

	lsAddr := strings.TrimPrefix(mockLS.URL, "http://")
	hub2 := NewCompanionHub(t.TempDir(), t.TempDir())
	hub2.SetAntigravityLS(lsAddr, "test-csrf")
	_, _ = hub2.ApplyHook("PreInvocation", HookPayload{ConversationID: "conv-zombie-9"})
	if hub2.Current().State != StateWorking {
		t.Fatalf("expected Working before reconcile, got %s", hub2.Current().State)
	}
	hub2.reconcileActiveSessionsOnce(0)
	cur := hub2.Current()
	if cur.State != StateDone || len(cur.Unread) != 1 || cur.Unread[0].Title != "Gemini Iris" {
		t.Fatalf("reconciler failed to cure zombie Working: state=%s unread=%+v", cur.State, cur.Unread)
	}

	// 4. Verify pbtxt annotation title parser (UTF-8 + protobuf octal escapes) and zero-#ID fallback.
	if got := parsePbtxtTitle(`title:"Gemini Iris"  last_user_view_time:{seconds:123}`); got != "Gemini Iris" {
		t.Fatalf("parsePbtxtTitle ASCII: got %q", got)
	}
	// "\344\273\243\347\240\201" = "代码" in UTF-8 octal escapes.
	if got := parsePbtxtTitle(`title:"\344\273\243\347\240\201 Review"`); got != "代码 Review" {
		t.Fatalf("parsePbtxtTitle octal UTF-8: got %q", got)
	}
	fakeAG := t.TempDir()
	_ = os.MkdirAll(filepath.Join(fakeAG, "annotations"), 0o755)
	_ = os.WriteFile(filepath.Join(fakeAG, "annotations", "conv-pb-1.pbtxt"), []byte(`title:"Gemini Iris"`), 0o644)
	hub3 := NewCompanionHub(t.TempDir(), filepath.Join(fakeAG, "plugin_data", "iris-companion"))
	hub3.doneDebounceIn = 10 * time.Millisecond
	_, _ = hub3.ApplyHook("PreInvocation", HookPayload{ConversationID: "conv-pb-1"})
	_, _ = hub3.ApplyHook("Stop", HookPayload{ConversationID: "conv-pb-1", FullyIdle: true})
	time.Sleep(40 * time.Millisecond)
	if u := hub3.Current().Unread; len(u) != 1 || u[0].Title != "Gemini Iris" {
		t.Fatalf("expected real pbtxt title 'Gemini Iris', got %+v", u)
	}
}

func TestNewSessionFallbackTitleUpgradesToAuthoritativeLS(t *testing.T) {
	// Simulate a brand-new session whose first PreInvocation falls back to workspace folder
	// (no pbtxt yet), and later LS returns the generated authoritative annotations.title.
	var returnAuth bool
	mockLS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/product.v1.ConversationService/GetConversation" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !returnAuth {
			_, _ = w.Write([]byte(`{"id":"conv-new-1","annotations":{"title":""},"state":{"summary":"帮我修个bug","runState":"RUN_STATE_RUNNING"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"conv-new-1","annotations":{"title":"MCP Iris Session Switching Bug"},"state":{"summary":"帮我修个bug","runState":"RUN_STATE_IDLE"}}`))
	}))
	defer mockLS.Close()

	lsAddr := strings.TrimPrefix(mockLS.URL, "http://")
	hub := NewCompanionHub(t.TempDir(), t.TempDir())
	hub.doneDebounceIn = 10 * time.Millisecond

	// 1. PreInvocation with workspace fallback (no pbtxt yet).
	_, _ = hub.ApplyHook("PreInvocation", HookPayload{
		ConversationID: "conv-new-1",
		WorkspacePaths: []string{`D:\Development\AgentAvatarFramework`},
	})
	hub.ResolveConversationTitleAsync("conv-new-1", lsAddr, "csrf-1")
	time.Sleep(50 * time.Millisecond)

	hub.mu.RLock()
	if s := hub.sessions["conv-new-1"]; s == nil || s.titleAuthoritative {
		t.Fatalf("expected non-authoritative fallback title initially, got %+v", s)
	}
	hub.mu.RUnlock()

	// 2. Now LS has generated the real AI title; ResolveConversationTitleAsync must NOT be locked out!
	returnAuth = true
	_, _ = hub.ApplyHook("Stop", HookPayload{ConversationID: "conv-new-1", FullyIdle: true})
	time.Sleep(40 * time.Millisecond)
	hub.ResolveConversationTitleAsync("conv-new-1", lsAddr, "csrf-1")
	time.Sleep(60 * time.Millisecond)

	u := hub.Current().Unread
	want := truncateDetail("MCP Iris Session Switching Bug", 28)
	if len(u) != 1 || u[0].Title != want {
		t.Fatalf("expected upgraded authoritative title %q, got %+v", want, u)
	}
}

func TestZombieWorkingReapedWithoutLSAndBroadCancelReasons(t *testing.T) {
	// 1. Broadened cancel/abort/interrupt termination reasons all map to StateIdle.
	for _, r := range []string{"USER_CANCELED", "USER_CANCELLED", "CANCELLED", "ABORTED", "INTERRUPTED"} {
		st, reason, _, _, ok := MapHookToState("Stop", HookPayload{TerminationReason: r, FullyIdle: false})
		if !ok || st != StateIdle || reason != "user_canceled" {
			t.Fatalf("Stop with TerminationReason=%q should map to StateIdle/user_canceled, got %s/%s ok=%v", r, st, reason, ok)
		}
	}

	// 2. Without ANTIGRAVITY_LS_ADDRESS / CSRF token, local TTL reaper clears dead/timed-out
	//    sessions while preserving sessions whose transcript.jsonl is actively being written.
	fakeAG := t.TempDir()
	_ = os.MkdirAll(filepath.Join(fakeAG, "annotations"), 0o755)
	aliveLog := filepath.Join(fakeAG, "brain", "conv-alive", ".system_generated", "logs", "transcript.jsonl")
	_ = os.MkdirAll(filepath.Dir(aliveLog), 0o755)
	_ = os.WriteFile(aliveLog, []byte(`{"step":1}`+"\n"), 0o644)

	hub := NewCompanionHub(t.TempDir(), filepath.Join(fakeAG, "plugin_data", "iris-companion"))
	hub.staleWorkingTTL = 100 * time.Millisecond

	_, _ = hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "conv-zombie"})
	_, _ = hub.ApplyHook("PreInvocation", HookPayload{ConversationID: "conv-alive"})

	// Backdate both sessions' hook timestamps past TTL, while conv-alive still has a fresh transcript mtime.
	hub.mu.Lock()
	oldTs := time.Now().Add(-5 * time.Second).UnixMilli()
	hub.sessions["conv-zombie"].updatedAt = oldTs
	hub.sessions["conv-alive"].updatedAt = oldTs
	hub.mu.Unlock()

	hub.reconcileActiveSessionsOnce(0)
	hub.mu.RLock()
	_, zombieStillActive := hub.activeConvs["conv-zombie"]
	_, aliveStillActive := hub.activeConvs["conv-alive"]
	hub.mu.RUnlock()
	if zombieStillActive {
		t.Fatalf("expected conv-zombie to be reaped without LS creds")
	}
	if !aliveStillActive {
		t.Fatalf("expected conv-alive with fresh transcript.jsonl mtime to remain active")
	}

	// Now backdate conv-alive's transcript mtime too -> hub must settle cleanly to StateIdle!
	past := time.Now().Add(-5 * time.Second)
	_ = os.Chtimes(aliveLog, past, past)
	hub.reconcileActiveSessionsOnce(0)
	cur := hub.Current()
	if cur.State != StateIdle || cur.ActiveCount != 0 {
		t.Fatalf("expected hub to settle to idle with activeCount=0 after all zombies reaped, got state=%s active=%d", cur.State, cur.ActiveCount)
	}
}
