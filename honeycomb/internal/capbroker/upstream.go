package capbroker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/mcpclient"
)

// Upstream defaults used by NewUpstreamLauncher.
const (
	// defaultUpstreamTimeout bounds one JSON-RPC request, including the
	// initialize handshake.
	defaultUpstreamTimeout = 60 * time.Second
	// defaultUpstreamClientName identifies HoneyComb during the MCP handshake.
	defaultUpstreamClientName = "honeycomb"
)

// StreamFactory opens the stream that replaces the child process stdio pair of
// a Command server. Tests inject an in-memory pipe so the real stdio code path
// runs without ever starting an external process.
type StreamFactory func(ctx context.Context, spec protocol.MCPServerSpec) (io.ReadWriteCloser, error)

// upstreamConfig holds the resolved settings of a launcher.
type upstreamConfig struct {
	timeout         time.Duration
	maxMessageBytes int
	stderr          io.Writer
	roundTripper    http.RoundTripper
	streams         StreamFactory
	clientName      string
	clientVersion   string
	protocolVersion string
}

// UpstreamOption customizes the launcher built by NewUpstreamLauncher.
type UpstreamOption func(*upstreamConfig)

// WithUpstreamTimeout bounds one JSON-RPC request of a launched upstream.
func WithUpstreamTimeout(d time.Duration) UpstreamOption {
	return func(c *upstreamConfig) {
		if d > 0 {
			c.timeout = d
		}
	}
}

// WithUpstreamMaxMessageBytes bounds one JSON-RPC message of a launched
// upstream.
func WithUpstreamMaxMessageBytes(n int) UpstreamOption {
	return func(c *upstreamConfig) {
		if n > 0 {
			c.maxMessageBytes = n
		}
	}
}

// WithUpstreamStderr receives the diagnostics of a launched child process. Nil
// discards them.
func WithUpstreamStderr(w io.Writer) UpstreamOption {
	return func(c *upstreamConfig) { c.stderr = w }
}

// WithUpstreamRoundTripper replaces the HTTP transport used for URL servers.
func WithUpstreamRoundTripper(rt http.RoundTripper) UpstreamOption {
	return func(c *upstreamConfig) { c.roundTripper = rt }
}

// WithUpstreamStreamFactory replaces the stdio stream of every Command server.
func WithUpstreamStreamFactory(fn StreamFactory) UpstreamOption {
	return func(c *upstreamConfig) { c.streams = fn }
}

// WithUpstreamClientInfo sets the name and version reported in the MCP
// handshake.
func WithUpstreamClientInfo(name, version string) UpstreamOption {
	return func(c *upstreamConfig) {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			c.clientName = trimmed
		}
		if trimmed := strings.TrimSpace(version); trimmed != "" {
			c.clientVersion = trimmed
		}
	}
}

// NewUpstreamLauncher returns a Launcher that connects real MCP servers with
// the shared pure Go client of workbee/pkg/mcpclient.
//
// Both transports of the protocol are supported: a Command spec starts a stdio
// child process and a URL spec speaks Streamable HTTP. A launch performs the
// initialize handshake before it reports success, so a Pool never hands out an
// upstream that did not complete the handshake.
func NewUpstreamLauncher(opts ...UpstreamOption) Launcher {
	cfg := upstreamConfig{
		timeout:    defaultUpstreamTimeout,
		clientName: defaultUpstreamClientName,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return func(ctx context.Context, spec protocol.MCPServerSpec) (Upstream, error) {
		return cfg.launch(ctx, spec)
	}
}

// launch dials and initializes one upstream server.
func (c upstreamConfig) launch(ctx context.Context, spec protocol.MCPServerSpec) (Upstream, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := spec.Validate(); err != nil {
		return nil, fmt.Errorf("capbroker: upstream %q: %w", spec.Name, err)
	}
	options := mcpclient.Options{
		Spec:            spec,
		RoundTripper:    c.roundTripper,
		Stderr:          c.stderr,
		Timeout:         c.timeout,
		MaxMessageBytes: c.maxMessageBytes,
		ClientName:      c.clientName,
		ClientVersion:   c.clientVersion,
		ProtocolVersion: c.protocolVersion,
	}
	if c.streams != nil && strings.TrimSpace(spec.URL) == "" {
		stream, err := c.streams(ctx, spec)
		if err != nil {
			return nil, fmt.Errorf("capbroker: upstream %q: %w", spec.Name, err)
		}
		if stream == nil {
			return nil, fmt.Errorf("capbroker: upstream %q: stream factory returned no stream", spec.Name)
		}
		options.Stdio = stream
	}
	client, err := mcpclient.New(options)
	if err != nil {
		return nil, fmt.Errorf("capbroker: upstream %q: %w", spec.Name, err)
	}
	if _, err := client.Initialize(ctx); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("capbroker: upstream %q: %w", spec.Name, err)
	}
	return &mcpUpstream{client: client}, nil
}

// mcpUpstream adapts one mcpclient.Client to the Upstream interface.
type mcpUpstream struct {
	client *mcpclient.Client
}

// ListTools returns the tool descriptors of the server with the MCP tool
// annotations translated into the firewall hints.
func (u *mcpUpstream) ListTools(ctx context.Context) ([]ToolDescriptor, error) {
	tools, err := u.client.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	descriptors := make([]ToolDescriptor, 0, len(tools))
	for _, tool := range tools {
		hints := tool.Hints()
		descriptors = append(descriptors, ToolDescriptor{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: tool.InputSchema,
			Annotations: ToolAnnotations{
				ReadOnlyHint:    hints.ReadOnlyHint,
				DestructiveHint: hints.DestructiveHint,
				IdempotentHint:  hints.IdempotentHint,
			},
		})
	}
	return descriptors, nil
}

// CallTool invokes one tool of the server.
//
// A tool that ran and failed is reported through ToolResult.IsError so the pool
// keeps the connection. Only a transport or protocol failure is returned as an
// error, which is what lets Pool drop and relaunch a broken upstream.
func (u *mcpUpstream) CallTool(ctx context.Context, name string, args map[string]any) (ToolResult, error) {
	encoded := json.RawMessage("{}")
	if len(args) > 0 {
		raw, err := json.Marshal(args)
		if err != nil {
			return ErrorResult(fmt.Sprintf("capbroker: encode arguments of tool %q: %v", name, err)), nil
		}
		encoded = raw
	}
	result, err := u.client.CallTool(ctx, name, encoded)
	if err != nil {
		return ToolResult{}, err
	}
	return convertToolResult(result), nil
}

// Ping probes the upstream with an MCP ping request.
func (u *mcpUpstream) Ping(ctx context.Context) error { return u.client.Ping(ctx) }

// Close releases the underlying client and its transport.
func (u *mcpUpstream) Close() error { return u.client.Close() }

// convertToolResult maps an MCP call result onto the broker result shape.
func convertToolResult(result mcpclient.CallResult) ToolResult {
	converted := ToolResult{
		Content: make([]ToolContent, 0, len(result.Content)),
		IsError: result.IsError,
	}
	for _, item := range result.Content {
		converted.Content = append(converted.Content, ToolContent{
			Type: item.Type,
			Text: item.Text,
		})
	}
	return converted
}
