package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/worktree"
)

// toolCall builds one scripted tool call.
func toolCall(t *testing.T, id, name string, args any) llm.ToolCall {
	t.Helper()
	return llm.ToolCall{ID: id, Name: name, Arguments: toolCallJSON(t, args)}
}

func TestWorkerRunWritesFilesAndPublishesPullRequest(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "c1", ToolWrite, map[string]any{"path": "src/feature.go", "content": "package feature\n"})},
			usage:      llm.Usage{InputTokens: 1200, OutputTokens: 300, CacheReadTokens: 500, CacheWriteTokens: 100},
			stopReason: "tool_use",
		},
		scriptedTurn{
			calls: []llm.ToolCall{toolCall(t, "c2", ToolPublishPR, map[string]any{
				"commitMessage": "feat: add the feature",
				"title":         "Add the feature",
				"body":          "Adds the feature module.",
			})},
			usage:      llm.Usage{InputTokens: 1500, OutputTokens: 250},
			stopReason: "tool_use",
		},
		scriptedTurn{
			text:       "published the change as a pull request",
			usage:      llm.Usage{InputTokens: 1600, OutputTokens: 120},
			stopReason: "end_turn",
		},
	)

	telemetry := &recordingTelemetrySink{}
	events := &recordingEventSink{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Telemetry = telemetry
	cfg.Events = events
	var published worktree.PublishRequest
	cfg.Publish = func(_ context.Context, req worktree.PublishRequest) (*worktree.PublishResult, error) {
		published = req
		return &worktree.PublishResult{
			Branch:      req.HeadBranch,
			BaseBranch:  req.BaseBranch,
			Remote:      req.Remote,
			CommitSHA:   "abc123",
			Pushed:      true,
			StagedFiles: []string{"src/feature.go"},
			Action:      worktree.ActionCreated,
			PR:          &worktree.PR{Number: 7, URL: "https://example.test/pr/7"},
		}, nil
	}
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	if outcome.Steps != 3 {
		t.Fatalf("Steps = %d, want 3", outcome.Steps)
	}
	if got := env.readFile(t, "src/feature.go"); got != "package feature\n" {
		t.Fatalf("written file = %q", got)
	}
	if published.CommitMessage != "feat: add the feature" || published.PRTitle != "Add the feature" {
		t.Fatalf("publish request = %+v", published)
	}
	if published.HeadBranch != "feat/agent-loop" || published.BaseBranch != "main" {
		t.Fatalf("publish branches = %q -> %q", published.HeadBranch, published.BaseBranch)
	}
	if len(outcome.PullRequests) != 1 {
		t.Fatalf("PullRequests = %+v, want one entry", outcome.PullRequests)
	}
	record := outcome.PullRequests[0]
	if record.URL != "https://example.test/pr/7" || record.Number != 7 || record.CommitSHA != "abc123" {
		t.Fatalf("pull request record = %+v", record)
	}
	if !containsFragment(outcome.ModifiedFiles, "src/feature.go") {
		t.Fatalf("ModifiedFiles = %v, want src/feature.go", outcome.ModifiedFiles)
	}
	if outcome.FinalMessage != "published the change as a pull request" {
		t.Fatalf("FinalMessage = %q", outcome.FinalMessage)
	}
	if got := outcome.Telemetry.InputTokens; got != 1200+1500+1600 {
		t.Fatalf("telemetry input tokens = %d", got)
	}
	if got := outcome.Telemetry.CacheReadTokens; got != 500 {
		t.Fatalf("telemetry cache read tokens = %d", got)
	}
	if got := outcome.Telemetry.CacheWriteTokens; got != 100 {
		t.Fatalf("telemetry cache write tokens = %d", got)
	}
	if outcome.Telemetry.EstimatedCostUSD <= 0 {
		t.Fatal("telemetry estimated cost is not positive")
	}
	if outcome.Telemetry.CompletedCommit != "abc123" {
		t.Fatalf("CompletedCommit = %q", outcome.Telemetry.CompletedCommit)
	}
	if records := telemetry.Records(); len(records) != 1 {
		t.Fatalf("telemetry records = %d, want 1", len(records))
	}
	for _, kind := range []string{EventRunStarted, EventRunStep, EventRunTool, EventRunFinished} {
		if events.Count(kind) == 0 {
			t.Fatalf("event %q was never emitted (got %v)", kind, events.Kinds())
		}
	}
}

func TestReviewerRunSubmitsAStructuredReview(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "src/feature.go", "package feature\n\nfunc Feature() int { return 1 }\n")
	submission := map[string]any{
		"verdict": "concerns",
		"summary": "The change works but lacks a regression test.",
		"findings": []map[string]any{{
			"location":     "src/feature.go:3",
			"trigger":      "calling Feature twice",
			"impact":       "no test pins the return value",
			"verification": "run go test ./src/... after adding a table test",
			"suggestion":   "add TestFeature that asserts the value 1",
		}},
	}
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "r1", ToolRead, map[string]any{"path": "src/feature.go"})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "r2", ToolSubmitReview, submission)}, stopReason: "tool_use"},
	)
	events := &recordingEventSink{}
	cfg := env.config(t, protocol.RoleReviewer, client)
	cfg.Events = events
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopReviewSubmitted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopReviewSubmitted, outcome.StopDetail)
	}
	if outcome.Review == nil {
		t.Fatal("the reviewer run carries no review")
	}
	if outcome.Review.Verdict != protocol.VerdictConcerns {
		t.Fatalf("verdict = %q, want %q", outcome.Review.Verdict, protocol.VerdictConcerns)
	}
	if len(outcome.Review.Findings) != 1 || outcome.Review.Findings[0].Location != "src/feature.go:3" {
		t.Fatalf("findings = %+v", outcome.Review.Findings)
	}
	if outcome.Review.Findings[0].Verification == "" || outcome.Review.Findings[0].Suggestion == "" {
		t.Fatalf("finding is missing the reproduction or the suggestion: %+v", outcome.Review.Findings[0])
	}
	if outcome.Steps != 2 {
		t.Fatalf("Steps = %d, want 2", outcome.Steps)
	}
	if session.ReviewSubmittedAt().IsZero() {
		t.Fatal("review submission time was not recorded")
	}
	if got := outcome.Telemetry.Role; got != string(protocol.RoleReviewer) {
		t.Fatalf("telemetry role = %q", got)
	}
}

func TestReviewerWriteAttemptIsDeniedAndCounted(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{
			calls: []llm.ToolCall{
				toolCall(t, "w1", ToolWrite, map[string]any{"path": "src/hack.go", "content": "package hack\n"}),
				toolCall(t, "w2", ToolEdit, map[string]any{"path": "src/feature.go", "edits": []map[string]any{{"oldText": "a", "newText": "b"}}}),
				toolCall(t, "w3", ToolDelete, map[string]any{"path": "src/feature.go"}),
				toolCall(t, "w4", ToolPublishPR, map[string]any{"commitMessage": "fix: nope", "title": "Nope"}),
			},
			stopReason: "tool_use",
		},
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "r1", ToolSubmitReview, map[string]any{"verdict": "approve", "summary": "looks good"})},
			stopReason: "tool_use",
		},
	)
	cfg := env.config(t, protocol.RoleReviewer, client)
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopReviewSubmitted {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopReviewSubmitted)
	}
	if outcome.Telemetry.PolicyDenies != 4 {
		t.Fatalf("PolicyDenies = %d, want 4", outcome.Telemetry.PolicyDenies)
	}
	if env.exists("src/hack.go") {
		t.Fatal("a denied reviewer write still created a file")
	}
	results := callResultText(t, session.Messages())
	denied := 0
	for _, result := range results {
		if strings.HasPrefix(result.Content, "denied:") {
			denied++
		}
	}
	if denied != 4 {
		t.Fatalf("denied tool results = %d, want 4 (%+v)", denied, results)
	}
}

func TestWorkerSubmitReviewIsDeniedAndCounted(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "s1", ToolSubmitReview, map[string]any{"verdict": "approve", "summary": "self review"})},
			stopReason: "tool_use",
		},
		scriptedTurn{text: "done", stopReason: "end_turn"},
	)
	session := newSession(t, env.config(t, protocol.RoleWorker, client))

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.Review != nil {
		t.Fatalf("a worker run recorded a review: %+v", outcome.Review)
	}
	if outcome.Telemetry.PolicyDenies != 1 {
		t.Fatalf("PolicyDenies = %d, want 1", outcome.Telemetry.PolicyDenies)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopCompleted)
	}
}

func TestMaxStepsZeroMeansUnlimited(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	turns := make([]scriptedTurn, 0, 6)
	for index := 0; index < 6; index++ {
		name := "file" + string(rune('a'+index)) + ".md"
		env.writeFile(t, name, "content "+name+"\n")
		turns = append(turns, scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "g"+name, ToolGlob, map[string]any{"pattern": name})},
			stopReason: "tool_use",
		})
	}
	turns = append(turns, scriptedTurn{text: "all done", stopReason: "end_turn"})
	client := newScriptedClient(turns...)

	session := newSession(t, env.config(t, protocol.RoleWorker, client))
	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	if outcome.Steps != 7 {
		t.Fatalf("Steps = %d, want 7: max_steps = 0 must not bound the run", outcome.Steps)
	}
	if outcome.Telemetry.MaxSteps != 0 {
		t.Fatalf("telemetry MaxSteps = %d, want 0", outcome.Telemetry.MaxSteps)
	}
}

func TestMaxStepsLimitStopsTheRun(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "g1", ToolGlob, map[string]any{"pattern": "first.md"})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "g2", ToolGlob, map[string]any{"pattern": "second.md"})}, stopReason: "tool_use"},
		scriptedTurn{text: "never reached", stopReason: "end_turn"},
	)
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Limits.MaxSteps = 2
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopMaxSteps {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopMaxSteps)
	}
	if outcome.Steps != 2 {
		t.Fatalf("Steps = %d, want 2", outcome.Steps)
	}
	if outcome.Telemetry.MaxSteps != 2 {
		t.Fatalf("telemetry MaxSteps = %d, want 2", outcome.Telemetry.MaxSteps)
	}
}

func TestStalledDetectionStopsRepeatedToolCalls(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "notes.md", "alpha\n")
	turns := make([]scriptedTurn, 0, 6)
	for index := 0; index < 6; index++ {
		turns = append(turns, scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "g", ToolGlob, map[string]any{"pattern": "*.md"})},
			stopReason: "tool_use",
		})
	}
	client := newScriptedClient(turns...)
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Limits.StallWindow = 3
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopStalled {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopStalled, outcome.StopDetail)
	}
	if outcome.Steps != 4 {
		t.Fatalf("Steps = %d, want 4: the stall trips after three unchanged steps", outcome.Steps)
	}
	if outcome.Telemetry.LoopBreakerTrips != 1 {
		t.Fatalf("LoopBreakerTrips = %d, want 1", outcome.Telemetry.LoopBreakerTrips)
	}
	if !strings.Contains(outcome.StopDetail, "same tool calls") {
		t.Fatalf("StopDetail = %q", outcome.StopDetail)
	}
}

func TestStalledDetectionStopsConsecutiveErrors(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	turns := make([]scriptedTurn, 0, 4)
	for index := 0; index < 4; index++ {
		turns = append(turns, scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "r", ToolRead, map[string]any{"path": "missing-" + string(rune('a'+index)) + ".md"})},
			stopReason: "tool_use",
		})
	}
	client := newScriptedClient(turns...)
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Limits.MaxConsecutiveErrors = 2
	cfg.Limits.StallWindow = 10
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopStalled {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopStalled, outcome.StopDetail)
	}
	if outcome.Steps != 2 {
		t.Fatalf("Steps = %d, want 2", outcome.Steps)
	}
	if !strings.Contains(outcome.StopDetail, "consecutive steps failed") {
		t.Fatalf("StopDetail = %q, want the consecutive failure reason", outcome.StopDetail)
	}
}

func TestTokenBudgetBreakerStopsTheRun(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "g1", ToolGlob, map[string]any{"pattern": "first.md"})},
			usage:      llm.Usage{InputTokens: 600, OutputTokens: 100},
			stopReason: "tool_use",
		},
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "g2", ToolGlob, map[string]any{"pattern": "second.md"})},
			usage:      llm.Usage{InputTokens: 600, OutputTokens: 100},
			stopReason: "tool_use",
		},
		scriptedTurn{text: "never reached", stopReason: "end_turn"},
	)
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Limits.MaxTotalTokens = 1000
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopBudgetExceeded {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopBudgetExceeded)
	}
	if outcome.Steps != 2 {
		t.Fatalf("Steps = %d, want 2", outcome.Steps)
	}
	if outcome.Telemetry.LoopBreakerTrips == 0 {
		t.Fatal("the budget breaker did not count a trip")
	}
	if !strings.Contains(outcome.StopDetail, "token budget") {
		t.Fatalf("StopDetail = %q", outcome.StopDetail)
	}
}

func TestCostBudgetBreakerStopsTheRun(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "g1", ToolGlob, map[string]any{"pattern": "first.md"})},
			usage:      llm.Usage{InputTokens: 2_000_000, OutputTokens: 1000},
			stopReason: "tool_use",
		},
		scriptedTurn{text: "never reached", stopReason: "end_turn"},
	)
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Limits.MaxCostUSD = 0.5
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopBudgetExceeded {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopBudgetExceeded)
	}
	if outcome.Steps != 1 {
		t.Fatalf("Steps = %d, want 1", outcome.Steps)
	}
	if outcome.Telemetry.EstimatedCostUSD < 0.5 {
		t.Fatalf("estimated cost = %f, want it above the limit", outcome.Telemetry.EstimatedCostUSD)
	}
	if !strings.Contains(outcome.StopDetail, "cost budget") {
		t.Fatalf("StopDetail = %q", outcome.StopDetail)
	}
}

func TestTimeLimitStopsBeforeTheNextStep(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	clock := newTestClock()
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "g1", ToolGlob, map[string]any{"pattern": "first.md"})}, stopReason: "tool_use"},
		scriptedTurn{text: "never reached", stopReason: "end_turn"},
	)
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Now = clock.Now
	cfg.Limits.TimeLimit = 10 * time.Second
	cfg.OnStep = func(_ context.Context, step int64) error {
		if step == 1 {
			clock.Advance(11 * time.Second)
		}
		return nil
	}
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopTimeLimit {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopTimeLimit, outcome.StopDetail)
	}
	if outcome.Steps != 1 {
		t.Fatalf("Steps = %d, want 1", outcome.Steps)
	}
	if outcome.Telemetry.DurationMs != 11000 {
		t.Fatalf("telemetry duration = %d ms, want 11000", outcome.Telemetry.DurationMs)
	}
}

func TestCanceledContextStopsTheRun(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(scriptedTurn{text: "never reached", stopReason: "end_turn"})
	session := newSession(t, env.config(t, protocol.RoleWorker, client))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	outcome, err := session.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCanceled {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopCanceled)
	}
	if outcome.Steps != 0 {
		t.Fatalf("Steps = %d, want 0", outcome.Steps)
	}
	if len(client.Requests()) != 0 {
		t.Fatalf("a canceled run still issued %d model requests", len(client.Requests()))
	}
}

func TestOnStepHookFailureEndsTheRunWithAnError(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(scriptedTurn{text: "never reached", stopReason: "end_turn"})
	cfg := env.config(t, protocol.RoleWorker, client)
	boom := errors.New("hook exploded")
	cfg.OnStep = func(context.Context, int64) error { return boom }
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err == nil {
		t.Fatal("Run error = nil, want the hook failure")
	}
	if !errors.Is(err, boom) {
		t.Fatalf("Run error = %v, want it to wrap the hook error", err)
	}
	if outcome.StopReason != StopError {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopError)
	}
}

func TestTelemetrySinkFailureFailsTheRun(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	sinkErr := errors.New("telemetry sink down")
	sink := &recordingTelemetrySink{err: sinkErr}
	client := newScriptedClient(scriptedTurn{text: "done", stopReason: "end_turn"})
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Telemetry = sink
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if !errors.Is(err, sinkErr) {
		t.Fatalf("Run error = %v, want it to wrap the sink failure", err)
	}
	if outcome == nil {
		t.Fatal("Run returned no outcome alongside the sink failure")
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopCompleted)
	}
}

func TestEventSinkFailureIsReportedButNotFatal(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	events := &recordingEventSink{err: errors.New("event bus full")}
	client := newScriptedClient(scriptedTurn{text: "done", stopReason: "end_turn"})
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Events = events
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v, want observability failures to be non fatal", err)
	}
	if outcome.EventErrors == 0 {
		t.Fatal("EventErrors = 0, want the sink failures to be counted")
	}
	if outcome.EventError == nil {
		t.Fatal("EventError = nil, want the first sink failure")
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopCompleted)
	}
}

func TestEventsAreSequencedAndCarryRunMetadata(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	events := &recordingEventSink{}
	telemetry := &recordingTelemetrySink{}
	client := newScriptedClient(
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "g1", ToolGlob, map[string]any{"pattern": "*.md"})},
			usage:      llm.Usage{InputTokens: 900, OutputTokens: 150, CacheReadTokens: 300},
			stopReason: "tool_use",
		},
		scriptedTurn{
			text:       "done",
			usage:      llm.Usage{InputTokens: 1100, OutputTokens: 80},
			stopReason: "end_turn",
		},
	)
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Events = events
	cfg.Telemetry = telemetry
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	recorded := events.Events()
	if len(recorded) < 5 {
		t.Fatalf("events = %d, want at least the start, two steps, the tool call and the finish", len(recorded))
	}
	if recorded[0].Kind != EventRunStarted {
		t.Fatalf("first event = %q, want %q", recorded[0].Kind, EventRunStarted)
	}
	if recorded[len(recorded)-1].Kind != EventRunFinished {
		t.Fatalf("last event = %q, want %q", recorded[len(recorded)-1].Kind, EventRunFinished)
	}
	for index, event := range recorded {
		if event.Seq != int64(index+1) {
			t.Fatalf("event %d has seq %d, want %d", index, event.Seq, index+1)
		}
		if event.ProjectID != cfg.ProjectID || event.WorkID != cfg.WorkID || event.SessionID != cfg.SessionID {
			t.Fatalf("event %d is missing the run metadata: %+v", index, event)
		}
		if event.Actor != string(protocol.RoleWorker) {
			t.Fatalf("event %d actor = %q", index, event.Actor)
		}
		var payload map[string]any
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatalf("event %d payload is not JSON: %v", index, err)
		}
	}

	records := telemetry.Records()
	if len(records) != 1 {
		t.Fatalf("telemetry records = %d, want 1", len(records))
	}
	record := records[0]
	if record.RunID != cfg.RunID || record.SessionID != cfg.SessionID || record.ProjectID != cfg.ProjectID || record.WorkID != cfg.WorkID {
		t.Fatalf("telemetry identity = %+v", record)
	}
	if record.WorktreePath != cfg.WorktreePath || record.BranchName != cfg.HeadBranch {
		t.Fatalf("telemetry workspace = %q on %q", record.WorktreePath, record.BranchName)
	}
	if record.Model != cfg.Model || record.Role != string(protocol.RoleWorker) {
		t.Fatalf("telemetry model and role = %q / %q", record.Model, record.Role)
	}
	if record.PromptPrefixHash != session.LockedPrefixHash() {
		t.Fatalf("telemetry prefix hash = %q, want %q", record.PromptPrefixHash, session.LockedPrefixHash())
	}
	if record.Steps != 2 || record.StopReason != StopCompleted {
		t.Fatalf("telemetry steps and stop reason = %d / %q", record.Steps, record.StopReason)
	}
	if record.StartedAt.IsZero() || record.EndedAt == nil || record.IngestedAt.IsZero() {
		t.Fatalf("telemetry timestamps are incomplete: %+v", record)
	}
	if record.OutputTokens == 0 && record.InputTokens == 0 {
		t.Fatal("telemetry carries no token usage")
	}
	if record.CompactionCount != 0 || record.PrefixDriftCount != 0 || record.PolicyDenies != 0 {
		t.Fatalf("telemetry counters = %+v", record)
	}
	if record.Harness == "" || record.HarnessVersion == "" {
		t.Fatalf("telemetry harness = %q / %q", record.Harness, record.HarnessVersion)
	}
	if outcome.Telemetry.RunID != record.RunID || outcome.Telemetry.Steps != record.Steps ||
		outcome.Telemetry.PromptPrefixHash != record.PromptPrefixHash ||
		outcome.Telemetry.StopReason != record.StopReason ||
		outcome.Telemetry.DurationMs != record.DurationMs {
		t.Fatalf("outcome telemetry %+v differs from the record handed to the sink %+v", outcome.Telemetry, record)
	}
}

func TestCodemodeToolCountsHostCalls(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "notes.md", "alpha\n")
	script := "const found = tools.search(\"glob\"); const r = tools.exec(\"glob\", { pattern: \"*.md\" }); console.log(JSON.stringify(found.map(function (tool) { return tool.name; }))); JSON.stringify(r);"
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "m1", ToolCodemode, map[string]any{"script": script})}, stopReason: "tool_use"},
		scriptedTurn{text: "done", stopReason: "end_turn"},
	)
	session := newSession(t, env.config(t, protocol.RoleWorker, client))

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	if outcome.Telemetry.CodemodeSearchCalls != 1 {
		t.Fatalf("CodemodeSearchCalls = %d, want 1", outcome.Telemetry.CodemodeSearchCalls)
	}
	if outcome.Telemetry.CodemodeExecCalls != 1 {
		t.Fatalf("CodemodeExecCalls = %d, want 1", outcome.Telemetry.CodemodeExecCalls)
	}
	if outcome.Telemetry.CodemodeHostCalls != 2 {
		t.Fatalf("CodemodeHostCalls = %d, want 2", outcome.Telemetry.CodemodeHostCalls)
	}
	results := callResultText(t, session.Messages())
	if len(results) != 1 || !strings.Contains(results[0].Content, "notes.md") {
		t.Fatalf("codemode result = %+v, want the glob output", results)
	}
}

func TestCodemodeCannotReachWriteToolsForReviewer(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	script := "tools.exec(\"write\", { path: \"src/hack.go\", content: \"x\" });"
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "m1", ToolCodemode, map[string]any{"script": script})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "r1", ToolSubmitReview, map[string]any{"verdict": "approve", "summary": "ok"})}, stopReason: "tool_use"},
	)
	session := newSession(t, env.config(t, protocol.RoleReviewer, client))

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if env.exists("src/hack.go") {
		t.Fatal("a CodeMode script wrote through the reviewer session")
	}
	if outcome.Telemetry.PolicyDenies != 1 {
		t.Fatalf("PolicyDenies = %d, want 1", outcome.Telemetry.PolicyDenies)
	}
}

func TestRunPresetRunsInsideTheSandbox(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "p1", ToolRunPreset, map[string]any{"args": []string{"echo", "workbee-sandbox"}})}, stopReason: "tool_use"},
		scriptedTurn{text: "done", stopReason: "end_turn"},
	)
	cfg := env.config(t, protocol.RoleWorker, client)
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	results := callResultText(t, session.Messages())
	if len(results) != 1 {
		t.Fatalf("tool results = %d, want 1", len(results))
	}
	if results[0].IsError {
		t.Fatalf("echo failed: %s", results[0].Content)
	}
	if !strings.Contains(results[0].Content, "workbee-sandbox") || !strings.Contains(results[0].Content, "exit code: 0") {
		t.Fatalf("runPreset output = %q", results[0].Content)
	}
}

func TestRunPresetDeniesCommandsOutsideThePresetAllowlist(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "p1", ToolRunPreset, map[string]any{"args": []string{"rm", "-rf", "."}})}, stopReason: "tool_use"},
		scriptedTurn{text: "done", stopReason: "end_turn"},
	)
	session := newSession(t, env.config(t, protocol.RoleWorker, client))

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.Telemetry.PolicyDenies != 1 {
		t.Fatalf("PolicyDenies = %d, want 1", outcome.Telemetry.PolicyDenies)
	}
	if !env.exists(".") {
		t.Fatal("the denied command removed the worktree")
	}
}

func TestReviewerRunPresetRejectsMutatingCommands(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "notes.md", "alpha\n")
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "p1", ToolRunPreset, map[string]any{"args": []string{"rm", "notes.md"}})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "p2", ToolRunPreset, map[string]any{"args": []string{"echo", "still allowed"}})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "r1", ToolSubmitReview, map[string]any{"verdict": "approve", "summary": "ok"})}, stopReason: "tool_use"},
	)
	session := newSession(t, env.config(t, protocol.RoleReviewer, client))

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !env.exists("notes.md") {
		t.Fatal("the reviewer sandbox let a deleting command run")
	}
	if outcome.Telemetry.PolicyDenies != 1 {
		t.Fatalf("PolicyDenies = %d, want 1", outcome.Telemetry.PolicyDenies)
	}
	results := callResultText(t, session.Messages())
	if len(results) != 3 {
		t.Fatalf("tool results = %d, want the two runPreset outcomes plus the review submission", len(results))
	}
	if !strings.HasPrefix(results[0].Content, "denied:") {
		t.Fatalf("mutating reviewer command result = %q, want a denial", results[0].Content)
	}
	if results[1].IsError || !strings.Contains(results[1].Content, "still allowed") {
		t.Fatalf("read-only reviewer command result = %+v", results[1])
	}
}

func TestReviewerWithoutSubmitReviewStopsAsReviewMissing(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{text: "looks fine to me", stopReason: "end_turn"},
	)
	session := newSession(t, env.config(t, protocol.RoleReviewer, client))

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopReviewMissing {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopReviewMissing)
	}
	if outcome.Review != nil {
		t.Fatalf("Review = %+v, want nil", outcome.Review)
	}
}
