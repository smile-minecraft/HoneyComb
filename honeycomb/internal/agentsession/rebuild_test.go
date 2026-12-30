package agentsession

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

// persona is a launch that can be told something new between two turns, the
// way the prompt of a bot is edited while its conversation lives on.
func persona(prelude, systemPrompt string) (adjust func(*Config), set func(prelude, systemPrompt string)) {
	var mu sync.Mutex
	current := Launch{Prelude: prelude, SystemPrompt: systemPrompt}
	set = func(prelude, systemPrompt string) {
		mu.Lock()
		defer mu.Unlock()
		current.Prelude, current.SystemPrompt = prelude, systemPrompt
	}
	adjust = func(cfg *Config) {
		cfg.LaunchFor = func(_ context.Context, stored Session) (Launch, error) {
			mu.Lock()
			defer mu.Unlock()
			launch := current
			launch.WorkingDir = stored.ProjectRoot
			return launch, nil
		}
	}
	return adjust, set
}

// told is one prompt the agent was given, with the process that heard it and
// the conversation it belonged to.
type told struct {
	process      string
	conversation string
	prompt       string
}

// everyPrompt returns every prompt the agent was given, in the order it was
// given them.
func (b *bench) everyPrompt() []told {
	b.t.Helper()
	var out []told
	for _, line := range b.prompts() {
		parts := strings.SplitN(line, " ", 3)
		if len(parts) != 3 {
			continue
		}
		prompt, err := strconv.Unquote(parts[2])
		if err != nil {
			b.t.Fatalf("prompt line %q: %v", line, err)
		}
		out = append(out, told{process: parts[0], conversation: parts[1], prompt: prompt})
	}
	return out
}

// startsWith pins that a prompt opens with the parts in the order given and
// says nothing of what is listed behind them.
func startsWith(t *testing.T, prompt string, parts ...string) {
	t.Helper()
	at := 0
	for _, part := range parts {
		found := strings.Index(prompt[at:], part)
		if found < 0 {
			t.Fatalf("prompt = %q, want %q in it, in that order", prompt, part)
		}
		at += found
	}
}

// TestAResetOpensANewConversationWithWhatTheLaunchSaysNow is the heart of the
// matter: a bot whose prompt was edited answers the next message in a new
// conversation, led by the new prompt and by nothing of the old one.
func TestAResetOpensANewConversationWithWhatTheLaunchSaysNow(t *testing.T) {
	adjust, set := persona("PRELUDE-ONE", "SYSTEM-ONE")
	b := newBench(t, adjust)
	b.ask("s1", "say one")
	before := b.everyPrompt()
	if len(before) != 1 || before[0].prompt != "PRELUDE-ONE\n\nSYSTEM-ONE\n\nsay one" {
		t.Fatalf("the first prompt = %+v, want the prelude and the system prompt before the message", before)
	}

	set("PRELUDE-TWO", "SYSTEM-TWO")
	if err := b.m.Reset(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	if got := b.store.sessions["s1"].ResumeID; got != "" {
		t.Errorf("the session still holds the conversation %q, want nothing to resume", got)
	}

	b.ask("s1", "say two")
	all := b.everyPrompt()
	if len(all) != 2 {
		t.Fatalf("the agent was given %d prompts, want two: %+v", len(all), all)
	}
	second := all[1]
	if second.process == before[0].process {
		t.Errorf("the new conversation runs in process %s, want a process of its own", second.process)
	}
	if second.conversation == before[0].conversation {
		t.Errorf("the new conversation is %q, want a conversation of its own", second.conversation)
	}
	for _, gone := range []string{"PRELUDE-ONE", "SYSTEM-ONE"} {
		if strings.Contains(second.prompt, gone) {
			t.Errorf("the new prompt %q still says %q", second.prompt, gone)
		}
	}
	startsWith(t, second.prompt, "PRELUDE-TWO", "SYSTEM-TWO", "say two")
	if !strings.HasSuffix(second.prompt, "say two") {
		t.Errorf("the new prompt = %q, want the message last", second.prompt)
	}
	if got := b.store.sessions["s1"].ResumeID; got != second.conversation {
		t.Errorf("the session holds the conversation %q, want %q", got, second.conversation)
	}
}

// TestAResetKeepsTheTranscriptCleanAndWhole pins what a reset leaves behind:
// the conversation the user reads keeps what was said in both of its
// conversations, and what only the agent was told never lands in it.
func TestAResetKeepsTheTranscriptCleanAndWhole(t *testing.T) {
	adjust, set := persona("PRELUDE-ONE", "SYSTEM-ONE")
	b := newBench(t, adjust)
	b.ask("s1", "say one")
	set("PRELUDE-TWO", "SYSTEM-TWO")
	if err := b.m.Reset(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	b.ask("s1", "say two")

	var wrote, answered []string
	for _, message := range b.store.Transcript("s1", 100) {
		for _, hidden := range []string{"PRELUDE-ONE", "SYSTEM-ONE", "PRELUDE-TWO", "SYSTEM-TWO"} {
			if strings.Contains(message.Text, hidden) {
				t.Errorf("the transcript message %q carries %q, which only the agent was told", message.Text, hidden)
			}
		}
		if message.Role == "user" {
			wrote = append(wrote, message.Text)
			continue
		}
		answered = append(answered, message.Text)
	}
	if strings.Join(wrote, "|") != "say one|say two" {
		t.Errorf("the messages the user wrote = %q, want them as they were written", wrote)
	}
	if strings.Join(answered, "|") != "one|two" {
		t.Errorf("the answers = %q", answered)
	}
}

// TestOnlyTheFirstMessageOfAResetConversationCarriesThePrelude pins that a new
// conversation is told once, and not again with every message after it.
func TestOnlyTheFirstMessageOfAResetConversationCarriesThePrelude(t *testing.T) {
	adjust, set := persona("PRELUDE-ONE", "SYSTEM-ONE")
	b := newBench(t, adjust)
	b.ask("s1", "say one")
	set("PRELUDE-TWO", "SYSTEM-TWO")
	if err := b.m.Reset(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	b.ask("s1", "say two")
	b.ask("s1", "say three")
	all := b.everyPrompt()
	if len(all) != 3 {
		t.Fatalf("the agent was given %d prompts, want three: %+v", len(all), all)
	}
	if !strings.HasPrefix(all[1].prompt, "PRELUDE-TWO") {
		t.Errorf("the prompt that opens the new conversation = %q, want the new prelude first", all[1].prompt)
	}
	if all[2].prompt != "say three" {
		t.Errorf("the message after it = %q, want the message alone", all[2].prompt)
	}
}

// TestAResetEndsTheTurnThatRuns covers a bot that is asked to start over while
// it answers: the turn of the conversation that goes ends, and the message
// after it is answered by the new one.
func TestAResetEndsTheTurnThatRuns(t *testing.T) {
	adjust, set := persona("PRELUDE-ONE", "SYSTEM-ONE")
	b := newBench(t, adjust)
	b.ask("s1", "say one")
	b.send("s1", "hang")
	b.wait("s1", "the first word", func(s State) bool { return s.Draft != "" })

	set("PRELUDE-TWO", "SYSTEM-TWO")
	if err := b.m.Reset(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	if state := b.rest("s1"); state.Status != StatusIdle || state.Error != "" {
		t.Errorf("state after the reset = %+v, want idle without an error", state)
	}
	if got := b.store.sessions["s1"].ResumeID; got != "" {
		t.Errorf("the session still holds the conversation %q", got)
	}
	b.ask("s1", "say two")
	all := b.everyPrompt()
	if last := all[len(all)-1]; !strings.HasPrefix(last.prompt, "PRELUDE-TWO") {
		t.Errorf("the prompt after the reset = %q, want the new prelude first", last.prompt)
	}
}

// TestAMessageThatWaitsIsAnsweredByTheNewConversation pins the order of a
// reset against the messages that were accepted before it: a conversation that
// is asked to start over goes before any message that waits.
func TestAMessageThatWaitsIsAnsweredByTheNewConversation(t *testing.T) {
	adjust, set := persona("PRELUDE-ONE", "SYSTEM-ONE")
	b := newBench(t, adjust)
	b.ask("s1", "say one")
	b.send("s1", "hang")
	b.wait("s1", "the first word", func(s State) bool { return s.Draft != "" })
	if delivery := b.send("s1", "say two"); delivery.State != orchestrator.DeliveryQueued {
		t.Fatalf("delivery = %+v, want the message to wait", delivery)
	}

	set("PRELUDE-TWO", "SYSTEM-TWO")
	if err := b.m.Reset(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	b.rest("s1")
	all := b.everyPrompt()
	last := all[len(all)-1]
	if !strings.HasPrefix(last.prompt, "PRELUDE-TWO") {
		t.Errorf("the waiting message was given to the conversation that goes: %q", last.prompt)
	}
	if got := b.lastReply("s1"); got != "two" {
		t.Errorf("the last reply = %q, want the waiting message answered", got)
	}
}

// TestAResetOfARestingSessionLeavesNothingToResume covers a conversation whose
// agent process is long gone: the conversation it would pick up again is
// dropped as well.
func TestAResetOfARestingSessionLeavesNothingToResume(t *testing.T) {
	adjust, set := persona("PRELUDE-ONE", "SYSTEM-ONE")
	b := newBench(t, adjust)
	b.ask("s1", "say one")
	conversation := b.store.sessions["s1"].ResumeID
	set("PRELUDE-TWO", "SYSTEM-TWO")
	if err := b.m.Reset(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	if got := b.store.sessions["s1"].ResumeID; got != "" {
		t.Fatalf("the session still holds %q, want nothing to resume", got)
	}
	b.ask("s1", "say two")
	all := b.everyPrompt()
	last := all[len(all)-1]
	if last.conversation == conversation {
		t.Errorf("the agent picked the conversation %q up again", conversation)
	}
	if !strings.HasPrefix(last.prompt, "PRELUDE-TWO") {
		t.Errorf("the prompt after the reset = %q, want the new prelude first", last.prompt)
	}
}

// TestAResetKeepsThePicksOfTheSession covers the model and the effort a bot was
// set to: the conversation is new, the picks are the same.
func TestAResetKeepsThePicksOfTheSession(t *testing.T) {
	b := newBench(t, nil)
	b.pick("s1", map[string]string{"model": "big", "effort": "high"})
	b.ask("s1", "model")
	if got := b.lastReply("s1"); got != "big high" {
		t.Fatalf("the session runs on %q, want the picks", got)
	}
	if err := b.m.Reset(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	b.ask("s1", "model")
	if got := b.lastReply("s1"); got != "big high" {
		t.Errorf("the new conversation runs on %q, want the picks", got)
	}
}

// TestAResetOfASessionThatNeverRanStartsNothing covers a bot that is asked to
// start over before it said a word: no agent is started for it, and the
// message after it still leads with the prelude.
func TestAResetOfASessionThatNeverRanStartsNothing(t *testing.T) {
	adjust, _ := persona("PRELUDE-ONE", "SYSTEM-ONE")
	b := newBench(t, adjust)
	if err := b.m.Reset(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	if all := b.everyPrompt(); len(all) != 0 {
		t.Fatalf("a reset started an agent: %+v", all)
	}
	b.ask("s1", "say one")
	if all := b.everyPrompt(); len(all) != 1 || all[0].prompt != "PRELUDE-ONE\n\nSYSTEM-ONE\n\nsay one" {
		t.Errorf("the first prompt after the reset = %+v", all)
	}
}

// TestAResetOfASessionThatIsNotThere covers the caller that names a session the
// daemon does not know.
func TestAResetOfASessionThatIsNotThere(t *testing.T) {
	b := newBench(t, nil)
	if err := b.m.Reset(context.Background(), "nowhere"); !errors.Is(err, ErrUnknownSession) {
		t.Errorf("Reset of an unknown session = %v, want ErrUnknownSession", err)
	}
}
