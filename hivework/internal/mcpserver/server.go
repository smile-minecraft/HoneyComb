// Package mcpserver serves the HiveWork engine over the Model Context
// Protocol on stdio, using only the standard library.
//
// The server speaks newline delimited JSON-RPC 2.0: it answers initialize,
// ping, tools/list and tools/call, and ignores notifications. Every tool
// carries complete MCP annotations so a client can tell read-only tools from
// write tools and from tools that retire or close stored state.
//
// Serve takes an io.Reader and an io.Writer so a host can attach the server to
// a subprocess' stdio or a test can drive it in memory.
package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
)

// ServerName is the name the server reports in initialize.
const ServerName = "hivework"

// DefaultProtocolVersion is the MCP revision used when the client does not ask
// for one this server implements.
const DefaultProtocolVersion = "2024-11-05"

// supportedProtocolVersions lists the MCP revisions this server implements, in
// descending preference.
var supportedProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// maxMessageBytes bounds one JSON-RPC message.
const maxMessageBytes = 8 << 20

// JSON-RPC error codes.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

// Server exposes an engine over the Model Context Protocol.
type Server struct {
	engine engine.Engine
	name   string
	tools  map[string]*tool
	order  []string
}

// Option configures a Server.
type Option func(*Server)

// WithServerName overrides the name reported in initialize and serverInfo.
func WithServerName(name string) Option {
	return func(s *Server) {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			s.name = trimmed
		}
	}
}

// New builds a server over eng. The engine must be non-nil and open; the caller
// owns its lifetime.
func New(eng engine.Engine, opts ...Option) (*Server, error) {
	if eng == nil {
		return nil, errors.New("mcpserver: engine is required")
	}
	s := &Server{engine: eng, name: ServerName}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.tools = map[string]*tool{}
	for _, spec := range s.catalog() {
		if _, exists := s.tools[spec.name]; exists {
			return nil, fmt.Errorf("mcpserver: duplicate tool %q", spec.name)
		}
		s.tools[spec.name] = spec
		s.order = append(s.order, spec.name)
	}
	return s, nil
}

// rpcRequest is one inbound JSON-RPC message.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// rpcResponse is one outbound JSON-RPC response.
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is the JSON-RPC error object.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve reads JSON-RPC messages from in until in ends or ctx is cancelled, and
// writes one response per request to out. Notifications produce no response.
//
// Messages are handled in order, so a client that wants a tool call to observe
// an earlier write simply sends them in sequence.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if in == nil {
		return errors.New("mcpserver: input reader is required")
	}
	if out == nil {
		return errors.New("mcpserver: output writer is required")
	}
	reader := bufio.NewReaderSize(in, 64*1024)
	encoder := json.NewEncoder(out)

	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		line, readErr := readMessage(reader)
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			response := s.handleLine(ctx, []byte(trimmed))
			if response != nil {
				if err := encoder.Encode(response); err != nil {
					return fmt.Errorf("mcpserver: write response: %w", err)
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			if errors.Is(readErr, context.Canceled) {
				return nil
			}
			return fmt.Errorf("mcpserver: read message: %w", readErr)
		}
	}
}

// readMessage reads one newline terminated message, returning whatever was read
// together with the read error so a final message without a trailing newline is
// still processed.
func readMessage(reader *bufio.Reader) (string, error) {
	var buffer []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		buffer = append(buffer, chunk...)
		if len(buffer) > maxMessageBytes {
			return "", fmt.Errorf("mcpserver: message exceeds %d bytes", maxMessageBytes)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return string(buffer), err
	}
}

// handleLine decodes one message and returns the response to write, or nil when
// no response is due.
func (s *Server) handleLine(ctx context.Context, raw []byte) *rpcResponse {
	var request rpcRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return errorResponse(nil, codeParseError, "invalid JSON: "+err.Error())
	}
	if request.JSONRPC != "" && request.JSONRPC != "2.0" {
		return errorResponse(request.ID, codeInvalidRequest, "jsonrpc must be \"2.0\"")
	}
	notification := len(request.ID) == 0
	if strings.TrimSpace(request.Method) == "" {
		if notification {
			return nil
		}
		return errorResponse(request.ID, codeInvalidRequest, "method is required")
	}

	result, rpcErr := s.dispatch(ctx, request.Method, request.Params)
	if notification {
		return nil
	}
	if rpcErr != nil {
		return errorResponse(request.ID, rpcErr.Code, rpcErr.Message)
	}
	return &rpcResponse{JSONRPC: "2.0", ID: request.ID, Result: result}
}

// errorResponse builds a JSON-RPC error response. A missing id is rendered as
// null, as the specification requires for parse failures.
func errorResponse(id json.RawMessage, code int, message string) *rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message},
	}
}

// dispatch routes one method call.
func (s *Server) dispatch(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		return s.handleInitialize(params), nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.toolDefinitions()}, nil
	case "tools/call":
		return s.handleToolCall(ctx, params)
	case "notifications/initialized", "notifications/cancelled":
		return map[string]any{}, nil
	default:
		return nil, &rpcError{Code: codeMethodNotFound, Message: "unknown method: " + method}
	}
}

// handleInitialize negotiates the protocol revision and reports capabilities.
func (s *Server) handleInitialize(params json.RawMessage) any {
	var request struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(params) > 0 {
		_ = json.Unmarshal(params, &request)
	}
	return map[string]any{
		"protocolVersion": negotiateProtocolVersion(request.ProtocolVersion),
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"serverInfo": map[string]any{
			"name":    s.name,
			"version": s.engine.Info().ProtocolVersion,
		},
		"instructions": "HiveWork governance engine: work lifecycle, three layer memory, signal triage, transcript search, run telemetry and the five dimension scorecard.",
	}
}

// negotiateProtocolVersion echoes a supported revision and falls back to the
// server default for anything else.
func negotiateProtocolVersion(requested string) string {
	for _, version := range supportedProtocolVersions {
		if version == requested {
			return requested
		}
	}
	return DefaultProtocolVersion
}

// contentBlock is one block of a tools/call result.
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// callResult is the reply to tools/call.
type callResult struct {
	Content           []contentBlock `json:"content"`
	StructuredContent any            `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError,omitempty"`
}

// handleToolCall runs one tool. A failing tool reports the failure inside the
// result with isError set, which is how MCP clients surface tool level errors
// to the model; malformed envelopes stay protocol errors.
func (s *Server) handleToolCall(ctx context.Context, params json.RawMessage) (any, *rpcError) {
	var request struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(params) == 0 {
		return nil, &rpcError{Code: codeInvalidParams, Message: "params are required"}
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "invalid params: " + err.Error()}
	}
	spec, ok := s.tools[strings.TrimSpace(request.Name)]
	if !ok {
		return nil, &rpcError{Code: codeInvalidParams, Message: "unknown tool: " + request.Name}
	}
	args := request.Arguments
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	value, err := spec.handle(ctx, args)
	if err != nil {
		return textResult(err.Error(), true), nil
	}
	return textResult(value, false), nil
}

// textResult renders a tool result as one JSON text block plus the structured
// payload, so both older and newer clients can read it.
func textResult(value any, isError bool) callResult {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		encoded = []byte(fmt.Sprintf("%q", fmt.Sprintf("%v", value)))
	}
	if isError {
		message := ""
		if str, ok := value.(string); ok {
			message = str
		} else {
			message = string(encoded)
		}
		return callResult{
			Content: []contentBlock{{Type: "text", Text: message}},
			IsError: true,
		}
	}
	return callResult{
		Content:           []contentBlock{{Type: "text", Text: string(encoded)}},
		StructuredContent: value,
	}
}
