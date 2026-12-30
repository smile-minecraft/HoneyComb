package agentsession

import (
	"context"
	"strings"
	"testing"
	"time"
)

// heard is one prompt an agent process got: the process that got it and the
// conversation it belongs to.
type heard struct {
	process      string
	conversation string
}

// promptsOf lists what the test agent was told, in order, with the process that
// was told it.
func promptsOf(t *testing.T, b *bench) []heard {
	t.Helper()
	out := make([]heard, 0, 4)
	for _, line := range b.prompts() {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		out = append(out, heard{process: fields[0], conversation: fields[1]})
	}
	return out
}

// awaitProcesses waits until the manager holds the wanted number of agent
// processes.
func (b *bench) awaitProcesses(what string, want int) {
	b.t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		got := b.m.LiveProcessCount()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			b.t.Fatalf("timed out waiting until %s: live processes = %d, want %d", what, got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestALaunchAsksForItsOwnIdleTimeout pins the tiered timeout: the launch of a
// conversation that is used once asks for seconds and lets its process go at
// once, while the one of a conversation that is worked in often asks for
// minutes and keeps it.
func TestALaunchAsksForItsOwnIdleTimeout(t *testing.T) {
	b := newBench(t, func(cfg *Config) {
		cfg.IdleTimeout = 10 * time.Minute
		cfg.LaunchFor = func(_ context.Context, stored Session) (Launch, error) {
			launch := Launch{WorkingDir: stored.ProjectRoot}
			if stored.ID == "s2" {
				// A one-shot conversation lets go of its process as soon as it rests.
				launch.IdleTimeout = 200 * time.Millisecond
			}
			return launch, nil
		}
	})
	b.ask("s1", "say one")
	b.ask("s2", "say two")
	if got := b.m.LiveProcessCount(); got != 2 {
		t.Fatalf("live processes = %d, want both conversations to hold one", got)
	}
	b.awaitProcesses("the one-shot conversation to let its process go", 1)
	b.ask("s2", "say three")
	b.ask("s1", "say four")
	prompts := promptsOf(t, b)
	if len(prompts) != 4 {
		t.Fatalf("prompts = %q, want four", b.prompts())
	}
	if prompts[2].process == prompts[1].process {
		t.Error("the process of the one-shot conversation is still running")
	}
	if prompts[2].conversation != prompts[1].conversation {
		t.Errorf("the conversation changed from %s to %s", prompts[1].conversation, prompts[2].conversation)
	}
	if prompts[3].process != prompts[0].process {
		t.Error("the process of the conversation that asked for minutes was closed")
	}
	if prompts[3].conversation != prompts[0].conversation {
		t.Errorf("the conversation of the agent that rests changed from %s to %s",
			prompts[0].conversation, prompts[3].conversation)
	}
}

// TestALaunchWithoutAnIdleTimeoutRestsAsLongAsTheManager pins the other side of
// the tiering: a launch that asks for nothing rests as long as the manager is
// set to.
func TestALaunchWithoutAnIdleTimeoutRestsAsLongAsTheManager(t *testing.T) {
	b := newBench(t, func(cfg *Config) {
		cfg.IdleTimeout = 200 * time.Millisecond
		cfg.LaunchFor = func(_ context.Context, stored Session) (Launch, error) {
			launch := Launch{WorkingDir: stored.ProjectRoot, IdleTimeout: -time.Second}
			if stored.ID == "s2" {
				launch.IdleTimeout = 10 * time.Minute
			}
			return launch, nil
		}
	})
	b.ask("s1", "say one")
	b.ask("s2", "say two")
	b.awaitProcesses("the conversation without a timeout of its own to let its process go", 1)
	b.ask("s2", "say three")
	b.ask("s1", "say four")
	prompts := promptsOf(t, b)
	if len(prompts) != 4 {
		t.Fatalf("prompts = %q, want four", b.prompts())
	}
	if prompts[2].process != prompts[1].process {
		t.Error("the process of the conversation that asked for minutes was closed")
	}
	if prompts[3].process == prompts[0].process {
		t.Error("the process of the conversation that rests for the manager was kept")
	}
	if prompts[3].conversation != prompts[0].conversation {
		t.Errorf("the conversation changed from %s to %s", prompts[0].conversation, prompts[3].conversation)
	}
}

// TestTheProcessOfTheQuietestSessionGoesFirst pins the order of an eviction:
// the session that has been quiet longest loses its process, the other keeps
// its own, and the conversation that lost one answers in the same conversation
// with the next message.
func TestTheProcessOfTheQuietestSessionGoesFirst(t *testing.T) {
	b := newBench(t, nil)
	b.ask("s1", "say one")
	time.Sleep(50 * time.Millisecond)
	b.ask("s2", "say two")
	if got := b.m.LiveProcessCount(); got != 2 {
		t.Fatalf("live processes = %d, want both conversations to hold one", got)
	}
	if evicted := b.m.EvictIdleLRU(1); evicted != 1 {
		t.Fatalf("EvictIdleLRU(1) = %d, want the quietest session evicted", evicted)
	}
	if got := b.m.LiveProcessCount(); got != 1 {
		t.Fatalf("live processes after the eviction = %d, want one", got)
	}
	b.ask("s1", "say three")
	b.ask("s2", "say four")
	prompts := promptsOf(t, b)
	if len(prompts) != 4 {
		t.Fatalf("prompts = %q, want four", b.prompts())
	}
	if prompts[2].process == prompts[0].process {
		t.Error("the process of the quietest session is still running")
	}
	if prompts[2].conversation != prompts[0].conversation {
		t.Errorf("the conversation changed from %s to %s", prompts[0].conversation, prompts[2].conversation)
	}
	if prompts[3].process != prompts[1].process {
		t.Error("the process of the busier session was taken away")
	}
	if prompts[3].conversation != prompts[1].conversation {
		t.Errorf("the conversation of the busier session changed from %s to %s",
			prompts[1].conversation, prompts[3].conversation)
	}
}

// TestASessionWithWorkKeepsItsProcess pins what an eviction leaves alone: a
// turn that runs and a question the agent waits to be answered keep the process
// they need, and the same session lets it go once its turn is over.
func TestASessionWithWorkKeepsItsProcess(t *testing.T) {
	b := newBench(t, nil)
	b.send("s1", "ask")
	asking := b.wait("s1", "the agent to wait for an answer", func(s State) bool {
		return len(s.Permissions) == 1
	})
	b.send("s2", "still")
	b.wait("s2", "the agent to be inside its turn", func(s State) bool { return s.Status == StatusRunning })
	if evicted := b.m.EvictIdleLRU(4); evicted != 0 {
		t.Fatalf("EvictIdleLRU(4) = %d, want nothing evicted while the sessions have work", evicted)
	}
	if got := b.m.LiveProcessCount(); got != 2 {
		t.Fatalf("live processes = %d, want the work in both sessions to keep its process", got)
	}
	if err := b.m.Respond("s1", asking.Permissions[0].ID, "once"); err != nil {
		t.Fatal(err)
	}
	b.rest("s1")
	if got := b.lastReply("s1"); got != "answer: once" {
		t.Fatalf("the agent heard %q, want the user to have answered", got)
	}
	if evicted := b.m.EvictIdleLRU(4); evicted != 1 {
		t.Fatalf("EvictIdleLRU(4) = %d, want only the resting session evicted", evicted)
	}
	if got := b.m.LiveProcessCount(); got != 1 {
		t.Fatalf("live processes = %d, want the turn of s2 to keep its process", got)
	}
}

// TestAnEvictedConversationIsPickedUpByTheNextMessage pins what an eviction
// keeps: the stored transcript and the id the provider knows the conversation
// by, so the next message resumes the conversation instead of starting over.
func TestAnEvictedConversationIsPickedUpByTheNextMessage(t *testing.T) {
	b := newBench(t, nil)
	b.ask("s1", "say one")
	kept, ok := b.store.Session("s1")
	if !ok || kept.ResumeID == "" {
		t.Fatalf("stored session = %+v, want the conversation to be remembered", kept)
	}
	if evicted := b.m.EvictIdleLRU(1); evicted != 1 {
		t.Fatalf("EvictIdleLRU(1) = %d, want the resting process evicted", evicted)
	}
	if got := b.m.LiveProcessCount(); got != 0 {
		t.Fatalf("live processes = %d, want none", got)
	}
	if evicted := b.m.EvictIdleLRU(1); evicted != 0 {
		t.Errorf("EvictIdleLRU(1) = %d, want a session without a process to be left alone", evicted)
	}
	stored, _ := b.store.Session("s1")
	if stored.ResumeID != kept.ResumeID {
		t.Errorf("the conversation id changed from %q to %q", kept.ResumeID, stored.ResumeID)
	}
	if transcript := b.store.Transcript("s1", 100); len(transcript) != 2 {
		t.Errorf("transcript after the eviction = %v, want the question and its answer", transcript)
	}
	b.ask("s1", "say two")
	prompts := promptsOf(t, b)
	if len(prompts) != 2 {
		t.Fatalf("prompts = %q, want two", b.prompts())
	}
	if prompts[1].process == prompts[0].process {
		t.Error("the evicted process is the one that answered")
	}
	if prompts[1].conversation != prompts[0].conversation {
		t.Errorf("the conversation changed from %s to %s", prompts[0].conversation, prompts[1].conversation)
	}
	if got := b.m.LiveProcessCount(); got != 1 {
		t.Errorf("live processes = %d, want the next message to have started one", got)
	}
}
