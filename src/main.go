package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func main() {
	var (
		dataDir    string
		pluginRoot string
		hookEvent  string
	)
	flag.StringVar(&dataDir, "data_dir", os.Getenv("PLUGIN_DATA"), "persistent plugin data directory")
	flag.StringVar(&pluginRoot, "plugin_root", os.Getenv("PLUGIN_ROOT"), "plugin root directory")
	flag.StringVar(&hookEvent, "hook", "", "run in short-lived lifecycle hook mode for the named event")
	flag.Parse()

	if pluginRoot == "" {
		if exe, err := os.Executable(); err == nil {
			// Binary lives at <plugin_root>/bin/iris-companion.exe.
			// 可执行文件位于 <plugin_root>/bin/iris-companion.exe。
			pluginRoot = filepath.Dir(filepath.Dir(exe))
		}
	}
	if dataDir == "" {
		dataDir = filepath.Join(pluginRoot, ".data")
	}

	if hookEvent != "" {
		runHookCLI(hookEvent, dataDir)
		return
	}

	hub := NewCompanionHub(pluginRoot, dataDir)
	localSrv, err := StartLocalServer(hub, pluginRoot, dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "iris-companion: failed to start local server: %v\n", err)
		os.Exit(1)
	}
	defer localSrv.Close()

	mcpSrv := NewMCPServer(hub, localSrv, pluginRoot)
	if err := mcpSrv.ServeStdio(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "iris-companion: stdio error: %v\n", err)
		os.Exit(1)
	}
}

// runHookCLI handles Antigravity hook stdin JSON, forwards it to the local server, and always emits valid protojson.
// runHookCLI 读取 Antigravity Hook 标准输入 JSON，转发给本地服务，并始终输出合法的 protojson 响应。
func runHookCLI(hookEvent, dataDir string) {
	rawIn, _ := io.ReadAll(io.LimitReader(os.Stdin, 256*1024))
	var payload HookPayload
	_ = json.Unmarshal(rawIn, &payload)

	forwardHook(hookEvent, payload, dataDir)

	if hookEvent == "Stop" {
		// Any decision other than "continue" allows the agent loop to stop cleanly.
		// 除 "continue" 外的 decision 值都会允许 Agent 循环正常结束。
		_, _ = os.Stdout.WriteString(`{"decision":"stop"}` + "\n")
		return
	}
	_, _ = os.Stdout.WriteString("{}\n")
}

func forwardHook(hookEvent string, payload HookPayload, dataDir string) {
	if payload.ConversationID == "" {
		payload.ConversationID = os.Getenv("ANTIGRAVITY_CONVERSATION_ID")
	}
	infoBytes, err := os.ReadFile(filepath.Join(dataDir, "server.json"))
	if err != nil {
		return
	}
	var info ServerInfo
	if json.Unmarshal(infoBytes, &info) != nil || info.Addr == "" || info.Token == "" {
		return
	}
	body, err := json.Marshal(map[string]any{
		"event":     hookEvent,
		"payload":   payload,
		"lsAddr":    os.Getenv("ANTIGRAVITY_LS_ADDRESS"),
		"csrfToken": os.Getenv("ANTIGRAVITY_CSRF_TOKEN"),
	})
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+info.Addr+"/hook", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Iris-Token", info.Token)

	client := &http.Client{Timeout: 400 * time.Millisecond}
	resp, err := client.Do(req)
	if err == nil && resp != nil {
		_ = resp.Body.Close()
	}
}
