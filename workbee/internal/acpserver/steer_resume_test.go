package acpserver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/agent"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// resumeTurn is one scripted model response of the resume and steering tests.
type resumeTurn struct {
	text     string
	calls    []llm.ToolCall
	gate     <-chan struct{}
	startErr error
}

// resumeClient replays scripted turns and records every request it received, so
// a test can assert what the model of a later turn, of a restart or of a retry
// actually saw.
type resumeClient struct {
	mu       sync.Mutex
	turns    []resumeTurn
	index    int
	requests []llm.StreamRequest
}

// newResumeClient builds a client that replays turns in order.
func newResumeClient(turns ...resumeTurn) *resumeClient {
	return &resumeClient{turns: turns}
}

// Provider implements llm.Client.
func (c *resumeClient) Provider() llm.Provider { return llm.ProviderAnthropic }

// Stream implements llm.Client.
func (c *resumeClient) Stream(ctx context.Context, request llm.StreamRequest) (<-chan llm.StreamEvent, error) {
	c.mu.Lock()
	c.requests = append(c.requests, request)
	if c.index >= len(c.turns) {
		c.mu.Unlock()
		return nil, errors.New("resume client: no scripted turn is left")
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
		usage := llm.Usage{InputTokens: 30, OutputTokens: 9}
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
func (c *resumeClient) requestsCopy() []llm.StreamRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]llm.StreamRequest(nil), c.requests...)
}

// requestCount reports how many model requests the client received.
func (c *resumeClient) requestCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.requests)
}

// resumeToolCall builds one tool call of a scripted turn.
func resumeToolCall(t *testing.T, id string, name string, arguments any) llm.ToolCall {
	t.Helper()
	encoded, err := json.Marshal(arguments)
	if err != nil {
		t.Fatalf("encode tool arguments: %v", err)
	}
	return llm.ToolCall{ID: id, Name: name, Arguments: encoded}
}

// resumeTranscriptText concatenates the text of every text block of a
// transcript, so a test can look for a value the model was handed back.
func resumeTranscriptText(messages []llm.Message) string {
	var b strings.Builder
	for _, message := range messages {
		for _, block := range message.Blocks {
			if block.Kind == llm.BlockText {
				b.WriteString(block.Text)
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

// resumeTranscriptToolResults concatenates the content of every tool result of
// a transcript.
func resumeTranscriptToolResults(messages []llm.Message) string {
	var b strings.Builder
	for _, message := range messages {
		for _, result := range message.ToolResults() {
			b.WriteString(result.Content)
			b.WriteString("\n")
		}
	}
	return b.String()
}

// resumeWaitFor polls condition until it holds or the timeout expires.
func resumeWaitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("condition did not hold within the timeout")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// writeWorktreeFile writes one file of a test worktree and creates its parents.
func writeWorktreeFile(t *testing.T, worktree string, relative string, content string) {
	t.Helper()
	path := filepath.Join(worktree, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create worktree directory: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write worktree file: %v", err)
	}
}

// TestFollowUpTurnAndSessionLoadRememberTheToolResults proves the memory promise
// of a session: the tool result a run read is persisted as the checkpoint
// transcript, so a follow-up turn and a restarted server that session/loads the
// snapshot both hand it back to the model.
func TestFollowUpTurnAndSessionLoadRememberTheToolResults(t *testing.T) {
	const launchCode = "4711"
	worktree := t.TempDir()
	writeWorktreeFile(t, worktree, filepath.Join("docs", "notes.md"), "the launch code is "+launchCode+"\n")

	first := newResumeClient(
		resumeTurn{calls: []llm.ToolCall{resumeToolCall(t, "c1", agent.ToolRead, map[string]any{"path": "docs/notes.md"})}},
		resumeTurn{text: "the launch code is " + launchCode},
		resumeTurn{text: "I read it in docs/notes.md"},
	)
	dataDir := t.TempDir()
	broker := newTestBroker(t, first)
	server, harness := startServer(t, broker, func(cfg *Config) { cfg.DataDir = dataDir })

	sessionID := harness.mustStartSession(map[string]any{"cwd": worktree})
	firstResult := resultOf(t, harness.response(harness.promptCall(sessionID, "read docs/notes.md and tell me the launch code")))
	if firstResult["stopReason"] != StopEndTurn {
		t.Fatalf("first stopReason = %v, want %q (result %v)", firstResult["stopReason"], StopEndTurn, firstResult)
	}

	snapshot, err := readSnapshot(dataDir, sessionID)
	if err != nil {
		t.Fatalf("read session snapshot: %v", err)
	}
	if len(snapshot.CheckpointMessages) == 0 {
		t.Fatal("the snapshot carries no checkpoint messages")
	}
	if snapshot.LastCheckpointStep < 1 {
		t.Fatalf("snapshot checkpoint step = %d, want the finished steps of the run", snapshot.LastCheckpointStep)
	}
	if !strings.Contains(resumeTranscriptToolResults(snapshot.CheckpointMessages), launchCode) {
		t.Fatalf("snapshot checkpoint messages lost the tool result: %s",
			resumeTranscriptToolResults(snapshot.CheckpointMessages))
	}

	// The second turn of the same session remembers what the first one read.
	secondResult := resultOf(t, harness.response(harness.promptCall(sessionID, "which launch code did you read?")))
	if secondResult["stopReason"] != StopEndTurn {
		t.Fatalf("second stopReason = %v, want %q (result %v)", secondResult["stopReason"], StopEndTurn, secondResult)
	}
	requests := first.requestsCopy()
	if len(requests) != 3 {
		t.Fatalf("model requests = %d, want 3 (two steps and the follow-up turn)", len(requests))
	}
	secondTurn := requests[2].Messages
	if !strings.Contains(resumeTranscriptToolResults(secondTurn), launchCode) {
		t.Fatalf("second turn lost the tool result of the first turn: %s", resumeTranscriptToolResults(secondTurn))
	}
	if !strings.Contains(resumeTranscriptText(secondTurn), "read docs/notes.md and tell me the launch code") {
		t.Fatalf("second turn lost the first prompt: %s", resumeTranscriptText(secondTurn))
	}

	// A restarted server resumes the same history from the snapshot.
	_ = server.Close()
	restarted := newResumeClient(resumeTurn{text: "the launch code is still " + launchCode})
	restartedBroker := newTestBroker(t, restarted)
	_, restartedHarness := startServer(t, restartedBroker, func(cfg *Config) { cfg.DataDir = dataDir })

	loaded := resultOf(t, restartedHarness.call(MethodSessionLoad, map[string]any{"sessionId": sessionID}))
	if loaded["loaded"] != true {
		t.Fatalf("session/load result = %v, want the session resumed", loaded)
	}
	resumedResult := resultOf(t, restartedHarness.response(restartedHarness.promptCall(sessionID, "what was the launch code?")))
	if resumedResult["stopReason"] != StopEndTurn {
		t.Fatalf("resumed stopReason = %v, want %q (result %v)", resumedResult["stopReason"], StopEndTurn, resumedResult)
	}
	reloaded := restarted.requestsCopy()
	if len(reloaded) != 1 {
		t.Fatalf("model requests after the restart = %d, want 1", len(reloaded))
	}
	if !strings.Contains(resumeTranscriptToolResults(reloaded[0].Messages), launchCode) {
		t.Fatalf("the restarted session lost the tool result: %s", resumeTranscriptToolResults(reloaded[0].Messages))
	}
	if !strings.Contains(resumeTranscriptText(reloaded[0].Messages), "what was the launch code?") {
		t.Fatalf("the restarted session lost the new prompt: %s", resumeTranscriptText(reloaded[0].Messages))
	}
}

// TestRetryAfterAFailedRunResumesFromTheLastCheckpoint proves the retry promise:
// a run that dies in its second step still leaves the checkpoint of the first
// step on disk, so the prompt that retries it continues that transcript instead
// of starting over.
func TestRetryAfterAFailedRunResumesFromTheLastCheckpoint(t *testing.T) {
	const launchCode = "4711"
	worktree := t.TempDir()
	writeWorktreeFile(t, worktree, filepath.Join("docs", "notes.md"), "the launch code is "+launchCode+"\n")

	client := newResumeClient(
		resumeTurn{calls: []llm.ToolCall{resumeToolCall(t, "c1", agent.ToolRead, map[string]any{"path": "docs/notes.md"})}},
		resumeTurn{startErr: refusedKey()},
		resumeTurn{text: "the work is finished"},
	)
	dataDir := t.TempDir()
	broker := newTestBroker(t, client)
	_, harness := startServer(t, broker, func(cfg *Config) { cfg.DataDir = dataDir })

	sessionID := harness.mustStartSession(map[string]any{"cwd": worktree})
	rpcErr := errorOf(t, harness.response(harness.promptCall(sessionID, "read docs/notes.md and report the code")))
	if code := errorCode(t, rpcErr); code != codeRunFailed {
		t.Fatalf("session/prompt error code = %d, want %d (error %v)", code, codeRunFailed, rpcErr)
	}

	snapshot, err := readSnapshot(dataDir, sessionID)
	if err != nil {
		t.Fatalf("read session snapshot: %v", err)
	}
	if len(snapshot.CheckpointMessages) == 0 {
		t.Fatal("the failed run left no checkpoint messages on disk")
	}
	if !strings.Contains(resumeTranscriptToolResults(snapshot.CheckpointMessages), launchCode) {
		t.Fatalf("the checkpoint of the failed run lost the tool result: %s",
			resumeTranscriptToolResults(snapshot.CheckpointMessages))
	}

	retried := resultOf(t, harness.response(harness.promptCall(sessionID, "continue and finish the work")))
	if retried["stopReason"] != StopEndTurn {
		t.Fatalf("retry stopReason = %v, want %q (result %v)", retried["stopReason"], StopEndTurn, retried)
	}

	requests := client.requestsCopy()
	if len(requests) != 3 {
		t.Fatalf("model requests = %d, want 3 (two steps of the failed run and the retry)", len(requests))
	}
	resumed := requests[2].Messages
	if !strings.Contains(resumeTranscriptToolResults(resumed), launchCode) {
		t.Fatalf("the retry lost the tool result of the failed run: %s", resumeTranscriptToolResults(resumed))
	}
	if !strings.Contains(resumeTranscriptText(resumed), "continue and finish the work") {
		t.Fatalf("the retry lost its own prompt: %s", resumeTranscriptText(resumed))
	}
	if !strings.Contains(resumeTranscriptText(resumed), "read docs/notes.md and report the code") {
		t.Fatalf("the retry lost the prompt of the failed run: %s", resumeTranscriptText(resumed))
	}
}

// TestSessionSteerRedirectsTheRunningPromptWithoutStoppingIt proves the hot
// steering promise of the protocol: initialize advertises the capability, a
// session/steer sent while a prompt is running reaches the next model request
// as a user message, the run keeps its tool results and the prompt still
// answers with its own stop reason.
func TestSessionSteerRedirectsTheRunningPromptWithoutStoppingIt(t *testing.T) {
	const instruction = "skip the draft and answer the question directly"
	worktree := t.TempDir()
	release := make(chan struct{})
	client := newResumeClient(
		resumeTurn{
			calls: []llm.ToolCall{resumeToolCall(t, "c1", agent.ToolWrite, map[string]any{
				"path":    "docs/draft.md",
				"content": "draft\n",
			})},
			gate: release,
		},
		resumeTurn{text: "answered the question"},
	)
	broker := newTestBroker(t, client)
	_, harness := startServer(t, broker, nil)

	handshake := resultOf(t, harness.call(MethodInitialize, map[string]any{"protocolVersion": 1}))
	agentCaps, _ := handshake["agentCapabilities"].(map[string]any)
	promptCaps, _ := agentCaps["promptCapabilities"].(map[string]any)
	if promptCaps["steer"] != true {
		t.Fatalf("promptCapabilities = %v, want steer enabled", promptCaps)
	}

	sessionID := harness.mustStartSession(map[string]any{"cwd": worktree})
	promptID := harness.promptCall(sessionID, "write a draft of the release notes")
	active := waitForRun(t, broker)
	// The first model request is in flight, so the instruction is queued while
	// the bee still has work to do.
	resumeWaitFor(t, 10*time.Second, func() bool { return client.requestCount() >= 1 })

	steered := resultOf(t, harness.call(MethodSessionSteer, map[string]any{
		"sessionId": sessionID,
		"text":      instruction,
	}))
	if steered["steered"] != true {
		t.Fatalf("session/steer result = %v, want the instruction accepted", steered)
	}
	if steered["accepted"] != true {
		t.Fatalf("session/steer result = %v, want the accepted flag the host reads", steered)
	}
	if steered["runId"] != active.RunID {
		t.Fatalf("session/steer runId = %v, want the active run %q", steered["runId"], active.RunID)
	}
	if steered["sessionId"] != sessionID {
		t.Fatalf("session/steer sessionId = %v, want %q", steered["sessionId"], sessionID)
	}

	close(release)
	answer := resultOf(t, harness.response(promptID))
	if answer["stopReason"] != StopEndTurn {
		t.Fatalf("stopReason = %v, want %q (result %v)", answer["stopReason"], StopEndTurn, answer)
	}
	if answer["finalMessage"] != "answered the question" {
		t.Fatalf("finalMessage = %v, want the answer of the steered step", answer["finalMessage"])
	}

	requests := client.requestsCopy()
	if len(requests) != 2 {
		t.Fatalf("model requests = %d, want 2 (the steering opens a new step)", len(requests))
	}
	next := requests[1].Messages
	if !strings.Contains(resumeTranscriptText(next), instruction) {
		t.Fatalf("the steered step lost the instruction: %s", resumeTranscriptText(next))
	}
	if !strings.Contains(resumeTranscriptToolResults(next), "docs/draft.md") {
		t.Fatalf("the steered step lost the tool result of the running step: %s",
			resumeTranscriptToolResults(next))
	}

	// The client is told the instruction was taken.
	notified := false
	for _, message := range harness.updates() {
		params, _ := message["params"].(map[string]any)
		update, _ := params["update"].(map[string]any)
		if update["kind"] == agent.EventRunSteered && update["text"] == instruction {
			notified = true
		}
	}
	if !notified {
		t.Fatalf("session updates = %v, want a %q notification", harness.updateKinds(), agent.EventRunSteered)
	}

	// A session without an active prompt has nothing to steer.
	rpcErr := errorOf(t, harness.call(MethodSessionSteer, map[string]any{
		"sessionId": sessionID,
		"text":      instruction,
	}))
	if code := errorCode(t, rpcErr); code != codeInvalidRequest {
		t.Fatalf("session/steer error code = %d, want %d (error %v)", code, codeInvalidRequest, rpcErr)
	}
}

// TestSessionSteerRejectsUnknownSessionAndBlankInstruction covers the request
// validation of session/steer.
func TestSessionSteerRejectsUnknownSessionAndBlankInstruction(t *testing.T) {
	broker := newTestBroker(t, newResumeClient(resumeTurn{text: "unused"}))
	_, harness := startServer(t, broker, nil)
	sessionID := harness.mustStartSession(map[string]any{"cwd": t.TempDir()})

	rpcErr := errorOf(t, harness.call(MethodSessionSteer, map[string]any{
		"sessionId": "session-missing",
		"text":      "change direction",
	}))
	if code := errorCode(t, rpcErr); code != codeSessionMissing {
		t.Fatalf("session/steer unknown session code = %d, want %d (error %v)", code, codeSessionMissing, rpcErr)
	}

	rpcErr = errorOf(t, harness.call(MethodSessionSteer, map[string]any{
		"sessionId": sessionID,
		"text":      "   ",
	}))
	if code := errorCode(t, rpcErr); code != codeInvalidParams {
		t.Fatalf("session/steer blank instruction code = %d, want %d (error %v)", code, codeInvalidParams, rpcErr)
	}
}
