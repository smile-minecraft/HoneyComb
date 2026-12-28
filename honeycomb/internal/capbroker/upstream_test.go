package capbroker

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fakeUpstreamTool is one tool the in-process fake MCP server advertises.
type fakeUpstreamTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Annotations json.RawMessage `json:"annotations,omitempty"`
}

// fakeUpstreamServer answers the MCP JSON-RPC methods in process. Tests drive
// it over an httptest endpoint or an in-memory stream, so no external Node or
// Python process is ever started.
type fakeUpstreamServer struct {
	mu      sync.Mutex
	methods []string
	tools   []fakeUpstreamTool
	onCall  func(name string, args map[string]any) any
}

// record notes one received JSON-RPC method.
func (s *fakeUpstreamServer) record(method string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.methods = append(s.methods, method)
}

// count reports how often method was received.
func (s *fakeUpstreamServer) count(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, seen := range s.methods {
		if seen == method {
			total++
		}
	}
	return total
}

// answer returns the JSON-RPC result of one request.
func (s *fakeUpstreamServer) answer(method string, params json.RawMessage) (any, error) {
	s.record(method)
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "fake-upstream", "version": "1.0.0"},
		}, nil
	case "notifications/initialized":
		return map[string]any{}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.tools}, nil
	case "tools/call":
		var request struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, fmt.Errorf("decode tools/call params: %w", err)
		}
		if s.onCall == nil {
			return map[string]any{
				"content": []map[string]any{{"type": "text", "text": "ok:" + request.Name}},
			}, nil
		}
		return s.onCall(request.Name, request.Arguments), nil
	default:
		return nil, fmt.Errorf("unsupported method %q", method)
	}
}

// encodeReply builds the JSON-RPC reply of one message. A notification yields a
// nil reply because the server acknowledges it with an empty body.
func (s *fakeUpstreamServer) encodeReply(payload []byte) ([]byte, error) {
	var message struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		return nil, err
	}
	result, err := s.answer(message.Method, message.Params)
	if len(message.ID) == 0 {
		return nil, nil
	}
	if err != nil {
		return json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      message.ID,
			"error":   map[string]any{"code": -32601, "message": err.Error()},
		})
	}
	return json.Marshal(map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": result})
}

// httpEndpoint serves the fake server over Streamable HTTP.
func (s *fakeUpstreamServer) httpEndpoint(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		reply, err := s.encodeReply(body)
		if err != nil {
			t.Errorf("fake upstream: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if reply == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// pipeStream joins the reader of one pipe with the writer of another so a test
// can speak the stdio protocol in memory.
type pipeStream struct {
	reader *io.PipeReader
	writer *io.PipeWriter
}

// Read implements io.Reader.
func (p *pipeStream) Read(buffer []byte) (int, error) { return p.reader.Read(buffer) }

// Write implements io.Writer.
func (p *pipeStream) Write(buffer []byte) (int, error) { return p.writer.Write(buffer) }

// Close closes both directions of the stream.
func (p *pipeStream) Close() error {
	err := p.writer.Close()
	if readErr := p.reader.Close(); err == nil {
		err = readErr
	}
	return err
}

// serveLines answers newline delimited JSON-RPC until the stream ends.
func (s *fakeUpstreamServer) serveLines(stream io.ReadWriteCloser) {
	defer func() { _ = stream.Close() }()
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		reply, err := s.encodeReply(line)
		if err != nil || reply == nil {
			continue
		}
		if _, err := stream.Write(append(reply, '\n')); err != nil {
			return
		}
	}
}

// streamFactory hands the client one end of an in-memory stdio pair and serves
// the other end in the background.
func (s *fakeUpstreamServer) streamFactory(t *testing.T) StreamFactory {
	t.Helper()
	return func(context.Context, protocol.MCPServerSpec) (io.ReadWriteCloser, error) {
		clientToServerReader, clientToServerWriter := io.Pipe()
		serverToClientReader, serverToClientWriter := io.Pipe()
		client := &pipeStream{reader: serverToClientReader, writer: clientToServerWriter}
		server := &pipeStream{reader: clientToServerReader, writer: serverToClientWriter}
		go s.serveLines(server)
		t.Cleanup(func() { _ = client.Close() })
		return client, nil
	}
}

// upstreamHTTPSpec builds a validated URL server spec for the fake endpoint.
func upstreamHTTPSpec(t *testing.T, name, endpoint string) protocol.MCPServerSpec {
	t.Helper()
	spec := protocol.MCPServerSpec{
		Name:   name,
		URL:    endpoint,
		Scopes: []string{"domain:dev"},
	}
	if err := spec.Validate(); err != nil {
		t.Fatalf("upstream spec %q is invalid: %v", name, err)
	}
	return spec
}

// upstreamStdioSpec builds a validated Command spec. Its command is never
// executed because the tests inject an in-memory stream instead.
func upstreamStdioSpec(t *testing.T, name string) protocol.MCPServerSpec {
	t.Helper()
	spec := protocol.MCPServerSpec{
		Name:    name,
		Command: "fake-upstream-that-is-never-executed",
		Scopes:  []string{"domain:dev"},
	}
	if err := spec.Validate(); err != nil {
		t.Fatalf("upstream spec %q is invalid: %v", name, err)
	}
	return spec
}

func TestUpstreamLauncherListToolsTranslatesAnnotations(t *testing.T) {
	t.Parallel()
	fake := &fakeUpstreamServer{tools: []fakeUpstreamTool{
		{
			Name:        "list_issues",
			Description: "List the issues of a repository",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"repo":{"type":"string"}}}`),
			Annotations: json.RawMessage(`{"readOnlyHint":true,"destructiveHint":false,"idempotentHint":true}`),
		},
		{
			Name:        "delete_repo",
			Description: "Delete a repository",
			Annotations: json.RawMessage(`{"destructiveHint":true}`),
		},
	}}
	launcher := NewUpstreamLauncher()
	upstream, err := launcher(context.Background(), upstreamHTTPSpec(t, "fake", fake.httpEndpoint(t)))
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	defer func() {
		if err := upstream.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	tools, err := upstream.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("tools = %d, want 2", len(tools))
	}

	readOnly := tools[0]
	if readOnly.Name != "list_issues" || readOnly.Description != "List the issues of a repository" {
		t.Fatalf("tool[0] = %+v", readOnly)
	}
	if got := string(readOnly.InputSchema); !strings.Contains(got, `"repo"`) {
		t.Fatalf("tool[0] input schema = %s, want the published schema", got)
	}
	assertHint(t, "list_issues readOnlyHint", readOnly.Annotations.ReadOnlyHint, true)
	assertHint(t, "list_issues destructiveHint", readOnly.Annotations.DestructiveHint, false)
	assertHint(t, "list_issues idempotentHint", readOnly.Annotations.IdempotentHint, true)

	destructive := tools[1]
	if destructive.Annotations.ReadOnlyHint != nil {
		t.Fatalf("delete_repo readOnlyHint = %v, want absent", *destructive.Annotations.ReadOnlyHint)
	}
	if destructive.Annotations.IdempotentHint != nil {
		t.Fatalf("delete_repo idempotentHint = %v, want absent", *destructive.Annotations.IdempotentHint)
	}
	assertHint(t, "delete_repo destructiveHint", destructive.Annotations.DestructiveHint, true)

	if got := fake.count("initialize"); got != 1 {
		t.Fatalf("initialize requests = %d, want 1 handshake", got)
	}
}

func TestUpstreamLauncherPingAndCallTool(t *testing.T) {
	t.Parallel()
	fake := &fakeUpstreamServer{
		onCall: func(name string, args map[string]any) any {
			if name == "explode" {
				return map[string]any{
					"content": []map[string]any{{"type": "text", "text": "tool refused the call"}},
					"isError": true,
				}
			}
			return map[string]any{
				"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("ok:%s:%v", name, args["repo"])}},
			}
		},
	}
	launcher := NewUpstreamLauncher()
	upstream, err := launcher(context.Background(), upstreamHTTPSpec(t, "fake", fake.httpEndpoint(t)))
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	defer func() { _ = upstream.Close() }()

	if err := upstream.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if got := fake.count("ping"); got != 1 {
		t.Fatalf("ping requests = %d, want 1", got)
	}

	result, err := upstream.CallTool(context.Background(), "list_issues", map[string]any{"repo": "honeycomb"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if result.IsError {
		t.Fatalf("CallTool reported a tool error: %+v", result)
	}
	if len(result.Content) != 1 || result.Content[0].Text != "ok:list_issues:honeycomb" {
		t.Fatalf("CallTool content = %+v", result.Content)
	}

	failure, err := upstream.CallTool(context.Background(), "explode", nil)
	if err != nil {
		t.Fatalf("a tool level failure must not be an error: %v", err)
	}
	if !failure.IsError {
		t.Fatalf("explode result = %+v, want IsError", failure)
	}
	if len(failure.Content) != 1 || failure.Content[0].Text != "tool refused the call" {
		t.Fatalf("explode content = %+v", failure.Content)
	}
}

func TestUpstreamLauncherServesStdioOverInjectedStream(t *testing.T) {
	t.Parallel()
	fake := &fakeUpstreamServer{tools: []fakeUpstreamTool{{
		Name:        "search",
		Description: "Search the knowledge base",
		Annotations: json.RawMessage(`{"readOnlyHint":true}`),
	}}}
	launcher := NewUpstreamLauncher(WithUpstreamStreamFactory(fake.streamFactory(t)))
	upstream, err := launcher(context.Background(), upstreamStdioSpec(t, "stdio-fake"))
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	defer func() {
		if err := upstream.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	tools, err := upstream.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "search" {
		t.Fatalf("tools = %+v", tools)
	}
	assertHint(t, "search readOnlyHint", tools[0].Annotations.ReadOnlyHint, true)

	if err := upstream.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	result, err := upstream.CallTool(context.Background(), "search", map[string]any{"query": "mcp"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if len(result.Content) != 1 || result.Content[0].Text != "ok:search" {
		t.Fatalf("CallTool content = %+v", result.Content)
	}
	if got := fake.count("initialize"); got != 1 {
		t.Fatalf("initialize requests = %d, want 1 handshake", got)
	}
}

func TestUpstreamLauncherRejectsInvalidSpec(t *testing.T) {
	t.Parallel()
	launcher := NewUpstreamLauncher()
	if _, err := launcher(context.Background(), protocol.MCPServerSpec{Name: "broken"}); err == nil {
		t.Fatal("launch of a spec without command or url succeeded, want an error")
	}
}

func TestPoolSharesOneUpstreamAcrossTenSessions(t *testing.T) {
	t.Parallel()
	fake := &fakeUpstreamServer{tools: []fakeUpstreamTool{{
		Name:        "list_issues",
		Annotations: json.RawMessage(`{"readOnlyHint":true,"idempotentHint":true}`),
	}}}
	spec := upstreamHTTPSpec(t, "fake", fake.httpEndpoint(t))
	pool := newTestPool(t, NewUpstreamLauncher(), []protocol.MCPServerSpec{spec})
	defer func() {
		if err := pool.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	const sessions = 10
	var wg sync.WaitGroup
	errCh := make(chan error, sessions)
	for i := 0; i < sessions; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := context.Background()
			tools, err := pool.ListTools(ctx, "fake")
			if err != nil {
				errCh <- err
				return
			}
			if len(tools) != 1 {
				errCh <- fmt.Errorf("tools = %d, want 1", len(tools))
				return
			}
			result, err := pool.CallTool(ctx, "fake", "list_issues", map[string]any{"repo": "honeycomb"})
			if err != nil {
				errCh <- err
				return
			}
			if result.IsError {
				errCh <- fmt.Errorf("call reported a tool error: %+v", result)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent session failed: %v", err)
	}

	if got := fake.count("initialize"); got != 1 {
		t.Fatalf("initialize requests = %d, want 1 shared upstream connection", got)
	}
	statuses := pool.Snapshot()
	if len(statuses) != 1 || statuses[0].Launches != 1 {
		t.Fatalf("pool snapshot = %+v, want exactly one launch", statuses)
	}
}

func TestPoolKeepsConnectionWhenToolReportsError(t *testing.T) {
	t.Parallel()
	fake := &fakeUpstreamServer{
		onCall: func(string, map[string]any) any {
			return map[string]any{
				"content": []map[string]any{{"type": "text", "text": "tool failed"}},
				"isError": true,
			}
		},
	}
	spec := upstreamHTTPSpec(t, "fake", fake.httpEndpoint(t))
	pool := newTestPool(t, NewUpstreamLauncher(), []protocol.MCPServerSpec{spec})
	defer func() {
		if err := pool.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	for i := 0; i < 3; i++ {
		result, err := pool.CallTool(context.Background(), "fake", "list_issues", nil)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if !result.IsError {
			t.Fatalf("call %d reported no tool error: %+v", i, result)
		}
		if len(result.Content) != 1 || result.Content[0].Text != "tool failed" {
			t.Fatalf("call %d content = %+v", i, result.Content)
		}
	}

	if got := fake.count("initialize"); got != 1 {
		t.Fatalf("initialize requests = %d, want the connection to survive tool errors", got)
	}
	statuses := pool.Snapshot()
	if len(statuses) != 1 || statuses[0].Launches != 1 || statuses[0].Failures != 0 {
		t.Fatalf("pool snapshot = %+v, want one launch and no failure", statuses)
	}
}

// assertHint checks one MCP tool hint, including its presence.
func assertHint(t *testing.T, label string, got *bool, want bool) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s is absent, want %v", label, want)
	}
	if *got != want {
		t.Fatalf("%s = %v, want %v", label, *got, want)
	}
}
