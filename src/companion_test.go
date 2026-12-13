package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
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
