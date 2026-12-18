package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// JSON-RPC methods the Studio shell calls on the local honeycombd.
const (
	MethodHealth     = "system.health"
	MethodBadgeState = "notifications.badge_state"
	MethodMarkRead   = "notifications.mark_read"
	MethodWorkList   = "work.list"
)

// DaemonRPCVersion is the JSON-RPC protocol version spoken to honeycombd.
const DaemonRPCVersion = "2.0"

// DefaultRequestTimeout bounds one daemon round trip.
const DefaultRequestTimeout = 5 * time.Second

// ErrDaemonUnavailable reports that the local honeycombd could not be reached.
var ErrDaemonUnavailable = errors.New("app: local honeycombd is unavailable")

// ErrInvalidEndpoint reports an endpoint that is neither a unix socket nor a
// loopback address. The shell never talks to a public port.
var ErrInvalidEndpoint = errors.New("app: daemon endpoint must be a unix socket or a loopback address")

// DaemonClient is the request surface the shell uses to talk to honeycombd.
type DaemonClient interface {
	// Call sends one JSON-RPC request and returns the raw result payload.
	Call(ctx context.Context, method string, params any) (json.RawMessage, error)
	// Endpoint describes where the client is connected.
	Endpoint() string
	// Close releases the underlying transport.
	Close() error
}

// Endpoint describes where the local honeycombd listens.
type Endpoint struct {
	// SocketPath is the unix domain socket path. When set it wins over TCP.
	SocketPath string `json:"socketPath,omitempty"`
	// Host is the loopback host used when no socket is configured.
	Host string `json:"host,omitempty"`
	// Port is the loopback port used when no socket is configured.
	Port int `json:"port,omitempty"`
}

// DefaultEndpoint returns the socket path the Studio shell connects to unless
// the caller overrides it. It lives in the temporary directory and never in the
// user's home directory.
func DefaultEndpoint() Endpoint {
	if path := strings.TrimSpace(os.Getenv("HONEYCOMB_SOCKET")); path != "" {
		return Endpoint{SocketPath: path}
	}
	return Endpoint{SocketPath: filepath.Join(os.TempDir(), "honeycombd.sock")}
}

// Validate rejects endpoints that could leave the machine.
func (e Endpoint) Validate() error {
	if path := strings.TrimSpace(e.SocketPath); path != "" {
		if strings.ContainsAny(path, "\x00\r\n") {
			return fmt.Errorf("%w: socket path contains control characters", ErrInvalidEndpoint)
		}
		return nil
	}
	host := strings.TrimSpace(e.Host)
	if host == "" {
		return fmt.Errorf("%w: an endpoint needs a socket path or a loopback host", ErrInvalidEndpoint)
	}
	if !isLoopbackHost(host) {
		return fmt.Errorf("%w: %q is not loopback", ErrInvalidEndpoint, host)
	}
	if e.Port <= 0 || e.Port > 65535 {
		return fmt.Errorf("%w: port %d is out of range", ErrInvalidEndpoint, e.Port)
	}
	return nil
}

// isLoopbackHost reports whether host is a loopback literal.
func isLoopbackHost(host string) bool {
	trimmed := strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

// Network returns the transport name and dial address of the endpoint.
func (e Endpoint) Network() (string, string, error) {
	if err := e.Validate(); err != nil {
		return "", "", err
	}
	if path := strings.TrimSpace(e.SocketPath); path != "" {
		return "unix", path, nil
	}
	host := strings.Trim(strings.TrimSpace(e.Host), "[]")
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	return "tcp", net.JoinHostPort(host, fmt.Sprintf("%d", e.Port)), nil
}

// String renders the endpoint for status output and logs.
func (e Endpoint) String() string {
	if path := strings.TrimSpace(e.SocketPath); path != "" {
		return "unix://" + path
	}
	host := strings.TrimSpace(e.Host)
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%d", host, e.Port)
}

// rpcRequest is one JSON-RPC 2.0 request envelope.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// rpcResponse is one JSON-RPC 2.0 response envelope.
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is the JSON-RPC error object.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Error implements error.
func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("daemon error %d: %s", e.Code, e.Message)
}

// HTTPClient speaks JSON-RPC to honeycombd over a unix socket or a loopback
// TCP address.
type HTTPClient struct {
	endpoint Endpoint
	url      string
	client   *http.Client
	timeout  time.Duration
	nextID   atomic.Uint64
}

// NewHTTPClient builds a client for endpoint. Only a unix domain socket or a
// loopback address is accepted.
func NewHTTPClient(endpoint Endpoint, timeout time.Duration) (*HTTPClient, error) {
	network, address, err := endpoint.Network()
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	transport := &http.Transport{
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	}
	url := "http://honeycombd/rpc"
	if network == "unix" {
		socket := address
		dialer := &net.Dialer{Timeout: timeout}
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		}
	} else {
		url = "http://" + address + "/rpc"
	}
	return &HTTPClient{
		endpoint: endpoint,
		url:      url,
		client:   &http.Client{Transport: transport, Timeout: timeout},
		timeout:  timeout,
	}, nil
}

// Endpoint renders the endpoint the client is bound to.
func (c *HTTPClient) Endpoint() string { return c.endpoint.String() }

// Close releases idle connections.
func (c *HTTPClient) Close() error {
	if c == nil || c.client == nil {
		return nil
	}
	c.client.CloseIdleConnections()
	return nil
}

// Call sends one JSON-RPC request and returns the raw result payload.
func (c *HTTPClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if strings.TrimSpace(method) == "" {
		return nil, fmt.Errorf("app: daemon method is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var encodedParams json.RawMessage
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return nil, fmt.Errorf("app: encode %s params: %w", method, err)
		}
		encodedParams = raw
	}
	request := rpcRequest{
		JSONRPC: DaemonRPCVersion,
		ID:      c.nextID.Add(1),
		Method:  method,
		Params:  encodedParams,
	}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("app: encode %s request: %w", method, err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("app: build %s request: %w", method, err)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Accept", "application/json")
	response, err := c.client.Do(httpRequest)
	if err != nil {
		if isTransportFailure(err) {
			return nil, fmt.Errorf("%w: %v", ErrDaemonUnavailable, err)
		}
		return nil, fmt.Errorf("app: daemon %s request failed: %w", method, err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("app: read %s response: %w", method, err)
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("app: daemon %s returned HTTP %d", method, response.StatusCode)
	}
	var decoded rpcResponse
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return nil, fmt.Errorf("app: decode %s response: %w", method, err)
	}
	if decoded.Error != nil {
		return nil, decoded.Error
	}
	if decoded.ID != request.ID {
		return nil, fmt.Errorf("app: daemon %s answered request %d instead of %d", method, decoded.ID, request.ID)
	}
	return decoded.Result, nil
}

// isTransportFailure reports whether err means the daemon is not reachable.
func isTransportFailure(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var netError net.Error
	if errors.As(err, &netError) {
		return true
	}
	return errors.Is(err, os.ErrNotExist)
}

// Launcher ensures a local honeycombd is running before a request is sent.
type Launcher interface {
	EnsureRunning(ctx context.Context) error
}

// ProcessLauncher starts the honeycombd binary when its socket is not yet
// accepting connections. Tests inject a fake implementation instead.
type ProcessLauncher struct {
	// Binary is the honeycombd executable.
	Binary string
	// Args are the extra arguments passed to honeycombd.
	Args []string
	// SocketPath is the unix socket the daemon is expected to create.
	SocketPath string
	// Timeout bounds how long EnsureRunning waits for the socket.
	Timeout time.Duration
	// PollInterval is the delay between socket readiness probes.
	PollInterval time.Duration
	// Env overrides the environment of the daemon process.
	Env []string
}

// EnsureRunning starts the daemon when its socket is not ready yet and waits
// for the socket to accept connections.
func (l *ProcessLauncher) EnsureRunning(ctx context.Context) error {
	if l == nil || strings.TrimSpace(l.Binary) == "" {
		return fmt.Errorf("%w: no honeycombd binary configured", ErrDaemonUnavailable)
	}
	socket := strings.TrimSpace(l.SocketPath)
	if socket != "" && socketReady(socket) {
		return nil
	}
	command := exec.CommandContext(ctx, l.Binary, l.Args...)
	command.Env = l.Env
	if err := command.Start(); err != nil {
		return fmt.Errorf("%w: start honeycombd: %v", ErrDaemonUnavailable, err)
	}
	go func() {
		_ = command.Wait()
	}()
	if socket == "" {
		return nil
	}
	timeout := l.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	interval := l.PollInterval
	if interval <= 0 {
		interval = 20 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for {
		if socketReady(socket) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: honeycombd socket %s did not become ready in %s", ErrDaemonUnavailable, socket, timeout)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %v", ErrDaemonUnavailable, ctx.Err())
		case <-time.After(interval):
		}
	}
}

// socketReady reports whether the unix socket accepts a connection.
func socketReady(socket string) bool {
	conn, err := net.DialTimeout("unix", socket, 200*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Connector couples a launcher with an HTTP client: it makes sure honeycombd
// is running, forwards the request, and retries once after a relaunch when the
// connection was refused.
type Connector struct {
	endpoint  Endpoint
	launcher  Launcher
	timeout   time.Duration
	mu        sync.Mutex
	client    DaemonClient
	newClient func(endpoint Endpoint, timeout time.Duration) (DaemonClient, error)
}

// NewConnector builds a connector for endpoint with an optional launcher.
func NewConnector(endpoint Endpoint, launcher Launcher) (*Connector, error) {
	if err := endpoint.Validate(); err != nil {
		return nil, err
	}
	return &Connector{
		endpoint: endpoint,
		launcher: launcher,
		timeout:  DefaultRequestTimeout,
		newClient: func(endpoint Endpoint, timeout time.Duration) (DaemonClient, error) {
			return NewHTTPClient(endpoint, timeout)
		},
	}, nil
}

// Endpoint renders the endpoint the connector talks to.
func (c *Connector) Endpoint() string { return c.endpoint.String() }

// Close releases the cached client.
func (c *Connector) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil {
		return nil
	}
	err := c.client.Close()
	c.client = nil
	return err
}

// Call ensures the daemon is up and forwards one JSON-RPC request.
func (c *Connector) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.launcher != nil {
		if err := c.launcher.EnsureRunning(ctx); err != nil {
			return nil, err
		}
	}
	client, err := c.dial()
	if err != nil {
		return nil, err
	}
	result, err := client.Call(ctx, method, params)
	if err == nil {
		return result, nil
	}
	if !errors.Is(err, ErrDaemonUnavailable) || c.launcher == nil {
		return nil, err
	}
	if launchErr := c.launcher.EnsureRunning(ctx); launchErr != nil {
		return nil, launchErr
	}
	client, dialErr := c.dial()
	if dialErr != nil {
		return nil, dialErr
	}
	return client.Call(ctx, method, params)
}

// dial lazily builds the underlying client.
func (c *Connector) dial() (DaemonClient, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil {
		return c.client, nil
	}
	factory := c.newClient
	if factory == nil {
		factory = func(endpoint Endpoint, timeout time.Duration) (DaemonClient, error) {
			return NewHTTPClient(endpoint, timeout)
		}
	}
	client, err := factory(c.endpoint, c.timeout)
	if err != nil {
		return nil, err
	}
	c.client = client
	return client, nil
}

// FetchBadgeState reads the notification badge snapshot from honeycombd.
func FetchBadgeState(ctx context.Context, client DaemonClient) (protocol.NotificationBadgeState, error) {
	var state protocol.NotificationBadgeState
	raw, err := client.Call(ctx, MethodBadgeState, nil)
	if err != nil {
		return state, err
	}
	if len(raw) == 0 {
		return state, fmt.Errorf("app: honeycombd returned an empty badge state")
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return state, fmt.Errorf("app: decode badge state: %w", err)
	}
	if err := state.Validate(); err != nil {
		return protocol.NotificationBadgeState{}, fmt.Errorf("app: honeycombd badge state is invalid: %w", err)
	}
	return state, nil
}

// markReadParams is the payload of notifications.mark_read.
type markReadParams struct {
	IDs       []string `json:"ids,omitempty"`
	Count     int64    `json:"count"`
	ProjectID string   `json:"projectId,omitempty"`
	ChannelID string   `json:"channelId,omitempty"`
	Domain    string   `json:"domain,omitempty"`
}

// MarkNotificationsRead reports a read acknowledgement back to honeycombd.
func MarkNotificationsRead(ctx context.Context, client DaemonClient, ack AckResult) error {
	params := markReadParams{
		IDs:       ack.IDs,
		Count:     ack.Count,
		ProjectID: ack.ProjectID,
		ChannelID: ack.ChannelID,
		Domain:    ack.Domain,
	}
	if _, err := client.Call(ctx, MethodMarkRead, params); err != nil {
		return err
	}
	return nil
}
