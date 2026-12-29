package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	hive "github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Sentinel errors returned by the supervision tree. Every wrapped error keeps
// one of these in its chain, so a caller can classify a failure without
// matching on message text.
var (
	// ErrInvalidConfig reports a configuration that cannot drive the tree.
	ErrInvalidConfig = errors.New("orchestrator: invalid config")
	// ErrClosed reports a call on a supervisor that was closed.
	ErrClosed = errors.New("orchestrator: supervisor is closed")
	// ErrKillSwitchEngaged reports a dispatch that the kill switch refused.
	ErrKillSwitchEngaged = errors.New("orchestrator: kill switch is engaged")
	// ErrUnknownBot reports a bot id that was never started.
	ErrUnknownBot = errors.New("orchestrator: unknown bot")
	// ErrSessionUnavailable reports a bot whose provider session could not be
	// opened or rebuilt.
	ErrSessionUnavailable = errors.New("orchestrator: bot session unavailable")
	// ErrReadOnlyRole reports work that would mutate state from a read-only role.
	ErrReadOnlyRole = errors.New("orchestrator: role is read-only")
	// ErrUnknownEscalation reports an escalation card id that does not exist.
	ErrUnknownEscalation = errors.New("orchestrator: unknown escalation card")
	// ErrInvalidTransition reports an escalation transition the state machine
	// refuses, including a repeated approval of the same card.
	ErrInvalidTransition = errors.New("orchestrator: invalid escalation transition")
	// ErrSameModelReviewer reports a reviewer that would run on the author's
	// model or instance.
	ErrSameModelReviewer = errors.New("orchestrator: reviewer must differ from the author instance and model")
	// ErrQuotaExceeded reports a run that a quota bucket canceled.
	ErrQuotaExceeded = errors.New("orchestrator: quota bucket exceeded")
	// ErrLaunchFailed reports a launcher that could not start a run.
	ErrLaunchFailed = errors.New("orchestrator: subagent launch failed")
)

// Defaults applied by Config.normalized. Every one of them can be overridden by
// the caller or the test.
const (
	// DefaultMaxSessionFailures is the consecutive bot session failure count
	// above which the supervisor raises a system alert.
	DefaultMaxSessionFailures = 3
	// DefaultMaxReviewRejects is the consecutive rejection count at which a lead
	// pauses a work item and escalates it to the human and the owning bot.
	DefaultMaxReviewRejects = 3
	// DefaultIdleTimeout is how long a project lead stays awake without work
	// before it freezes.
	DefaultIdleTimeout = 30 * time.Second
	// DefaultMaxParallelRuns bounds how many L3 runs one lead dispatches at once.
	DefaultMaxParallelRuns = 4
	// DefaultQuotaPollInterval is how often a running L3 run is re-measured
	// against its quota buckets. Every measurement reads the in-flight counters
	// of the run through the broker, so the interval is coarse on purpose: with
	// DefaultMaxParallelRuns runs in flight per lead, a 20ms poll spent fifty
	// broker round trips a second per run on the shared broker lock and starved
	// the other callers. 250ms keeps a run that passes its budget canceled
	// promptly while cutting that traffic by an order of magnitude, and a caller
	// that needs a tighter reaction still overrides QuotaPollInterval.
	DefaultQuotaPollInterval = 250 * time.Millisecond
	// DefaultMailboxCapacity is the number of pending actor messages a mailbox
	// buffers before a sender starts waiting.
	DefaultMailboxCapacity = 32
	// DefaultNoticeLimit bounds the notices one bot keeps for status reports.
	DefaultNoticeLimit = 32
	// DefaultHistoryTail is how many exchanges a handoff resume summary carries.
	DefaultHistoryTail = 4
	// DefaultWorkerModel is the model a worker runs on when the caller names no
	// model pool.
	DefaultWorkerModel = "claude-sonnet-4-5"
	// DefaultReviewerModel is the model a reviewer runs on when the caller names
	// no model pool. It deliberately differs from DefaultWorkerModel so the
	// heterogeneous review rule holds out of the box.
	DefaultReviewerModel = "gpt-5-codex"
)

// botRole is the run role every L1 bot executes under. It is checked through
// capbroker.IsReadOnlyRole before the bot is allowed to touch HiveWork.
const botRole = protocol.RunRoleBot

// Clock reports the current time. A nil clock selects time.Now.
type Clock func() time.Time

// WorkStore is the slice of the HiveWork engine the supervision tree drives.
// hivework/pkg/engine.Engine satisfies it; tests inject a deterministic fake.
type WorkStore interface {
	CreateWork(ctx context.Context, in hive.CreateWorkInput) (hive.Work, error)
	GetWork(ctx context.Context, workID string) (hive.WorkDetail, error)
	ListWork(ctx context.Context, in hive.ListWorkInput) ([]hive.Work, error)
	UpdateWork(ctx context.Context, in hive.UpdateWorkInput) (hive.Work, error)
	ReadyWork(ctx context.Context, in hive.ReadyWorkInput) (hive.ReadyResult, error)
	ReviewWork(ctx context.Context, in hive.ReviewWorkInput) (hive.ReviewResult, error)
}

// SessionConfig describes the provider session of one L1 bot.
type SessionConfig struct {
	// BotID is the stable identifier of the bot that owns the session.
	BotID string
	// DomainID is the domain the bot serves.
	DomainID string
	// ProviderID names the ACP provider, for example "claude" or "workbee".
	ProviderID string
	// Model selects the model when the provider supports model selection.
	Model string
	// Workdir is the session working directory handed to the provider.
	Workdir string
	// Goal is the objective carried into a handoff resume summary.
	Goal string
}

// SessionHostFactory builds the ACP session host of one bot. In production the
// ACP client is the host; tests inject a fake that never starts a process.
type SessionHostFactory interface {
	Host(ctx context.Context, cfg SessionConfig) (acp.SessionHost, error)
}

// HostFactoryFunc adapts a function to SessionHostFactory.
type HostFactoryFunc func(ctx context.Context, cfg SessionConfig) (acp.SessionHost, error)

// Host implements SessionHostFactory.
func (f HostFactoryFunc) Host(ctx context.Context, cfg SessionConfig) (acp.SessionHost, error) {
	return f(ctx, cfg)
}

// SessionReply is the answer a bot session produced for one message. The text
// of a turn reaches an observer through the provider event stream: the ACP
// session host reports a stop reason per prompt, so the reply carries the
// session identity and the resume path that produced it.
type SessionReply struct {
	// SessionID is the provider session the reply came from.
	SessionID string
	// StopReason is the provider stop reason of the turn.
	StopReason string
	// ResumeMode is the path that rebuilt the session before this reply, or
	// empty when the session was still healthy.
	ResumeMode acp.ResumeMode
}

// RunState is the terminal state of one L3 run.
type RunState string

const (
	// RunCompleted reports a run that finished with a normal stop reason.
	RunCompleted RunState = "completed"
	// RunFailed reports a run that returned an error.
	RunFailed RunState = "failed"
	// RunCanceled reports a run that was canceled by its caller or a budget.
	RunCanceled RunState = "canceled"
)

// RunBudget bounds one L3 run. A zero value means unlimited, except TimeLimit
// where zero selects defaultRunTimeLimit.
type RunBudget struct {
	MaxSteps       int64
	TimeLimit      time.Duration
	MaxTotalTokens int64
	MaxCostUSD     float64
}

// defaultRunTimeLimit bounds a run whose spec carries no explicit time limit.
const defaultRunTimeLimit = 30 * time.Minute

// normalized applies the documented default.
func (b RunBudget) normalized() RunBudget {
	out := b
	if out.MaxSteps < 0 {
		out.MaxSteps = 0
	}
	if out.TimeLimit <= 0 {
		out.TimeLimit = defaultRunTimeLimit
	}
	if out.MaxTotalTokens < 0 {
		out.MaxTotalTokens = 0
	}
	if out.MaxCostUSD < 0 {
		out.MaxCostUSD = 0
	}
	return out
}

// SubagentSpec describes one task-scoped worker or reviewer run.
type SubagentSpec struct {
	// RunID identifies the run. Empty generates one from the supervisor counter.
	RunID string
	// ProjectID and WorkID attribute the run to a project and a work item.
	ProjectID string
	WorkID    string
	// Role is the worker or reviewer matrix the run executes under.
	Role protocol.SubagentRole
	// Model is the model the run executes on.
	Model string
	// Instance names the concrete instance the run executes in. Two runs of the
	// same model must never share an instance, and a reviewer must never share
	// the instance of the worker it reviews.
	Instance string
	// Prompt is the task statement handed to the run.
	Prompt string
	// WorktreePath is the isolated checkout the run works in. It is required and
	// is never created or removed by the supervision tree.
	WorktreePath string
	// BranchName is the head branch the run may publish.
	BranchName string
	// ScopePaths lists the glob patterns the run may touch.
	ScopePaths []string
	// AllowedPresets lists the command presets the sandbox allows.
	AllowedPresets []string
	// Budget bounds the run.
	Budget RunBudget
}

// normalized applies the documented defaults and rejects an unusable spec.
func (s SubagentSpec) normalized(seq int64) (SubagentSpec, error) {
	out := s
	if !out.Role.IsValid() {
		return SubagentSpec{}, fmt.Errorf("%w: role %q is not a worker or reviewer role", ErrInvalidConfig, s.Role)
	}
	out.ProjectID = strings.TrimSpace(out.ProjectID)
	if out.ProjectID == "" {
		return SubagentSpec{}, fmt.Errorf("%w: project id is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(out.Prompt) == "" {
		return SubagentSpec{}, fmt.Errorf("%w: prompt is required", ErrInvalidConfig)
	}
	out.WorktreePath = strings.TrimSpace(out.WorktreePath)
	if out.WorktreePath == "" {
		return SubagentSpec{}, fmt.Errorf("%w: worktree path is required", ErrInvalidConfig)
	}
	out.Model = strings.TrimSpace(out.Model)
	if out.Model == "" {
		out.Model = DefaultWorkerModel
	}
	if strings.TrimSpace(out.Instance) == "" {
		out.Instance = out.Model
	}
	if strings.TrimSpace(out.RunID) == "" {
		out.RunID = fmt.Sprintf("run-%d", seq)
	}
	out.ScopePaths = append([]string(nil), s.ScopePaths...)
	out.AllowedPresets = append([]string(nil), s.AllowedPresets...)
	out.Budget = s.Budget.normalized()
	return out, nil
}

// Blocked reports whether a result stopped on a broken loop rather than on a
// finished task. A run reports it either through an explicit loop breaker flag or
// through a stalled stop reason of the bee harness.
func (r SubagentResult) Blocked() bool {
	switch r.StopReason {
	case "stalled", "blocked":
		return true
	default:
		return r.LoopBreaker
	}
}

// Verdict constants a reviewer result may carry.
const (
	// VerdictApprove accepts the reviewed work.
	VerdictApprove = "approve"
	// VerdictConcerns records a review that neither accepts nor rejects.
	VerdictConcerns = "concerns"
	// VerdictReject rejects the reviewed work and increments the reject streak.
	VerdictReject = "reject"
)

// SubagentResult is the terminal outcome of one L3 run.
type SubagentResult struct {
	RunID     string
	ProjectID string
	WorkID    string
	Role      protocol.SubagentRole
	Model     string
	Instance  string
	State     RunState
	// StopReason and StopDetail explain how the run ended.
	StopReason string
	StopDetail string
	// Error is the failure message of a failed run.
	Error string
	// Steps counts the model requests of the run.
	Steps int64
	// InputTokens and OutputTokens are the tokens the run consumed.
	InputTokens  int64
	OutputTokens int64
	// CostUSD is the estimated cost of the run.
	CostUSD float64
	// LoopBreaker reports that the run tripped its loop breaker.
	LoopBreaker bool
	// FinalMessage is the last assistant text of the run.
	FinalMessage string
	// ModifiedFiles lists the workspace paths the run changed.
	ModifiedFiles []string
	// Verdict is the structured review verdict of a reviewer run.
	Verdict string
	// WorktreePath is the isolated checkout the run worked in. The supervision
	// tree never deletes it, so a canceled or rejected run leaves its evidence
	// behind for the lead to inspect.
	WorktreePath string
	// QuotaExceeded reports that a quota bucket canceled the run.
	QuotaExceeded bool
	// StartedAt and EndedAt bound the run.
	StartedAt time.Time
	EndedAt   time.Time
}

// SubagentRun is the handle of one started task-scoped run.
type SubagentRun interface {
	// RunID identifies the run.
	RunID() string
	// Done closes once the run reached a terminal state.
	Done() <-chan struct{}
	// Result reports the terminal outcome. It is valid after Done closed.
	Result() SubagentResult
	// Progress reports the in-flight counters used to measure the run against
	// its quota buckets.
	Progress(ctx context.Context) SubagentProgress
	// Cancel stops the run while leaving its worktree in place.
	Cancel(ctx context.Context) error
}

// SubagentProgress is the in-flight measurement of one L3 run.
type SubagentProgress struct {
	Steps        int64
	InputTokens  int64
	OutputTokens int64
	CostUSD      float64
}

// TotalTokens reports the prompt plus completion tokens of the measurement.
func (p SubagentProgress) TotalTokens() int64 { return p.InputTokens + p.OutputTokens }

// SubagentLauncher starts task-scoped runs. The swarm broker adapter in
// swarm_launcher.go implements it in production; tests inject a fake.
type SubagentLauncher interface {
	Launch(ctx context.Context, spec SubagentSpec) (SubagentRun, error)
}

// LauncherFunc adapts a function to SubagentLauncher.
type LauncherFunc func(ctx context.Context, spec SubagentSpec) (SubagentRun, error)

// Launch implements SubagentLauncher.
func (f LauncherFunc) Launch(ctx context.Context, spec SubagentSpec) (SubagentRun, error) {
	return f(ctx, spec)
}

// BotConfig describes one persistent L1 domain bot.
type BotConfig struct {
	// DomainID identifies the domain the bot serves, for example "work".
	DomainID string
	// Name is the display name the bot signs its messages with.
	Name string
	// Avatar is the avatar reference the UI renders next to the bot name.
	Avatar string
	// ProviderID names the ACP provider of the bot session.
	ProviderID string
	// Model selects the model of the bot session when the provider supports it.
	Model string
	// Workdir is the session working directory.
	Workdir string
	// Goal is the objective carried into a handoff resume summary.
	Goal string
}

// normalized applies the documented defaults and rejects an unusable config.
func (c BotConfig) normalized() (BotConfig, error) {
	out := c
	out.DomainID = strings.TrimSpace(out.DomainID)
	if out.DomainID == "" {
		return BotConfig{}, fmt.Errorf("%w: bot domain id is required", ErrInvalidConfig)
	}
	out.Name = strings.TrimSpace(out.Name)
	if out.Name == "" {
		out.Name = out.DomainID
	}
	out.ProviderID = strings.TrimSpace(out.ProviderID)
	if out.ProviderID == "" {
		return BotConfig{}, fmt.Errorf("%w: provider id is required for bot %q", ErrInvalidConfig, out.DomainID)
	}
	return out, nil
}
