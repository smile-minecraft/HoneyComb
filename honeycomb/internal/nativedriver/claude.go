package nativedriver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// EventKind classifies one normalized native driver event.
type EventKind string

const (
	// EventSystem is the session announcement of the agent.
	EventSystem EventKind = "system"
	// EventText is one text chunk of the agent answer.
	EventText EventKind = "text"
	// EventToolUse reports a tool call the agent started.
	EventToolUse EventKind = "tool_use"
	// EventToolResult reports the answer of a tool call.
	EventToolResult EventKind = "tool_result"
	// EventResult closes a turn.
	EventResult EventKind = "result"
	// EventError reports a failure of the agent or the driver.
	EventError EventKind = "error"
)

// Event is one normalized event a native driver produces for a turn.
type Event struct {
	Kind       EventKind
	Text       string
	ToolName   string
	SessionID  string
	StopReason string
	Subtype    string
}

// ErrDisconnected reports that the driver process ended while a call was
// waiting for its answer. A caller may rebuild the process and retry.
var ErrDisconnected = errors.New("nativedriver: driver disconnected")

// ClaudeOptions configure the Claude Code stream-json driver.
type ClaudeOptions struct {
	// Executable is the resolved claude CLI.
	Executable Executable
	// Dir is the working directory of the agent.
	Dir string
	// Env is the complete process environment; nil inherits the host.
	Env []string
	// Model selects the model of the session when set.
	Model string
}

// ClaudeDriver drives the claude CLI over its stream-json mode: user turns are
// JSON lines on stdin, agent output is JSON lines on stdout.
type ClaudeDriver struct {
	opts ClaudeOptions

	mu        sync.Mutex
	proc      *Process
	sessionID string
	events    chan Event
	closed    bool
	turnMu    sync.Mutex
}

// NewClaude builds a driver for the claude CLI.
func NewClaude(opts ClaudeOptions) *ClaudeDriver {
	return &ClaudeDriver{opts: opts, events: make(chan Event, 64)}
}

// SessionID returns the session id the CLI announced.
func (d *ClaudeDriver) SessionID() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sessionID
}

// ClaudeArgs returns the arguments the driver starts claude with.
func ClaudeArgs(model, resume string) []string {
	args := []string{"-p", "--output-format", "stream-json", "--input-format", "stream-json", "--verbose"}
	if model != "" {
		args = append(args, "--model", model)
	}
	if resume != "" {
		args = append(args, "--resume", resume)
	}
	return args
}

// Start launches the claude process when it is not running.
func (d *ClaudeDriver) Start(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.startLocked(ctx)
}

func (d *ClaudeDriver) startLocked(ctx context.Context) error {
	if d.closed {
		return ErrProcessClosed
	}
	if d.proc != nil {
		select {
		case <-d.proc.Done():
			d.proc = nil
		default:
			return nil
		}
	}
	if strings.TrimSpace(d.opts.Executable.Path) == "" {
		return ErrExecutableNotFound
	}
	proc, err := startProcess(ctx, d.opts.Executable, ClaudeArgs(d.opts.Model, d.sessionID), d.opts.Dir, d.opts.Env)
	if err != nil {
		return err
	}
	d.proc = proc
	go d.readLoop(proc)
	return nil
}

func (d *ClaudeDriver) readLoop(proc *Process) {
	for line := range proc.Lines() {
		for _, event := range parseClaudeLine(line) {
			if event.Kind == EventSystem && event.SessionID != "" {
				d.mu.Lock()
				d.sessionID = event.SessionID
				d.mu.Unlock()
			}
			if event.SessionID == "" {
				event.SessionID = d.SessionID()
			}
			d.events <- event
		}
	}
}

// Prompt sends one user turn and collects every event up to the result.
func (d *ClaudeDriver) Prompt(ctx context.Context, text string) ([]Event, error) {
	d.turnMu.Lock()
	defer d.turnMu.Unlock()
	if err := d.Start(ctx); err != nil {
		return nil, err
	}
	d.mu.Lock()
	proc := d.proc
	d.mu.Unlock()
	if proc == nil {
		return nil, ErrDisconnected
	}
	payload, err := json.Marshal(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": text}},
		},
	})
	if err != nil {
		return nil, err
	}
	if err := proc.WriteLine(string(payload)); err != nil {
		d.dropProcess(proc)
		return nil, fmt.Errorf("%w: %v", ErrDisconnected, err)
	}
	var events []Event
	for {
		select {
		case <-ctx.Done():
			return events, ctx.Err()
		case <-proc.Done():
			d.dropProcess(proc)
			return events, ErrDisconnected
		case event := <-d.events:
			events = append(events, event)
			switch event.Kind {
			case EventResult:
				return events, nil
			case EventError:
				return events, errors.New(event.Text)
			}
		}
	}
}

func (d *ClaudeDriver) dropProcess(proc *Process) {
	d.mu.Lock()
	if d.proc == proc {
		d.proc = nil
	}
	d.mu.Unlock()
}

// Close ends the claude process and its process group.
func (d *ClaudeDriver) Close() error {
	d.mu.Lock()
	d.closed = true
	proc := d.proc
	d.proc = nil
	d.mu.Unlock()
	if proc != nil {
		return proc.Close()
	}
	return nil
}

// parseClaudeLine normalizes one stream-json line of the claude CLI.
func parseClaudeLine(line string) []Event {
	var envelope struct {
		Type      string `json:"type"`
		Subtype   string `json:"subtype"`
		SessionID string `json:"session_id"`
		Result    string `json:"result"`
		IsError   bool   `json:"is_error"`
		Message   struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(line), &envelope); err != nil {
		return nil
	}
	switch envelope.Type {
	case "system":
		return []Event{{Kind: EventSystem, Subtype: envelope.Subtype, SessionID: envelope.SessionID}}
	case "assistant", "user":
		return parseClaudeContent(envelope.SessionID, envelope.Message.Content)
	case "result":
		if envelope.IsError {
			return []Event{{Kind: EventError, Text: envelope.Result, Subtype: envelope.Subtype, SessionID: envelope.SessionID}}
		}
		return []Event{{Kind: EventResult, Text: envelope.Result, Subtype: envelope.Subtype, SessionID: envelope.SessionID, StopReason: envelope.Subtype}}
	case "error":
		return []Event{{Kind: EventError, Text: envelope.Result, SessionID: envelope.SessionID}}
	default:
		return nil
	}
}

func parseClaudeContent(sessionID string, raw json.RawMessage) []Event {
	if len(raw) == 0 {
		return nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return []Event{{Kind: EventText, Text: text, SessionID: sessionID}}
	}
	var blocks []struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Name    string          `json:"name"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil
	}
	var events []Event
	for _, block := range blocks {
		switch block.Type {
		case "text":
			if block.Text != "" {
				events = append(events, Event{Kind: EventText, Text: block.Text, SessionID: sessionID})
			}
		case "tool_use":
			events = append(events, Event{Kind: EventToolUse, ToolName: block.Name, SessionID: sessionID})
		case "tool_result":
			events = append(events, Event{Kind: EventToolResult, Text: string(block.Content), SessionID: sessionID})
		}
	}
	return events
}
