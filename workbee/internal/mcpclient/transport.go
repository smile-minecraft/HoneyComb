package mcpclient

import (
	"context"
	"encoding/json"
)

// Transport is the JSON-RPC 2.0 channel a Client speaks over. Every
// implementation must be safe for concurrent use: Call and Notify may run from
// several goroutines at once and Close must unblock them.
type Transport interface {
	// Call sends one JSON-RPC request and blocks until its response arrives or
	// ctx ends. A JSON-RPC error object is returned as a *RequestError.
	Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error)
	// Notify sends one JSON-RPC notification, which has no response.
	Notify(ctx context.Context, method string, params json.RawMessage) error
	// Close releases the transport. Close is idempotent.
	Close() error
}

// handshakeAware is an optional Transport extension that receives the protocol
// version negotiated by the initialize handshake. Transports that travel over
// streamable HTTP echo it on every later request.
type handshakeAware interface {
	setProtocolVersion(version string)
}
