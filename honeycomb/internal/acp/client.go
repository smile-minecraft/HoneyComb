package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Sentinel errors returned by the host client. Callers compare with errors.Is.
var (
	// ErrProtocol reports a malformed or unexpected ACP exchange.
	ErrProtocol = errors.New("acp: protocol error")
	// ErrTransport reports a broken stream or a failed provider process.
	ErrTransport = errors.New("acp: transport error")
	// ErrClientClosed reports a call made after Close or after the stream died.
	ErrClientClosed = errors.New("acp: client closed")
	// ErrUnsupported reports a capability the provider does not declare.
	ErrUnsupported = errors.New("acp: unsupported capability")
	// ErrMCPIsolation reports a failure to materialise the isolated MCP configuration.
	ErrMCPIsolation = errors.New("acp: mcp isolation error")
	// ErrPromptInFlight reports a second concurrent prompt on one session. An
	// ACP session runs one turn at a time.
	ErrPromptInFlight = errors.New("acp: prompt already in flight for session")
)

// JSON-RPC 2.0 and ACP protocol constants.
const (
	jsonRPCVersion         = "2.0"
	acpProtocolVersion     = 1
	rpcCodeParseError      = -32700
	rpcCodeMethodNotFound  = -32601
	rpcCodeInternalError   = -32603
	defaultEventBuffer     = 64
	defaultCloseTimeout    = 5 * time.Second
	defaultStderrTailBytes = 4096
	processWaitDelay       = 3 * time.Second
	clientInfoName         = "honeycomb"
	// endWait bounds the wait for a provider that closed its input to end.
	endWait = 2 * time.Second
	// stderrSnippetBytes bounds the provider stderr tail quoted in errors.
	stderrSnippetBytes = 512
	// turnIDPrefix and permissionIDPrefix keep generated ids readable.
	turnIDPrefix       = "turn-"
	permissionIDPrefix = "permission-"
	// previewACPProtocolVersion is the ACP v2 preview this host offers first;
	// when a provider does not take it the host falls back to v1.
	previewACPProtocolVersion = 2
)

// HostACPProtocols lists the ACP protocol versions this host speaks, newest
// preview first. A provider that rejects v2 falls back to v1.
var HostACPProtocols = []int{previewACPProtocolVersion, acpProtocolVersion}

// MCPConfigEnvVar names the environment variable that points at the temporary
// isolated MCP configuration written for providers without dynamic MCP support.
const MCPConfigEnvVar = "HONEYCOMB_ACP_MCP_CONFIG"

// RPCError is a JSON-RPC 2.0 error object returned by an agent.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements the error interface.
func (e *RPCError) Error() string {
	return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message)
}

// rpcMessage is a JSON-RPC 2.0 request, notification, or response envelope.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`

	// written is Params as the agent wrote it, when a secret was taken out of it.
	// Only the reading of streamed words may look at it.
	written json.RawMessage
}

// transport is the full-duplex byte channel the JSON-RPC client runs over.
type transport interface {
	io.ReadWriteCloser
	// wait releases the transport resources after the read loop stopped. It
	// returns nil for in-memory streams.
	wait() error
}

// streamTransport adapts an arbitrary io.ReadWriteCloser.
type streamTransport struct {
	stream io.ReadWriteCloser
}

func (t *streamTransport) Read(p []byte) (int, error)  { return t.stream.Read(p) }
func (t *streamTransport) Write(p []byte) (int, error) { return t.stream.Write(p) }

func (t *streamTransport) Close() error {
	err := t.stream.Close()
	if err == nil || errors.Is(err, os.ErrClosed) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (t *streamTransport) wait() error { return nil }

// processTransport adapts a provider subprocess started in stdio mode.
type processTransport struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	cmd    *exec.Cmd

	killOnce sync.Once
	killErr  error
	waitOnce sync.Once
	waitErr  error
}

func (t *processTransport) Read(p []byte) (int, error)  { return t.stdout.Read(p) }
func (t *processTransport) Write(p []byte) (int, error) { return t.stdin.Write(p) }

func (t *processTransport) Close() error {
	var errs []error
	if t.stdin != nil {
		if err := t.stdin.Close(); err != nil && !errors.Is(err, os.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
			errs = append(errs, fmt.Errorf("closing provider stdin: %w", err))
		}
	}
	if t.cmd != nil && t.cmd.Process != nil {
		if err := t.kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			errs = append(errs, fmt.Errorf("killing provider process: %w", err))
		}
	}
	return errors.Join(errs...)
}

// kill ends the provider and what it started. It does so once, and not after
// the provider was reaped: its id may belong to another process by then.
func (t *processTransport) kill() error {
	t.killOnce.Do(func() { t.killErr = killGroup(t.cmd.Process) })
	return t.killErr
}

// wait reaps the provider process and is idempotent, because both the read loop
// and shutdown may need its exit status. A provider that ends by itself may
// leave children behind, which are of no use without it.
func (t *processTransport) wait() error {
	if t.cmd == nil {
		return nil
	}
	t.waitOnce.Do(func() {
		if err := t.cmd.Wait(); !errors.Is(err, exec.ErrWaitDelay) {
			t.waitErr = err
		}
		t.killOnce.Do(func() { killOrphans(t.cmd.Process) })
	})
	return t.waitErr
}

// tailBuffer keeps the last limit bytes written to it so provider stderr can be
// reported without unbounded growth.
type tailBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func newTailBuffer(limit int) *tailBuffer {
	if limit <= 0 {
		limit = defaultStderrTailBytes
	}
	return &tailBuffer{limit: limit}
}

// Write implements io.Writer and never fails, so a provider cannot be blocked
// by stderr backpressure.
func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.limit {
		trimmed := make([]byte, b.limit)
		copy(trimmed, b.buf[len(b.buf)-b.limit:])
		b.buf = trimmed
	}
	return len(p), nil
}

// String returns the retained tail of the stream.
func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// Permission choice kinds an agent offers in a permission request.
const (
	// PermissionKindAllowOnce approves a single invocation.
	PermissionKindAllowOnce = "allow_once"
	// PermissionKindAllowAlways approves every future invocation.
	PermissionKindAllowAlways = "allow_always"
	// PermissionKindRejectOnce rejects a single invocation.
	PermissionKindRejectOnce = "reject_once"
	// PermissionKindRejectAlways rejects every future invocation.
	PermissionKindRejectAlways = "reject_always"
)

// PermissionChoice is one option an agent offers in a permission request. Kind
// is one of the PermissionKind values, or empty when the agent omits it.
type PermissionChoice struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	Kind string `json:"kind,omitempty"`
}

// PermissionRequest is an agent request for a gated permission decision. ID is
// unique within the client so a request can be answered or cancelled exactly
// once.
type PermissionRequest struct {
	ID         string             `json:"id,omitempty"`
	SessionID  string             `json:"sessionId,omitempty"`
	ToolCallID string             `json:"toolCallId,omitempty"`
	ToolName   string             `json:"toolName,omitempty"`
	Title      string             `json:"title,omitempty"`
	Choices    []PermissionChoice `json:"choices,omitempty"`
	Payload    json.RawMessage    `json:"payload,omitempty"`
}

// PermissionDecision is the host answer to a PermissionRequest. The zero value
// denies the request, so an unconfigured host stays fail-closed.
type PermissionDecision struct {
	// Approve selects the first allow_once choice when OptionID is empty. It
	// never selects an allow_always or a reject choice on its own.
	Approve bool `json:"approve"`
	// OptionID is the exact choice id the agent offered. A rejected request
	// that names a reject choice is still answered with that choice.
	OptionID string `json:"optionId,omitempty"`
}

// clientConfig holds the resolved client options.
type clientConfig struct {
	onEvent           func(protocol.AgentStreamEvent)
	eventBuffer       int
	now               func() time.Time
	tempRoot          string
	closeTimeout      time.Duration
	permissionHandler func(context.Context, PermissionRequest) PermissionDecision
	processEnv        func(AgentProfile) ProcessEnv
	// secrets are taken out of everything the agent writes.
	secrets []secret
	// inProcess holds the stream starters of the providers that run in the
	// host process, by provider id.
	inProcess map[string]InProcessStarter
	// mcpFallbacks are the stdio servers that stand in for an HTTP server an
	// agent can not reach, by server name.
	mcpFallbacks map[string]protocol.MCPServerSpec
	// protocolSpec is the ACP protocol range the provider declares.
	protocolSpec protocol.ACPProtocolSpec
	// envOverrides and envGate are the environment a provider may set.
	envOverrides protocol.EnvOverrides
	envGate      EnvGate
	// resolvedEnv is the gated environment applied to the provider process.
	resolvedEnv map[string]string
}

// ProcessEnv describes the environment adjustments a host applies to one
// provider process. Set entries override inherited and profile values; Unset
// names are removed from the inherited environment before profile and Set
// values are applied.
type ProcessEnv struct {
	Set   map[string]string
	Unset []string
}

// Option configures a Client.
type Option func(*clientConfig)

// WithEventHandler registers a callback invoked from a dedicated delivery
// goroutine for every normalized stream event. When set, the Events channel is
// drained by the client and must not be consumed by the caller.
func WithEventHandler(fn func(protocol.AgentStreamEvent)) Option {
	return func(cfg *clientConfig) { cfg.onEvent = fn }
}

// WithEventBuffer sets the capacity of the Events channel. Non-positive values
// keep the default.
func WithEventBuffer(size int) Option {
	return func(cfg *clientConfig) { cfg.eventBuffer = size }
}

// WithClock injects the clock used for event timestamps and turn durations.
func WithClock(now func() time.Time) Option {
	return func(cfg *clientConfig) { cfg.now = now }
}

// WithTempRoot sets the directory that holds temporary isolated MCP
// configurations. It defaults to os.TempDir() and must never be the user home.
// A host that keeps its state in one place passes its own root, so a provider
// CLI never leaves an isolated configuration on the system disk.
func WithTempRoot(dir string) Option {
	return func(cfg *clientConfig) { cfg.tempRoot = dir }
}

// WithCloseTimeout bounds how long Close waits for the read loop to stop.
func WithCloseTimeout(timeout time.Duration) Option {
	return func(cfg *clientConfig) { cfg.closeTimeout = timeout }
}

// WithProcessEnv registers a callback that adjusts the environment of the
// provider process. The callback receives the provider profile and runs once
// when the process starts; it is never called for an in-memory transport.
func WithProcessEnv(fn func(AgentProfile) ProcessEnv) Option {
	return func(cfg *clientConfig) { cfg.processEnv = fn }
}

// WithProtocolSpec declares the ACP protocol range of the provider, so the
// host negotiates the newest version both sides speak (v2 preview, then v1).
func WithProtocolSpec(spec protocol.ACPProtocolSpec) Option {
	return func(cfg *clientConfig) { cfg.protocolSpec = spec }
}

// WithEnvOverrides registers the environment a provider declaration may set and
// the gate that decides whether it reaches the process: L2 values need
// AllowSensitive and L3 values are resolved from the secret store, while
// dangerous variables (DYLD_*, LD_PRELOAD and friends) are always blocked.
func WithEnvOverrides(overrides protocol.EnvOverrides, gate EnvGate) Option {
	return func(cfg *clientConfig) {
		cfg.envOverrides = overrides.Clone()
		cfg.envGate = gate
	}
}

// WithPermissionHandler registers the host policy for agent permission
// requests. The handler runs on its own goroutine, so the read loop keeps
// delivering session updates and responses while a decision is pending. Its
// context is cancelled when the session is cancelled, the prompt is cancelled,
// the connection dies, or the client closes, and the request is then answered
// with a cancelled outcome. Without a handler every request is denied.
func WithPermissionHandler(fn func(context.Context, PermissionRequest) PermissionDecision) Option {
	return func(cfg *clientConfig) { cfg.permissionHandler = fn }
}

// Client is HoneyComb's unified ACP host client. It speaks JSON-RPC 2.0 over a
// provider process started on stdio or over any injected stream, normalizes
// provider events into protocol stream events, and folds them into collapsible
// turn work groups.
type Client struct {
	caps    ProviderCapabilities
	profile AgentProfile
	cfg     clientConfig

	transport transport
	encoder   *json.Encoder
	writeMu   sync.Mutex
	nextID    atomic.Int64

	stderr *tailBuffer
	// streamMu keeps the events in the order they came in: a held end of a
	// stream goes on from the read loop or from the turn that ends.
	streamMu sync.Mutex
	held     *heldText
	spoken   map[stream]spoken

	pendingMu     sync.Mutex
	pending       map[string]chan *rpcMessage
	pendingClosed bool

	done      chan struct{}
	closeOnce sync.Once
	closeErr  error

	readErrMu sync.Mutex
	readErr   error

	stateMu     sync.Mutex
	initialized bool
	handshake   InitializeResult

	normalizer *Normalizer
	aggregator *TurnAggregator
	events     chan protocol.AgentStreamEvent
	dropped    atomic.Int64

	mcpMu         sync.Mutex
	mcpDir        string
	mcpConfigPath string
	mcpDelivery   MCPDeliveryMode
	mcpMounted    []string

	turnSeq  atomic.Int64
	turnMu   sync.Mutex
	turns    map[string]*turnState
	closing  chan struct{}
	deliver  chan struct{}
	handlers sync.WaitGroup

	// preludes is the startup chatter a session announced, still waiting to be
	// seen and dropped.
	preludeMu sync.Mutex
	preludes  map[string]string

	// options are the settings each conversation offers, by session id.
	optionsMu sync.Mutex
	options   map[string][]ConfigOption

	permSeq     atomic.Int64
	permMu      sync.Mutex
	perms       map[string]*pendingPermission
	permStopped bool
	permCtx     context.Context
	permCancel  context.CancelFunc

	// terminals are the terminal commands the agent asked the host to run.
	terminals *terminalManager
	// negotiatedProtocol is the ACP protocol version agreed in initialize.
	negotiatedProtocol int
}

// turnState is the prompt turn currently running on one session.
type turnState struct {
	id         string
	cancelSent atomic.Bool
}

// pendingPermission is one unanswered permission request of an agent.
type pendingPermission struct {
	id        string
	sessionID string
	request   PermissionRequest
	answerTo  json.RawMessage
	cancel    context.CancelFunc
	answered  atomic.Bool
}

// NewClient wraps an existing full-duplex stream with the ACP host client.
func NewClient(stream io.ReadWriteCloser, caps ProviderCapabilities, profile AgentProfile, opts ...Option) (*Client, error) {
	if stream == nil {
		return nil, fmt.Errorf("%w: stream is required", ErrProtocol)
	}
	client, err := newClient(caps, profile, opts...)
	if err != nil {
		return nil, err
	}
	if err := client.prepareIsolation(); err != nil {
		return nil, err
	}
	client.transport = &streamTransport{stream: stream}
	client.encoder = json.NewEncoder(client.transport)
	client.start()
	return client, nil
}

// Start launches caps.Command in stdio mode and returns a client bound to it.
// Cancelling ctx terminates the provider process, which ends the client.
func Start(ctx context.Context, caps ProviderCapabilities, profile AgentProfile, opts ...Option) (*Client, error) {
	client, err := newClient(caps, profile, opts...)
	if err != nil {
		return nil, err
	}
	// The isolation file must exist before the process starts so the child
	// environment can point at it.
	if err := client.prepareIsolation(); err != nil {
		return nil, err
	}
	// A provider with a starter runs in this process: no executable is
	// launched and the stream the starter opened carries the session.
	if starter, ok := client.inProcessStarter(); ok {
		return client.startInProcess(ctx, starter)
	}
	cmd := exec.CommandContext(ctx, caps.Command, providerArgs(caps, profile)...)
	cmd.Dir = profile.WorkingDir
	cmd.Env = client.processEnv()
	ownGroup(cmd)
	// A child that keeps stderr open must not hold up the end of the provider.
	cmd.WaitDelay = processWaitDelay
	stdin, err := cmd.StdinPipe()
	if err != nil {
		client.releaseIsolation()
		return nil, fmt.Errorf("%w: opening provider stdin: %w", ErrTransport, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		client.releaseIsolation()
		return nil, fmt.Errorf("%w: opening provider stdout: %w", ErrTransport, err)
	}
	cmd.Stderr = client.stderr
	transport := &processTransport{stdin: stdin, stdout: stdout, cmd: cmd}
	cmd.Cancel = transport.kill
	if err := cmd.Start(); err != nil {
		client.releaseIsolation()
		return nil, fmt.Errorf("%w: starting provider %q: %w", ErrTransport, caps.ID, err)
	}
	client.transport = transport
	client.encoder = json.NewEncoder(client.transport)
	client.start()
	return client, nil
}

// newClient validates caps and profile and resolves the client options.
func newClient(caps ProviderCapabilities, profile AgentProfile, opts ...Option) (*Client, error) {
	if err := caps.Validate(); err != nil {
		return nil, err
	}
	if err := profile.Validate(); err != nil {
		return nil, err
	}
	if profile.ProviderID != caps.ID {
		return nil, fmt.Errorf("%w: profile providerId %q does not match capabilities id %q", ErrInvalidProfile, profile.ProviderID, caps.ID)
	}
	cfg := clientConfig{
		eventBuffer:  defaultEventBuffer,
		now:          time.Now,
		closeTimeout: defaultCloseTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.eventBuffer <= 0 {
		cfg.eventBuffer = defaultEventBuffer
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.tempRoot == "" {
		cfg.tempRoot = os.TempDir()
	}
	if cfg.closeTimeout <= 0 {
		cfg.closeTimeout = defaultCloseTimeout
	}
	if err := cfg.protocolSpec.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProtocol, err)
	}
	if len(cfg.envOverrides) > 0 {
		resolved, err := GateEnvOverrides(cfg.envOverrides, cfg.envGate)
		if err != nil {
			return nil, err
		}
		cfg.resolvedEnv = resolved
	}
	capsCopy := caps.clone()
	profileCopy := profile.clone()
	initialDelivery := MCPDeliveryNone
	if len(profileCopy.MCPServers) > 0 {
		initialDelivery = MCPDeliveryPending
	}
	permCtx, permCancel := context.WithCancel(context.Background())
	return &Client{
		caps:        capsCopy,
		profile:     profileCopy,
		cfg:         cfg,
		stderr:      newTailBuffer(defaultStderrTailBytes),
		pending:     make(map[string]chan *rpcMessage),
		done:        make(chan struct{}),
		normalizer:  NewNormalizer(capsCopy, cfg.now),
		aggregator:  NewTurnAggregator(cfg.now),
		events:      make(chan protocol.AgentStreamEvent, cfg.eventBuffer),
		mcpDelivery: initialDelivery,
		turns:       make(map[string]*turnState),
		closing:     make(chan struct{}),
		deliver:     make(chan struct{}),
		perms:       make(map[string]*pendingPermission),
		permCtx:     permCtx,
		permCancel:  permCancel,
		terminals:   newTerminalManager(),
	}, nil
}

// start launches the read loop and, when a handler is configured, the delivery
// goroutine that feeds it.
func (c *Client) start() {
	if c.cfg.onEvent == nil {
		close(c.deliver)
	} else {
		go c.deliverEvents()
	}
	go c.readLoop()
}

// deliverEvents forwards buffered events to the configured handler until the
// channel closes, so a slow handler applies backpressure to the read loop
// instead of losing events.
func (c *Client) deliverEvents() {
	defer close(c.deliver)
	for event := range c.events {
		c.cfg.onEvent(event)
	}
}

// Capabilities returns a copy of the provider capability declaration.
func (c *Client) Capabilities() ProviderCapabilities {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.caps.clone()
}

// Profile returns a copy of the agent profile the client was built with.
func (c *Client) Profile() AgentProfile { return c.profile.clone() }

// Normalizer returns the normalizer this client feeds.
func (c *Client) Normalizer() *Normalizer { return c.normalizer }

// Aggregator returns the turn aggregator this client feeds.
func (c *Client) Aggregator() *TurnAggregator { return c.aggregator }

// Events returns the channel of normalized stream events. Consume it directly
// when no event handler option is configured. The channel closes when the read
// loop stops, and events are dropped (and counted) while the buffer is full.
func (c *Client) Events() <-chan protocol.AgentStreamEvent { return c.events }

// DroppedEvents returns how many events were dropped because the Events buffer
// was full.
func (c *Client) DroppedEvents() int64 { return c.dropped.Load() }

// Done reports when the read loop has stopped.
func (c *Client) Done() <-chan struct{} { return c.done }

// Stderr returns the retained tail of the provider standard error stream.
func (c *Client) Stderr() string { return c.withoutSecrets(c.stderr.String()) }

// Handshake returns the initialize result when the handshake already ran.
func (c *Client) Handshake() (InitializeResult, bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.handshake, c.initialized
}

// InitializeResult is the agent answer to the initialize request.
type InitializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         AgentInfo         `json:"agentInfo"`
	AuthMethods       []json.RawMessage `json:"authMethods,omitempty"`
}

// AgentCapabilities mirrors the ACP agentCapabilities object.
type AgentCapabilities struct {
	LoadSession bool `json:"loadSession"`
	// LoadSessionReported records that the agent explicitly sent the field, so
	// an answer that omits it does not erase a declared capability.
	LoadSessionReported bool               `json:"-"`
	PromptCapabilities  PromptCapabilities `json:"promptCapabilities"`
	MCPCapabilities     MCPCapabilities    `json:"mcpCapabilities"`
	// SessionCapabilities are the optional session methods the agent answers.
	SessionCapabilities SessionCapabilities `json:"sessionCapabilities"`
}

// UnmarshalJSON records whether the agent explicitly reported loadSession.
func (a *AgentCapabilities) UnmarshalJSON(data []byte) error {
	type alias AgentCapabilities
	aux := struct {
		*alias
		LoadSession *bool `json:"loadSession"`
	}{alias: (*alias)(a)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if aux.LoadSession != nil {
		a.LoadSession = *aux.LoadSession
		a.LoadSessionReported = true
	}
	return nil
}

// SessionCapabilities mirrors the ACP sessionCapabilities object. A method is
// offered when its object is present.
type SessionCapabilities struct {
	Delete *struct{} `json:"delete,omitempty"`
}

// PromptCapabilities mirrors the ACP promptCapabilities object.
type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

// MCPCapabilities mirrors the ACP mcpCapabilities object.
type MCPCapabilities struct {
	HTTP bool `json:"http"`
	SSE  bool `json:"sse"`
}

// AgentInfo identifies the agent behind the connection.
type AgentInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Initialize performs the ACP handshake and rejects protocol versions this host
// does not speak.
func (c *Client) Initialize(ctx context.Context) (InitializeResult, error) {
	var lastErr error
	for _, candidate := range c.protocolCandidates() {
		params := map[string]any{
			"protocolVersion": candidate,
			"clientCapabilities": map[string]any{
				"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
				"terminal": true,
			},
			"clientInfo": map[string]any{"name": clientInfoName, "version": protocol.Version},
		}
		var result InitializeResult
		if err := c.call(ctx, "initialize", params, &result); err != nil {
			lastErr = err
			continue
		}
		if !hostSpeaksProtocol(result.ProtocolVersion) {
			lastErr = fmt.Errorf("%w: agent negotiated protocol version %d, host speaks %v", ErrProtocol, result.ProtocolVersion, HostACPProtocols)
			continue
		}
		c.stateMu.Lock()
		c.handshake = result
		c.initialized = true
		c.negotiatedProtocol = result.ProtocolVersion
		c.stateMu.Unlock()
		// The initialize answer overrides what the declaration claimed.
		c.applyHandshakeCapabilities(result)
		// The handshake tells which MCP transports the agent takes, so an isolated
		// configuration is brought in line with it before any session opens.
		if err := c.refreshIsolation(); err != nil {
			return InitializeResult{}, err
		}
		return result, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%w: no ACP protocol version overlaps", ErrProtocol)
	}
	return InitializeResult{}, lastErr
}

// PromptResult is the agent answer to a session/prompt request.
type PromptResult struct {
	StopReason string `json:"stopReason"`
	// TurnID names the turn the prompt opened. It is host bookkeeping and is
	// not part of the wire payload.
	TurnID string `json:"-"`
}

// sessionParams is the payload of session/new and session/load.
type sessionParams struct {
	SessionID string `json:"sessionId,omitempty"`
	Cwd       string `json:"cwd"`
	// MCPServers is never nil: the protocol requires the array.
	MCPServers   []any  `json:"mcpServers"`
	Model        string `json:"model,omitempty"`
	ThoughtLevel string `json:"thoughtLevel,omitempty"`
}

// sessionResult is the payload returned by session/new and session/load.
type sessionResult struct {
	SessionID     string          `json:"sessionId"`
	ConfigOptions json.RawMessage `json:"configOptions"`
	// Meta carries what the agent announces about the session. pi-acp names the
	// startup chatter it sends as a message chunk here, so the host can tell an
	// announcement from an answer.
	Meta struct {
		PiAcp struct {
			StartupInfo string `json:"startupInfo"`
		} `json:"piAcp"`
	} `json:"_meta"`
}

// prelude returns the startup chatter the agent announced for the session, as
// it announced it.
func (r sessionResult) prelude() string {
	return r.Meta.PiAcp.StartupInfo
}

// NewSession creates an ACP session using the client profile. mcpServers is
// always present because ACP requires the array; when the provider supports
// dynamic MCP the profile servers travel in the protocol parameters, and
// otherwise they live in the isolated temporary configuration file.
func (c *Client) NewSession(ctx context.Context) (string, error) {
	if err := c.requireInitialized(); err != nil {
		return "", err
	}
	if err := c.checkEffectiveMCPTransports(); err != nil {
		return "", err
	}
	params, sentServers, dynamicMCP := c.buildSessionParams("")
	var result sessionResult
	if err := c.call(ctx, "session/new", params, &result); err != nil {
		return "", err
	}
	if strings.TrimSpace(result.SessionID) == "" {
		return "", fmt.Errorf("%w: session/new returned an empty session id", ErrProtocol)
	}
	c.recordSessionMCPDelivery(sentServers, dynamicMCP)
	c.notePrelude(result.SessionID, result.prelude())
	// The conversation works without its options, so a list that can not be
	// read only means that there is nothing to pick from.
	_ = c.rememberOptions(result.SessionID, result.ConfigOptions)
	return result.SessionID, nil
}

// LoadSession resumes an existing session in place with session/load.
func (c *Client) LoadSession(ctx context.Context, sessionID string) (string, error) {
	if err := c.requireInitialized(); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(sessionID)
	if trimmed == "" {
		return "", fmt.Errorf("%w: session id is required for session/load", ErrProtocol)
	}
	if !c.NegotiatedCapabilities().SupportsSessionLoad {
		return "", fmt.Errorf("%w: provider %q does not support session/load", ErrUnsupported, c.caps.ID)
	}
	if err := c.checkEffectiveMCPTransports(); err != nil {
		return "", err
	}
	params, sentServers, dynamicMCP := c.buildSessionParams(trimmed)
	var result sessionResult
	if err := c.call(ctx, "session/load", params, &result); err != nil {
		return "", err
	}
	if strings.TrimSpace(result.SessionID) == "" {
		result.SessionID = trimmed
	}
	c.recordSessionMCPDelivery(sentServers, dynamicMCP)
	// The conversation works without its options, so a list that can not be
	// read only means that there is nothing to pick from.
	_ = c.rememberOptions(result.SessionID, result.ConfigOptions)
	c.notePrelude(result.SessionID, result.prelude())
	return result.SessionID, nil
}

// Prompt sends a text prompt and waits for the agent to finish the turn. A
// prompt that carries more than text goes through PromptContent.
func (c *Client) Prompt(ctx context.Context, sessionID string, text string) (PromptResult, error) {
	if err := c.requireInitialized(); err != nil {
		return PromptResult{}, err
	}
	if strings.TrimSpace(sessionID) == "" {
		return PromptResult{}, fmt.Errorf("%w: session id is required for session/prompt", ErrProtocol)
	}
	if strings.TrimSpace(text) == "" {
		return PromptResult{}, fmt.Errorf("%w: prompt text is required for session/prompt", ErrProtocol)
	}
	return c.PromptContent(ctx, sessionID, []ContentBlock{{Type: BlockTypeText, Text: text}})
}

// turnStatus maps a prompt outcome onto the terminal status of its work group.
// A normal stop reason such as end_turn completes the group, cancelled stops
// cancel it, and any transport or protocol error fails it.
func turnStatus(stopReason string, callErr error) protocol.TurnWorkGroupStatus {
	if callErr != nil {
		if errors.Is(callErr, context.Canceled) || errors.Is(callErr, context.DeadlineExceeded) {
			return protocol.TurnStatusCancelled
		}
		return protocol.TurnStatusFailed
	}
	if strings.EqualFold(strings.TrimSpace(stopReason), "cancelled") ||
		strings.EqualFold(strings.TrimSpace(stopReason), "canceled") {
		return protocol.TurnStatusCancelled
	}
	return protocol.TurnStatusCompleted
}

// beginTurn claims the single prompt slot of sessionID and opens a new turn.
func (c *Client) beginTurn(sessionID string) (*turnState, error) {
	turn := &turnState{id: turnIDPrefix + strconv.FormatInt(c.turnSeq.Add(1), 10)}
	c.turnMu.Lock()
	defer c.turnMu.Unlock()
	if _, busy := c.turns[sessionID]; busy {
		return nil, fmt.Errorf("%w: %s", ErrPromptInFlight, sessionID)
	}
	c.turns[sessionID] = turn
	return turn, nil
}

// endTurn releases the prompt slot of sessionID.
func (c *Client) endTurn(sessionID string) {
	c.turnMu.Lock()
	defer c.turnMu.Unlock()
	delete(c.turns, sessionID)
}

// finishTurn closes the work group of a finished turn and drops the tool call
// memory the normalizer kept for it.
func (c *Client) finishTurn(sessionID string, turn *turnState, status protocol.TurnWorkGroupStatus) {
	_, _, _ = c.aggregator.Finish(sessionID, turn.id, status)
	c.normalizer.ReleaseSession(sessionID)
}

// CurrentTurnID returns the turn the session is running right now, or an empty
// string when the session is idle.
func (c *Client) CurrentTurnID(sessionID string) string {
	c.turnMu.Lock()
	defer c.turnMu.Unlock()
	if turn, ok := c.turns[strings.TrimSpace(sessionID)]; ok {
		return turn.id
	}
	return ""
}

// notifyCancel sends session/cancel at most once per turn.
func (c *Client) notifyCancel(sessionID string, turn *turnState) error {
	if turn != nil {
		if !turn.cancelSent.CompareAndSwap(false, true) {
			return nil
		}
	}
	return c.notify("session/cancel", map[string]string{"sessionId": sessionID})
}

// currentTurn returns the running turn of sessionID, or nil when it is idle.
func (c *Client) currentTurn(sessionID string) *turnState {
	c.turnMu.Lock()
	defer c.turnMu.Unlock()
	return c.turns[strings.TrimSpace(sessionID)]
}

// Cancel asks the agent to stop the running turn with a session/cancel
// notification.
func (c *Client) Cancel(ctx context.Context, sessionID string) error {
	if err := c.requireInitialized(); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(sessionID)
	if trimmed == "" {
		return fmt.Errorf("%w: session id is required for session/cancel", ErrProtocol)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("acp: session/cancel: %w", err)
	}
	err := c.notifyCancel(trimmed, c.currentTurn(trimmed))
	// The protocol requires every unanswered permission request of a cancelled
	// session to be answered with a cancelled outcome.
	c.cancelSessionPermissions(trimmed)
	return err
}

// Close fails in-flight requests, closes the transport, reaps the provider
// process, and removes the temporary isolated MCP configuration. It is safe to
// call more than once.
func (c *Client) Close() error {
	c.closeOnce.Do(func() { c.closeErr = c.shutdown() })
	return c.closeErr
}

// shutdown performs the Close sequence once.
func (c *Client) shutdown() error {
	var errs []error
	// Unblock a read loop that waits on a slow event handler, and release every
	// permission request that still waits for a human decision.
	close(c.closing)
	c.permCancel()
	c.cancelPendingPermissions()
	// Collect the handlers before the transport closes so their answers still
	// reach the agent.
	c.awaitPermissionHandlers()
	c.terminals.close()

	c.pendingMu.Lock()
	c.pendingClosed = true
	c.pendingMu.Unlock()
	c.failPending()

	if c.transport != nil {
		if err := c.transport.Close(); err != nil {
			errs = append(errs, fmt.Errorf("%w: closing transport: %w", ErrTransport, err))
		}
		select {
		case <-c.done:
		case <-time.After(c.cfg.closeTimeout):
			errs = append(errs, fmt.Errorf("%w: read loop did not stop within %s", ErrTransport, c.cfg.closeTimeout))
		}
		if err := c.transport.wait(); err != nil && !isProcessExit(err) {
			errs = append(errs, fmt.Errorf("%w: reaping provider process: %w", ErrTransport, err))
		}
	}
	if err := c.awaitDelivery(); err != nil {
		errs = append(errs, err)
	}
	if err := c.cleanupIsolation(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// awaitDelivery waits until the configured event handler has consumed the
// events the read loop received, so Close never returns while a delivery
// goroutine still runs.
func (c *Client) awaitDelivery() error {
	select {
	case <-c.deliver:
		return nil
	case <-time.After(c.cfg.closeTimeout):
		return fmt.Errorf("%w: event handler did not finish within %s", ErrTransport, c.cfg.closeTimeout)
	}
}

// awaitPermissionHandlers waits for the permission handlers of cancelled
// requests to return, bounded by the close timeout so a handler that ignores
// its context cannot block Close forever.
func (c *Client) awaitPermissionHandlers() {
	// Refuse new handlers before waiting so no Add races with Wait.
	c.permMu.Lock()
	c.permStopped = true
	c.permMu.Unlock()
	done := make(chan struct{})
	go func() {
		c.handlers.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(c.cfg.closeTimeout):
	}
}

// isProcessExit reports whether err is the exit status of a process we stopped.
func isProcessExit(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr)
}

// sessionParams builds the session request payload from the client profile.
func (c *Client) sessionParams(sessionID string) sessionParams {
	params, _, _ := c.buildSessionParams(sessionID)
	return params
}

// buildSessionParams builds the session request payload and reports the MCP
// servers sent over the protocol and whether dynamic MCP was active.
func (c *Client) buildSessionParams(sessionID string) (sessionParams, []protocol.MCPServerSpec, bool) {
	caps := c.NegotiatedCapabilities()
	params := sessionParams{
		SessionID:  sessionID,
		Cwd:        c.profile.WorkingDir,
		MCPServers: []any{},
	}
	var sentServers []protocol.MCPServerSpec
	if caps.SupportsDynamicMCP {
		servers, _ := c.effectiveMCPServers()
		sentServers = servers
		params.MCPServers = mcpServersOnTheWire(servers)
	}
	if caps.SupportsModelSelection {
		params.Model = c.profile.Model
	}
	if caps.SupportsThoughtLevel {
		params.ThoughtLevel = c.profile.ThoughtLevel
	}
	return params, sentServers, caps.SupportsDynamicMCP
}

// recordSessionMCPDelivery updates the recorded MCP delivery status after
// session/new or session/load succeeds.
func (c *Client) recordSessionMCPDelivery(sentServers []protocol.MCPServerSpec, dynamicMCP bool) {
	c.mcpMu.Lock()
	defer c.mcpMu.Unlock()
	if len(c.profile.MCPServers) == 0 {
		c.mcpDelivery = MCPDeliveryNone
		c.mcpMounted = nil
		return
	}
	if dynamicMCP {
		c.mcpDelivery = MCPDeliveryDynamic
		c.mcpMounted = mcpServerNames(sentServers)
		return
	}
	if c.mcpConfigPath != "" {
		c.mcpDelivery = MCPDeliveryIsolatedConfig
		return
	}
	c.mcpDelivery = MCPDeliveryUnsupported
	c.mcpMounted = nil
}

// MCPDeliveryStatus reports whether and how the profile's MCP servers were
// mounted on this client.
func (c *Client) MCPDeliveryStatus() MCPDeliveryStatus {
	c.mcpMu.Lock()
	defer c.mcpMu.Unlock()
	return MCPDeliveryStatus{
		Mode:    c.mcpDelivery,
		Mounted: append([]string(nil), c.mcpMounted...),
	}
}

// requireInitialized enforces that the handshake completed before session calls.
func (c *Client) requireInitialized() error {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if !c.initialized {
		return fmt.Errorf("%w: initialize must complete before this call", ErrProtocol)
	}
	return nil
}

// prepareIsolation writes the temporary MCP configuration for providers that
// explicitly declare support for HONEYCOMB_ACP_MCP_CONFIG when dynamic MCP is
// not available. Providers without an isolated config adapter never receive an
// orphan config file. It never touches the real home directory.
func (c *Client) prepareIsolation() error {
	if c.caps.SupportsDynamicMCP || !c.caps.SupportsIsolatedMCPConfig || len(c.profile.MCPServers) == 0 {
		return nil
	}
	dir, err := os.MkdirTemp(c.cfg.tempRoot, IsolationTempPrefix+"*")
	if err != nil {
		return fmt.Errorf("%w: creating temp dir: %w", ErrMCPIsolation, err)
	}
	servers, _ := c.effectiveMCPServers()
	path := filepath.Join(dir, "mcp-servers.json")
	if err := c.writeIsolationFile(path, servers); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	c.mcpMu.Lock()
	c.mcpDir = dir
	c.mcpConfigPath = path
	c.mcpDelivery = MCPDeliveryIsolatedConfig
	c.mcpMounted = mcpServerNames(servers)
	c.mcpMu.Unlock()
	return nil
}

// writeIsolationFile writes the temporary MCP configuration the provider is
// pointed at. It never touches the real home directory.
func (c *Client) writeIsolationFile(path string, servers []protocol.MCPServerSpec) error {
	payload := struct {
		ProviderID string                   `json:"providerId"`
		MCPServers []protocol.MCPServerSpec `json:"mcpServers"`
	}{
		ProviderID: c.profile.ProviderID,
		MCPServers: servers,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encoding mcp config: %w", ErrMCPIsolation, err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("%w: writing mcp config: %w", ErrMCPIsolation, err)
	}
	return nil
}

// IsolatedMCPConfigPath returns the temporary MCP configuration path, or an
// empty string when the provider supports dynamic MCP or declares no servers.
func (c *Client) IsolatedMCPConfigPath() string {
	c.mcpMu.Lock()
	defer c.mcpMu.Unlock()
	return c.mcpConfigPath
}

// cleanupIsolation removes the temporary MCP configuration directory.
func (c *Client) cleanupIsolation() error {
	c.mcpMu.Lock()
	dir := c.mcpDir
	c.mcpDir = ""
	c.mcpConfigPath = ""
	if c.mcpDelivery == MCPDeliveryIsolatedConfig {
		c.mcpMounted = nil
	}
	c.mcpMu.Unlock()
	if dir == "" {
		return nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("%w: removing temp dir: %w", ErrMCPIsolation, err)
	}
	return nil
}

// releaseIsolation removes the temporary MCP configuration after a failed start.
func (c *Client) releaseIsolation() {
	_ = c.cleanupIsolation()
}

// processEnv builds the provider process environment: the host environment,
// the host callback adjustments, the profile overrides, and the isolation
// pointer when one exists. Entries are sorted by key so the result is
// deterministic.
func (c *Client) processEnv() []string {
	env := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			env[key] = value
		}
	}
	var adjusted ProcessEnv
	if c.cfg.processEnv != nil {
		adjusted = c.cfg.processEnv(c.profile)
	}
	for _, key := range adjusted.Unset {
		unsetEnv(env, key, runtime.GOOS)
	}
	for key, value := range c.profile.Env {
		setEnv(env, key, value, runtime.GOOS)
	}
	for key, value := range adjusted.Set {
		setEnv(env, key, value, runtime.GOOS)
	}
	for key, value := range c.cfg.resolvedEnv {
		setEnv(env, key, value, runtime.GOOS)
	}
	if path := c.IsolatedMCPConfigPath(); path != "" {
		setEnv(env, MCPConfigEnvVar, path, runtime.GOOS)
	}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+env[key])
	}
	return out
}

// unsetEnv removes a variable. Windows does not tell a name from the same name
// written differently, so there every spelling of it goes.
func unsetEnv(env map[string]string, key, goos string) {
	delete(env, key)
	if goos != "windows" {
		return
	}
	for existing := range env {
		if strings.EqualFold(existing, key) {
			delete(env, existing)
		}
	}
}

// setEnv sets a variable in the place of every spelling the host has of it, so
// the value of the host never answers instead.
func setEnv(env map[string]string, key, value, goos string) {
	unsetEnv(env, key, goos)
	env[key] = value
}

// call performs a JSON-RPC request and waits for its response.
func (c *Client) call(ctx context.Context, method string, params any, out any) error {
	id := strconv.FormatInt(c.nextID.Add(1), 10)
	rawParams, err := marshalParams(method, params)
	if err != nil {
		return err
	}
	message := rpcMessage{
		JSONRPC: jsonRPCVersion,
		ID:      json.RawMessage(strconv.Quote(id)),
		Method:  method,
		Params:  rawParams,
	}
	waiter := make(chan *rpcMessage, 1)
	c.pendingMu.Lock()
	if c.pendingClosed {
		c.pendingMu.Unlock()
		return ErrClientClosed
	}
	c.pending[id] = waiter
	c.pendingMu.Unlock()

	if err := c.write(message); err != nil {
		c.removePending(id)
		if errors.Is(err, ErrTransport) && c.ended(ctx) {
			return c.transportFailure(method)
		}
		return err
	}
	select {
	case <-ctx.Done():
		c.removePending(id)
		return fmt.Errorf("acp: %s: %w", method, ctx.Err())
	case response, open := <-waiter:
		if !open || response == nil {
			return c.transportFailure(method)
		}
		if response.Error != nil {
			return fmt.Errorf("acp: %s failed: %w", method, response.Error)
		}
		if out != nil && len(bytes.TrimSpace(response.Result)) > 0 {
			if err := json.Unmarshal(response.Result, out); err != nil {
				return fmt.Errorf("acp: decoding %s result: %w", method, err)
			}
		}
		return nil
	}
}

// ended waits for the end of a provider that does not read any more, which is
// when its last words are complete. It reports false when the provider lives on.
func (c *Client) ended(ctx context.Context) bool {
	timer := time.NewTimer(endWait)
	defer timer.Stop()
	select {
	case <-c.done:
		return true
	case <-ctx.Done():
	case <-timer.C:
	}
	return false
}

// notify writes a JSON-RPC notification without waiting for a response.
func (c *Client) notify(method string, params any) error {
	rawParams, err := marshalParams(method, params)
	if err != nil {
		return err
	}
	return c.write(rpcMessage{JSONRPC: jsonRPCVersion, Method: method, Params: rawParams})
}

// marshalParams encodes request parameters, keeping nil parameters absent.
func marshalParams(method string, params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	data, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("acp: encoding %s params: %w", method, err)
	}
	return data, nil
}

// write encodes one JSON-RPC message onto the transport.
func (c *Client) write(message rpcMessage) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.encoder == nil {
		return ErrClientClosed
	}
	if err := c.encoder.Encode(message); err != nil {
		return fmt.Errorf("%w: writing %s: %w", ErrTransport, messageLabel(message), err)
	}
	return nil
}

// messageLabel names a message for error text.
func messageLabel(message rpcMessage) string {
	if message.Method != "" {
		return message.Method
	}
	return "response"
}

// removePending drops an abandoned request from the pending map.
func (c *Client) removePending(id string) {
	c.pendingMu.Lock()
	delete(c.pending, id)
	c.pendingMu.Unlock()
}

// failPending wakes every in-flight request with a closed channel so callers
// return their transport error instead of blocking forever.
func (c *Client) failPending() {
	c.pendingMu.Lock()
	waiters := make([]chan *rpcMessage, 0, len(c.pending))
	for id, waiter := range c.pending {
		waiters = append(waiters, waiter)
		delete(c.pending, id)
	}
	c.pendingMu.Unlock()
	for _, waiter := range waiters {
		close(waiter)
	}
}

// transportError reports why the transport stopped.
func (c *Client) transportError() error {
	c.readErrMu.Lock()
	defer c.readErrMu.Unlock()
	if c.readErr != nil {
		return fmt.Errorf("%w: %w", ErrTransport, c.readErr)
	}
	return ErrClientClosed
}

// transportFailure explains why an in-flight request died, quoting the tail of
// the provider stderr so a startup failure is readable in the error itself.
func (c *Client) transportFailure(method string) error {
	cause := c.transportError()
	snippet := c.stderrSnippet()
	if snippet == "" {
		return fmt.Errorf("acp: %s: %w", method, cause)
	}
	return fmt.Errorf("acp: %s: %w (provider stderr: %s)", method, cause, snippet)
}

// stderrSnippet renders the last bytes of provider stderr as one line.
func (c *Client) stderrSnippet() string {
	if c.stderr == nil {
		return ""
	}
	tail := c.withoutSecrets(c.stderr.String())
	if len(tail) > stderrSnippetBytes {
		tail = tail[len(tail)-stderrSnippetBytes:]
		// Drop a partial rune at the truncation point.
		for len(tail) > 0 && tail[0]&0xc0 == 0x80 {
			tail = tail[1:]
		}
	}
	return strings.Join(strings.Fields(tail), " ")
}

// readLoop decodes JSON-RPC messages until the transport fails. It owns the
// events channel and closes it together with Done.
func (c *Client) readLoop() {
	defer c.cancelPendingPermissions()
	defer close(c.done)
	defer close(c.events)
	decoder := json.NewDecoder(c.transport)
	for {
		var message rpcMessage
		if err := decoder.Decode(&message); err != nil {
			c.readErrMu.Lock()
			c.readErr = err
			c.readErrMu.Unlock()
			// Reap the provider first so its stderr tail is complete when the
			// waiting callers are woken with the failure.
			if c.transport != nil {
				_ = c.transport.wait()
			}
			c.finishStream()
			c.forgetSessions()
			c.failPending()
			return
		}
		c.hideSecrets(&message)
		c.dispatch(&message)
	}
}

// dispatch routes one decoded message.
func (c *Client) dispatch(message *rpcMessage) {
	hasID := len(message.ID) > 0 && !bytes.Equal(bytes.TrimSpace(message.ID), []byte("null"))
	switch {
	case message.Method == "" && hasID:
		c.handleResponse(message)
	case message.Method == "":
		// A response without an id cannot be matched; ignore it.
	case hasID:
		c.handleAgentRequest(message)
	default:
		c.handleNotification(message)
	}
}

// handleResponse delivers a response to the waiting request.
func (c *Client) handleResponse(message *rpcMessage) {
	key := strings.Trim(string(message.ID), "\"")
	c.pendingMu.Lock()
	waiter, ok := c.pending[key]
	if ok {
		delete(c.pending, key)
	}
	c.pendingMu.Unlock()
	if !ok {
		return
	}
	// The channel is buffered so this never blocks the read loop.
	waiter <- message
}

// handleNotification ingests agent notifications; only session/update carries
// stream events.
func (c *Client) handleNotification(message *rpcMessage) {
	if message.Method != "session/update" {
		return
	}
	if bytes.Contains(message.Params, []byte("config_option_update")) {
		c.observeOptions(message.Params)
	}
	c.ingestUpdate(message.Params, message.written)
}

// handleAgentRequest answers requests initiated by the agent. Unknown methods
// fail with JSON-RPC method-not-found instead of hanging the agent.
func (c *Client) handleAgentRequest(message *rpcMessage) {
	switch message.Method {
	case "session/request_permission":
		c.handlePermissionRequest(message)
	case "terminal/create", "terminal/output", "terminal/wait_for_exit", "terminal/kill", "terminal/release":
		c.handleTerminalRequest(message)
	default:
		c.respondError(message.ID, &RPCError{
			Code:    rpcCodeMethodNotFound,
			Message: fmt.Sprintf("method %q is not supported by this host", message.Method),
		})
	}
}

// handlePermissionRequest records a permission request in the stream and hands
// it to the configured handler on its own goroutine, so the read loop keeps
// processing updates and responses while a decision is pending. Without a
// handler the request is denied immediately.
func (c *Client) handlePermissionRequest(message *rpcMessage) {
	request := decodePermissionRequest(message.Params)
	request.ID = permissionIDPrefix + strconv.FormatInt(c.permSeq.Add(1), 10)
	event := RawEvent{
		Type:       "permission_request",
		SessionID:  request.SessionID,
		Title:      permissionEventTitle(request),
		ToolName:   request.ToolName,
		ToolCallID: request.ToolCallID,
		ToolInput:  request.Payload,
		Text:       permissionEventText(request),
	}
	if c.cfg.permissionHandler == nil {
		c.ingest(event)
		c.respondPermissionCancelled(message.ID)
		return
	}
	ctx, cancel := context.WithCancel(c.permCtx)
	pending := &pendingPermission{
		id:        request.ID,
		sessionID: request.SessionID,
		request:   request,
		answerTo:  message.ID,
		cancel:    cancel,
	}
	// The request counts as open before anyone hears about it. A host that
	// closes the client in reaction to the event would otherwise tear the
	// transport down while the request is still unanswered.
	c.permMu.Lock()
	if c.permStopped {
		// Close is already collecting the handlers, so answer immediately.
		c.permMu.Unlock()
		cancel()
		c.respondPermissionCancelled(message.ID)
		return
	}
	c.perms[pending.id] = pending
	c.handlers.Add(1)
	c.permMu.Unlock()
	c.ingest(event)
	go c.runPermissionHandler(ctx, pending)
}

// permissionEventTitle is the transcript title of a permission request.
func permissionEventTitle(request PermissionRequest) string {
	if title := strings.TrimSpace(request.Title); title != "" {
		return title
	}
	return "Permission request"
}

// permissionEventText lists the choices the agent offered.
func permissionEventText(request PermissionRequest) string {
	names := make([]string, 0, len(request.Choices))
	for _, choice := range request.Choices {
		if choice.Name != "" {
			names = append(names, choice.Name)
			continue
		}
		names = append(names, choice.ID)
	}
	return strings.Join(names, ", ")
}

// runPermissionHandler waits for the host decision and answers the agent. A
// decision that arrives after the request was cancelled is discarded, so a
// cancelled request is always answered with a cancelled outcome.
func (c *Client) runPermissionHandler(ctx context.Context, pending *pendingPermission) {
	defer c.handlers.Done()
	defer pending.cancel()
	decision := c.invokePermissionHandler(ctx, pending.request)
	if ctx.Err() != nil {
		decision = PermissionDecision{}
	}
	c.completePermission(pending, decision)
}

// invokePermissionHandler runs the host policy and turns a panic into a denial,
// so a broken handler cannot take the process down.
func (c *Client) invokePermissionHandler(ctx context.Context, request PermissionRequest) (decision PermissionDecision) {
	defer func() {
		if recovered := recover(); recovered != nil {
			decision = PermissionDecision{}
		}
	}()
	return c.cfg.permissionHandler(ctx, request)
}

// completePermission answers a request exactly once; a decision that arrives
// after the request was cancelled is dropped.
func (c *Client) completePermission(pending *pendingPermission, decision PermissionDecision) {
	if !pending.answered.CompareAndSwap(false, true) {
		return
	}
	c.dropPermission(pending.id)
	optionID, ok := selectPermissionOption(pending.request.Choices, decision)
	if !ok {
		c.respondPermissionCancelled(pending.answerTo)
		return
	}
	c.respondResult(pending.answerTo, map[string]any{
		"outcome": map[string]string{"outcome": "selected", "optionId": optionID},
	})
}

// selectPermissionOption resolves a decision against the offered choices. A
// named option must have been offered; an approval without a named option only
// accepts an allow_once choice and never falls back to allow_always or reject.
func selectPermissionOption(choices []PermissionChoice, decision PermissionDecision) (string, bool) {
	if optionID := strings.TrimSpace(decision.OptionID); optionID != "" {
		for _, choice := range choices {
			if choice.ID == optionID {
				return optionID, true
			}
		}
		return "", false
	}
	if !decision.Approve {
		return "", false
	}
	for _, choice := range choices {
		if choice.Kind == PermissionKindAllowOnce {
			return choice.ID, true
		}
	}
	for _, choice := range choices {
		if choice.Kind != "" {
			return "", false
		}
	}
	// The agent offered no kinds at all, so the first choice is the only hint.
	if len(choices) > 0 {
		return choices[0].ID, true
	}
	return "", false
}

// cancelPendingPermissions answers every open request with a cancelled outcome.
func (c *Client) cancelPendingPermissions() { c.cancelSessionPermissions("") }

// cancelSessionPermissions answers the open requests of one session, or of
// every session when sessionID is empty, with a cancelled outcome.
func (c *Client) cancelSessionPermissions(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	for _, pending := range c.openPermissions() {
		if sessionID != "" && pending.sessionID != sessionID {
			continue
		}
		c.cancelPermission(pending)
	}
}

// cancelPermission cancels the handler context of a request and answers it with
// a cancelled outcome once.
func (c *Client) cancelPermission(pending *pendingPermission) {
	pending.cancel()
	if !pending.answered.CompareAndSwap(false, true) {
		return
	}
	c.dropPermission(pending.id)
	c.respondPermissionCancelled(pending.answerTo)
}

// openPermissions snapshots the unanswered permission requests.
func (c *Client) openPermissions() []*pendingPermission {
	c.permMu.Lock()
	defer c.permMu.Unlock()
	open := make([]*pendingPermission, 0, len(c.perms))
	for _, pending := range c.perms {
		open = append(open, pending)
	}
	return open
}

// dropPermission forgets a request that has been answered.
func (c *Client) dropPermission(id string) {
	c.permMu.Lock()
	delete(c.perms, id)
	c.permMu.Unlock()
}

// respondPermissionCancelled answers with the cancelled outcome.
func (c *Client) respondPermissionCancelled(id json.RawMessage) {
	c.respondResult(id, map[string]any{"outcome": map[string]string{"outcome": "cancelled"}})
}

// decodePermissionRequest parses a session/request_permission payload into a
// PermissionRequest. Ids and metadata the agent omits stay empty.
func decodePermissionRequest(params json.RawMessage) PermissionRequest {
	var payload struct {
		SessionID  string          `json:"sessionId"`
		ToolCallID string          `json:"toolCallId"`
		ToolCall   json.RawMessage `json:"toolCall"`
		Options    []struct {
			OptionID string `json:"optionId"`
			ID       string `json:"id"`
			Name     string `json:"name"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(params, &payload); err != nil {
		return PermissionRequest{Payload: append(json.RawMessage(nil), params...)}
	}
	request := PermissionRequest{
		SessionID:  payload.SessionID,
		ToolCallID: payload.ToolCallID,
		Payload:    append(json.RawMessage(nil), payload.ToolCall...),
	}
	var toolCall struct {
		ToolCallID string `json:"toolCallId"`
		Title      string `json:"title"`
		ToolName   string `json:"toolName"`
		Name       string `json:"name"`
	}
	if err := json.Unmarshal(payload.ToolCall, &toolCall); err == nil {
		if request.ToolCallID == "" {
			request.ToolCallID = toolCall.ToolCallID
		}
		request.Title = toolCall.Title
		switch {
		case toolCall.ToolName != "":
			request.ToolName = toolCall.ToolName
		case toolCall.Name != "":
			request.ToolName = toolCall.Name
		default:
			request.ToolName = toolCall.Title
		}
	}
	for _, option := range payload.Options {
		id := option.OptionID
		if id == "" {
			id = option.ID
		}
		if id == "" {
			continue
		}
		request.Choices = append(request.Choices, PermissionChoice{ID: id, Name: option.Name, Kind: option.Kind})
	}
	return request
}

// respondResult writes a successful JSON-RPC response to an agent request.
func (c *Client) respondResult(id json.RawMessage, result any) {
	data, err := json.Marshal(result)
	if err != nil {
		c.respondError(id, &RPCError{Code: rpcCodeInternalError, Message: err.Error()})
		return
	}
	_ = c.write(rpcMessage{JSONRPC: jsonRPCVersion, ID: id, Result: data})
}

// respondError writes a JSON-RPC error response to an agent request.
func (c *Client) respondError(id json.RawMessage, rpcErr *RPCError) {
	_ = c.write(rpcMessage{JSONRPC: jsonRPCVersion, ID: id, Error: rpcErr})
}

// ingestUpdate decodes a session/update payload and feeds the pipeline.
//
// written is the update before a secret was taken out of it, or nil. Streamed
// words are read as they were written, because what follows them may go on with
// the same secret.
func (c *Client) ingestUpdate(params, written json.RawMessage) {
	raw, ok, err := decodeRawEvent(params)
	if err != nil || !ok {
		return
	}
	if kind, _ := c.caps.EventKind(raw.Type); written != nil && (kind == protocol.StreamEventText || kind == protocol.StreamEventThinking) {
		if as, ok, err := decodeRawEvent(written); err == nil && ok {
			raw.Text = as.Text
		}
	}
	c.ingest(raw)
}

// ingest normalizes one raw event, folds it into the turn aggregator, and
// publishes it. Undecodable or unmapped events are ignored so a single noisy
// provider frame cannot break the stream.
func (c *Client) ingest(raw RawEvent) {
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	if strings.TrimSpace(raw.TurnID) == "" {
		if turn := c.currentTurn(raw.SessionID); turn != nil {
			raw.TurnID = turn.id
		}
	}
	// The chatter has to be known before its end is held back.
	raw, ok := c.dropPrelude(raw)
	if !ok {
		return
	}
	if raw, ok = c.withhold(raw); ok {
		c.forward(raw)
	}
}

// forward makes one raw event of the agent an event of the stream.
func (c *Client) forward(raw RawEvent) {
	event, ok, err := c.normalizer.Normalize(raw)
	if err != nil || !ok {
		return
	}
	// Apply rejects only invalid events, which Normalize already validated.
	_, _ = c.aggregator.Apply(event)
	c.publish(event)
}

// notePrelude remembers the startup chatter a session announced, so the chunk
// that repeats it is not read as an answer.
func (c *Client) notePrelude(sessionID string, prelude string) {
	if sessionID == "" || strings.TrimSpace(prelude) == "" {
		return
	}
	c.preludeMu.Lock()
	defer c.preludeMu.Unlock()
	if c.preludes == nil {
		c.preludes = make(map[string]string)
	}
	c.preludes[sessionID] = prelude
}

// dropPrelude removes the startup chatter a session announced from the front of
// one text event, and reports the event that is left and whether anything of it
// is left at all.
//
// A few agents open a session with a page of chatter that is not an answer:
// pi-acp announces its version, its skills and the MCP servers that need
// attention, and sends the same text as a message chunk. The agent names that
// text in its session/new result, so exactly that text is dropped: the moment
// the agent writes anything else, its words are left alone.
func (c *Client) dropPrelude(raw RawEvent) (RawEvent, bool) {
	if kind, _ := c.caps.EventKind(raw.Type); kind != protocol.StreamEventText || raw.Text == "" {
		return raw, true
	}
	sessionID := strings.TrimSpace(raw.SessionID)
	c.preludeMu.Lock()
	defer c.preludeMu.Unlock()
	prelude, pending := c.preludes[sessionID]
	if !pending {
		return raw, true
	}
	// It comes first and in one piece, or not at all.
	delete(c.preludes, sessionID)
	// The announcement was read without the secrets in it.
	for _, text := range []string{raw.Text, c.withoutSecrets(raw.Text)} {
		if rest, found := strings.CutPrefix(text, prelude); found {
			raw.Text = rest
			return raw, rest != ""
		}
	}
	return raw, true
}

// publish hands a normalized event to the configured handler. With a handler
// every event is delivered in order and a slow handler throttles the read loop;
// without one the Events channel keeps its drop-and-count behaviour.
func (c *Client) publish(event protocol.AgentStreamEvent) {
	if c.cfg.onEvent == nil {
		select {
		case c.events <- event:
		default:
			c.dropped.Add(1)
		}
		return
	}
	select {
	case c.events <- event:
		return
	default:
	}
	select {
	case c.events <- event:
	case <-c.closing:
	}
}
