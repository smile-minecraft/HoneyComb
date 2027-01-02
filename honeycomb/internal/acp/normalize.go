package acp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ErrNormalize reports a malformed raw event or an event that cannot be
// translated into a valid protocol.AgentStreamEvent.
var ErrNormalize = errors.New("acp: cannot normalize event")

// ErrAggregate reports an event or status that cannot be folded into a turn
// work group.
var ErrAggregate = errors.New("acp: cannot aggregate turn work group")

// Step kinds recorded inside a collapsed turn work group.
const (
	stepKindText       = "text"
	stepKindThinking   = "thinking"
	stepKindToolCall   = "tool_call"
	stepKindToolResult = "tool_result"
	stepKindFileChange = "file_change"
	stepKindPermission = "permission_request"
	stepKindSubagent   = "subagent_report"
	stepKindStatus     = "status"
	stepKindError      = "error"
)

// maxStepDetailRunes bounds the summary detail text kept on a single step.
const maxStepDetailRunes = 1024

// Structured payload caps for TurnWorkStep fields. Payloads larger than these
// limits are cut cleanly at a UTF-8 rune boundary with stepTruncatedMarker.
const (
	maxStepInputBytes    = 32 << 10
	maxStepOutputBytes   = 64 << 10
	maxStepDiffBytes     = 64 << 10
	maxStepThinkingBytes = 32 << 10
	stepTruncatedMarker  = "\n... (truncated)"
)

// defaultEventKinds is the provider independent vocabulary every normalizer
// understands. A provider's StreamingEventMap is consulted first, so providers
// can override any shared name.
var defaultEventKinds = map[string]protocol.AgentStreamEventKind{
	"text":                protocol.StreamEventText,
	"agent_message_chunk": protocol.StreamEventText,
	"agent_message":       protocol.StreamEventText,
	"message":             protocol.StreamEventText,
	"thinking":            protocol.StreamEventThinking,
	"agent_thought_chunk": protocol.StreamEventThinking,
	"reasoning":           protocol.StreamEventThinking,
	"tool_call":           protocol.StreamEventToolCall,
	"tool_use":            protocol.StreamEventToolCall,
	"tool_result":         protocol.StreamEventToolResult,
	"tool_call_update":    protocol.StreamEventToolResult,
	"file_change":         protocol.StreamEventFileChange,
	"permission_request":  protocol.StreamEventPermissionRequest,
	"subagent_report":     protocol.StreamEventSubagentReport,
	"status":              protocol.StreamEventStatus,
	"error":               protocol.StreamEventError,
}

// SubagentReport is the structured metadata carried by a subagent_report event.
// It travels inside AgentStreamEvent.ToolInput as a JSON envelope, which is the
// only structured slot the v0.1 protocol stream event offers.
type SubagentReport struct {
	RunID      string                 `json:"runId,omitempty"`
	WorkID     string                 `json:"workId,omitempty"`
	Role       string                 `json:"role,omitempty"`
	Model      string                 `json:"model,omitempty"`
	Title      string                 `json:"title,omitempty"`
	Verdict    protocol.ReviewVerdict `json:"verdict,omitempty"`
	Summary    string                 `json:"summary,omitempty"`
	BranchName string                 `json:"branchName,omitempty"`
	PRURL      string                 `json:"prUrl,omitempty"`
	DurationMs int64                  `json:"durationMs,omitempty"`
}

// RawEvent is one provider shaped stream event before normalization. Host
// adapters fill it from ACP session/update notifications; tests may build it
// directly.
type RawEvent struct {
	Type        string          `json:"type"`
	SessionID   string          `json:"sessionId,omitempty"`
	TurnID      string          `json:"turnId,omitempty"`
	WorkID      string          `json:"workId,omitempty"`
	Actor       string          `json:"actor,omitempty"`
	Model       string          `json:"model,omitempty"`
	Title       string          `json:"title,omitempty"`
	Text        string          `json:"text,omitempty"`
	ToolName    string          `json:"toolName,omitempty"`
	ToolCallID  string          `json:"toolCallId,omitempty"`
	ToolInput   json.RawMessage `json:"toolInput,omitempty"`
	ToolOutput  string          `json:"toolOutput,omitempty"`
	FilePath    string          `json:"filePath,omitempty"`
	DiffSummary string          `json:"diffSummary,omitempty"`
	Status      string          `json:"status,omitempty"`
	IsError     bool            `json:"isError,omitempty"`
	DurationMs  int64           `json:"durationMs,omitempty"`
	Subagent    *SubagentReport `json:"subagent,omitempty"`
	Timestamp   time.Time       `json:"timestamp,omitempty"`
}

// Normalizer translates provider raw events into standard protocol stream
// events. It is safe for concurrent use; sequence numbers are assigned per
// session in arrival order.
type Normalizer struct {
	caps ProviderCapabilities
	now  func() time.Time

	mu    sync.Mutex
	seqs  map[string]int64
	tools map[string]*sessionTools
}

// maxTrackedToolCalls bounds how many tool calls one session may keep in the
// enrichment memory. Agents finish their tool calls, so the bound is only a
// safety net against a runaway provider.
const maxTrackedToolCalls = 256

// toolCallInfo is what an agent said about one tool call. ACP agents announce
// the name, title, and target path once with the tool_call and then send bare
// tool_call_update frames that only carry the toolCallId.
type toolCallInfo struct {
	name     string
	title    string
	filePath string
}

// sessionTools keeps the tracked tool calls of one session in arrival order so
// the oldest entry can be evicted once the bound is reached.
type sessionTools struct {
	entries map[string]toolCallInfo
	order   []string
}

// NewNormalizer builds a normalizer for caps. A nil clock selects time.Now.
func NewNormalizer(caps ProviderCapabilities, now func() time.Time) *Normalizer {
	if now == nil {
		now = time.Now
	}
	return &Normalizer{
		caps:  caps.clone(),
		now:   now,
		seqs:  make(map[string]int64),
		tools: make(map[string]*sessionTools),
	}
}

// Normalize translates raw into a protocol.AgentStreamEvent. The second result
// is false when raw.Type maps to no standard kind and the event must be
// ignored. Errors wrap ErrNormalize.
func (n *Normalizer) Normalize(raw RawEvent) (protocol.AgentStreamEvent, bool, error) {
	kind, ok := n.caps.EventKind(raw.Type)
	if !ok {
		return protocol.AgentStreamEvent{}, false, nil
	}
	kind = toolUpdateKind(raw, kind)
	sessionID := strings.TrimSpace(raw.SessionID)
	if sessionID == "" {
		return protocol.AgentStreamEvent{}, false, fmt.Errorf("%w: session id is required for %q event", ErrNormalize, raw.Type)
	}
	raw = n.enrichToolCall(sessionID, raw, kind)
	timestamp := raw.Timestamp
	if timestamp.IsZero() {
		timestamp = n.now()
	}
	seq := n.nextSeq(sessionID)

	event := protocol.AgentStreamEvent{
		ID:          sessionID + "-" + strconv.FormatInt(seq, 10),
		SessionID:   sessionID,
		WorkID:      raw.WorkID,
		TurnID:      raw.TurnID,
		Seq:         seq,
		Kind:        kind,
		Actor:       raw.Actor,
		Model:       raw.Model,
		Title:       raw.Title,
		Text:        raw.Text,
		ToolName:    raw.ToolName,
		ToolCallID:  raw.ToolCallID,
		ToolOutput:  raw.ToolOutput,
		FilePath:    raw.FilePath,
		DiffSummary: raw.DiffSummary,
		IsError:     raw.IsError,
		DurationMs:  raw.DurationMs,
		Timestamp:   timestamp,
	}
	if len(raw.ToolInput) > 0 {
		event.ToolInput = append(json.RawMessage(nil), raw.ToolInput...)
	}
	if kind == protocol.StreamEventSubagentReport && raw.Subagent != nil {
		envelope, err := json.Marshal(raw.Subagent)
		if err != nil {
			return protocol.AgentStreamEvent{}, false, fmt.Errorf("%w: encoding subagent report: %w", ErrNormalize, err)
		}
		event.ToolInput = envelope
		if event.Title == "" {
			event.Title = raw.Subagent.Title
		}
		if event.Text == "" {
			event.Text = raw.Subagent.Summary
		}
		if event.Model == "" {
			event.Model = raw.Subagent.Model
		}
		if event.WorkID == "" {
			event.WorkID = raw.Subagent.WorkID
		}
		if event.Actor == "" {
			event.Actor = raw.Subagent.Role
		}
		if event.DurationMs == 0 {
			event.DurationMs = raw.Subagent.DurationMs
		}
	}
	if event.Title == "" {
		event.Title = defaultTitle(event)
	}
	if err := event.Validate(); err != nil {
		return protocol.AgentStreamEvent{}, false, fmt.Errorf("%w: %w", ErrNormalize, err)
	}
	return event, true, nil
}

// Seq returns the last sequence number assigned to sessionID, or 0 when the
// session has not produced an event yet.
func (n *Normalizer) Seq(sessionID string) int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.seqs[sessionID]
}

// nextSeq reserves the next sequence number for sessionID.
func (n *Normalizer) nextSeq(sessionID string) int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.seqs[sessionID]++
	return n.seqs[sessionID]
}

// toolCallUpdateTypes lists the raw event names that update an earlier tool
// call in place instead of reporting a finished result.
var toolCallUpdateTypes = map[string]bool{"tool_call_update": true}

// toolUpdateKind classifies a tool_call_update by its status. A pending or
// running update still describes a running tool, so it stays a tool call; only
// a completed or failed update becomes the tool result.
func toolUpdateKind(raw RawEvent, kind protocol.AgentStreamEventKind) protocol.AgentStreamEventKind {
	if kind != protocol.StreamEventToolResult {
		return kind
	}
	if !toolCallUpdateTypes[strings.ToLower(strings.TrimSpace(raw.Type))] {
		return kind
	}
	switch strings.ToLower(strings.TrimSpace(raw.Status)) {
	case "", "pending", "in_progress", "in-progress":
		return protocol.StreamEventToolCall
	default:
		return kind
	}
}

// enrichToolCall fills the fields an agent leaves out of a follow-up tool
// update and keeps the per session tool call memory up to date. The memory is
// released when the tool ends, so a long session cannot grow without bound.
func (n *Normalizer) enrichToolCall(sessionID string, raw RawEvent, kind protocol.AgentStreamEventKind) RawEvent {
	toolCallID := strings.TrimSpace(raw.ToolCallID)
	if toolCallID == "" {
		return raw
	}
	if kind != protocol.StreamEventToolCall && kind != protocol.StreamEventToolResult {
		return raw
	}
	if info, ok := n.recallToolCall(sessionID, toolCallID); ok {
		if raw.ToolName == "" {
			raw.ToolName = info.name
		}
		if raw.Title == "" {
			raw.Title = info.title
		}
		if raw.FilePath == "" {
			raw.FilePath = info.filePath
		}
	}
	if kind == protocol.StreamEventToolResult {
		n.forgetToolCall(sessionID, toolCallID)
		return raw
	}
	n.rememberToolCall(sessionID, toolCallID, toolCallInfo{
		name:     raw.ToolName,
		title:    raw.Title,
		filePath: raw.FilePath,
	})
	return raw
}

// rememberToolCall records or refreshes the metadata of one tool call.
func (n *Normalizer) rememberToolCall(sessionID, toolCallID string, info toolCallInfo) {
	n.mu.Lock()
	defer n.mu.Unlock()
	state, ok := n.tools[sessionID]
	if !ok {
		state = &sessionTools{entries: make(map[string]toolCallInfo)}
		n.tools[sessionID] = state
	}
	merged := state.entries[toolCallID]
	_, tracked := state.entries[toolCallID]
	if info.name != "" {
		merged.name = info.name
	}
	if info.title != "" {
		merged.title = info.title
	}
	if info.filePath != "" {
		merged.filePath = info.filePath
	}
	state.entries[toolCallID] = merged
	if tracked {
		return
	}
	state.order = append(state.order, toolCallID)
	for len(state.order) > maxTrackedToolCalls {
		delete(state.entries, state.order[0])
		state.order = state.order[1:]
	}
}

// recallToolCall returns the metadata remembered for one tool call.
func (n *Normalizer) recallToolCall(sessionID, toolCallID string) (toolCallInfo, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	state, ok := n.tools[sessionID]
	if !ok {
		return toolCallInfo{}, false
	}
	info, ok := state.entries[toolCallID]
	return info, ok
}

// forgetToolCall drops the metadata of one tool call that has ended.
func (n *Normalizer) forgetToolCall(sessionID, toolCallID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	state, ok := n.tools[sessionID]
	if !ok {
		return
	}
	if _, tracked := state.entries[toolCallID]; !tracked {
		return
	}
	delete(state.entries, toolCallID)
	for i, id := range state.order {
		if id == toolCallID {
			state.order = append(state.order[:i], state.order[i+1:]...)
			break
		}
	}
	if len(state.entries) == 0 {
		delete(n.tools, sessionID)
	}
}

// ReleaseSession drops every tracked tool call of sessionID. The host calls it
// when a turn ends.
func (n *Normalizer) ReleaseSession(sessionID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.tools, strings.TrimSpace(sessionID))
}

// defaultTitle derives a stable fallback title for an event without one.
func defaultTitle(event protocol.AgentStreamEvent) string {
	switch event.Kind {
	case protocol.StreamEventToolCall:
		if event.ToolName != "" {
			return "Tool call: " + event.ToolName
		}
		return "Tool call"
	case protocol.StreamEventToolResult:
		if event.ToolName != "" {
			return "Tool result: " + event.ToolName
		}
		return "Tool result"
	case protocol.StreamEventFileChange:
		if event.FilePath != "" {
			return "File change: " + event.FilePath
		}
		return "File change"
	case protocol.StreamEventPermissionRequest:
		return "Permission request"
	case protocol.StreamEventSubagentReport:
		return "Subagent report"
	case protocol.StreamEventStatus:
		return "Status update"
	case protocol.StreamEventError:
		return "Error"
	case protocol.StreamEventText, protocol.StreamEventThinking:
		return ""
	default:
		return "Event"
	}
}

// TurnAggregator folds live stream events into collapsible protocol.TurnWorkGroups
// keyed by (sessionID, turnID). It is safe for concurrent use.
type TurnAggregator struct {
	now func() time.Time

	mu     sync.Mutex
	groups map[turnKey]*turnGroupState
	order  []turnKey
}

type turnKey struct {
	sessionID string
	turnID    string
}

// turnGroupState is the mutable state of one collapsed turn work group.
type turnGroupState struct {
	group protocol.TurnWorkGroup
	steps []*stepState
	cards []protocol.SubagentResultCard
}

// stepState adds tracking data the protocol step does not carry.
type stepState struct {
	step       protocol.TurnWorkStep
	toolName   string
	toolCallID string
	startedAt  time.Time
	open       bool
}

// NewTurnAggregator builds an aggregator. A nil clock selects time.Now.
func NewTurnAggregator(now func() time.Time) *TurnAggregator {
	if now == nil {
		now = time.Now
	}
	return &TurnAggregator{
		now:    now,
		groups: make(map[turnKey]*turnGroupState),
	}
}

// Apply folds one stream event into its turn work group and returns the group
// snapshot after the update. Errors wrap ErrAggregate.
func (a *TurnAggregator) Apply(event protocol.AgentStreamEvent) (protocol.TurnWorkGroup, error) {
	if err := event.Validate(); err != nil {
		return protocol.TurnWorkGroup{}, fmt.Errorf("%w: %w", ErrAggregate, err)
	}
	now := a.now()
	key := turnKey{sessionID: event.SessionID, turnID: event.TurnID}

	a.mu.Lock()
	defer a.mu.Unlock()
	state, ok := a.groups[key]
	if !ok {
		state = newTurnGroupState(key, now)
		a.groups[key] = state
		a.order = append(a.order, key)
	}
	state.apply(event, now)
	return state.snapshot(), nil
}

// newTurnGroupState opens a running work group for key.
func newTurnGroupState(key turnKey, started time.Time) *turnGroupState {
	id := key.sessionID
	title := "Agent turn"
	if key.turnID != "" {
		id = key.sessionID + ":" + key.turnID
		title = "Agent turn " + key.turnID
	}
	return &turnGroupState{
		group: protocol.TurnWorkGroup{
			ID:        id,
			SessionID: key.sessionID,
			TurnID:    key.turnID,
			Title:     title,
			Status:    protocol.TurnStatusRunning,
			StartedAt: started,
		},
	}
}

// Finish closes a turn explicitly, for example after the host cancels a prompt.
// The second result is false when no group exists for the key.
func (a *TurnAggregator) Finish(sessionID, turnID string, status protocol.TurnWorkGroupStatus) (protocol.TurnWorkGroup, bool, error) {
	if err := status.Validate(); err != nil {
		return protocol.TurnWorkGroup{}, false, fmt.Errorf("%w: %w", ErrAggregate, err)
	}
	if status == protocol.TurnStatusRunning {
		return protocol.TurnWorkGroup{}, false, fmt.Errorf("%w: finish requires a terminal status", ErrAggregate)
	}
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	state, ok := a.groups[turnKey{sessionID: sessionID, turnID: turnID}]
	if !ok {
		return protocol.TurnWorkGroup{}, false, nil
	}
	state.setGroupStatus(status, now)
	return state.snapshot(), true, nil
}

// Snapshot returns the current state of a single turn work group.
func (a *TurnAggregator) Snapshot(sessionID, turnID string) (protocol.TurnWorkGroup, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	state, ok := a.groups[turnKey{sessionID: sessionID, turnID: turnID}]
	if !ok {
		return protocol.TurnWorkGroup{}, false
	}
	return state.snapshot(), true
}

// Groups returns the groups of sessionID in creation order. An empty sessionID
// returns every group.
func (a *TurnAggregator) Groups(sessionID string) []protocol.TurnWorkGroup {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]protocol.TurnWorkGroup, 0, len(a.order))
	for _, key := range a.order {
		if sessionID != "" && key.sessionID != sessionID {
			continue
		}
		state, ok := a.groups[key]
		if !ok {
			continue
		}
		out = append(out, state.snapshot())
	}
	return out
}

// SetCollapsed overrides the collapsed flag of a group, which is how a
// transcript UI expands a finished turn again.
func (a *TurnAggregator) SetCollapsed(sessionID, turnID string, collapsed bool) (protocol.TurnWorkGroup, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	state, ok := a.groups[turnKey{sessionID: sessionID, turnID: turnID}]
	if !ok {
		return protocol.TurnWorkGroup{}, false
	}
	state.group.Collapsed = collapsed
	return state.snapshot(), true
}

// Len returns the number of tracked turn work groups.
func (a *TurnAggregator) Len() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.groups)
}

// apply folds one validated event into the group.
func (s *turnGroupState) apply(event protocol.AgentStreamEvent, now time.Time) {
	switch event.Kind {
	case protocol.StreamEventText:
		s.appendText(event, stepKindText, "Message")
	case protocol.StreamEventThinking:
		s.appendText(event, stepKindThinking, "Thinking")
	case protocol.StreamEventToolCall:
		s.appendToolCall(event, now)
	case protocol.StreamEventToolResult:
		s.appendToolResult(event, now)
	case protocol.StreamEventFileChange:
		s.appendFileChange(event)
	case protocol.StreamEventPermissionRequest:
		s.appendPermission(event)
	case protocol.StreamEventSubagentReport:
		s.appendSubagent(event)
	case protocol.StreamEventStatus:
		s.appendStatus(event, now)
	case protocol.StreamEventError:
		s.appendError(event, now)
	}
}

// appendText merges consecutive text or thinking chunks into one step.
func (s *turnGroupState) appendText(event protocol.AgentStreamEvent, kind, fallbackLabel string) {
	if last := s.lastStep(); last != nil && last.step.Kind == kind {
		last.step.Detail = truncateDetail(last.step.Detail + event.Text)
		last.step.Output = appendTruncatedPayload(last.step.Output, event.Text, maxStepThinkingBytes)
		last.step.DurationMs += event.DurationMs
		return
	}
	label := event.Title
	if label == "" {
		label = fallbackLabel
	}
	s.steps = append(s.steps, &stepState{
		step: protocol.TurnWorkStep{
			ID:         event.ID,
			Kind:       kind,
			Label:      label,
			Detail:     truncateDetail(event.Text),
			Output:     truncatePayload(event.Text, maxStepThinkingBytes),
			DurationMs: event.DurationMs,
			Status:     protocol.TurnStatusCompleted,
		},
	})
}

// appendToolCall opens a running step that the matching tool result closes.
func (s *turnGroupState) appendToolCall(event protocol.AgentStreamEvent, now time.Time) {
	if index := s.findOpenToolStepByCallID(event.ToolCallID); index >= 0 {
		s.updateToolCallStep(s.steps[index], event)
		return
	}
	label := event.Title
	if label == "" {
		if event.ToolName != "" {
			label = "Call " + event.ToolName
		} else {
			label = "Tool call"
		}
	}
	s.steps = append(s.steps, &stepState{
		step: protocol.TurnWorkStep{
			ID:       event.ID,
			Kind:     stepKindToolCall,
			Label:    label,
			Detail:   truncateDetail(summarizeToolInput(event.ToolInput)),
			FilePath: event.FilePath,
			ToolName: event.ToolName,
			Input:    truncatePayload(formatToolInput(event.ToolInput), maxStepInputBytes),
			Status:   protocol.TurnStatusRunning,
		},
		toolName:   event.ToolName,
		toolCallID: event.ToolCallID,
		startedAt:  now,
		open:       true,
	})
}

// appendToolResult closes the open tool call matching the result, preferring
// the tool call id and falling back to the tool name, or records a standalone
// result step when no call is open.
func (s *turnGroupState) appendToolResult(event protocol.AgentStreamEvent, now time.Time) {
	if index := s.findToolResultTarget(event); index >= 0 {
		step := s.steps[index]
		step.open = false
		step.step.IsError = event.IsError
		if event.IsError {
			step.step.Status = protocol.TurnStatusFailed
		} else {
			step.step.Status = protocol.TurnStatusCompleted
		}
		if event.DurationMs > 0 {
			step.step.DurationMs = event.DurationMs
		} else if elapsed := now.Sub(step.startedAt).Milliseconds(); elapsed > 0 {
			step.step.DurationMs = elapsed
		}
		if step.step.ToolName == "" && event.ToolName != "" {
			step.step.ToolName = event.ToolName
		}
		if step.step.Input == "" {
			if formatted := formatToolInput(event.ToolInput); formatted != "" {
				step.step.Input = truncatePayload(formatted, maxStepInputBytes)
			}
		}
		if event.ToolOutput != "" {
			step.step.Output = truncatePayload(event.ToolOutput, maxStepOutputBytes)
			step.step.Detail = truncateDetail(event.ToolOutput)
		}
		if step.step.FilePath == "" {
			step.step.FilePath = event.FilePath
		}
		return
	}
	label := event.Title
	if label == "" {
		if event.ToolName != "" {
			label = "Result " + event.ToolName
		} else {
			label = "Tool result"
		}
	}
	status := protocol.TurnStatusCompleted
	if event.IsError {
		status = protocol.TurnStatusFailed
	}
	s.steps = append(s.steps, &stepState{
		step: protocol.TurnWorkStep{
			ID:         event.ID,
			Kind:       stepKindToolResult,
			Label:      label,
			Detail:     truncateDetail(event.ToolOutput),
			FilePath:   event.FilePath,
			ToolName:   event.ToolName,
			Input:      truncatePayload(formatToolInput(event.ToolInput), maxStepInputBytes),
			Output:     truncatePayload(event.ToolOutput, maxStepOutputBytes),
			IsError:    event.IsError,
			DurationMs: event.DurationMs,
			Status:     status,
		},
		toolName:   event.ToolName,
		toolCallID: event.ToolCallID,
	})
}

// appendFileChange records a completed file change step.
func (s *turnGroupState) appendFileChange(event protocol.AgentStreamEvent) {
	label := event.Title
	if label == "" {
		if event.FilePath != "" {
			label = "Edit " + event.FilePath
		} else {
			label = "File change"
		}
	}
	detail := event.DiffSummary
	if detail == "" {
		detail = event.Text
	}
	status := protocol.TurnStatusCompleted
	if event.IsError {
		status = protocol.TurnStatusFailed
	}
	s.steps = append(s.steps, &stepState{
		step: protocol.TurnWorkStep{
			ID:         event.ID,
			Kind:       stepKindFileChange,
			Label:      label,
			Detail:     truncateDetail(detail),
			FilePath:   event.FilePath,
			Diff:       truncatePayload(detail, maxStepDiffBytes),
			IsError:    event.IsError,
			DurationMs: event.DurationMs,
			Status:     status,
		},
	})
}

// appendPermission records a gated permission request raised by the agent.
func (s *turnGroupState) appendPermission(event protocol.AgentStreamEvent) {
	label := event.Title
	if label == "" {
		label = "Permission request"
	}
	detail := summarizeToolInput(event.ToolInput)
	if detail == "" {
		detail = event.Text
	}
	s.steps = append(s.steps, &stepState{
		step: protocol.TurnWorkStep{
			ID:         event.ID,
			Kind:       stepKindPermission,
			Label:      label,
			Detail:     truncateDetail(detail),
			FilePath:   event.FilePath,
			DurationMs: event.DurationMs,
			Status:     protocol.TurnStatusCompleted,
		},
	})
}

// appendSubagent adds a subagent result card and a timeline step that marks
// when inside the turn the subagent reported back.
func (s *turnGroupState) appendSubagent(event protocol.AgentStreamEvent) {
	card := subagentCard(event)
	s.cards = append(s.cards, card)
	status := protocol.TurnStatusCompleted
	if event.IsError {
		status = protocol.TurnStatusFailed
	}
	s.steps = append(s.steps, &stepState{
		step: protocol.TurnWorkStep{
			ID:         event.ID,
			Kind:       stepKindSubagent,
			Label:      "Subagent: " + card.Title,
			Detail:     truncateDetail(card.Summary),
			DurationMs: card.DurationMs,
			Status:     status,
		},
	})
}

// appendStatus records a status step and applies recognised lifecycle values to
// the group itself.
func (s *turnGroupState) appendStatus(event protocol.AgentStreamEvent, now time.Time) {
	status, recognised := parseTurnStatus(event.Text)
	label := event.Title
	if label == "" {
		if trimmed := strings.TrimSpace(event.Text); trimmed != "" {
			label = "Status: " + trimmed
		} else {
			label = "Status update"
		}
	}
	stepStatus := protocol.TurnStatusCompleted
	if recognised {
		stepStatus = status
	}
	s.steps = append(s.steps, &stepState{
		step: protocol.TurnWorkStep{
			ID:         event.ID,
			Kind:       stepKindStatus,
			Label:      label,
			DurationMs: event.DurationMs,
			Status:     stepStatus,
		},
	})
	if recognised {
		s.setGroupStatus(status, now)
	}
}

// appendError records a failed step and fails the whole turn.
func (s *turnGroupState) appendError(event protocol.AgentStreamEvent, now time.Time) {
	label := event.Title
	if label == "" {
		label = "Error"
	}
	s.steps = append(s.steps, &stepState{
		step: protocol.TurnWorkStep{
			ID:         event.ID,
			Kind:       stepKindError,
			Label:      label,
			Detail:     truncateDetail(event.Text),
			Output:     truncatePayload(event.Text, maxStepOutputBytes),
			IsError:    true,
			FilePath:   event.FilePath,
			DurationMs: event.DurationMs,
			Status:     protocol.TurnStatusFailed,
		},
	})
	s.setGroupStatus(protocol.TurnStatusFailed, now)
}

// setGroupStatus applies a lifecycle status to the group. Terminal statuses
// freeze the duration, close open steps, and collapse the group unless it
// failed, so failures stay visible in the transcript.
func (s *turnGroupState) setGroupStatus(status protocol.TurnWorkGroupStatus, now time.Time) {
	s.group.Status = status
	if status == protocol.TurnStatusRunning {
		s.group.EndedAt = nil
		s.group.DurationMs = 0
		s.group.Collapsed = false
		return
	}
	ended := now
	if ended.Before(s.group.StartedAt) {
		ended = s.group.StartedAt
	}
	s.group.EndedAt = &ended
	s.group.DurationMs = ended.Sub(s.group.StartedAt).Milliseconds()
	s.group.Collapsed = status != protocol.TurnStatusFailed
	s.closeOpenSteps(status, ended)
}

// closeOpenSteps terminates every still running step with the turn status.
func (s *turnGroupState) closeOpenSteps(status protocol.TurnWorkGroupStatus, ended time.Time) {
	for _, step := range s.steps {
		if !step.open {
			continue
		}
		step.open = false
		step.step.Status = status
		if elapsed := ended.Sub(step.startedAt).Milliseconds(); elapsed > step.step.DurationMs {
			step.step.DurationMs = elapsed
		}
	}
}

// findOpenToolStep returns the index of the newest open tool call that matches
// toolName, or -1.
func (s *turnGroupState) findOpenToolStep(toolName string) int {
	for i := len(s.steps) - 1; i >= 0; i-- {
		step := s.steps[i]
		if step.step.Kind != stepKindToolCall || !step.open {
			continue
		}
		if toolName == "" || step.toolName == "" || step.toolName == toolName {
			return i
		}
	}
	return -1
}

// findOpenToolStepByCallID returns the index of the open tool call step that
// carries toolCallID, or -1. Two tools with the same name stay separate steps
// because the agent names them with distinct ids.
func (s *turnGroupState) findOpenToolStepByCallID(toolCallID string) int {
	id := strings.TrimSpace(toolCallID)
	if id == "" {
		return -1
	}
	for i := len(s.steps) - 1; i >= 0; i-- {
		step := s.steps[i]
		if step.step.Kind != stepKindToolCall || !step.open {
			continue
		}
		if step.toolCallID == id {
			return i
		}
	}
	return -1
}

// findToolStepByCallID returns the index of the newest tool call step that
// carries toolCallID, open or already closed, or -1.
func (s *turnGroupState) findToolStepByCallID(toolCallID string) int {
	id := strings.TrimSpace(toolCallID)
	if id == "" {
		return -1
	}
	for i := len(s.steps) - 1; i >= 0; i-- {
		step := s.steps[i]
		if step.step.Kind != stepKindToolCall {
			continue
		}
		if step.toolCallID == id {
			return i
		}
	}
	return -1
}

// findToolResultTarget picks the step a tool result closes: the step carrying
// the same tool call id, else the newest open tool call with the same name.
func (s *turnGroupState) findToolResultTarget(event protocol.AgentStreamEvent) int {
	if index := s.findToolStepByCallID(event.ToolCallID); index >= 0 {
		return index
	}
	return s.findOpenToolStep(event.ToolName)
}

// updateToolCallStep folds a follow-up tool call frame into the step it already
// opened, so one agent tool call stays one visible step.
func (s *turnGroupState) updateToolCallStep(step *stepState, event protocol.AgentStreamEvent) {
	if label := event.Title; label != "" {
		step.step.Label = label
	} else if step.step.Label == "" && event.ToolName != "" {
		step.step.Label = "Call " + event.ToolName
	}
	if formatted := formatToolInput(event.ToolInput); formatted != "" {
		step.step.Input = truncatePayload(formatted, maxStepInputBytes)
	}
	if event.ToolOutput != "" {
		step.step.Output = truncatePayload(event.ToolOutput, maxStepOutputBytes)
		step.step.Detail = truncateDetail(event.ToolOutput)
	} else if detail := summarizeToolInput(event.ToolInput); detail != "" {
		step.step.Detail = truncateDetail(detail)
	}
	if event.IsError {
		step.step.IsError = true
	}
	if event.FilePath != "" {
		step.step.FilePath = event.FilePath
	}
	if event.ToolName != "" {
		step.toolName = event.ToolName
		step.step.ToolName = event.ToolName
	}
}

// lastStep returns the newest step, or nil for an empty group.
func (s *turnGroupState) lastStep() *stepState {
	if len(s.steps) == 0 {
		return nil
	}
	return s.steps[len(s.steps)-1]
}

// snapshot returns a deep copy of the group safe to hand to callers.
func (s *turnGroupState) snapshot() protocol.TurnWorkGroup {
	out := s.group
	if s.group.EndedAt != nil {
		ended := *s.group.EndedAt
		out.EndedAt = &ended
	}
	out.Steps = make([]protocol.TurnWorkStep, 0, len(s.steps))
	for _, step := range s.steps {
		out.Steps = append(out.Steps, step.step)
	}
	if len(s.cards) > 0 {
		out.SubagentResults = make([]protocol.SubagentResultCard, len(s.cards))
		copy(out.SubagentResults, s.cards)
	}
	return out
}

// parseTurnStatus maps a status text onto a defined work group status.
func parseTurnStatus(text string) (protocol.TurnWorkGroupStatus, bool) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "running", "in_progress", "started", "working":
		return protocol.TurnStatusRunning, true
	case "completed", "complete", "done", "succeeded", "end_turn":
		return protocol.TurnStatusCompleted, true
	case "failed", "failure", "error":
		return protocol.TurnStatusFailed, true
	case "cancelled", "canceled", "aborted":
		return protocol.TurnStatusCancelled, true
	default:
		return "", false
	}
}

// subagentCard derives a protocol.SubagentResultCard from a stream event. The
// structured report travels in ToolInput; missing fields fall back to the event
// fields so the card always validates.
func subagentCard(event protocol.AgentStreamEvent) protocol.SubagentResultCard {
	card := protocol.SubagentResultCard{
		RunID:      event.ID,
		WorkID:     event.WorkID,
		Role:       protocol.RunRoleWorker,
		Model:      event.Model,
		Title:      event.Title,
		Summary:    event.Text,
		DurationMs: event.DurationMs,
	}
	if len(event.ToolInput) > 0 {
		var report SubagentReport
		if err := json.Unmarshal(event.ToolInput, &report); err == nil {
			if report.RunID != "" {
				card.RunID = report.RunID
			}
			if report.WorkID != "" {
				card.WorkID = report.WorkID
			}
			if report.Role != "" && protocol.IsValidRunRole(report.Role) {
				card.Role = report.Role
			}
			if report.Model != "" {
				card.Model = report.Model
			}
			if report.Title != "" {
				card.Title = report.Title
			}
			if report.Verdict != "" && report.Verdict.IsValid() {
				card.Verdict = report.Verdict
			}
			if report.Summary != "" {
				card.Summary = report.Summary
			}
			card.BranchName = report.BranchName
			card.PRURL = report.PRURL
			if report.DurationMs > 0 {
				card.DurationMs = report.DurationMs
			}
		}
	}
	if strings.TrimSpace(card.Title) == "" {
		card.Title = "Subagent result"
	}
	card.Summary = truncateDetail(card.Summary)
	return card
}

// summarizeToolInput renders tool input JSON as a compact single-line detail.
func summarizeToolInput(input json.RawMessage) string {
	trimmed := bytes.TrimSpace(input)
	if len(trimmed) == 0 {
		return ""
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return string(trimmed)
	}
	return compact.String()
}

// formatToolInput renders tool input JSON in readable multi-line form, falling
// back to the raw trimmed text when input is not valid JSON.
func formatToolInput(input json.RawMessage) string {
	trimmed := bytes.TrimSpace(input)
	if len(trimmed) == 0 {
		return ""
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, trimmed, "", "  "); err != nil {
		return string(trimmed)
	}
	return indented.String()
}

// truncateDetail bounds detail text to maxStepDetailRunes runes.
func truncateDetail(value string) string {
	if utf8.RuneCountInString(value) <= maxStepDetailRunes {
		return value
	}
	runes := []rune(value)
	return string(runes[:maxStepDetailRunes-3]) + "..."
}

// truncatePayload bounds a structured step payload to maxBytes UTF-8 bytes and
// appends an explicit truncation marker when cut.
func truncatePayload(value string, maxBytes int) string {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	budget := maxBytes - len(stepTruncatedMarker)
	if budget <= 0 {
		return stepTruncatedMarker[:min(len(stepTruncatedMarker), maxBytes)]
	}
	cut := budget
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + stepTruncatedMarker
}

// appendTruncatedPayload appends chunk onto an existing bounded payload without
// growing past maxBytes or double-appending the truncation marker.
func appendTruncatedPayload(existing, chunk string, maxBytes int) string {
	if chunk == "" {
		return existing
	}
	if strings.HasSuffix(existing, stepTruncatedMarker) && len(existing) >= maxBytes-utf8.UTFMax {
		return existing
	}
	return truncatePayload(existing+chunk, maxBytes)
}

// decodeRawEvent converts the params payload of an ACP session/update
// notification into a RawEvent. It understands the canonical ACP shape
// ({sessionId, update}) as well as the flat provider shapes used by the
// standard provider declarations. The second result is false when the payload
// carries no recognisable event.
func decodeRawEvent(params json.RawMessage) (RawEvent, bool, error) {
	if len(bytes.TrimSpace(params)) == 0 {
		return RawEvent{}, false, nil
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(params, &payload); err != nil {
		return RawEvent{}, false, fmt.Errorf("%w: decoding session/update params: %w", ErrNormalize, err)
	}
	raw := RawEvent{
		Type:        jsonString(payload, "type", "eventType", "event_type"),
		SessionID:   jsonString(payload, "sessionId", "session_id"),
		TurnID:      jsonString(payload, "turnId", "turn_id"),
		WorkID:      jsonString(payload, "workId", "work_id"),
		Actor:       jsonString(payload, "actor"),
		Model:       jsonString(payload, "model"),
		Title:       jsonString(payload, "title"),
		Text:        jsonString(payload, "text"),
		ToolName:    jsonString(payload, "toolName", "tool_name", "name"),
		ToolCallID:  jsonString(payload, "toolCallId", "tool_call_id"),
		ToolInput:   jsonRaw(payload, "toolInput", "tool_input", "input"),
		ToolOutput:  jsonStringOrJSON(payload, "toolOutput", "tool_output", "output"),
		FilePath:    jsonString(payload, "filePath", "file_path", "path"),
		DiffSummary: jsonString(payload, "diffSummary", "diff_summary", "diff"),
		Status:      jsonString(payload, "status"),
		IsError:     jsonBool(payload, "isError", "is_error"),
		DurationMs:  jsonInt(payload, "durationMs", "duration_ms"),
	}
	if stamp := jsonString(payload, "timestamp"); stamp != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			raw.Timestamp = parsed
		}
	}
	if subagent, ok := payload["subagent"]; ok {
		applySubagentPayload(&raw, subagent)
	}
	if update, ok := payload["update"]; ok {
		mergeEventObject(&raw, update)
	}
	if event, ok := payload["event"]; ok {
		mergeEventObject(&raw, event)
	}
	if strings.TrimSpace(raw.Type) == "" {
		return RawEvent{}, false, nil
	}
	return raw, true, nil
}

// mergeEventObject folds an ACP update object into raw without overwriting
// fields that the enclosing payload already set.
func mergeEventObject(raw *RawEvent, object json.RawMessage) {
	var update map[string]json.RawMessage
	if err := json.Unmarshal(object, &update); err != nil {
		return
	}
	if raw.Type == "" {
		raw.Type = jsonString(update, "sessionUpdate", "session_update", "type", "eventType")
	}
	if raw.SessionID == "" {
		raw.SessionID = jsonString(update, "sessionId", "session_id")
	}
	if raw.TurnID == "" {
		raw.TurnID = jsonString(update, "turnId", "turn_id")
	}
	if raw.WorkID == "" {
		raw.WorkID = jsonString(update, "workId", "work_id")
	}
	if raw.Actor == "" {
		raw.Actor = jsonString(update, "actor", "role", "agent")
	}
	if raw.Model == "" {
		raw.Model = jsonString(update, "model")
	}
	if raw.Title == "" {
		raw.Title = jsonString(update, "title")
	}
	if raw.Text == "" {
		raw.Text = updateText(update)
	}
	if raw.ToolName == "" {
		raw.ToolName = jsonString(update, "toolName", "tool_name", "name", "kind")
	}
	if raw.ToolCallID == "" {
		raw.ToolCallID = jsonString(update, "toolCallId", "tool_call_id")
	}
	if raw.Status == "" {
		raw.Status = jsonString(update, "status")
	}
	if len(raw.ToolInput) == 0 {
		raw.ToolInput = jsonRaw(update, "toolInput", "tool_input", "rawInput", "input")
	}
	if raw.ToolOutput == "" {
		raw.ToolOutput = jsonStringOrJSON(update, "toolOutput", "tool_output")
	}
	if content, ok := update["content"]; ok {
		if text := contentText(content); text != "" && raw.ToolOutput == "" {
			raw.ToolOutput = text
		}
		if diff, ok := contentDiffOf(content); ok {
			if raw.FilePath == "" {
				raw.FilePath = diff.Path
			}
			if raw.DiffSummary == "" {
				raw.DiffSummary = diff.summary()
			}
		}
	}
	if raw.ToolOutput == "" {
		raw.ToolOutput = jsonStringOrJSON(update, "rawOutput", "output")
	}
	if raw.FilePath == "" {
		raw.FilePath = updateFilePath(update)
	}
	if raw.DiffSummary == "" {
		raw.DiffSummary = jsonString(update, "diffSummary", "diff_summary", "diff")
	}
	if !raw.IsError {
		raw.IsError = jsonBool(update, "isError", "is_error") ||
			strings.EqualFold(jsonString(update, "status"), "failed")
	}
	if raw.DurationMs == 0 {
		raw.DurationMs = jsonInt(update, "durationMs", "duration_ms")
	}
	if raw.Timestamp.IsZero() {
		if stamp := jsonString(update, "timestamp"); stamp != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
				raw.Timestamp = parsed
			}
		}
	}
	if subagent, ok := update["subagent"]; ok {
		applySubagentPayload(raw, subagent)
	}
}

// applySubagentPayload decodes a subagent object and fills empty raw fields.
func applySubagentPayload(raw *RawEvent, payload json.RawMessage) {
	var report SubagentReport
	if err := json.Unmarshal(payload, &report); err != nil {
		return
	}
	raw.Subagent = &report
	if raw.Title == "" {
		raw.Title = report.Title
	}
	if raw.Text == "" {
		raw.Text = report.Summary
	}
	if raw.Model == "" {
		raw.Model = report.Model
	}
	if raw.WorkID == "" {
		raw.WorkID = report.WorkID
	}
	if raw.Actor == "" {
		raw.Actor = report.Role
	}
	if raw.DurationMs == 0 {
		raw.DurationMs = report.DurationMs
	}
}

// updateText extracts streamed text from an ACP update object.
func updateText(update map[string]json.RawMessage) string {
	if text := jsonString(update, "text"); text != "" {
		return text
	}
	if delta, ok := update["delta"]; ok {
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(delta, &nested); err == nil {
			if text := jsonString(nested, "text"); text != "" {
				return text
			}
		}
		return jsonStringOrJSON(map[string]json.RawMessage{"delta": delta}, "delta")
	}
	if content, ok := update["content"]; ok {
		return contentText(content)
	}
	return ""
}

// contentText extracts text from an ACP content block, a nested content block
// such as {"type":"content","content":{"type":"text","text":"..."}}, or an
// array of blocks. Blocks without text, for example diff blocks, yield "".
func contentText(content json.RawMessage) string {
	trimmed := bytes.TrimSpace(content)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		return text
	}
	var block struct {
		Text    string          `json:"text"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(trimmed, &block); err == nil {
		if block.Text != "" {
			return block.Text
		}
		if len(bytes.TrimSpace(block.Content)) > 0 {
			if nested := contentText(block.Content); nested != "" {
				return nested
			}
		}
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(trimmed, &blocks); err != nil {
		return ""
	}
	var joined strings.Builder
	for _, entry := range blocks {
		joined.WriteString(contentText(entry))
	}
	return joined.String()
}

// contentDiff is the diff block an agent attaches to a finished tool result.
type contentDiff struct {
	Path    string `json:"path"`
	OldText string `json:"oldText"`
	NewText string `json:"newText"`
}

// summary renders the diff as the added and removed line counts.
func (d contentDiff) summary() string {
	added, removed := diffLineCounts(d.OldText, d.NewText)
	return fmt.Sprintf("+%d -%d", added, removed)
}

// contentDiffOf returns the first diff block inside an ACP content payload.
func contentDiffOf(content json.RawMessage) (contentDiff, bool) {
	trimmed := bytes.TrimSpace(content)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return contentDiff{}, false
	}
	var blocks []struct {
		Type    string `json:"type"`
		Path    string `json:"path"`
		OldText string `json:"oldText"`
		NewText string `json:"newText"`
	}
	if err := json.Unmarshal(trimmed, &blocks); err != nil {
		return contentDiff{}, false
	}
	for _, block := range blocks {
		if block.Type != "diff" {
			continue
		}
		return contentDiff{Path: block.Path, OldText: block.OldText, NewText: block.NewText}, true
	}
	return contentDiff{}, false
}

// diffLineCounts reports how many lines the change added and removed by
// comparing the line multisets of both sides.
func diffLineCounts(oldText, newText string) (int, int) {
	oldLines := lineMultiset(oldText)
	newLines := lineMultiset(newText)
	added, removed := 0, 0
	for line, count := range newLines {
		if delta := count - oldLines[line]; delta > 0 {
			added += delta
		}
	}
	for line, count := range oldLines {
		if delta := count - newLines[line]; delta > 0 {
			removed += delta
		}
	}
	return added, removed
}

// lineMultiset counts the non-empty lines of text.
func lineMultiset(text string) map[string]int {
	counts := make(map[string]int)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		counts[line]++
	}
	return counts
}

// updateFilePath extracts the primary file path from an ACP update object.
func updateFilePath(update map[string]json.RawMessage) string {
	if path := jsonString(update, "filePath", "file_path", "path"); path != "" {
		return path
	}
	locations, ok := update["locations"]
	if !ok {
		return ""
	}
	var parsed []struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(locations, &parsed); err != nil {
		return ""
	}
	for _, location := range parsed {
		if location.Path != "" {
			return location.Path
		}
	}
	return ""
}

// jsonString returns the first key in payload that holds a string, number, or
// bool value, rendered as text.
func jsonString(payload map[string]json.RawMessage, keys ...string) string {
	for _, key := range keys {
		raw, ok := payload[key]
		if !ok {
			continue
		}
		var text string
		if err := json.Unmarshal(raw, &text); err == nil {
			return text
		}
		var generic any
		if err := json.Unmarshal(raw, &generic); err != nil {
			continue
		}
		switch value := generic.(type) {
		case float64:
			return strconv.FormatFloat(value, 'f', -1, 64)
		case bool:
			return strconv.FormatBool(value)
		}
	}
	return ""
}

// jsonStringOrJSON returns a string value verbatim and any other JSON value as
// compact JSON text.
func jsonStringOrJSON(payload map[string]json.RawMessage, keys ...string) string {
	for _, key := range keys {
		raw, ok := payload[key]
		if !ok {
			continue
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			continue
		}
		var text string
		if err := json.Unmarshal(trimmed, &text); err == nil {
			return text
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, trimmed); err == nil {
			return compact.String()
		}
		return string(trimmed)
	}
	return ""
}

// jsonBool returns the first key in payload that holds a bool value.
func jsonBool(payload map[string]json.RawMessage, keys ...string) bool {
	for _, key := range keys {
		raw, ok := payload[key]
		if !ok {
			continue
		}
		var value bool
		if err := json.Unmarshal(raw, &value); err == nil {
			return value
		}
	}
	return false
}

// jsonInt returns the first key in payload that holds an integer value.
func jsonInt(payload map[string]json.RawMessage, keys ...string) int64 {
	for _, key := range keys {
		raw, ok := payload[key]
		if !ok {
			continue
		}
		var value int64
		if err := json.Unmarshal(raw, &value); err == nil {
			return value
		}
		var float float64
		if err := json.Unmarshal(raw, &float); err == nil {
			return int64(float)
		}
	}
	return 0
}

// jsonRaw returns a copy of the first key in payload that holds a non-null JSON
// value.
func jsonRaw(payload map[string]json.RawMessage, keys ...string) json.RawMessage {
	for _, key := range keys {
		raw, ok := payload[key]
		if !ok {
			continue
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			continue
		}
		return append(json.RawMessage(nil), trimmed...)
	}
	return nil
}
