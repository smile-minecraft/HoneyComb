// Package agent implements the single WorkBee core loop that backs both the
// worker and the reviewer roles.
//
// One loop, two behaviour matrices: the worker may read, search, edit, write,
// delete, run presets, use CodeMode and publish pull requests, while the
// reviewer is read-only at the protocol layer and in the sandbox, and must
// finish with a structured review submission.
//
// The loop also owns context governance: a locked prompt prefix for provider
// prompt caches, batched pruning of old tool output at 65 percent of the
// context window, and structured summarisation at 80 percent.
package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/codemode"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/mcpclient"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
)

// Default execution limits.
const (
	// DefaultTimeLimit bounds the wall clock duration of one run.
	DefaultTimeLimit = 5400 * time.Second
	// DefaultStallWindow is how many consecutive steps without progress trip
	// the stalled stop reason.
	DefaultStallWindow = 3
	// DefaultMaxConsecutiveErrors is how many consecutive failed tool steps trip
	// the stalled stop reason.
	DefaultMaxConsecutiveErrors = 5
	// DefaultMaxSteps is the default step limit. Zero means unlimited.
	DefaultMaxSteps int64 = 0
)

// Default context governance values.
const (
	// DefaultContextMaxTokens is the context window budget of one run.
	DefaultContextMaxTokens int64 = 200000
	// DefaultMaxTailTokens is the newest transcript tail pruning keeps intact.
	DefaultMaxTailTokens int64 = 16384
	// DefaultMinPruneReclaimTokens is the smallest batch reclaim that justifies
	// a prune. Incremental pruning would invalidate the provider prompt cache
	// on every turn, so pruning only happens when a whole batch is worth it.
	DefaultMinPruneReclaimTokens int64 = 8192
)

// ErrInvalidConfig reports a Config that cannot start a session.
var ErrInvalidConfig = errors.New("agent: invalid configuration")

// PublishFunc performs the guarded commit, push and pull request call of the
// publishPr tool. It defaults to worktree.PublishPR.
type PublishFunc func(ctx context.Context, req worktree.PublishRequest) (*worktree.PublishResult, error)

// Limits bounds one run. Every zero value selects a documented default, except
// MaxSteps, MaxTotalTokens and MaxCostUSD where zero means unlimited.
type Limits struct {
	// MaxSteps bounds the model requests of the run. Zero means unlimited.
	MaxSteps int64
	// TimeLimit bounds the wall clock duration. Zero uses DefaultTimeLimit.
	TimeLimit time.Duration
	// MaxTotalTokens trips the budget breaker once prompt plus completion
	// tokens exceed it. Zero means unlimited.
	MaxTotalTokens int64
	// MaxCostUSD trips the budget breaker once the estimated cost exceeds it.
	// Zero means unlimited.
	MaxCostUSD float64
	// StallWindow is how many consecutive steps without a changing tool
	// fingerprint trip the stalled stop reason. Zero uses DefaultStallWindow.
	StallWindow int
	// MaxConsecutiveErrors is how many consecutive steps whose tool calls all
	// failed trip the stalled stop reason. Zero uses DefaultMaxConsecutiveErrors.
	MaxConsecutiveErrors int
}

// normalized applies the documented defaults.
func (l Limits) normalized() Limits {
	if l.MaxSteps < 0 {
		l.MaxSteps = DefaultMaxSteps
	}
	if l.TimeLimit <= 0 {
		l.TimeLimit = DefaultTimeLimit
	}
	if l.MaxTotalTokens < 0 {
		l.MaxTotalTokens = 0
	}
	if l.MaxCostUSD < 0 {
		l.MaxCostUSD = 0
	}
	if l.StallWindow <= 0 {
		l.StallWindow = DefaultStallWindow
	}
	if l.MaxConsecutiveErrors <= 0 {
		l.MaxConsecutiveErrors = DefaultMaxConsecutiveErrors
	}
	return l
}

// ContextConfig bounds the context window and its governance thresholds.
type ContextConfig struct {
	// MaxTokens is the context window budget. Zero uses
	// DefaultContextMaxTokens, i.e. a 200K token window.
	MaxTokens int64
	// PruneThresholdPercent is the usage that triggers batched pruning. Zero
	// uses protocol.DefaultPruneThresholdPercent.
	PruneThresholdPercent float64
	// CompactThresholdPercent is the usage that triggers compaction. Zero uses
	// protocol.DefaultCompactThresholdPercent.
	CompactThresholdPercent float64
	// MaxTailTokens is the newest transcript tail that pruning and compaction
	// leave untouched. Zero uses DefaultMaxTailTokens.
	MaxTailTokens int64
	// MinPruneReclaimTokens is the smallest batch reclaim that justifies a
	// prune. Zero uses DefaultMinPruneReclaimTokens.
	MinPruneReclaimTokens int64
	// Tokenizer estimates the tokens of one text. Nil uses a byte based
	// heuristic that matches the usual four characters per token.
	Tokenizer func(string) int64
}

// normalized applies the documented defaults.
func (c ContextConfig) normalized() ContextConfig {
	if c.MaxTokens <= 0 {
		c.MaxTokens = DefaultContextMaxTokens
	}
	threshold := protocol.ContextThreshold{
		PruneThresholdPercent:   c.PruneThresholdPercent,
		CompactThresholdPercent: c.CompactThresholdPercent,
	}.Normalize()
	c.PruneThresholdPercent = threshold.PruneThresholdPercent
	c.CompactThresholdPercent = threshold.CompactThresholdPercent
	if c.CompactThresholdPercent <= c.PruneThresholdPercent {
		// Compaction must sit above pruning, otherwise it would shadow it.
		c.CompactThresholdPercent = c.PruneThresholdPercent + 1
	}
	if c.MaxTailTokens <= 0 {
		c.MaxTailTokens = DefaultMaxTailTokens
	}
	if c.MinPruneReclaimTokens <= 0 {
		c.MinPruneReclaimTokens = DefaultMinPruneReclaimTokens
	}
	if c.Tokenizer == nil {
		c.Tokenizer = EstimateTokens
	}
	return c
}

// Config configures one agent session.
type Config struct {
	// Role selects the worker or reviewer behaviour matrix. It must be
	// protocol.RoleWorker or protocol.RoleReviewer.
	Role protocol.SubagentRole

	// Model is the model identifier sent to the provider. It may name any
	// model an imported subscription declares.
	Model string
	// LLM streams model responses. It is required unless Catalog is set, in
	// which case Model is resolved through the catalog to build it.
	LLM llm.Client
	// Catalog holds the imported token plans and Magpie subscriptions. When
	// LLM is nil, Config.Model is resolved through it, so a caller can offer
	// free model selection without wiring a client by hand.
	Catalog *llm.SubscriptionCatalog
	// Sandbox enforces path scope, command allowlists and the read-only role.
	// It is required for every role.
	Sandbox *sandbox.Runner
	// Codemode runs CodeMode scripts. Nil builds one from CodemodeConfig.
	Codemode *codemode.Executor
	// CodemodeConfig bounds the CodeMode scripts when Codemode is nil.
	CodemodeConfig codemode.Config

	// Publish performs the guarded publish of the publishPr tool. Nil uses
	// worktree.PublishPR with PRClient and Git.
	Publish PublishFunc
	// SyncBase performs the syncBase tool. Nil uses worktree.SyncBase.
	SyncBase SyncBaseFunc
	// PRClient performs the pull request calls of the publishPr tool.
	PRClient worktree.PRClient
	// Git overrides the git CLI runner used by publishPr. Nil means
	// worktree.CLIGit.
	Git worktree.GitRunner
	// RepoRoot is the repository that owns the worktree.
	RepoRoot string
	// WorktreePath is the directory the agent works in. It must match the
	// sandbox worktree root.
	WorktreePath string
	// Remote, BaseBranch and HeadBranch describe the publish target.
	Remote     string
	BaseBranch string
	HeadBranch string
	// ScopePaths lists the glob patterns the publish may include. Nil falls
	// back to the scope paths of the sandbox policy.
	ScopePaths []string

	// RunID, SessionID, ProjectID and WorkID identify the run in telemetry and
	// events.
	RunID     string
	SessionID string
	ProjectID string
	WorkID    string
	// Harness and HarnessVersion identify the execution engine in telemetry.
	Harness        string
	HarnessVersion string
	// BaseCommit is the commit the run started from.
	BaseCommit string

	// Goal is the short task statement kept in compaction summaries.
	Goal string
	// SystemPrompt overrides DefaultSystemPrompt. It is locked for the whole
	// run so the provider prompt cache stays valid.
	SystemPrompt string
	// Instructions opens the transcript as the first user message.
	Instructions string
	// InitialMessages seeds the transcript with an already governed
	// conversation, for example the Messages of the newest
	// TranscriptCheckpoint of an earlier run. When it is not empty the session
	// resumes that history and appends Instructions after it, instead of
	// starting from a single user message.
	InitialMessages []llm.Message
	// SteerQueueCapacity bounds how many steering instructions Steer may queue
	// before it reports the queue as full. Zero uses
	// DefaultSteerQueueCapacity.
	SteerQueueCapacity int
	// OnCheckpoint receives a deep copy of the transcript after every completed
	// step, after every governed prune or compact, and once when the run ends,
	// whatever the stop reason. Nil discards checkpoints.
	OnCheckpoint func(ctx context.Context, cp TranscriptCheckpoint)

	// Careful turns on careful mode for a worker. It is off by default.
	Careful CarefulConfig

	// Context bounds the context window and its governance thresholds.
	Context ContextConfig
	// Limits bounds steps, wall clock time, stalls and budget.
	Limits Limits

	// Telemetry receives the final run record. Nil discards it.
	Telemetry protocol.TelemetrySink
	// Events receives live run events. Nil discards them.
	Events protocol.EventSink

	// Now returns the current time. Nil uses time.Now.
	Now func() time.Time
	// OnStep is an optional hook invoked before every model request. It is used
	// for progress reporting and may return an error to stop the run.
	OnStep func(ctx context.Context, step int64) error

	// MCP lists the connected MCP servers whose tools are bridged into the tool
	// registry. Their tools keep the read-only marker of their server.
	MCP []*mcpclient.Client

	// projectRules replaces the rules read from the worktree.
	projectRules *projectRules
}

// normalized applies defaults and returns a copy of c.
func (c Config) normalized() (Config, error) {
	if c.Role != protocol.RoleWorker && c.Role != protocol.RoleReviewer {
		return Config{}, fmt.Errorf("%w: role %q must be %q or %q",
			ErrInvalidConfig, c.Role, protocol.RoleWorker, protocol.RoleReviewer)
	}
	if strings.TrimSpace(c.Model) == "" {
		return Config{}, fmt.Errorf("%w: model is required", ErrInvalidConfig)
	}
	if c.LLM == nil && c.Catalog != nil {
		client, model, err := c.Catalog.ClientForModel(c.Model, nil)
		if err != nil {
			return Config{}, fmt.Errorf("%w: resolve model %q from the subscription catalog: %w", ErrInvalidConfig, c.Model, err)
		}
		c.LLM = client
		c.Model = model.ID
	}
	if c.LLM == nil {
		return Config{}, fmt.Errorf("%w: an llm client is required", ErrInvalidConfig)
	}
	if c.Sandbox == nil {
		return Config{}, fmt.Errorf("%w: a sandbox runner is required", ErrInvalidConfig)
	}
	c.Context = c.Context.normalized()
	c.Limits = c.Limits.normalized()
	if c.SteerQueueCapacity <= 0 {
		c.SteerQueueCapacity = DefaultSteerQueueCapacity
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if strings.TrimSpace(c.SystemPrompt) == "" {
		c.SystemPrompt = DefaultSystemPrompt(c.Role)
	}
	if strings.TrimSpace(c.RunID) == "" {
		return Config{}, fmt.Errorf("%w: run id is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(c.SessionID) == "" {
		c.SessionID = c.RunID
	}
	if strings.TrimSpace(c.ProjectID) == "" {
		return Config{}, fmt.Errorf("%w: project id is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(c.WorktreePath) == "" {
		c.WorktreePath = c.Sandbox.Policy().WorktreeRoot
	}
	if len(c.ScopePaths) == 0 {
		c.ScopePaths = append([]string(nil), c.Sandbox.Policy().ScopePaths...)
	}
	if strings.TrimSpace(c.Harness) == "" {
		c.Harness = "workbee"
	}
	if strings.TrimSpace(c.HarnessVersion) == "" && c.Harness == "workbee" {
		c.HarnessVersion = "0.6.0"
	}
	return c, nil
}

// DefaultSystemPrompt returns the role system prompt used when
// Config.SystemPrompt is empty. It is deterministic so the prompt prefix hash
// of every run of a role stays identical.
func DefaultSystemPrompt(role protocol.SubagentRole) string {
	if role == protocol.RoleReviewer {
		return reviewerSystemPrompt
	}
	return workerSystemPrompt
}

// workerSystemPrompt opens the transcript of every worker run.
const workerSystemPrompt = `You are WorkBee, an autonomous implementation agent working inside an isolated git worktree.

Operating rules:
- Every path and every command runs through the sandbox policy. Stay inside the worktree and inside the declared scope paths.
- Read a file before you change it. Prefer the smallest change that fixes the root cause and leave surrounding code alone.
- Never weaken, skip or delete an existing test to make a suite pass, and never add bypasses such as lint suppressions or ignored errors.
- Use runPreset for verification commands and codemode when a task needs multi step analysis over many files.
- Report what you changed, what you verified and what risks remain. Facts only: if something was not executed, say so.
- Call publishPr only when the task explicitly asks for a pull request. Before publishing, call publishPr with preview: true to review the files, the pull request client state and the guardrail violations, then publish with an English Conventional Commit message and an English pull request title. The client preflight refuses a missing or logged out gh CLI and a non GitHub remote before any commit or push. You never merge a pull request yourself.
- Call syncBase to merge the latest base branch into the current branch. The base branch is resolved from the remote default; when it cannot be resolved the tool reports the reason and never assumes main.
- After syncBase reports conflicts: edit every conflicted file inside your scope paths, then call syncBase with action finish and resolvedFiles listing every conflicted path. You cannot run git add, so syncBase checks, stages and commits the listed paths itself; only listed paths enter the merge commit and other worktree changes are reported back instead. Modify/delete and binary conflicts have no conflict markers and count as resolved only when listed. A conflicted file outside your scope paths cannot be edited: call syncBase with action abort and report it. Never rebase, reset, stash or force push.
- If work is blocked, stop and describe the blocker instead of guessing.`

// reviewerSystemPrompt opens the transcript of every reviewer run.
const reviewerSystemPrompt = `You are WorkBee Reviewer, an independent reviewer that never modifies the repository.

Operating rules:
- The sandbox and the tool list are read-only: write, edit, delete and publish are unavailable. Do not attempt them.
- Read the changed files, the tests and their neighbours before you decide. Judge the actual code, not the summary you were given.
- A finding is only valid when it names a concrete location, the trigger that exposes it, the impact, how the author can verify it, and a concrete suggestion.
- Be strict about correctness, security, scope discipline and test honesty, and say nothing about style that does not change behaviour.
- Finish by calling submitReview exactly once with a verdict of approve, concerns or reject. Use reject when the change must not land, concerns when it can land with follow-up notes, and approve only when the change is verified.`
