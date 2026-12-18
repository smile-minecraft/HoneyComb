package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
)

// streamableHTTPTransport speaks JSON-RPC 2.0 over the MCP streamable HTTP
// transport: every request is one POST to the configured endpoint and the
// response is either a JSON envelope or a short server-sent event stream.
//
// Server credentials travel in the configured headers. Header values are never
// included in error messages, events or logs produced by this package.
type streamableHTTPTransport struct {
	endpoint         string
	headers          map[string]string
	client           *http.Client
	maxResponseBytes int64

	mu              sync.Mutex
	sessionID       string
	protocolVersion string
	nextID          int64
	closed          bool
}

// newHTTPTransport validates endpoint and headers and builds the transport.
func newHTTPTransport(endpoint string, headers map[string]string, roundTripper http.RoundTripper, maxResponseBytes int64) (*streamableHTTPTransport, error) {
	trimmed := strings.TrimSpace(endpoint)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: mcp server url is required", ErrInvalidConfig)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: parse mcp server url %q", ErrInvalidConfig, redactURL(trimmed))
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("%w: mcp server url %q must use http or https", ErrInvalidConfig, redactURL(trimmed))
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("%w: mcp server url %q has no host", ErrInvalidConfig, redactURL(trimmed))
	}
	if maxResponseBytes <= 0 {
		maxResponseBytes = DefaultMaxMessageBytes
	}
	copied := make(map[string]string, len(headers))
	for key, value := range headers {
		if strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("%w: mcp server headers must not contain an empty name", ErrInvalidConfig)
		}
		copied[key] = value
	}
	transport := roundTripper
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &streamableHTTPTransport{
		endpoint:         trimmed,
		headers:          copied,
		client:           &http.Client{Transport: transport},
		maxResponseBytes: maxResponseBytes,
	}, nil
}

// Call implements Transport.
func (t *streamableHTTPTransport) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := t.nextRequestID()
	payload, err := marshalRequest(id, method, params)
	if err != nil {
		return nil, err
	}
	messages, err := t.post(ctx, payload)
	if err != nil {
		return nil, err
	}
	msg, found := findResponse(messages, id)
	if !found {
		return nil, fmt.Errorf("%w: %s response is missing from the server reply", ErrProtocol, method)
	}
	return responseResult(method, msg)
}

// Notify implements Transport. A notification is posted without an id and the
// server acknowledges it with an empty body.
func (t *streamableHTTPTransport) Notify(ctx context.Context, method string, params json.RawMessage) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	payload, err := marshalRequest(0, method, params)
	if err != nil {
		return err
	}
	if _, err := t.post(ctx, payload); err != nil {
		return err
	}
	return nil
}

// Close implements Transport. It is idempotent and rejects later calls.
func (t *streamableHTTPTransport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	return nil
}

// setProtocolVersion implements handshakeAware.
func (t *streamableHTTPTransport) setProtocolVersion(version string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.protocolVersion = strings.TrimSpace(version)
}

// post sends one JSON-RPC message and returns every envelope of the reply.
func (t *streamableHTTPTransport) post(ctx context.Context, payload []byte) ([]rpcMessage, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("%w: build request for %q", ErrInvalidConfig, redactURL(t.endpoint))
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")

	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil, ErrTransportClosed
	}
	sessionID := t.sessionID
	protocolVersion := t.protocolVersion
	t.mu.Unlock()

	for key, value := range t.headers {
		request.Header.Set(key, value)
	}
	if sessionID != "" {
		request.Header.Set("Mcp-Session-Id", sessionID)
	}
	if protocolVersion != "" {
		request.Header.Set("MCP-Protocol-Version", protocolVersion)
	}

	response, err := t.client.Do(request)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return nil, fmt.Errorf("mcpclient: %s %s: %w", urlErr.Op, redactURL(urlErr.URL), urlErr.Err)
		}
		return nil, fmt.Errorf("mcpclient: post to %s: %w", redactURL(t.endpoint), err)
	}
	defer func() { _ = response.Body.Close() }()

	if session := strings.TrimSpace(response.Header.Get("Mcp-Session-Id")); session != "" {
		t.mu.Lock()
		t.sessionID = session
		t.mu.Unlock()
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, t.maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("mcpclient: read response body: %w", err)
	}
	if int64(len(body)) > t.maxResponseBytes {
		return nil, fmt.Errorf("%w: response body exceeds %d bytes", ErrResponseTooLarge, t.maxResponseBytes)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, &httpStatusError{
			Endpoint:   redactURL(t.endpoint),
			StatusCode: response.StatusCode,
			Detail:     snippet(body),
		}
	}
	return decodeMessages(body, response.Header.Get("Content-Type"))
}

// httpStatusError reports a non success HTTP response. It never includes the
// request headers, so configured credentials cannot leak through it.
type httpStatusError struct {
	Endpoint   string
	StatusCode int
	Detail     string
}

// Error implements the error interface.
func (e *httpStatusError) Error() string {
	status := fmt.Sprintf("%d", e.StatusCode)
	if text := http.StatusText(e.StatusCode); text != "" {
		status += " " + text
	}
	if e.Detail == "" {
		return fmt.Sprintf("mcpclient: %s returned %s", e.Endpoint, status)
	}
	return fmt.Sprintf("mcpclient: %s returned %s: %s", e.Endpoint, status, e.Detail)
}

// nextRequestID allocates the next positive JSON-RPC request id.
func (t *streamableHTTPTransport) nextRequestID() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextID++
	return t.nextID
}

// headerNames returns the sorted header names of a server spec. Only names are
// ever reported; values may hold credentials.
func headerNames(headers map[string]string) []string {
	names := make([]string, 0, len(headers))
	for key := range headers {
		names = append(names, key)
	}
	sort.Strings(names)
	return names
}

// redactURL removes userinfo, query and fragment so a configured endpoint can
// be reported without leaking credentials embedded in it.
func redactURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "mcp endpoint"
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

// snippet trims a response body into a short single line for error reporting.
func snippet(body []byte) string {
	text := strings.Join(strings.Fields(string(body)), " ")
	const limit = 200
	if len(text) > limit {
		return text[:limit] + "..."
	}
	return text
}
