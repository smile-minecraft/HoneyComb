package plugins

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ProcessTransport selects how the host frames JSON-RPC 2.0 messages to a
// plugin process.
type ProcessTransport string

// The transports the out-of-process runtime supports.
const (
	// ProcessTransportStdio frames messages on the plugin's stdin and stdout.
	ProcessTransportStdio ProcessTransport = "stdio"
	// ProcessTransportUDS frames messages on a unix domain socket the host
	// listens on and the plugin dials.
	ProcessTransportUDS ProcessTransport = "uds"
)

// JSON-RPC 2.0 method names the host calls on a plugin process.
const (
	// rpcMethodHandshake is the first call of every process start.
	rpcMethodHandshake = "handshake"
	// rpcMethodCommand runs a palette command.
	rpcMethodCommand = "command/invoke"
	// rpcMethodEvent delivers a domain event to a hook handler.
	rpcMethodEvent = "event/handle"
	// rpcMethodSurface renders a declarative surface.
	rpcMethodSurface = "surface/render"
)

// rpcProtocolVersion is the JSON-RPC protocol version the host speaks.
const rpcProtocolVersion = "1.0"

// ProcessLimits bounds the out-of-process runtime supervisor.
type ProcessLimits struct {
	// HandshakeTimeout bounds process start plus the handshake round trip.
	HandshakeTimeout time.Duration
	// RequestTimeout bounds one JSON-RPC request.
	RequestTimeout time.Duration
	// MaxRestarts bounds how many times a crashed process is restarted.
	MaxRestarts int
	// RestartBackoff is the delay before the first restart; it doubles per
	// restart until MaxBackoff.
	RestartBackoff time.Duration
	// MaxBackoff caps the restart delay.
	MaxBackoff time.Duration
	// MaxMessageBytes bounds one JSON-RPC frame in either direction.
	MaxMessageBytes int
	// Transport selects stdio or unix domain socket framing.
	Transport ProcessTransport
}

// DefaultProcessLimits returns the limits the host applies unless overridden.
func DefaultProcessLimits() ProcessLimits {
	return ProcessLimits{
		HandshakeTimeout: 5 * time.Second,
		RequestTimeout:   5 * time.Second,
		MaxRestarts:      3,
		RestartBackoff:   50 * time.Millisecond,
		MaxBackoff:       2 * time.Second,
		MaxMessageBytes:  1 << 20,
		Transport:        ProcessTransportStdio,
	}
}

// WithDefaults returns limits where every unset or negative field is replaced
// by its default, so a partially filled struct can never disable a bound.
func (l ProcessLimits) WithDefaults() ProcessLimits {
	defaults := DefaultProcessLimits()
	if l.HandshakeTimeout <= 0 {
		l.HandshakeTimeout = defaults.HandshakeTimeout
	}
	if l.RequestTimeout <= 0 {
		l.RequestTimeout = defaults.RequestTimeout
	}
	if l.MaxRestarts <= 0 {
		l.MaxRestarts = defaults.MaxRestarts
	}
	if l.RestartBackoff <= 0 {
		l.RestartBackoff = defaults.RestartBackoff
	}
	if l.MaxBackoff <= 0 {
		l.MaxBackoff = defaults.MaxBackoff
	}
	if l.MaxMessageBytes <= 0 {
		l.MaxMessageBytes = defaults.MaxMessageBytes
	}
	switch l.Transport {
	case ProcessTransportStdio, ProcessTransportUDS:
	default:
		l.Transport = defaults.Transport
	}
	return l
}

// Process options passed to a plugin process, exposed as environment variables.
const (
	// envPluginID names the plugin the process serves.
	envPluginID = "HONEYCOMB_PLUGIN_ID"
	// envRPCSocket carries the unix socket path for the uds transport.
	envRPCSocket = "HONEYCOMB_PLUGIN_RPC_SOCKET"
)

// rpcEnvelope is one JSON-RPC 2.0 frame in either direction.
type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is the JSON-RPC error object.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements the error interface.
func (e *rpcError) Error() string {
	return fmt.Sprintf("plugins: json-rpc error %d: %s", e.Code, e.Message)
}

// handshakeParams is the handshake request body.
type handshakeParams struct {
	PluginID        string                     `json:"pluginId"`
	ProtocolVersion string                     `json:"protocolVersion"`
	Permissions     protocol.PluginPermissions `json:"permissions"`
}

// handshakeResult is the handshake response body.
type handshakeResult struct {
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// commandParams is the body of a command/invoke request.
type commandParams struct {
	Command string          `json:"command"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// eventParams is the body of an event/handle request.
type eventParams struct {
	Handler string          `json:"handler"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// surfaceParams is the body of a surface/render request.
type surfaceParams struct {
	Surface string          `json:"surface"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// processState is the supervision state of a plugin process.
type processState int

// The supervision states of a plugin process.
const (
	processStopped processState = iota
	processRunning
	processCrashed
	processFailed
)

// tailBuffer keeps the last bytes of a stream so a crash report can quote the
// plugin's own stderr without growing without bound.
type tailBuffer struct {
	mu    sync.Mutex
	data  []byte
	limit int
}

// newTailBuffer returns a buffer that keeps at most limit bytes.
func newTailBuffer(limit int) *tailBuffer {
	if limit <= 0 {
		limit = 4096
	}
	return &tailBuffer{limit: limit}
}

// Write appends to the buffer, dropping the oldest bytes past the limit.
func (b *tailBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, data...)
	if len(b.data) > b.limit {
		b.data = b.data[len(b.data)-b.limit:]
	}
	return len(data), nil
}

// String returns the retained tail as a string.
func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
}

// pipeConn adapts the os pipes of a child process to an io.ReadWriteCloser.
type pipeConn struct {
	reader io.ReadCloser
	writer io.WriteCloser
	once   sync.Once
}

// newPipeConn builds a connection over a child's stdout and stdin.
func newPipeConn(reader io.ReadCloser, writer io.WriteCloser) *pipeConn {
	return &pipeConn{reader: reader, writer: writer}
}

// Read reads from the child's stdout.
func (c *pipeConn) Read(buffer []byte) (int, error) { return c.reader.Read(buffer) }

// Write writes to the child's stdin.
func (c *pipeConn) Write(buffer []byte) (int, error) { return c.writer.Write(buffer) }

// Close closes both directions once.
func (c *pipeConn) Close() error {
	var err error
	c.once.Do(func() {
		if closeErr := c.reader.Close(); closeErr != nil {
			err = closeErr
		}
		if closeErr := c.writer.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	})
	return err
}

// pluginProcess is one running plugin child process.
type pluginProcess struct {
	cmd        *exec.Cmd
	conn       io.ReadWriteCloser
	stderr     *tailBuffer
	writeMu    sync.Mutex
	cleanupDir string
	closeOnce  sync.Once
	waitOnce   sync.Once
	waitErr    error
}

// write sends one framed message to the child.
func (pr *pluginProcess) write(frame []byte) error {
	pr.writeMu.Lock()
	defer pr.writeMu.Unlock()
	_, err := pr.conn.Write(frame)
	return err
}

// wait reaps the child process once.
func (pr *pluginProcess) wait() error {
	pr.waitOnce.Do(func() {
		pr.waitErr = pr.cmd.Wait()
	})
	return pr.waitErr
}

// stop ends the child: it asks for a clean exit, kills it after grace, reaps
// it, and removes any socket directory it owned.
func (pr *pluginProcess) stop(grace time.Duration) {
	pr.closeOnce.Do(func() {
		if pr.cmd.Process != nil {
			_ = pr.cmd.Process.Signal(os.Interrupt)
			reaped := make(chan struct{})
			go func() {
				_ = pr.wait()
				close(reaped)
			}()
			select {
			case <-reaped:
			case <-time.After(grace):
				_ = pr.cmd.Process.Kill()
				<-reaped
			}
		}
		_ = pr.conn.Close()
		if pr.cleanupDir != "" {
			_ = os.RemoveAll(pr.cleanupDir)
		}
	})
}

// crashPayload is the audit payload of an unexpected process exit.
type crashPayload struct {
	PluginID string `json:"pluginId"`
	Reason   string `json:"reason"`
	Stderr   string `json:"stderr,omitempty"`
	At       string `json:"at"`
}

// restartPayload is the audit payload of a supervised restart.
type restartPayload struct {
	PluginID string `json:"pluginId"`
	Attempt  int    `json:"attempt"`
	Backoff  string `json:"backoff"`
	At       string `json:"at"`
}

// processRuntime supervises one plugin child process over JSON-RPC 2.0. It
// detects crashes, restarts with exponential backoff up to a fixed budget, and
// never lets a broken plugin block the host: every request carries a deadline.
type processRuntime struct {
	pluginID string
	dir      string
	entry    string
	manifest protocol.PluginManifest
	limits   ProcessLimits
	auditor  *Auditor

	mu        sync.Mutex
	proc      *pluginProcess
	state     processState
	restarts  int
	closed    bool
	handshake *handshakeResult

	// pendingMu guards the in-flight request table. It is separate from mu so
	// that a handshake, which runs while mu is held, can still register its
	// waiter and be woken by the read loop.
	pendingMu sync.Mutex
	pending   map[int64]chan rpcEnvelope
	nextID    int64
}

// newProcessRuntime prepares the supervisor for one plugin. The process is
// started lazily by Start so that the host can enable plugins independently.
func newProcessRuntime(pluginID, dir, entry string, manifest protocol.PluginManifest, limits ProcessLimits, auditor *Auditor) (*processRuntime, error) {
	info, err := os.Lstat(entry)
	if err != nil {
		return nil, fmt.Errorf("plugins: inspecting %s entry: %w", pluginID, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s entry is not a regular file", ErrUnsafePath, pluginID)
	}
	return &processRuntime{
		pluginID: pluginID,
		dir:      dir,
		entry:    entry,
		manifest: manifest,
		limits:   limits.WithDefaults(),
		auditor:  auditor,
		state:    processStopped,
		pending:  make(map[int64]chan rpcEnvelope),
	}, nil
}

// EntryPoint reports the resolved plugin executable path.
func (p *processRuntime) EntryPoint() string { return p.entry }

// Handshake reports the identity the plugin announced during the handshake, or
// nil when the process never completed one.
func (p *processRuntime) Handshake() *handshakeResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.handshake == nil {
		return nil
	}
	clone := *p.handshake
	return &clone
}

// Restarts reports how many supervised restarts happened so far.
func (p *processRuntime) Restarts() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.restarts
}

// LastStderr returns the retained tail of the plugin's stderr, which makes a
// crash report actionable.
func (p *processRuntime) LastStderr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.proc != nil && p.proc.stderr != nil {
		return p.proc.stderr.String()
	}
	return ""
}

// Start launches the process and completes the handshake.
func (p *processRuntime) Start(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return fmt.Errorf("%w: plugin %s is closed", ErrRuntimeUnavailable, p.pluginID)
	}
	if p.proc != nil {
		return nil
	}
	return p.startLocked(ctx)
}

// startLocked spawns the child and performs the handshake. Callers must hold
// p.mu on entry and still hold p.mu on return; p.mu is temporarily released
// while waiting for the handshake so handleProcessExit can fail pending
// requests immediately if the child crashes during startup.
func (p *processRuntime) startLocked(ctx context.Context) error {
	proc, err := p.spawn(ctx)
	if err != nil {
		p.state = processFailed
		return err
	}
	p.proc = proc
	p.state = processRunning
	go p.readLoop(proc)

	handshakeCtx, cancel := context.WithTimeout(ctx, p.limits.HandshakeTimeout)
	defer cancel()
	params := handshakeParams{
		PluginID:        p.pluginID,
		ProtocolVersion: rpcProtocolVersion,
		Permissions:     p.manifest.Permissions,
	}
	var result handshakeResult
	p.mu.Unlock()
	err = p.request(handshakeCtx, proc, rpcMethodHandshake, params, &result)
	p.mu.Lock()
	if err != nil {
		if !p.closed {
			p.state = processFailed
		}
		if p.proc == proc {
			p.detach(proc)
		}
		p.mu.Unlock()
		proc.stop(p.limits.RestartBackoff)
		p.mu.Lock()
		return fmt.Errorf("%w: %s handshake failed: %v", ErrRuntimeUnavailable, p.pluginID, err)
	}
	if p.closed || p.proc != proc {
		p.mu.Unlock()
		proc.stop(p.limits.RestartBackoff)
		p.mu.Lock()
		return fmt.Errorf("%w: plugin %s stopped during handshake", ErrRuntimeUnavailable, p.pluginID)
	}
	p.handshake = &result
	return nil
}

// spawn starts the child process and returns its transport.
func (p *processRuntime) spawn(ctx context.Context) (*pluginProcess, error) {
	if p.limits.Transport == ProcessTransportUDS {
		return p.spawnUDS(ctx)
	}
	return p.spawnStdio(ctx)
}

// spawnStdio starts the child with JSON-RPC frames on stdin and stdout.
func (p *processRuntime) spawnStdio(ctx context.Context) (*pluginProcess, error) {
	childStdin, parentStdin, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("plugins: creating stdin pipe for %s: %w", p.pluginID, err)
	}
	parentStdout, childStdout, err := os.Pipe()
	if err != nil {
		_ = childStdin.Close()
		_ = parentStdin.Close()
		return nil, fmt.Errorf("plugins: creating stdout pipe for %s: %w", p.pluginID, err)
	}
	parentStderr, childStderr, err := os.Pipe()
	if err != nil {
		_ = childStdin.Close()
		_ = parentStdin.Close()
		_ = parentStdout.Close()
		_ = childStdout.Close()
		return nil, fmt.Errorf("plugins: creating stderr pipe for %s: %w", p.pluginID, err)
	}

	cmd := exec.Command(p.entry)
	cmd.Dir = p.dir
	cmd.Env = buildProcessEnv(p.pluginID, "")
	cmd.Stdin = childStdin
	cmd.Stdout = childStdout
	cmd.Stderr = childStderr
	startErr := cmd.Start()
	_ = childStdin.Close()
	_ = childStdout.Close()
	_ = childStderr.Close()
	if startErr != nil {
		_ = parentStdin.Close()
		_ = parentStdout.Close()
		_ = parentStderr.Close()
		return nil, fmt.Errorf("plugins: starting %s: %w", p.pluginID, startErr)
	}
	stderrTail := newTailBuffer(4096)
	go func() {
		_, _ = io.Copy(stderrTail, parentStderr)
		_ = parentStderr.Close()
	}()
	return &pluginProcess{
		cmd:    cmd,
		conn:   newPipeConn(parentStdout, parentStdin),
		stderr: stderrTail,
	}, nil
}

// spawnUDS starts the child and accepts the unix socket connection it dials.
func (p *processRuntime) spawnUDS(ctx context.Context) (*pluginProcess, error) {
	socketDir, err := os.MkdirTemp("", "hcp-")
	if err != nil {
		return nil, fmt.Errorf("plugins: creating socket directory for %s: %w", p.pluginID, err)
	}
	socketPath := filepath.Join(socketDir, "p.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		_ = os.RemoveAll(socketDir)
		return nil, fmt.Errorf("plugins: listening for %s: %w", p.pluginID, err)
	}

	parentStderr, childStderr, err := os.Pipe()
	if err != nil {
		_ = listener.Close()
		_ = os.RemoveAll(socketDir)
		return nil, fmt.Errorf("plugins: creating stderr pipe for %s: %w", p.pluginID, err)
	}
	cmd := exec.Command(p.entry)
	cmd.Dir = p.dir
	cmd.Env = buildProcessEnv(p.pluginID, socketPath)
	cmd.Stderr = childStderr
	startErr := cmd.Start()
	_ = childStderr.Close()
	if startErr != nil {
		_ = parentStderr.Close()
		_ = listener.Close()
		_ = os.RemoveAll(socketDir)
		return nil, fmt.Errorf("plugins: starting %s: %w", p.pluginID, startErr)
	}
	stderrTail := newTailBuffer(4096)
	go func() {
		_, _ = io.Copy(stderrTail, parentStderr)
		_ = parentStderr.Close()
	}()

	type acceptResult struct {
		conn net.Conn
		err  error
	}
	accepted := make(chan acceptResult, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		accepted <- acceptResult{conn: conn, err: acceptErr}
	}()

	cleanup := func(drainAccepted bool) {
		_ = listener.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		if drainAccepted {
			res := <-accepted
			if res.conn != nil {
				_ = res.conn.Close()
			}
		}
		_ = os.RemoveAll(socketDir)
	}

	var conn net.Conn
	select {
	case <-ctx.Done():
		cleanup(true)
		return nil, ctx.Err()
	case <-time.After(p.limits.HandshakeTimeout):
		cleanup(true)
		return nil, fmt.Errorf("%w: %s did not connect within %s", ErrRuntimeTimeout, p.pluginID, p.limits.HandshakeTimeout)
	case result := <-accepted:
		if result.err != nil {
			cleanup(false)
			return nil, fmt.Errorf("plugins: accepting %s connection: %w", p.pluginID, result.err)
		}
		conn = result.conn
	}
	_ = listener.Close()
	_ = os.Remove(socketPath)
	return &pluginProcess{
		cmd:        cmd,
		conn:       conn,
		stderr:     stderrTail,
		cleanupDir: socketDir,
	}, nil
}

// buildProcessEnv builds the minimal environment a plugin process receives. It
// deliberately drops the host environment: a plugin never inherits credentials,
// tokens, or session state from the process that hosts it.
func buildProcessEnv(pluginID, socketPath string) []string {
	env := make([]string, 0, 8)
	for _, key := range []string{"PATH", "HOME", "TMPDIR", "TEMP", "TMP", "SystemRoot", "USERPROFILE"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	env = append(env, envPluginID+"="+pluginID)
	if socketPath != "" {
		env = append(env, envRPCSocket+"="+socketPath)
	}
	return env
}

// readLoop reads framed JSON-RPC messages from the child until the transport
// ends, then reports the exit.
func (p *processRuntime) readLoop(proc *pluginProcess) {
	reader := bufio.NewReaderSize(proc.conn, 32<<10)
	for {
		frame, err := readFrame(reader, p.limits.MaxMessageBytes)
		if err != nil {
			p.handleProcessExit(proc, err)
			return
		}
		if len(strings.TrimSpace(string(frame))) == 0 {
			continue
		}
		var envelope rpcEnvelope
		if err := json.Unmarshal(frame, &envelope); err != nil {
			p.handleProcessExit(proc, fmt.Errorf("%w: malformed frame: %v", ErrProcessProtocol, err))
			return
		}
		p.dispatch(proc, envelope)
	}
}

// readFrame reads one newline delimited frame, refusing anything larger than
// limit.
func readFrame(reader *bufio.Reader, limit int) ([]byte, error) {
	buffer := make([]byte, 0, 1024)
	for {
		chunk, err := reader.ReadSlice('\n')
		buffer = append(buffer, chunk...)
		if len(buffer) > limit {
			return nil, fmt.Errorf("%w: frame exceeds %d bytes", ErrProcessProtocol, limit)
		}
		if err == nil {
			return buffer, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buffer, err
	}
}

// dispatch routes one inbound envelope: responses go to their waiter, plugin
// requests get a method-not-found answer, notifications are ignored.
func (p *processRuntime) dispatch(proc *pluginProcess, envelope rpcEnvelope) {
	if envelope.Method != "" {
		if len(envelope.ID) > 0 {
			frame, err := json.Marshal(rpcEnvelope{
				JSONRPC: "2.0",
				ID:      envelope.ID,
				Error:   &rpcError{Code: -32601, Message: "method not found"},
			})
			if err == nil {
				_ = proc.write(append(frame, '\n'))
			}
		}
		return
	}
	id, ok := parseRPCID(envelope.ID)
	if !ok {
		return
	}
	p.pendingMu.Lock()
	waiter := p.pending[id]
	delete(p.pending, id)
	p.pendingMu.Unlock()
	if waiter != nil {
		waiter <- envelope
	}
}

// parseRPCID decodes the numeric request id the host assigns.
func parseRPCID(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var id int64
	if err := json.Unmarshal(raw, &id); err != nil {
		return 0, false
	}
	return id, true
}

// detach removes proc from the supervisor without reporting a crash. Callers
// must hold p.mu.
func (p *processRuntime) detach(proc *pluginProcess) {
	if p.proc == proc {
		p.proc = nil
	}
}

// handleProcessExit records an unexpected exit, fails every pending request,
// and publishes a crash audit event.
func (p *processRuntime) handleProcessExit(proc *pluginProcess, cause error) {
	p.mu.Lock()
	if p.proc != proc {
		p.mu.Unlock()
		proc.stop(p.limits.RestartBackoff)
		return
	}
	p.proc = nil
	closing := p.closed
	if closing {
		p.state = processStopped
	} else {
		p.state = processCrashed
	}
	p.pendingMu.Lock()
	pending := p.pending
	p.pending = make(map[int64]chan rpcEnvelope)
	p.pendingMu.Unlock()
	p.mu.Unlock()

	proc.stop(p.limits.RestartBackoff)
	for id, waiter := range pending {
		envelope := rpcEnvelope{
			ID:    json.RawMessage(strconv.FormatInt(id, 10)),
			Error: &rpcError{Code: -32000, Message: "plugin process exited"},
		}
		select {
		case waiter <- envelope:
		default:
		}
	}
	if closing || p.auditor == nil {
		return
	}
	reason := "plugin process exited"
	if cause != nil {
		reason = cause.Error()
	}
	_ = p.auditor.Emit(context.Background(), EventPluginRuntimeCrash, crashPayload{
		PluginID: p.pluginID,
		Reason:   reason,
		Stderr:   proc.stderr.String(),
		At:       time.Now().UTC().Format(time.RFC3339Nano),
	})
}

// request sends one JSON-RPC request and waits for its response.
func (p *processRuntime) request(ctx context.Context, proc *pluginProcess, method string, params any, out any) error {
	encodedParams, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("plugins: encoding %s params: %w", method, err)
	}
	p.pendingMu.Lock()
	p.nextID++
	id := p.nextID
	waiter := make(chan rpcEnvelope, 1)
	p.pending[id] = waiter
	p.pendingMu.Unlock()
	defer func() {
		p.pendingMu.Lock()
		delete(p.pending, id)
		p.pendingMu.Unlock()
	}()

	frame, err := json.Marshal(rpcEnvelope{
		JSONRPC: "2.0",
		ID:      json.RawMessage(strconv.FormatInt(id, 10)),
		Method:  method,
		Params:  encodedParams,
	})
	if err != nil {
		return fmt.Errorf("plugins: encoding %s request: %w", method, err)
	}
	if len(frame) > p.limits.MaxMessageBytes {
		return fmt.Errorf("%w: %s request is larger than %d bytes", ErrProcessProtocol, method, p.limits.MaxMessageBytes)
	}
	if err := proc.write(append(frame, '\n')); err != nil {
		return fmt.Errorf("%w: sending %s: %v", ErrProcessProtocol, method, err)
	}
	select {
	case <-ctx.Done():
		return fmt.Errorf("%w: %s: %v", ErrRuntimeTimeout, p.pluginID, ctx.Err())
	case envelope := <-waiter:
		if envelope.Error != nil {
			return envelope.Error
		}
		if out == nil || len(envelope.Result) == 0 {
			return nil
		}
		if err := json.Unmarshal(envelope.Result, out); err != nil {
			return fmt.Errorf("%w: decoding %s result: %v", ErrProcessProtocol, method, err)
		}
		return nil
	}
}

// acquire returns a running process, restarting a crashed one with exponential
// backoff inside the configured restart budget.
func (p *processRuntime) acquire(ctx context.Context) (*pluginProcess, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, fmt.Errorf("%w: plugin %s is closed", ErrRuntimeUnavailable, p.pluginID)
	}
	if p.proc != nil {
		return p.proc, nil
	}
	if p.state == processFailed {
		return nil, fmt.Errorf("%w: plugin %s failed to start", ErrRuntimeUnavailable, p.pluginID)
	}
	if p.state == processCrashed {
		if p.restarts >= p.limits.MaxRestarts {
			p.state = processFailed
			return nil, fmt.Errorf("%w: plugin %s exceeded %d restarts", ErrRuntimeUnavailable, p.pluginID, p.limits.MaxRestarts)
		}
		delay := p.backoffFor(p.restarts)
		p.restarts++
		p.state = processStopped
		if p.auditor != nil {
			_ = p.auditor.Emit(ctx, EventPluginRuntimeRestart, restartPayload{
				PluginID: p.pluginID,
				Attempt:  p.restarts,
				Backoff:  delay.String(),
				At:       time.Now().UTC().Format(time.RFC3339Nano),
			})
		}
		timer := time.NewTimer(delay)
		defer timer.Stop()
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			p.mu.Lock()
			return nil, ctx.Err()
		case <-timer.C:
		}
		p.mu.Lock()
		if p.closed {
			return nil, fmt.Errorf("%w: plugin %s is closed", ErrRuntimeUnavailable, p.pluginID)
		}
		if p.proc != nil {
			return p.proc, nil
		}
	}
	if err := p.startLocked(ctx); err != nil {
		return nil, err
	}
	if p.proc == nil {
		return nil, fmt.Errorf("%w: plugin %s failed to stay running", ErrRuntimeUnavailable, p.pluginID)
	}
	return p.proc, nil
}

// backoffFor returns the restart delay for one attempt: the base backoff
// doubled per attempt, capped by MaxBackoff.
func (p *processRuntime) backoffFor(attempt int) time.Duration {
	delay := p.limits.RestartBackoff
	for i := 0; i < attempt; i++ {
		delay *= 2
		if delay >= p.limits.MaxBackoff {
			return p.limits.MaxBackoff
		}
	}
	if delay > p.limits.MaxBackoff {
		return p.limits.MaxBackoff
	}
	return delay
}

// Invoke sends one entry point call to the plugin process.
func (p *processRuntime) Invoke(ctx context.Context, invocation Invocation) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	proc, err := p.acquire(ctx)
	if err != nil {
		return nil, err
	}
	method, params, err := p.invocationRequest(invocation)
	if err != nil {
		return nil, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, p.limits.RequestTimeout)
	defer cancel()
	var result json.RawMessage
	if err := p.request(requestCtx, proc, method, params, &result); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

// invocationRequest maps an invocation onto a JSON-RPC method and body.
func (p *processRuntime) invocationRequest(invocation Invocation) (string, any, error) {
	switch invocation.Kind {
	case InvocationCommand:
		return rpcMethodCommand, commandParams{Command: invocation.Name, Payload: invocation.Payload}, nil
	case InvocationEvent:
		return rpcMethodEvent, eventParams{Handler: invocation.Name, Payload: invocation.Payload}, nil
	case InvocationSurface:
		return rpcMethodSurface, surfaceParams{Surface: invocation.Name, Payload: invocation.Payload}, nil
	default:
		return "", nil, fmt.Errorf("%w: unknown invocation kind %q", ErrHandlerNotFound, invocation.Kind)
	}
}

// Close stops the plugin process and releases every resource. Later calls fail
// with ErrRuntimeUnavailable.
func (p *processRuntime) Close(ctx context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	proc := p.proc
	p.proc = nil
	p.state = processStopped
	p.pendingMu.Lock()
	pending := p.pending
	p.pending = make(map[int64]chan rpcEnvelope)
	p.pendingMu.Unlock()
	p.mu.Unlock()

	for id, waiter := range pending {
		envelope := rpcEnvelope{
			ID:    json.RawMessage(strconv.FormatInt(id, 10)),
			Error: &rpcError{Code: -32000, Message: "plugin runtime closed"},
		}
		select {
		case waiter <- envelope:
		default:
		}
	}
	if proc != nil {
		proc.stop(p.limits.RestartBackoff)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}
