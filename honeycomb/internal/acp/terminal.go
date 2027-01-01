package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

// AuthMethod is one sign-in method an agent announced in initialize. The ACP
// terminal auth specification carries the command a client may run in a
// terminal under _meta.terminal-auth.
type AuthMethod struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Meta        json.RawMessage `json:"_meta,omitempty"`
}

// TerminalAuth is the terminal-auth metadata of an auth method: the command
// and arguments the client runs in a terminal to sign the agent in.
type TerminalAuth struct {
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
}

// TerminalAuth returns the terminal-auth metadata of the method, or nil when
// the method is not a terminal auth method.
func (m AuthMethod) TerminalAuth() *TerminalAuth {
	if len(m.Meta) == 0 {
		return nil
	}
	var meta struct {
		TerminalAuth *TerminalAuth `json:"terminal-auth"`
	}
	if err := json.Unmarshal(m.Meta, &meta); err != nil || meta.TerminalAuth == nil {
		return nil
	}
	if meta.TerminalAuth.Command == "" {
		return nil
	}
	return meta.TerminalAuth
}

// terminal is one command an agent asked the host to run in a terminal.
type terminal struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	buffer   *limitedBuffer
	exitCode *int
	done     chan struct{}
}

type limitedBuffer struct {
	mu        sync.Mutex
	data      []byte
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		b.limit = 1 << 20
	}
	room := b.limit - len(b.data)
	if room <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > room {
		b.data = append(b.data, p[:room]...)
		b.truncated = true
		return len(p), nil
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *limitedBuffer) snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data), b.truncated
}

type terminalManager struct {
	mu        sync.Mutex
	seq       int64
	terminals map[string]*terminal
}

func newTerminalManager() *terminalManager {
	return &terminalManager{terminals: map[string]*terminal{}}
}

func (m *terminalManager) create(params json.RawMessage) (any, error) {
	var p struct {
		SessionID string   `json:"sessionId"`
		Command   string   `json:"command"`
		Args      []string `json:"args"`
		Env       []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"env"`
		Cwd             string `json:"cwd"`
		OutputByteLimit int    `json:"outputByteLimit"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if p.Command == "" {
		return nil, errors.New("terminal/create: command is required")
	}
	cmd := exec.Command(p.Command, p.Args...)
	cmd.Dir = p.Cwd
	env := os.Environ()
	for _, entry := range p.Env {
		env = append(env, entry.Name+"="+entry.Value)
	}
	cmd.Env = env
	ownGroup(cmd)
	buf := &limitedBuffer{limit: p.OutputByteLimit}
	cmd.Stdout = buf
	cmd.Stderr = buf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	t := &terminal{cmd: cmd, buffer: buf, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		code := 0
		if err != nil {
			code = -1
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			}
		}
		t.mu.Lock()
		t.exitCode = &code
		t.mu.Unlock()
		close(t.done)
	}()
	m.mu.Lock()
	m.seq++
	id := fmt.Sprintf("term-%d", m.seq)
	m.terminals[id] = t
	m.mu.Unlock()
	return map[string]any{"terminalId": id}, nil
}

func (m *terminalManager) lookup(params json.RawMessage) (*terminal, string, error) {
	var p struct {
		TerminalID string `json:"terminalId"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, "", err
	}
	m.mu.Lock()
	t := m.terminals[p.TerminalID]
	m.mu.Unlock()
	if t == nil {
		return nil, p.TerminalID, fmt.Errorf("unknown terminal %q", p.TerminalID)
	}
	return t, p.TerminalID, nil
}

func (m *terminalManager) output(params json.RawMessage) (any, error) {
	t, _, err := m.lookup(params)
	if err != nil {
		return nil, err
	}
	output, truncated := t.buffer.snapshot()
	result := map[string]any{"output": output, "truncated": truncated}
	t.mu.Lock()
	code := t.exitCode
	t.mu.Unlock()
	if code != nil {
		result["exitStatus"] = map[string]any{"exitCode": *code}
	}
	return result, nil
}

func (m *terminalManager) waitForExit(ctx context.Context, params json.RawMessage) (any, error) {
	t, _, err := m.lookup(params)
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.done:
	}
	t.mu.Lock()
	code := 0
	if t.exitCode != nil {
		code = *t.exitCode
	}
	t.mu.Unlock()
	return map[string]any{"exitCode": code}, nil
}

func (m *terminalManager) kill(params json.RawMessage) (any, error) {
	t, _, err := m.lookup(params)
	if err != nil {
		return nil, err
	}
	if t.cmd.Process != nil {
		_ = killGroup(t.cmd.Process)
	}
	return map[string]any{}, nil
}

func (m *terminalManager) release(params json.RawMessage) (any, error) {
	t, id, err := m.lookup(params)
	if err != nil {
		return nil, err
	}
	if t.cmd.Process != nil {
		_ = killGroup(t.cmd.Process)
	}
	m.mu.Lock()
	delete(m.terminals, id)
	m.mu.Unlock()
	return map[string]any{}, nil
}

// close ends every terminal the agent opened.
func (m *terminalManager) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.terminals {
		if t.cmd.Process != nil {
			_ = killGroup(t.cmd.Process)
		}
	}
	m.terminals = map[string]*terminal{}
}

// waitForTerminalExit waits for a command started by AuthenticateTerminal.
func waitForTerminalExit(ctx context.Context, cmd *exec.Cmd, out *bytes.Buffer) (int, error) {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-ctx.Done():
		if cmd.Process != nil {
			_ = killGroup(cmd.Process)
		}
		return -1, ctx.Err()
	case err := <-done:
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				return exitErr.ExitCode(), fmt.Errorf("terminal auth exited with %d: %s", exitErr.ExitCode(), out.String())
			}
			return -1, err
		}
		return 0, nil
	}
}

var _ = time.Second
