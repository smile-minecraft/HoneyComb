package protocol

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Event is the envelope that carries every domain event on the HoneyComb event
// stream. Seq is the monotonically increasing per-stream sequence number and
// Kind is an open-ended event name scoped by the emitting module, for example
// "work.updated" or "session.started". Payload holds the kind-specific body as
// raw JSON so that emitters and consumers never share a concrete payload type.
type Event struct {
	Seq       int64           `json:"seq"`
	EventID   string          `json:"eventId"`
	DomainID  string          `json:"domainId,omitempty"`
	ProjectID string          `json:"projectId,omitempty"`
	WorkID    string          `json:"workId,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Kind      string          `json:"kind"`
	Actor     string          `json:"actor,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	CreatedAt time.Time       `json:"createdAt"`
}

// Validate returns a *ValidationError describing every invalid event field.
func (e Event) Validate() error {
	var v ValidationError
	requireNonNegative(&v, "seq", e.Seq)
	requireField(&v, "eventId", e.EventID)
	requireField(&v, "kind", e.Kind)
	requireJSON(&v, "payload", e.Payload)
	requireTime(&v, "createdAt", e.CreatedAt)
	return v.err()
}

// Run role values accepted by RunTelemetry.Role and WorkBeeInstance.Role.
// A run may be executed by a bot, a lead, a worker, or a reviewer.
const (
	RunRoleWorker   = "worker"
	RunRoleReviewer = "reviewer"
	RunRoleLead     = "lead"
	RunRoleBot      = "bot"
)

var runRoles = newEnumSet("role", RunRoleWorker, RunRoleReviewer, RunRoleLead, RunRoleBot)

// RunRoleValues returns every accepted run role.
func RunRoleValues() []string { return runRoles.Values() }

// IsValidRunRole reports whether role is an accepted run role.
func IsValidRunRole(role string) bool { return runRoles.IsValid(role) }

// ValidateRunRole returns a *ValidationError when role is not accepted.
func ValidateRunRole(role string) error { return runRoles.Validate(role) }

// RunTelemetry is the per-run observability record emitted by WorkBee 0.6.0 and
// stored in the run_telemetry table. Every counter is a monotonic total for the
// run; MaxSteps equal to 0 means the run had no step limit. EndedAt and
// StopReason stay empty until the run terminates, and DurationMs is 0 for a run
// that has not finished yet.
type RunTelemetry struct {
	RunID                 string          `json:"runId"`
	SessionID             string          `json:"sessionId"`
	ProjectID             string          `json:"projectId"`
	WorkID                string          `json:"workId,omitempty"`
	WorktreePath          string          `json:"worktreePath,omitempty"`
	BranchName            string          `json:"branchName,omitempty"`
	Harness               string          `json:"harness,omitempty"`
	HarnessVersion        string          `json:"harnessVersion,omitempty"`
	Model                 string          `json:"model,omitempty"`
	Role                  string          `json:"role"`
	PromptPrefixHash      string          `json:"promptPrefixHash,omitempty"`
	StartedAt             time.Time       `json:"startedAt"`
	EndedAt               *time.Time      `json:"endedAt,omitempty"`
	DurationMs            int64           `json:"durationMs"`
	StopReason            string          `json:"stopReason,omitempty"`
	BaseCommit            string          `json:"baseCommit,omitempty"`
	CompletedCommit       string          `json:"completedCommit,omitempty"`
	Steps                 int64           `json:"steps"`
	MaxSteps              int64           `json:"maxSteps"`
	InputTokens           int64           `json:"inputTokens"`
	CacheReadTokens       int64           `json:"cacheReadTokens"`
	CacheWriteTokens      int64           `json:"cacheWriteTokens"`
	OutputTokens          int64           `json:"outputTokens"`
	EstimatedCostUSD      float64         `json:"estimatedCostUsd"`
	PrefixDriftCount      int64           `json:"prefixDriftCount"`
	BrokerCacheHits       int64           `json:"brokerCacheHits"`
	BrokerCacheMisses     int64           `json:"brokerCacheMisses"`
	BrokerCacheRejections int64           `json:"brokerCacheRejections"`
	CodemodeSearchCalls   int64           `json:"codemodeSearchCalls"`
	CodemodeExecCalls     int64           `json:"codemodeExecCalls"`
	CodemodeHostCalls     int64           `json:"codemodeHostCalls"`
	PreflightRejects      int64           `json:"preflightRejects"`
	SandboxOOMKills       int64           `json:"sandboxOomKills"`
	SandboxTimeouts       int64           `json:"sandboxTimeouts"`
	OutputSpillCount      int64           `json:"outputSpillCount"`
	PolicyDenies          int64           `json:"policyDenies"`
	LoopBreakerTrips      int64           `json:"loopBreakerTrips"`
	CompactionCount       int64           `json:"compactionCount"`
	ExecQueueWaitMs       int64           `json:"execQueueWaitMs"`
	RAMThrottleMs         int64           `json:"ramThrottleMs"`
	RawJSON               json.RawMessage `json:"rawJson,omitempty"`
	IngestedAt            time.Time       `json:"ingestedAt"`
}

// Validate returns a *ValidationError describing every invalid telemetry field.
func (r RunTelemetry) Validate() error {
	var v ValidationError
	requireField(&v, "runId", r.RunID)
	requireField(&v, "sessionId", r.SessionID)
	requireField(&v, "projectId", r.ProjectID)
	runRoles.collect(&v, "role", r.Role)
	requireTime(&v, "startedAt", r.StartedAt)
	requireTime(&v, "ingestedAt", r.IngestedAt)
	if r.EndedAt != nil {
		requireNotBefore(&v, "endedAt", r.StartedAt, *r.EndedAt)
	}
	requireNonNegative(&v, "durationMs", r.DurationMs)
	requireNonNegative(&v, "steps", r.Steps)
	requireNonNegative(&v, "maxSteps", r.MaxSteps)
	requireNonNegative(&v, "inputTokens", r.InputTokens)
	requireNonNegative(&v, "cacheReadTokens", r.CacheReadTokens)
	requireNonNegative(&v, "cacheWriteTokens", r.CacheWriteTokens)
	requireNonNegative(&v, "outputTokens", r.OutputTokens)
	requireFinite(&v, "estimatedCostUsd", r.EstimatedCostUSD)
	requireNonNegative(&v, "estimatedCostUsd", r.EstimatedCostUSD)
	requireNonNegative(&v, "prefixDriftCount", r.PrefixDriftCount)
	requireNonNegative(&v, "brokerCacheHits", r.BrokerCacheHits)
	requireNonNegative(&v, "brokerCacheMisses", r.BrokerCacheMisses)
	requireNonNegative(&v, "brokerCacheRejections", r.BrokerCacheRejections)
	requireNonNegative(&v, "codemodeSearchCalls", r.CodemodeSearchCalls)
	requireNonNegative(&v, "codemodeExecCalls", r.CodemodeExecCalls)
	requireNonNegative(&v, "codemodeHostCalls", r.CodemodeHostCalls)
	requireNonNegative(&v, "preflightRejects", r.PreflightRejects)
	requireNonNegative(&v, "sandboxOomKills", r.SandboxOOMKills)
	requireNonNegative(&v, "sandboxTimeouts", r.SandboxTimeouts)
	requireNonNegative(&v, "outputSpillCount", r.OutputSpillCount)
	requireNonNegative(&v, "policyDenies", r.PolicyDenies)
	requireNonNegative(&v, "loopBreakerTrips", r.LoopBreakerTrips)
	requireNonNegative(&v, "compactionCount", r.CompactionCount)
	requireNonNegative(&v, "execQueueWaitMs", r.ExecQueueWaitMs)
	requireNonNegative(&v, "ramThrottleMs", r.RAMThrottleMs)
	requireJSON(&v, "rawJson", r.RawJSON)
	return v.err()
}

// TranscriptChunk is one stored slice of an agent transcript, tagged with its
// origin so that transcripts from different harnesses can be merged.
type TranscriptChunk struct {
	TranscriptID string    `json:"transcriptId"`
	SessionID    string    `json:"sessionId"`
	ProjectID    string    `json:"projectId"`
	WorkID       string    `json:"workId,omitempty"`
	Source       string    `json:"source"`
	Role         string    `json:"role"`
	Content      string    `json:"content"`
	CreatedAt    time.Time `json:"createdAt"`
}

// Validate returns a *ValidationError describing every invalid transcript chunk field.
func (t TranscriptChunk) Validate() error {
	var v ValidationError
	requireField(&v, "transcriptId", t.TranscriptID)
	requireField(&v, "sessionId", t.SessionID)
	requireField(&v, "projectId", t.ProjectID)
	requireField(&v, "source", t.Source)
	requireField(&v, "role", t.Role)
	if t.Content == "" {
		v.add("content", "is required")
	}
	requireTime(&v, "createdAt", t.CreatedAt)
	return v.err()
}

// TelemetrySink stores completed run telemetry records.
type TelemetrySink interface {
	RecordTelemetry(ctx context.Context, rec RunTelemetry) error
}

// EventSink publishes domain event envelopes on the ordered event stream.
type EventSink interface {
	EmitEvent(ctx context.Context, ev Event) error
}

// AgentStreamEventKind classifies an incremental agent stream event.
type AgentStreamEventKind string

const (
	// StreamEventText is visible assistant text.
	StreamEventText AgentStreamEventKind = "text"
	// StreamEventThinking is non-visible model reasoning.
	StreamEventThinking AgentStreamEventKind = "thinking"
	// StreamEventToolCall is a request to run a tool.
	StreamEventToolCall AgentStreamEventKind = "tool_call"
	// StreamEventToolResult is the result of a tool call.
	StreamEventToolResult AgentStreamEventKind = "tool_result"
	// StreamEventFileChange reports a file created, edited, or deleted.
	StreamEventFileChange AgentStreamEventKind = "file_change"
	// StreamEventPermissionRequest asks for a gated permission.
	StreamEventPermissionRequest AgentStreamEventKind = "permission_request"
	// StreamEventSubagentReport is a report produced by a subagent.
	StreamEventSubagentReport AgentStreamEventKind = "subagent_report"
	// StreamEventStatus reports a lifecycle state change.
	StreamEventStatus AgentStreamEventKind = "status"
	// StreamEventError reports a failed step.
	StreamEventError AgentStreamEventKind = "error"
)

var agentStreamEventKinds = newEnumSet("kind",
	StreamEventText, StreamEventThinking, StreamEventToolCall, StreamEventToolResult,
	StreamEventFileChange, StreamEventPermissionRequest, StreamEventSubagentReport,
	StreamEventStatus, StreamEventError)

// AgentStreamEventKindValues returns every defined stream event kind.
func AgentStreamEventKindValues() []AgentStreamEventKind { return agentStreamEventKinds.Values() }

// IsValid reports whether k is a defined stream event kind.
func (k AgentStreamEventKind) IsValid() bool { return agentStreamEventKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined stream event kind.
func (k AgentStreamEventKind) Validate() error { return agentStreamEventKinds.Validate(k) }

// AgentStreamEvent is one incremental event in a live agent session stream.
type AgentStreamEvent struct {
	ID          string               `json:"id"`
	SessionID   string               `json:"sessionId"`
	WorkID      string               `json:"workId,omitempty"`
	TurnID      string               `json:"turnId,omitempty"`
	Seq         int64                `json:"seq"`
	Kind        AgentStreamEventKind `json:"kind"`
	Actor       string               `json:"actor,omitempty"`
	Model       string               `json:"model,omitempty"`
	Title       string               `json:"title,omitempty"`
	Text        string               `json:"text,omitempty"`
	ToolName    string               `json:"toolName,omitempty"`
	ToolCallID  string               `json:"toolCallId,omitempty"`
	ToolInput   json.RawMessage      `json:"toolInput,omitempty"`
	ToolOutput  string               `json:"toolOutput,omitempty"`
	FilePath    string               `json:"filePath,omitempty"`
	DiffSummary string               `json:"diffSummary,omitempty"`
	IsError     bool                 `json:"isError"`
	DurationMs  int64                `json:"durationMs"`
	Timestamp   time.Time            `json:"timestamp"`
}

// Validate returns a *ValidationError describing every invalid stream event field.
func (e AgentStreamEvent) Validate() error {
	var v ValidationError
	requireField(&v, "id", e.ID)
	requireField(&v, "sessionId", e.SessionID)
	requireNonNegative(&v, "seq", e.Seq)
	agentStreamEventKinds.collect(&v, "kind", e.Kind)
	requireJSON(&v, "toolInput", e.ToolInput)
	requireNonNegative(&v, "durationMs", e.DurationMs)
	requireTime(&v, "timestamp", e.Timestamp)
	return v.err()
}

// TurnWorkGroupStatus is the state of a collapsed turn work group or step.
type TurnWorkGroupStatus string

const (
	// TurnStatusRunning marks work that is still executing.
	TurnStatusRunning TurnWorkGroupStatus = "running"
	// TurnStatusCompleted marks work that finished successfully.
	TurnStatusCompleted TurnWorkGroupStatus = "completed"
	// TurnStatusFailed marks work that ended with an error.
	TurnStatusFailed TurnWorkGroupStatus = "failed"
	// TurnStatusCancelled marks work that was cancelled before completion.
	TurnStatusCancelled TurnWorkGroupStatus = "cancelled"
)

var turnWorkGroupStatuses = newEnumSet("status",
	TurnStatusRunning, TurnStatusCompleted, TurnStatusFailed, TurnStatusCancelled)

// TurnWorkGroupStatusValues returns every defined turn work group status.
func TurnWorkGroupStatusValues() []TurnWorkGroupStatus { return turnWorkGroupStatuses.Values() }

// IsValid reports whether s is a defined turn work group status.
func (s TurnWorkGroupStatus) IsValid() bool { return turnWorkGroupStatuses.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined turn work group status.
func (s TurnWorkGroupStatus) Validate() error { return turnWorkGroupStatuses.Validate(s) }

// TurnWorkStep is one step of a collapsed work group shown in the transcript UI.
type TurnWorkStep struct {
	ID         string              `json:"id"`
	Kind       string              `json:"kind,omitempty"`
	Label      string              `json:"label"`
	Detail     string              `json:"detail,omitempty"`
	DurationMs int64               `json:"durationMs"`
	Status     TurnWorkGroupStatus `json:"status"`
	FilePath   string              `json:"filePath,omitempty"`
	ToolName   string              `json:"toolName,omitempty"`
	Input      string              `json:"input,omitempty"`
	Output     string              `json:"output,omitempty"`
	Diff       string              `json:"diff,omitempty"`
	IsError    bool                `json:"isError,omitempty"`
}

// Validate returns a *ValidationError describing every invalid turn work step field.
func (s TurnWorkStep) Validate() error {
	var v ValidationError
	requireField(&v, "id", s.ID)
	requireField(&v, "label", s.Label)
	requireNonNegative(&v, "durationMs", s.DurationMs)
	turnWorkGroupStatuses.collect(&v, "status", s.Status)
	return v.err()
}

// SubagentResultCard summarises one subagent run inside a collapsed work group.
type SubagentResultCard struct {
	RunID      string        `json:"runId"`
	WorkID     string        `json:"workId,omitempty"`
	Role       string        `json:"role"`
	Model      string        `json:"model,omitempty"`
	Title      string        `json:"title"`
	Verdict    ReviewVerdict `json:"verdict,omitempty"`
	Summary    string        `json:"summary,omitempty"`
	BranchName string        `json:"branchName,omitempty"`
	PRURL      string        `json:"prUrl,omitempty"`
	DurationMs int64         `json:"durationMs"`
}

// Validate returns a *ValidationError describing every invalid subagent result field.
// Verdict is optional because worker runs carry no review verdict.
func (c SubagentResultCard) Validate() error {
	var v ValidationError
	requireField(&v, "runId", c.RunID)
	runRoles.collect(&v, "role", c.Role)
	requireField(&v, "title", c.Title)
	if c.Verdict != "" {
		reviewVerdicts.collect(&v, "verdict", c.Verdict)
	}
	requireNonNegative(&v, "durationMs", c.DurationMs)
	return v.err()
}

// TurnWorkGroup is the collapsed action block that groups the steps and
// subagent results of a single turn in the transcript UI.
type TurnWorkGroup struct {
	ID              string               `json:"id"`
	SessionID       string               `json:"sessionId"`
	TurnID          string               `json:"turnId,omitempty"`
	Title           string               `json:"title"`
	Status          TurnWorkGroupStatus  `json:"status"`
	StartedAt       time.Time            `json:"startedAt"`
	EndedAt         *time.Time           `json:"endedAt,omitempty"`
	DurationMs      int64                `json:"durationMs"`
	Collapsed       bool                 `json:"collapsed"`
	Steps           []TurnWorkStep       `json:"steps,omitempty"`
	SubagentResults []SubagentResultCard `json:"subagentResults,omitempty"`
}

// Validate returns a *ValidationError describing every invalid work group field.
func (g TurnWorkGroup) Validate() error {
	var v ValidationError
	requireField(&v, "id", g.ID)
	requireField(&v, "sessionId", g.SessionID)
	requireField(&v, "title", g.Title)
	turnWorkGroupStatuses.collect(&v, "status", g.Status)
	requireTime(&v, "startedAt", g.StartedAt)
	if g.EndedAt != nil {
		requireNotBefore(&v, "endedAt", g.StartedAt, *g.EndedAt)
	}
	requireNonNegative(&v, "durationMs", g.DurationMs)
	for i, step := range g.Steps {
		v.absorb(fmt.Sprintf("steps[%d]", i), step.Validate())
	}
	for i, result := range g.SubagentResults {
		v.absorb(fmt.Sprintf("subagentResults[%d]", i), result.Validate())
	}
	return v.err()
}
