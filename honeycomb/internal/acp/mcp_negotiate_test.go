package acp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// probeSecret is the token of the stdio bridge. It is long enough to count as a
// secret of the host, so the client must hide it in what the agent says.
const probeSecret = "probe-bridge-token-value"

// mcpProbeAgent is an in-process ACP agent that announces the MCP transports of
// its handshake and keeps every session payload for the test to read.
type mcpProbeAgent struct {
	// httpMCP reports whether the handshake says the agent takes HTTP servers.
	httpMCP bool
	// say is the text of the status update the agent sends on every session.
	say string

	mu     sync.Mutex
	params []json.RawMessage
}

// serve answers requests until the stream closes.
func (a *mcpProbeAgent) serve(in io.Reader, out io.Writer) error {
	encoder := json.NewEncoder(out)
	decoder := json.NewDecoder(in)
	for {
		var message rpcMessage
		if err := decoder.Decode(&message); err != nil {
			return nil
		}
		if err := a.handle(encoder, &message); err != nil {
			return err
		}
	}
}

// handle answers one request of the probe agent.
func (a *mcpProbeAgent) handle(encoder *json.Encoder, message *rpcMessage) error {
	var result any
	switch message.Method {
	case "initialize":
		result = map[string]any{
			"protocolVersion": acpProtocolVersion,
			"agentCapabilities": map[string]any{
				"mcpCapabilities": map[string]any{"http": a.httpMCP, "sse": false},
			},
			"agentInfo": map[string]any{"name": "mcp-probe", "version": "0.1.0"},
		}
	case "session/new", "session/load":
		a.mu.Lock()
		a.params = append(a.params, message.Params)
		a.mu.Unlock()
		sessionID := "probe-session"
		var payload struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(message.Params, &payload) == nil && payload.SessionID != "" {
			sessionID = payload.SessionID
		}
		if a.say != "" {
			update, err := json.Marshal(map[string]any{
				"sessionId": sessionID,
				"update":    map[string]any{"sessionUpdate": "status", "text": a.say},
			})
			if err != nil {
				return err
			}
			if err := encoder.Encode(rpcMessage{JSONRPC: jsonRPCVersion, Method: "session/update", Params: update}); err != nil {
				return err
			}
		}
		result = map[string]any{"sessionId": sessionID}
	default:
		if len(message.ID) == 0 {
			return nil
		}
		return encoder.Encode(rpcMessage{
			JSONRPC: jsonRPCVersion, ID: message.ID,
			Error: &RPCError{Code: rpcCodeMethodNotFound, Message: "unknown method " + message.Method},
		})
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return encoder.Encode(rpcMessage{JSONRPC: jsonRPCVersion, ID: message.ID, Result: data})
}

// mcpServersJSON returns the mcpServers array of the last session payload.
func (a *mcpProbeAgent) mcpServersJSON(t *testing.T) string {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.params) == 0 {
		t.Fatal("the agent received no session payload")
	}
	var payload struct {
		MCPServers json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(a.params[len(a.params)-1], &payload); err != nil {
		t.Fatalf("decode session payload: %v", err)
	}
	return string(payload.MCPServers)
}

// mcpProbeCapabilities declares a provider that takes mcpServers over the
// protocol and answers session/load.
func mcpProbeCapabilities() ProviderCapabilities {
	return ProviderCapabilities{
		ID:                  "mcp-probe",
		DisplayName:         "MCP Probe",
		Command:             "mcp-probe",
		SupportsSessionLoad: true,
		SupportsDynamicMCP:  true,
	}
}

// mcpProbeProfile is the profile of every test: one HTTP server, named docs.
func mcpProbeProfile(t *testing.T, caps ProviderCapabilities) AgentProfile {
	t.Helper()
	return AgentProfile{
		ProviderID: caps.ID,
		WorkingDir: t.TempDir(),
		MCPServers: []protocol.MCPServerSpec{{
			Name:    "docs",
			URL:     "https://mcp.example/docs",
			Headers: map[string]string{"Authorization": "Bearer probe-token"},
		}},
	}
}

// mcpFallbackSpec is the stdio bridge that stands in for the HTTP server.
func mcpFallbackSpec() protocol.MCPServerSpec {
	return protocol.MCPServerSpec{
		Name:    "docs",
		Command: "mcp-cap",
		Args:    []string{"--stdio"},
		Env:     map[string]string{"MCP_TOKEN": probeSecret},
	}
}

// newMCPProbeClient binds a client to a probe agent over in-memory pipes.
func newMCPProbeClient(t *testing.T, agent *mcpProbeAgent, caps ProviderCapabilities, profile AgentProfile, opts ...Option) *Client {
	t.Helper()
	clientToServerR, clientToServerW := io.Pipe()
	serverToClientR, serverToClientW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = serverToClientW.Close() }()
		_ = agent.serve(clientToServerR, serverToClientW)
	}()
	t.Cleanup(func() {
		_ = clientToServerW.Close()
		<-done
	})
	options := append([]Option{WithTempRoot(t.TempDir()), WithEventHandler(func(protocol.AgentStreamEvent) {})}, opts...)
	client, err := NewClient(&pipeStream{reader: serverToClientR, writer: clientToServerW}, caps, profile, options...)
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// TestAnAgentThatTakesHTTPKeepsTheURL sends the HTTP server as the profile
// declares it, so the session reaches it without a bridge process.
func TestAnAgentThatTakesHTTPKeepsTheURL(t *testing.T) {
	agent := &mcpProbeAgent{httpMCP: true}
	caps := mcpProbeCapabilities()
	client := newMCPProbeClient(t, agent, caps, mcpProbeProfile(t, caps), WithMCPStdioFallback("docs", mcpFallbackSpec()))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	if _, err := client.NewSession(ctx); err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	want := `[{"type":"http","name":"docs","url":"https://mcp.example/docs","headers":[{"name":"Authorization","value":"Bearer probe-token"}]}]`
	if got := agent.mcpServersJSON(t); got != want {
		t.Fatalf("mcpServers = %s, want %s", got, want)
	}
}

// TestAnAgentWithoutHTTPGetsTheStdioFallback pins the downgrade: an agent whose
// handshake refuses HTTP is sent the stdio bridge instead, on session/new and on
// session/load, and the host keeps hiding the secret of the bridge.
func TestAnAgentWithoutHTTPGetsTheStdioFallback(t *testing.T) {
	agent := &mcpProbeAgent{httpMCP: false, say: "bridging with " + probeSecret}
	caps := mcpProbeCapabilities()
	collector := newEventCollector()
	client := newMCPProbeClient(t, agent, caps, mcpProbeProfile(t, caps),
		WithMCPStdioFallback("docs", mcpFallbackSpec()),
		WithSecrets(probeSecret),
		WithEventHandler(collector.handle),
	)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	want := `[{"name":"docs","command":"mcp-cap","args":["--stdio"],"env":[{"name":"MCP_TOKEN","value":"` + probeSecret + `"}]}]`
	if got := agent.mcpServersJSON(t); got != want {
		t.Fatalf("session/new mcpServers = %s, want %s", got, want)
	}
	event := waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return strings.Contains(event.Text, "bridging with")
	})
	if strings.Contains(event.Text, probeSecret) || !strings.Contains(event.Text, removedSecret) {
		t.Fatalf("agent text = %q, want the secret of the bridge hidden", event.Text)
	}
	if _, err := client.LoadSession(ctx, sessionID); err != nil {
		t.Fatalf("LoadSession() error: %v", err)
	}
	if got := agent.mcpServersJSON(t); got != want {
		t.Fatalf("session/load mcpServers = %s, want %s", got, want)
	}
}

// TestAnAgentWithoutHTTPRefusesAServerWithoutAFallback keeps the refusal for an
// HTTP server nothing stands in for.
func TestAnAgentWithoutHTTPRefusesAServerWithoutAFallback(t *testing.T) {
	agent := &mcpProbeAgent{httpMCP: false}
	caps := mcpProbeCapabilities()
	client := newMCPProbeClient(t, agent, caps, mcpProbeProfile(t, caps))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	if _, err := client.NewSession(ctx); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "docs") {
		t.Fatalf("NewSession() error = %v, want the HTTP server refused by name", err)
	}
}

// TestTheIsolatedConfigIsRewrittenWithTheFallback covers the providers that
// receive no mcpServers over the protocol: the file they are pointed at keeps
// its path and holds the stdio bridge once the handshake refused HTTP.
func TestTheIsolatedConfigIsRewrittenWithTheFallback(t *testing.T) {
	agent := &mcpProbeAgent{httpMCP: false}
	caps := mcpProbeCapabilities()
	caps.SupportsDynamicMCP = false
	caps.SupportsIsolatedMCPConfig = true
	client := newMCPProbeClient(t, agent, caps, mcpProbeProfile(t, caps), WithMCPStdioFallback("docs", mcpFallbackSpec()))
	configPath := client.IsolatedMCPConfigPath()
	if configPath == "" {
		t.Fatal("IsolatedMCPConfigPath() is empty, want a temporary config path")
	}
	if before := readIsolatedConfig(t, configPath); !strings.Contains(before, "https://mcp.example/docs") {
		t.Fatalf("isolated config before the handshake = %s, want the server as declared", before)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	after := readIsolatedConfig(t, configPath)
	if strings.Contains(after, "https://mcp.example/docs") {
		t.Fatalf("isolated config after the handshake = %s, want the stdio bridge", after)
	}
	if !strings.Contains(after, `"command": "mcp-cap"`) || !strings.Contains(after, probeSecret) {
		t.Fatalf("isolated config after the handshake = %s, want the bridge with its variables", after)
	}
	if _, err := client.NewSession(ctx); err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	if got := agent.mcpServersJSON(t); got != `[]` {
		t.Fatalf("session/new mcpServers = %s, want an empty list on the protocol path", got)
	}
}

// readIsolatedConfig reads the temporary MCP configuration a client wrote.
func readIsolatedConfig(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read isolated config: %v", err)
	}
	return string(content)
}

// TestProviderWithoutDynamicOrIsolatedMCPSkipsOrphanConfig verifies that a
// provider without dynamic MCP and without an isolated config adapter never
// writes an unread HONEYCOMB_ACP_MCP_CONFIG file and explicitly reports
// MCPDeliveryUnsupported.
func TestProviderWithoutDynamicOrIsolatedMCPSkipsOrphanConfig(t *testing.T) {
	agent := &mcpProbeAgent{httpMCP: false}
	caps := mcpProbeCapabilities()
	caps.SupportsDynamicMCP = false
	caps.SupportsIsolatedMCPConfig = false

	tempRoot := t.TempDir()
	client := newMCPProbeClient(t, agent, caps, mcpProbeProfile(t, caps), WithTempRoot(tempRoot))

	if path := client.IsolatedMCPConfigPath(); path != "" {
		t.Fatalf("IsolatedMCPConfigPath() = %q, want empty without isolated config support", path)
	}
	entries, err := os.ReadDir(tempRoot)
	if err != nil {
		t.Fatalf("ReadDir(tempRoot) error: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("tempRoot holds %d orphan entries, want 0", len(entries))
	}
	if got := client.MCPDeliveryStatus(); got.Mode != MCPDeliveryPending || len(got.Mounted) != 0 {
		t.Fatalf("MCPDeliveryStatus() before session = %+v, want pending with no mounted servers", got)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	if _, err := client.NewSession(ctx); err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	if got := agent.mcpServersJSON(t); got != `[]` {
		t.Fatalf("session/new mcpServers = %s, want []", got)
	}
	if got := client.MCPDeliveryStatus(); got.Mode != MCPDeliveryUnsupported || len(got.Mounted) != 0 {
		t.Fatalf("MCPDeliveryStatus() after session = %+v, want unsupported with no mounted servers", got)
	}
}

// TestCatalogProviderAdmitsDynamicMCPViaHandshake verifies that a provider with
// static SupportsDynamicMCP=false (such as a catalog agent) delivers mcpServers
// in session/new when initialize advertises MCP capabilities, without writing
// an orphan isolated config file.
func TestCatalogProviderAdmitsDynamicMCPViaHandshake(t *testing.T) {
	agent := &mcpProbeAgent{httpMCP: true}
	caps := mcpProbeCapabilities()
	caps.SupportsDynamicMCP = false
	caps.SupportsIsolatedMCPConfig = false

	tempRoot := t.TempDir()
	client := newMCPProbeClient(t, agent, caps, mcpProbeProfile(t, caps), WithTempRoot(tempRoot))

	if path := client.IsolatedMCPConfigPath(); path != "" {
		t.Fatalf("IsolatedMCPConfigPath() = %q, want empty", path)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	if !client.NegotiatedCapabilities().SupportsDynamicMCP {
		t.Fatal("NegotiatedCapabilities().SupportsDynamicMCP = false, want true after HTTP MCP handshake")
	}
	if _, err := client.NewSession(ctx); err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	want := `[{"type":"http","name":"docs","url":"https://mcp.example/docs","headers":[{"name":"Authorization","value":"Bearer probe-token"}]}]`
	if got := agent.mcpServersJSON(t); got != want {
		t.Fatalf("session/new mcpServers = %s, want %s", got, want)
	}
	status := client.MCPDeliveryStatus()
	if status.Mode != MCPDeliveryDynamic || len(status.Mounted) != 1 || status.Mounted[0] != "docs" {
		t.Fatalf("MCPDeliveryStatus() = %+v, want dynamic with [docs]", status)
	}
}
