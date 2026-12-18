package remote

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// MaxEventLineBytes bounds one server-sent event line.
const MaxEventLineBytes = 1 << 20

// StreamRequest describes one subscription attempt against the companion broker.
type StreamRequest struct {
	// Endpoint is the validated broker endpoint.
	Endpoint Endpoint
	// LastSeq is the highest sequence number the client applied. Zero asks the
	// broker for a fresh subscription.
	LastSeq int64
	// Token is the in-memory pairing credential, when the broker session has one.
	Token AuthToken
}

// Stream is one live companion event subscription.
type Stream interface {
	// Next blocks until the broker delivers the next event or the stream ends.
	Next(ctx context.Context) (protocol.Event, error)
	// Close releases the stream.
	Close() error
}

// Transport opens companion event streams.
type Transport interface {
	Open(ctx context.Context, req StreamRequest) (Stream, error)
}

// HTTPTransport reads the companion server-sent event stream over HTTPS.
type HTTPTransport struct {
	client *http.Client
}

// NewHTTPTransport returns a transport using client. A nil client is replaced
// by a client that requires TLS 1.2 or newer.
func NewHTTPTransport(client *http.Client) *HTTPTransport {
	if client == nil {
		client = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			},
		}
	}
	return &HTTPTransport{client: client}
}

// Open subscribes to the companion event stream.
func (t *HTTPTransport) Open(ctx context.Context, req StreamRequest) (Stream, error) {
	httpReq, err := newStreamRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	resp, err := t.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("remote: open stream: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("remote: open stream: unexpected status %d", resp.StatusCode)
	}
	return &sseStream{body: resp.Body, scanner: newEventScanner(resp.Body)}, nil
}

// newStreamRequest builds the server-sent event request for one subscription.
func newStreamRequest(ctx context.Context, req StreamRequest) (*http.Request, error) {
	if req.Endpoint.IsZero() {
		return nil, fmt.Errorf("%w: endpoint is required", ErrInvalidEndpoint)
	}
	if !req.Endpoint.Secure && !req.Endpoint.Loopback {
		return nil, fmt.Errorf("%w: %q", ErrInsecureEndpoint, req.Endpoint.String())
	}
	target := req.Endpoint.StreamURL(req.LastSeq)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("remote: build stream request: %w", err)
	}
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Cache-Control", "no-cache")
	if !req.Token.IsZero() {
		header, err := req.Token.AuthorizationHeader()
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Authorization", header)
	}
	return httpReq, nil
}

// sseStream reads protocol events from one server-sent event response body.
type sseStream struct {
	body    io.ReadCloser
	scanner *bufio.Scanner
	once    sync.Once
}

// newEventScanner returns a scanner sized for one protocol event line.
func newEventScanner(reader io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), MaxEventLineBytes)
	return scanner
}

// Next returns the next protocol event on the stream.
func (s *sseStream) Next(ctx context.Context) (protocol.Event, error) {
	if err := ctx.Err(); err != nil {
		return protocol.Event{}, err
	}
	for s.scanner.Scan() {
		event, ok, err := decodeEventLine(s.scanner.Text())
		if err != nil {
			return protocol.Event{}, err
		}
		if ok {
			return event, nil
		}
	}
	if err := s.scanner.Err(); err != nil {
		return protocol.Event{}, fmt.Errorf("remote: read stream: %w", err)
	}
	return protocol.Event{}, ErrStreamClosed
}

// Close releases the response body. It is safe to call more than once.
func (s *sseStream) Close() error {
	var err error
	s.once.Do(func() { err = s.body.Close() })
	return err
}

// decodeEventLine parses one server-sent event line. Blank lines, comments,
// and non-data fields report ok == false so the caller keeps reading.
func decodeEventLine(line string) (protocol.Event, bool, error) {
	trimmed := strings.TrimSpace(strings.TrimRight(line, "\r"))
	if trimmed == "" || strings.HasPrefix(trimmed, ":") {
		return protocol.Event{}, false, nil
	}
	if !strings.HasPrefix(trimmed, "data:") {
		return protocol.Event{}, false, nil
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if payload == "" {
		return protocol.Event{}, false, nil
	}
	var event protocol.Event
	if err := json.Unmarshal([]byte(payload), &event); err != nil {
		return protocol.Event{}, false, fmt.Errorf("remote: decode event: %w", err)
	}
	if err := event.Validate(); err != nil {
		return protocol.Event{}, false, fmt.Errorf("remote: decode event: %w", err)
	}
	return event, true, nil
}
