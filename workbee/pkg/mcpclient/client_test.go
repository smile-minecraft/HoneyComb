package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestNewValidatesSpec(t *testing.T) {
	t.Parallel()
	if _, err := New(Options{Spec: protocol.MCPServerSpec{Command: "server"}}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("New without a name error = %v, want ErrInvalidConfig", err)
	}
	if _, err := New(Options{Spec: protocol.MCPServerSpec{Name: "empty"}}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("New without a transport error = %v, want ErrInvalidConfig", err)
	}
}

func TestNewProcessTransportFailureIsReported(t *testing.T) {
	t.Parallel()
	_, err := New(Options{Spec: protocol.MCPServerSpec{
		Name:    "missing",
		Command: "workbee-definitely-not-a-real-binary",
	}})
	if err == nil {
		t.Fatal("New with a missing command = nil error, want a start failure")
	}
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("New error = %v, want ErrInvalidConfig", err)
	}
}

func TestInitializeHandshake(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	server.instructions = "call tools/list first"
	client := newPipeClient(t, pipeSpec("primary"), server)
	ctx := context.Background()

	result, err := client.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if result.ProtocolVersion != DefaultProtocolVersion {
		t.Fatalf("ProtocolVersion = %q, want %q", result.ProtocolVersion, DefaultProtocolVersion)
	}
	if result.ServerInfo.Name != "fake-mcp" || result.ServerInfo.Version != "1.2.3" {
		t.Fatalf("ServerInfo = %+v, want fake-mcp 1.2.3", result.ServerInfo)
	}
	if result.Instructions != "call tools/list first" {
		t.Fatalf("Instructions = %q", result.Instructions)
	}
	if !client.Initialized() {
		t.Fatal("Initialized() = false after a successful handshake")
	}
	if client.ServerInfo().Name != "fake-mcp" || client.Instructions() != "call tools/list first" {
		t.Fatalf("cached handshake values are wrong: %+v %q", client.ServerInfo(), client.Instructions())
	}

	// The handshake sends initialize with the requested protocol version and a
	// notifications/initialized follow-up, then caches the result. The
	// notification has no reply, so the test waits for the server to read it.
	waitForMethod(t, server, methodInitialized, 1)
	calls := server.recorded()
	if len(calls) != 2 || calls[0].Method != methodInitialize || calls[1].Method != methodInitialized {
		t.Fatalf("handshake calls = %+v, want initialize then notifications/initialized", calls)
	}
	if len(calls[1].Params) != 0 {
		t.Fatalf("notifications/initialized params = %s, want none", calls[1].Params)
	}
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
		ClientInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	if err := json.Unmarshal(calls[0].Params, &params); err != nil {
		t.Fatalf("decode initialize params: %v", err)
	}
	if params.ProtocolVersion != DefaultProtocolVersion || params.ClientInfo.Name != DefaultClientName {
		t.Fatalf("initialize params = %+v", params)
	}

	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("second Initialize: %v", err)
	}
	if got := server.count(methodInitialize); got != 1 {
		t.Fatalf("initialize requests = %d, want 1 (cached)", got)
	}
}

func TestInitializeSurfacesRequestError(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	server.initErr = &rpcError{Code: CodeInvalidParams, Message: "unsupported revision"}
	client := newPipeClient(t, pipeSpec("primary"), server)

	_, err := client.Initialize(context.Background())
	var requestErr *RequestError
	if !errors.As(err, &requestErr) {
		t.Fatalf("Initialize error = %v, want *RequestError", err)
	}
	if requestErr.Code != CodeInvalidParams || requestErr.Method != methodInitialize {
		t.Fatalf("RequestError = %+v", requestErr)
	}
	if client.Initialized() {
		t.Fatal("Initialized() = true after a failed handshake")
	}
}

func TestListToolsFollowsPagination(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	server.tools = defaultTools()
	server.toolPageSize = 2
	client := newPipeClient(t, pipeSpec("primary"), server)

	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 3 {
		t.Fatalf("len(tools) = %d, want 3", len(tools))
	}
	if server.count(methodListTools) != 2 {
		t.Fatalf("tools/list requests = %d, want 2 pages", server.count(methodListTools))
	}
	if tools[0].Name != "search" || tools[2].Name != "health" {
		t.Fatalf("tool names = %q, %q", tools[0].Name, tools[2].Name)
	}
	if string(tools[0].InputSchema) != `{"type":"object"}` {
		t.Fatalf("InputSchema = %s", tools[0].InputSchema)
	}
	if hint, ok := tools[0].ReadOnlyHint(); !ok || !hint {
		t.Fatalf("search ReadOnlyHint = %v, %v, want true, true", hint, ok)
	}
	if hint, ok := tools[1].ReadOnlyHint(); !ok || hint {
		t.Fatalf("write_note ReadOnlyHint = %v, %v, want false, true", hint, ok)
	}
	if _, ok := tools[2].ReadOnlyHint(); ok {
		t.Fatal("health ReadOnlyHint reported an annotation it never carried")
	}
}

func TestListToolsRejectsUnnamedTool(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	server.tools = []wireTool{{Description: "anonymous"}}
	client := newPipeClient(t, pipeSpec("primary"), server)

	if _, err := client.ListTools(context.Background()); !errors.Is(err, ErrProtocol) {
		t.Fatalf("ListTools error = %v, want ErrProtocol", err)
	}
}

func TestCallTool(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	server.callResult = wireCallResult{
		Content: []wireContent{
			{Type: "text", Text: "first"},
			{Type: "image", MIMEType: "image/png", Data: "aGk="},
			{Type: "resource", Resource: &struct {
				URI      string `json:"uri"`
				MIMEType string `json:"mimeType"`
				Text     string `json:"text"`
			}{URI: "file:///a.txt", MIMEType: "text/plain", Text: "second"}},
		},
		StructuredContent: json.RawMessage(`{"total":2}`),
	}
	client := newPipeClient(t, pipeSpec("primary"), server)

	result, err := client.CallTool(context.Background(), "search", json.RawMessage(`{"query":"mcp"}`))
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if result.IsError {
		t.Fatal("IsError = true for a healthy tool result")
	}
	if len(result.Content) != 3 {
		t.Fatalf("len(Content) = %d, want 3", len(result.Content))
	}
	if result.Content[1].MIMEType != "image/png" || result.Content[1].Data != "aGk=" {
		t.Fatalf("image item = %+v", result.Content[1])
	}
	if result.Content[2].URI != "file:///a.txt" || result.Content[2].Text != "second" {
		t.Fatalf("resource item = %+v", result.Content[2])
	}
	if result.Text() != "first\nsecond" {
		t.Fatalf("Text() = %q, want %q", result.Text(), "first\nsecond")
	}
	if string(result.StructuredContent) != `{"total":2}` {
		t.Fatalf("StructuredContent = %s", result.StructuredContent)
	}

	calls := server.recorded()
	if len(calls) != 1 {
		t.Fatalf("recorded calls = %d, want 1", len(calls))
	}
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(calls[0].Params, &params); err != nil {
		t.Fatalf("decode tools/call params: %v", err)
	}
	if params.Name != "search" || string(params.Arguments) != `{"query":"mcp"}` {
		t.Fatalf("tools/call params = %+v", params)
	}
}

func TestCallToolReportsToolError(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	server.callResult = wireCallResult{
		Content: []wireContent{{Type: "text", Text: "path is outside the workspace"}},
		IsError: true,
	}
	client := newPipeClient(t, pipeSpec("primary"), server)

	result, err := client.CallTool(context.Background(), "search", nil)
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if !result.IsError {
		t.Fatal("IsError = false for a failed tool call")
	}
	if result.Text() != "path is outside the workspace" {
		t.Fatalf("Text() = %q", result.Text())
	}

	calls := server.recorded()
	var params struct {
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(calls[0].Params, &params); err != nil {
		t.Fatalf("decode tools/call params: %v", err)
	}
	if string(params.Arguments) != "{}" {
		t.Fatalf("default arguments = %s, want {}", params.Arguments)
	}
}

func TestCallToolRejectsInvalidArguments(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	client := newPipeClient(t, pipeSpec("primary"), server)

	if _, err := client.CallTool(context.Background(), "", nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("empty tool name error = %v, want ErrInvalidConfig", err)
	}
	if _, err := client.CallTool(context.Background(), "search", json.RawMessage("{")); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("invalid arguments error = %v, want ErrInvalidConfig", err)
	}
	if got := len(server.recorded()); got != 0 {
		t.Fatalf("server received %d requests, want 0", got)
	}
}

func TestCallToolSurfacesRequestError(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	server.callErr = &rpcError{Code: CodeInternalError, Message: "index offline"}
	client := newPipeClient(t, pipeSpec("primary"), server)

	_, err := client.CallTool(context.Background(), "search", nil)
	var requestErr *RequestError
	if !errors.As(err, &requestErr) {
		t.Fatalf("CallTool error = %v, want *RequestError", err)
	}
	if requestErr.Code != CodeInternalError || requestErr.Message != "index offline" {
		t.Fatalf("RequestError = %+v", requestErr)
	}
	if !strings.Contains(err.Error(), "tools/call") {
		t.Fatalf("error %q does not name the failing method", err)
	}
}

func TestCallContextCancellation(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	server.slow = 200 * time.Millisecond
	client := newPipeClient(t, pipeSpec("primary"), server)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := client.CallTool(ctx, "search", nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CallTool error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("cancelled call took %v", elapsed)
	}
}

func TestConcurrentCallsShareOneStream(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	server.toolHandler = func(name string, arguments json.RawMessage) (wireCallResult, *rpcError) {
		return wireCallResult{Content: []wireContent{{Type: "text", Text: name + ":" + string(arguments)}}}, nil
	}
	client := newPipeClient(t, pipeSpec("primary"), server)

	const workers = 24
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			args, err := json.Marshal(map[string]int{"index": index})
			if err != nil {
				errs <- err
				return
			}
			result, err := client.CallTool(context.Background(), "search", args)
			if err != nil {
				errs <- err
				return
			}
			want := "search:" + string(args)
			if result.Text() != want {
				errs <- errors.New("unexpected result " + result.Text() + ", want " + want)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent call: %v", err)
	}
	if got := server.count(methodCallTool); got != workers {
		t.Fatalf("tools/call requests = %d, want %d", got, workers)
	}
}

func TestCloseIsIdempotentAndReleasesGoroutines(t *testing.T) {
	baseline := runtime.NumGoroutine()

	server := newFakeMCP()
	clientConn, serverConn := net.Pipe()
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		defer func() { _ = serverConn.Close() }()
		server.serve(t, serverConn)
	}()
	client, err := New(Options{Spec: pipeSpec("primary"), Stdio: clientConn, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := client.Initialize(context.Background()); err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	<-serverDone
	waitForGoroutines(t, baseline)

	if _, err := client.CallTool(context.Background(), "search", nil); !errors.Is(err, ErrClientClosed) {
		t.Fatalf("CallTool after Close error = %v, want ErrClientClosed", err)
	}
	if _, err := client.Initialize(context.Background()); !errors.Is(err, ErrClientClosed) {
		t.Fatalf("Initialize after Close error = %v, want ErrClientClosed", err)
	}
}

func TestCloseUnblocksPendingCall(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	server.slow = 2 * time.Second
	clientConn, serverConn := net.Pipe()
	go func() {
		defer func() { _ = serverConn.Close() }()
		server.serve(t, serverConn)
	}()
	client, err := New(Options{Spec: pipeSpec("primary"), Stdio: clientConn, Timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	results := make(chan error, 1)
	go func() {
		_, callErr := client.CallTool(context.Background(), "search", nil)
		results <- callErr
	}()
	time.Sleep(30 * time.Millisecond)
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case callErr := <-results:
		if callErr == nil {
			t.Fatal("pending call returned nil error after Close")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pending call stayed blocked after Close")
	}
}

func TestSpecAccessorsAndReadOnlyPassthrough(t *testing.T) {
	t.Parallel()
	spec := protocol.MCPServerSpec{
		Name:     "docs",
		URL:      "https://mcp.internal.example/rpc",
		Scopes:   []string{"docs:read"},
		ReadOnly: true,
		Headers:  map[string]string{"Authorization": "Bearer super-secret-token", "X-Trace": "on"},
	}
	client, err := New(Options{
		Spec: spec,
		RoundTripper: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("not used")
		}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	if !client.ReadOnly() {
		t.Fatal("ReadOnly() = false, want the spec marker to pass through")
	}
	if client.Name() != "docs" {
		t.Fatalf("Name() = %q", client.Name())
	}
	if scopes := client.Scopes(); len(scopes) != 1 || scopes[0] != "docs:read" {
		t.Fatalf("Scopes() = %v", scopes)
	}
	names := client.HeaderNames()
	if len(names) != 2 || names[0] != "Authorization" || names[1] != "X-Trace" {
		t.Fatalf("HeaderNames() = %v", names)
	}
	for _, name := range names {
		if strings.Contains(name, "super-secret-token") {
			t.Fatalf("HeaderNames() leaked a header value: %v", names)
		}
	}

	// Mutating the caller value later must not change the connected client.
	spec.Scopes[0] = "docs:write"
	spec.Headers["Authorization"] = "Bearer rotated"
	if got := client.Scopes(); got[0] != "docs:read" {
		t.Fatalf("Scopes() = %v after caller mutation, want a defensive copy", got)
	}
	if client.Spec().Headers["Authorization"] != "Bearer super-secret-token" {
		t.Fatal("Spec() did not return a defensive copy of the headers")
	}
}
func TestClientPing(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	client := newPipeClient(t, pipeSpec("ping"), server)
	if _, err := client.Initialize(context.Background()); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if err := client.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if got := server.count(methodPing); got != 1 {
		t.Fatalf("ping requests = %d, want 1", got)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := client.Ping(context.Background()); !errors.Is(err, ErrClientClosed) {
		t.Fatalf("Ping on a closed client = %v, want ErrClientClosed", err)
	}
}

func TestToolHintsExposeEveryAnnotation(t *testing.T) {
	t.Parallel()
	tool := Tool{Name: "delete_repo", Annotations: json.RawMessage(`{"readOnlyHint":false,"destructiveHint":true,"idempotentHint":false}`)}
	hints := tool.Hints()
	if hints.ReadOnlyHint == nil || *hints.ReadOnlyHint {
		t.Fatalf("readOnlyHint = %v, want an explicit false", hints.ReadOnlyHint)
	}
	if hints.DestructiveHint == nil || !*hints.DestructiveHint {
		t.Fatalf("destructiveHint = %v, want an explicit true", hints.DestructiveHint)
	}
	if hints.IdempotentHint == nil || *hints.IdempotentHint {
		t.Fatalf("idempotentHint = %v, want an explicit false", hints.IdempotentHint)
	}

	absent := Tool{Name: "no_annotations"}.Hints()
	if absent.ReadOnlyHint != nil || absent.DestructiveHint != nil || absent.IdempotentHint != nil {
		t.Fatalf("hints of a tool without annotations = %+v, want every hint absent", absent)
	}

	malformed := Tool{Name: "malformed", Annotations: json.RawMessage(`{"readOnlyHint":`)}.Hints()
	if malformed.ReadOnlyHint != nil || malformed.DestructiveHint != nil || malformed.IdempotentHint != nil {
		t.Fatalf("hints of a malformed annotation document = %+v, want every hint absent", malformed)
	}
}
