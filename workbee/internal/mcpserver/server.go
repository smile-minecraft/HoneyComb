package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// Server defaults.
const (
	// DefaultProtocolVersion is the MCP revision negotiated by this server.
	DefaultProtocolVersion = "2025-06-18"
	// DefaultMaxMessageBytes bounds one JSON-RPC message read from the input.
	DefaultMaxMessageBytes = 8 << 20
	// DefaultShutdownTimeout bounds how long Close waits for in-flight calls.
	DefaultShutdownTimeout = 5 * time.Second
)

// JSON-RPC 2.0 error codes returned by the server.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

// JSON-RPC methods and notifications handled by the server.
const (
	MethodInitialize               = "initialize"
	MethodPing                     = "ping"
	MethodToolsList                = "tools/list"
	MethodToolsCall                = "tools/call"
	MethodNotificationsInitialized = "notifications/initialized"
	MethodNotificationsCancelled   = "notifications/cancelled"
)

// rpcMessage is one JSON-RPC 2.0 request, notification or response.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// expectsResponse reports whether a message is a request rather than a
// notification.
func (m rpcMessage) expectsResponse() bool {
	if len(m.ID) == 0 {
		return false
	}
	return string(bytes.TrimSpace(m.ID)) != "null"
}

// rpcError is the JSON-RPC 2.0 error object.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements the error interface.
func (e *rpcError) Error() string {
	if e == nil {
		return "mcpserver: unknown error"
	}
	return fmt.Sprintf("mcpserver: %d %s", e.Code, e.Message)
}

// newError builds one JSON-RPC error object.
func newError(code int, message string, data any) *rpcError {
	out := &rpcError{Code: code, Message: message}
	if data != nil {
		if encoded, err := json.Marshal(data); err == nil {
			out.Data = encoded
		}
	}
	return out
}

// errorResponse builds a JSON-RPC error response for id.
func errorResponse(id json.RawMessage, rpcErr *rpcError) rpcMessage {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return rpcMessage{JSONRPC: "2.0", ID: id, Error: rpcErr}
}

// RunDefaults seeds the run of a bee_spawn call when the arguments do not carry
// the value themselves.
type RunDefaults struct {
	Model          string
	WorktreePath   string
	BranchName     string
	ProjectID      string
	WorkID         string
	Role           protocol.SubagentRole
	ScopePaths     []string
	AllowedPresets []string
	// LocalIPC opts spawned runs into macOS local IPC; it is server
	// configuration only and cannot be passed through bee_spawn arguments.
	LocalIPC bool
	// Careful runs every spawned bee in careful mode.
	Careful    bool
	Budget     swarm.BudgetSpec
	MCPServers []protocol.MCPServerSpec
	// TelemetrySink and EventSink receive the run records of a spawned bee.
	TelemetrySink protocol.TelemetrySink
	EventSink     protocol.EventSink
}

// Config configures an MCP server.
type Config struct {
	// Broker serves the tool calls. It is required.
	Broker swarm.Broker
	// ServerName, ServerTitle and ServerVersion identify the server in
	// initialize.
	ServerName    string
	ServerTitle   string
	ServerVersion string
	// ProtocolVersion is the MCP revision reported by initialize.
	ProtocolVersion string
	// Instructions is the optional server note returned by initialize.
	Instructions string
	// Defaults seeds bee_spawn calls.
	Defaults RunDefaults
	// In and Out are the JSON-RPC streams of the server. They default to
	// os.Stdin and os.Stdout in the CLI.
	In  io.Reader
	Out io.Writer
	// Now returns the current time. Nil selects time.Now.
	Now func() time.Time
	// MaxMessageBytes bounds one JSON-RPC message. Zero selects
	// DefaultMaxMessageBytes.
	MaxMessageBytes int
	// ShutdownTimeout bounds how long Close waits for an in-flight call. Zero
	// selects DefaultShutdownTimeout.
	ShutdownTimeout time.Duration
}

// normalized applies the documented defaults.
func (c Config) normalized() Config {
	out := c
	if out.ServerName == "" {
		out.ServerName = swarm.Name
	}
	if out.ServerTitle == "" {
		out.ServerTitle = "WorkBee Broker"
	}
	if out.ServerVersion == "" {
		out.ServerVersion = swarm.Version
	}
	if out.ProtocolVersion == "" {
		out.ProtocolVersion = DefaultProtocolVersion
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	if out.MaxMessageBytes <= 0 {
		out.MaxMessageBytes = DefaultMaxMessageBytes
	}
	if out.ShutdownTimeout <= 0 {
		out.ShutdownTimeout = DefaultShutdownTimeout
	}
	return out
}

// Server is the MCP endpoint of WorkBee. It reads newline delimited JSON-RPC 2.0
// messages, dispatches every request on its own goroutine and writes the
// responses back in one serialized stream.
//
// Server is safe for concurrent use.
type Server struct {
	cfg    Config
	broker swarm.Broker
	tools  map[string]*toolDefinition
	out    *connection

	ctx    context.Context
	cancel context.CancelFunc

	wg        sync.WaitGroup
	closeOnce sync.Once
	closed    atomic.Bool
}

// New validates cfg and builds a server.
func New(cfg Config) (*Server, error) {
	if cfg.Broker == nil {
		return nil, fmt.Errorf("mcpserver: %w: broker is required", swarm.ErrInvalidSpec)
	}
	if cfg.In == nil {
		return nil, fmt.Errorf("mcpserver: %w: input stream is required", swarm.ErrInvalidSpec)
	}
	if cfg.Out == nil {
		return nil, fmt.Errorf("mcpserver: %w: output stream is required", swarm.ErrInvalidSpec)
	}
	normalized := cfg.normalized()
	ctx, cancel := context.WithCancel(context.Background())
	server := &Server{
		cfg:    normalized,
		broker: normalized.Broker,
		out:    newConnection(normalized.Out),
		ctx:    ctx,
		cancel: cancel,
	}
	server.tools = server.buildTools()
	return server, nil
}

// Serve reads the input stream until it ends, the caller context is done or the
// server is closed. It returns nil on a clean end of input.
func (s *Server) Serve(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			s.cancel()
		case <-stop:
		}
	}()
	defer close(stop)

	scanner := bufio.NewScanner(s.cfg.In)
	scanner.Buffer(make([]byte, 0, 64*1024), s.cfg.MaxMessageBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		s.dispatch(append([]byte(nil), line...))
		if s.ctx.Err() != nil {
			break
		}
	}
	// The input ended or the server is stopping: answer the requests already
	// accepted before returning, so a client that half closes its write side
	// still receives every response.
	drainInFlight(&s.wg, s.cfg.ShutdownTimeout)
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("mcpserver: read input: %w", err)
	}
	return nil
}

// drainInFlight waits for the in-flight requests up to limit and reports
// whether they all finished.
func drainInFlight(wg *sync.WaitGroup, limit time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	if limit <= 0 {
		<-done
		return true
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// Close stops the server: it cancels the in-flight tool calls and waits for
// them. It is idempotent and leaves no goroutine behind.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.cancel()
		s.wg.Wait()
	})
	return nil
}

// dispatch parses one message and answers it on its own goroutine.
func (s *Server) dispatch(payload []byte) {
	var msg rpcMessage
	if err := json.Unmarshal(payload, &msg); err != nil {
		_ = s.out.send(errorResponse(nil, newError(codeParseError, "invalid JSON: "+err.Error(), nil)))
		return
	}
	if strings.TrimSpace(msg.Method) == "" {
		_ = s.out.send(errorResponse(msg.ID, newError(codeInvalidRequest, "method is required", nil)))
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		result, rpcErr := s.handle(msg)
		if !msg.expectsResponse() {
			return
		}
		if rpcErr != nil {
			_ = s.out.send(errorResponse(msg.ID, rpcErr))
			return
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			_ = s.out.send(errorResponse(msg.ID, newError(codeInternalError, "encode result: "+err.Error(), nil)))
			return
		}
		_ = s.out.send(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: encoded})
	}()
}

// handle routes one message to its method.
func (s *Server) handle(msg rpcMessage) (any, *rpcError) {
	switch msg.Method {
	case MethodInitialize:
		return s.handleInitialize(msg.Params)
	case MethodPing:
		return pingResult{}, nil
	case MethodToolsList:
		return s.toolsList(), nil
	case MethodToolsCall:
		return s.handleToolsCall(msg.Params)
	case MethodNotificationsInitialized, MethodNotificationsCancelled:
		// Notifications carry no response.
		return nil, nil
	default:
		return nil, newError(codeMethodNotFound, fmt.Sprintf("unknown method %q", msg.Method), map[string]any{"method": msg.Method})
	}
}

// handleInitialize answers the handshake of the client.
func (s *Server) handleInitialize(params json.RawMessage) (any, *rpcError) {
	var request struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if rpcErr := decodeArguments(params, &request); rpcErr != nil {
		return nil, rpcErr
	}
	return initializeResult{
		ProtocolVersion: s.cfg.ProtocolVersion,
		Capabilities:    serverCapabilities{Tools: toolsCapability{ListChanged: false}},
		ServerInfo:      serverInfo{Name: s.cfg.ServerName, Version: s.cfg.ServerVersion},
		Instructions:    s.cfg.Instructions,
	}, nil
}

// toolsList reports the tool table in a stable order.
func (s *Server) toolsList() toolsListResult {
	names := append([]string(nil), toolNames...)
	sort.Strings(names)
	entries := make([]*toolDefinition, 0, len(names))
	for _, name := range names {
		definition, ok := s.tools[name]
		if !ok {
			continue
		}
		entries = append(entries, definition)
	}
	return toolsListResult{Tools: entries}
}

// handleToolsCall runs one tool call.
func (s *Server) handleToolsCall(params json.RawMessage) (any, *rpcError) {
	var request struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments,omitempty"`
	}
	if rpcErr := decodeArguments(params, &request); rpcErr != nil {
		return nil, rpcErr
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		return nil, newError(codeInvalidParams, "tools/call: name is required", map[string]any{"argument": "name"})
	}
	definition, ok := s.tools[name]
	if !ok {
		return nil, newError(codeInvalidParams, fmt.Sprintf("tools/call: unknown tool %q", name), map[string]any{"tool": name})
	}
	if s.closed.Load() {
		return toolFailure(name, fmt.Errorf("server is closing")), nil
	}
	return definition.handler(s.ctx, request.Arguments)
}

// connection serializes the writes of one JSON-RPC stream.
type connection struct {
	mu  sync.Mutex
	enc *json.Encoder
}

// newConnection builds a serialized writer for w.
func newConnection(w io.Writer) *connection {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return &connection{enc: enc}
}

// send writes one JSON-RPC message as a single line.
func (c *connection) send(msg rpcMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enc.Encode(msg)
}

// initializeResult is the result of an initialize request.
type initializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    serverCapabilities `json:"capabilities"`
	ServerInfo      serverInfo         `json:"serverInfo"`
	Instructions    string             `json:"instructions,omitempty"`
}

type serverCapabilities struct {
	Tools toolsCapability `json:"tools"`
}

type toolsCapability struct {
	ListChanged bool `json:"listChanged"`
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type pingResult struct{}

type toolsListResult struct {
	Tools []*toolDefinition `json:"tools"`
}

// firstNonEmpty returns the first non blank candidate.
func firstNonEmpty(candidates ...string) string {
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate)
		}
	}
	return ""
}

// orDefaultStrings returns values when it has an entry, otherwise fallback.
func orDefaultStrings(values []string, fallback []string) []string {
	if len(values) > 0 {
		return append([]string(nil), values...)
	}
	return append([]string(nil), fallback...)
}

// orDefaultServers returns values when it has an entry, otherwise fallback.
func orDefaultServers(values []protocol.MCPServerSpec, fallback []protocol.MCPServerSpec) []protocol.MCPServerSpec {
	if len(values) > 0 {
		return append([]protocol.MCPServerSpec(nil), values...)
	}
	return append([]protocol.MCPServerSpec(nil), fallback...)
}
