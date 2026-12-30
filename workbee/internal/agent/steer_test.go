package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// steerProbeTool is the test only tool that blocks until the test releases it,
// so a steering instruction can be queued while a tool is still running.
const steerProbeTool = "steerProbe"

// registerSteerProbe adds the blocking probe tool to session and relocks the
// prompt prefix, because the tool joins the registry after the session locked
// it. The returned channel receives once when the tool starts, and release
// unblocks every call of the tool.
func registerSteerProbe(t *testing.T, session *Session) (<-chan struct{}, func()) {
	t.Helper()
	started := make(chan struct{}, 1)
	releaseCh := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCh) }) }
	probe := &Tool{
		Name:        steerProbeTool,
		Description: "test only tool that blocks until the test releases it",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"note":{"type":"string"}}}`),
		ReadOnly:    true,
		handler: func(_ context.Context, _ Call) (Result, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			<-releaseCh
			return Result{Text: "probe finished"}, nil
		},
	}
	if err := session.Registry().register(probe); err != nil {
		t.Fatalf("register the probe tool: %v", err)
	}
	session.prefixHash = PrefixHash(session.cfg.Model, session.SystemPrompt(), session.Registry().Defs())
	return started, release
}

// steerInjectingClient answers like a scripted client and queues a steering
// instruction while it is answering one chosen request. That is the window a
// provider leaves open between a model request and the end of the turn, which a
// test cannot reach by calling Steer from another goroutine without racing the
// loop.
type steerInjectingClient struct {
	*scriptedClient
	// session receives the instruction; it is set once the session that wraps
	// this client exists.
	session *Session
	// steer is the instruction queued while the request at is answered.
	steer string
	// at is the one based index of the request during which steer is queued.
	at int
	// cancel, when set, runs right after Steer, so the request of that step
	// fails the way a provider call does after the caller cancelled the run.
	cancel func()

	mu       sync.Mutex
	seen     int
	steerErr error
}

// Stream implements llm.Client.
func (c *steerInjectingClient) Stream(ctx context.Context, request llm.StreamRequest) (<-chan llm.StreamEvent, error) {
	c.mu.Lock()
	c.seen++
	index := c.seen
	c.mu.Unlock()
	if index == c.at {
		err := c.session.Steer(c.steer)
		c.mu.Lock()
		c.steerErr = err
		c.mu.Unlock()
		if c.cancel != nil {
			c.cancel()
		}
	}
	return c.scriptedClient.Stream(ctx, request)
}

// err returns the outcome of the injected Steer call.
func (c *steerInjectingClient) err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.steerErr
}

// TestSteerInjectsBetweenStepsWithoutInterruptingTools proves the two
// promises of steering at once: the tool of step one runs to completion while
// the instruction is queued, and the model request of step two carries both the
// full tool result of step one and the new instruction.
func TestSteerInjectsBetweenStepsWithoutInterruptingTools(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "c1", steerProbeTool, map[string]any{"note": "step one"})},
			usage:      llm.Usage{InputTokens: 100, OutputTokens: 20},
			stopReason: llm.StopToolUse,
		},
		scriptedTurn{
			text:       "switched to plan B",
			usage:      llm.Usage{InputTokens: 120, OutputTokens: 10},
			stopReason: llm.StopEndTurn,
		},
	)
	events := &recordingEventSink{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Events = events
	session := newSession(t, cfg)
	started, release := registerSteerProbe(t, session)
	defer release()

	outcomes := make(chan *Outcome, 1)
	errs := make(chan error, 1)
	go func() {
		outcome, err := session.Run(context.Background())
		if err != nil {
			errs <- err
			return
		}
		outcomes <- outcome
	}()

	select {
	case <-started:
	case err := <-errs:
		t.Fatalf("Run failed before the probe tool started: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the probe tool never started")
	}

	if err := session.Steer("  switch to plan B  "); err != nil {
		t.Fatalf("Steer: %v", err)
	}
	if got := session.PendingSteer(); got != 1 {
		t.Fatalf("PendingSteer = %d, want 1", got)
	}
	// The tool is still running: steering must not have interrupted it.
	release()

	var outcome *Outcome
	select {
	case outcome = <-outcomes:
	case err := <-errs:
		t.Fatalf("Run: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not finish after the probe tool was released")
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	if outcome.Steps != 2 {
		t.Fatalf("Steps = %d, want 2", outcome.Steps)
	}

	requests := client.Requests()
	if len(requests) != 2 {
		t.Fatalf("model requests = %d, want 2", len(requests))
	}
	if containsFragment(messageTexts(requests[0].Messages, llm.RoleUser), "switch to plan B") {
		t.Fatalf("the first model request already carried the steering instruction: %v",
			messageTexts(requests[0].Messages, llm.RoleUser))
	}

	second := requests[1].Messages
	if results := toolResultTexts(second); !containsFragment(results, "probe finished") {
		t.Fatalf("the second model request lost the tool result of step one: %v", results)
	}
	if instructions := messageTexts(second, llm.RoleUser); !containsFragment(instructions, "switch to plan B") {
		t.Fatalf("the second model request lost the steering instruction: %v", instructions)
	}
	resultIndex := messageIndexWithText(second, llm.RoleTool, "probe finished")
	steerIndex := messageIndexWithText(second, llm.RoleUser, "switch to plan B")
	if resultIndex < 0 || steerIndex < 0 {
		t.Fatalf("the second request is missing a message (tool result at %d, steer at %d)", resultIndex, steerIndex)
	}
	if steerIndex <= resultIndex {
		t.Fatalf("the steering instruction is at message %d, the tool result at %d: the instruction must follow the result",
			steerIndex, resultIndex)
	}
	if got := events.Count(EventRunSteered); got != 1 {
		t.Fatalf("EventRunSteered events = %d, want 1 (got %v)", got, events.Kinds())
	}
	if got := session.PendingSteer(); got != 0 {
		t.Fatalf("PendingSteer = %d after the run, want 0", got)
	}
}

// TestSteerRejectsBlankTextAndClosedSessions covers the documented failures.
func TestSteerRejectsBlankTextAndClosedSessions(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(scriptedTurn{text: "done", stopReason: llm.StopEndTurn})
	session := newSession(t, env.config(t, protocol.RoleWorker, client))
	t.Cleanup(func() { _ = session.Close() })

	for _, blank := range []string{"", "   ", "\t\n"} {
		if err := session.Steer(blank); !errors.Is(err, ErrInvalidSteer) {
			t.Fatalf("Steer(%q) error = %v, want %v", blank, err, ErrInvalidSteer)
		}
	}
	if err := session.Steer("keep going"); err != nil {
		t.Fatalf("Steer before the run: %v", err)
	}
	if _, err := session.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := session.Steer("too late"); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("Steer after the run error = %v, want %v", err, ErrSessionClosed)
	}
}

// TestSteerQueueIsBounded proves the queue rejects an instruction it cannot
// hold instead of growing without limit.
func TestSteerQueueIsBounded(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(scriptedTurn{text: "done", stopReason: llm.StopEndTurn})
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.SteerQueueCapacity = 2
	session := newSession(t, cfg)
	t.Cleanup(func() { _ = session.Close() })

	for i, text := range []string{"first", "second"} {
		if err := session.Steer(text); err != nil {
			t.Fatalf("Steer(%d): %v", i, err)
		}
	}
	err := session.Steer("third")
	if !errors.Is(err, ErrSteerQueueFull) {
		t.Fatalf("Steer on a full queue error = %v, want %v", err, ErrSteerQueueFull)
	}
	if got := session.PendingSteer(); got != 2 {
		t.Fatalf("PendingSteer = %d, want 2", got)
	}
}

// TestSteerAcceptedBeforeRunReachesTheFirstModelRequest proves a steering
// instruction accepted before the loop started is not stranded in the queue: it
// is already part of the very first model request.
func TestSteerAcceptedBeforeRunReachesTheFirstModelRequest(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(scriptedTurn{
		text:       "reported back",
		usage:      llm.Usage{InputTokens: 80, OutputTokens: 6},
		stopReason: llm.StopEndTurn,
	})
	events := &recordingEventSink{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Events = events
	session := newSession(t, cfg)

	if err := session.Steer("report back before you finish"); err != nil {
		t.Fatalf("Steer before the run: %v", err)
	}
	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	if outcome.Steps != 1 {
		t.Fatalf("Steps = %d, want 1", outcome.Steps)
	}

	requests := client.Requests()
	if len(requests) != 1 {
		t.Fatalf("model requests = %d, want 1", len(requests))
	}
	instructions := messageTexts(requests[0].Messages, llm.RoleUser)
	if !containsFragment(instructions, "report back before you finish") {
		t.Fatalf("the first model request lost the instruction accepted before Run: %v", instructions)
	}
	if got := events.Count(EventRunSteered); got != 1 {
		t.Fatalf("EventRunSteered events = %d, want 1 (got %v)", got, events.Kinds())
	}
	if got := session.PendingSteer(); got != 0 {
		t.Fatalf("PendingSteer = %d after the run, want 0", got)
	}
}

// TestSteerKeepsTheTurnOpenWhenTheModelEndsWithoutToolCalls proves a steering
// instruction that arrives while the model answers a turn without tool calls is
// not dropped by the end of the run: it becomes a user message and the loop
// runs one more step so the model can react to it.
func TestSteerKeepsTheTurnOpenWhenTheModelEndsWithoutToolCalls(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	base := newScriptedClient(
		scriptedTurn{
			text:       "I am done",
			usage:      llm.Usage{InputTokens: 70, OutputTokens: 9},
			stopReason: llm.StopEndTurn,
		},
		scriptedTurn{
			text:       "followed the new direction",
			usage:      llm.Usage{InputTokens: 95, OutputTokens: 11},
			stopReason: llm.StopEndTurn,
		},
	)
	client := &steerInjectingClient{
		scriptedClient: base,
		steer:          "wait, change direction first",
		at:             1,
	}
	events := &recordingEventSink{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Events = events
	session := newSession(t, cfg)
	client.session = session

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := client.err(); err != nil {
		t.Fatalf("Steer while the model was answering: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	if outcome.Steps != 2 {
		t.Fatalf("Steps = %d, want 2: the steering instruction must keep the turn open", outcome.Steps)
	}
	if outcome.FinalMessage != "followed the new direction" {
		t.Fatalf("FinalMessage = %q, want the answer to the steering instruction", outcome.FinalMessage)
	}

	requests := base.Requests()
	if len(requests) != 2 {
		t.Fatalf("model requests = %d, want 2", len(requests))
	}
	second := requests[1].Messages
	instructions := messageTexts(second, llm.RoleUser)
	if !containsFragment(instructions, "wait, change direction first") {
		t.Fatalf("the second model request lost the steering instruction: %v", instructions)
	}
	answerIndex := messageIndexWithText(second, llm.RoleAssistant, "I am done")
	steerIndex := messageIndexWithText(second, llm.RoleUser, "wait, change direction first")
	if answerIndex < 0 || steerIndex < 0 {
		t.Fatalf("the second request is missing a message (answer at %d, steer at %d)", answerIndex, steerIndex)
	}
	if steerIndex <= answerIndex {
		t.Fatalf("the steering instruction is at message %d, the answer at %d: the instruction must follow the answer",
			steerIndex, answerIndex)
	}
	if got := events.Count(EventRunSteered); got != 1 {
		t.Fatalf("EventRunSteered events = %d, want 1 (got %v)", got, events.Kinds())
	}
	if got := session.PendingSteer(); got != 0 {
		t.Fatalf("PendingSteer = %d after the run, want 0", got)
	}
}

// messageTexts returns the text blocks of every message of role.
func messageTexts(messages []llm.Message, role llm.Role) []string {
	var texts []string
	for _, message := range messages {
		if message.Role != role {
			continue
		}
		for _, block := range message.Blocks {
			if block.Kind == llm.BlockText {
				texts = append(texts, block.Text)
			}
		}
	}
	return texts
}

// toolResultTexts returns the content of every tool result in messages.
func toolResultTexts(messages []llm.Message) []string {
	var texts []string
	for _, message := range messages {
		if message.Role != llm.RoleTool {
			continue
		}
		for _, block := range message.Blocks {
			if block.Kind == llm.BlockToolResult && block.ToolResult != nil {
				texts = append(texts, block.ToolResult.Content)
			}
		}
	}
	return texts
}

// messageIndexWithText returns the index of the first message of role whose
// text or tool result contains want, or -1.
func messageIndexWithText(messages []llm.Message, role llm.Role, want string) int {
	for i, message := range messages {
		if message.Role != role {
			continue
		}
		for _, block := range message.Blocks {
			switch {
			case block.Kind == llm.BlockText && strings.Contains(block.Text, want):
				return i
			case block.Kind == llm.BlockToolResult && block.ToolResult != nil &&
				strings.Contains(block.ToolResult.Content, want):
				return i
			}
		}
	}
	return -1
}
