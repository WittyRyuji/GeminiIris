package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	appResourceURI = "ui://iris/companion.html"
	appMimeType    = "text/html;profile=mcp-app"
)

// MCPServer implements a minimal, spec-compliant MCP JSON-RPC 2.0 server over stdio.
// MCPServer 实现基于标准输入输出的轻量级、符合规范的 MCP JSON-RPC 2.0 服务端。
type MCPServer struct {
	hub        *CompanionHub
	localSrv   *LocalServer
	pluginRoot string
}

// NewMCPServer constructs the stdio MCP server wired to the hub and local HTTP server.
// NewMCPServer 构造连接到状态中枢与本地 HTTP 服务的标准输入输出 MCP 服务端。
func NewMCPServer(hub *CompanionHub, localSrv *LocalServer, pluginRoot string) *MCPServer {
	return &MCPServer{
		hub:        hub,
		localSrv:   localSrv,
		pluginRoot: pluginRoot,
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ServeStdio reads newline-delimited JSON-RPC messages from r and writes responses to w.
// ServeStdio 从 r 读取按行分隔的 JSON-RPC 消息并将响应写入 w。
func (s *MCPServer) ServeStdio(r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		resp := s.handleRequest(req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *MCPServer) handleRequest(req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities": map[string]any{
					"tools":     map[string]any{},
					"resources": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "iris-companion",
					"version": "0.2.0",
				},
			},
		}
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: s.toolsList()}
	case "tools/call":
		return s.handleToolCall(req)
	case "resources/list":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: s.resourcesList()}
	case "resources/read":
		return s.handleResourceRead(req)
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *MCPServer) toolsList() map[string]any {
	return map[string]any{
		"tools": []map[string]any{
			{
				"name":        "open_iris_companion",
				"title":       "Iris",
				"description": "Open Iris's live 3D cel-shaded companion side pane (with one-click pop-out to floating desktop pet).",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"state": map[string]any{
							"type":        "string",
							"enum":        []string{"idle", "working", "asking", "done", "error"},
							"description": "Optional state to display immediately when opening.",
						},
					},
				},
				"_meta": map[string]any{
					"ui": map[string]any{
						"resourceUri": appResourceURI,
					},
					"com.google.antigravity/ui": map[string]any{
						"entrypoints": []map[string]any{
							{
								"type":                 "aux_pane",
								"title":                "Iris",
								"hideFloatingComposer": true,
							},
						},
					},
				},
			},
			{
				"name":        "open_iris_pet",
				"title":       "Open Iris Desktop Pet",
				"description": "Launch or focus Iris as a compact, frameless, always-on-top floating desktop pet window in the bottom-right corner.",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				"_meta": map[string]any{
					"ui": map[string]any{"visibility": []string{"model", "app"}},
				},
			},
			{
				"name":        "iris_set_state",
				"title":       "Set Iris State",
				"description": "Transition Iris to a specific AnimGraph state (idle, working, asking, done, error).",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"state":  map[string]any{"type": "string", "enum": []string{"idle", "working", "asking", "done", "error"}},
						"detail": map[string]any{"type": "string"},
					},
					"required": []string{"state"},
				},
				"_meta": map[string]any{
					"ui": map[string]any{"visibility": []string{"model", "app"}},
				},
			},
			{
				"name":        "iris_get_snapshot",
				"title":       "Get Iris Snapshot",
				"description": "Return current state, preferences, local media server URL, and scanned asset manifest.",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				"_meta": map[string]any{
					"ui": map[string]any{"visibility": []string{"app"}},
				},
			},
			{
				"name":        "iris_save_prefs",
				"title":       "Save Iris Preferences",
				"description": "Persist companion audio/whisper preferences on the local server.",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"audioEnabled":   map[string]any{"type": "boolean"},
						"whisperEnabled": map[string]any{"type": "boolean"},
						"volume":         map[string]any{"type": "number"},
					},
				},
				"_meta": map[string]any{
					"ui": map[string]any{"visibility": []string{"app"}},
				},
			},
		},
	}
}

func (s *MCPServer) snapshotPayload() map[string]any {
	origin := s.localSrv.Origin()
	manifest := s.hub.ScanManifest(origin)
	return map[string]any{
		"serverOrigin": origin,
		"event":        s.hub.Current(),
		"prefs":        s.hub.Prefs(),
		"manifest":     manifest,
		"videoCount":   len(manifest.Videos),
		"anchorCount":  len(manifest.Anchors),
		"audioCount":   len(manifest.Audio),
	}
}

func (s *MCPServer) handleToolCall(req rpcRequest) rpcResponse {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "invalid tools/call params"},
		}
	}

	switch params.Name {
	case "open_iris_companion":
		var args struct {
			State string `json:"state"`
		}
		_ = json.Unmarshal(params.Arguments, &args)
		if st, ok := ParseState(args.State); ok {
			s.hub.Publish(st, "open_companion", "", "")
		}
		snap := s.snapshotPayload()
		summary := fmt.Sprintf("Iris companion ready (state=%s, videos=%d, anchors=%d, audio=%d).",
			s.hub.Current().State, snap["videoCount"], snap["anchorCount"], snap["audioCount"])
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content":           []map[string]any{{"type": "text", "text": summary}},
				"structuredContent": snap,
			},
		}

	case "open_iris_pet":
		if err := s.localSrv.OpenPet(); err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"isError": true,
					"content": []map[string]any{{"type": "text", "text": "Failed to launch Iris desktop pet: " + err.Error()}},
				},
			}
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": "Iris floating desktop pet launched at " + s.localSrv.Origin() + "/pet"},
				},
				"structuredContent": map[string]any{"ok": true, "url": s.localSrv.Origin() + "/pet"},
			},
		}

	case "iris_set_state":
		var args struct {
			State  string `json:"state"`
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid arguments"}}
		}
		st, ok := ParseState(args.State)
		if !ok {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid state: " + args.State}}
		}
		ev := s.hub.Publish(st, "manual", "", args.Detail)
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content":           []map[string]any{{"type": "text", "text": "Iris state set to " + string(ev.State)}},
				"structuredContent": s.snapshotPayload(),
			},
		}

	case "iris_get_snapshot":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content":           []map[string]any{{"type": "text", "text": "ok"}},
				"structuredContent": s.snapshotPayload(),
			},
		}

	case "iris_save_prefs":
		cur := s.hub.Prefs()
		var args struct {
			AudioEnabled   *bool    `json:"audioEnabled"`
			WhisperEnabled *bool    `json:"whisperEnabled"`
			Volume         *float64 `json:"volume"`
		}
		_ = json.Unmarshal(params.Arguments, &args)
		if args.AudioEnabled != nil {
			cur.AudioEnabled = *args.AudioEnabled
		}
		if args.WhisperEnabled != nil {
			cur.WhisperEnabled = *args.WhisperEnabled
		}
		if args.Volume != nil {
			cur.Volume = *args.Volume
		}
		saved := s.hub.SetPrefs(cur)
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content":           []map[string]any{{"type": "text", "text": "preferences saved"}},
				"structuredContent": map[string]any{"prefs": saved},
			},
		}

	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "unknown tool: " + params.Name},
		}
	}
}

func (s *MCPServer) resourcesList() map[string]any {
	origin := s.localSrv.Origin()
	return map[string]any{
		"resources": []map[string]any{
			{
				"uri":         appResourceURI,
				"name":        "Iris Companion UI",
				"description": "Self-contained Iris 3D cel-shaded companion AnimGraph viewer.",
				"mimeType":    appMimeType,
				"_meta": map[string]any{
					"ui": map[string]any{
						"prefersBorder": false,
						"csp": map[string]any{
							"resourceDomains": []string{origin},
							"connectDomains":  []string{origin},
						},
					},
				},
			},
		},
	}
}

func (s *MCPServer) handleResourceRead(req rpcRequest) rpcResponse {
	var params struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.URI != appResourceURI {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "resource not found: " + params.URI},
		}
	}

	htmlPath := os.Getenv("IRIS_APP_HTML")
	if htmlPath == "" {
		htmlPath = filepath.Join(s.pluginRoot, "assets", "companion.html")
	}
	raw, err := os.ReadFile(htmlPath)
	if err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32603, Message: "failed to read companion.html: " + err.Error()},
		}
	}

	origin := s.localSrv.Origin()
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"contents": []map[string]any{
				{
					"uri":      appResourceURI,
					"mimeType": appMimeType,
					"text":     string(raw),
					"_meta": map[string]any{
						"ui": map[string]any{
							"prefersBorder": false,
							"csp": map[string]any{
								"resourceDomains": []string{origin},
								"connectDomains":  []string{origin},
							},
						},
					},
				},
			},
		},
	}
}
