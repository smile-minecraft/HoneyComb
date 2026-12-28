package mcpclient

import (
	"bufio"
	"encoding/json"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// recordedCall is one JSON-RPC request the fake server received.
type recordedCall struct {
	Method string
	Params json.RawMessage
}

// fakeMCP is an in-memory MCP server for the transport tests. It speaks newline
// delimited JSON-RPC over one end of an in-memory pipe, so no child process and
// no socket is involved.
type fakeMCP struct {
	mu    sync.Mutex
	calls []recordedCall

	tools           []wireTool
	toolPageSize    int
	callResult      wireCallResult
	callErr         *rpcError
	toolHandler     func(name string, arguments json.RawMessage) (wireCallResult, *rpcError)
	serverInfo      ServerInfo
	instructions    string
	protocolVersion string
	initErr         *rpcError
	// slow delays every response, which lets tests exercise cancellation.
	slow time.Duration
}

// newFakeMCP returns a server with a default initialize answer.
func newFakeMCP() *fakeMCP {
	return &fakeMCP{
		serverInfo:      ServerInfo{Name: "fake-mcp", Version: "1.2.3"},
		protocolVersion: DefaultProtocolVersion,
	}
}

// record appends one received request.
func (f *fakeMCP) record(method string, params json.RawMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedCall{Method: method, Params: params})
}

// recorded returns a copy of the requests seen so far.
func (f *fakeMCP) recorded() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCall(nil), f.calls...)
}

// count reports how often method was requested.
func (f *fakeMCP) count(method string) int {
	total := 0
	for _, call := range f.recorded() {
		if call.Method == method {
			total++
		}
	}
	return total
}

// answer builds the result payload of one request.
func (f *fakeMCP) answer(method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case methodInitialize:
		if f.initErr != nil {
			return nil, f.initErr
		}
		return map[string]any{
			"protocolVersion": f.protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      f.serverInfo,
			"instructions":    f.instructions,
		}, nil
	case methodInitialized:
		return map[string]any{}, nil
	case methodPing:
		return map[string]any{}, nil
	case methodListTools:
		var cursor struct {
			Cursor string `json:"cursor"`
		}
		if len(params) > 0 {
			_ = json.Unmarshal(params, &cursor)
		}
		start := 0
		if cursor.Cursor != "" {
			parsed, err := strconv.Atoi(cursor.Cursor)
			if err != nil {
				return nil, &rpcError{Code: CodeInvalidParams, Message: "bad cursor"}
			}
			start = parsed
		}
		pageSize := f.toolPageSize
		if pageSize <= 0 {
			pageSize = len(f.tools) + 1
		}
		end := start + pageSize
		if end > len(f.tools) {
			end = len(f.tools)
		}
		if start > len(f.tools) {
			start = len(f.tools)
		}
		reply := map[string]any{"tools": f.tools[start:end]}
		if end < len(f.tools) {
			reply["nextCursor"] = strconv.Itoa(end)
		}
		return reply, nil
	case methodCallTool:
		var request struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, &rpcError{Code: CodeInvalidParams, Message: "bad tools/call params"}
		}
		if f.toolHandler != nil {
			result, rpcErr := f.toolHandler(request.Name, request.Arguments)
			if rpcErr != nil {
				return nil, rpcErr
			}
			return result, nil
		}
		if f.callErr != nil {
			return nil, f.callErr
		}
		return f.callResult, nil
	default:
		return nil, &rpcError{Code: CodeMethodNotFound, Message: "unknown method " + method}
	}
}

// serve answers JSON-RPC requests until the pipe closes.
func (f *fakeMCP) serve(t *testing.T, conn net.Conn) {
	t.Helper()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Errorf("fake server: decode %q: %v", line, err)
			return
		}
		f.record(msg.Method, msg.Params)
		f.mu.Lock()
		delay := f.slow
		f.mu.Unlock()
		if delay > 0 {
			time.Sleep(delay)
		}
		if len(msg.ID) == 0 {
			// A notification has no response.
			continue
		}
		reply := rpcMessage{JSONRPC: jsonrpcVersion, ID: msg.ID}
		result, rpcErr := f.answer(msg.Method, msg.Params)
		if rpcErr != nil {
			reply.Error = rpcErr
		} else {
			payload, err := json.Marshal(result)
			if err != nil {
				t.Errorf("fake server: encode %s result: %v", msg.Method, err)
				return
			}
			reply.Result = payload
		}
		encoded, err := json.Marshal(reply)
		if err != nil {
			t.Errorf("fake server: encode %s reply: %v", msg.Method, err)
			return
		}
		if _, err := conn.Write(append(encoded, 10)); err != nil {
			return
		}
	}
}

// pipeSpec returns a command spec that is never executed because the transport
// runs over an in-memory pipe instead.
func pipeSpec(name string) protocol.MCPServerSpec {
	return protocol.MCPServerSpec{Name: name, Command: "workbee-test-mcp"}
}

// newPipeClient serves server on one end of an in-memory pipe and returns a
// client wired to the other end.
func newPipeClient(t *testing.T, spec protocol.MCPServerSpec, server *fakeMCP) *Client {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	go func() {
		defer func() { _ = serverConn.Close() }()
		server.serve(t, serverConn)
	}()
	client, err := New(Options{Spec: spec, Stdio: clientConn, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return client
}

// defaultTools returns a tool set that exercises pagination.
func defaultTools() []wireTool {
	return []wireTool{
		{
			Name:        "search",
			Description: "Search the knowledge base",
			InputSchema: json.RawMessage(`{"type":"object"}`),
			Annotations: json.RawMessage(`{"readOnlyHint":true}`),
		},
		{
			Name:        "write_note",
			Description: "Write a note",
			InputSchema: json.RawMessage(`{"type":"object"}`),
			Annotations: json.RawMessage(`{"readOnlyHint":false}`),
		},
		{
			Name:        "health",
			Description: "Report server health",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
	}
}

// waitForMethod waits until the fake server has seen want requests of method.
// Notifications have no reply, so tests must poll instead of asserting
// immediately after they are sent.
func waitForMethod(t *testing.T, server *fakeMCP, method string, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if server.count(method) >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("fake server saw %d %s requests, want at least %d", server.count(method), method, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// waitForGoroutines fails the test when the goroutine count stays above want.
func waitForGoroutines(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		runtime.Gosched()
		if runtime.NumGoroutine() <= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutines = %d, want <= %d", runtime.NumGoroutine(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
