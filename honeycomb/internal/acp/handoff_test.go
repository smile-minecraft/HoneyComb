package acp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fakeSessionHost records the resume calls a SessionHost receives.
type fakeSessionHost struct {
	caps        ProviderCapabilities
	loadResult  string
	newResult   string
	stopReason  string
	loadErr     error
	newErr      error
	promptErr   error
	loadCalls   []string
	newCalls    int
	promptCalls []fakePrompt
}

type fakePrompt struct {
	sessionID string
	text      string
}

func (h *fakeSessionHost) Capabilities() ProviderCapabilities { return h.caps }

func (h *fakeSessionHost) NewSession(_ context.Context) (string, error) {
	h.newCalls++
	if h.newErr != nil {
		return "", h.newErr
	}
	return h.newResult, nil
}

func (h *fakeSessionHost) LoadSession(_ context.Context, sessionID string) (string, error) {
	h.loadCalls = append(h.loadCalls, sessionID)
	if h.loadErr != nil {
		return "", h.loadErr
	}
	return h.loadResult, nil
}

func (h *fakeSessionHost) Prompt(_ context.Context, sessionID string, text string) (PromptResult, error) {
	h.promptCalls = append(h.promptCalls, fakePrompt{sessionID: sessionID, text: text})
	if h.promptErr != nil {
		return PromptResult{}, h.promptErr
	}
	return PromptResult{StopReason: h.stopReason}, nil
}

func fullSnapshot() SessionSnapshot {
	return SessionSnapshot{
		SessionID:      "session-previous",
		ProviderID:     "codex",
		Goal:           "Ship the ACP host client",
		ModifiedFiles:  []string{"honeycomb/internal/acp/client.go", "  "},
		KeyFindings:    []string{"session/load is unavailable on codex", "tests must stay under t.TempDir()"},
		RemainingSteps: []string{"wire the aggregator", "publish the PR"},
		LastMessages: []HandoffMessage{
			{Role: "user", Text: "finish the client"},
			{Role: "assistant", Text: "wrote the\nclient skeleton"},
			{Role: "system", Text: "   "},
		},
	}
}

func TestBuildHandoffPrompt(t *testing.T) {
	prompt := BuildHandoffPrompt(fullSnapshot())
	required := []string{
		"## Handoff Summary",
		"Previous provider: codex",
		"Previous session: session-previous",
		"### Goal",
		"Ship the ACP host client",
		"### Modified files",
		"- honeycomb/internal/acp/client.go",
		"### Key findings",
		"- session/load is unavailable on codex",
		"### Remaining steps",
		"1. wire the aggregator",
		"2. publish the PR",
		"### Recent messages",
		"- user: finish the client",
		"- assistant: wrote the client skeleton",
		"without repeating completed work",
	}
	for _, want := range required {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	if strings.Contains(prompt, "system:") {
		t.Error("prompt contains a blank message")
	}
	if strings.Contains(prompt, "\n- \n") {
		t.Error("prompt contains an empty bullet for a blank list entry")
	}
}

func TestBuildHandoffPromptDeterministic(t *testing.T) {
	first := BuildHandoffPrompt(fullSnapshot())
	second := BuildHandoffPrompt(fullSnapshot())
	if first != second {
		t.Fatal("BuildHandoffPrompt is not deterministic")
	}
}

func TestBuildHandoffPromptOmitsEmptySections(t *testing.T) {
	prompt := BuildHandoffPrompt(SessionSnapshot{Goal: "Only a goal"})
	if !strings.Contains(prompt, "### Goal") {
		t.Fatal("prompt is missing the goal section")
	}
	for _, unwanted := range []string{"### Modified files", "### Key findings", "### Remaining steps", "### Recent messages", "Previous provider", "Previous session"} {
		if strings.Contains(prompt, unwanted) {
			t.Errorf("prompt must omit %q when the snapshot has no data for it", unwanted)
		}
	}
}

func TestBuildHandoffPromptEmptySnapshot(t *testing.T) {
	prompt := BuildHandoffPrompt(SessionSnapshot{})
	if !strings.HasPrefix(prompt, "## Handoff Summary") {
		t.Fatalf("prompt = %q, want the handoff header first", prompt)
	}
	if !strings.Contains(prompt, "## Handoff Summary") {
		t.Fatal("empty snapshot must still render a header")
	}
}

func TestResumeSessionSessionLoadPath(t *testing.T) {
	host := &fakeSessionHost{
		caps:       ProviderCapabilities{ID: "claude", Command: "claude-code-acp", SupportsSessionLoad: true},
		loadResult: "session-previous",
	}
	resumed, err := ResumeSession(context.Background(), host, fullSnapshot())
	if err != nil {
		t.Fatalf("ResumeSession() error: %v", err)
	}
	if resumed.Mode != ResumeModeSessionLoad {
		t.Fatalf("Mode = %q, want %q", resumed.Mode, ResumeModeSessionLoad)
	}
	if resumed.SessionID != "session-previous" {
		t.Fatalf("SessionID = %q, want session-previous", resumed.SessionID)
	}
	if len(host.loadCalls) != 1 || host.loadCalls[0] != "session-previous" {
		t.Fatalf("LoadSession calls = %v, want [session-previous]", host.loadCalls)
	}
	if host.newCalls != 0 || len(host.promptCalls) != 0 {
		t.Fatalf("session/load path must not open a new session (new=%d prompts=%d)", host.newCalls, len(host.promptCalls))
	}
	if resumed.HandoffPrompt != "" {
		t.Fatal("session/load path must not build a handoff prompt")
	}
}

func TestResumeSessionHandoffPath(t *testing.T) {
	host := &fakeSessionHost{
		caps:       ProviderCapabilities{ID: "codex", Command: "codex-acp", SupportsSessionLoad: false},
		newResult:  "session-fresh",
		stopReason: "end_turn",
	}
	snapshot := fullSnapshot()
	resumed, err := ResumeSession(context.Background(), host, snapshot)
	if err != nil {
		t.Fatalf("ResumeSession() error: %v", err)
	}
	if resumed.Mode != ResumeModeHandoff {
		t.Fatalf("Mode = %q, want %q", resumed.Mode, ResumeModeHandoff)
	}
	if resumed.SessionID != "session-fresh" {
		t.Fatalf("SessionID = %q, want session-fresh", resumed.SessionID)
	}
	if resumed.StopReason != "end_turn" {
		t.Fatalf("StopReason = %q, want end_turn", resumed.StopReason)
	}
	if len(host.loadCalls) != 0 {
		t.Fatalf("handoff path must not call session/load, got %v", host.loadCalls)
	}
	if host.newCalls != 1 {
		t.Fatalf("NewSession calls = %d, want 1", host.newCalls)
	}
	wantPrompt := BuildHandoffPrompt(snapshot)
	if resumed.HandoffPrompt != wantPrompt {
		t.Fatal("resumed handoff prompt differs from BuildHandoffPrompt output")
	}
	if len(host.promptCalls) != 1 {
		t.Fatalf("Prompt calls = %d, want 1", len(host.promptCalls))
	}
	if host.promptCalls[0].sessionID != "session-fresh" {
		t.Fatalf("prompt session = %q, want session-fresh", host.promptCalls[0].sessionID)
	}
	if host.promptCalls[0].text != wantPrompt {
		t.Fatal("handoff prompt was not delivered as the seed prompt")
	}
}

func TestResumeSessionErrors(t *testing.T) {
	loadCaps := ProviderCapabilities{ID: "claude", Command: "claude-code-acp", SupportsSessionLoad: true}
	handoffCaps := ProviderCapabilities{ID: "codex", Command: "codex-acp"}

	cases := []struct {
		name     string
		host     SessionHost
		snapshot SessionSnapshot
	}{
		{
			name:     "nil host",
			host:     nil,
			snapshot: fullSnapshot(),
		},
		{
			name:     "session/load without session id",
			host:     &fakeSessionHost{caps: loadCaps},
			snapshot: SessionSnapshot{Goal: "no id"},
		},
		{
			name:     "session/load failure",
			host:     &fakeSessionHost{caps: loadCaps, loadErr: errors.New("boom")},
			snapshot: fullSnapshot(),
		},
		{
			name:     "session/new failure",
			host:     &fakeSessionHost{caps: handoffCaps, newErr: errors.New("boom")},
			snapshot: fullSnapshot(),
		},
		{
			name:     "seed prompt failure",
			host:     &fakeSessionHost{caps: handoffCaps, newResult: "s1", promptErr: errors.New("boom")},
			snapshot: fullSnapshot(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ResumeSession(context.Background(), tc.host, tc.snapshot)
			if !errors.Is(err, ErrSessionResume) {
				t.Fatalf("ResumeSession() error = %v, want ErrSessionResume", err)
			}
		})
	}
}

func TestResumeSessionThroughClientSessionLoad(t *testing.T) {
	caps := ProviderCapabilities{
		ID:                  "mock-load",
		DisplayName:         "Mock Load",
		Command:             "mock",
		SupportsSessionLoad: true,
		SupportsDynamicMCP:  true,
	}
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	events := make(chan protocol.AgentStreamEvent, 64)
	client, err := NewClient(startPipeAgent(t, mockConfig{LoadSession: true}), caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(func(ev protocol.AgentStreamEvent) { events <- ev }))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	resumed, err := ResumeSession(ctx, client, fullSnapshot())
	if err != nil {
		t.Fatalf("ResumeSession() error: %v", err)
	}
	if resumed.Mode != ResumeModeSessionLoad {
		t.Fatalf("Mode = %q, want %q", resumed.Mode, ResumeModeSessionLoad)
	}
	if resumed.SessionID != "session-previous" {
		t.Fatalf("SessionID = %q, want session-previous", resumed.SessionID)
	}
	status := waitForEvent(t, events, func(ev protocol.AgentStreamEvent) bool {
		return ev.Kind == protocol.StreamEventStatus && strings.Contains(ev.Text, "reloaded")
	})
	if !strings.Contains(status.Text, "cwd=") {
		t.Fatalf("status text %q is missing the cwd echo", status.Text)
	}
}

func TestResumeSessionThroughClientHandoff(t *testing.T) {
	caps := ProviderCapabilities{
		ID:                  "mock-handoff",
		DisplayName:         "Mock Handoff",
		Command:             "mock",
		SupportsSessionLoad: false,
		SupportsDynamicMCP:  true,
	}
	profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
	events := make(chan protocol.AgentStreamEvent, 64)
	client, err := NewClient(startPipeAgent(t, mockConfig{LoadSession: false}), caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(func(ev protocol.AgentStreamEvent) { events <- ev }))
	if err != nil {
		t.Fatalf("NewClient() error: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize() error: %v", err)
	}
	resumed, err := ResumeSession(ctx, client, fullSnapshot())
	if err != nil {
		t.Fatalf("ResumeSession() error: %v", err)
	}
	if resumed.Mode != ResumeModeHandoff {
		t.Fatalf("Mode = %q, want %q", resumed.Mode, ResumeModeHandoff)
	}
	if resumed.SessionID != "mock-session-1" {
		t.Fatalf("SessionID = %q, want mock-session-1", resumed.SessionID)
	}
	// The mock echoes the prompt text back in its final text event.
	text := waitForEvent(t, events, func(ev protocol.AgentStreamEvent) bool {
		return ev.Kind == protocol.StreamEventText && strings.Contains(ev.Text, "done:")
	})
	if !strings.Contains(text.Text, "## Handoff Summary") || !strings.Contains(text.Text, "wire the aggregator") {
		t.Fatalf("seed prompt text %q does not contain the handoff summary", text.Text)
	}
}
