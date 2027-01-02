package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// eventCollector records events delivered by the client handler and republishes
// them on a buffered channel for waitForEvent.
type eventCollector struct {
	mu     sync.Mutex
	events []protocol.AgentStreamEvent
	ch     chan protocol.AgentStreamEvent
}

func newEventCollector() *eventCollector {
	return &eventCollector{ch: make(chan protocol.AgentStreamEvent, 256)}
}

func (c *eventCollector) handle(event protocol.AgentStreamEvent) {
	c.mu.Lock()
	c.events = append(c.events, event)
	c.mu.Unlock()
	select {
	case c.ch <- event:
	default:
	}
}

func (c *eventCollector) snapshot() []protocol.AgentStreamEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]protocol.AgentStreamEvent(nil), c.events...)
}

func (c *eventCollector) kinds() []protocol.AgentStreamEventKind {
	events := c.snapshot()
	kinds := make([]protocol.AgentStreamEventKind, 0, len(events))
	for _, event := range events {
		kinds = append(kinds, event.Kind)
	}
	return kinds
}

func mockCapabilities(id string, dynamicMCP, sessionLoad bool) ProviderCapabilities {
	return ProviderCapabilities{
		ID:                     id,
		DisplayName:            "Mock " + id,
		Command:                "mock",
		SupportsSessionLoad:    sessionLoad,
		SupportsDynamicMCP:     dynamicMCP,
		SupportsModelSelection: true,
		SupportsThoughtLevel:   true,
	}
}

// TestClientSessionParamsAlwaysCarryMCPServers pins the ACP session/new
// contract: mcpServers is a required array, so providers without dynamic MCP
// still receive an empty list while their configured servers stay isolated.
func TestClientSessionParamsAlwaysCarryMCPServers(t *testing.T) {
	servers := []protocol.MCPServerSpec{{
		Name: "broker", Command: "honeycomb-mcp", Args: []string{"serve"}, Env: map[string]string{"B": "2", "A": "1"},
	}}
	cases := []struct {
		name    string
		dynamic bool
		servers []protocol.MCPServerSpec
		want    []string
	}{
		{"dynamic-with-servers", true, servers, []string{"broker"}},
		{"dynamic-without-servers", true, nil, []string{}},
		{"isolated-with-servers", false, servers, []string{}},
		{"isolated-without-servers", false, nil, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &Client{
				caps:    ProviderCapabilities{ID: "probe", SupportsDynamicMCP: tc.dynamic},
				profile: AgentProfile{ProviderID: "probe", WorkingDir: t.TempDir(), MCPServers: tc.servers},
			}
			data, err := json.Marshal(client.sessionParams(""))
			if err != nil {
				t.Fatalf("marshal sessionParams: %v", err)
			}
			var decoded map[string]json.RawMessage
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatalf("decode sessionParams: %v", err)
			}
			raw, ok := decoded["mcpServers"]
			if !ok {
				t.Fatalf("session/new params = %s, want an explicit mcpServers array", data)
			}
			var got []mcpStdioServer
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("decode mcpServers: %v", err)
			}
			names := make([]string, 0, len(got))
			for _, server := range got {
				names = append(names, server.Name)
				if want := []mcpNameValue{{"A", "1"}, {"B", "2"}}; !slices.Equal(server.Env, want) || !slices.Equal(server.Args, []string{"serve"}) {
					t.Fatalf("server = %+v, want its arguments and the variables %v", server, want)
				}
			}
			if !slices.Equal(names, tc.want) {
				t.Fatalf("mcpServers = %v, want %v (params %s)", names, tc.want, data)
			}
		})
	}
}

func TestClientInitializeSessionPromptLifecycle(t *testing.T) {
	workingDir := t.TempDir()
	caps := mockCapabilities("mock", true, false)
	profile := AgentProfile{
		ProviderID:   caps.ID,
		Model:        "model-a",
		ThoughtLevel: "high",
		WorkingDir:   workingDir,
		MCPServers:   []protocol.MCPServerSpec{{Name: "broker", Command: "honeycomb-mcp"}},
	}
	collector := newEventCollector()
	client, err := NewClient(startPipeAgent(t, mockConfig{}), caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(collector.handle))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	result, err := client.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	if result.ProtocolVersion != acpProtocolVersion {
		t.Fatalf("ProtocolVersion = %d, want %d", result.ProtocolVersion, acpProtocolVersion)
	}
	if result.AgentInfo.Name != "mock-agent" {
		t.Fatalf("AgentInfo.Name = %q, want mock-agent", result.AgentInfo.Name)
	}
	if handshake, ok := client.Handshake(); !ok || handshake.AgentInfo.Name != "mock-agent" {
		t.Fatalf("Handshake() = (%+v, %v), want the stored initialize result", handshake, ok)
	}

	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	if sessionID != "mock-session-1" {
		t.Fatalf("sessionID = %q, want mock-session-1", sessionID)
	}
	created := waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventStatus && strings.Contains(event.Text, "created")
	})
	wantEcho := "cwd=" + workingDir + ";mcp=broker;env=;model=model-a;thought=high"
	if !strings.Contains(created.Text, wantEcho) {
		t.Fatalf("session echo = %q, want it to contain %q", created.Text, wantEcho)
	}

	promptResult, err := client.Prompt(ctx, sessionID, "run the checks")
	if err != nil {
		t.Fatalf("Prompt() error: %v", err)
	}
	if promptResult.StopReason != "end_turn" {
		t.Fatalf("StopReason = %q, want end_turn", promptResult.StopReason)
	}
	completed := waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventStatus && strings.Contains(event.Text, "completed")
	})
	if completed.SessionID != sessionID {
		t.Fatalf("event session = %q, want %q", completed.SessionID, sessionID)
	}

	kinds := collector.kinds()
	wantOrder := []protocol.AgentStreamEventKind{
		protocol.StreamEventThinking,
		protocol.StreamEventToolCall,
		protocol.StreamEventToolResult,
		protocol.StreamEventFileChange,
		protocol.StreamEventSubagentReport,
		protocol.StreamEventText,
		protocol.StreamEventStatus,
	}
	if !containsSubsequence(kinds, wantOrder) {
		t.Fatalf("event kinds %v do not contain the expected turn sequence %v", kinds, wantOrder)
	}

	group, ok := client.Aggregator().Snapshot(sessionID, promptResult.TurnID)
	if !ok {
		t.Fatalf("Aggregator() has no group for turn %q", promptResult.TurnID)
	}
	if group.Status != protocol.TurnStatusCompleted {
		t.Fatalf("group Status = %q, want completed", group.Status)
	}
	if !group.Collapsed {
		t.Fatal("group Collapsed = false, want true after completion")
	}
	if len(group.SubagentResults) != 1 || group.SubagentResults[0].RunID != "run-1" {
		t.Fatalf("subagent results = %+v", group.SubagentResults)
	}
	if group.SubagentResults[0].Role != protocol.RunRoleReviewer || group.SubagentResults[0].Verdict != protocol.VerdictApprove {
		t.Fatalf("subagent card = %+v", group.SubagentResults[0])
	}
	if err := group.Validate(); err != nil {
		t.Fatalf("group failed validation: %v", err)
	}

	if err := client.Cancel(ctx, sessionID); err != nil {
		t.Fatalf("Cancel() error: %v", err)
	}
	if path := client.IsolatedMCPConfigPath(); path != "" {
		t.Fatalf("IsolatedMCPConfigPath() = %q, want empty for a dynamic MCP provider", path)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	select {
	case <-client.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("read loop did not stop after Close")
	}
}

// containsSubsequence reports whether want appears in got in order.
func containsSubsequence(got, want []protocol.AgentStreamEventKind) bool {
	index := 0
	for _, kind := range got {
		if index < len(want) && kind == want[index] {
			index++
		}
	}
	return index == len(want)
}

func TestClientLoadSessionInPlace(t *testing.T) {
	caps := mockCapabilities("mock-load", true, true)
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	collector := newEventCollector()
	client, err := NewClient(startPipeAgent(t, mockConfig{LoadSession: true}), caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(collector.handle))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.LoadSession(ctx, "session-existing")
	if err != nil {
		t.Fatalf("LoadSession() error: %v", err)
	}
	if sessionID != "session-existing" {
		t.Fatalf("sessionID = %q, want session-existing", sessionID)
	}
	reloaded := waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventStatus && strings.Contains(event.Text, "reloaded")
	})
	if reloaded.SessionID != "session-existing" {
		t.Fatalf("status session = %q, want session-existing", reloaded.SessionID)
	}
}

func TestClientLoadSessionUnsupported(t *testing.T) {
	caps := mockCapabilities("mock-no-load", true, false)
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	client, err := NewClient(startPipeAgent(t, mockConfig{}), caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(func(protocol.AgentStreamEvent) {}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	if _, err := client.LoadSession(ctx, "session-existing"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("LoadSession() error = %v, want ErrUnsupported", err)
	}
	if _, err := client.LoadSession(ctx, "  "); !errors.Is(err, ErrProtocol) {
		t.Fatalf("LoadSession(blank) error = %v, want ErrProtocol", err)
	}
}

func TestClientRequiresInitializeFirst(t *testing.T) {
	caps := mockCapabilities("mock-uninitialized", true, false)
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	client, err := NewClient(startPipeAgent(t, mockConfig{}), caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(func(protocol.AgentStreamEvent) {}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.NewSession(ctx); !errors.Is(err, ErrProtocol) {
		t.Fatalf("NewSession() error = %v, want ErrProtocol", err)
	}
	if _, err := client.Prompt(ctx, "session-1", "hi"); !errors.Is(err, ErrProtocol) {
		t.Fatalf("Prompt() error = %v, want ErrProtocol", err)
	}
	if err := client.Cancel(ctx, "session-1"); !errors.Is(err, ErrProtocol) {
		t.Fatalf("Cancel() error = %v, want ErrProtocol", err)
	}
}

func TestClientRequiresProtocolVersion(t *testing.T) {
	server := func(in io.Reader, out io.Writer) error {
		encoder := json.NewEncoder(out)
		decoder := json.NewDecoder(in)
		for {
			var message rpcMessage
			if err := decoder.Decode(&message); err != nil {
				return nil
			}
			if message.Method != "initialize" {
				continue
			}
			result, err := json.Marshal(map[string]any{"protocolVersion": 99, "agentInfo": map[string]any{"name": "future-agent"}})
			if err != nil {
				return err
			}
			if err := encoder.Encode(rpcMessage{JSONRPC: jsonRPCVersion, ID: message.ID, Result: result}); err != nil {
				return err
			}
		}
	}
	client := newClientWithAgent(t, mockCapabilities("mock-version", true, true), server)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); !errors.Is(err, ErrProtocol) {
		t.Fatalf("Initialize() error = %v, want ErrProtocol", err)
	}
}

// newClientWithAgent wires a client to an in-process agent loop.
func newClientWithAgent(t *testing.T, caps ProviderCapabilities, serve func(io.Reader, io.Writer) error, opts ...Option) *Client {
	t.Helper()
	clientToServerR, clientToServerW := io.Pipe()
	serverToClientR, serverToClientW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = serverToClientW.Close() }()
		_ = serve(clientToServerR, serverToClientW)
	}()
	t.Cleanup(func() {
		_ = clientToServerW.Close()
		<-done
	})
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	options := append([]Option{WithTempRoot(t.TempDir()), WithEventHandler(func(protocol.AgentStreamEvent) {})}, opts...)
	client, err := NewClient(&pipeStream{reader: serverToClientR, writer: clientToServerW}, caps, profile, options...)
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestClientUsesIsolatedMCPConfigWhenDynamicMCPUnsupported(t *testing.T) {
	tempRoot := t.TempDir()
	caps := mockCapabilities("mock-isolated", false, false)
	caps.SupportsIsolatedMCPConfig = true
	profile := AgentProfile{
		ProviderID: caps.ID,
		WorkingDir: t.TempDir(),
		MCPServers: []protocol.MCPServerSpec{
			{Name: "broker", Command: "honeycomb-mcp", Args: []string{"--stdio"}, Env: map[string]string{"ACTOR": "workbee"}},
			{Name: "docs", URL: "https://example.test/mcp", ReadOnly: true},
		},
	}
	collector := newEventCollector()
	client, err := NewClient(startPipeAgent(t, mockConfig{}), caps, profile, WithTempRoot(tempRoot), WithEventHandler(collector.handle))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	configPath := client.IsolatedMCPConfigPath()
	if configPath == "" {
		t.Fatal("IsolatedMCPConfigPath() is empty, want a temporary config path")
	}
	if !strings.HasPrefix(configPath, tempRoot) {
		t.Fatalf("config path %q is outside the injected temp root %q", configPath, tempRoot)
	}
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	// Windows has no POSIX permission bits; the config lives under the
	// per-user temp root.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("config mode = %o, want 600", perm)
		}
	}
	content, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var decoded struct {
		ProviderID string                   `json:"providerId"`
		MCPServers []protocol.MCPServerSpec `json:"mcpServers"`
	}
	if err := json.Unmarshal(content, &decoded); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if decoded.ProviderID != caps.ID || len(decoded.MCPServers) != 2 {
		t.Fatalf("isolated config = %+v", decoded)
	}
	if decoded.MCPServers[0].Name != "broker" || decoded.MCPServers[0].Env["ACTOR"] != "workbee" {
		t.Fatalf("isolated config lost the broker declaration: %+v", decoded.MCPServers[0])
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	if _, err := client.NewSession(ctx); err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	created := waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventStatus && strings.Contains(event.Text, "created")
	})
	if !strings.Contains(created.Text, ";mcp=;") {
		t.Fatalf("session echo = %q, want an empty mcpServers list on the protocol path", created.Text)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if _, err := os.Stat(configPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat config after Close error = %v, want ErrNotExist", err)
	}
	entries, err := os.ReadDir(tempRoot)
	if err != nil {
		t.Fatalf("read temp root: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("temp root still holds %d entries after Close", len(entries))
	}
	if path := client.IsolatedMCPConfigPath(); path != "" {
		t.Fatalf("IsolatedMCPConfigPath() = %q after Close, want empty", path)
	}
}

func TestClientStartSubprocessPropagatesIsolationEnv(t *testing.T) {
	tempRoot := t.TempDir()
	caps := ProviderCapabilities{
		ID:                        "mock-subprocess",
		DisplayName:               "Mock Subprocess",
		Command:                   os.Args[0],
		SupportsSessionLoad:       true,
		SupportsDynamicMCP:        false,
		SupportsIsolatedMCPConfig: true,
		SupportsModelSelection:    false,
		SupportsThoughtLevel:      false,
	}
	profile := AgentProfile{
		ProviderID: caps.ID,
		WorkingDir: t.TempDir(),
		Env: map[string]string{
			mockServerEnv:      "1",
			mockLoadSessionEnv: "1",
		},
		MCPServers: []protocol.MCPServerSpec{{Name: "broker", Command: "honeycomb-mcp"}},
	}
	collector := newEventCollector()
	client, err := Start(t.Context(), caps, profile, WithTempRoot(tempRoot), WithEventHandler(collector.handle))
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	result, err := client.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	if !result.AgentCapabilities.LoadSession {
		t.Fatal("AgentCapabilities.LoadSession = false, want the subprocess mock configuration")
	}

	configPath := client.IsolatedMCPConfigPath()
	if configPath == "" {
		t.Fatal("IsolatedMCPConfigPath() is empty, want a temporary config path")
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	if sessionID != "mock-session-1" {
		t.Fatalf("sessionID = %q, want mock-session-1", sessionID)
	}
	created := waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventStatus && strings.Contains(event.Text, "created")
	})
	if !strings.Contains(created.Text, "env="+configPath) {
		t.Fatalf("session echo = %q, want the %s env value %q", created.Text, MCPConfigEnvVar, configPath)
	}
	if !strings.Contains(created.Text, ";mcp=;") {
		t.Fatalf("session echo = %q, want mcpServers to stay off the protocol path", created.Text)
	}

	resumedID, err := client.LoadSession(ctx, "session-subprocess")
	if err != nil {
		t.Fatalf("LoadSession() error: %v", err)
	}
	if resumedID != "session-subprocess" {
		t.Fatalf("LoadSession() = %q, want session-subprocess", resumedID)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if _, err := os.Stat(configPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat config after Close error = %v, want ErrNotExist", err)
	}
}

func TestClientPromptCancel(t *testing.T) {
	caps := mockCapabilities("mock-cancel", true, false)
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	collector := newEventCollector()
	client, err := NewClient(startPipeAgent(t, mockConfig{BlockPrompt: true}), caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(collector.handle))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}

	type outcome struct {
		result PromptResult
		err    error
	}
	prompts := make(chan outcome, 1)
	go func() {
		result, err := client.Prompt(ctx, sessionID, "long running task")
		prompts <- outcome{result: result, err: err}
	}()

	waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventThinking && strings.Contains(event.Text, "waiting for cancel")
	})
	if err := client.Cancel(ctx, sessionID); err != nil {
		t.Fatalf("Cancel() error: %v", err)
	}
	select {
	case got := <-prompts:
		if got.err != nil {
			t.Fatalf("Prompt() error: %v", got.err)
		}
		if got.result.StopReason != "cancelled" {
			t.Fatalf("StopReason = %q, want cancelled", got.result.StopReason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the cancelled prompt to return")
	}
}

// servePermissionAgent asks the host for a permission decision during the prompt
// turn and republishes the raw decision on decisions.
func servePermissionAgent(in io.Reader, out io.Writer, decisions chan<- string) error {
	encoder := json.NewEncoder(out)
	decoder := json.NewDecoder(in)
	respond := func(id json.RawMessage, result any) error {
		data, err := json.Marshal(result)
		if err != nil {
			return err
		}
		return encoder.Encode(rpcMessage{JSONRPC: jsonRPCVersion, ID: id, Result: data})
	}
	var promptID json.RawMessage
	for {
		var message rpcMessage
		if err := decoder.Decode(&message); err != nil {
			return nil
		}
		switch message.Method {
		case "initialize":
			if err := respond(message.ID, map[string]any{
				"protocolVersion": acpProtocolVersion,
				"agentInfo":       map[string]any{"name": "perm-agent"},
			}); err != nil {
				return err
			}
		case "session/new":
			if err := respond(message.ID, map[string]any{"sessionId": "perm-session"}); err != nil {
				return err
			}
		case "session/prompt":
			promptID = message.ID
			params, err := json.Marshal(map[string]any{
				"sessionId": "perm-session",
				"toolCall":  map[string]any{"toolName": "bash", "title": "Run a command"},
				"options": []map[string]string{
					{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
					{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
				},
			})
			if err != nil {
				return err
			}
			if err := encoder.Encode(rpcMessage{
				JSONRPC: jsonRPCVersion,
				ID:      json.RawMessage(`"perm-1"`),
				Method:  "session/request_permission",
				Params:  params,
			}); err != nil {
				return err
			}
		case "":
			if string(message.ID) != `"perm-1"` {
				continue
			}
			decisions <- string(message.Result)
			if err := respond(promptID, map[string]any{"stopReason": "end_turn"}); err != nil {
				return err
			}
		default:
		}
	}
}

func TestClientPermissionRequestsAreDeniedByDefault(t *testing.T) {
	caps := mockCapabilities("mock-permission", true, false)
	decisions := make(chan string, 1)
	collector := newEventCollector()
	client := newClientWithAgent(t, caps, func(in io.Reader, out io.Writer) error {
		return servePermissionAgent(in, out, decisions)
	}, WithEventHandler(collector.handle))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	if sessionID != "perm-session" {
		t.Fatalf("sessionID = %q, want perm-session", sessionID)
	}
	result, err := client.Prompt(ctx, sessionID, "do something risky")
	if err != nil {
		t.Fatalf("Prompt() error: %v", err)
	}
	if result.StopReason != "end_turn" {
		t.Fatalf("StopReason = %q, want end_turn", result.StopReason)
	}
	select {
	case decision := <-decisions:
		if !strings.Contains(decision, `"outcome":"cancelled"`) {
			t.Fatalf("decision = %s, want a cancelled outcome", decision)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the permission decision")
	}
	permission := waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventPermissionRequest
	})
	if permission.ToolName != "bash" || permission.SessionID != "perm-session" {
		t.Fatalf("permission event = %+v", permission)
	}
}

func TestClientPermissionRequestCanBeApprovedByPolicy(t *testing.T) {
	caps := mockCapabilities("mock-permission-approve", true, false)
	decisions := make(chan string, 1)
	var seen PermissionRequest
	client := newClientWithAgent(t, caps, func(in io.Reader, out io.Writer) error {
		return servePermissionAgent(in, out, decisions)
	}, WithPermissionHandler(func(_ context.Context, request PermissionRequest) PermissionDecision {
		seen = request
		return PermissionDecision{Approve: true, OptionID: "allow"}
	}))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	if _, err := client.Prompt(ctx, sessionID, "approved task"); err != nil {
		t.Fatalf("Prompt() error: %v", err)
	}
	select {
	case decision := <-decisions:
		if !strings.Contains(decision, `"outcome":"selected"`) || !strings.Contains(decision, `"optionId":"allow"`) {
			t.Fatalf("decision = %s, want a selected outcome for allow", decision)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the permission decision")
	}
	if seen.SessionID != "perm-session" || seen.ToolName != "bash" {
		t.Fatalf("handler received %+v", seen)
	}
	if seen.ID == "" {
		t.Fatal("handler received a request without an id")
	}
	if len(seen.Choices) != 2 {
		t.Fatalf("handler choices = %+v, want both offered choices", seen.Choices)
	}
	if seen.Choices[0].ID != "allow" || seen.Choices[0].Kind != PermissionKindAllowOnce {
		t.Fatalf("first choice = %+v, want allow/allow_once", seen.Choices[0])
	}
	if seen.Choices[1].Kind != PermissionKindRejectOnce {
		t.Fatalf("second choice = %+v, want reject_once", seen.Choices[1])
	}
}

func TestClientUnknownAgentRequestGetsMethodNotFound(t *testing.T) {
	caps := mockCapabilities("mock-unknown", true, false)
	rejections := make(chan RPCError, 1)
	client := newClientWithAgent(t, caps, func(in io.Reader, out io.Writer) error {
		encoder := json.NewEncoder(out)
		decoder := json.NewDecoder(in)
		var newSessionID json.RawMessage
		for {
			var message rpcMessage
			if err := decoder.Decode(&message); err != nil {
				return nil
			}
			switch message.Method {
			case "initialize":
				data, err := json.Marshal(map[string]any{
					"protocolVersion": acpProtocolVersion,
					"agentInfo":       map[string]any{"name": "unknown-agent"},
				})
				if err != nil {
					return err
				}
				if err := encoder.Encode(rpcMessage{JSONRPC: jsonRPCVersion, ID: message.ID, Result: data}); err != nil {
					return err
				}
			case "session/new":
				newSessionID = message.ID
				params, err := json.Marshal(map[string]any{"path": "/tmp/anything"})
				if err != nil {
					return err
				}
				if err := encoder.Encode(rpcMessage{
					JSONRPC: jsonRPCVersion,
					ID:      json.RawMessage(`"fs-1"`),
					Method:  "fs/read_text_file",
					Params:  params,
				}); err != nil {
					return err
				}
			case "":
				if message.Error != nil {
					rejections <- *message.Error
				}
				if len(newSessionID) == 0 {
					continue
				}
				data, err := json.Marshal(map[string]any{"sessionId": "unknown-session"})
				if err != nil {
					return err
				}
				id := newSessionID
				newSessionID = nil
				if err := encoder.Encode(rpcMessage{JSONRPC: jsonRPCVersion, ID: id, Result: data}); err != nil {
					return err
				}
			}
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	if sessionID != "unknown-session" {
		t.Fatalf("sessionID = %q, want unknown-session", sessionID)
	}
	select {
	case rejection := <-rejections:
		if rejection.Code != rpcCodeMethodNotFound {
			t.Fatalf("error code = %d, want %d", rejection.Code, rpcCodeMethodNotFound)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the method-not-found reply")
	}
}

func TestClientStartFailureReleasesIsolation(t *testing.T) {
	tempRoot := t.TempDir()
	caps := ProviderCapabilities{
		ID:                        "missing-binary",
		DisplayName:               "Missing Binary",
		Command:                   filepath.Join(t.TempDir(), "definitely-not-here"),
		SupportsDynamicMCP:        false,
		SupportsIsolatedMCPConfig: true,
	}
	profile := AgentProfile{
		ProviderID: caps.ID,
		WorkingDir: t.TempDir(),
		MCPServers: []protocol.MCPServerSpec{{Name: "broker", Command: "honeycomb-mcp"}},
	}
	if _, err := Start(t.Context(), caps, profile, WithTempRoot(tempRoot)); !errors.Is(err, ErrTransport) {
		t.Fatalf("Start() error = %v, want ErrTransport", err)
	}
	entries, err := os.ReadDir(tempRoot)
	if err != nil {
		t.Fatalf("read temp root: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("temp root still holds %d entries after a failed start", len(entries))
	}
}

func TestClientRejectsMismatchedProfile(t *testing.T) {
	caps := mockCapabilities("mock-a", true, false)
	profile := AgentProfile{ProviderID: "mock-b", WorkingDir: t.TempDir()}
	if _, err := NewClient(startPipeAgent(t, mockConfig{}), caps, profile); !errors.Is(err, ErrInvalidProfile) {
		t.Fatalf("NewClient() error = %v, want ErrInvalidProfile", err)
	}
}

func TestClientRejectsNilStream(t *testing.T) {
	caps := mockCapabilities("mock-nil", true, false)
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	if _, err := NewClient(nil, caps, profile); !errors.Is(err, ErrProtocol) {
		t.Fatalf("NewClient() error = %v, want ErrProtocol", err)
	}
}

func TestClientDropsEventsWhenBufferIsFull(t *testing.T) {
	caps := mockCapabilities("mock-drop", true, false)
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	client, err := NewClient(startPipeAgent(t, mockConfig{}), caps, profile, WithTempRoot(t.TempDir()), WithEventBuffer(1))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	if _, err := client.Prompt(ctx, sessionID, "flood the buffer"); err != nil {
		t.Fatalf("Prompt() error: %v", err)
	}
	if dropped := client.DroppedEvents(); dropped == 0 {
		t.Fatal("DroppedEvents() = 0, want dropped events while the buffer stayed unconsumed")
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	// The read loop owns the events channel and closes it together with Done.
	select {
	case <-client.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("read loop did not stop after Close")
	}
	for range client.Events() {
		// Drain the buffered events.
	}
}

func TestClientConcurrentPrompts(t *testing.T) {
	caps := mockCapabilities("mock-concurrent", true, false)
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	client, err := NewClient(startPipeAgent(t, mockConfig{}), caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(func(protocol.AgentStreamEvent) {}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	// An ACP session runs one turn at a time, so every worker drives its own
	// session and the prompts still overlap in time.
	const workers = 8
	sessions := make([]string, workers)
	for worker := range sessions {
		created, err := client.NewSession(ctx)
		if err != nil {
			t.Fatalf("NewSession() error: %v", err)
		}
		sessions[worker] = created
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	turnIDs := make(map[string]string, workers)
	subagents := 0
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			result, err := client.Prompt(ctx, sessions[worker], fmt.Sprintf("task %d", worker))
			if err != nil {
				t.Errorf("Prompt() error: %v", err)
				return
			}
			if result.StopReason != "end_turn" {
				t.Errorf("StopReason = %q, want end_turn", result.StopReason)
				return
			}
			group, ok := client.Aggregator().Snapshot(sessions[worker], result.TurnID)
			if !ok {
				t.Errorf("Aggregator() has no group for turn %q", result.TurnID)
				return
			}
			if status := group.Status; status != protocol.TurnStatusCompleted {
				t.Errorf("group status = %q, want completed", status)
			}
			mu.Lock()
			defer mu.Unlock()
			if previous, clash := turnIDs[result.TurnID]; clash {
				t.Errorf("turn id %q used by both %q and %q", result.TurnID, previous, sessions[worker])
			}
			turnIDs[result.TurnID] = sessions[worker]
			subagents += len(group.SubagentResults)
		}(worker)
	}
	wg.Wait()

	if len(turnIDs) != workers {
		t.Fatalf("turn ids = %d, want %d unique ids", len(turnIDs), workers)
	}
	if subagents != workers {
		t.Fatalf("subagent results = %d, want %d", subagents, workers)
	}
}

func TestClientCloseIsIdempotent(t *testing.T) {
	caps := mockCapabilities("mock-close", true, false)
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	client, err := NewClient(startPipeAgent(t, mockConfig{}), caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(func(protocol.AgentStreamEvent) {}))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("first Close() error: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close() error: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); !errors.Is(err, ErrClientClosed) {
		t.Fatalf("Initialize() after Close error = %v, want ErrClientClosed", err)
	}
}
