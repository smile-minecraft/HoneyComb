package acp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// permissionParams builds a session/request_permission payload with the given
// choices.
func permissionParams(sessionID string, choices ...map[string]string) map[string]any {
	options := make([]map[string]string, 0, len(choices))
	for _, choice := range choices {
		options = append(options, choice)
	}
	return map[string]any{
		"sessionId": sessionID,
		"toolCall":  map[string]any{"toolCallId": "call_perm", "toolName": "bash", "title": "Run a command"},
		"options":   options,
	}
}

func TestSelectPermissionOption(t *testing.T) {
	choices := []PermissionChoice{
		{ID: "always", Name: "Always allow", Kind: PermissionKindAllowAlways},
		{ID: "allow", Name: "Allow", Kind: PermissionKindAllowOnce},
		{ID: "deny", Name: "Deny", Kind: PermissionKindRejectOnce},
	}
	cases := []struct {
		name     string
		choices  []PermissionChoice
		decision PermissionDecision
		wantID   string
		wantOK   bool
	}{
		{
			name:     "approval without an option never picks allow_always",
			choices:  choices,
			decision: PermissionDecision{Approve: true},
			wantID:   "allow",
			wantOK:   true,
		},
		{
			name:     "rejection without an option is cancelled",
			choices:  choices,
			decision: PermissionDecision{},
			wantOK:   false,
		},
		{
			name:     "named reject option is still selected",
			choices:  choices,
			decision: PermissionDecision{OptionID: "deny"},
			wantID:   "deny",
			wantOK:   true,
		},
		{
			name:     "unknown option is cancelled",
			choices:  choices,
			decision: PermissionDecision{Approve: true, OptionID: "nope"},
			wantOK:   false,
		},
		{
			name:     "approval without kind information falls back to the first choice",
			choices:  []PermissionChoice{{ID: "only"}, {ID: "second"}},
			decision: PermissionDecision{Approve: true},
			wantID:   "only",
			wantOK:   true,
		},
		{
			name:     "approval with kinds but no allow_once is cancelled",
			choices:  []PermissionChoice{{ID: "always", Kind: PermissionKindAllowAlways}},
			decision: PermissionDecision{Approve: true},
			wantOK:   false,
		},
		{
			name:     "no choices at all is cancelled",
			decision: PermissionDecision{Approve: true},
			wantOK:   false,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			id, ok := selectPermissionOption(testCase.choices, testCase.decision)
			if ok != testCase.wantOK || id != testCase.wantID {
				t.Fatalf("selectPermissionOption() = (%q, %v), want (%q, %v)", id, ok, testCase.wantID, testCase.wantOK)
			}
		})
	}
}

func TestClientPermissionHandlerDoesNotBlockReadLoop(t *testing.T) {
	release := make(chan struct{})
	var handlerOnce sync.Once
	agent := newScriptedAgent(func(a *scriptedAgent, sessionID string, _ int) (promptOutcome, error) {
		if err := a.request("perm-1", "session/request_permission", permissionParams(sessionID,
			map[string]string{"optionId": "always", "name": "Always allow", "kind": PermissionKindAllowAlways},
			map[string]string{"optionId": "allow", "name": "Allow", "kind": PermissionKindAllowOnce},
			map[string]string{"optionId": "deny", "name": "Deny", "kind": PermissionKindRejectOnce},
		)); err != nil {
			return promptOutcome{}, err
		}
		for i := 0; i < 3; i++ {
			if err := a.notify(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"messageId":     "m1",
				"content":       map[string]any{"type": "text", "text": "chunk"},
			}); err != nil {
				return promptOutcome{}, err
			}
		}
		return promptOutcome{stopReason: "end_turn", waitFor: "perm-1"}, nil
	})
	collector := newEventCollector()
	client := newClientWithAgent(t, mockCapabilities("perm-blocking", true, false), agent.serve,
		WithEventHandler(collector.handle),
		WithPermissionHandler(func(ctx context.Context, request PermissionRequest) PermissionDecision {
			handlerOnce.Do(func() {})
			select {
			case <-release:
				return PermissionDecision{Approve: true}
			case <-ctx.Done():
				return PermissionDecision{}
			}
		}))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}

	type outcome struct {
		result PromptResult
		err    error
	}
	prompts := make(chan outcome, 1)
	go func() {
		result, err := client.Prompt(ctx, sessionID, "do something risky")
		prompts <- outcome{result: result, err: err}
	}()

	permission := waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventPermissionRequest
	})
	if permission.ToolName != "bash" || permission.ToolCallID != "call_perm" {
		t.Fatalf("permission event = %+v, want the bash tool call", permission)
	}
	// The updates OpenCode sends after the permission request must arrive even
	// though the handler has not decided yet.
	for i := 0; i < 3; i++ {
		waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
			return event.Kind == protocol.StreamEventText && event.Text == "chunk"
		})
	}
	// Other requests must still be answered while the decision is pending.
	if _, err := client.NewSession(ctx); err != nil {
		t.Fatalf("NewSession() during a pending permission request error: %v", err)
	}
	if turnID := client.CurrentTurnID(sessionID); turnID == "" {
		t.Fatal("CurrentTurnID() is empty while the prompt turn is running")
	}

	close(release)

	select {
	case obtained := <-prompts:
		if obtained.err != nil {
			t.Fatalf("Prompt() error: %v", obtained.err)
		}
		if obtained.result.StopReason != "end_turn" {
			t.Fatalf("StopReason = %q, want end_turn", obtained.result.StopReason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the approved prompt")
	}

	answers := agent.answersFor("perm-1")
	if len(answers) != 1 {
		t.Fatalf("permission answers = %d, want exactly 1: %+v", len(answers), answers)
	}
	answer := string(answers[0].Result)
	if !strings.Contains(answer, `"outcome":"selected"`) || !strings.Contains(answer, `"optionId":"allow"`) {
		t.Fatalf("permission answer = %s, want the allow_once choice", answer)
	}
}

func TestClientCancelAnswersPendingPermissionOnce(t *testing.T) {
	agent := newScriptedAgent(func(a *scriptedAgent, sessionID string, _ int) (promptOutcome, error) {
		if err := a.request("perm-1", "session/request_permission", permissionParams(sessionID,
			map[string]string{"optionId": "allow", "name": "Allow", "kind": PermissionKindAllowOnce},
			map[string]string{"optionId": "deny", "name": "Deny", "kind": PermissionKindRejectOnce},
		)); err != nil {
			return promptOutcome{}, err
		}
		return promptOutcome{stopReason: "cancelled", waitFor: "perm-1"}, nil
	})
	collector := newEventCollector()
	client := newClientWithAgent(t, mockCapabilities("perm-cancel", true, false), agent.serve,
		WithEventHandler(collector.handle),
		WithPermissionHandler(func(ctx context.Context, _ PermissionRequest) PermissionDecision {
			<-ctx.Done()
			// A decision that arrives after the cancellation must be dropped.
			return PermissionDecision{Approve: true, OptionID: "allow"}
		}))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}

	type outcome struct {
		result PromptResult
		err    error
	}
	prompts := make(chan outcome, 1)
	go func() {
		result, err := client.Prompt(ctx, sessionID, "risky")
		prompts <- outcome{result: result, err: err}
	}()

	waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventPermissionRequest
	})
	if err := client.Cancel(ctx, sessionID); err != nil {
		t.Fatalf("Cancel() error: %v", err)
	}
	select {
	case <-agent.answers:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the cancelled permission answer")
	}

	select {
	case obtained := <-prompts:
		if obtained.err != nil {
			t.Fatalf("Prompt() error: %v", obtained.err)
		}
		if obtained.result.StopReason != "cancelled" {
			t.Fatalf("StopReason = %q, want cancelled", obtained.result.StopReason)
		}
		group, ok := client.Aggregator().Snapshot(sessionID, obtained.result.TurnID)
		if !ok {
			t.Fatalf("no group for turn %q", obtained.result.TurnID)
		}
		if group.Status != protocol.TurnStatusCancelled {
			t.Fatalf("group status = %q, want cancelled", group.Status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the cancelled prompt")
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	answers := agent.answersFor("perm-1")
	if len(answers) != 1 {
		t.Fatalf("permission answers = %d, want exactly 1: %+v", len(answers), answers)
	}
	if answer := string(answers[0].Result); !strings.Contains(answer, `"outcome":"cancelled"`) {
		t.Fatalf("permission answer = %s, want a cancelled outcome", answer)
	}
	if got := agent.cancelsFor(sessionID); got != 1 {
		t.Fatalf("session/cancel notifications = %d, want 1", got)
	}
}

func TestClientCloseAnswersPendingPermissionOnce(t *testing.T) {
	agent := newScriptedAgent(func(a *scriptedAgent, sessionID string, _ int) (promptOutcome, error) {
		if err := a.request("perm-1", "session/request_permission", permissionParams(sessionID,
			map[string]string{"optionId": "allow", "name": "Allow", "kind": PermissionKindAllowOnce},
		)); err != nil {
			return promptOutcome{}, err
		}
		return promptOutcome{stopReason: "end_turn", waitFor: "perm-1"}, nil
	})
	collector := newEventCollector()
	client := newClientWithAgent(t, mockCapabilities("perm-close", true, false), agent.serve,
		WithEventHandler(collector.handle),
		WithPermissionHandler(func(ctx context.Context, _ PermissionRequest) PermissionDecision {
			<-ctx.Done()
			return PermissionDecision{Approve: true, OptionID: "allow"}
		}))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	go func() {
		_, _ = client.Prompt(ctx, sessionID, "risky")
	}()

	waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventPermissionRequest
	})
	if err := client.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	select {
	case <-agent.answers:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the cancelled permission answer")
	}

	answers := agent.answersFor("perm-1")
	if len(answers) != 1 {
		t.Fatalf("permission answers = %d, want exactly 1: %+v", len(answers), answers)
	}
	if answer := string(answers[0].Result); !strings.Contains(answer, `"outcome":"cancelled"`) {
		t.Fatalf("permission answer = %s, want a cancelled outcome", answer)
	}
}

func TestClientPermissionHandlerPanicDenies(t *testing.T) {
	agent := newScriptedAgent(func(a *scriptedAgent, sessionID string, _ int) (promptOutcome, error) {
		if err := a.request("perm-1", "session/request_permission", permissionParams(sessionID,
			map[string]string{"optionId": "allow", "name": "Allow", "kind": PermissionKindAllowOnce},
		)); err != nil {
			return promptOutcome{}, err
		}
		return promptOutcome{stopReason: "end_turn", waitFor: "perm-1"}, nil
	})
	client := newClientWithAgent(t, mockCapabilities("perm-panic", true, false), agent.serve,
		WithPermissionHandler(func(context.Context, PermissionRequest) PermissionDecision {
			panic("handler exploded")
		}))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	if _, err := client.Prompt(ctx, sessionID, "risky"); err != nil {
		t.Fatalf("Prompt() error: %v", err)
	}
	answers := agent.answersFor("perm-1")
	if len(answers) != 1 {
		t.Fatalf("permission answers = %d, want exactly 1: %+v", len(answers), answers)
	}
	if answer := string(answers[0].Result); !strings.Contains(answer, `"outcome":"cancelled"`) {
		t.Fatalf("permission answer = %s, want a denial", answer)
	}
}

func TestClientTurnIDsPerPrompt(t *testing.T) {
	agent := newScriptedAgent(func(a *scriptedAgent, sessionID string, turn int) (promptOutcome, error) {
		update := map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"messageId":     "m",
			"content":       map[string]any{"type": "text", "text": "reply"},
		}
		if err := a.notify(sessionID, update); err != nil {
			return promptOutcome{}, err
		}
		return promptOutcome{stopReason: "end_turn"}, nil
	})
	client := newClientWithAgent(t, mockCapabilities("turn-ids", true, false), agent.serve)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}

	first, err := client.Prompt(ctx, sessionID, "first")
	if err != nil {
		t.Fatalf("first Prompt() error: %v", err)
	}
	if turnID := client.CurrentTurnID(sessionID); turnID != "" {
		t.Fatalf("CurrentTurnID() = %q after the turn ended, want empty", turnID)
	}
	second, err := client.Prompt(ctx, sessionID, "second")
	if err != nil {
		t.Fatalf("second Prompt() error: %v", err)
	}
	if first.TurnID == "" || second.TurnID == "" {
		t.Fatalf("turn ids = (%q, %q), want both set", first.TurnID, second.TurnID)
	}
	if first.TurnID == second.TurnID {
		t.Fatalf("turn ids = (%q, %q), want two different turns", first.TurnID, second.TurnID)
	}
	for _, turnID := range []string{first.TurnID, second.TurnID} {
		group, ok := client.Aggregator().Snapshot(sessionID, turnID)
		if !ok {
			t.Fatalf("no group for turn %q", turnID)
		}
		if group.Status != protocol.TurnStatusCompleted {
			t.Fatalf("group %q status = %q, want completed", turnID, group.Status)
		}
		if group.EndedAt == nil {
			t.Fatalf("group %q has no end time", turnID)
		}
	}
}

func TestClientRejectsSecondPromptForBusySession(t *testing.T) {
	agent := newScriptedAgent(func(a *scriptedAgent, sessionID string, _ int) (promptOutcome, error) {
		if err := a.notify(sessionID, map[string]any{"sessionUpdate": "status", "text": "working"}); err != nil {
			return promptOutcome{}, err
		}
		return promptOutcome{stopReason: "cancelled", waitFor: "never-answered"}, nil
	})
	collector := newEventCollector()
	client := newClientWithAgent(t, mockCapabilities("turn-busy", true, false), agent.serve, WithEventHandler(collector.handle))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}

	type outcome struct {
		result PromptResult
		err    error
	}
	prompts := make(chan outcome, 1)
	go func() {
		result, err := client.Prompt(ctx, sessionID, "first")
		prompts <- outcome{result: result, err: err}
	}()
	waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventStatus && event.Text == "working"
	})
	inFlight := client.CurrentTurnID(sessionID)
	if inFlight == "" {
		t.Fatal("CurrentTurnID() is empty for the running turn")
	}
	if _, err := client.Prompt(ctx, sessionID, "second"); !errors.Is(err, ErrPromptInFlight) {
		t.Fatalf("second Prompt() error = %v, want ErrPromptInFlight", err)
	}
	if err := client.Cancel(ctx, sessionID); err != nil {
		t.Fatalf("Cancel() error: %v", err)
	}
	select {
	case obtained := <-prompts:
		if obtained.err != nil {
			t.Fatalf("first Prompt() error: %v", obtained.err)
		}
		if obtained.result.TurnID != inFlight {
			t.Fatalf("prompt turn id = %q, want %q", obtained.result.TurnID, inFlight)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the cancelled prompt")
	}
}

func TestClientPromptContextCancelNotifiesAgentOnce(t *testing.T) {
	agent := newScriptedAgent(func(a *scriptedAgent, sessionID string, _ int) (promptOutcome, error) {
		if err := a.notify(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"messageId":     "m1",
			"content":       map[string]any{"type": "text", "text": "thinking"},
		}); err != nil {
			return promptOutcome{}, err
		}
		return promptOutcome{stopReason: "cancelled", waitFor: "never-answered"}, nil
	})
	collector := newEventCollector()
	client := newClientWithAgent(t, mockCapabilities("turn-ctx", true, false), agent.serve, WithEventHandler(collector.handle))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}

	promptCtx, cancelPrompt := context.WithCancel(ctx)
	type outcome struct {
		result PromptResult
		err    error
	}
	prompts := make(chan outcome, 1)
	go func() {
		result, err := client.Prompt(promptCtx, sessionID, "long task")
		prompts <- outcome{result: result, err: err}
	}()
	waitForEvent(t, collector.ch, func(event protocol.AgentStreamEvent) bool {
		return event.Kind == protocol.StreamEventThinking
	})
	cancelPrompt()

	select {
	case <-agent.cancelCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the session/cancel notification")
	}

	select {
	case obtained := <-prompts:
		if !errors.Is(obtained.err, context.Canceled) {
			t.Fatalf("Prompt() error = %v, want context.Canceled", obtained.err)
		}
		group, ok := client.Aggregator().Snapshot(sessionID, obtained.result.TurnID)
		if !ok {
			t.Fatalf("no group for turn %q", obtained.result.TurnID)
		}
		if group.Status != protocol.TurnStatusCancelled {
			t.Fatalf("group status = %q, want cancelled", group.Status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the cancelled prompt")
	}
	if got := agent.cancelsFor(sessionID); got != 1 {
		t.Fatalf("session/cancel notifications = %d, want exactly 1", got)
	}
}

func TestClientEventHandlerReceivesEveryChunkInOrder(t *testing.T) {
	const total = 500
	agent := newScriptedAgent(func(a *scriptedAgent, sessionID string, _ int) (promptOutcome, error) {
		for i := 0; i < total; i++ {
			if err := a.notify(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"messageId":     "m1",
				"content":       map[string]any{"type": "text", "text": fmt.Sprintf("chunk-%03d", i)},
			}); err != nil {
				return promptOutcome{}, err
			}
		}
		return promptOutcome{stopReason: "end_turn"}, nil
	})
	var mu sync.Mutex
	var texts []string
	client := newClientWithAgent(t, mockCapabilities("backpressure", true, false), agent.serve,
		WithEventBuffer(1),
		WithEventHandler(func(event protocol.AgentStreamEvent) {
			time.Sleep(200 * time.Microsecond)
			mu.Lock()
			texts = append(texts, event.Text)
			mu.Unlock()
		}))

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	sessionID, err := client.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession() error: %v", err)
	}
	if _, err := client.Prompt(ctx, sessionID, "stream a lot"); err != nil {
		t.Fatalf("Prompt() error: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(texts) != total {
		t.Fatalf("handled chunks = %d, want %d", len(texts), total)
	}
	for i, text := range texts {
		if want := fmt.Sprintf("chunk-%03d", i); text != want {
			t.Fatalf("chunk %d = %q, want %q", i, text, want)
		}
	}
}
