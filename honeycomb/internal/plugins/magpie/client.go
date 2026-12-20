// Package magpie implements the native Magpie gateway plugin: a Go standard
// library HTTP client for the Magpie API, the conversion of Magpie quota
// entries into protocol quota buckets, and the declarative UI snapshot the
// clients render.
package magpie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the loopback Magpie gateway every default targets.
	DefaultBaseURL = "http://127.0.0.1:3425"
	// DefaultMaxResponseBytes caps one Magpie response body at 4 MiB.
	DefaultMaxResponseBytes int64 = 4 << 20
	// maxResponseBytesCap is the largest response cap WithMaxResponseBytes accepts.
	maxResponseBytesCap int64 = 64 << 20
	// defaultRequestTimeout bounds one request whose endpoint does not long poll.
	defaultRequestTimeout = 15 * time.Second
	// routeTimeoutSlack is added to the bounded Route wait so a long poll can
	// finish before the client gives up.
	routeTimeoutSlack = 10 * time.Second
	// MaxRouteWaitSec is the longest long poll wait Route will request.
	MaxRouteWaitSec = 60
	// defaultUserAgent identifies the plugin to the gateway.
	defaultUserAgent = "HoneyComb-Magpie-Plugin/0.1"
	// redactedToken replaces a credential before it reaches a message.
	redactedToken = "[redacted]"
	// maxErrorMessageBytes caps the server supplied text echoed in an error.
	maxErrorMessageBytes = 512
	// gatewayKeyHeldCode is the gateway error.code of a held gateway key.
	gatewayKeyHeldCode = "gateway_key_held"
)

var (
	// ErrGatewayKeyHeld reports the gateway 403 gateway_key_held refusal: the
	// gateway key is held and no upstream request may be made.
	ErrGatewayKeyHeld = errors.New("magpie: gateway key held")
	// ErrResponseTooLarge reports a response body beyond the client limit.
	ErrResponseTooLarge = errors.New("magpie: response body exceeds the size limit")
	// ErrInvalidBaseURL reports a base URL that is not an absolute http(s) URL.
	ErrInvalidBaseURL = errors.New("magpie: invalid base URL")
	// ErrUnexpectedStatus reports a non 2xx gateway status.
	ErrUnexpectedStatus = errors.New("magpie: unexpected gateway status")
	// ErrMalformedResponse reports a body that is not the expected JSON.
	ErrMalformedResponse = errors.New("magpie: malformed response body")
)

// StatusError is the error of a non 2xx Magpie response. It carries the HTTP
// status and the gateway error code, never the request credential.
type StatusError struct {
	// StatusCode is the HTTP status the gateway returned.
	StatusCode int
	// Code is the machine readable error.code of the response, when present.
	Code string
	// Message is the sanitized error.message of the response, when present.
	Message string
	// Endpoint is the request path that failed.
	Endpoint string
}

// Error implements the error interface. It never carries the API key: the
// message is sanitized and truncated before it is stored.
func (e *StatusError) Error() string {
	detail := e.Code
	if e.Message != "" {
		if detail == "" {
			detail = e.Message
		} else {
			detail = detail + ": " + e.Message
		}
	}
	if detail == "" {
		return fmt.Sprintf("magpie: GET %s returned HTTP %d", e.Endpoint, e.StatusCode)
	}
	return fmt.Sprintf("magpie: GET %s returned HTTP %d (%s)", e.Endpoint, e.StatusCode, detail)
}

// Unwrap keeps errors.Is(err, ErrGatewayKeyHeld) and errors.Is(err,
// ErrUnexpectedStatus) working for every non 2xx response.
func (e *StatusError) Unwrap() error {
	if e.StatusCode == http.StatusForbidden && strings.EqualFold(e.Code, gatewayKeyHeldCode) {
		return ErrGatewayKeyHeld
	}
	return ErrUnexpectedStatus
}

// Timestamp decodes a Magpie timestamp that may be an RFC 3339 string or a unix
// second count. The zero value means the gateway did not report a time.
type Timestamp struct {
	time.Time
	set bool
}

// UnmarshalJSON accepts an RFC 3339 string, a numeric unix second count, an
// empty string, or null.
func (t *Timestamp) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*t = Timestamp{}
		return nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return errors.New("magpie: timestamp must be a string or a number")
		}
		text = strings.TrimSpace(text)
		if text == "" {
			*t = Timestamp{}
			return nil
		}
		parsed, err := time.Parse(time.RFC3339Nano, text)
		if err != nil {
			return errors.New("magpie: timestamp is not an RFC 3339 string")
		}
		*t = Timestamp{Time: parsed, set: true}
		return nil
	}
	var seconds float64
	if err := json.Unmarshal(trimmed, &seconds); err != nil {
		return errors.New("magpie: timestamp must be a string or a number")
	}
	if seconds <= 0 {
		*t = Timestamp{}
		return nil
	}
	whole := int64(seconds)
	nanos := int64(math.Round((seconds - float64(whole)) * float64(time.Second)))
	*t = Timestamp{Time: time.Unix(whole, nanos).UTC(), set: true}
	return nil
}

// MarshalJSON renders a reported timestamp as RFC 3339 and an unreported one as
// null.
func (t Timestamp) MarshalJSON() ([]byte, error) {
	if !t.set {
		return []byte("null"), nil
	}
	return json.Marshal(t.Time.UTC())
}

// IsSet reports whether the gateway reported a timestamp.
func (t Timestamp) IsSet() bool { return t.set }

// Pointer returns a copy of the reported time, or nil when none was reported.
func (t Timestamp) Pointer() *time.Time {
	if !t.set {
		return nil
	}
	value := t.Time
	return &value
}

// Client is a Magpie HTTP API client. It is safe for concurrent use.
type Client struct {
	endpoint  *url.URL
	token     string
	http      *http.Client
	maxBytes  int64
	userAgent string
}

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient replaces the HTTP client. A nil client keeps the default.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) {
		if client != nil {
			c.http = client
		}
	}
}

// WithMaxResponseBytes caps every response body. A value outside 1..64 MiB
// falls back to DefaultMaxResponseBytes, so the cap can never be lifted.
func WithMaxResponseBytes(limit int64) Option {
	return func(c *Client) {
		if limit <= 0 || limit > maxResponseBytesCap {
			c.maxBytes = DefaultMaxResponseBytes
			return
		}
		c.maxBytes = limit
	}
}

// WithUserAgent replaces the User-Agent header. A blank value keeps the default.
func WithUserAgent(agent string) Option {
	return func(c *Client) {
		if trimmed := strings.TrimSpace(agent); trimmed != "" {
			c.userAgent = trimmed
		}
	}
}

// NewClient returns a client for the Magpie gateway at baseURL. An empty
// baseURL targets DefaultBaseURL, and a trailing / or /v1 is stripped so both
// gateway root and gateway API URLs work. token is sent as a Bearer credential
// and is never included in an error message.
func NewClient(baseURL, token string, opts ...Option) (*Client, error) {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		raw = DefaultBaseURL
	}
	endpoint, err := NormalizeBaseURL(raw)
	if err != nil {
		return nil, err
	}
	client := &Client{
		endpoint:  endpoint,
		token:     strings.TrimSpace(token),
		http:      &http.Client{},
		maxBytes:  DefaultMaxResponseBytes,
		userAgent: defaultUserAgent,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(client)
		}
	}
	if client.http == nil {
		client.http = &http.Client{}
	}
	if client.maxBytes <= 0 || client.maxBytes > maxResponseBytesCap {
		client.maxBytes = DefaultMaxResponseBytes
	}
	if strings.TrimSpace(client.userAgent) == "" {
		client.userAgent = defaultUserAgent
	}
	return client, nil
}

// NormalizeBaseURL validates a gateway base URL and strips any trailing slash
// and /v1 suffix. Credentials, query strings and fragments are refused so a
// secret can never ride inside the base URL.
func NormalizeBaseURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: a base URL is required", ErrInvalidBaseURL)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: must be an absolute http or https URL", ErrInvalidBaseURL)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return nil, fmt.Errorf("%w: scheme must be http or https", ErrInvalidBaseURL)
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("%w: host is required", ErrInvalidBaseURL)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w: must not embed credentials", ErrInvalidBaseURL)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("%w: must not carry a query or fragment", ErrInvalidBaseURL)
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	path := strings.TrimRight(parsed.Path, "/")
	path = strings.TrimSuffix(path, "/v1")
	parsed.Path = strings.TrimRight(path, "/")
	parsed.RawPath = ""
	return parsed, nil
}

// BaseURL returns the normalized gateway base URL. It never contains a token.
func (c *Client) BaseURL() string {
	if c == nil || c.endpoint == nil {
		return ""
	}
	return c.endpoint.String()
}

// Hello reads GET /api/hello.
func (c *Client) Hello(ctx context.Context) (*HelloInfo, error) {
	body, err := c.do(ctx, "/api/hello", nil, nil, defaultRequestTimeout)
	if err != nil {
		return nil, err
	}
	var hello HelloInfo
	if err := decodeJSON(body, "hello", &hello); err != nil {
		return nil, err
	}
	return &hello, nil
}

// Models reads GET /v1/models. A non-empty kind narrows the list with
// ?kind=<kind>. Every group/* model is flagged IsGroup and every auto/* alias
// is flagged IsAuto.
func (c *Client) Models(ctx context.Context, kind string) (*ModelList, error) {
	query := url.Values{}
	if trimmed := strings.TrimSpace(kind); trimmed != "" {
		query.Set("kind", trimmed)
	}
	body, err := c.do(ctx, "/v1/models", query, nil, defaultRequestTimeout)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Object string  `json:"object"`
		Data   []Model `json:"data"`
		Models []Model `json:"models"`
	}
	if err := decodeJSON(body, "models", &payload); err != nil {
		return nil, err
	}
	models := payload.Data
	if models == nil {
		models = payload.Models
	}
	if models == nil {
		models = []Model{}
	}
	for i := range models {
		models[i].ID = strings.TrimSpace(models[i].ID)
		models[i].IsGroup = IsGroupModelID(models[i].ID)
		models[i].IsAuto = IsAutoModelID(models[i].ID)
	}
	return &ModelList{Object: payload.Object, Data: models}, nil
}

// Quotas reads GET /v1/magpie/quotas. keptOnly forces ?kept=1 so the gateway
// answers from its cache instead of polling the upstream vendors.
func (c *Client) Quotas(ctx context.Context, keptOnly bool) (*QuotaReport, error) {
	query := url.Values{}
	if keptOnly {
		query.Set("kept", "1")
	}
	body, err := c.do(ctx, "/v1/magpie/quotas", query, nil, defaultRequestTimeout)
	if err != nil {
		return nil, err
	}
	var payload struct {
		AsOf   Timestamp    `json:"asOf"`
		Kept   bool         `json:"kept"`
		Quotas []QuotaEntry `json:"quotas"`
		Data   []QuotaEntry `json:"data"`
	}
	if err := decodeJSON(body, "quotas", &payload); err != nil {
		return nil, err
	}
	entries := payload.Quotas
	if entries == nil {
		entries = payload.Data
	}
	if entries == nil {
		entries = []QuotaEntry{}
	}
	return &QuotaReport{AsOf: payload.AsOf, Kept: keptOnly || payload.Kept, Quotas: entries}, nil
}

// QuotasCached reads the gateway cached quota view. It always sends kept=1 so
// polling the plugin never reaches the upstream vendor APIs.
func (c *Client) QuotasCached(ctx context.Context) (*QuotaReport, error) {
	return c.Quotas(ctx, true)
}

// Route reads GET /v1/magpie/route for the next routing decision of a session.
// afterSeq resumes after the last seen sequence number and waitSec long polls,
// clamped to 0..MaxRouteWaitSec.
func (c *Client) Route(ctx context.Context, sessionID string, afterSeq int64, waitSec int) (*RouteDecision, error) {
	session := strings.TrimSpace(sessionID)
	wait := waitSec
	if wait < 0 {
		wait = 0
	}
	if wait > MaxRouteWaitSec {
		wait = MaxRouteWaitSec
	}
	query := url.Values{}
	if session != "" {
		query.Set("session", session)
	}
	if afterSeq > 0 {
		query.Set("after", strconv.FormatInt(afterSeq, 10))
	}
	if wait > 0 {
		query.Set("wait", strconv.Itoa(wait))
	}
	headers := map[string]string{}
	if session != "" {
		headers["X-Magpie-Session"] = session
	}
	timeout := defaultRequestTimeout + time.Duration(wait)*time.Second
	body, err := c.do(ctx, "/v1/magpie/route", query, headers, timeout)
	if err != nil {
		return nil, err
	}
	var payload struct {
		RouteDecision
		Seq   int64 `json:"seq"`
		Route *struct {
			Asked  string `json:"asked"`
			Group  string `json:"group"`
			Model  string `json:"model"`
			Served string `json:"served"`
			Error  string `json:"error"`
			Tries  []struct {
				Model  string `json:"model"`
				Status int    `json:"status"`
				Fail   string `json:"fail"`
				Done   bool   `json:"done"`
			} `json:"tries"`
		} `json:"route"`
	}
	if err := decodeJSON(body, "route", &payload); err != nil {
		return nil, err
	}
	decision := payload.RouteDecision
	if payload.Route != nil {
		if decision.Sequence == 0 {
			decision.Sequence = payload.Seq
		}
		if decision.Group == "" {
			decision.Group = payload.Route.Group
		}
		if decision.Model == "" {
			decision.Model = payload.Route.Asked
			if decision.Model == "" {
				decision.Model = payload.Route.Model
			}
		}
		if decision.Upstream == "" {
			decision.Upstream = payload.Route.Served
			if decision.Upstream == "" {
				decision.Upstream = payload.Route.Model
			}
		}
		if decision.Provider == "" && strings.Contains(decision.Upstream, "/") {
			decision.Provider, _, _ = strings.Cut(decision.Upstream, "/")
		}
		if len(payload.Route.Tries) > 1 {
			decision.Fallback = true
			for _, try := range payload.Route.Tries[:len(payload.Route.Tries)-1] {
				if reason := strings.TrimSpace(try.Fail); reason != "" {
					decision.Reasons = append(decision.Reasons, reason)
				}
			}
		} else if len(decision.Reasons) == 0 && strings.TrimSpace(payload.Route.Error) != "" {
			decision.Reasons = []string{strings.TrimSpace(payload.Route.Error)}
		}
	}
	return &decision, nil
}

// Limit reads GET /v1/magpie/limit.
func (c *Client) Limit(ctx context.Context) (*LimitInfo, error) {
	body, err := c.do(ctx, "/v1/magpie/limit", nil, nil, defaultRequestTimeout)
	if err != nil {
		return nil, err
	}
	var limit LimitInfo
	if err := decodeJSON(body, "limit", &limit); err != nil {
		return nil, err
	}
	return &limit, nil
}

// do performs one GET request and returns the capped response body. Every
// endpoint is a read, so the method is fixed.
func (c *Client) do(ctx context.Context, path string, query url.Values, headers map[string]string, timeout time.Duration) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpointURL(path, query), nil)
	if err != nil {
		return nil, fmt.Errorf("magpie: building the %s request failed", path)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", c.userAgent)
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	for name, value := range headers {
		if strings.TrimSpace(name) != "" && strings.TrimSpace(value) != "" {
			request.Header.Set(name, value)
		}
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("magpie: %s request failed: %s", path, c.sanitize(networkErrorMessage(err)))
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, c.statusError(response, path)
	}
	if response.ContentLength > c.maxBytes {
		return nil, fmt.Errorf("%w: limit is %d bytes", ErrResponseTooLarge, c.maxBytes)
	}
	body, err := readLimited(response.Body, c.maxBytes)
	if err != nil {
		return nil, err
	}
	return body, nil
}

// endpointURL joins the normalized base URL with one endpoint path.
func (c *Client) endpointURL(path string, query url.Values) string {
	joined := *c.endpoint
	joined.Path = c.endpoint.Path + path
	joined.RawPath = ""
	if len(query) > 0 {
		joined.RawQuery = query.Encode()
	}
	return joined.String()
}

// statusError builds the sanitized error of a non 2xx response. The raw body is
// never echoed: only a bounded error.code and error.message survive, with the
// token replaced.
func (c *Client) statusError(response *http.Response, path string) error {
	statusErr := &StatusError{StatusCode: response.StatusCode, Endpoint: path}
	if response.ContentLength <= c.maxBytes {
		body, err := readLimited(response.Body, c.maxBytes)
		if err == nil {
			code, message := parseErrorBody(body)
			statusErr.Code = c.sanitize(code)
			statusErr.Message = truncateText(c.sanitize(message), maxErrorMessageBytes)
		}
	}
	return statusErr
}

// parseErrorBody reads the {"error": {"code": ..., "message": ...}} envelope
// and falls back to {"error": "message"}.
func parseErrorBody(body []byte) (string, string) {
	if len(bytes.TrimSpace(body)) == 0 {
		return "", ""
	}
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || len(envelope.Error) == 0 {
		return "", ""
	}
	var structured struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(envelope.Error, &structured); err == nil {
		return strings.TrimSpace(structured.Code), strings.TrimSpace(structured.Message)
	}
	var plain string
	if err := json.Unmarshal(envelope.Error, &plain); err == nil {
		return "", strings.TrimSpace(plain)
	}
	return "", ""
}

// readLimited reads at most limit bytes and reports ErrResponseTooLarge when the
// body is longer.
func readLimited(body io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 || limit > maxResponseBytesCap {
		limit = DefaultMaxResponseBytes
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("magpie: reading the response body failed: %s", truncateText(err.Error(), maxErrorMessageBytes))
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: limit is %d bytes", ErrResponseTooLarge, limit)
	}
	return data, nil
}

// decodeJSON decodes a gateway body without echoing its contents on failure.
func decodeJSON(body []byte, what string, target any) error {
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("%w: the %s response is not valid JSON", ErrMalformedResponse, what)
	}
	return nil
}

// networkErrorMessage reduces a transport error to its cause, so the request
// URL (which may carry a session id) and the Authorization header stay out of
// the message.
func networkErrorMessage(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err.Error()
	}
	return err.Error()
}

// sanitize removes the gateway token and every Bearer credential from text.
func (c *Client) sanitize(text string) string {
	if text == "" {
		return text
	}
	if c.token != "" {
		text = strings.ReplaceAll(text, c.token, redactedToken)
	}
	return redactBearerTokens(text)
}

// redactBearerTokens replaces the value after every Bearer prefix.
func redactBearerTokens(text string) string {
	lowered := strings.ToLower(text)
	const marker = "bearer "
	if !strings.Contains(lowered, marker) {
		return text
	}
	var builder strings.Builder
	cursor := 0
	for {
		index := strings.Index(lowered[cursor:], marker)
		if index < 0 {
			break
		}
		start := cursor + index + len(marker)
		end := start
		for end < len(text) && !isTokenBreak(text[end]) {
			end++
		}
		builder.WriteString(text[cursor:start])
		builder.WriteString(redactedToken)
		cursor = end
	}
	builder.WriteString(text[cursor:])
	return builder.String()
}

// isTokenBreak reports whether b ends a Bearer credential value.
func isTokenBreak(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '"', '\'', ',', '}', ']', ')':
		return true
	default:
		return false
	}
}

// truncateText caps text at limit bytes without splitting a UTF-8 rune.
func truncateText(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	cut := 0
	for index := range text {
		if index > limit {
			break
		}
		cut = index
	}
	return text[:cut]
}
