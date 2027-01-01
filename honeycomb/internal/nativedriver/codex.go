package nativedriver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// CodexOptions configure the codex app-server driver.
type CodexOptions struct {
	// Executable is the resolved codex CLI.
	Executable Executable
	// Dir is the working directory of the agent.
	Dir string
	// Env is the complete process environment; nil inherits the host.
	Env []string
	// Model selects the model of a turn when set.
	Model string
}

// CodexRateWindow is one rolling window of the Codex rate limits.
type CodexRateWindow struct {
	UsedPercent        *float64 `json:"usedPercent"`
	WindowDurationMins *float64 `json:"windowDurationMins"`
	ResetsAt           *int64   `json:"resetsAt"`
}

// CodexRateLimits is the account rate limit snapshot Codex app-server reports.
type CodexRateLimits struct {
	Primary   *CodexRateWindow `json:"primary"`
	Secondary *CodexRateWindow `json:"secondary"`
	PlanType  string           `json:"planType"`
}

type codexReply struct {
	result json.RawMessage
	err    error
}

type codexNotification struct {
	method string
	params json.RawMessage
}

// CodexDriver drives codex app-server over JSON-RPC on stdio. Codex app-server
// omits the jsonrpc field on every message, so requests and responses carry
// only id, method and params or result.
type CodexDriver struct {
	opts CodexOptions

	mu              sync.Mutex
	proc            *Process
	initializedProc *Process
	nextID          int64
	pending         map[int64]chan codexReply
	notes           chan codexNotification
	threadID        string
	turnID          string
	rateLimits      *CodexRateLimits
	generations     int
	closed          bool
	writeMu         sync.Mutex
	promptMu        sync.Mutex
}

// NewCodex builds a driver for the codex CLI.
func NewCodex(opts CodexOptions) *CodexDriver {
	return &CodexDriver{opts: opts, pending: map[int64]chan codexReply{}, notes: make(chan codexNotification, 256)}
}

// Generations reports how many codex app-server processes the driver started,
// which shows a reconnect rebuilt the process.
func (d *CodexDriver) Generations() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.generations
}

// ThreadID returns the thread the driver started or resumed.
func (d *CodexDriver) ThreadID() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.threadID
}

// Start launches codex app-server when it is not running.
func (d *CodexDriver) Start(ctx context.Context) error {
	return d.ensure(ctx)
}

func (d *CodexDriver) ensure(ctx context.Context) error {
	for attempt := 0; attempt < 3; attempt++ {
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			return ErrProcessClosed
		}
		proc := d.proc
		if proc != nil {
			select {
			case <-proc.Done():
				proc = nil
				d.proc = nil
				d.initializedProc = nil
			default:
			}
		}
		if proc == nil {
			if strings.TrimSpace(d.opts.Executable.Path) == "" {
				d.mu.Unlock()
				return ErrExecutableNotFound
			}
			started, err := startProcess(ctx, d.opts.Executable, CodexArgs(), d.opts.Dir, d.opts.Env)
			if err != nil {
				d.mu.Unlock()
				return err
			}
			d.proc = started
			d.generations++
			d.initializedProc = nil
			proc = started
			go d.readLoop(started)
		}
		if d.initializedProc == proc {
			d.mu.Unlock()
			return nil
		}
		d.mu.Unlock()
		err := d.handshake(ctx, proc)
		if err == nil {
			d.mu.Lock()
			if d.proc == proc {
				d.initializedProc = proc
			}
			d.mu.Unlock()
			return nil
		}
		d.invalidate(proc)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt == 2 {
			return err
		}
	}
	return ErrDisconnected
}

// CodexArgs returns the arguments the driver starts codex with.
func CodexArgs() []string {
	return []string{"app-server"}
}

func (d *CodexDriver) handshake(ctx context.Context, proc *Process) error {
	initParams := map[string]any{
		"clientInfo":   map[string]any{"name": "honeycomb", "version": "1"},
		"capabilities": map[string]any{},
	}
	if err := d.requestRaw(ctx, proc, "initialize", initParams, nil); err != nil {
		return err
	}
	if err := d.notify(proc, "initialized", map[string]any{}); err != nil {
		return err
	}
	d.mu.Lock()
	threadID := d.threadID
	model := d.opts.Model
	d.mu.Unlock()
	if threadID != "" {
		if err := d.requestRaw(ctx, proc, "thread/resume", map[string]any{"threadId": threadID}, nil); err == nil {
			return nil
		}
	}
	params := map[string]any{}
	if model != "" {
		params["model"] = model
	}
	var result struct {
		ThreadID string `json:"threadId"`
		Thread   struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := d.requestRaw(ctx, proc, "thread/start", params, &result); err != nil {
		return err
	}
	id := result.ThreadID
	if id == "" {
		id = result.Thread.ID
	}
	if id == "" {
		return errors.New("nativedriver: codex thread/start returned no thread id")
	}
	d.mu.Lock()
	d.threadID = id
	d.mu.Unlock()
	return nil
}

func (d *CodexDriver) notify(proc *Process, method string, params any) error {
	payload, err := json.Marshal(map[string]any{"method": method, "params": params})
	if err != nil {
		return err
	}
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	if err := proc.WriteLine(string(payload)); err != nil {
		return fmt.Errorf("%w: %v", ErrDisconnected, err)
	}
	return nil
}

func (d *CodexDriver) requestRaw(ctx context.Context, proc *Process, method string, params any, out any) error {
	d.mu.Lock()
	d.nextID++
	id := d.nextID
	ch := make(chan codexReply, 1)
	d.pending[id] = ch
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.pending, id)
		d.mu.Unlock()
	}()
	payload, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	d.writeMu.Lock()
	err = proc.WriteLine(string(payload))
	d.writeMu.Unlock()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDisconnected, err)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-proc.Done():
		return ErrDisconnected
	case reply := <-ch:
		if reply.err != nil {
			return reply.err
		}
		if out != nil && len(reply.result) > 0 && string(reply.result) != "null" {
			if err := json.Unmarshal(reply.result, out); err != nil {
				return fmt.Errorf("nativedriver: decoding %s result: %w", method, err)
			}
		}
		return nil
	}
}

func (d *CodexDriver) call(ctx context.Context, method string, params any, out any) error {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := d.ensure(ctx); err != nil {
			return err
		}
		d.mu.Lock()
		proc := d.proc
		d.mu.Unlock()
		if proc == nil {
			return ErrDisconnected
		}
		err := d.requestRaw(ctx, proc, method, params, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if !errors.Is(err, ErrDisconnected) {
			return err
		}
		d.invalidate(proc)
	}
	return lastErr
}

func (d *CodexDriver) invalidate(proc *Process) {
	d.mu.Lock()
	if d.proc == proc {
		d.proc = nil
		d.initializedProc = nil
	}
	d.mu.Unlock()
	if proc != nil {
		_ = proc.Close()
	}
}

func (d *CodexDriver) readLoop(proc *Process) {
	for line := range proc.Lines() {
		d.dispatch(proc, line)
	}
	d.mu.Lock()
	if d.proc == proc {
		d.proc = nil
		d.initializedProc = nil
	}
	for id, ch := range d.pending {
		select {
		case ch <- codexReply{err: ErrDisconnected}:
		default:
		}
		delete(d.pending, id)
	}
	d.mu.Unlock()
}

func (d *CodexDriver) dispatch(proc *Process, line string) {
	var envelope struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &envelope); err != nil {
		return
	}
	if len(envelope.ID) > 0 && envelope.Method == "" {
		id, err := strconv.ParseInt(strings.Trim(strings.TrimSpace(string(envelope.ID)), "\x22"), 10, 64)
		if err != nil {
			return
		}
		d.mu.Lock()
		ch := d.pending[id]
		d.mu.Unlock()
		if ch == nil {
			return
		}
		reply := codexReply{result: envelope.Result}
		if envelope.Error != nil {
			reply.err = fmt.Errorf("nativedriver: codex %d: %s", envelope.Error.Code, envelope.Error.Message)
		}
		select {
		case ch <- reply:
		default:
		}
		return
	}
	if envelope.Method == "account/rateLimits/updated" {
		if limits := parseCodexRateLimits(envelope.Params); limits != nil {
			d.mu.Lock()
			d.rateLimits = limits
			d.mu.Unlock()
		}
	}
	select {
	case d.notes <- codexNotification{method: envelope.Method, params: envelope.Params}:
	default:
	}
}

func parseCodexRateLimits(raw json.RawMessage) *CodexRateLimits {
	if len(raw) == 0 {
		return nil
	}
	var wrapped struct {
		RateLimits *CodexRateLimits `json:"rateLimits"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.RateLimits != nil {
		return wrapped.RateLimits
	}
	var direct CodexRateLimits
	if err := json.Unmarshal(raw, &direct); err != nil {
		return nil
	}
	if direct.Primary == nil && direct.Secondary == nil && direct.PlanType == "" {
		return nil
	}
	return &direct
}

// Prompt sends one turn and collects its normalized events up to completion.
func (d *CodexDriver) Prompt(ctx context.Context, text string) ([]Event, error) {
	d.promptMu.Lock()
	defer d.promptMu.Unlock()
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		events, err := d.promptOnce(ctx, text)
		if err == nil {
			return events, nil
		}
		lastErr = err
		if !errors.Is(err, ErrDisconnected) {
			return events, err
		}
	}
	return nil, lastErr
}

func (d *CodexDriver) promptOnce(ctx context.Context, text string) ([]Event, error) {
	if err := d.ensure(ctx); err != nil {
		return nil, err
	}
	d.mu.Lock()
	threadID := d.threadID
	model := d.opts.Model
	d.mu.Unlock()
	params := map[string]any{
		"threadId": threadID,
		"input":    []map[string]any{{"type": "text", "text": text}},
	}
	if model != "" {
		params["model"] = model
	}
	var started struct {
		TurnID string `json:"turnId"`
		Turn   struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := d.call(ctx, "turn/start", params, &started); err != nil {
		return nil, err
	}
	turnID := started.TurnID
	if turnID == "" {
		turnID = started.Turn.ID
	}
	d.mu.Lock()
	d.turnID = turnID
	d.mu.Unlock()
	if err := d.ensure(ctx); err != nil {
		return nil, err
	}
	d.mu.Lock()
	proc := d.proc
	d.mu.Unlock()
	if proc == nil {
		return nil, ErrDisconnected
	}
	var events []Event
	for {
		select {
		case <-ctx.Done():
			return events, ctx.Err()
		case <-proc.Done():
			return events, ErrDisconnected
		case note := <-d.notes:
			switch note.method {
			case "item/agentMessage/delta":
				var p struct {
					Delta string `json:"delta"`
				}
				if json.Unmarshal(note.params, &p) == nil && p.Delta != "" {
					events = append(events, Event{Kind: EventText, Text: p.Delta})
				}
			case "item/completed":
				var p struct {
					Item struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"item"`
				}
				if json.Unmarshal(note.params, &p) == nil && p.Item.Type == "agentMessage" && p.Item.Text != "" {
					last := ""
					if len(events) > 0 {
						last = events[len(events)-1].Text
					}
					if !strings.HasSuffix(last, p.Item.Text) {
						events = append(events, Event{Kind: EventText, Text: p.Item.Text})
					}
				}
			case "turn/completed":
				var p struct {
					Turn struct {
						Status string `json:"status"`
					} `json:"turn"`
				}
				_ = json.Unmarshal(note.params, &p)
				status := p.Turn.Status
				if status == "" {
					status = "completed"
				}
				events = append(events, Event{Kind: EventResult, StopReason: status})
				return events, nil
			case "turn/failed", "error":
				var p struct {
					Message string `json:"message"`
				}
				_ = json.Unmarshal(note.params, &p)
				text := p.Message
				if text == "" {
					text = string(note.params)
				}
				return events, errors.New(text)
			}
		}
	}
}

// RateLimits reads the Codex rate limits, from the latest update or a probe.
func (d *CodexDriver) RateLimits(ctx context.Context) (*CodexRateLimits, error) {
	d.mu.Lock()
	cached := d.rateLimits
	d.mu.Unlock()
	if cached != nil {
		return cached, nil
	}
	var result json.RawMessage
	if err := d.call(ctx, "account/rateLimits/read", map[string]any{}, &result); err != nil {
		return nil, err
	}
	limits := parseCodexRateLimits(result)
	if limits == nil {
		return nil, errors.New("nativedriver: codex reported no rate limits")
	}
	d.mu.Lock()
	d.rateLimits = limits
	d.mu.Unlock()
	return limits, nil
}

// Interrupt stops the running turn.
func (d *CodexDriver) Interrupt(ctx context.Context) error {
	d.mu.Lock()
	threadID, turnID := d.threadID, d.turnID
	d.mu.Unlock()
	if threadID == "" || turnID == "" {
		return nil
	}
	return d.call(ctx, "turn/interrupt", map[string]any{"threadId": threadID, "turnId": turnID}, nil)
}

// Close ends codex app-server and its process group.
func (d *CodexDriver) Close() error {
	d.mu.Lock()
	d.closed = true
	proc := d.proc
	d.proc = nil
	d.initializedProc = nil
	d.mu.Unlock()
	if proc != nil {
		return proc.Close()
	}
	return nil
}
