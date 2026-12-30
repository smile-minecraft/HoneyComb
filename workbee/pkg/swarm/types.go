package swarm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// Harness identity reported by every bee run.
const (
	// Name is the harness name written to run telemetry.
	Name = "workbee"
	// Version is the WorkBee harness version written to run telemetry.
	Version = "0.6.0"
)

// Broker defaults. Every zero value of Config selects one of them.
const (
	// MaxConcurrentBees is how many bees one broker runs at the same time by
	// default. Further bees wait in the queue until a slot frees up.
	MaxConcurrentBees = 32
	// MaxHeavyExec is how many heavy commands one broker runs at the same time
	// by default. Further commands wait for a permit.
	MaxHeavyExec = 8
	// DefaultTimeLimit bounds one bee run when BudgetSpec.TimeLimit is zero.
	DefaultTimeLimit = 5400 * time.Second
	// DefaultRAMLowWatermarkBytes is the free memory below which the broker
	// holds new bees back until the probe reports recovery.
	DefaultRAMLowWatermarkBytes = 512 << 20
	// DefaultRAMPollInterval is how often the broker re-reads the memory probe
	// while a bee is held back by the low watermark.
	DefaultRAMPollInterval = 50 * time.Millisecond
)

// Errors returned by a broker.
var (
	// ErrBrokerClosed reports a broker that was already closed.
	ErrBrokerClosed = errors.New("swarm: broker is closed")
	// ErrRunNotFound reports an unknown run id.
	ErrRunNotFound = errors.New("swarm: run not found")
	// ErrDuplicateRun reports a run id that is already registered.
	ErrDuplicateRun = errors.New("swarm: run id is already in use")
	// ErrInvalidSpec reports a RunSpec that cannot be executed.
	ErrInvalidSpec = errors.New("swarm: invalid run spec")
	// ErrExecQueue reports a heavy command whose exec permit was not acquired.
	ErrExecQueue = errors.New("swarm: heavy exec permit was not acquired")
	// ErrRunNotSteerable reports a Steer call on a run that is not executing a
	// session right now, either because it is still queued or because it
	// already ended.
	ErrRunNotSteerable = errors.New("swarm: run is not accepting steering")
)

// RunState is the lifecycle state of one bee run.
type RunState string

const (
	// StateQueued reports a bee that has not started executing yet because the
	// concurrency cap or the memory watermark holds it back.
	StateQueued RunState = "queued"
	// StateRunning reports a bee that is executing.
	StateRunning RunState = "running"
	// StateCompleted reports a bee that finished with a normal stop reason.
	StateCompleted RunState = "completed"
	// StateFailed reports a bee whose run returned an error.
	StateFailed RunState = "failed"
	// StateCanceled reports a bee that was canceled by its caller.
	StateCanceled RunState = "canceled"
)

// Terminal reports whether the state ends the run.
func (s RunState) Terminal() bool {
	return s == StateCompleted || s == StateFailed || s == StateCanceled
}

// BudgetSpec bounds one bee run. A zero value means unlimited, except
// TimeLimit where zero selects DefaultTimeLimit.
type BudgetSpec struct {
	// MaxSteps bounds the model requests of the run. Zero means unlimited.
	MaxSteps int64
	// TimeLimit bounds the wall clock duration of the run. Zero selects
	// DefaultTimeLimit.
	TimeLimit time.Duration
	// MaxTotalTokens bounds the prompt plus completion tokens. Zero means
	// unlimited.
	MaxTotalTokens int64
	// MaxCostUSD bounds the estimated cost of the run. Zero means unlimited.
	MaxCostUSD float64
}

// normalized applies the documented defaults and drops impossible values.
func (b BudgetSpec) normalized() BudgetSpec {
	if b.MaxSteps < 0 {
		b.MaxSteps = 0
	}
	if b.TimeLimit <= 0 {
		b.TimeLimit = DefaultTimeLimit
	}
	if b.MaxTotalTokens < 0 {
		b.MaxTotalTokens = 0
	}
	if b.MaxCostUSD < 0 {
		b.MaxCostUSD = 0
	}
	return b
}

// RunSpec describes one bee run handed to Broker.Spawn.
type RunSpec struct {
	// RunID identifies the run. Empty generates an id.
	RunID string
	// ProjectID and WorkID attribute the run to a project and a work item. An
	// empty ProjectID defaults to the base name of WorktreePath, because the
	// harness always records the project of a run.
	ProjectID string
	WorkID    string
	// Role selects the worker or reviewer behaviour matrix.
	Role protocol.SubagentRole
	// Model is the model identifier sent to the provider.
	Model string
	// Prompt is the task statement handed to the model. It never carries a
	// tracking comment.
	Prompt string
	// WorktreePath is the directory the bee works in. It is required.
	WorktreePath string
	// BranchName is the head branch the run may publish.
	BranchName string
	// ScopePaths lists the glob patterns the bee may touch.
	ScopePaths []string
	// AllowedPresets lists the command presets the sandbox allows.
	AllowedPresets []string
	// LocalIPC lets macOS seatbelt sandboxes bind and connect loopback
	// TCP/UDP, bind/connect unix sockets in writable directories and allocate
	// PTYs. It is off by default; Linux and Windows reject it.
	LocalIPC bool
	// Careful makes a worker name what can go wrong before it changes files,
	// prove the tests it names, and pass an independent review before it
	// publishes. It is off by default and changes nothing about a reviewer.
	Careful bool
	// Budget bounds the run.
	Budget BudgetSpec
	// MCPServers lists the MCP servers the bee may call.
	MCPServers []protocol.MCPServerSpec
	// EventSink receives the live run events. Nil falls back to the broker
	// default sink.
	EventSink protocol.EventSink
	// TelemetrySink receives the final run record. Nil falls back to the broker
	// default sink.
	TelemetrySink protocol.TelemetrySink
	// InitialMessages seeds the bee transcript with an already governed
	// conversation, for example the checkpoint messages of an earlier run of
	// the same session. When it is not empty the bee resumes that history and
	// appends Prompt after it instead of starting from an empty transcript.
	InitialMessages []llm.Message
	// OnCheckpoint receives a deep copy of the transcript after every completed
	// step, after every governed prune or compact and once when the run ends,
	// whatever the stop reason. Nil discards checkpoints.
	OnCheckpoint func(ctx context.Context, cp agent.TranscriptCheckpoint)
}

// normalized validates the spec, applies defaults and copies every slice so a
// caller can never mutate a running spec.
func (s RunSpec) normalized() (RunSpec, error) {
	out := s
	if out.Role == "" {
		out.Role = protocol.RoleWorker
	}
	if !out.Role.IsValid() {
		return RunSpec{}, fmt.Errorf("%w: role %q is not a worker or reviewer role", ErrInvalidSpec, s.Role)
	}
	if strings.TrimSpace(out.Prompt) == "" {
		return RunSpec{}, fmt.Errorf("%w: prompt is required", ErrInvalidSpec)
	}
	if strings.TrimSpace(out.WorktreePath) == "" {
		return RunSpec{}, fmt.Errorf("%w: worktree path is required", ErrInvalidSpec)
	}
	if strings.TrimSpace(out.RunID) == "" {
		out.RunID = newRunID()
	}
	out.ProjectID = strings.TrimSpace(out.ProjectID)
	if out.ProjectID == "" {
		out.ProjectID = defaultProjectID(out.WorktreePath)
	}
	out.WorkID = strings.TrimSpace(out.WorkID)
	out.BranchName = strings.TrimSpace(out.BranchName)
	out.ScopePaths = append([]string(nil), s.ScopePaths...)
	out.AllowedPresets = append([]string(nil), s.AllowedPresets...)
	out.MCPServers = append([]protocol.MCPServerSpec(nil), s.MCPServers...)
	out.InitialMessages = append([]llm.Message(nil), s.InitialMessages...)
	out.Budget = s.Budget.normalized()
	return out, nil
}

// defaultProjectID derives a project identifier from a worktree path.
func defaultProjectID(worktreePath string) string {
	cleaned := filepath.Clean(strings.TrimSpace(worktreePath))
	base := filepath.Base(cleaned)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "workbee"
	}
	return base
}

// newRunID generates a random run identifier.
func newRunID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("run-%d", time.Now().UnixNano())
	}
	return "run-" + hex.EncodeToString(buf[:])
}

// RunStatus is the observable state of one bee run.
type RunStatus struct {
	RunID     string                `json:"runId"`
	ProjectID string                `json:"projectId,omitempty"`
	WorkID    string                `json:"workId,omitempty"`
	Role      protocol.SubagentRole `json:"role"`
	Model     string                `json:"model,omitempty"`
	State     RunState              `json:"state"`

	WorktreePath string `json:"worktreePath,omitempty"`
	BranchName   string `json:"branchName,omitempty"`

	StartedAt  time.Time  `json:"startedAt"`
	EndedAt    *time.Time `json:"endedAt,omitempty"`
	DurationMs int64      `json:"durationMs"`

	StopReason string `json:"stopReason,omitempty"`
	StopDetail string `json:"stopDetail,omitempty"`
	Error      string `json:"error,omitempty"`

	Steps            int64    `json:"steps"`
	InputTokens      int64    `json:"inputTokens"`
	OutputTokens     int64    `json:"outputTokens"`
	EstimatedCostUSD float64  `json:"estimatedCostUsd"`
	ModifiedFiles    []string `json:"modifiedFiles,omitempty"`
	FinalMessage     string   `json:"finalMessage,omitempty"`

	ExecQueueWaitMs int64 `json:"execQueueWaitMs"`
	RAMThrottleMs   int64 `json:"ramThrottleMs"`
}

// RunHandle is the receipt of one spawned bee.
type RunHandle struct {
	// RunID identifies the spawned run.
	RunID string `json:"runId"`
	// State is the state at the moment of the spawn, either queued or running.
	State RunState `json:"state"`
	// StartedAt is the spawn timestamp of the run.
	StartedAt time.Time `json:"startedAt"`

	done   <-chan struct{}
	broker *LocalBroker
}

// Done closes once the bee goroutine finished, successfully or not.
func (h RunHandle) Done() <-chan struct{} { return h.done }

// Wait blocks until the run finished or ctx is done.
func (h RunHandle) Wait(ctx context.Context) (RunStatus, error) {
	if h.broker == nil || h.done == nil {
		return RunStatus{RunID: h.RunID}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-h.done:
		return h.broker.Status(ctx, h.RunID)
	case <-ctx.Done():
		return RunStatus{}, ctx.Err()
	}
}

// BrokerMetrics is the broker wide observability snapshot.
type BrokerMetrics struct {
	ActiveBees        int `json:"activeBees"`
	QueuedBees        int `json:"queuedBees"`
	MaxConcurrentBees int `json:"maxConcurrentBees"`

	ExecSemaphoreInUse       int     `json:"execSemaphoreInUse"`
	ExecSemaphoreCapacity    int     `json:"execSemaphoreCapacity"`
	ExecSemaphoreQueued      int     `json:"execSemaphoreQueued"`
	ExecSemaphoreUtilization float64 `json:"execSemaphoreUtilization"`
	ExecSemaphorePeak        int     `json:"execSemaphorePeak"`
	ExecAcquires             int64   `json:"execAcquires"`
	ExecQueueWaitMs          int64   `json:"execQueueWaitMs"`
	ExecMaxQueueWaitMs       int64   `json:"execMaxQueueWaitMs"`

	RAMThrottleMs   int64  `json:"ramThrottleMs"`
	RAMLowWatermark uint64 `json:"ramLowWatermarkBytes"`

	SpawnedTotal   int64 `json:"spawnedTotal"`
	CompletedTotal int64 `json:"completedTotal"`
	FailedTotal    int64 `json:"failedTotal"`
	CanceledTotal  int64 `json:"canceledTotal"`
	UptimeMs       int64 `json:"uptimeMs"`
}
