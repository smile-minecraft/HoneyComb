package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/codemode"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

// Run event kinds published to the configured EventSink. Payloads carry tool
// names, counters and sizes only: tool arguments and server credentials never
// reach an event.
const (
	// EventRunStarted marks the start of a run.
	EventRunStarted = "workbee.run.started"
	// EventRunStep marks one model request.
	EventRunStep = "workbee.run.step"
	// EventRunTool marks one tool call.
	EventRunTool = "workbee.run.tool"
	// EventRunPruned marks a batched prune of old tool output.
	EventRunPruned = "workbee.run.pruned"
	// EventRunCompacted marks a structured context compaction.
	EventRunCompacted = "workbee.run.compacted"
	// EventRunPrefixDrift marks an unexpected change of the locked prefix.
	EventRunPrefixDrift = "workbee.run.prefix_drift"
	// EventRunRiskList marks a risk list submitted in careful mode.
	EventRunRiskList = "workbee.run.risk_list"
	// EventRunReview marks the start or the end of an independent review.
	EventRunReview = "workbee.run.review"
	// EventRunSteered marks steering instructions injected between two steps.
	EventRunSteered = "workbee.run.steered"
	// EventRunFinished marks the end of a run.
	EventRunFinished = "workbee.run.finished"
)

// PullRequestResult records one publishPr outcome of the run.
type PullRequestResult struct {
	// Branch is the pushed head branch.
	Branch string
	// BaseBranch is the branch the pull request targets.
	BaseBranch string
	// URL is the pull request URL.
	URL string
	// Number is the pull request number, zero when the client did not report it.
	Number int
	// CommitSHA is the commit that carries the published change.
	CommitSHA string
	// Action is the publish action reported by the worktree package.
	Action string
}

// Counters are the monotonic totals of one run.
type Counters struct {
	// Steps counts the model requests the loop issued.
	Steps int64
	// InputTokens, OutputTokens, CacheReadTokens and CacheWriteTokens are the
	// provider reported token totals, prompt tokens including the cached prefix.
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	// EstimatedCostUSD is the estimated run cost from llm.EstimateCostUSD.
	EstimatedCostUSD float64
	// Compactions counts the structured transcript compactions.
	Compactions int64
	// Prunes counts the batched tool output prunes.
	Prunes int64
	// PrunedOutputs counts the individual tool outputs that were pruned.
	PrunedOutputs int64
	// PolicyDenies counts every tool call rejected by the role matrix, the
	// read-only tool policy or the sandbox policy.
	PolicyDenies int64
	// OutputSpillCount counts the outputs that spilled to disk.
	OutputSpillCount int64
	// LoopBreakerTrips counts the stalled or budget trips.
	LoopBreakerTrips int64
	// SandboxTimeouts and SandboxOOMKills count sandboxed command failures.
	SandboxTimeouts int64
	SandboxOOMKills int64
	// CodemodeSearchCalls, CodemodeExecCalls and CodemodeHostCalls count the
	// CodeMode host callbacks that were accepted.
	CodemodeSearchCalls int64
	CodemodeExecCalls   int64
	CodemodeHostCalls   int64
	// PrefixDriftCount counts the model requests whose prompt prefix no longer
	// matched the locked hash.
	PrefixDriftCount int64
}

// Session is the state of one agent run: the transcript, the tool registry,
// the governance counters and the observability sinks.
//
// Session is safe for concurrent use. The loop drives it from one goroutine
// while hooks, sinks and bridged MCP clients may run concurrently.
type Session struct {
	cfg        Config
	registry   *Registry
	sandbox    *sandbox.Runner
	codemode   *codemode.Executor
	governance *governance
	// careful is the state of careful mode, nil without it.
	careful *carefulMode
	// rules are the project rules the session opened with.
	rules projectRules

	mu                sync.Mutex
	systemPrompt      string
	prefixHash        string
	messages          []llm.Message
	counters          Counters
	review            *ReviewSubmission
	reviewSubmittedAt time.Time
	modifiedFiles     map[string]struct{}
	modifiedOrder     []string
	pullRequests      []PullRequestResult
	lastFingerprint   string
	unchangedSteps    int
	consecutiveErrors int
	stopReason        string
	deadline          time.Time
	completedCommit   string
	startedAt         time.Time
	eventSeq          int64
	eventErrors       int64
	firstEventError   error
	sandboxSpillsSeen int64

	// steerMu guards the bounded steering queue, which Steer fills from any
	// goroutine while the loop drains it between two steps.
	steerMu     sync.Mutex
	steerQueue  []string
	steerClosed bool

	ownsSandbox       bool
	closeSandboxOnce  sync.Once
	closeSandboxError error
}

// NewSession validates cfg, enforces the role matrix, bridges the configured
// MCP servers, locks the prompt prefix and seeds the transcript.
func NewSession(ctx context.Context, cfg Config) (*Session, error) {
	normalized, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	runner, ownsSandbox, err := effectiveSandbox(normalized)
	if err != nil {
		return nil, err
	}
	normalized.Sandbox = runner

	var rules projectRules
	if normalized.projectRules != nil {
		rules = *normalized.projectRules
	} else {
		rules = loadProjectRules(runner.Policy())
	}
	session := &Session{
		cfg:               normalized,
		registry:          newRegistry(normalized.Role),
		sandbox:           runner,
		ownsSandbox:       ownsSandbox,
		governance:        newGovernance(normalized.Context),
		rules:             rules,
		systemPrompt:      normalized.SystemPrompt,
		modifiedFiles:     make(map[string]struct{}),
		startedAt:         normalized.Now(),
		sandboxSpillsSeen: runner.SpillCount(),
	}

	session.careful, err = newCarefulMode(normalized)
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	if session.careful != nil {
		session.systemPrompt += carefulSystemPrompt
		session.registry.gate = session.careful.gate
	}
	session.systemPrompt = rules.appendTo(session.systemPrompt)

	executor := normalized.Codemode
	if executor == nil {
		built, err := codemode.New(session, normalized.CodemodeConfig)
		if err != nil {
			_ = session.Close()
			return nil, fmt.Errorf("%w: codemode executor: %v", ErrInvalidConfig, err)
		}
		executor = built
	}
	session.codemode = executor

	if err := session.registerCoreTools(); err != nil {
		_ = session.Close()
		return nil, err
	}
	if err := session.registerMCPTools(ctx); err != nil {
		_ = session.Close()
		return nil, err
	}

	session.prefixHash = PrefixHash(normalized.Model, session.systemPrompt, session.registry.Defs())
	// A resumed session keeps the governed history it was handed and appends
	// the instructions of this run after it, so a retry after a failure or a
	// steering turn never loses the work that already happened.
	if len(normalized.InitialMessages) > 0 {
		session.messages = copyMessages(normalized.InitialMessages)
	}
	if instructions := strings.TrimSpace(normalized.Instructions); instructions != "" {
		session.messages = append(session.messages, llm.TextMessage(llm.RoleUser, instructions))
	}
	return session, nil
}

// effectiveSandbox enforces the sandbox role of the session. A reviewer always
// runs under a read-only reviewer policy, no matter which runner the caller
// passed in. A worker keeps the policy it was given, so a caller can hand a
// worker a stricter runner without the session escalating its privileges.
func effectiveSandbox(cfg Config) (*sandbox.Runner, bool, error) {
	if cfg.Role != protocol.RoleReviewer {
		return cfg.Sandbox, false, nil
	}
	runner, err := readOnlyRunner(cfg.Sandbox)
	if err != nil {
		return nil, false, err
	}
	return runner, true, nil
}

// readOnlyRunner builds a runner with the policy of base that can not write
// below the worktree. The caller closes it.
func readOnlyRunner(base *sandbox.Runner) (*sandbox.Runner, error) {
	policy := base.Policy()
	policy.Role = sandbox.RoleReviewer
	policy.ReadOnly = true
	runner, err := sandbox.NewRunner(sandbox.Config{Policy: policy})
	if err != nil {
		return nil, fmt.Errorf("%w: reviewer sandbox: %v", ErrInvalidConfig, err)
	}
	return runner, nil
}

// Close releases the sandbox runner owned by the session. A worker session
// wraps the caller-provided runner and never closes it; a reviewer session
// owns the read-only runner it created, as a careful worker session does, and
// closes it at the end of Run or after a constructor failure. Close is idempotent.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.closeSandboxOnce.Do(func() {
		// A closed session accepts no steering: no step is left to inject it.
		s.closeSteer()
		if s.ownsSandbox && s.sandbox != nil {
			s.closeSandboxError = s.sandbox.Close()
		}
		s.closeSandboxError = errors.Join(s.closeSandboxError, s.careful.close())
	})
	return s.closeSandboxError
}

// Role returns the role of the session.
func (s *Session) Role() protocol.SubagentRole { return s.cfg.Role }

// Sandbox returns the sandbox runner the session enforces. For a reviewer it
// is the read-only reviewer runner built by NewSession.
func (s *Session) Sandbox() *sandbox.Runner { return s.sandbox }

// Registry returns the tool registry of the session.
func (s *Session) Registry() *Registry { return s.registry }

// SystemPrompt returns the locked system prompt.
func (s *Session) SystemPrompt() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.systemPrompt
}

// SetSystemPrompt replaces the system prompt of the session. The locked prefix
// hash stays untouched, so the next model request reports prompt prefix drift.
// Hosts use it when a mid-run skill switch legitimately changes the prompt.
func (s *Session) SetSystemPrompt(prompt string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.systemPrompt = prompt
}

// LockedPrefixHash returns the prompt prefix hash that was locked when the
// session opened.
func (s *Session) LockedPrefixHash() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prefixHash
}

// Messages returns a copy of the transcript.
func (s *Session) Messages() []llm.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return copyMessages(s.messages)
}

// Counters returns the counters of the run so far.
func (s *Session) Counters() Counters {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counters
}

// Review returns the structured review the reviewer submitted, or nil.
func (s *Session) Review() *ReviewSubmission {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.review == nil {
		return nil
	}
	copied := s.review.clone()
	return &copied
}

// ModifiedFiles returns every workspace path the run changed, in first touch
// order.
func (s *Session) ModifiedFiles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.modifiedOrder...)
}

// PullRequests returns the publishPr outcomes of the run.
func (s *Session) PullRequests() []PullRequestResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]PullRequestResult(nil), s.pullRequests...)
}

// recordModified remembers a path the run changed.
func (s *Session) recordModified(paths []string) {
	if len(paths) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, path := range paths {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" {
			continue
		}
		if _, seen := s.modifiedFiles[trimmed]; seen {
			continue
		}
		s.modifiedFiles[trimmed] = struct{}{}
		s.modifiedOrder = append(s.modifiedOrder, trimmed)
	}
}

// addCounter applies delta to the named counter through a callback.
func (s *Session) count(fn func(c *Counters)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.counters)
}

// recordSandboxSpills folds the spill counter of the sandbox runner into the
// run counters and returns how many new spills happened.
func (s *Session) recordSandboxSpills() int64 {
	total := s.sandbox.SpillCount() + s.careful.spillCount()
	s.mu.Lock()
	defer s.mu.Unlock()
	delta := total - s.sandboxSpillsSeen
	if delta < 0 {
		delta = 0
	}
	s.sandboxSpillsSeen = total
	if delta > 0 {
		s.counters.OutputSpillCount += delta
	}
	return delta
}

// Telemetry builds the run telemetry record of the session so far.
func (s *Session) Telemetry() protocol.RunTelemetry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.telemetryLocked()
}

// telemetryLocked builds the run telemetry record. s.mu must be held.
func (s *Session) telemetryLocked() protocol.RunTelemetry {
	now := s.cfg.Now()
	ended := now
	role := string(s.cfg.Role)
	if !protocol.IsValidRunRole(role) {
		role = protocol.RunRoleWorker
	}
	return protocol.RunTelemetry{
		RunID:               s.cfg.RunID,
		SessionID:           s.cfg.SessionID,
		ProjectID:           s.cfg.ProjectID,
		WorkID:              s.cfg.WorkID,
		WorktreePath:        s.cfg.WorktreePath,
		BranchName:          s.cfg.HeadBranch,
		Harness:             s.cfg.Harness,
		HarnessVersion:      s.cfg.HarnessVersion,
		Model:               s.cfg.Model,
		Role:                role,
		PromptPrefixHash:    s.prefixHash,
		StartedAt:           s.startedAt,
		EndedAt:             &ended,
		DurationMs:          now.Sub(s.startedAt).Milliseconds(),
		StopReason:          s.stopReason,
		BaseCommit:          s.cfg.BaseCommit,
		CompletedCommit:     s.completedCommit,
		Steps:               s.counters.Steps,
		MaxSteps:            s.cfg.Limits.MaxSteps,
		InputTokens:         s.counters.InputTokens,
		CacheReadTokens:     s.counters.CacheReadTokens,
		CacheWriteTokens:    s.counters.CacheWriteTokens,
		OutputTokens:        s.counters.OutputTokens,
		EstimatedCostUSD:    s.counters.EstimatedCostUSD,
		PrefixDriftCount:    s.counters.PrefixDriftCount,
		CodemodeSearchCalls: s.counters.CodemodeSearchCalls,
		CodemodeExecCalls:   s.counters.CodemodeExecCalls,
		CodemodeHostCalls:   s.counters.CodemodeHostCalls,
		SandboxTimeouts:     s.counters.SandboxTimeouts,
		SandboxOOMKills:     s.counters.SandboxOOMKills,
		OutputSpillCount:    s.counters.OutputSpillCount,
		PolicyDenies:        s.counters.PolicyDenies,
		LoopBreakerTrips:    s.counters.LoopBreakerTrips,
		CompactionCount:     s.counters.Compactions,
		IngestedAt:          now,
	}
}

// emit publishes one run event. Observability never fails a run: the first
// sink error is kept and reported with the outcome.
func (s *Session) emit(ctx context.Context, kind string, payload map[string]any) {
	sink := s.cfg.Events
	if sink == nil {
		return
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.eventSeq++
	seq := s.eventSeq
	s.mu.Unlock()
	event := protocol.Event{
		Seq:       seq,
		EventID:   fmt.Sprintf("%s-%d", s.cfg.RunID, seq),
		ProjectID: s.cfg.ProjectID,
		WorkID:    s.cfg.WorkID,
		SessionID: s.cfg.SessionID,
		Kind:      kind,
		Actor:     string(s.cfg.Role),
		Payload:   encoded,
		CreatedAt: s.cfg.Now(),
	}
	if err := sink.EmitEvent(ctx, event); err != nil {
		s.mu.Lock()
		s.eventErrors++
		if s.firstEventError == nil {
			s.firstEventError = err
		}
		s.mu.Unlock()
	}
}

// copyMessages deep copies a transcript so callers cannot mutate session state.
func copyMessages(messages []llm.Message) []llm.Message {
	copied := make([]llm.Message, len(messages))
	for i, msg := range messages {
		blocks := make([]llm.ContentBlock, len(msg.Blocks))
		for j, block := range msg.Blocks {
			blocks[j] = block
			if block.ToolCall != nil {
				call := *block.ToolCall
				call.Arguments = append(json.RawMessage(nil), block.ToolCall.Arguments...)
				blocks[j].ToolCall = &call
			}
			if block.ToolResult != nil {
				result := *block.ToolResult
				blocks[j].ToolResult = &result
			}
		}
		copied[i] = llm.Message{Role: msg.Role, Blocks: blocks}
	}
	return copied
}
