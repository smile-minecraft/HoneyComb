package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
)

// MaxResponseBytes bounds one JSON-RPC response body so a hostile or broken
// daemon cannot exhaust client memory. An answer that carries one stored
// attachment is base64 of the file at the daemon's limit, which stays inside it.
const MaxResponseBytes = 16 << 20

// rpcRequest is one JSON-RPC 2.0 request envelope.
type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// rpcResponse is one JSON-RPC 2.0 response envelope.
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// rpcTransport posts JSON-RPC requests to one URL.
type rpcTransport struct {
	httpClient *http.Client
	endpoint   string
	token      string
	// headers travel with every request of this transport. A local client
	// declares its caller scope with them, so the daemon authorises it as the
	// surface it is instead of guessing.
	headers http.Header
	nextID  atomic.Int64
}

// newRPCTransport builds a transport for one endpoint.
func newRPCTransport(httpClient *http.Client, endpoint, token string) *rpcTransport {
	return newRPCTransportWithHeaders(httpClient, endpoint, token, nil)
}

// newRPCTransportWithHeaders builds a transport that sends header with every
// request. The header is copied, so a caller may change its own map afterwards.
func newRPCTransportWithHeaders(httpClient *http.Client, endpoint, token string, header http.Header) *rpcTransport {
	var copied http.Header
	if len(header) > 0 {
		copied = make(http.Header, len(header))
		for name, values := range header {
			copied[name] = append([]string(nil), values...)
		}
	}
	return &rpcTransport{httpClient: httpClient, endpoint: endpoint, token: token, headers: copied}
}

// call sends one request and returns the raw result payload.
func (t *rpcTransport) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(method) == "" {
		return nil, fmt.Errorf("%w: method is required", ErrInvalidConfig)
	}
	body, err := json.Marshal(rpcRequest{
		JSONRPC: JSONRPCVersion,
		ID:      t.nextID.Add(1),
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: encode request: %v", ErrInvalidConfig, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	for name, values := range t.headers {
		if req.Header.Get(name) != "" {
			continue
		}
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	resp, err := t.httpClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %v", ErrUnavailable, err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("%w: %s", ErrUnauthorized, strings.TrimSpace(string(payload)))
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%w: %s", ErrNotSupported, strings.TrimSpace(string(payload)))
	case resp.StatusCode >= 400 && len(payload) == 0:
		return nil, fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	}
	var envelope rpcResponse
	if err := json.Unmarshal(payload, &envelope); err != nil {
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("%w: status %d: %s", ErrUnavailable, resp.StatusCode, strings.TrimSpace(string(payload)))
		}
		return nil, fmt.Errorf("%w: decode response: %v", ErrRPC, err)
	}
	if envelope.Error != nil {
		if envelope.Error.Code == CodeUnauthorized {
			return nil, fmt.Errorf("%w: %s", ErrUnauthorized, envelope.Error.Message)
		}
		return nil, envelope.Error
	}
	return envelope.Result, nil
}

// eventStream is the plumbing every streaming client shares: a channel the
// caller reads and a cancel function Close uses to stop the pump.
type eventStream struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	closed bool
}

// start launches the pump and returns the channel the caller reads.
func (s *eventStream) start(ctx context.Context, size int, pump func(ctx context.Context, out chan<- Event)) <-chan Event {
	if size <= 0 {
		size = 64
	}
	out := make(chan Event, size)
	streamCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		close(out)
		return out
	}
	prevCancel, prevDone := s.cancel, s.done
	s.cancel = cancel
	s.done = done
	s.mu.Unlock()
	if prevCancel != nil {
		prevCancel()
		if prevDone != nil {
			<-prevDone
		}
	}
	go func() {
		defer close(done)
		defer close(out)
		pump(streamCtx, out)
	}()
	return out
}

// stop cancels the pump and waits for it to exit.
func (s *eventStream) stop() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	cancel := s.cancel
	done := s.done
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// sendEvent delivers one event unless the stream is already cancelled.
func sendEvent(ctx context.Context, out chan<- Event, ev Event) bool {
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

// errStreamClosed reports a pump that stopped because the client closed.
var errStreamClosed = errors.New("client: event stream closed")
