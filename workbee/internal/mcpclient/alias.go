// Package mcpclient keeps the historical internal import path alive while the
// implementation now lives in github.com/smile-minecraft/HoneyComb/workbee/pkg/mcpclient.
//
// Every exported identifier is an alias of the shared package, so values are
// interchangeable between the two import paths and existing callers keep
// working without a code change.
package mcpclient

import shared "github.com/smile-minecraft/HoneyComb/workbee/pkg/mcpclient"

// Client defaults re-exported from the shared package.
const (
	// DefaultRequestTimeout bounds one JSON-RPC request.
	DefaultRequestTimeout = shared.DefaultRequestTimeout
	// DefaultMaxMessageBytes bounds one JSON-RPC message or response body.
	DefaultMaxMessageBytes = shared.DefaultMaxMessageBytes
	// DefaultProtocolVersion is the MCP revision the client negotiates.
	DefaultProtocolVersion = shared.DefaultProtocolVersion
	// DefaultClientName identifies the client during the handshake.
	DefaultClientName = shared.DefaultClientName
	// DefaultClientVersion is the client version reported to servers.
	DefaultClientVersion = shared.DefaultClientVersion
)

// Errors reported by the shared package.
var (
	// ErrProtocol reports a malformed JSON-RPC envelope from a server.
	ErrProtocol = shared.ErrProtocol
	// ErrInvalidConfig reports an unusable Options or MCPServerSpec.
	ErrInvalidConfig = shared.ErrInvalidConfig
	// ErrTransportClosed reports an operation on a closed transport.
	ErrTransportClosed = shared.ErrTransportClosed
	// ErrClientClosed reports an operation on a closed client.
	ErrClientClosed = shared.ErrClientClosed
	// ErrResponseTooLarge reports a response body beyond the configured cap.
	ErrResponseTooLarge = shared.ErrResponseTooLarge
)

// Aliases of the shared package types.
type (
	// Client is one MCP client bound to one server.
	Client = shared.Client
	// Options configures a Client.
	Options = shared.Options
	// Transport carries JSON-RPC messages to one MCP server.
	Transport = shared.Transport
	// ServerInfo describes the server implementation reported by initialize.
	ServerInfo = shared.ServerInfo
	// InitializeResult is the negotiated handshake of one server.
	InitializeResult = shared.InitializeResult
	// Tool is one tool advertised by an MCP server.
	Tool = shared.Tool
	// ToolHints carries the MCP tool annotations of a Tool.
	ToolHints = shared.ToolHints
	// ContentItem is one content block returned by tools/call.
	ContentItem = shared.ContentItem
	// CallResult is the outcome of one tools/call request.
	CallResult = shared.CallResult
	// RequestError is a JSON-RPC error object returned by a server.
	RequestError = shared.RequestError
)

// New validates opts and connects the client to its transport.
func New(opts Options) (*Client, error) { return shared.New(opts) }
