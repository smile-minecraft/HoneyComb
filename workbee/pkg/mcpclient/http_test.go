package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// roundTripFunc adapts a function to http.RoundTripper so tests can answer
// requests without opening a socket.
type roundTripFunc func(*http.Request) (*http.Response, error)

// RoundTrip implements http.RoundTripper.
func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

// capturedHTTPRequest is one request the fake endpoint received.
type capturedHTTPRequest struct {
	Headers http.Header
	Body    []byte
}

// recordingHTTPRoute builds a RoundTripper that answers with reply and records
// every request it receives.
func recordingHTTPRoute(t *testing.T, reply func(request capturedHTTPRequest) *http.Response) (http.RoundTripper, *[]capturedHTTPRequest) {
	t.Helper()
	var (
		mu       sync.Mutex
		captured []capturedHTTPRequest
	)
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		record := capturedHTTPRequest{Headers: request.Header.Clone(), Body: body}
		mu.Lock()
		captured = append(captured, record)
		mu.Unlock()
		return reply(record), nil
	})
	return transport, &captured
}

// jsonResponse builds a JSON response with the supplied body and status.
func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// rpcResult builds a JSON-RPC response envelope for id.
func rpcResult(t *testing.T, id int64, result any) string {
	t.Helper()
	payload, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("encode result: %v", err)
	}
	envelope := rpcMessage{
		JSONRPC: jsonrpcVersion,
		ID:      json.RawMessage(int64Text(t, id)),
		Result:  payload,
	}
	encoded, err := json.Marshal(envelope)
	if err != nil {
		t.Fatalf("encode envelope: %v", err)
	}
	return string(encoded)
}

// int64Text renders id as a JSON number.
func int64Text(t *testing.T, id int64) string {
	t.Helper()
	encoded, err := json.Marshal(id)
	if err != nil {
		t.Fatalf("encode id: %v", err)
	}
	return string(encoded)
}

// requestID reads the JSON-RPC id of one captured request.
func requestID(t *testing.T, body []byte) int64 {
	t.Helper()
	var msg rpcMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		t.Fatalf("decode captured request: %v", err)
	}
	id, ok := decodeID(msg.ID)
	if !ok {
		t.Fatalf("captured request carries no id: %s", body)
	}
	return id
}

func TestHTTPTransportInitializeAndHeaders(t *testing.T) {
	t.Parallel()
	var (
		mu             sync.Mutex
		seenHeaders    []http.Header
		protocolHeader []string
	)
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			t.Errorf("decode request: %v", err)
		}
		mu.Lock()
		seenHeaders = append(seenHeaders, request.Header.Clone())
		protocolHeader = append(protocolHeader, request.Header.Get("MCP-Protocol-Version"))
		mu.Unlock()
		if len(msg.ID) == 0 {
			// notifications/initialized is acknowledged with an empty body.
			return &http.Response{
				StatusCode: http.StatusAccepted,
				Status:     "202 Accepted",
				Header:     http.Header{"Mcp-Session-Id": []string{"session-42"}},
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}
		response := jsonResponse(http.StatusOK, rpcResult(t, decodeOrZero(t, msg.ID), map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]string{"name": "remote-mcp", "version": "9.9.9"},
		}))
		response.Header.Set("Mcp-Session-Id", "session-42")
		return response, nil
	})

	client, err := New(Options{
		Spec: protocol.MCPServerSpec{
			Name:    "remote",
			URL:     "https://mcp.internal.example/rpc?token=super-secret-token",
			Headers: map[string]string{"Authorization": "Bearer super-secret-token"},
		},
		RoundTripper: transport,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	result, err := client.Initialize(context.Background())
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if result.ProtocolVersion != "2025-03-26" || result.ServerInfo.Name != "remote-mcp" {
		t.Fatalf("initialize result = %+v", result)
	}

	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seenHeaders) != 3 {
		t.Fatalf("requests = %d, want initialize, notifications/initialized and tools/list", len(seenHeaders))
	}
	for i, headers := range seenHeaders {
		if headers.Get("Authorization") != "Bearer super-secret-token" {
			t.Fatalf("request %d is missing the configured Authorization header", i)
		}
		if headers.Get("Content-Type") != jsonRPCContentType {
			t.Fatalf("request %d Content-Type = %q", i, headers.Get("Content-Type"))
		}
		if !strings.Contains(headers.Get("Accept"), acceptEventStream) {
			t.Fatalf("request %d Accept = %q, want the event stream type", i, headers.Get("Accept"))
		}
	}
	if seenHeaders[1].Get("Mcp-Session-Id") != "session-42" {
		t.Fatalf("follow-up request session id = %q, want session-42", seenHeaders[1].Get("Mcp-Session-Id"))
	}
	if protocolHeader[0] != "" {
		t.Fatalf("initialize request protocol header = %q, want empty before negotiation", protocolHeader[0])
	}
	if protocolHeader[2] != "2025-03-26" {
		t.Fatalf("post handshake protocol header = %q, want 2025-03-26", protocolHeader[2])
	}
}

// decodeOrZero reads a JSON-RPC id and ignores malformed values.
func decodeOrZero(t *testing.T, raw json.RawMessage) int64 {
	t.Helper()
	id, _ := decodeID(raw)
	return id
}

func TestHTTPTransportDecodesEventStream(t *testing.T) {
	t.Parallel()
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			t.Errorf("decode request: %v", err)
		}
		id := decodeOrZero(t, msg.ID)
		stream := "event: message\ndata: " + rpcResult(t, id, map[string]any{
			"tools": []map[string]any{{"name": "search", "description": "find"}},
		}) + "\n\n"
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{"Content-Type": []string{acceptEventStream}},
			Body:       io.NopCloser(strings.NewReader(stream)),
		}, nil
	})

	client, err := New(Options{
		Spec:         protocol.MCPServerSpec{Name: "streaming", URL: "https://mcp.internal.example/rpc"},
		RoundTripper: transport,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "search" {
		t.Fatalf("tools = %+v", tools)
	}
}

func TestHTTPTransportErrorDoesNotLeakSecrets(t *testing.T) {
	t.Parallel()
	const secret = "Bearer super-secret-token"
	transport, captured := recordingHTTPRoute(t, func(capturedHTTPRequest) *http.Response {
		return jsonResponse(http.StatusUnauthorized, `{"error":"invalid_token"}`)
	})
	client, err := New(Options{
		Spec: protocol.MCPServerSpec{
			Name:    "remote",
			URL:     "https://user:hunter2@mcp.internal.example/rpc?api_key=super-secret-token",
			Headers: map[string]string{"Authorization": secret},
		},
		RoundTripper: transport,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	_, err = client.ListTools(context.Background())
	if err == nil {
		t.Fatal("ListTools error = nil, want an HTTP status failure")
	}
	message := err.Error()
	for _, fragment := range []string{"super-secret-token", "password", "api_key"} {
		if strings.Contains(message, fragment) {
			t.Fatalf("error %q leaks %q", message, fragment)
		}
	}
	if !strings.Contains(message, "401") {
		t.Fatalf("error %q does not report the HTTP status", message)
	}
	if len(*captured) != 1 {
		t.Fatalf("requests = %d, want 1", len(*captured))
	}
}

func TestHTTPTransportRedactsURLParseAndTransportErrors(t *testing.T) {
	t.Parallel()
	_, err := newHTTPTransport("://bad?token=PARSEESECRET", nil, nil, 0)
	if err == nil {
		t.Fatal("newHTTPTransport error = nil, want parse error")
	}
	if strings.Contains(err.Error(), "PARSEESECRET") {
		t.Fatalf("parse error %q leaks query token", err.Error())
	}

	client, err := New(Options{
		Spec: protocol.MCPServerSpec{
			Name: "failing",
			URL:  "http://127.0.0.1:1/mcp?token=SUPERSECRET",
		},
		RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return nil, errors.New("connection refused")
		}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	_, err = client.ListTools(context.Background())
	if err == nil {
		t.Fatal("ListTools error = nil, want transport error")
	}
	if strings.Contains(err.Error(), "SUPERSECRET") {
		t.Fatalf("transport error %q leaks query token", err.Error())
	}

	deadlineClient, err := New(Options{
		Spec: protocol.MCPServerSpec{
			Name: "deadline",
			URL:  "http://127.0.0.1:1/mcp?token=SUPERSECRET",
		},
		RoundTripper: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return nil, context.DeadlineExceeded
		}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = deadlineClient.Close() })

	_, err = deadlineClient.ListTools(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("transport error = %v, want context.DeadlineExceeded", err)
	}
	if strings.Contains(err.Error(), "SUPERSECRET") {
		t.Fatalf("deadline error %q leaks query token", err.Error())
	}
}

func TestHTTPTransportRejectsOversizedResponse(t *testing.T) {
	t.Parallel()
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusOK, "{"+strings.Repeat(" ", 512)+"}"), nil
	})
	client, err := New(Options{
		Spec:            protocol.MCPServerSpec{Name: "verbose", URL: "https://mcp.internal.example/rpc"},
		RoundTripper:    transport,
		MaxMessageBytes: 128,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	if _, err := client.ListTools(context.Background()); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("ListTools error = %v, want ErrResponseTooLarge", err)
	}
}

func TestHTTPTransportRejectsMissingResponse(t *testing.T) {
	t.Parallel()
	transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusOK, rpcResult(t, 999, map[string]any{"tools": []any{}})), nil
	})
	client, err := New(Options{
		Spec:         protocol.MCPServerSpec{Name: "mismatched", URL: "https://mcp.internal.example/rpc"},
		RoundTripper: transport,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	if _, err := client.ListTools(context.Background()); !errors.Is(err, ErrProtocol) {
		t.Fatalf("ListTools error = %v, want ErrProtocol", err)
	}
}

func TestNewHTTPTransportValidatesSpec(t *testing.T) {
	t.Parallel()
	if _, err := New(Options{Spec: protocol.MCPServerSpec{Name: "ftp", URL: "ftp://mcp.internal.example/rpc"}}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("New with a non HTTP url error = %v, want ErrInvalidConfig", err)
	}
	if _, err := New(Options{Spec: protocol.MCPServerSpec{Name: "empty", URL: "https://"}}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("New with a hostless url error = %v, want ErrInvalidConfig", err)
	}
}

func TestHTTPTransportAgainstTestServer(t *testing.T) {
	t.Parallel()
	server := newFakeMCP()
	server.tools = defaultTools()
	server.callResult = wireCallResult{Content: []wireContent{{Type: "text", Text: "ok"}}}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
			return
		}
		if r.Header.Get("Authorization") != "Bearer local-token" {
			t.Errorf("Authorization header missing: %q", r.Header.Get("Authorization"))
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		server.record(msg.Method, msg.Params)
		if len(msg.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result, rpcErr := server.answer(msg.Method, msg.Params)
		reply := rpcMessage{JSONRPC: jsonrpcVersion, ID: msg.ID}
		if rpcErr != nil {
			reply.Error = rpcErr
		} else {
			payload, err := json.Marshal(result)
			if err != nil {
				t.Errorf("encode result: %v", err)
				return
			}
			reply.Result = payload
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "local-session")
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Errorf("encode reply: %v", err)
		}
	})

	endpoint := httptest.NewServer(handler)
	t.Cleanup(endpoint.Close)

	client, err := New(Options{
		Spec: protocol.MCPServerSpec{
			Name:    "local",
			URL:     endpoint.URL + "/mcp",
			Headers: map[string]string{"Authorization": "Bearer local-token"},
		},
		RoundTripper: endpoint.Client().Transport,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	if _, err := client.Initialize(context.Background()); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 3 {
		t.Fatalf("len(tools) = %d, want 3", len(tools))
	}
	result, err := client.CallTool(context.Background(), "search", json.RawMessage(`{"query":"x"}`))
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if result.Text() != "ok" {
		t.Fatalf("CallTool text = %q, want ok", result.Text())
	}
}
