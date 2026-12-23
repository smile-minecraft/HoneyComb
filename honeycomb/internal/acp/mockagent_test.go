package acp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Environment switches that turn the test binary into a mock ACP agent.
const (
	mockServerEnv      = "HONEYCOMB_ACP_TEST_SERVER"
	mockLoadSessionEnv = "HONEYCOMB_ACP_TEST_SESSION_LOAD"
	mockBlockPromptEnv = "HONEYCOMB_ACP_TEST_BLOCK_PROMPT"
	mockFailEnv        = "HONEYCOMB_ACP_TEST_FAIL_START"
	// mockEnvProbeEnv carries a comma-separated list of environment names the
	// mock agent reports back as a JSON object in the session echo.
	mockEnvProbeEnv = "HONEYCOMB_ACP_TEST_ENV_PROBE"
)

// mockConfig controls the behaviour of the mock ACP agent.
type mockConfig struct {
	// LoadSession reports whether initialize advertises session/load support.
	LoadSession bool
	// BlockPrompt makes session/prompt wait for session/cancel before answering.
	BlockPrompt bool
	// Prelude is the startup chatter the agent announces in the session/new
	// result (_meta.piAcp.startupInfo) and then sends as an agent_message_chunk
	// before its first answer, the way pi-acp does.
	Prelude string
	// Answer is all the agent says to a prompt, instead of its usual reply.
	Answer string
}

// TestMain re-executes the test binary as a mock ACP agent when the server
// environment switch is set, which is how the subprocess transport test runs.
func TestMain(m *testing.M) {
	if os.Getenv(mockServerEnv) == "1" {
		if os.Getenv(mockFailEnv) == "1" {
			fmt.Fprintln(os.Stderr, "mock agent: missing credentials for provider")
			fmt.Fprintln(os.Stderr, "mock agent: set MOCK_API_KEY and retry")
			os.Exit(1)
		}
		cfg := mockConfig{
			LoadSession: os.Getenv(mockLoadSessionEnv) == "1",
			BlockPrompt: os.Getenv(mockBlockPromptEnv) == "1",
		}
		if err := serveMockAgent(os.Stdin, os.Stdout, cfg); err != nil {
			fmt.Fprintln(os.Stderr, "mock agent failed:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// mockAgent is a minimal ACP agent that speaks newline-delimited JSON-RPC 2.0.
type mockAgent struct {
	cfg mockConfig
	enc *json.Encoder

	mu          sync.Mutex
	nextSession int
	pending     map[string]string
	preludeSent bool
}

// serveMockAgent answers ACP requests from in until the stream closes.
func serveMockAgent(in io.Reader, out io.Writer, cfg mockConfig) error {
	agent := &mockAgent{
		cfg:     cfg,
		enc:     json.NewEncoder(out),
		pending: make(map[string]string),
	}
	decoder := json.NewDecoder(in)
	for {
		var message rpcMessage
		if err := decoder.Decode(&message); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, os.ErrClosed) {
				return nil
			}
			return err
		}
		if err := agent.handle(&message); err != nil {
			return err
		}
	}
}

// handle dispatches one incoming message.
func (a *mockAgent) handle(message *rpcMessage) error {
	switch message.Method {
	case "initialize":
		return a.respond(message.ID, map[string]any{
			"protocolVersion": acpProtocolVersion,
			"agentCapabilities": map[string]any{
				"loadSession":        a.cfg.LoadSession,
				"promptCapabilities": map[string]any{"image": false, "audio": false, "embeddedContext": false},
				"mcpCapabilities":    map[string]any{"http": false, "sse": false},
			},
			"agentInfo": map[string]any{"name": "mock-agent", "version": "0.1.0"},
		})
	case "session/new":
		a.mu.Lock()
		a.nextSession++
		sessionID := fmt.Sprintf("mock-session-%d", a.nextSession)
		a.mu.Unlock()
		if err := a.notify(sessionID, map[string]any{
			"sessionUpdate": "status",
			"text":          "created " + mockSessionEcho(message.Params),
		}); err != nil {
			return err
		}
		result := map[string]any{"sessionId": sessionID}
		if a.cfg.Prelude != "" {
			result["_meta"] = map[string]any{
				"piAcp": map[string]any{"startupInfo": a.cfg.Prelude},
			}
		}
		return a.respond(message.ID, result)
	case "session/load":
		if !a.cfg.LoadSession {
			return a.respondError(message.ID, rpcCodeMethodNotFound, "session/load is not supported")
		}
		var params struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(message.Params, &params); err != nil {
			return a.respondError(message.ID, rpcCodeParseError, err.Error())
		}
		if err := a.notify(params.SessionID, map[string]any{
			"sessionUpdate": "status",
			"text":          "reloaded " + mockSessionEcho(message.Params),
		}); err != nil {
			return err
		}
		return a.respond(message.ID, map[string]any{"sessionId": params.SessionID})
	case "session/prompt":
		return a.handlePrompt(message)
	case "session/cancel":
		return a.handleCancel(message)
	default:
		if len(message.ID) > 0 {
			return a.respondError(message.ID, rpcCodeMethodNotFound, "unknown method "+message.Method)
		}
		return nil
	}
}

// handlePrompt either answers immediately with a scripted turn or waits for a
// session/cancel notification.
func (a *mockAgent) handlePrompt(message *rpcMessage) error {
	var params struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(message.Params, &params); err != nil {
		return a.respondError(message.ID, rpcCodeParseError, err.Error())
	}
	text := ""
	for _, block := range params.Prompt {
		text += block.Text
	}
	if a.cfg.BlockPrompt {
		if err := a.notify(params.SessionID, map[string]any{
			"sessionUpdate": "thinking",
			"text":          "waiting for cancel",
		}); err != nil {
			return err
		}
		a.mu.Lock()
		a.pending[params.SessionID] = string(message.ID)
		a.mu.Unlock()
		return nil
	}
	if a.cfg.Answer != "" {
		if err := a.notify(params.SessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": a.cfg.Answer},
		}); err != nil {
			return err
		}
		return a.respond(message.ID, map[string]any{"stopReason": "end_turn"})
	}
	if a.cfg.Prelude != "" {
		a.mu.Lock()
		prelude := !a.preludeSent
		a.preludeSent = true
		a.mu.Unlock()
		if prelude {
			if err := a.notify(params.SessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": a.cfg.Prelude},
			}); err != nil {
				return err
			}
		}
	}
	for _, update := range promptUpdates(text) {
		if err := a.notify(params.SessionID, update); err != nil {
			return err
		}
	}
	return a.respond(message.ID, map[string]any{"stopReason": "end_turn"})
}

// handleCancel answers the blocked prompt of a session with stopReason cancelled.
func (a *mockAgent) handleCancel(message *rpcMessage) error {
	var params struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(message.Params, &params); err != nil {
		return nil
	}
	a.mu.Lock()
	id, ok := a.pending[params.SessionID]
	if ok {
		delete(a.pending, params.SessionID)
	}
	a.mu.Unlock()
	if !ok {
		return nil
	}
	return a.respond(json.RawMessage(id), map[string]any{"stopReason": "cancelled"})
}

// promptUpdates is the scripted session/update sequence of one mock turn.
func promptUpdates(text string) []map[string]any {
	return []map[string]any{
		{"sessionUpdate": "thinking", "text": "considering the request"},
		{
			"sessionUpdate": "tool_call",
			"toolName":      "read_file",
			"title":         "Read README",
			"toolInput":     map[string]any{"path": "README.md"},
		},
		{
			"sessionUpdate": "tool_result",
			"toolName":      "read_file",
			"toolOutput":    "ok",
			"durationMs":    12,
		},
		{
			"sessionUpdate": "file_change",
			"filePath":      "README.md",
			"diffSummary":   "+1 -1",
		},
		{
			"sessionUpdate": "subagent_report",
			"subagent": map[string]any{
				"runId":      "run-1",
				"role":       protocol.RunRoleReviewer,
				"title":      "Review diff",
				"verdict":    string(protocol.VerdictApprove),
				"summary":    "looks good",
				"durationMs": 30,
			},
		},
		{"sessionUpdate": "text", "text": "done: " + text},
		{"sessionUpdate": "status", "text": "completed"},
	}
}

// notify sends a session/update notification in the canonical ACP shape.
func (a *mockAgent) notify(sessionID string, update map[string]any) error {
	params, err := json.Marshal(map[string]any{"sessionId": sessionID, "update": update})
	if err != nil {
		return err
	}
	return a.write(rpcMessage{JSONRPC: jsonRPCVersion, Method: "session/update", Params: params})
}

// respond sends a successful JSON-RPC response.
func (a *mockAgent) respond(id json.RawMessage, result any) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return a.write(rpcMessage{JSONRPC: jsonRPCVersion, ID: id, Result: data})
}

// respondError sends a JSON-RPC error response.
func (a *mockAgent) respondError(id json.RawMessage, code int, message string) error {
	return a.write(rpcMessage{JSONRPC: jsonRPCVersion, ID: id, Error: &RPCError{Code: code, Message: message}})
}

// write serialises one message onto the stream.
func (a *mockAgent) write(message rpcMessage) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.enc.Encode(message)
}

// mockSessionEcho renders the session request fields the tests assert on.
func mockSessionEcho(params json.RawMessage) string {
	var payload struct {
		Cwd          string `json:"cwd"`
		Model        string `json:"model"`
		ThoughtLevel string `json:"thoughtLevel"`
		MCPServers   []struct {
			Name string `json:"name"`
		} `json:"mcpServers"`
	}
	_ = json.Unmarshal(params, &payload)
	names := make([]string, 0, len(payload.MCPServers))
	for _, server := range payload.MCPServers {
		names = append(names, server.Name)
	}
	parts := []string{
		"cwd=" + payload.Cwd,
		"mcp=" + strings.Join(names, ","),
		"env=" + os.Getenv(MCPConfigEnvVar),
	}
	if payload.Model != "" {
		parts = append(parts, "model="+payload.Model)
	}
	if payload.ThoughtLevel != "" {
		parts = append(parts, "thought="+payload.ThoughtLevel)
	}
	if probe := os.Getenv(mockEnvProbeEnv); probe != "" {
		reported := make(map[string]string)
		for _, name := range strings.Split(probe, ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			value, ok := os.LookupEnv(name)
			if !ok {
				value = "<unset>"
			}
			reported[name] = value
		}
		if raw, err := json.Marshal(reported); err == nil {
			parts = append(parts, "probe="+string(raw))
		}
	}
	return strings.Join(parts, ";")
}

// pipeStream joins the client side of two io.Pipes into an io.ReadWriteCloser.
type pipeStream struct {
	reader    *io.PipeReader
	writer    *io.PipeWriter
	closeOnce sync.Once
}

func (s *pipeStream) Read(p []byte) (int, error)  { return s.reader.Read(p) }
func (s *pipeStream) Write(p []byte) (int, error) { return s.writer.Write(p) }

func (s *pipeStream) Close() error {
	s.closeOnce.Do(func() {
		_ = s.writer.Close()
		_ = s.reader.Close()
	})
	return nil
}

// startPipeAgent runs the mock ACP agent in-process over pipes and returns the
// client side of the connection. The agent goroutine is joined on cleanup.
func startPipeAgent(t *testing.T, cfg mockConfig) io.ReadWriteCloser {
	t.Helper()
	clientToServerR, clientToServerW := io.Pipe()
	serverToClientR, serverToClientW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = serverToClientW.Close() }()
		_ = serveMockAgent(clientToServerR, serverToClientW, cfg)
	}()
	t.Cleanup(func() {
		_ = clientToServerW.Close()
		<-done
	})
	return &pipeStream{reader: serverToClientR, writer: clientToServerW}
}
