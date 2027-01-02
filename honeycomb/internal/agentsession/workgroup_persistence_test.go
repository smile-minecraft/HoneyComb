package agentsession

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// workGroupMemoryStore wraps memoryStore with WorkGroupStore persistence for
// restart round-trip tests.
type workGroupMemoryStore struct {
	*memoryStore
	wgMu   sync.Mutex
	groups map[string][]protocol.TurnWorkGroup
}

func newWorkGroupMemoryStore(root string) *workGroupMemoryStore {
	return &workGroupMemoryStore{
		memoryStore: &memoryStore{
			sessions: map[string]Session{
				"s1": {ID: "s1", Title: "Restart test", ProjectRoot: root},
			},
			messages: map[string][]Message{},
			running:  map[string]bool{},
		},
		groups: map[string][]protocol.TurnWorkGroup{},
	}
}

func (s *workGroupMemoryStore) RecordWorkGroup(sessionID string, group protocol.TurnWorkGroup) error {
	s.wgMu.Lock()
	defer s.wgMu.Unlock()
	s.groups[sessionID] = append(s.groups[sessionID], group)
	return nil
}

func (s *workGroupMemoryStore) WorkGroups(sessionID string, limit int) []protocol.TurnWorkGroup {
	s.wgMu.Lock()
	defer s.wgMu.Unlock()
	groups := s.groups[sessionID]
	if limit > 0 && len(groups) > limit {
		groups = groups[len(groups)-limit:]
	}
	out := make([]protocol.TurnWorkGroup, len(groups))
	copy(out, groups)
	return out
}

func TestWorkGroupPersistedOnFinishAndRestoredOnRestart(t *testing.T) {
	data := t.TempDir()
	for name, value := range agenttest.Env(filepath.Join(data, "prompts.log")) {
		t.Setenv(name, value)
	}
	store := newWorkGroupMemoryStore(t.TempDir())
	caps, err := agenttest.Capabilities("tester")
	if err != nil {
		t.Fatalf("Capabilities() error = %v", err)
	}
	agentFor := func(string) (acp.ProviderCapabilities, error) { return caps, nil }

	m1, err := New(Config{
		Store:         store,
		AgentFor:      agentFor,
		ClientOptions: []acp.Option{acp.WithTempRoot(data)},
	})
	if err != nil {
		t.Fatalf("New(m1) error = %v", err)
	}

	promptID := store.add("s1", "user", "write roses.txt white")
	delivery, err := m1.Deliver(WithPromptID(context.Background(), promptID), orchestrator.SessionMessage{
		SessionID: "s1",
		Text:      "write roses.txt white",
	})
	if err != nil || delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("Deliver() = (%+v, %v), want queued", delivery, err)
	}
	deadline := time.Now().Add(testTimeout)
	for {
		st, err := m1.State("s1")
		if err != nil {
			t.Fatalf("m1.State() error = %v", err)
		}
		if !st.Status.Busy() {
			if st.Error != "" {
				t.Fatalf("turn failed: %+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for turn to finish: %+v", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := m1.Close(context.Background()); err != nil {
		t.Fatalf("m1.Close() error = %v", err)
	}

	persisted := store.WorkGroups("s1", 0)
	if len(persisted) != 1 {
		t.Fatalf("persisted WorkGroups len = %d, want 1", len(persisted))
	}
	if persisted[0].Status != protocol.TurnStatusCompleted {
		t.Fatalf("persisted status = %q, want completed", persisted[0].Status)
	}
	if len(persisted[0].Steps) == 0 {
		t.Fatalf("expected persisted steps, got %+v", persisted[0])
	}

	// Simulate daemon restart: a fresh Manager backed by the same store has no
	// live turn in memory yet, and must restore State.Turn from WorkGroupStore.
	m2, err := New(Config{
		Store:    store,
		AgentFor: agentFor,
	})
	if err != nil {
		t.Fatalf("New(m2) error = %v", err)
	}
	defer func() { _ = m2.Close(context.Background()) }()

	state, err := m2.State("s1")
	if err != nil {
		t.Fatalf("m2.State() error = %v", err)
	}
	if state.Turn == nil {
		t.Fatal("m2.State().Turn = nil after restart, want persisted TurnWorkGroup")
	}
	if state.Turn.ID != persisted[0].ID || state.Turn.Status != protocol.TurnStatusCompleted {
		t.Fatalf("restored Turn = %+v, want %+v", state.Turn, persisted[0])
	}
	if len(state.Turn.Steps) != len(persisted[0].Steps) {
		t.Fatalf("restored steps = %d, want %d", len(state.Turn.Steps), len(persisted[0].Steps))
	}
}

func TestWorkGroupFinalizedAndPersistedOnFailedAndStoppedTurns(t *testing.T) {
	store := newWorkGroupMemoryStore(t.TempDir())
	caps, err := agenttest.Capabilities("tester")
	if err != nil {
		t.Fatalf("Capabilities() error = %v", err)
	}
	agentFor := func(string) (acp.ProviderCapabilities, error) { return caps, nil }

	m, err := New(Config{
		Store:    store,
		AgentFor: agentFor,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer func() { _ = m.Close(context.Background()) }()

	live, err := m.session("s1", false)
	if err != nil {
		t.Fatalf("session() error = %v", err)
	}

	started := time.Now().UTC().Add(-2 * time.Second)
	for _, tc := range []struct {
		name       string
		turnID     string
		err        error
		stopped    bool
		wantStatus protocol.TurnWorkGroupStatus
	}{
		{
			name:       "failed turn",
			turnID:     "s1:fail",
			err:        context.DeadlineExceeded,
			wantStatus: protocol.TurnStatusFailed,
		},
		{
			name:       "stopped turn",
			turnID:     "s1:stop",
			err:        ErrStopped,
			stopped:    true,
			wantStatus: protocol.TurnStatusCancelled,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := &turn{
				id:      tc.turnID,
				stopped: tc.stopped,
				group: &protocol.TurnWorkGroup{
					ID:        "acp-" + tc.turnID,
					SessionID: "acp-s1",
					TurnID:    tc.turnID,
					Title:     "Agent turn",
					Status:    protocol.TurnStatusRunning,
					StartedAt: started,
					Steps: []protocol.TurnWorkStep{
						{
							ID:       "step-1",
							Kind:     "tool_call",
							Label:    "Run command",
							ToolName: "bash",
							Input:    `{"command":"sleep 10"}`,
							Status:   protocol.TurnStatusRunning,
						},
					},
				},
			}
			live.finish(current, orchestrator.SessionMessage{SessionID: "s1"}, tc.err)
		})
	}

	persisted := store.WorkGroups("s1", 0)
	if len(persisted) != 2 {
		t.Fatalf("persisted WorkGroups = %d, want 2", len(persisted))
	}
	if persisted[0].Status != protocol.TurnStatusFailed || persisted[0].Collapsed {
		t.Fatalf("failed group = %+v, want failed and uncollapsed", persisted[0])
	}
	if persisted[0].Steps[0].Status != protocol.TurnStatusFailed || persisted[0].Steps[0].Input == "" {
		t.Fatalf("failed step = %+v", persisted[0].Steps[0])
	}
	if persisted[1].Status != protocol.TurnStatusCancelled || !persisted[1].Collapsed {
		t.Fatalf("stopped group = %+v, want cancelled and collapsed", persisted[1])
	}
	if persisted[1].Steps[0].Status != protocol.TurnStatusCancelled {
		t.Fatalf("stopped step = %+v", persisted[1].Steps[0])
	}
}
