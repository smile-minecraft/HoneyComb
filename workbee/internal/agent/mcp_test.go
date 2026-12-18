package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/mcpclient"
)

// fakeMCPServer answers the MCP JSON-RPC methods over an in-memory pipe.
type fakeMCPServer struct {
	name       string
	tools      []map[string]any
	callResult map[string]any
	callErr    *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	calls []string
}

// answer builds the JSON-RPC result of one method.
func (f *fakeMCPServer) answer(method string, params json.RawMessage) any {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": f.name, "version": "1.0.0"},
		}
	case "tools/list":
		if f.tools == nil {
			return map[string]any{"tools": []map[string]any{}}
		}
		return map[string]any{"tools": f.tools}
	case "tools/call":
		var request struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		_ = json.Unmarshal(params, &request)
		f.calls = append(f.calls, request.Name)
		if f.callResult == nil {
			return map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}}
		}
		return f.callResult
	default:
		return map[string]any{}
	}
}

// serve answers JSON-RPC requests until the connection closes.
func (f *fakeMCPServer) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &message); err != nil {
			return
		}
		if len(message.ID) == 0 {
			// A notification needs no answer.
			continue
		}
		payload, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      message.ID,
			"result":  f.answer(message.Method, message.Params),
		})
		if err != nil {
			return
		}
		if _, err := conn.Write(append(payload, '\n')); err != nil {
			return
		}
	}
}

// newBridgedMCPClient serves server over an in-memory pipe and returns a client.
func newBridgedMCPClient(t *testing.T, name string, readOnly bool, server *fakeMCPServer) *mcpclient.Client {
	t.Helper()
	server.name = name
	clientConn, serverConn := net.Pipe()
	go server.serve(serverConn)
	client, err := mcpclient.New(mcpclient.Options{
		Spec: protocol.MCPServerSpec{
			Name:     name,
			Command:  "workbee-test-mcp",
			ReadOnly: readOnly,
		},
		Stdio:   clientConn,
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("mcpclient.New: %v", err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return client
}

// knowledgeServer returns a server with a declared read-only tool, a declared
// write tool and a tool that publishes no annotation at all.
func knowledgeServer() *fakeMCPServer {
	return &fakeMCPServer{
		tools: []map[string]any{
			{
				"name":        "search_notes",
				"description": "Search the design notes",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}}},
				"annotations": map[string]any{"readOnlyHint": true},
			},
			{
				"name":        "write_note",
				"description": "Create a design note",
				"inputSchema": map[string]any{"type": "object"},
				"annotations": map[string]any{"readOnlyHint": false},
			},
			{
				"name":        "note_stats",
				"description": "Count the design notes",
				"inputSchema": map[string]any{"type": "object"},
			},
		},
		callResult: map[string]any{
			"content": []map[string]any{{"type": "text", "text": "found 2 notes"}},
		},
	}
}

func TestWorkerBridgesEveryMCPTool(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	server := knowledgeServer()
	client := newBridgedMCPClient(t, "docs", true, server)
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.MCP = []*mcpclient.Client{client}
	session := newSession(t, cfg)

	names := session.Registry().Names()
	for _, want := range []string{MCPToolName("docs", "search_notes"), MCPToolName("docs", "write_note"), MCPToolName("docs", "note_stats")} {
		if !containsFragment(names, want) {
			t.Fatalf("registry %v is missing the bridged tool %q", names, want)
		}
	}
	readTool, _ := session.Registry().Tool(MCPToolName("docs", "search_notes"))
	if !readTool.ReadOnly {
		t.Fatal("a read-only server tool is not marked read-only")
	}
	writeTool, _ := session.Registry().Tool(MCPToolName("docs", "write_note"))
	if writeTool.ReadOnly {
		t.Fatal("a tool that declares readOnlyHint=false was treated as read-only")
	}
	// The server marker is the operator declaration, so an unannotated tool of a
	// read-only server inherits it.
	inherited, _ := session.Registry().Tool(MCPToolName("docs", "note_stats"))
	if !inherited.ReadOnly {
		t.Fatal("an unannotated tool of a read-only server is not marked read-only")
	}
	if writeTool.Source != "mcp:docs" {
		t.Fatalf("bridged tool source = %q, want mcp:docs", writeTool.Source)
	}

	result, err := session.Registry().Call(context.Background(), MCPToolName("docs", "search_notes"), toolCallJSON(t, map[string]any{"query": "agent loop"}))
	if err != nil {
		t.Fatalf("bridged call error = %v", err)
	}
	if result.IsError || result.Text != "found 2 notes" {
		t.Fatalf("bridged result = %+v", result)
	}
	if len(server.calls) != 1 || server.calls[0] != "search_notes" {
		t.Fatalf("server calls = %v, want search_notes", server.calls)
	}
}

func TestReviewerOnlyReceivesReadOnlyMCPTools(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	server := knowledgeServer()
	client := newBridgedMCPClient(t, "docs", true, server)
	cfg := env.config(t, protocol.RoleReviewer, newScriptedClient())
	cfg.MCP = []*mcpclient.Client{client}
	session := newSession(t, cfg)

	names := session.Registry().Names()
	for _, want := range []string{MCPToolName("docs", "search_notes"), MCPToolName("docs", "note_stats")} {
		if !containsFragment(names, want) {
			t.Fatalf("reviewer registry %v is missing the read-only MCP tool %q", names, want)
		}
	}
	if containsFragment(names, MCPToolName("docs", "write_note")) {
		t.Fatalf("reviewer registry %v exposes a write MCP tool", names)
	}

	// A hallucinated call to the hidden tool is a policy denial, not a no-op.
	_, err := session.Registry().Call(context.Background(), MCPToolName("docs", "write_note"), toolCallJSON(t, map[string]any{}))
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("hidden write tool error = %v, want ErrPolicyDenied", err)
	}
	if len(server.calls) != 0 {
		t.Fatalf("the reviewer reached the write tool: %v", server.calls)
	}
}

func TestMCPWriteServerToolsAreNeverReadOnly(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	server := knowledgeServer()
	// The server is not marked read-only, so even its readOnlyHint tools fail
	// closed and stay out of the reviewer registry.
	client := newBridgedMCPClient(t, "docs", false, server)
	cfg := env.config(t, protocol.RoleReviewer, newScriptedClient())
	cfg.MCP = []*mcpclient.Client{client}
	session := newSession(t, cfg)

	for _, name := range session.Registry().Names() {
		if strings.HasPrefix(name, "mcp__") {
			t.Fatalf("reviewer registry %v exposes %q from a writable MCP server", session.Registry().Names(), name)
		}
	}

	// A worker still receives those tools, but none of them counts as read-only.
	workerCfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	workerCfg.MCP = []*mcpclient.Client{client}
	worker := newSession(t, workerCfg)
	for _, name := range worker.Registry().Names() {
		if !strings.HasPrefix(name, "mcp__") {
			continue
		}
		tool, ok := worker.Registry().Tool(name)
		if !ok {
			t.Fatalf("registry lost the bridged tool %q", name)
		}
		if tool.ReadOnly {
			t.Fatalf("a tool of a writable MCP server was marked read-only: %q", name)
		}
	}
}

func TestMCPBridgedCallFailureIsAToolError(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	server := knowledgeServer()
	server.callResult = map[string]any{
		"content": []map[string]any{{"type": "text", "text": "the index is unavailable"}},
		"isError": true,
	}
	client := newBridgedMCPClient(t, "docs", true, server)
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.MCP = []*mcpclient.Client{client}
	session := newSession(t, cfg)

	result, err := session.Registry().Call(context.Background(), MCPToolName("docs", "search_notes"), toolCallJSON(t, map[string]any{"query": "x"}))
	if err != nil {
		t.Fatalf("bridged call error = %v", err)
	}
	if !result.IsError || result.Text != "the index is unavailable" {
		t.Fatalf("bridged result = %+v, want the server failure", result)
	}
}

func TestSessionInitializesMCPClientsOnStart(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newBridgedMCPClient(t, "docs", true, knowledgeServer())
	if client.Initialized() {
		t.Fatal("the client was initialized before the session started")
	}
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.MCP = []*mcpclient.Client{client}
	newSession(t, cfg)

	if !client.Initialized() {
		t.Fatal("NewSession did not run the MCP handshake")
	}
	if info := client.ServerInfo(); info.Name != "docs" {
		t.Fatalf("server info = %+v, want the docs server", info)
	}
}

func TestSessionRejectsANilMCPClient(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.MCP = []*mcpclient.Client{nil}
	if _, err := NewSession(context.Background(), cfg); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewSession error = %v, want ErrInvalidConfig", err)
	}
}
