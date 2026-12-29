package agentsession

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
)

// saying launches the agent with the given prelude and system prompt, in the
// folder of the project.
func saying(prelude, systemPrompt string) func(*Config) {
	return func(cfg *Config) {
		cfg.LaunchFor = func(_ context.Context, stored Session) (Launch, error) {
			return Launch{WorkingDir: stored.ProjectRoot, Prelude: prelude, SystemPrompt: systemPrompt}, nil
		}
	}
}

// sentPrompts returns every prompt the agent was given, as it was given them.
func (b *bench) sentPrompts() []string {
	b.t.Helper()
	var out []string
	for _, line := range b.prompts() {
		parts := strings.SplitN(line, " ", 3)
		if len(parts) != 3 {
			continue
		}
		prompt, err := strconv.Unquote(parts[2])
		if err != nil {
			b.t.Fatalf("prompt line %q: %v", line, err)
		}
		out = append(out, prompt)
	}
	return out
}

// TestWhatAPromptIsBuiltFrom pins the shape of the prompt that opens a
// conversation: the sections that say something come in order, and nothing
// said in front of a message changes the message itself.
func TestWhatAPromptIsBuiltFrom(t *testing.T) {
	cases := []struct {
		name                          string
		prelude, system, brief, words string
		want                          string
	}{
		{"nothing to announce", "", "", "", "  say hi  ", "  say hi  "},
		{"blank sections", "  ", "\n", " ", "say hi", "say hi"},
		{"a prelude alone", "answer in English", "", "", "say hi", "answer in English\n\nsay hi"},
		{"a system prompt alone", "", "you plant roses", "", "say hi", "you plant roses\n\nsay hi"},
		{
			"a prelude before a system prompt",
			"answer in English", "you plant roses", "", "say hi",
			"answer in English\n\nyou plant roses\n\nsay hi",
		},
		{
			"a briefing behind them both",
			"answer in English", "you plant roses", "user: plant them", "say hi",
			"answer in English\n\nyou plant roses\n\nuser: plant them\n\nsay hi",
		},
		{"a briefing alone", "", "", "user: plant them", "say hi", "user: plant them\n\nsay hi"},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			got := composeInitialPrompt(one.prelude, one.system, one.brief, one.words)
			if got != one.want {
				t.Errorf("prompt = %q, want %q", got, one.want)
			}
		})
	}
}

// TestTheFirstMessageOfAConversationCarriesThePrelude covers a launch that
// says something to every conversation it opens.
func TestTheFirstMessageOfAConversationCarriesThePrelude(t *testing.T) {
	const prelude = "Answer in the language the person writes in."
	b := newBench(t, saying(prelude, ""))
	b.ask("s1", "say hello")
	if got := b.sentPrompts(); len(got) != 1 || got[0] != prelude+"\n\nsay hello" {
		t.Errorf("prompts = %q, want the prelude before the message", got)
	}
}

// TestTheFirstMessageOfASessionCarriesItsOwnSystemPrompt covers a launch that
// says something about this one session only.
func TestTheFirstMessageOfASessionCarriesItsOwnSystemPrompt(t *testing.T) {
	const system = "You plant roses and answer for the garden."
	b := newBench(t, saying("", system))
	b.ask("s1", "say hello")
	if got := b.sentPrompts(); len(got) != 1 || got[0] != system+"\n\nsay hello" {
		t.Errorf("prompts = %q, want the system prompt before the message", got)
	}
}

// TestAPreludeAndASystemPromptLeadTheFirstMessage pins the order of the two:
// what holds for every conversation is said first.
func TestAPreludeAndASystemPromptLeadTheFirstMessage(t *testing.T) {
	const prelude, system = "Answer in the language the person writes in.", "You plant roses."
	b := newBench(t, saying(prelude, system))
	b.ask("s1", "say hello")
	want := prelude + "\n\n" + system + "\n\nsay hello"
	if got := b.sentPrompts(); len(got) != 1 || got[0] != want {
		t.Errorf("prompts = %q, want %q", got, want)
	}
}

// TestOnlyTheFirstMessageOfAProcessIsToldThePrelude pins that the agent is
// told once what it is there for: a second message of the same process goes
// as the user wrote it.
func TestOnlyTheFirstMessageOfAProcessIsToldThePrelude(t *testing.T) {
	const prelude, system = "Answer in English.", "You plant roses."
	b := newBench(t, saying(prelude, system))
	b.ask("s1", "say one")
	b.ask("s1", "say two")
	got := b.sentPrompts()
	if len(got) != 2 {
		t.Fatalf("prompts = %q, want two", got)
	}
	if got[0] != prelude+"\n\n"+system+"\n\nsay one" {
		t.Errorf("first prompt = %q", got[0])
	}
	if got[1] != "say two" {
		t.Errorf("second prompt = %q, want the message alone", got[1])
	}
	if b.store.sessions["s1"].ResumeID == "" {
		t.Error("the conversation was not bound to the session")
	}
}

// TestAConversationThatStartsOverIsToldThePreludeAgain covers a process that
// died and an agent that can not resume its conversation: the message that
// opens the new one is told the prelude, the system prompt and the brief of
// what was said before, in that order.
func TestAConversationThatStartsOverIsToldThePreludeAgain(t *testing.T) {
	const prelude, system = "Answer in English.", "You plant roses."
	b := newBench(t, func(cfg *Config) {
		cfg.AgentFor = func(string) (acp.ProviderCapabilities, error) {
			caps, err := agenttest.Capabilities("tester")
			// An agent that has lost the conversation for good.
			caps.SupportsSessionLoad = false
			return caps, err
		}
		saying(prelude, system)(cfg)
	})
	b.ask("s1", "say the roses are white")
	before := b.store.sessions["s1"].ResumeID
	b.ask("s1", "crash")
	b.ask("s1", "say once more")
	got := b.sentPrompts()
	if len(got) != 3 {
		t.Fatalf("prompts = %q, want three", got)
	}
	reopened := got[2]
	for _, part := range []string{prelude, system, "Plant roses", "user: say the roses are white", "say once more"} {
		if !strings.Contains(reopened, part) {
			t.Fatalf("the prompt of a conversation that starts over = %q, want %q in it", reopened, part)
		}
	}
	order := []string{prelude, system, "Plant roses", "say once more"}
	at := 0
	for _, part := range order {
		found := strings.Index(reopened[at:], part)
		if found < 0 {
			t.Fatalf("the prompt = %q, want %q behind the part before it", reopened, part)
		}
		at += found
	}
	if previous := b.store.sessions["s1"].ResumeID; previous == "" || previous == before {
		t.Errorf("the conversation is still %q, want a new one opened", previous)
	}
}

// TestAResumedConversationIsNotToldThePreludeAgain covers an agent that picks
// its conversation up where it left it: it knows what it was told already.
func TestAResumedConversationIsNotToldThePreludeAgain(t *testing.T) {
	const prelude, system = "Answer in English.", "You plant roses."
	b := newBench(t, saying(prelude, system))
	b.ask("s1", "say one")
	conversation := b.store.sessions["s1"].ResumeID
	b.stop(b.m)
	b.start(saying(prelude, system))
	b.ask("s1", "say two")
	got := b.sentPrompts()
	if len(got) != 2 {
		t.Fatalf("prompts = %q, want two", got)
	}
	if got[0] != prelude+"\n\n"+system+"\n\nsay one" {
		t.Errorf("first prompt = %q", got[0])
	}
	if got[1] != "say two" {
		t.Errorf("the prompt of a resumed conversation = %q, want the message alone", got[1])
	}
	if b.store.sessions["s1"].ResumeID != conversation {
		t.Errorf("the conversation = %q, want %q", b.store.sessions["s1"].ResumeID, conversation)
	}
}

// TestThePreludeIsNeverKeptInTheTranscript is the line that keeps the bubbles
// of the studio clean: what is said to the agent before a message is said to
// the agent alone, and the stored conversation holds only what the person
// wrote and what the agent answered.
func TestThePreludeIsNeverKeptInTheTranscript(t *testing.T) {
	const prelude, system = "PRELUDE-THAT-STAYS-OUT", "SYSTEM-PROMPT-THAT-STAYS-OUT"
	b := newBench(t, saying(prelude, system))
	b.ask("s1", "say hello")
	b.ask("s1", "say hello again")
	sent := b.sentPrompts()
	if len(sent) != 2 || !strings.HasPrefix(sent[0], prelude) || !strings.Contains(sent[0], system) {
		t.Fatalf("prompts = %q, want the prelude in the first one", sent)
	}
	var wrote, answered []string
	for _, message := range b.store.Transcript("s1", 100) {
		if strings.Contains(message.Text, prelude) || strings.Contains(message.Text, system) {
			t.Errorf("transcript message %q carries what was said to the agent alone", message.Text)
		}
		if message.Role == "user" {
			wrote = append(wrote, message.Text)
			continue
		}
		answered = append(answered, message.Text)
	}
	if strings.Join(wrote, "|") != "say hello|say hello again" {
		t.Errorf("the messages the user wrote = %q, want them as they were written", wrote)
	}
	if strings.Join(answered, "|") != "hello|hello again" {
		t.Errorf("the answers = %q", answered)
	}
}
