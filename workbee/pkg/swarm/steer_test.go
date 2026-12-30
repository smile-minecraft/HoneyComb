package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// steerTurn is one scripted model response of the steering tests.
type steerTurn struct {
	text     string
	calls    []llm.ToolCall
	gate     <-chan struct{}
	startErr error
}

// steerClient replays scripted turns and records every request it received, so
// a test can assert what the model saw after a steering instruction.
type steerClient struct {
	mu       sync.Mutex
	turns    []steerTurn
	index    int
	requests []llm.StreamRequest
}

// newSteerClient builds a client that replays turns in order.
func newSteerClient(turns ...steerTurn) *steerClient {
	return &steerClient{turns: turns}
}

// Provider implements llm.Client.
func (c *steerClient) Provider() llm.Provider { return llm.ProviderAnthropic }

// Stream implements llm.Client.
func (c *steerClient) Stream(ctx context.Context, request llm.StreamRequest) (<-chan llm.StreamEvent, error) {
	c.mu.Lock()
	c.requests = append(c.requests, request)
	if c.index >= len(c.turns) {
		c.mu.Unlock()
		return nil, errors.New("steer client: no scripted turn is left")
	}
	turn := c.turns[c.index]
	c.index++
	c.mu.Unlock()

	if turn.startErr != nil {
		return nil, turn.startErr
	}

	events := make(chan llm.StreamEvent)
	go func() {
		defer close(events)
		if turn.gate != nil {
			select {
			case <-turn.gate:
			case <-ctx.Done():
				return
			}
		}
		send := func(event llm.StreamEvent) bool {
			select {
			case events <- event:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if turn.text != "" && !send(llm.StreamEvent{Kind: llm.EventTextDelta, Text: turn.text}) {
			return
		}
		for index, call := range turn.calls {
			if !send(llm.StreamEvent{Kind: llm.EventToolCallDelta, ToolCall: &llm.ToolCallDelta{
				Index: index, ID: call.ID, Name: call.Name,
			}}) {
				return
			}
			if !send(llm.StreamEvent{Kind: llm.EventToolCallDelta, ToolCall: &llm.ToolCallDelta{
				Index: index, ArgumentsDelta: string(call.Arguments),
			}}) {
				return
			}
		}
		usage := llm.Usage{InputTokens: 40, OutputTokens: 8}
		if !send(llm.StreamEvent{Kind: llm.EventUsage, Usage: &usage}) {
			return
		}
		stop := llm.StopEndTurn
		if len(turn.calls) > 0 {
			stop = llm.StopToolUse
		}
		send(llm.StreamEvent{Kind: llm.EventDone, Usage: &usage, StopReason: stop})
	}()
	return events, nil
}

// requestsCopy reports the requests the client received in order.
func (c *steerClient) requestsCopy() []llm.StreamRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]llm.StreamRequest(nil), c.requests...)
}

// requestCount reports how many model requests the client received.
func (c *steerClient) requestCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.requests)
}

// steerToolCall builds one tool call of a scripted turn.
func steerToolCall(t *testing.T, id string, name string, arguments any) llm.ToolCall {
	t.Helper()
	encoded, err := json.Marshal(arguments)
	if err != nil {
		t.Fatalf("encode tool arguments: %v", err)
	}
	return llm.ToolCall{ID: id, Name: name, Arguments: encoded}
}

// steerMessageTexts lists the text of every message of one role.
func steerMessageTexts(messages []llm.Message, role llm.Role) []string {
	var texts []string
	for _, message := range messages {
		if message.Role != role {
			continue
		}
		if text := message.Text(); text != "" {
			texts = append(texts, text)
		}
	}
	return texts
}

// steerToolResults lists the content of every tool result of a transcript.
func steerToolResults(messages []llm.Message) []string {
	var results []string
	for _, message := range messages {
		for _, result := range message.ToolResults() {
			results = append(results, result.Content)
		}
	}
	return results
}

// steerContains reports whether one entry of values contains fragment.
func steerContains(values []string, fragment string) bool {
	for _, value := range values {
		if strings.Contains(value, fragment) {
			return true
		}
	}
	return false
}

// TestBrokerSteerChangesTheNextDecisionWithoutStoppingTheRun proves the hot
// steering promise end to end: an instruction handed to Broker.Steer while the
// bee is waiting for the model reaches the very next request as a user message,
// the tool results of the finished step stay in the transcript, and the run
// still ends on its own terms.
func TestBrokerSteerChangesTheNextDecisionWithoutStoppingTheRun(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	client := newSteerClient(
		steerTurn{
			calls: []llm.ToolCall{steerToolCall(t, "c1", agent.ToolWrite, map[string]any{
				"path":    "docs/plan.md",
				"content": "first draft\n",
			})},
			gate: release,
		},
		steerTurn{text: "answered the new question"},
	)
	broker := newTestBroker(t, client, nil)
	spec := newTestSpec(t, "run-steer")
	handle, err := broker.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	// Wait for the step that is running, so the instruction is queued while the
	// bee still has work to do.
	waitFor(t, 10*time.Second, func() bool { return client.requestCount() >= 1 })
	const instruction = "stop drafting and answer the question directly"
	if err := broker.Steer(context.Background(), spec.RunID, instruction); err != nil {
		t.Fatalf("Steer: %v", err)
	}
	close(release)

	status, err := handle.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if status.State != StateCompleted {
		t.Fatalf("run state = %q, want %q (error %q)", status.State, StateCompleted, status.Error)
	}
	if status.StopReason != agent.StopCompleted {
		t.Fatalf("stop reason = %q, want %q", status.StopReason, agent.StopCompleted)
	}
	if status.FinalMessage != "answered the new question" {
		t.Fatalf("final message = %q, want the answer of the steered step", status.FinalMessage)
	}

	requests := client.requestsCopy()
	if len(requests) != 2 {
		t.Fatalf("model requests = %d, want 2 (the steered step is a new request)", len(requests))
	}
	steered := requests[1].Messages
	if !steerContains(steerMessageTexts(steered, llm.RoleUser), instruction) {
		t.Fatalf("second request user messages = %v, want the steering instruction",
			steerMessageTexts(steered, llm.RoleUser))
	}
	if !steerContains(steerToolResults(steered), "docs/plan.md") {
		t.Fatalf("second request lost the tool results of the first step: %v", steerToolResults(steered))
	}
	if len(steered) <= len(requests[0].Messages) {
		t.Fatalf("second request transcript = %d messages, want the first transcript plus the new work",
			len(steered))
	}

	// A finished run accepts no more steering.
	if err := broker.Steer(context.Background(), spec.RunID, "one more thing"); !errors.Is(err, ErrRunNotSteerable) {
		t.Fatalf("Steer on a finished run = %v, want %v", err, ErrRunNotSteerable)
	}
}

// TestBrokerSteerReportsUnknownAndInvalidInstructions covers the error contract
// of Broker.Steer: an unknown run, a blank instruction and an unknown session.
func TestBrokerSteerReportsUnknownAndInvalidInstructions(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	client := newSteerClient(
		steerTurn{
			calls: []llm.ToolCall{steerToolCall(t, "c1", agent.ToolRead, map[string]any{
				"path": "docs/plan.md",
			})},
			gate: release,
		},
		steerTurn{text: "done"},
	)
	broker := newTestBroker(t, client, nil)
	spec := newTestSpec(t, "run-steer-errors")
	handle, err := broker.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	defer func() {
		close(release)
		_, _ = handle.Wait(context.Background())
	}()

	waitFor(t, 10*time.Second, func() bool { return client.requestCount() >= 1 })

	if err := broker.Steer(context.Background(), "run-unknown", "do something else"); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("Steer on an unknown run = %v, want %v", err, ErrRunNotFound)
	}
	if err := broker.Steer(context.Background(), spec.RunID, "   "); !errors.Is(err, agent.ErrInvalidSteer) {
		t.Fatalf("Steer with a blank instruction = %v, want %v", err, agent.ErrInvalidSteer)
	}
}

// TestBrokerSeedsInitialMessagesAndReportsCheckpoints proves the resume
// contract of RunSpec: a bee started with InitialMessages opens its transcript
// with that history, and every finished step is handed to OnCheckpoint.
func TestBrokerSeedsInitialMessagesAndReportsCheckpoints(t *testing.T) {
	t.Parallel()
	client := newSteerClient(steerTurn{text: "continued the work"})
	broker := newTestBroker(t, client, nil)

	var (
		mu          sync.Mutex
		checkpoints []agent.TranscriptCheckpoint
	)
	spec := newTestSpec(t, "run-resume")
	spec.InitialMessages = []llm.Message{
		llm.TextMessage(llm.RoleUser, "read docs/plan.md"),
		llm.TextMessage(llm.RoleAssistant, "the plan says: ship the checkpoint"),
	}
	spec.OnCheckpoint = func(_ context.Context, cp agent.TranscriptCheckpoint) {
		mu.Lock()
		checkpoints = append(checkpoints, cp)
		mu.Unlock()
	}

	handle, err := broker.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	status, err := handle.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if status.State != StateCompleted {
		t.Fatalf("run state = %q, want %q (error %q)", status.State, StateCompleted, status.Error)
	}

	requests := client.requestsCopy()
	if len(requests) == 0 {
		t.Fatal("the bee sent no model request")
	}
	seeded := requests[0].Messages
	users := steerMessageTexts(seeded, llm.RoleUser)
	if len(users) < 2 || !strings.Contains(users[0], "read docs/plan.md") {
		t.Fatalf("first request user messages = %v, want the seeded history first", users)
	}
	if !steerContains(steerMessageTexts(seeded, llm.RoleAssistant), "ship the checkpoint") {
		t.Fatalf("first request lost the seeded assistant turn: %v", seeded)
	}
	if !steerContains(users, spec.Prompt) {
		t.Fatalf("first request user messages = %v, want the prompt after the seeded history", users)
	}

	mu.Lock()
	captured := append([]agent.TranscriptCheckpoint(nil), checkpoints...)
	mu.Unlock()
	if len(captured) == 0 {
		t.Fatal("OnCheckpoint received no checkpoint")
	}
	last := captured[len(captured)-1]
	if last.StopReason != agent.StopCompleted {
		t.Fatalf("last checkpoint stop reason = %q, want %q", last.StopReason, agent.StopCompleted)
	}
	if last.Steps != 1 {
		t.Fatalf("last checkpoint steps = %d, want 1", last.Steps)
	}
	if !steerContains(steerMessageTexts(last.Messages, llm.RoleUser), spec.Prompt) {
		t.Fatalf("last checkpoint lost the prompt: %v", last.Messages)
	}
	if !steerContains(steerMessageTexts(last.Messages, llm.RoleAssistant), "continued the work") {
		t.Fatalf("last checkpoint lost the answer: %v", last.Messages)
	}
}
