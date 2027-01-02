package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// checkpointRecorder captures every checkpoint a session hands to
// Config.OnCheckpoint.
type checkpointRecorder struct {
	mu          sync.Mutex
	checkpoints []TranscriptCheckpoint
}

// hook is the Config.OnCheckpoint callback.
func (r *checkpointRecorder) hook(_ context.Context, cp TranscriptCheckpoint) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkpoints = append(r.checkpoints, cp)
}

// all returns a copy of the captured checkpoints.
func (r *checkpointRecorder) all() []TranscriptCheckpoint {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]TranscriptCheckpoint(nil), r.checkpoints...)
}

// last returns the newest checkpoint and fails the test when there is none.
func (r *checkpointRecorder) last(t *testing.T) TranscriptCheckpoint {
	t.Helper()
	checkpoints := r.all()
	if len(checkpoints) == 0 {
		t.Fatal("no checkpoint was reported")
	}
	return checkpoints[len(checkpoints)-1]
}

// toolCallNames lists the tool call names of the transcript in order.
func toolCallNames(messages []llm.Message) []string {
	var names []string
	for _, message := range messages {
		for _, block := range message.Blocks {
			if block.Kind == llm.BlockToolCall && block.ToolCall != nil {
				names = append(names, block.ToolCall.Name)
			}
		}
	}
	return names
}

// TestCheckpointSnapshotsEveryStepAndResumesAfterModelFailure proves the retry
// promise: the checkpoint taken before the provider crash carries the whole
// transcript of the finished steps, and a new session seeded with it sees that
// work in its very first model request.
func TestCheckpointSnapshotsEveryStepAndResumesAfterModelFailure(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient(
		scriptedTurn{
			calls: []llm.ToolCall{toolCall(t, "c1", ToolWrite, map[string]any{
				"path":    "docs/notes.md",
				"content": "plan content\n",
			})},
			usage:      llm.Usage{InputTokens: 90, OutputTokens: 15},
			stopReason: llm.StopToolUse,
		},
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "c2", ToolRead, map[string]any{"path": "docs/notes.md"})},
			usage:      llm.Usage{InputTokens: 110, OutputTokens: 18},
			stopReason: llm.StopToolUse,
		},
		scriptedTurn{startErr: errors.New("provider is unreachable")},
	)
	recorder := &checkpointRecorder{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.OnCheckpoint = recorder.hook
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err == nil {
		t.Fatal("Run error = nil, want the provider failure of step three")
	}
	if outcome == nil || outcome.StopReason != StopError {
		t.Fatalf("Outcome = %+v, want stop reason %q", outcome, StopError)
	}

	checkpoints := recorder.all()
	if len(checkpoints) != 3 {
		t.Fatalf("checkpoints = %d, want 3 (one per finished step and one for the failed run)", len(checkpoints))
	}
	for i, want := range []int64{1, 2} {
		if checkpoints[i].Steps != want {
			t.Fatalf("checkpoint %d Steps = %d, want %d", i, checkpoints[i].Steps, want)
		}
		if checkpoints[i].StopReason != "" {
			t.Fatalf("checkpoint %d StopReason = %q, want empty while the run is going", i, checkpoints[i].StopReason)
		}
	}
	last := recorder.last(t)
	if last.StopReason != StopError {
		t.Fatalf("last checkpoint StopReason = %q, want %q", last.StopReason, StopError)
	}
	if last.Steps != 2 {
		t.Fatalf("last checkpoint Steps = %d, want 2", last.Steps)
	}
	if !containsFragment(last.ModifiedFiles, "docs/notes.md") {
		t.Fatalf("last checkpoint ModifiedFiles = %v, want docs/notes.md", last.ModifiedFiles)
	}
	if !containsFragment(toolResultTexts(last.Messages), "plan content") {
		t.Fatalf("last checkpoint lost the tool results: %v", toolResultTexts(last.Messages))
	}

	// The checkpoint is a deep copy: mutating it must not reach the session.
	checkpoints[0].Messages[0].Blocks[0].Text = "tampered"
	if got := messageTexts(session.Messages(), llm.RoleUser); !containsFragment(got, "implement the feature") {
		t.Fatalf("the session transcript shares memory with the checkpoint: %v", got)
	}

	// Restart from the last checkpoint as if the work had never crashed.
	resumeClient := newScriptedClient(scriptedTurn{
		text:       "resumed the work",
		usage:      llm.Usage{InputTokens: 200, OutputTokens: 12},
		stopReason: llm.StopEndTurn,
	})
	resumeCfg := env.config(t, protocol.RoleWorker, resumeClient)
	resumeCfg.InitialMessages = last.Messages
	resumeCfg.Instructions = "continue the work"
	resumed := newSession(t, resumeCfg)

	// NewSession deep copies the history it was handed.
	last.Messages[0].Blocks[0].Text = "tampered again"
	resumedMessages := resumed.Messages()
	if len(resumedMessages) != len(last.Messages)+1 {
		t.Fatalf("resumed transcript = %d messages, want %d", len(resumedMessages), len(last.Messages)+1)
	}
	if got := resumedMessages[0].Blocks[0].Text; got != "implement the feature" {
		t.Fatalf("resumed transcript shares memory with InitialMessages: %q", got)
	}
	if got := resumedMessages[len(resumedMessages)-1].Blocks[0].Text; got != "continue the work" {
		t.Fatalf("resumed transcript ends with %q, want the new instructions", got)
	}

	resumeOutcome, err := resumed.Run(context.Background())
	if err != nil {
		t.Fatalf("Run of the resumed session: %v", err)
	}
	if resumeOutcome.StopReason != StopCompleted {
		t.Fatalf("resumed StopReason = %q, want %q", resumeOutcome.StopReason, StopCompleted)
	}
	requests := resumeClient.Requests()
	if len(requests) != 1 {
		t.Fatalf("resumed model requests = %d, want 1", len(requests))
	}
	first := requests[0].Messages
	if len(first) != len(last.Messages)+1 {
		t.Fatalf("first resumed request = %d messages, want %d", len(first), len(last.Messages)+1)
	}
	if names := toolCallNames(first); !containsFragment(names, ToolWrite) || !containsFragment(names, ToolRead) {
		t.Fatalf("first resumed request lost the tool calls of the crashed run: %v", names)
	}
	if results := toolResultTexts(first); !containsFragment(results, "plan content") {
		t.Fatalf("first resumed request lost the tool results of the crashed run: %v", results)
	}
	instructions := messageTexts(first, llm.RoleUser)
	if !containsFragment(instructions, "implement the feature") {
		t.Fatalf("first resumed request lost the original instructions: %v", instructions)
	}
	if !containsFragment(instructions, "continue the work") {
		t.Fatalf("first resumed request lost the new instructions: %v", instructions)
	}
}

// TestCheckpointKeepsSteeringAcceptedBeforeAFailedStep proves an instruction
// Steer already accepted survives the failure of the step it was waiting for:
// the transcript of the last checkpoint carries it, so the retry continues in
// the direction the caller asked for instead of losing it with the queue.
func TestCheckpointKeepsSteeringAcceptedBeforeAFailedStep(t *testing.T) {
	t.Parallel()
	const instruction = "stop reading and report what you have"

	cases := []struct {
		name     string
		startErr error
		cancel   bool
		wantStop string
		wantErr  bool
	}{
		{
			name:     "the provider fails",
			startErr: errors.New("provider is unreachable"),
			wantStop: StopError,
			wantErr:  true,
		},
		{
			name:     "the caller cancels",
			startErr: context.Canceled,
			cancel:   true,
			wantStop: StopCanceled,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := newTestEnv(t)
			env.writeFile(t, "docs/plan.md", "plan content\n")
			base := newScriptedClient(
				scriptedTurn{
					calls:      []llm.ToolCall{toolCall(t, "c1", ToolRead, map[string]any{"path": "docs/plan.md"})},
					usage:      llm.Usage{InputTokens: 90, OutputTokens: 15},
					stopReason: llm.StopToolUse,
				},
				scriptedTurn{startErr: tc.startErr},
			)
			client := &steerInjectingClient{scriptedClient: base, steer: instruction, at: 2}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				client.cancel = cancel
			}

			recorder := &checkpointRecorder{}
			cfg := env.config(t, protocol.RoleWorker, client)
			cfg.OnCheckpoint = recorder.hook
			session := newSession(t, cfg)
			client.session = session

			outcome, err := session.Run(ctx)
			if err := client.err(); err != nil {
				t.Fatalf("Steer during the failing step: %v", err)
			}
			if tc.wantErr && err == nil {
				t.Fatal("Run error = nil, want the step failure")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Run: %v", err)
			}
			if outcome == nil || outcome.StopReason != tc.wantStop {
				t.Fatalf("Outcome = %+v, want stop reason %q", outcome, tc.wantStop)
			}

			last := recorder.last(t)
			if last.StopReason != tc.wantStop {
				t.Fatalf("last checkpoint StopReason = %q, want %q", last.StopReason, tc.wantStop)
			}
			if last.Steps != 1 {
				t.Fatalf("last checkpoint Steps = %d, want 1", last.Steps)
			}
			instructions := messageTexts(last.Messages, llm.RoleUser)
			if !containsFragment(instructions, instruction) {
				t.Fatalf("last checkpoint lost the steering instruction accepted before the failure: %v", instructions)
			}
			if tail := last.Messages[len(last.Messages)-1]; tail.Role != llm.RoleUser {
				t.Fatalf("last checkpoint message role = %q, want the steering instruction last", tail.Role)
			}
			if got := session.PendingSteer(); got != 0 {
				t.Fatalf("PendingSteer = %d after the run, want 0", got)
			}
		})
	}
}

// TestCheckpointFiresAfterGovernedPrune proves the checkpoint of a governed
// transcript reports what the prune left behind, not the pre-prune transcript.
func TestCheckpointFiresAfterGovernedPrune(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "big.txt", strings.Repeat("x", 2000))
	env.writeFile(t, "small.txt", "small file\n")
	client := newScriptedClient(
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "c1", ToolRead, map[string]any{"path": "big.txt"})},
			stopReason: llm.StopToolUse,
		},
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "c2", ToolRead, map[string]any{"path": "small.txt"})},
			stopReason: llm.StopToolUse,
		},
		scriptedTurn{text: "done", stopReason: llm.StopEndTurn},
	)
	events := &recordingEventSink{}
	recorder := &checkpointRecorder{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Events = events
	cfg.OnCheckpoint = recorder.hook
	// One token per byte keeps the usage of this small transcript predictable:
	// it stays inside the prune band and never reaches the compact threshold.
	cfg.Context = ContextConfig{
		MaxTailTokens:         1,
		MinPruneReclaimTokens: 1,
		Tokenizer:             func(text string) int64 { return int64(len(text)) },
	}
	cfg.Context.MaxTokens = windowFor(t, cfg, 2200, 70)
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	if got := events.Count(EventRunPruned); got != 1 {
		t.Fatalf("EventRunPruned events = %d, want 1 (got %v)", got, events.Kinds())
	}

	var pruned *TranscriptCheckpoint
	for _, checkpoint := range recorder.all() {
		if containsFragment(toolResultTexts(checkpoint.Messages), "tool output pruned") {
			found := checkpoint
			pruned = &found
			break
		}
	}
	if pruned == nil {
		t.Fatal("no checkpoint reported the pruned transcript")
	}
	if pruned.Steps != 2 {
		t.Fatalf("prune checkpoint Steps = %d, want 2", pruned.Steps)
	}
	if pruned.StopReason != "" {
		t.Fatalf("prune checkpoint StopReason = %q, want empty", pruned.StopReason)
	}
	if containsFragment(toolResultTexts(pruned.Messages), strings.Repeat("x", 2000)) {
		t.Fatal("the prune checkpoint still carries the pruned tool output")
	}
}

// TestCheckpointFiresOnCanceledRun proves a run that the caller stopped still
// reports a resumable transcript.
func TestCheckpointFiresOnCanceledRun(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "docs/plan.md", "plan content\n")
	client := newScriptedClient(
		scriptedTurn{
			calls:      []llm.ToolCall{toolCall(t, "c1", ToolRead, map[string]any{"path": "docs/plan.md"})},
			stopReason: llm.StopToolUse,
		},
		scriptedTurn{text: "never reached", stopReason: llm.StopEndTurn},
	)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	recorder := &checkpointRecorder{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.OnCheckpoint = recorder.hook
	cfg.OnStep = func(_ context.Context, step int64) error {
		if step == 2 {
			cancel()
		}
		return nil
	}
	session := newSession(t, cfg)

	outcome, err := session.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCanceled {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCanceled, outcome.StopDetail)
	}
	last := recorder.last(t)
	if last.StopReason != StopCanceled {
		t.Fatalf("last checkpoint StopReason = %q, want %q", last.StopReason, StopCanceled)
	}
	if last.Steps != 1 {
		t.Fatalf("last checkpoint Steps = %d, want 1", last.Steps)
	}
	if !containsFragment(toolResultTexts(last.Messages), "plan content") {
		t.Fatalf("last checkpoint lost the tool result of the finished step: %v", toolResultTexts(last.Messages))
	}
}
