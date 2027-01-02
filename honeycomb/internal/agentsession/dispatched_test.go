package agentsession

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

// dispatch delivers a message of the conversation that handed s1 out.
func (b *bench) dispatch(id, text string) orchestrator.AgentDelivery {
	b.t.Helper()
	promptID := b.store.add(id, "user", text)
	ctx := WithDispatched(WithPromptID(b.t.Context(), promptID))
	delivery, err := b.m.Deliver(ctx, orchestrator.SessionMessage{SessionID: id, Text: text})
	if err != nil {
		b.t.Fatalf("Deliver(%q): %v", text, err)
	}
	return delivery
}

func talking(s State) bool { return s.Draft != "" }

// TestWhoHandedATaskOutMayStopIt is the plain case: nobody but the conversation
// that asked for the work has written anything.
func TestWhoHandedATaskOutMayStopIt(t *testing.T) {
	b := newBench(t, nil)
	b.dispatch("s1", "hang")
	if state := b.wait("s1", "the first word", talking); state.UsersTurn || !b.m.Busy()["s1"] || b.m.Busy()["s2"] {
		t.Errorf("a task at work = %+v, busy %v", state, b.m.Busy())
	}
	if err := b.m.CancelDispatched("s1"); err != nil {
		t.Fatal(err)
	}
	if state := b.rest("s1"); state.Outcome != MomentStopped || state.Status != StatusIdle || b.m.Busy()["s1"] {
		t.Errorf("a stopped task = %+v", state)
	}
	if err := b.m.CancelDispatched("s1"); !errors.Is(err, ErrNoTurn) {
		t.Errorf("stopping a resting task = %v, want ErrNoTurn", err)
	}
}

// TestTheUserTakesATaskOver pins the rule of a takeover: from the moment the
// user writes until that is answered, nobody but the user stops the agent or
// writes to it. After that the conversation that handed it out may again.
func TestTheUserTakesATaskOver(t *testing.T) {
	b := newBench(t, nil)
	b.dispatch("s1", "hang")
	b.wait("s1", "the first word", talking)

	// The message of the user waits behind the turn of the task.
	b.send("s1", "hang")
	if !b.state("s1").UsersTurn {
		t.Error("a waiting message of the user does not count")
	}
	refused := func(when string) {
		t.Helper()
		if err := b.m.CancelDispatched("s1"); !errors.Is(err, ErrUsersTurn) {
			t.Errorf("%s: CancelDispatched = %v, want ErrUsersTurn", when, err)
		}
		if delivery := b.dispatch("s1", "say no"); delivery.State != orchestrator.DeliveryDenied || delivery.Message != ErrUsersTurn.Error() {
			t.Errorf("%s: delivery = %+v, want it denied", when, delivery)
		}
	}
	refused("while the message of the user waits")
	if err := b.m.Cancel("s1"); err != nil {
		t.Fatalf("the user can not stop the task: %v", err)
	}
	b.rest("s1")

	b.send("s1", "hang")
	b.wait("s1", "the first word", talking)
	refused("while the agent answers the user")
	if !b.m.Busy()["s1"] {
		t.Fatal("the turn of the user was stopped")
	}
	if err := b.m.Cancel("s1"); err != nil {
		t.Fatal(err)
	}
	b.rest("s1")

	if delivery := b.dispatch("s1", "say yes"); delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("a message after the turn of the user = %+v", delivery)
	}
	if state := b.rest("s1"); state.Outcome != MomentDone || state.UsersTurn {
		t.Errorf("state = %+v", state)
	}
}

// TestWhoHandedATaskOutStopsItWhileItStarts covers a stop that arrives while
// the task is still being brought up: the agent is never given the prompt, and
// the task rests at once instead of running what it was told.
func TestWhoHandedATaskOutStopsItWhileItStarts(t *testing.T) {
	b := newBench(t, nil)
	// The worker stands still on its way, once the turn is taken and before the
	// agent of the task is up.
	entered, release := make(chan struct{}), make(chan struct{})
	b.store.onRunning = func() {
		b.store.onRunning = nil
		close(entered)
		<-release
	}
	b.dispatch("s1", "say never")
	<-entered
	if err := b.m.CancelDispatched("s1"); err != nil {
		t.Fatalf("CancelDispatched = %v, want the task stopped", err)
	}
	close(release)
	if state := b.rest("s1"); state.Status != StatusIdle || state.Outcome != MomentStopped || state.Error != "" {
		t.Errorf("the stopped task = %+v, want it resting", state)
	}
	if b.m.Busy()["s1"] {
		t.Error("the task of a stop that overtook its start still works")
	}
	if got := strings.Join(b.prompts(), "\n"); strings.Contains(got, "never") {
		t.Errorf("the agent was given the prompt of a task that was stopped: %s", got)
	}
}

// TestAStopThatOvertakesThePromptOfATaskEndsItAtOnce pins the step between the
// agent being up and its prompt being on the wire. The agent hears of a turn
// only with that prompt, so a cancel that overtakes it names a turn the agent
// does not have and is lost: a task waiting for the grace of a polite stop
// would go on for the whole of it. It ends here instead.
func TestAStopThatOvertakesThePromptOfATaskEndsItAtOnce(t *testing.T) {
	// A grace far beyond the wait of this test, so a stop that leans on it
	// fails instead of passing slowly.
	const grace = 10 * time.Minute
	entered, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	held := false
	// The hook below reads the bench, which is there once its manager is.
	var b *bench
	b = newBench(t, func(cfg *Config) {
		cfg.StopGrace = grace
		announce := cfg.Publish
		cfg.Publish = func(topic Topic, id string) {
			announce(topic, id)
			// A turn announces that it runs before it hands its prompt over.
			if topic != TopicUpdated {
				return
			}
			if state, err := b.m.State(id); err != nil || state.Status != StatusRunning {
				return
			}
			mu.Lock()
			hold := !held
			held = true
			mu.Unlock()
			if hold {
				close(entered)
				<-release
			}
		}
	})
	b.dispatch("s1", "still")
	<-entered
	if err := b.m.CancelDispatched("s1"); err != nil {
		t.Fatalf("CancelDispatched = %v, want the task stopped", err)
	}
	close(release)
	if state := b.rest("s1"); state.Status != StatusIdle || state.Outcome != MomentStopped {
		t.Errorf("the stopped task = %+v, want it resting", state)
	}
	if b.m.Busy()["s1"] {
		t.Error("the task of a stop that overtook its prompt still works")
	}
	if got := fmt.Sprint(b.store.replies("s1")); strings.Contains(got, "cancelled") {
		t.Errorf("the agent answered the turn of a stopped task: %s", got)
	}
}

func TestTheOutcomeOfAFailedTurn(t *testing.T) {
	b := newBench(t, nil)
	b.dispatch("s1", "crash")
	if state := b.rest("s1"); state.Outcome != MomentFailed || state.Status != StatusFailed {
		t.Errorf("state = %+v", state)
	}
}

// TestWhatALaunchWasGivenEndsWithItsProcess covers every way an agent process
// ends, and that a secret of the launch never gets out of it.
func TestWhatALaunchWasGivenEndsWithItsProcess(t *testing.T) {
	const name, secret = "GARDEN_TOKEN", "0123456789abcdef-token"
	var launched, ended atomic.Int32
	folder := ""
	b := newBench(t, func(cfg *Config) {
		cfg.LaunchFor = func(_ context.Context, stored Session) (Launch, error) {
			launched.Add(1)
			dir := folder
			if dir == "" {
				dir = stored.ProjectRoot
			}
			return Launch{
				WorkingDir: dir, Env: map[string]string{name: secret},
				Secrets: []string{secret}, Ended: func() { ended.Add(1) },
			}, nil
		}
	})
	count := func(when string, want int32) {
		t.Helper()
		b.wait("s1", when, func(State) bool { return ended.Load() == want && launched.Load() >= want })
	}
	b.ask("s1", "env "+name)
	if got := b.store.replies("s1"); len(got) != 1 || strings.Contains(got[0], secret) || !strings.HasPrefix(got[0], name+"=") {
		t.Errorf("replies = %q, want the secret taken out", got)
	}
	b.ask("s1", "spell "+name)
	if got := b.store.replies("s1"); got[len(got)-1] != "it is 012[removed], all of it" {
		t.Errorf("reply = %q, want the secret taken out of what came in pieces", got[len(got)-1])
	}
	if ended.Load() != 0 {
		t.Error("the launch ended while its process runs")
	}
	if state := b.ask("s1", "leak "+name); strings.Contains(state.Error, secret) || !strings.Contains(state.Error, "cannot read") {
		t.Errorf("error = %q, want the secret taken out", state.Error)
	}
	count("a process that died", 1)
	b.ask("s1", "say back")
	if err := b.m.CloseSession(t.Context(), "s1"); err != nil {
		t.Fatal(err)
	}
	b.m.ForgetSession("s1")
	count("a closed session", 2)
	folder = b.project + "-gone"
	if state := b.ask("s1", "say never"); state.Status != StatusFailed {
		t.Errorf("state = %+v", state)
	}
	count("a start that failed", 3)
	if launched.Load() != 3 {
		t.Errorf("launched %d times, want 3", launched.Load())
	}
}

// TestTheEndOfAReplyArrivesHoweverItEnds covers words that end like a secret and
// are looked at once more before they go on. Whatever comes next, they arrive,
// once and in their place.
func TestTheEndOfAReplyArrivesHoweverItEnds(t *testing.T) {
	const name, secret, said = "GARDEN_TOKEN", "0123456789abcdef-token", "so far 0123456"
	b := newBench(t, func(cfg *Config) {
		cfg.StopGrace = 100 * time.Millisecond
		cfg.LaunchFor = func(_ context.Context, stored Session) (Launch, error) {
			return Launch{WorkingDir: stored.ProjectRoot, Env: map[string]string{name: secret}, Secrets: []string{secret}}, nil
		}
	})
	last := func() string {
		replies := b.store.replies("s1")
		for i := len(replies) - 1; i >= 0; i-- {
			if strings.HasPrefix(replies[i], "so far") {
				return replies[i]
			}
		}
		return ""
	}
	for line, want := range map[string]string{
		"quiet":               said,
		"quit":                said,
		"say , and on":        said + ", and on",
		"write new.txt here":  said + "Editing new.txt.\n\nDone.",
		"refuse broken badly": said,
		"crash":               said,
	} {
		before := len(b.store.replies("s1"))
		b.ask("s1", "trail "+name+" "+line)
		if got := last(); got != want || len(b.store.replies("s1")) == before {
			t.Errorf("%s = %q, want %q", line, got, want)
		}
	}
	for _, line := range []string{"still", "ignore"} {
		b.store.add("s1", "agent", "so far nothing")
		b.send("s1", "trail "+name+" "+line)
		b.wait("s1", "the agent runs", func(s State) bool { return strings.HasPrefix(s.Draft, "so far") })
		if err := b.m.Cancel("s1"); err != nil {
			t.Fatal(err)
		}
		b.rest("s1")
		if got := last(); got != said {
			t.Errorf("stopped with %s = %q, want %q", line, got, said)
		}
	}
	b.send("s1", "trail "+name+" ask")
	state := b.wait("s1", "the question", func(s State) bool { return len(s.Permissions) > 0 })
	if state.Draft != said {
		t.Errorf("draft at the question = %q, want %q", state.Draft, said)
	}
	if err := b.m.Respond("s1", state.Permissions[0].ID, "once"); err != nil {
		t.Fatal(err)
	}
	b.rest("s1")
	if got, want := last(), said+"\n\nanswer: once"; got != want {
		t.Errorf("after the question = %q, want %q", got, want)
	}
}
