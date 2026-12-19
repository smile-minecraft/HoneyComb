package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"sync"
)

// stdioTransport exchanges newline-delimited JSON-RPC 2.0 messages over one
// io.ReadWriteCloser. It serves both a child process stdio pair and the
// in-memory pipes used by tests.
//
// A single reader goroutine decodes messages and hands each response to the
// Call that is waiting for its id, so concurrent Call invocations share one
// stream safely.
type stdioTransport struct {
	rw              io.ReadWriteCloser
	maxMessageBytes int

	writeMu sync.Mutex

	mu      sync.Mutex
	pending map[int64]chan rpcMessage
	nextID  int64
	closed  bool
	err     error

	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
	readers   sync.WaitGroup
}

// newStdioTransport starts the reader goroutine of rw.
func newStdioTransport(rw io.ReadWriteCloser, maxMessageBytes int) (*stdioTransport, error) {
	if rw == nil {
		return nil, fmt.Errorf("%w: stdio stream must not be nil", ErrInvalidConfig)
	}
	if maxMessageBytes <= 0 {
		maxMessageBytes = DefaultMaxMessageBytes
	}
	transport := &stdioTransport{
		rw:              rw,
		maxMessageBytes: maxMessageBytes,
		pending:         make(map[int64]chan rpcMessage),
		done:            make(chan struct{}),
	}
	transport.readers.Add(1)
	go transport.readLoop()
	return transport, nil
}

// readLoop decodes every message the server sends until the stream ends.
func (t *stdioTransport) readLoop() {
	defer t.readers.Done()
	scanner := bufio.NewScanner(t.rw)
	scanner.Buffer(make([]byte, 0, 64*1024), t.maxMessageBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if !t.handleMessage(line) {
			return
		}
	}
	if err := scanner.Err(); err != nil {
		t.fail(fmt.Errorf("mcpclient: read stdio stream: %w", err))
		return
	}
	t.fail(ErrTransportClosed)
}

// handleMessage dispatches one decoded message and reports whether the reader
// should keep going.
func (t *stdioTransport) handleMessage(data []byte) bool {
	var msg rpcMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		t.fail(fmt.Errorf("%w: decode stdio message: %v", ErrProtocol, err))
		return false
	}
	if msg.Method != "" {
		// A server initiated request or notification.
		t.handleServerMessage(msg)
		return true
	}
	id, ok := decodeID(msg.ID)
	if !ok {
		t.fail(fmt.Errorf("%w: stdio response carries no usable id", ErrProtocol))
		return false
	}
	t.mu.Lock()
	ch, found := t.pending[id]
	if found {
		delete(t.pending, id)
	}
	t.mu.Unlock()
	if !found {
		// The call was cancelled or timed out before the response arrived.
		return true
	}
	select {
	case ch <- msg:
	default:
	}
	return true
}

// handleServerMessage answers a server initiated request. WorkBee does not
// serve sampling, roots or elicitation, so only ping succeeds and every other
// method is rejected with method-not-found.
func (t *stdioTransport) handleServerMessage(msg rpcMessage) {
	if len(bytes.TrimSpace(msg.ID)) == 0 {
		return
	}
	reply := rpcMessage{JSONRPC: jsonrpcVersion, ID: msg.ID}
	if msg.Method == "ping" {
		reply.Result = json.RawMessage("{}")
	} else {
		reply.Error = &rpcError{
			Code:    CodeMethodNotFound,
			Message: "workbee mcp client does not implement " + msg.Method,
		}
	}
	payload, err := json.Marshal(reply)
	if err != nil {
		t.fail(fmt.Errorf("%w: encode reply: %v", ErrProtocol, err))
		return
	}
	_ = t.writeLine(payload)
}

// Call implements Transport.
func (t *stdioTransport) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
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
	ch := make(chan rpcMessage, 1)
	t.mu.Lock()
	if t.closed {
		closedErr := t.err
		t.mu.Unlock()
		if closedErr == nil {
			closedErr = ErrTransportClosed
		}
		return nil, closedErr
	}
	t.pending[id] = ch
	t.mu.Unlock()

	if err := t.writeLine(payload); err != nil {
		t.dropPending(id)
		return nil, err
	}

	select {
	case <-ctx.Done():
		t.dropPending(id)
		return nil, ctx.Err()
	case msg, ok := <-ch:
		if !ok {
			t.mu.Lock()
			closedErr := t.err
			t.mu.Unlock()
			if closedErr == nil {
				closedErr = ErrTransportClosed
			}
			return nil, closedErr
		}
		return responseResult(method, msg)
	}
}

// Notify implements Transport.
func (t *stdioTransport) Notify(ctx context.Context, method string, params json.RawMessage) error {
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
	return t.writeLine(payload)
}

// Close implements Transport. It closes the underlying stream, wakes every
// pending call, and waits for the reader goroutine to exit.
func (t *stdioTransport) Close() error {
	t.closeOnce.Do(func() {
		t.closeErr = t.rw.Close()
		t.fail(ErrTransportClosed)
	})
	t.readers.Wait()
	return t.closeErr
}

// writeLine writes one JSON encoded message followed by a newline.
func (t *stdioTransport) writeLine(payload []byte) error {
	line := make([]byte, 0, len(payload)+1)
	line = append(line, payload...)
	line = append(line, 10)

	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	t.mu.Lock()
	closed, closedErr := t.closed, t.err
	t.mu.Unlock()
	if closed {
		if closedErr != nil {
			return closedErr
		}
		return ErrTransportClosed
	}
	if _, err := t.rw.Write(line); err != nil {
		wrapped := fmt.Errorf("mcpclient: write stdio stream: %w", err)
		t.fail(wrapped)
		return wrapped
	}
	return nil
}

// fail records the first transport failure and wakes every pending call. It is
// safe to call from the reader goroutine and from Close at the same time: the
// closed transition, the pending hand-off and the done shutdown all happen once
// under t.mu, so no caller can observe a half torn down state.
func (t *stdioTransport) fail(err error) {
	if err == nil {
		err = ErrTransportClosed
	}
	t.mu.Lock()
	if t.err == nil {
		t.err = err
	}
	first := !t.closed
	t.closed = true
	pending := t.pending
	t.pending = make(map[int64]chan rpcMessage)
	if first {
		// Closing a channel never blocks, so the done shutdown belongs to the
		// same locked state transition that flips t.closed.
		close(t.done)
	}
	t.mu.Unlock()

	for _, ch := range pending {
		close(ch)
	}
}

// dropPending forgets the waiter of one request id.
func (t *stdioTransport) dropPending(id int64) {
	t.mu.Lock()
	delete(t.pending, id)
	t.mu.Unlock()
}

// nextRequestID allocates the next positive JSON-RPC request id.
func (t *stdioTransport) nextRequestID() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextID++
	return t.nextID
}

// processStream bundles a child process stdio pair with its lifecycle so that
// closing the stream terminates the process and reaps it.
type processStream struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	once   sync.Once
	err    error
}

// Read implements io.Reader over the child process stdout.
func (p *processStream) Read(b []byte) (int, error) { return p.stdout.Read(b) }

// Write implements io.Writer over the child process stdin.
func (p *processStream) Write(b []byte) (int, error) { return p.stdin.Write(b) }

// Close terminates the child process and waits for it to exit.
func (p *processStream) Close() error {
	p.once.Do(func() {
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if p.stdout != nil {
			_ = p.stdout.Close()
		}
		if p.cmd != nil && p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		if p.cmd != nil {
			// The kill above is intentional, so a non-zero wait status is fine.
			_ = p.cmd.Wait()
		}
		p.err = nil
	})
	return p.err
}

// newProcessStream starts command with args and layers env over the process
// environment. stderr receives the server diagnostics, or io.Discard when nil.
func newProcessStream(command string, args []string, env map[string]string, stderr io.Writer) (*processStream, error) {
	cmd, err := newExecCmd(command, args, env)
	if err != nil {
		return nil, err
	}
	if stderr != nil {
		cmd.Stderr = stderr
	} else {
		cmd.Stderr = io.Discard
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("%w: open server stdin: %v", ErrInvalidConfig, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("%w: open server stdout: %v", ErrInvalidConfig, err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("%w: start %q: %v", ErrInvalidConfig, command, err)
	}
	return &processStream{cmd: cmd, stdin: stdin, stdout: stdout}, nil
}
