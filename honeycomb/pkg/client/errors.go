package client

import (
	"errors"
	"strconv"
)

// Sentinel errors returned by this package. Callers match them with errors.Is.
var (
	// ErrInvalidConfig reports a client configuration that cannot connect.
	ErrInvalidConfig = errors.New("client: invalid configuration")
	// ErrInsecureEndpoint reports a plaintext endpoint that is not loopback.
	ErrInsecureEndpoint = errors.New("client: endpoint must be https, a unix socket or loopback")
	// ErrUnauthorized reports a rejected or missing device token.
	ErrUnauthorized = errors.New("client: unauthorized")
	// ErrUnavailable reports a daemon that refused the connection.
	ErrUnavailable = errors.New("client: daemon unavailable")
	// ErrClosed reports a call on a closed client.
	ErrClosed = errors.New("client: client is closed")
	// ErrNotSupported reports an operation an implementation cannot serve.
	ErrNotSupported = errors.New("client: operation not supported")
	// ErrRPC reports a JSON-RPC error returned by the daemon.
	ErrRPC = errors.New("client: rpc error")
)

// RPCError is a JSON-RPC error envelope returned by honeycombd. It wraps ErrRPC
// so callers can tell a method error from a transport failure.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

// Error implements error.
func (e *RPCError) Error() string {
	if e == nil {
		return "client: rpc error"
	}
	return "client: rpc error " + strconv.Itoa(e.Code) + ": " + e.Message
}

// Unwrap reports ErrRPC so errors.Is(err, ErrRPC) holds.
func (e *RPCError) Unwrap() error { return ErrRPC }
