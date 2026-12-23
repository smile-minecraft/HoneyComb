package agentsession

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"
)

func (b *bench) pick(id string, options map[string]string) {
	b.t.Helper()
	b.store.mu.Lock()
	defer b.store.mu.Unlock()
	stored := b.store.sessions[id]
	stored.Options = options
	b.store.sessions[id] = stored
}

func (b *bench) lastReply(id string) string {
	b.t.Helper()
	replies := b.store.replies(id)
	if len(replies) == 0 {
		b.t.Fatal("no reply")
	}
	return replies[len(replies)-1]
}

func TestTheAgentRunsOnWhatTheUserPicked(t *testing.T) {
	b := newBench(t, nil)
	b.ask("s1", "model")
	if got := b.lastReply("s1"); got != "small low" {
		t.Fatalf("an unconfigured session runs on %q, want the default of the agent", got)
	}
	process := strings.Fields(b.prompts()[0])[0]

	// The effort depends on the model, so it only works in this order.
	b.pick("s1", map[string]string{"effort": "high", "model": "big"})
	b.ask("s1", "model")
	if got := b.lastReply("s1"); got != "big high" {
		t.Errorf("after the pick the session runs on %q", got)
	}
	prompts := b.prompts()
	if now := strings.Fields(prompts[len(prompts)-1])[0]; now != process {
		t.Errorf("a pick started the agent again: process %s became %s", process, now)
	}

	// The small model has no effort to pick.
	b.pick("s1", map[string]string{"effort": "high", "model": "small"})
	if state := b.ask("s1", "model"); state.Status != StatusIdle || b.lastReply("s1") != "small high" {
		t.Errorf("state = %+v, reply = %q", state, b.lastReply("s1"))
	}
}

func TestAPickSurvivesARestart(t *testing.T) {
	b := newBench(t, nil)
	b.pick("s1", map[string]string{"model": "big", "effort": "high"})
	b.ask("s1", "model")
	b.stop(b.m)
	b.start(nil)
	b.ask("s1", "model")
	if got := b.lastReply("s1"); got != "big high" {
		t.Errorf("a resumed session runs on %q", got)
	}
}

func TestAModelThatIsGoneIsSaid(t *testing.T) {
	b := newBench(t, nil)
	b.pick("s1", map[string]string{"model": "ancient"})
	state := b.ask("s1", "model")
	if state.Status != StatusFailed || !strings.Contains(state.Error, "Test Agent does not offer the model ancient any more") {
		t.Errorf("state = %+v", state)
	}
	b.pick("s1", map[string]string{"model": "big"})
	if state := b.ask("s1", "model"); state.Status != StatusIdle || b.lastReply("s1") != "big low" {
		t.Errorf("state = %+v, reply = %q", state, b.lastReply("s1"))
	}
}

func TestProbeListsWhatCanBePicked(t *testing.T) {
	b := newBench(t, nil)
	ids := func(options []acp.ConfigOption) string {
		var out []string
		for _, option := range options {
			var values []string
			for _, choice := range option.Choices {
				values = append(values, choice.Value)
			}
			out = append(out, option.Category+"="+option.Current+" of "+strings.Join(values, ","))
		}
		return strings.Join(out, "; ")
	}
	options, err := b.m.Probe(t.Context(), Session{Agent: "tester", ProjectRoot: b.project})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(options); got != "model=small of small,big" {
		t.Errorf("options = %s", got)
	}
	if group := options[0].Choices[0].Group; group != "All" {
		t.Errorf("group = %q", group)
	}
	options, err = b.m.Probe(t.Context(), Session{Agent: "tester", ProjectRoot: b.project, Options: map[string]string{"model": "big"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(options); got != "model=big of small,big; thought_level=low of low,high" {
		t.Errorf("options of the big model = %s", got)
	}
	if transcript := b.store.Transcript("s1", 10); len(transcript) != 0 {
		t.Errorf("a probe wrote %+v", transcript)
	}

	b.stop(b.m)
	if _, err := b.m.Probe(t.Context(), Session{ProjectRoot: b.project}); !errors.Is(err, ErrClosed) {
		t.Errorf("Probe of a closed manager = %v, want ErrClosed", err)
	}
}

func TestTheAgentRunsWhereItIsLaunched(t *testing.T) {
	elsewhere := t.TempDir()
	var asked []string
	b := newBench(t, func(cfg *Config) {
		cfg.LaunchFor = func(_ context.Context, stored Session) (Launch, error) {
			asked = append(asked, stored.ID)
			return Launch{WorkingDir: elsewhere, Env: map[string]string{"GARDEN": "south"}}, nil
		}
	})
	b.ask("s1", "env GARDEN")
	if got := b.lastReply("s1"); got != "GARDEN=south" {
		t.Errorf("reply = %q", got)
	}
	b.ask("s1", "write roses.txt white")
	if got := b.read("roses.txt"); got != "red\n" {
		t.Errorf("the project file became %q, want the agent to work elsewhere", got)
	}
	if !slices.Equal(asked, []string{"s1"}) {
		t.Errorf("launches = %q, want one for one process", asked)
	}
}
