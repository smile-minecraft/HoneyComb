package agent

import (
	"context"
	"sync"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

func TestSessionObservabilityIsSafeDuringARun(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	for _, name := range []string{"a.md", "b.md", "c.md", "d.md"} {
		env.writeFile(t, name, "content of "+name+"\n")
	}
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c1", ToolGlob, map[string]any{"pattern": "a.md"})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c2", ToolWrite, map[string]any{"path": "new.md", "content": "new\n"})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c3", ToolGlob, map[string]any{"pattern": "b.md"})}, stopReason: "tool_use"},
		scriptedTurn{text: "done", stopReason: "end_turn"},
	)
	events := &recordingEventSink{}
	telemetry := &recordingTelemetrySink{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Events = events
	cfg.Telemetry = telemetry
	session := newSession(t, cfg)

	done := make(chan struct{})
	var readers sync.WaitGroup
	for reader := 0; reader < 4; reader++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				// Every accessor of the session must be safe to call from an
				// observability goroutine while the loop is running.
				_ = session.Messages()
				_ = session.Counters()
				_ = session.Telemetry()
				_ = session.ContextThreshold()
				_ = session.ModifiedFiles()
				_ = session.PullRequests()
				_ = session.LockedPrefixHash()
				_ = session.Review()
				_ = session.Registry().Defs()
				_ = session.Registry().Catalog()
			}
		}()
	}

	outcome, err := session.Run(context.Background())
	close(done)
	readers.Wait()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	if records := telemetry.Records(); len(records) != 1 {
		t.Fatalf("telemetry records = %d, want 1", len(records))
	}
	sequence := events.Events()
	for index := 1; index < len(sequence); index++ {
		if sequence[index].Seq <= sequence[index-1].Seq {
			t.Fatalf("event sequence is not monotonic at %d: %d after %d",
				index, sequence[index].Seq, sequence[index-1].Seq)
		}
	}
}

func TestRegistryIsSafeForConcurrentToolCalls(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "notes.md", "alpha\nbeta\n")
	session := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient()))

	var writers sync.WaitGroup
	for worker := 0; worker < 6; worker++ {
		writers.Add(1)
		go func(index int) {
			defer writers.Done()
			path := "concurrent-" + string(rune('a'+index)) + ".md"
			for round := 0; round < 5; round++ {
				if _, err := session.Registry().Call(context.Background(), ToolWrite, toolCallJSON(t, map[string]any{
					"path":    path,
					"content": "round " + string(rune('0'+round)) + "\n",
				})); err != nil {
					t.Errorf("concurrent write %s: %v", path, err)
					return
				}
				if _, err := session.Registry().Call(context.Background(), ToolGlob, toolCallJSON(t, map[string]any{"pattern": "*.md"})); err != nil {
					t.Errorf("concurrent glob: %v", err)
					return
				}
				if _, err := session.Search(context.Background(), "glob"); err != nil {
					t.Errorf("concurrent search: %v", err)
					return
				}
			}
		}(worker)
	}
	writers.Wait()

	// Registry calls are safe concurrently; the loop is what records the
	// modified files of a run, so the effect is checked on disk here.
	for worker := 0; worker < 6; worker++ {
		path := "concurrent-" + string(rune('a'+worker)) + ".md"
		if !env.exists(path) {
			t.Fatalf("%s was not written", path)
		}
		if got := env.readFile(t, path); got != "round 4\n" {
			t.Fatalf("%s content = %q, want the last round", path, got)
		}
	}
}

func TestSessionConfigCopiesAreIndependent(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	session := newSession(t, cfg)
	original := session.SystemPrompt()
	locked := session.LockedPrefixHash()
	session.SetSystemPrompt(original + "\nextra instruction")

	other := newSession(t, cfg)
	if other.SystemPrompt() != original {
		t.Fatalf("a later session inherited the changed prompt: %q", other.SystemPrompt())
	}
	// The locked prefix hash of a session never follows a prompt change; the
	// next request reports that change as prompt prefix drift instead.
	if session.LockedPrefixHash() != locked {
		t.Fatal("the locked prefix hash followed the prompt change")
	}
	if other.LockedPrefixHash() != locked {
		t.Fatal("two sessions of the same config locked different prefix hashes")
	}
}
