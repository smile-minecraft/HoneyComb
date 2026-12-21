package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Errors reported by the gateway RPC client.
var (
	// ErrUnauthorized reports a gateway that refused the pairing credential.
	ErrUnauthorized = errors.New("remote: the broker refused the pairing credential")
	// ErrActionNotAuthorised reports a gateway that does not let this device
	// raise GenUI actions. A honeycombd that serves genui.dispatchAction to a
	// paired device answers the call; an older daemon, whose remote gateway
	// serves genui.snapshot only, refuses the method before it reaches the GenUI
	// runtime. The companion shows both as a device that may not act yet.
	ErrActionNotAuthorised = errors.New("remote: the broker does not let this device raise GenUI actions")
)

// Gateway JSON-RPC error codes the companion reacts to.
const (
	rpcCodeMethodNotFound = -32601
	rpcCodeUnauthorized   = -32001
)

// DefaultRPCTimeout bounds one gateway round trip that carries no deadline.
const DefaultRPCTimeout = 15 * time.Second

// maxRPCResponseBytes caps the answer of one gateway call. A GenUI snapshot of
// a large session is the biggest answer the companion asks for.
const maxRPCResponseBytes = 4 << 20

// RPCError is one JSON-RPC error object of the honeycombd gateway.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Error renders the gateway error.
func (e *RPCError) Error() string {
	return fmt.Sprintf("remote: gateway error %d: %s", e.Code, e.Message)
}

// RPCClient speaks the honeycombd gateway routes that sit beside the companion
// event stream: the health probe that names the broker boot and the JSON-RPC
// route the GenUI snapshot and actions travel over.
//
// It is built from the same validated endpoint as the stream, so the transport
// policy of the companion holds for every request it sends: no plaintext hop
// outside loopback, and the pairing credential only ever travels to that one
// origin.
type RPCClient struct {
	client   *http.Client
	endpoint Endpoint
	token    AuthToken
	timeout  time.Duration
}

// NewRPCClient returns a gateway client for a validated endpoint. A nil client
// is replaced by one that requires TLS 1.2 or newer.
func NewRPCClient(endpoint Endpoint, token AuthToken, client *http.Client) (*RPCClient, error) {
	if endpoint.IsZero() {
		return nil, fmt.Errorf("%w: endpoint is required", ErrInvalidEndpoint)
	}
	if !endpoint.Secure && !endpoint.Loopback {
		return nil, fmt.Errorf("%w: %q", ErrInsecureEndpoint, endpoint.String())
	}
	if client == nil {
		client = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			},
		}
	}
	return &RPCClient{
		client:   client,
		endpoint: endpoint,
		token:    token,
		timeout:  DefaultRPCTimeout,
	}, nil
}

// Endpoint returns the broker origin the client talks to.
func (c *RPCClient) Endpoint() Endpoint { return c.endpoint }

// authorize attaches the pairing credential to one gateway request.
func (c *RPCClient) authorize(request *http.Request) error {
	if c.token.IsZero() {
		return nil
	}
	header, err := c.token.AuthorizationHeader()
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", header)
	return nil
}

// deadline bounds a call that carries no deadline of its own.
func (c *RPCClient) deadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, c.timeout)
}

// rpcEnvelope is one JSON-RPC request and the answer to it.
type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// call sends one JSON-RPC request to the gateway and decodes its result.
func (c *RPCClient) call(ctx context.Context, method string, params any, result any) error {
	body, err := json.Marshal(rpcEnvelope{JSONRPC: "2.0", Method: method, Params: params, ID: 1})
	if err != nil {
		return fmt.Errorf("remote: encode %s request: %w", method, err)
	}
	target := c.endpoint.RPCURL()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("remote: build %s request: %w", method, err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if err := c.authorize(request); err != nil {
		return err
	}
	response, err := c.client.Do(request)
	if err != nil {
		return fmt.Errorf("remote: %s: %w", method, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusUnauthorized {
		return ErrUnauthorized
	}
	limited := io.LimitReader(response.Body, maxRPCResponseBytes)
	var envelope rpcEnvelope
	if err := json.NewDecoder(limited).Decode(&envelope); err != nil {
		return fmt.Errorf("remote: decode %s answer (status %d): %w", method, response.StatusCode, err)
	}
	if envelope.Error != nil {
		if envelope.Error.Code == rpcCodeUnauthorized {
			return fmt.Errorf("%w: %s", ErrUnauthorized, envelope.Error.Message)
		}
		return &RPCError{Code: envelope.Error.Code, Message: envelope.Error.Message}
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("remote: %s: unexpected status %d", method, response.StatusCode)
	}
	if result == nil || len(envelope.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(envelope.Result, result); err != nil {
		return fmt.Errorf("remote: decode %s result: %w", method, err)
	}
	return nil
}

// Snapshot asks the broker for every live artifact plus its boot id and cursor.
func (c *RPCClient) Snapshot(ctx context.Context, params protocol.GenUISnapshotRequest) (protocol.GenUISnapshot, error) {
	if err := params.Validate(); err != nil {
		return protocol.GenUISnapshot{}, fmt.Errorf("remote: snapshot request rejected: %w", err)
	}
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	var snapshot protocol.GenUISnapshot
	if err := c.call(ctx, protocol.GenUIMethodSnapshot, params, &snapshot); err != nil {
		return protocol.GenUISnapshot{}, err
	}
	if err := snapshot.Validate(); err != nil {
		return protocol.GenUISnapshot{}, fmt.Errorf("remote: snapshot rejected: %w", err)
	}
	return snapshot, nil
}

// DispatchGenUIAction sends one GenUI action to the broker, with the request
// id of the event as its idempotency key, so a resend is applied at most once.
func (c *RPCClient) DispatchGenUIAction(ctx context.Context, event protocol.UIActionEvent) (protocol.UIActionAck, error) {
	if err := event.Validate(); err != nil {
		return protocol.UIActionAck{}, fmt.Errorf("remote: action rejected: %w", err)
	}
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	var ack protocol.UIActionAck
	if err := c.call(ctx, protocol.GenUIMethodDispatchAction, event, &ack); err != nil {
		var rpcErr *RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == rpcCodeMethodNotFound {
			return protocol.UIActionAck{}, fmt.Errorf("%w: %v", ErrActionNotAuthorised, err)
		}
		return protocol.UIActionAck{}, err
	}
	if err := ack.Validate(); err != nil {
		return protocol.UIActionAck{}, fmt.Errorf("remote: acknowledgement rejected: %w", err)
	}
	return ack, nil
}
