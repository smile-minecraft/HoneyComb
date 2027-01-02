package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// testGovernance builds a governance policy with explicit thresholds.
func testGovernance(maxTokens, maxTail, minReclaim int64) *governance {
	return newGovernance(ContextConfig{
		MaxTokens:               maxTokens,
		PruneThresholdPercent:   65,
		CompactThresholdPercent: 80,
		MaxTailTokens:           maxTail,
		MinPruneReclaimTokens:   minReclaim,
		Tokenizer:               EstimateTokens,
	})
}

// windowFor sizes the context window of cfg so that the fixed prompt prefix plus
// transcript tokens fill percent of it.
func windowFor(t *testing.T, cfg Config, transcript int64, percent float64) int64 {
	t.Helper()
	probe := newSession(t, cfg)
	used := probe.governance.prefixTokens(probe.SystemPrompt(), probe.registry.Defs()) + transcript
	return int64(float64(used) / percent * 100)
}

// assistantCallMessage builds an assistant message with one tool call.
func assistantCallMessage(t *testing.T, id, name string, args any) llm.Message {
	t.Helper()
	return llm.Message{
		Role:   llm.RoleAssistant,
		Blocks: []llm.ContentBlock{llm.ToolCallBlock(llm.ToolCall{ID: id, Name: name, Arguments: toolCallJSON(t, args)})},
	}
}

// toolResultMessage builds a tool result message.
func toolResultMessage(id, content string) llm.Message {
	return llm.ToolResultMessage(llm.ToolResult{CallID: id, Content: content})
}

func TestGovernanceThresholdsFollowContextThresholdSemantics(t *testing.T) {
	t.Parallel()
	g := testGovernance(1000, 100, 50)

	decision := g.decide(649)
	if decision.Action != actionNone {
		t.Fatalf("at 64.9 percent the action = %v, want none", decision.Action)
	}
	if decision.Threshold.PruneThresholdPercent != 65 || decision.Threshold.CompactThresholdPercent != 80 {
		t.Fatalf("threshold = %+v, want the wired 65 / 80 percent limits", decision.Threshold)
	}

	prune := g.decide(650)
	if prune.Action != actionPrune {
		t.Fatalf("at 65 percent the action = %v, want prune", prune.Action)
	}
	if prune.Threshold.UsedTokens != 650 || prune.Threshold.MaxTokens != 1000 {
		t.Fatalf("threshold usage = %+v", prune.Threshold)
	}
	if g.decide(799).Action != actionPrune {
		t.Fatal("at 79.9 percent the action is no longer prune")
	}

	compact := g.decide(800)
	if compact.Action != actionCompact {
		t.Fatalf("at 80 percent the action = %v, want compact", compact.Action)
	}
	if compact.Threshold.Percent < 80 {
		t.Fatalf("compact threshold percent = %f", compact.Threshold.Percent)
	}
}

func TestPruneReplacesOldToolOutputsInOneBatch(t *testing.T) {
	t.Parallel()
	g := testGovernance(10000, 100, 500)
	big := strings.Repeat("a", 4000)
	messages := []llm.Message{
		llm.TextMessage(llm.RoleUser, "goal"),
		assistantCallMessage(t, "c1", ToolRead, map[string]any{"path": "a.txt"}),
		toolResultMessage("c1", big),
		assistantCallMessage(t, "c2", ToolRead, map[string]any{"path": "b.txt"}),
		toolResultMessage("c2", strings.Repeat("b", 4000)),
		assistantCallMessage(t, "c3", ToolGlob, map[string]any{"pattern": "*.md"}),
		toolResultMessage("c3", "notes.md\n"),
	}

	pruned, stats := g.prune(messages)
	if stats.Skipped {
		t.Fatalf("prune was skipped: %s", stats.Reason)
	}
	if stats.Pruned != 1 {
		t.Fatalf("pruned outputs = %d, want 1", stats.Pruned)
	}
	if stats.ReclaimTokens < 500 {
		t.Fatalf("reclaim = %d tokens, want at least the minimum", stats.ReclaimTokens)
	}
	if !strings.HasPrefix(pruned[2].Blocks[0].ToolResult.Content, "[tool output pruned") {
		t.Fatalf("old tool output = %q, want the prune placeholder", pruned[2].Blocks[0].ToolResult.Content)
	}
	if !strings.Contains(pruned[2].Blocks[0].ToolResult.Content, "4000 bytes elided") {
		t.Fatalf("placeholder = %q, want the elided byte count", pruned[2].Blocks[0].ToolResult.Content)
	}
	// The protected tail is untouched, and the caller transcript is not mutated.
	if pruned[4].Blocks[0].ToolResult.Content != strings.Repeat("b", 4000) {
		t.Fatal("prune touched the protected tail")
	}
	if messages[2].Blocks[0].ToolResult.Content != big {
		t.Fatal("prune mutated the input transcript")
	}
	if g.transcriptTokens(pruned) >= g.transcriptTokens(messages) {
		t.Fatal("prune did not reduce the transcript size")
	}
}

func TestPruneSkipsBatchesBelowTheReclaimMinimum(t *testing.T) {
	t.Parallel()
	g := testGovernance(10000, 100, 100000)
	messages := []llm.Message{
		llm.TextMessage(llm.RoleUser, "goal"),
		assistantCallMessage(t, "c1", ToolRead, map[string]any{"path": "a.txt"}),
		toolResultMessage("c1", strings.Repeat("a", 4000)),
		assistantCallMessage(t, "c2", ToolRead, map[string]any{"path": "b.txt"}),
		toolResultMessage("c2", strings.Repeat("b", 4000)),
		assistantCallMessage(t, "c3", ToolGlob, map[string]any{"pattern": "*.md"}),
		toolResultMessage("c3", "notes.md\n"),
	}

	pruned, stats := g.prune(messages)
	if !stats.Skipped {
		t.Fatalf("prune applied a batch that reclaims only %d tokens", stats.ReclaimTokens)
	}
	if !strings.Contains(stats.Reason, "below") {
		t.Fatalf("skip reason = %q", stats.Reason)
	}
	for _, message := range pruned {
		for _, block := range message.Blocks {
			if block.Kind == llm.BlockToolResult && block.ToolResult != nil &&
				strings.HasPrefix(block.ToolResult.Content, "[tool output pruned") {
				t.Fatal("a skipped prune still rewrote the transcript")
			}
		}
	}
}

func TestPruneSkipsTinyOutputs(t *testing.T) {
	t.Parallel()
	g := testGovernance(10000, 100, 1)
	messages := []llm.Message{
		llm.TextMessage(llm.RoleUser, "goal"),
		assistantCallMessage(t, "c1", ToolGlob, map[string]any{"pattern": "*.md"}),
		toolResultMessage("c1", "notes.md\n"),
		assistantCallMessage(t, "c2", ToolGlob, map[string]any{"pattern": "*.go"}),
		toolResultMessage("c2", strings.Repeat("c", 4000)),
		assistantCallMessage(t, "c3", ToolGlob, map[string]any{"pattern": "*.ts"}),
		toolResultMessage("c3", strings.Repeat("d", 4000)),
	}
	pruned, stats := g.prune(messages)
	if stats.Skipped {
		t.Fatalf("prune was skipped: %s", stats.Reason)
	}
	if stats.Pruned != 1 {
		t.Fatalf("pruned outputs = %d, want only the large one", stats.Pruned)
	}
	if pruned[2].Blocks[0].ToolResult.Content != "notes.md\n" {
		t.Fatalf("tiny tool output was rewritten: %q", pruned[2].Blocks[0].ToolResult.Content)
	}
}

func TestCompactKeepsGoalFilesFindingsAndVerificationSteps(t *testing.T) {
	t.Parallel()
	g := testGovernance(10000, 100, 500)
	messages := []llm.Message{
		llm.TextMessage(llm.RoleUser, "implement the feature"),
		assistantCallMessage(t, "c1", ToolWrite, map[string]any{"path": "src/feature.go", "content": "package feature\n"}),
		toolResultMessage("c1", "wrote 17 bytes to src/feature.go"),
		assistantCallMessage(t, "c2", ToolRunPreset, map[string]any{"args": []string{"go", "test", "./..."}}),
		toolResultMessage("c2", "command: go test ./...\nexit code: 1\nstdout:\nFAIL\nstderr:\n"),
		llm.Message{Role: llm.RoleAssistant, Blocks: []llm.ContentBlock{llm.TextBlock("the test suite fails in the new package")}},
		assistantCallMessage(t, "c3", ToolRead, map[string]any{"path": "b.txt"}),
		toolResultMessage("c3", strings.Repeat("b", 4000)),
	}

	compacted, stats, applied := g.compact("implement the feature", messages)
	if !applied {
		t.Fatal("compaction was not applied although the transcript has an older head")
	}
	if compacted[0].Role != llm.RoleUser {
		t.Fatalf("compacted transcript opens with %q, want a user summary", compacted[0].Role)
	}
	summary := compacted[0].Blocks[0].Text
	for _, want := range []string{
		"[context compaction summary",
		"implement the feature",
		"src/feature.go",
		"the test suite fails in the new package",
		"Remaining verification steps",
		"go test ./...",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary is missing %q:\n%s", want, summary)
		}
	}
	if stats.DroppedMessages != len(messages)-stats.KeptMessages {
		t.Fatalf("dropped %d and kept %d do not add up to %d", stats.DroppedMessages, stats.KeptMessages, len(messages))
	}
	keptFirst := compacted[1]
	if keptFirst.Role != llm.RoleAssistant {
		t.Fatalf("the kept tail opens with %q, want an assistant message", keptFirst.Role)
	}
	if g.transcriptTokens(compacted) >= g.transcriptTokens(messages) {
		t.Fatal("compaction did not reduce the transcript size")
	}
}

func TestCompactRefusesATranscriptWithoutAnOlderHead(t *testing.T) {
	t.Parallel()
	g := testGovernance(10000, 100, 500)
	messages := []llm.Message{
		llm.TextMessage(llm.RoleUser, "goal"),
		llm.Message{Role: llm.RoleAssistant, Blocks: []llm.ContentBlock{llm.TextBlock("done")}},
	}
	if _, _, applied := g.compact("goal", messages); applied {
		t.Fatal("compaction was applied to a transcript with nothing to drop")
	}
	if _, _, applied := g.compact("goal", nil); applied {
		t.Fatal("compaction was applied to an empty transcript")
	}
}

func TestRepeatedCompactionPreservesPriorSummary(t *testing.T) {
	t.Parallel()
	g := testGovernance(4000, 80, 100)
	firstRun := []llm.Message{
		llm.TextMessage(llm.RoleUser, "implement feature"),
		{Role: llm.RoleAssistant, Blocks: []llm.ContentBlock{
			llm.TextBlock("updated feature implementation"),
			llm.ToolCallBlock(llm.ToolCall{ID: "w1", Name: ToolWrite, Arguments: json.RawMessage(`{"path":"src/feature.go"}`)}),
		}},
		llm.ToolResultMessage(llm.ToolResult{CallID: "w1", Content: "wrote src/feature.go"}),
		{Role: llm.RoleAssistant, Blocks: []llm.ContentBlock{llm.TextBlock("first tail " + strings.Repeat("x", 400))}},
	}
	compacted1, stats1, applied := g.compact("implement feature", firstRun)
	if !applied {
		t.Fatal("first compaction was not applied")
	}
	if !strings.Contains(strings.Join(stats1.Summary.ModifiedFiles, ","), "src/feature.go") {
		t.Fatalf("first summary missing src/feature.go: %+v", stats1.Summary)
	}

	secondRun := append(compacted1,
		llm.Message{Role: llm.RoleAssistant, Blocks: []llm.ContentBlock{llm.TextBlock("checked formatting " + strings.Repeat("y", 400))}},
		llm.Message{Role: llm.RoleAssistant, Blocks: []llm.ContentBlock{llm.TextBlock("final tail " + strings.Repeat("z", 400))}},
	)
	_, stats2, applied := g.compact("implement feature", secondRun)
	if !applied {
		t.Fatal("second compaction was not applied")
	}
	if !strings.Contains(strings.Join(stats2.Summary.ModifiedFiles, ","), "src/feature.go") {
		t.Fatalf("second summary dropped src/feature.go: %+v", stats2.Summary)
	}
	if !strings.Contains(strings.Join(stats2.Summary.Findings, " | "), "updated feature implementation") {
		t.Fatalf("second summary dropped prior findings: %+v", stats2.Summary)
	}
}

func TestRepeatedCompactionDeduplicatesVerificationAndKeepsAllPriorFindings(t *testing.T) {
	t.Parallel()
	prior := Summary{
		Goal:          "ship fix",
		ModifiedFiles: []string{"src/a.go"},
		Findings: []string{
			"f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8",
		},
		VerificationSteps: []string{
			describeVerificationStep("go test ./...", 1),
		},
	}
	dropped := []llm.Message{
		llm.TextMessage(llm.RoleUser, prior.Render()),
		{Role: llm.RoleAssistant, Blocks: []llm.ContentBlock{
			llm.ToolCallBlock(llm.ToolCall{ID: "p1", Name: ToolRunPreset, Arguments: json.RawMessage(`{"args":["go","test","./..."]}`)}),
		}},
		llm.ToolResultMessage(llm.ToolResult{CallID: "p1", Content: "command: go test ./...\nexit code: 0\n"}),
	}
	got := summarize("ship fix", dropped)
	if len(got.Findings) != 8 {
		t.Fatalf("findings count = %d (%v), want all 8 carried forward", len(got.Findings), got.Findings)
	}
	if len(got.VerificationSteps) != 1 || !strings.Contains(got.VerificationSteps[0], "exited 0") {
		t.Fatalf("verification steps = %v, want single updated exited 0 entry", got.VerificationSteps)
	}
}

func TestLoopPrunesAt65PercentAndEmitsAnEvent(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "a.txt", strings.Repeat("a", 4000)+"\n")
	env.writeFile(t, "b.txt", strings.Repeat("b", 4000)+"\n")
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c1", ToolRead, map[string]any{"path": "a.txt"})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c2", ToolRead, map[string]any{"path": "b.txt"})}, stopReason: "tool_use"},
		scriptedTurn{text: "done", stopReason: "end_turn"},
	)
	events := &recordingEventSink{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Events = events
	cfg.Context = ContextConfig{MaxTailTokens: 300, MinPruneReclaimTokens: 100}
	cfg.Context.MaxTokens = windowFor(t, cfg, 2050, 70)
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	if counters := session.Counters(); counters.Prunes != 1 || counters.PrunedOutputs != 1 {
		t.Fatalf("counters = %+v, want one prune of one output", counters)
	}
	if counters := session.Counters(); counters.Compactions != 0 {
		t.Fatalf("Compactions = %d, want 0: 65 percent must prune, not compact", counters.Compactions)
	}
	if outcome.Telemetry.CompactionCount != 0 {
		t.Fatalf("telemetry CompactionCount = %d, want 0", outcome.Telemetry.CompactionCount)
	}
	if events.Count(EventRunPruned) != 1 {
		t.Fatalf("prune events = %d, want 1", events.Count(EventRunPruned))
	}
	if events.Count(EventRunCompacted) != 0 {
		t.Fatal("a prune-only run emitted a compaction event")
	}

	pruned := 0
	for _, message := range session.Messages() {
		for _, block := range message.Blocks {
			if block.Kind == llm.BlockToolResult && strings.HasPrefix(block.ToolResult.Content, "[tool output pruned") {
				pruned++
			}
		}
	}
	if pruned != 1 {
		t.Fatalf("pruned tool results in the transcript = %d, want 1", pruned)
	}

	requests := client.Requests()
	if len(requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(requests))
	}
	third := requests[2].Messages
	sawPlaceholder := false
	for _, message := range third {
		for _, block := range message.Blocks {
			if block.Kind == llm.BlockToolResult && strings.HasPrefix(block.ToolResult.Content, "[tool output pruned") {
				sawPlaceholder = true
			}
		}
	}
	if !sawPlaceholder {
		t.Fatal("the pruned transcript was not sent to the model")
	}
	if !containsResultText(third, strings.Repeat("b", 4000)) {
		t.Fatal("pruning dropped the protected tail output")
	}
}

func TestLoopSkipsPruningBelowTheReclaimMinimum(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "a.txt", strings.Repeat("a", 4000)+"\n")
	env.writeFile(t, "b.txt", strings.Repeat("b", 4000)+"\n")
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c1", ToolRead, map[string]any{"path": "a.txt"})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c2", ToolRead, map[string]any{"path": "b.txt"})}, stopReason: "tool_use"},
		scriptedTurn{text: "done", stopReason: "end_turn"},
	)
	events := &recordingEventSink{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Events = events
	cfg.Context = ContextConfig{MaxTailTokens: 300, MinPruneReclaimTokens: 100000}
	cfg.Context.MaxTokens = windowFor(t, cfg, 2050, 70)
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q", outcome.StopReason, StopCompleted)
	}
	if counters := session.Counters(); counters.Prunes != 0 || counters.PrunedOutputs != 0 {
		t.Fatalf("counters = %+v, want no prune below the reclaim minimum", counters)
	}
	if events.Count(EventRunPruned) != 0 {
		t.Fatalf("prune events = %d, want 0", events.Count(EventRunPruned))
	}
	if !containsResultText(requestsOf(client)[2].Messages, "1\taaaa") {
		t.Fatal("the transcript was rewritten although pruning was skipped")
	}
}

func TestLoopCompactsAt80Percent(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "a.txt", strings.Repeat("a", 4000)+"\n")
	env.writeFile(t, "b.txt", strings.Repeat("b", 4000)+"\n")
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c1", ToolRead, map[string]any{"path": "a.txt"})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c2", ToolRead, map[string]any{"path": "b.txt"})}, stopReason: "tool_use"},
		scriptedTurn{text: "done", stopReason: "end_turn"},
	)
	events := &recordingEventSink{}
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Events = events
	cfg.Context = ContextConfig{MaxTailTokens: 300, MinPruneReclaimTokens: 100}
	cfg.Context.MaxTokens = windowFor(t, cfg, 2050, 85)
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	if outcome.Telemetry.CompactionCount != 1 {
		t.Fatalf("telemetry CompactionCount = %d, want 1", outcome.Telemetry.CompactionCount)
	}
	if events.Count(EventRunCompacted) != 1 {
		t.Fatalf("compaction events = %d, want 1", events.Count(EventRunCompacted))
	}
	if events.Count(EventRunPruned) != 0 {
		t.Fatal("the 80 percent path pruned instead of compacting")
	}

	messages := session.Messages()
	// The summary, the kept tail and the final assistant answer of the run.
	if len(messages) != 4 {
		t.Fatalf("compacted transcript holds %d messages, want the summary, the kept tail and the final answer", len(messages))
	}
	if messages[0].Role != llm.RoleUser {
		t.Fatalf("compacted transcript opens with %q, want a user summary", messages[0].Role)
	}
	summary := messages[0].Blocks[0].Text
	for _, want := range []string{"[context compaction summary", "add the feature", "Modified files", "Remaining verification steps"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary is missing %q:\n%s", want, summary)
		}
	}
	if messages[1].Role != llm.RoleAssistant {
		t.Fatalf("the kept tail opens with %q, want an assistant message", messages[1].Role)
	}
	if !containsResultText(messages, strings.Repeat("b", 4000)) {
		t.Fatal("compaction dropped the newest tool result instead of keeping the tail")
	}
	if got := session.ContextThreshold(); got.CompactionCount != 1 {
		t.Fatalf("ContextThreshold().CompactionCount = %d, want 1", got.CompactionCount)
	}
	if !containsResultText(requestsOf(client)[2].Messages, "[context compaction summary") {
		t.Fatal("the compacted transcript was not sent to the model")
	}
}

func TestLoopCompactionSummaryKeepsModifiedFiles(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	env.writeFile(t, "a.txt", strings.Repeat("a", 4000)+"\n")
	env.writeFile(t, "b.txt", strings.Repeat("b", 4000)+"\n")
	client := newScriptedClient(
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c0", ToolWrite, map[string]any{"path": "src/feature.go", "content": "package feature\n"})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c1", ToolRead, map[string]any{"path": "a.txt"})}, stopReason: "tool_use"},
		scriptedTurn{calls: []llm.ToolCall{toolCall(t, "c2", ToolRead, map[string]any{"path": "b.txt"})}, stopReason: "tool_use"},
		scriptedTurn{text: "done", stopReason: "end_turn"},
	)
	cfg := env.config(t, protocol.RoleWorker, client)
	cfg.Context = ContextConfig{MaxTailTokens: 300, MinPruneReclaimTokens: 100}
	cfg.Context.MaxTokens = windowFor(t, cfg, 2050, 85)
	session := newSession(t, cfg)

	outcome, err := session.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.StopReason != StopCompleted {
		t.Fatalf("StopReason = %q, want %q (%s)", outcome.StopReason, StopCompleted, outcome.StopDetail)
	}
	if outcome.Telemetry.CompactionCount != 1 {
		t.Fatalf("telemetry CompactionCount = %d, want 1", outcome.Telemetry.CompactionCount)
	}
	messages := session.Messages()
	if !strings.Contains(messages[0].Blocks[0].Text, "src/feature.go") {
		t.Fatalf("compaction summary lost the modified file:\n%s", messages[0].Blocks[0].Text)
	}
	if !containsFragment(outcome.ModifiedFiles, "src/feature.go") {
		t.Fatalf("ModifiedFiles = %v", outcome.ModifiedFiles)
	}
}

// containsResultText reports whether any tool result of messages contains want.
func containsResultText(messages []llm.Message, want string) bool {
	for _, message := range messages {
		for _, block := range message.Blocks {
			if block.Kind == llm.BlockToolResult && block.ToolResult != nil &&
				strings.Contains(block.ToolResult.Content, want) {
				return true
			}
			if block.Kind == llm.BlockText && strings.Contains(block.Text, want) {
				return true
			}
		}
	}
	return false
}

// requestsOf returns the requests a scripted client received.
func requestsOf(client *scriptedClient) []llm.StreamRequest {
	return client.Requests()
}
