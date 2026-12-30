package agentsession

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
)

// locked is a launch whose conversation may not change anything.
func locked(readOnly *bool, mu *sync.Mutex) func(*Config) {
	return func(cfg *Config) {
		cfg.LaunchFor = func(_ context.Context, stored Session) (Launch, error) {
			mu.Lock()
			defer mu.Unlock()
			return Launch{WorkingDir: stored.ProjectRoot, ReadOnly: *readOnly}, nil
		}
	}
}

// TestAReadOnlyLaunchTurnsItsAgentDown pins what read-only means for a bot: the
// agent reads and answers, and every permission it asks for is turned down
// without troubling the user.
func TestAReadOnlyLaunchTurnsItsAgentDown(t *testing.T) {
	var mu sync.Mutex
	readOnly := true
	b := newBench(t, locked(&readOnly, &mu))
	state := b.ask("s1", "ask")
	if state.Status != StatusIdle || state.Error != "" || len(state.Permissions) != 0 {
		t.Fatalf("state = %+v, want the turn to end on its own", state)
	}
	if got := b.store.replies("s1"); len(got) != 1 || got[0] != "answer: never" {
		t.Errorf("transcript = %q, want the agent to have been turned down", got)
	}
	b.mu.Lock()
	moments := append([]string(nil), b.moments...)
	b.mu.Unlock()
	for _, moment := range moments {
		if strings.HasSuffix(moment, string(MomentWaiting)) {
			t.Errorf("the user was asked a question in a read-only conversation: %q", moments)
		}
	}
}

// TestAConversationThatStartsOverIsAskedAgainWhenItMayChange covers a bot that
// is no longer read-only: the conversation it starts over with asks the user
// again, so what the old launch said does not outlive it.
func TestAConversationThatStartsOverIsAskedAgainWhenItMayChange(t *testing.T) {
	var mu sync.Mutex
	readOnly := true
	b := newBench(t, locked(&readOnly, &mu))
	b.ask("s1", "ask")
	if got := b.lastReply("s1"); got != "answer: never" {
		t.Fatalf("a read-only conversation answered %q", got)
	}

	mu.Lock()
	readOnly = false
	mu.Unlock()
	if err := b.m.Reset(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	b.send("s1", "ask")
	state := b.wait("s1", "the question", func(s State) bool { return len(s.Permissions) == 1 })
	if err := b.m.Respond("s1", state.Permissions[0].ID, "once"); err != nil {
		t.Fatal(err)
	}
	b.rest("s1")
	if got := b.lastReply("s1"); got != "answer: once" {
		t.Errorf("the agent heard %q, want the user to have answered", got)
	}
}

// TestAReadOnlyRefusalNamesTheChoiceThatTurnsTheAgentDown pins the answer a
// read-only conversation gives, and that a request without such a choice is
// still refused.
func TestAReadOnlyRefusalNamesTheChoiceThatTurnsTheAgentDown(t *testing.T) {
	choices := []acp.PermissionChoice{
		{ID: "once", Name: "Allow once", Kind: acp.PermissionKindAllowOnce},
		{ID: "never", Name: "Reject", Kind: acp.PermissionKindRejectOnce},
	}
	if got := refuseReadOnly(choices); got.Approve || got.OptionID != "never" {
		t.Errorf("decision = %+v, want the reject choice the agent offered", got)
	}
	offered := []acp.PermissionChoice{{ID: "once", Kind: acp.PermissionKindAllowOnce}}
	if got := refuseReadOnly(offered); got.Approve || got.OptionID != "" {
		t.Errorf("decision = %+v, want a refusal without a word", got)
	}
	if got := refuseReadOnly(nil); got.Approve || got.OptionID != "" {
		t.Errorf("decision = %+v, want a refusal", got)
	}
}
