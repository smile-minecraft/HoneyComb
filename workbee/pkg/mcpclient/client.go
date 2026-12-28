package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Client defaults. Every default can be overridden through Options.
const (
	// DefaultRequestTimeout bounds one JSON-RPC request, including the
	// initialize handshake.
	DefaultRequestTimeout = 60 * time.Second
	// DefaultMaxMessageBytes bounds one JSON-RPC message or response body.
	DefaultMaxMessageBytes = 8 << 20
	// DefaultProtocolVersion is the MCP revision this client negotiates.
	DefaultProtocolVersion = "2025-06-18"
	// DefaultClientName identifies this client during the handshake.
	DefaultClientName = "workbee"
	// DefaultClientVersion is the WorkBee client version reported to servers.
	DefaultClientVersion = "0.6.0"
)

// JSON-RPC methods and notifications of the MCP protocol used by this package.
const (
	methodInitialize    = "initialize"
	methodInitialized   = "notifications/initialized"
	methodListTools     = "tools/list"
	methodCallTool      = "tools/call"
	methodPing          = "ping"
	maxToolListPages    = 100
	jsonRPCContentType  = "application/json"
	acceptEventStream   = "text/event-stream"
	initializeParamVer  = "protocolVersion"
	initializeClientInf = "clientInfo"
)

// Options configures a Client.
//
// The transport is resolved in this order: Options.Transport, then Options.Stdio
// over an injected stream, then the streamable HTTP transport for Spec.URL, and
// finally a child process stdio pair for Spec.Command. Tests therefore never
// start a process and never open a socket.
type Options struct {
	// Spec is the server description the client connects to.
	Spec protocol.MCPServerSpec
	// Transport replaces the resolved transport entirely.
	Transport Transport
	// Stdio replaces the stream that carries the Command stdio transport. It is
	// used to point the JSON-RPC stream at an in-memory pipe.
	Stdio io.ReadWriteCloser
	// RoundTripper replaces the HTTP transport used for Spec.URL.
	RoundTripper http.RoundTripper
	// Stderr receives the child process diagnostics when the Command transport
	// starts a process. Nil discards them.
	Stderr io.Writer
	// Timeout bounds one JSON-RPC request. Zero uses DefaultRequestTimeout.
	Timeout time.Duration
	// MaxMessageBytes bounds one message or response body. Zero uses
	// DefaultMaxMessageBytes.
	MaxMessageBytes int
	// ClientName and ClientVersion identify this client in the handshake.
	ClientName    string
	ClientVersion string
	// ProtocolVersion is the MCP revision requested in the handshake.
	ProtocolVersion string
}

// normalized applies defaults to o.
func (o Options) normalized() Options {
	if o.Timeout <= 0 {
		o.Timeout = DefaultRequestTimeout
	}
	if o.MaxMessageBytes <= 0 {
		o.MaxMessageBytes = DefaultMaxMessageBytes
	}
	if strings.TrimSpace(o.ClientName) == "" {
		o.ClientName = DefaultClientName
	}
	if strings.TrimSpace(o.ClientVersion) == "" {
		o.ClientVersion = DefaultClientVersion
	}
	if strings.TrimSpace(o.ProtocolVersion) == "" {
		o.ProtocolVersion = DefaultProtocolVersion
	}
	return o
}

// ServerInfo describes the server implementation reported by initialize.
type ServerInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

// InitializeResult is the negotiated handshake of one server.
type InitializeResult struct {
	// ProtocolVersion is the MCP revision the server agreed to.
	ProtocolVersion string
	// Capabilities is the raw capability document of the server.
	Capabilities json.RawMessage
	// ServerInfo identifies the server implementation.
	ServerInfo ServerInfo
	// Instructions is the optional usage guidance the server published.
	Instructions string
}

// Tool is one tool advertised by an MCP server.
type Tool struct {
	// Name is the tool name passed to CallTool.
	Name string
	// Description tells the model what the tool does.
	Description string
	// InputSchema is the JSON Schema of the tool arguments. It is nil when the
	// server did not publish one.
	InputSchema json.RawMessage
	// Annotations is the raw annotation document, for example readOnlyHint.
	Annotations json.RawMessage
}

// ToolHints carries the MCP tool annotations of a Tool. A nil field means the
// server did not publish that hint, so a governance layer can tell an absent
// hint from an explicit false.
type ToolHints struct {
	// ReadOnlyHint is the readOnlyHint annotation of the tool.
	ReadOnlyHint *bool
	// DestructiveHint is the destructiveHint annotation of the tool.
	DestructiveHint *bool
	// IdempotentHint is the idempotentHint annotation of the tool.
	IdempotentHint *bool
}

// Hints decodes the annotation document of the tool. Unknown members are
// ignored and a malformed document yields zero hints, so callers fail closed.
func (t Tool) Hints() ToolHints {
	trimmed := strings.TrimSpace(string(t.Annotations))
	if trimmed == "" {
		return ToolHints{}
	}
	var wire struct {
		ReadOnlyHint    *bool `json:"readOnlyHint"`
		DestructiveHint *bool `json:"destructiveHint"`
		IdempotentHint  *bool `json:"idempotentHint"`
	}
	if err := json.Unmarshal([]byte(trimmed), &wire); err != nil {
		return ToolHints{}
	}
	return ToolHints{
		ReadOnlyHint:    wire.ReadOnlyHint,
		DestructiveHint: wire.DestructiveHint,
		IdempotentHint:  wire.IdempotentHint,
	}
}

// ReadOnlyHint reports the readOnlyHint annotation of the tool. The second
// return value is false when the server did not publish that annotation.
func (t Tool) ReadOnlyHint() (bool, bool) {
	hint := t.Hints().ReadOnlyHint
	if hint == nil {
		return false, false
	}
	return *hint, true
}

// wireTool is the tools/list wire shape of one tool.
type wireTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations json.RawMessage `json:"annotations"`
}

// ContentItem is one content block returned by tools/call.
type ContentItem struct {
	// Type is the MCP content type, for example text, image or resource.
	Type string
	// Text holds the text of a text item or the text of an embedded resource.
	Text string
	// MIMEType is the media type of an image or resource item.
	MIMEType string
	// Data holds base64 payloads of image items.
	Data string
	// URI is the resource identifier of a resource item.
	URI string
}

// CallResult is the outcome of one tools/call request.
type CallResult struct {
	// Content lists the content blocks the tool returned.
	Content []ContentItem
	// StructuredContent is the optional machine readable tool payload.
	StructuredContent json.RawMessage
	// IsError reports that the tool itself failed. Transport failures are
	// returned as errors instead.
	IsError bool
}

// Text concatenates the text of every text and resource content item.
func (r CallResult) Text() string {
	var b strings.Builder
	for _, item := range r.Content {
		if item.Text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(item.Text)
	}
	return b.String()
}

// wireContent is the tools/call wire shape of one content block.
type wireContent struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	MIMEType string `json:"mimeType"`
	Data     string `json:"data"`
	Resource *struct {
		URI      string `json:"uri"`
		MIMEType string `json:"mimeType"`
		Text     string `json:"text"`
	} `json:"resource"`
}

// wireCallResult is the tools/call wire result.
type wireCallResult struct {
	Content           []wireContent   `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent"`
	IsError           bool            `json:"isError"`
}

// Client is one MCP client bound to one server.
//
// Client is safe for concurrent use. Close is idempotent: it releases the
// transport, unblocks pending requests and lets the background reader goroutine
// of a stdio transport exit.
type Client struct {
	spec      protocol.MCPServerSpec
	transport Transport

	timeout         time.Duration
	clientName      string
	clientVersion   string
	protocolVersion string

	mu          sync.Mutex
	initialized bool
	initResult  InitializeResult
	closed      bool

	closeOnce sync.Once
	closeErr  error
}

// New validates opts and connects the client to its transport.
func New(opts Options) (*Client, error) {
	spec := opts.Spec
	if err := spec.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	opts = opts.normalized()

	transport := opts.Transport
	if transport == nil {
		switch {
		case opts.Stdio != nil:
			stream, err := newStdioTransport(opts.Stdio, opts.MaxMessageBytes)
			if err != nil {
				return nil, err
			}
			transport = stream
		case strings.TrimSpace(spec.URL) != "":
			httpTransport, err := newHTTPTransport(spec.URL, spec.Headers, opts.RoundTripper, int64(opts.MaxMessageBytes))
			if err != nil {
				return nil, err
			}
			transport = httpTransport
		default:
			stream, err := newProcessStream(spec.Command, spec.Args, spec.Env, opts.Stderr)
			if err != nil {
				return nil, err
			}
			stdio, err := newStdioTransport(stream, opts.MaxMessageBytes)
			if err != nil {
				_ = stream.Close()
				return nil, err
			}
			transport = stdio
		}
	}

	return &Client{
		spec:            copySpec(spec),
		transport:       transport,
		timeout:         opts.Timeout,
		clientName:      opts.ClientName,
		clientVersion:   opts.ClientVersion,
		protocolVersion: opts.ProtocolVersion,
	}, nil
}

// Spec returns a copy of the server description the client was built from.
func (c *Client) Spec() protocol.MCPServerSpec { return copySpec(c.spec) }

// Name returns the configured server name.
func (c *Client) Name() string { return c.spec.Name }

// ReadOnly reports the read only marker of the server spec. Tool governance
// layers use it to decide whether the tools of this server may change state.
func (c *Client) ReadOnly() bool { return c.spec.ReadOnly }

// Scopes returns a copy of the OAuth scopes declared by the server spec.
func (c *Client) Scopes() []string {
	return append([]string(nil), c.spec.Scopes...)
}

// HeaderNames returns the sorted names of the configured request headers. The
// values are never exposed because they may hold credentials.
func (c *Client) HeaderNames() []string { return headerNames(c.spec.Headers) }

// Initialized reports whether the handshake completed.
func (c *Client) Initialized() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.initialized
}

// ServerInfo returns the server implementation learned during the handshake.
func (c *Client) ServerInfo() ServerInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.initResult.ServerInfo
}

// Instructions returns the usage guidance published by the server.
func (c *Client) Instructions() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.initResult.Instructions
}

// Initialize performs the MCP handshake and reports the negotiated result. It
// is idempotent: later calls return the cached result.
func (c *Client) Initialize(ctx context.Context) (InitializeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return InitializeResult{}, ErrClientClosed
	}
	if c.initialized {
		return c.initResult, nil
	}

	requestCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	params, err := json.Marshal(map[string]any{
		initializeParamVer: c.protocolVersion,
		"capabilities":     map[string]any{},
		initializeClientInf: map[string]string{
			"name":    c.clientName,
			"version": c.clientVersion,
		},
	})
	if err != nil {
		return InitializeResult{}, fmt.Errorf("%w: encode initialize params: %v", ErrInvalidConfig, err)
	}
	raw, err := c.transport.Call(requestCtx, methodInitialize, params)
	if err != nil {
		return InitializeResult{}, wrapMethodError(methodInitialize, err)
	}
	var wire struct {
		ProtocolVersion string          `json:"protocolVersion"`
		Capabilities    json.RawMessage `json:"capabilities"`
		ServerInfo      ServerInfo      `json:"serverInfo"`
		Instructions    string          `json:"instructions"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return InitializeResult{}, fmt.Errorf("%w: decode initialize result: %v", ErrProtocol, err)
	}
	result := InitializeResult{
		ProtocolVersion: wire.ProtocolVersion,
		Capabilities:    wire.Capabilities,
		ServerInfo:      wire.ServerInfo,
		Instructions:    wire.Instructions,
	}
	if aware, ok := c.transport.(handshakeAware); ok && wire.ProtocolVersion != "" {
		aware.setProtocolVersion(wire.ProtocolVersion)
	}
	if err := c.transport.Notify(requestCtx, methodInitialized, nil); err != nil {
		return InitializeResult{}, wrapMethodError(methodInitialized, err)
	}
	c.initialized = true
	c.initResult = result
	return result, nil
}

// ListTools returns every tool the server advertises, following nextCursor
// pagination until the last page.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	var tools []Tool
	cursor := ""
	for page := 0; page < maxToolListPages; page++ {
		params := json.RawMessage("{}")
		if cursor != "" {
			encoded, err := json.Marshal(map[string]string{"cursor": cursor})
			if err != nil {
				return nil, fmt.Errorf("%w: encode tools/list params: %v", ErrInvalidConfig, err)
			}
			params = encoded
		}
		raw, err := c.call(ctx, methodListTools, params)
		if err != nil {
			return nil, err
		}
		var wire struct {
			Tools      []wireTool `json:"tools"`
			NextCursor string     `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			return nil, fmt.Errorf("%w: decode tools/list result: %v", ErrProtocol, err)
		}
		for _, entry := range wire.Tools {
			name := strings.TrimSpace(entry.Name)
			if name == "" {
				return nil, fmt.Errorf("%w: tools/list returned a tool without a name", ErrProtocol)
			}
			tools = append(tools, Tool{
				Name:        name,
				Description: entry.Description,
				InputSchema: entry.InputSchema,
				Annotations: entry.Annotations,
			})
		}
		if strings.TrimSpace(wire.NextCursor) == "" {
			return tools, nil
		}
		cursor = wire.NextCursor
	}
	return nil, fmt.Errorf("%w: tools/list pagination exceeded %d pages", ErrProtocol, maxToolListPages)
}

// CallTool invokes one tool of the server. A tool level failure is reported
// through the IsError flag of the result, not as an error.
func (c *Client) CallTool(ctx context.Context, name string, arguments json.RawMessage) (CallResult, error) {
	toolName := strings.TrimSpace(name)
	if toolName == "" {
		return CallResult{}, fmt.Errorf("%w: tool name is required", ErrInvalidConfig)
	}
	encodedArgs := json.RawMessage("{}")
	if trimmed := strings.TrimSpace(string(arguments)); trimmed != "" {
		if !json.Valid([]byte(trimmed)) {
			return CallResult{}, fmt.Errorf("%w: arguments for tool %q are not valid JSON", ErrInvalidConfig, toolName)
		}
		encodedArgs = json.RawMessage(trimmed)
	}
	params, err := json.Marshal(map[string]any{"name": toolName, "arguments": encodedArgs})
	if err != nil {
		return CallResult{}, fmt.Errorf("%w: encode tools/call params: %v", ErrInvalidConfig, err)
	}
	raw, err := c.call(ctx, methodCallTool, params)
	if err != nil {
		return CallResult{}, err
	}
	var wire wireCallResult
	if err := json.Unmarshal(raw, &wire); err != nil {
		return CallResult{}, fmt.Errorf("%w: decode tools/call result: %v", ErrProtocol, err)
	}
	result := CallResult{StructuredContent: wire.StructuredContent, IsError: wire.IsError}
	for _, item := range wire.Content {
		content := ContentItem{
			Type:     item.Type,
			Text:     item.Text,
			MIMEType: item.MIMEType,
			Data:     item.Data,
		}
		if item.Resource != nil {
			content.URI = item.Resource.URI
			if content.Text == "" {
				content.Text = item.Resource.Text
			}
			if content.MIMEType == "" {
				content.MIMEType = item.Resource.MIMEType
			}
		}
		result.Content = append(result.Content, content)
	}
	return result, nil
}

// Ping probes the server with an MCP ping request. It reports a transport or
// protocol failure as an error and returns nil when the server answers.
func (c *Client) Ping(ctx context.Context) error {
	if _, err := c.call(ctx, methodPing, nil); err != nil {
		return err
	}
	return nil
}

// Close releases the client and its transport. It is safe to call repeatedly.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		c.closeErr = c.transport.Close()
	})
	return c.closeErr
}

// call performs one JSON-RPC request with the configured per request timeout.
func (c *Client) call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return nil, ErrClientClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	raw, err := c.transport.Call(requestCtx, method, params)
	if err != nil {
		return nil, wrapMethodError(method, err)
	}
	return raw, nil
}

// wrapMethodError adds the method name to a transport failure while keeping
// JSON-RPC request errors in their server supplied shape.
func wrapMethodError(method string, err error) error {
	var requestErr *RequestError
	if errors.As(err, &requestErr) {
		return err
	}
	return fmt.Errorf("mcpclient: %s: %w", method, err)
}

// copySpec copies spec, including its maps and slices, so later mutations of
// the caller value cannot change a connected client.
func copySpec(spec protocol.MCPServerSpec) protocol.MCPServerSpec {
	copied := spec
	copied.Args = append([]string(nil), spec.Args...)
	copied.Scopes = append([]string(nil), spec.Scopes...)
	if spec.Env != nil {
		copied.Env = make(map[string]string, len(spec.Env))
		for key, value := range spec.Env {
			copied.Env[key] = value
		}
	}
	if spec.Headers != nil {
		copied.Headers = make(map[string]string, len(spec.Headers))
		for key, value := range spec.Headers {
			copied.Headers[key] = value
		}
	}
	return copied
}
