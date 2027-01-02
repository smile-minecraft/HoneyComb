package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// Stop reasons reported by Outcome.StopReason and RunTelemetry.StopReason.
const (
	// StopCompleted reports that the model ended its turn without tool calls.
	StopCompleted = "completed"
	// StopReviewSubmitted reports that the reviewer submitted its verdict.
	StopReviewSubmitted = "review_submitted"
	// StopReviewMissing reports that a reviewer ended its turn without calling
	// submitReview.
	StopReviewMissing = "review_missing"
	// StopReviewLimit reports that careful mode stopped the run because the
	// independent review sent the change back, or could not run, too often.
	StopReviewLimit = "review_limit"
	// StopMaxSteps reports that the configured step limit was reached.
	StopMaxSteps = "max_steps"
	// StopTimeLimit reports that the wall clock limit was reached.
	StopTimeLimit = "time_limit"
	// StopStalled reports that the loop stopped making progress.
	StopStalled = "stalled"
	// StopBudgetExceeded reports that the token or cost budget tripped.
	StopBudgetExceeded = "budget_exceeded"
	// StopCanceled reports that the caller cancelled the context.
	StopCanceled = "canceled"
	// StopError reports that a model or sink failure ended the run.
	StopError = "error"
)

// fingerprintHeadBytes is how much of a tool result enters the progress
// fingerprint. Two steps that produce the same calls and the same results are
// the same step, which is how the stalled detector sees a loop.
const fingerprintHeadBytes = 200

// closingNoteTimeout bounds reading the worktree after the run is over.
const closingNoteTimeout = 15 * time.Second

// Outcome is the result of one run.
type Outcome struct {
	// RunID and SessionID identify the run.
	RunID     string
	SessionID string
	// Role is the role matrix the run used.
	Role protocol.SubagentRole
	// StopReason is one of the Stop constants.
	StopReason string
	// StopDetail explains the stop reason in one sentence.
	StopDetail string
	// Steps counts the model requests of the run.
	Steps int64
	// FinalMessage is the last assistant text of the run.
	FinalMessage string
	// Review is the structured review a reviewer submitted, or nil.
	Review *ReviewSubmission
	// ModifiedFiles lists every workspace path the run changed.
	ModifiedFiles []string
	// PullRequests lists the publishPr outcomes of the run.
	PullRequests []PullRequestResult
	// Telemetry is the complete run record that was handed to the sink.
	Telemetry protocol.RunTelemetry
	// Duration is the wall clock duration of the run.
	Duration time.Duration
	// EventErrors counts the EventSink calls that failed.
	EventErrors int64
	// EventError is the first EventSink failure, when there was one.
	EventError error
}

// stepResult reports how one model request ended.
type stepResult struct {
	finalMessage    string
	completed       bool
	reviewSubmitted bool
	stalled         bool
	stallDetail     string
}

// streamOutcome is the assembled result of one streamed model request.
type streamOutcome struct {
	text       string
	thinking   string
	calls      []llm.ToolCall
	usage      llm.Usage
	stopReason string
}

// Run executes the agent loop until a stop condition is reached.
//
// The loop is shared by both roles: the role only changes the tool registry and
// the sandbox policy, never the control flow. A returned error means the run
// could not finish cleanly (a model failure, a hook failure or a telemetry sink
// failure); a stop condition such as a step, time, stall or budget limit is
// reported through Outcome.StopReason with a nil error.
func (s *Session) Run(ctx context.Context) (*Outcome, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	defer func() { _ = s.Close() }()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// The final telemetry record and the closing event are written even when
	// the caller cancels the run, so the evidence of a stopped run survives.
	reportCtx := context.WithoutCancel(ctx)

	limits := s.cfg.Limits
	deadline := s.cfg.Now().Add(limits.TimeLimit)
	s.mu.Lock()
	s.deadline = deadline
	s.mu.Unlock()

	started := map[string]any{
		"role":             string(s.cfg.Role),
		"model":            s.cfg.Model,
		"maxSteps":         limits.MaxSteps,
		"timeLimitSeconds": int(limits.TimeLimit.Seconds()),
		"contextMaxTokens": s.cfg.Context.MaxTokens,
		"promptPrefixHash": s.LockedPrefixHash(),
		"tools":            len(s.registry.Names()),
	}
	if s.careful != nil {
		started["careful"] = true
	}
	if status := s.rules.status(); status != "" {
		started["projectRules"] = status
	}
	s.emit(runCtx, EventRunStarted, started)

	var (
		finalMessage string
		stopReason   string
		stopDetail   string
		runErr       error
	)

	for {
		if reason, detail := s.beforeStep(runCtx, deadline); reason != "" {
			stopReason, stopDetail = reason, detail
			break
		}
		if err := s.applyGovernance(runCtx); err != nil {
			stopReason, stopDetail, runErr = StopError, err.Error(), err
			break
		}

		result, err := s.runStep(runCtx)
		if err != nil {
			stopReason, stopDetail, runErr = s.classifyStepError(ctx, err)
			break
		}
		// One checkpoint per completed step: the host can resume from the
		// newest transcript no matter how the next step ends.
		s.checkpoint(runCtx, "")
		if result.finalMessage != "" {
			finalMessage = result.finalMessage
		}
		if halted := s.careful.haltReason(); halted != "" {
			stopReason, stopDetail = StopReviewLimit, halted
			break
		}
		if result.reviewSubmitted {
			stopReason = StopReviewSubmitted
			stopDetail = "the reviewer submitted a structured verdict"
			break
		}
		if result.completed {
			if s.cfg.Role == protocol.RoleReviewer && s.Review() == nil {
				stopReason = StopReviewMissing
				stopDetail = "the reviewer ended its turn without submitting a structured review"
			} else {
				stopReason = StopCompleted
				stopDetail = "the model ended its turn"
			}
			break
		}
		if result.stalled {
			stopReason = StopStalled
			stopDetail = result.stallDetail
			break
		}
	}

	// The run is over, whatever ended it. Atomically close the steering queue
	// and flush every already-accepted instruction into the transcript first, so
	// no concurrent Steer can succeed and be dropped before the final checkpoint.
	s.flushAndCloseSteer(reportCtx, s.Counters().Steps)
	s.checkpoint(reportCtx, stopReason)

	// What the harness knows closes the run next to the last words of the
	// worker, which may claim more than was checked.
	// A run that was cancelled still has to say what it leaves behind.
	noteCtx, cancelNote := context.WithTimeout(context.WithoutCancel(runCtx), closingNoteTimeout)
	closing := ""
	if stopReason == StopReviewLimit {
		closing = s.careful.haltedNote(noteCtx)
	} else {
		closing = s.careful.closingNote(noteCtx)
	}
	cancelNote()
	if closing != "" {
		finalMessage = strings.TrimSpace(finalMessage + "\n\n" + closing)
	}

	s.mu.Lock()
	s.stopReason = stopReason
	eventErrors := s.eventErrors
	firstEventError := s.firstEventError
	s.mu.Unlock()

	telemetry := s.Telemetry()
	outcome := &Outcome{
		RunID:         s.cfg.RunID,
		SessionID:     s.cfg.SessionID,
		Role:          s.cfg.Role,
		StopReason:    stopReason,
		StopDetail:    stopDetail,
		Steps:         telemetry.Steps,
		FinalMessage:  finalMessage,
		Review:        s.Review(),
		ModifiedFiles: s.ModifiedFiles(),
		PullRequests:  s.PullRequests(),
		Telemetry:     telemetry,
		Duration:      time.Duration(telemetry.DurationMs) * time.Millisecond,
		EventErrors:   eventErrors,
		EventError:    firstEventError,
	}
	if sink := s.cfg.Telemetry; sink != nil {
		if err := sink.RecordTelemetry(reportCtx, telemetry); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("agent: record telemetry: %w", err))
		}
	}
	s.emit(reportCtx, EventRunFinished, map[string]any{
		"stopReason":      stopReason,
		"stopDetail":      stopDetail,
		"steps":           telemetry.Steps,
		"inputTokens":     telemetry.InputTokens,
		"outputTokens":    telemetry.OutputTokens,
		"estimatedCost":   telemetry.EstimatedCostUSD,
		"compactions":     telemetry.CompactionCount,
		"policyDenies":    telemetry.PolicyDenies,
		"prefixDrift":     telemetry.PrefixDriftCount,
		"outputSpills":    telemetry.OutputSpillCount,
		"modifiedFiles":   len(outcome.ModifiedFiles),
		"reviewSubmitted": outcome.Review != nil,
	})
	return outcome, runErr
}

// beforeStep checks every stop condition that does not need a model request.
func (s *Session) beforeStep(ctx context.Context, deadline time.Time) (string, string) {
	limits := s.cfg.Limits
	if err := ctx.Err(); err != nil {
		return StopCanceled, err.Error()
	}
	if !deadline.IsZero() && !s.cfg.Now().Before(deadline) {
		return StopTimeLimit, fmt.Sprintf("the wall clock limit of %s was reached", limits.TimeLimit)
	}
	counters := s.Counters()
	if limits.MaxSteps > 0 && counters.Steps >= limits.MaxSteps {
		return StopMaxSteps, fmt.Sprintf("the step limit of %d model requests was reached", limits.MaxSteps)
	}
	totalTokens := counters.InputTokens + counters.OutputTokens
	if limits.MaxTotalTokens > 0 && totalTokens >= limits.MaxTotalTokens {
		s.count(func(c *Counters) { c.LoopBreakerTrips++ })
		return StopBudgetExceeded, fmt.Sprintf("the token budget of %d was reached (%d tokens used)",
			limits.MaxTotalTokens, totalTokens)
	}
	if limits.MaxCostUSD > 0 && counters.EstimatedCostUSD >= limits.MaxCostUSD {
		s.count(func(c *Counters) { c.LoopBreakerTrips++ })
		return StopBudgetExceeded, fmt.Sprintf("the cost budget of %.4f USD was reached (%.4f USD used)",
			limits.MaxCostUSD, counters.EstimatedCostUSD)
	}
	return "", ""
}

// classifyStepError maps a step failure to a stop reason.
func (s *Session) classifyStepError(ctx context.Context, err error) (string, string, error) {
	switch {
	case errors.Is(err, context.Canceled) && ctx.Err() != nil:
		return StopCanceled, err.Error(), nil
	case errors.Is(err, context.Canceled):
		return StopCanceled, err.Error(), nil
	case errors.Is(err, context.DeadlineExceeded):
		// The wall clock limit is checked between steps, so a deadline inside a
		// step comes from the caller or from the provider request timeout.
		if ctx.Err() != nil {
			return StopCanceled, err.Error(), nil
		}
		return StopError, err.Error(), err
	default:
		return StopError, err.Error(), err
	}
}

// contextTokens returns the calibrated size of the next model request: the
// system prompt, the tool definitions and messages.
func (s *Session) contextTokens(messages []llm.Message) int64 {
	raw := s.governance.requestTokens(s.SystemPrompt(), s.registry.Defs(), messages)
	return s.governance.calibration.apply(raw)
}

// applyGovernance measures the next request and applies the context policy.
func (s *Session) applyGovernance(ctx context.Context) error {
	messages := s.Messages()
	used := s.contextTokens(messages)
	decision := s.governance.decide(used)

	switch decision.Action {
	case actionPrune:
		pruned, stats := s.governance.prune(messages)
		if stats.Skipped {
			return nil
		}
		s.replaceMessages(pruned)
		s.count(func(c *Counters) {
			c.Prunes++
			c.PrunedOutputs += int64(stats.Pruned)
		})
		s.emit(ctx, EventRunPruned, map[string]any{
			"percent":       decision.Threshold.Percent,
			"prunedOutputs": stats.Pruned,
			"reclaimTokens": stats.ReclaimTokens,
			"tailTokens":    stats.TailTokens,
		})
		s.checkpoint(ctx, "")
	case actionCompact:
		compacted, stats, applied := s.governance.compact(s.cfg.Goal, messages)
		// A large fixed prefix can hold the usage above the threshold on its
		// own. Trading history for a longer summary would not help then.
		if !applied || s.contextTokens(compacted) >= used {
			return nil
		}
		s.replaceMessages(compacted)
		s.count(func(c *Counters) { c.Compactions++ })
		s.emit(ctx, EventRunCompacted, map[string]any{
			"percent":         decision.Threshold.Percent,
			"droppedMessages": stats.DroppedMessages,
			"keptMessages":    stats.KeptMessages,
			"modifiedFiles":   len(stats.Summary.ModifiedFiles),
			"findings":        len(stats.Summary.Findings),
		})
		s.checkpoint(ctx, "")
	}
	return nil
}

// runStep performs one model request and the tool calls it requested.
func (s *Session) runStep(ctx context.Context) (stepResult, error) {
	stepNumber := s.Counters().Steps + 1

	// The hook runs before the prefix is measured, so a host that legitimately
	// swaps the system prompt is caught by the drift guard of this same request.
	if hook := s.cfg.OnStep; hook != nil {
		if err := hook(ctx, stepNumber); err != nil {
			return stepResult{}, fmt.Errorf("agent: onStep hook: %w", err)
		}
	}

	// Steering accepted before this step — including an instruction queued
	// before Run was called — is injected here, so the request of this step
	// already carries it instead of waiting for a step boundary that may never
	// come.
	s.applySteer(ctx, stepNumber)

	tools := s.registry.Defs()
	system := s.SystemPrompt()

	// Prefix cache guard: the prefix is locked for the whole run, so any
	// unexpected change is counted instead of silently breaking the cache.
	locked := s.LockedPrefixHash()
	actual := PrefixHash(s.cfg.Model, system, tools)
	if actual != locked {
		s.count(func(c *Counters) { c.PrefixDriftCount++ })
		s.emit(ctx, EventRunPrefixDrift, map[string]any{
			"step":     stepNumber,
			"expected": locked,
			"actual":   actual,
		})
	}

	messages := s.Messages()
	events, err := s.cfg.LLM.Stream(ctx, llm.StreamRequest{
		Model:    s.cfg.Model,
		System:   system,
		Messages: messages,
		Tools:    tools,
	})
	if err != nil {
		return stepResult{}, fmt.Errorf("agent: stream model request: %w", err)
	}
	outcome, err := collectStream(ctx, events)
	if err != nil {
		return stepResult{}, err
	}

	s.governance.calibration.observe(
		s.governance.requestTokens(system, tools, messages), int64(outcome.usage.InputTokens))

	cost := llm.EstimateCostUSD(s.cfg.Model, outcome.usage)
	s.count(func(c *Counters) {
		c.Steps++
		c.InputTokens += int64(outcome.usage.InputTokens)
		c.OutputTokens += int64(outcome.usage.OutputTokens)
		c.CacheReadTokens += int64(outcome.usage.CacheReadTokens)
		c.CacheWriteTokens += int64(outcome.usage.CacheWriteTokens)
		c.EstimatedCostUSD += cost
	})
	s.emit(ctx, EventRunStep, map[string]any{
		"step":         stepNumber,
		"inputTokens":  outcome.usage.InputTokens,
		"outputTokens": outcome.usage.OutputTokens,
		"cacheRead":    outcome.usage.CacheReadTokens,
		"toolCalls":    len(outcome.calls),
		"stopReason":   outcome.stopReason,
	})

	blocks := make([]llm.ContentBlock, 0, len(outcome.calls)+1)
	if outcome.text != "" {
		blocks = append(blocks, llm.TextBlock(outcome.text))
	}
	for _, call := range outcome.calls {
		blocks = append(blocks, llm.ToolCallBlock(call))
	}
	if len(blocks) == 0 {
		// Some providers answer with an empty turn; keep the transcript well
		// formed so the next request still has an assistant message.
		blocks = append(blocks, llm.TextBlock(""))
	}
	s.appendMessage(llm.Message{Role: llm.RoleAssistant, Blocks: blocks})

	if len(outcome.calls) == 0 {
		// The model ended its turn, but a steering instruction that arrived
		// while it was answering is progress, not a reason to stop: it becomes
		// a user message and the loop runs one more step so the model reacts to
		// it. A reviewer that already committed its verdict is never reopened.
		verdictCommitted := s.cfg.Role == protocol.RoleReviewer && s.Review() != nil
		if !verdictCommitted && s.applySteer(ctx, stepNumber) > 0 {
			return stepResult{finalMessage: outcome.text}, nil
		}
		return stepResult{finalMessage: outcome.text, completed: true}, nil
	}

	results := make([]llm.ToolResult, 0, len(outcome.calls))
	allFailed := true
	failedCount := 0
	digest := sha256.New()
	for _, call := range outcome.calls {
		result, modified := s.executeTool(ctx, call)
		results = append(results, result)
		if result.IsError {
			failedCount++
		} else {
			allFailed = false
		}
		if len(modified) > 0 {
			allFailed = false
		}
		head := result.Content
		if len(head) > fingerprintHeadBytes {
			head = head[:fingerprintHeadBytes]
		}
		fmt.Fprintf(digest, "%s|%s|%t|%s|", call.Name, call.Arguments, result.IsError, head)
	}
	s.appendMessage(llm.ToolResultMessage(results...))

	// Steering that arrived while the tools were running is injected here: the
	// tool results are already in the transcript and the next model request has
	// not been sent yet, so a change of direction costs no context. The drain
	// runs before the stall check, because a new instruction is progress.
	s.applySteer(ctx, stepNumber)

	reviewSubmitted := s.cfg.Role == protocol.RoleReviewer && s.Review() != nil
	step := stepResult{finalMessage: outcome.text, reviewSubmitted: reviewSubmitted}
	if reviewSubmitted {
		return step, nil
	}
	stalled, detail := s.noteStepProgress(hex.EncodeToString(digest.Sum(nil)), allFailed, failedCount)
	step.stalled = stalled
	step.stallDetail = detail
	return step, nil
}

// executeTool runs one tool call under the registry governance and turns every
// failure into a tool result the model can react to.
func (s *Session) executeTool(ctx context.Context, call llm.ToolCall) (llm.ToolResult, []string) {
	startedAt := s.cfg.Now()
	outcome, err := s.registry.Call(ctx, call.Name, call.Arguments)

	text := outcome.Text
	isError := outcome.IsError
	denied := false
	var modified []string
	switch {
	case err != nil:
		var deny *PolicyDenyError
		switch {
		case errors.As(err, &deny):
			denied = true
			s.count(func(c *Counters) { c.PolicyDenies++ })
			text = "denied: " + deny.Error()
		default:
			text = "error: " + err.Error()
		}
		isError = true
	default:
		modified = outcome.ModifiedFiles
		s.recordModified(modified)
	}

	s.emit(ctx, EventRunTool, map[string]any{
		"tool":        call.Name,
		"callId":      call.ID,
		"isError":     isError,
		"denied":      denied,
		"resultBytes": len(text),
		"durationMs":  s.cfg.Now().Sub(startedAt).Milliseconds(),
	})
	return llm.ToolResult{CallID: call.ID, Content: text, IsError: isError}, modified
}

// noteStepProgress updates the stalled detector and reports a trip.
func (s *Session) noteStepProgress(fingerprint string, allFailed bool, failedCount int) (bool, string) {
	limits := s.cfg.Limits

	s.mu.Lock()
	defer s.mu.Unlock()

	if fingerprint == s.lastFingerprint {
		s.unchangedSteps++
	} else {
		s.lastFingerprint = fingerprint
		s.unchangedSteps = 0
	}
	if allFailed {
		s.consecutiveErrors++
	} else {
		s.consecutiveErrors = 0
	}

	if s.unchangedSteps >= limits.StallWindow {
		s.counters.LoopBreakerTrips++
		return true, fmt.Sprintf(
			"%d consecutive steps repeated the same tool calls with the same results", s.unchangedSteps)
	}
	if s.consecutiveErrors >= limits.MaxConsecutiveErrors {
		s.counters.LoopBreakerTrips++
		return true, fmt.Sprintf(
			"%d consecutive steps failed (%d failed tool calls in the last step)",
			s.consecutiveErrors, failedCount)
	}
	return false, ""
}

// appendMessage adds one message to the transcript.
func (s *Session) appendMessage(message llm.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, message)
}

// replaceMessages swaps the transcript for a governed copy.
func (s *Session) replaceMessages(messages []llm.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = copyMessages(messages)
}

// ContextThreshold returns the measured context usage with the governance
// thresholds, the locked prefix hash and the drift and compaction counters.
func (s *Session) ContextThreshold() protocol.ContextThreshold {
	used := s.contextTokens(s.Messages())
	threshold := s.governance.threshold(used)
	counters := s.Counters()
	threshold.PromptPrefixHash = s.LockedPrefixHash()
	threshold.PrefixDriftCount = counters.PrefixDriftCount
	threshold.CompactionCount = counters.Compactions
	return threshold
}

// collectStream drains one model stream into a complete assistant turn.
func collectStream(ctx context.Context, events <-chan llm.StreamEvent) (streamOutcome, error) {
	var (
		outcome    streamOutcome
		text       strings.Builder
		thinking   strings.Builder
		builders   = make(map[int]*llm.ToolCallDelta)
		order      []int
		args       = make(map[int]*strings.Builder)
		terminated bool
	)

	for event := range events {
		switch event.Kind {
		case llm.EventTextDelta:
			text.WriteString(event.Text)
		case llm.EventThinkingDelta:
			thinking.WriteString(event.Text)
		case llm.EventToolCallDelta:
			delta := event.ToolCall
			if delta == nil {
				continue
			}
			builder, seen := builders[delta.Index]
			if !seen {
				builder = &llm.ToolCallDelta{Index: delta.Index}
				builders[delta.Index] = builder
				args[delta.Index] = &strings.Builder{}
				order = append(order, delta.Index)
			}
			if delta.ID != "" {
				builder.ID = delta.ID
			}
			// Providers publish the tool name once, in the first fragment.
			if delta.Name != "" && builder.Name == "" {
				builder.Name = delta.Name
			}
			args[delta.Index].WriteString(delta.ArgumentsDelta)
		case llm.EventUsage:
			if event.Usage != nil {
				outcome.usage = *event.Usage
			}
		case llm.EventDone:
			terminated = true
			if event.Usage != nil {
				outcome.usage = *event.Usage
			}
			outcome.stopReason = event.StopReason
		case llm.EventError:
			if event.Err != nil {
				return outcome, fmt.Errorf("agent: model stream failed: %w", event.Err)
			}
			return outcome, errors.New("agent: model stream failed")
		}
	}

	if err := ctx.Err(); err != nil {
		return outcome, err
	}
	if !terminated {
		return outcome, errors.New("agent: model stream ended without a terminal event")
	}

	for _, index := range order {
		builder := builders[index]
		name := strings.TrimSpace(builder.Name)
		if name == "" {
			return outcome, fmt.Errorf("agent: tool call fragment %d carries no tool name", index)
		}
		raw := strings.TrimSpace(args[index].String())
		arguments := json.RawMessage("{}")
		if raw != "" {
			if !json.Valid([]byte(raw)) {
				return outcome, fmt.Errorf("agent: tool call %q carries malformed JSON arguments", name)
			}
			arguments = json.RawMessage(raw)
		}
		callID := builder.ID
		if callID == "" {
			callID = fmt.Sprintf("call_%d", index+1)
		}
		outcome.calls = append(outcome.calls, llm.ToolCall{ID: callID, Name: name, Arguments: arguments})
	}
	outcome.text = text.String()
	outcome.thinking = thinking.String()
	return outcome, nil
}
