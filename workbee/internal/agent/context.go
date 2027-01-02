package agent

import (
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// Context governance granularity.
const (
	// messageOverheadTokens approximates the per message framing cost of a chat
	// transcript.
	messageOverheadTokens int64 = 4
	// toolOverheadTokens approximates the framing cost of one tool definition.
	toolOverheadTokens int64 = 8
	// minPruneCandidateBytes is the smallest tool output worth replacing. Tiny
	// outputs gain nothing and would churn the transcript.
	minPruneCandidateBytes = 512
)

// governance applies the context window policy to a session. It owns the
// 65 percent prune threshold and the 80 percent compaction threshold described
// by protocol.ContextThreshold.
type governance struct {
	cfg         ContextConfig
	calibration *tokenCalibration
}

// newGovernance builds the governance policy for a normalized context config.
func newGovernance(cfg ContextConfig) *governance {
	return &governance{cfg: cfg, calibration: newTokenCalibration()}
}

// tokenize estimates the tokens of one text with the configured tokenizer.
func (g *governance) tokenize(text string) int64 {
	if g.cfg.Tokenizer == nil {
		return EstimateTokens(text)
	}
	tokens := g.cfg.Tokenizer(text)
	if tokens < 0 {
		return 0
	}
	return tokens
}

// messageTokens estimates the tokens one transcript message occupies.
func (g *governance) messageTokens(msg llm.Message) int64 {
	total := messageOverheadTokens
	for _, block := range msg.Blocks {
		switch block.Kind {
		case llm.BlockToolCall:
			if block.ToolCall != nil {
				total += g.tokenize(block.ToolCall.Name) + g.tokenize(string(block.ToolCall.Arguments))
			}
		case llm.BlockToolResult:
			if block.ToolResult != nil {
				total += g.tokenize(block.ToolResult.Content)
			}
		default:
			total += g.tokenize(block.Text)
		}
	}
	return total
}

// transcriptTokens is the uncalibrated estimate of a whole transcript.
func (g *governance) transcriptTokens(messages []llm.Message) int64 {
	total := int64(0)
	for _, msg := range messages {
		total += g.messageTokens(msg)
	}
	return total
}

// threshold reports the context usage of used tokens.
func (g *governance) threshold(used int64) protocol.ContextThreshold {
	percent := 0.0
	if g.cfg.MaxTokens > 0 {
		percent = float64(used) / float64(g.cfg.MaxTokens) * 100
	}
	return protocol.ContextThreshold{
		UsedTokens:              used,
		MaxTokens:               g.cfg.MaxTokens,
		Percent:                 percent,
		PruneThresholdPercent:   g.cfg.PruneThresholdPercent,
		CompactThresholdPercent: g.cfg.CompactThresholdPercent,
	}.Normalize()
}

// governanceAction is the action the policy selected for a transcript.
type governanceAction int

// Governance actions, ordered by severity.
const (
	// actionNone keeps the transcript untouched.
	actionNone governanceAction = iota
	// actionPrune rewrites old tool outputs in one batch.
	actionPrune
	// actionCompact replaces the old transcript with a structured summary.
	actionCompact
)

// governanceDecision is the policy outcome for one transcript measurement.
type governanceDecision struct {
	// Action is the chosen governance action.
	Action governanceAction
	// Threshold describes the measured usage.
	Threshold protocol.ContextThreshold
}

// decide selects the governance action for used tokens.
func (g *governance) decide(used int64) governanceDecision {
	threshold := g.threshold(used)
	switch {
	case threshold.Percent >= g.cfg.CompactThresholdPercent:
		return governanceDecision{Action: actionCompact, Threshold: threshold}
	case threshold.Percent >= g.cfg.PruneThresholdPercent:
		return governanceDecision{Action: actionPrune, Threshold: threshold}
	default:
		return governanceDecision{Action: actionNone, Threshold: threshold}
	}
}

// tailStart returns the index of the first message of the protected tail. The
// tail keeps roughly MaxTailTokens of the newest transcript untouched.
func (g *governance) tailStart(messages []llm.Message) int {
	total := int64(0)
	for i := len(messages) - 1; i >= 0; i-- {
		total += g.messageTokens(messages[i])
		if g.calibration.apply(total) >= g.cfg.MaxTailTokens {
			return i
		}
	}
	return 0
}

// prunePlaceholder renders the stand in that replaces one pruned tool output.
func prunePlaceholder(elidedBytes int) string {
	return fmt.Sprintf(
		"[tool output pruned to protect the context window: %d bytes elided. Re-run the tool if the output is needed again.]",
		elidedBytes,
	)
}

// pruneStats reports what one batched prune did.
type pruneStats struct {
	// Pruned is how many tool outputs were replaced.
	Pruned int
	// ReclaimTokens is the batch reclaim in tokens.
	ReclaimTokens int64
	// TailTokens is the size of the protected tail.
	TailTokens int64
	// Skipped reports that the batch was not worth pruning.
	Skipped bool
	// Reason explains a skipped prune.
	Reason string
}

// prune replaces old tool outputs in one batch with a short placeholder.
//
// It prunes the whole eligible batch or nothing: rewriting a little on every
// turn would invalidate the provider prompt cache each time, which costs more
// than the few tokens it saves. A batch is only applied when it reclaims at
// least MinPruneReclaimTokens.
func (g *governance) prune(messages []llm.Message) ([]llm.Message, pruneStats) {
	start := g.tailStart(messages)
	stats := pruneStats{TailTokens: g.calibration.apply(g.transcriptTokens(messages[start:]))}
	if start == 0 {
		stats.Skipped = true
		stats.Reason = "transcript fits inside the protected tail"
		return messages, stats
	}

	var reclaim int64
	for i := 0; i < start; i++ {
		for _, block := range messages[i].Blocks {
			if !prunableResult(block) {
				continue
			}
			content := block.ToolResult.Content
			placeholder := prunePlaceholder(len(content))
			reclaim += g.tokenize(content) - g.tokenize(placeholder)
		}
	}
	reclaim = g.calibration.apply(reclaim)
	stats.ReclaimTokens = reclaim
	if reclaim < g.cfg.MinPruneReclaimTokens {
		stats.Skipped = true
		stats.Reason = fmt.Sprintf("batch reclaim %d tokens is below the %d token minimum",
			reclaim, g.cfg.MinPruneReclaimTokens)
		return messages, stats
	}

	pruned := copyMessages(messages)
	for i := 0; i < start; i++ {
		for j, block := range pruned[i].Blocks {
			if !prunableResult(block) {
				continue
			}
			content := block.ToolResult.Content
			pruned[i].Blocks[j].ToolResult.Content = prunePlaceholder(len(content))
			stats.Pruned++
		}
	}
	return pruned, stats
}

// prunableResult reports whether a block is a tool result large enough to be
// worth replacing.
func prunableResult(block llm.ContentBlock) bool {
	if block.Kind != llm.BlockToolResult || block.ToolResult == nil {
		return false
	}
	if strings.HasPrefix(block.ToolResult.Content, "[tool output pruned") {
		return false
	}
	return len(block.ToolResult.Content) >= minPruneCandidateBytes
}

// compactionStats reports what one compaction did.
type compactionStats struct {
	// Summary is the structured summary that replaced the dropped transcript.
	Summary Summary
	// DroppedMessages is how many messages were replaced.
	DroppedMessages int
	// KeptMessages is how many messages survived the compaction.
	KeptMessages int
}

// compact replaces the old transcript with a structured summary and keeps the
// newest tail. The tail always starts at an assistant message so a tool call is
// never separated from its results.
func (g *governance) compact(goal string, messages []llm.Message) ([]llm.Message, compactionStats, bool) {
	if len(messages) == 0 {
		return messages, compactionStats{}, false
	}
	start := g.tailStart(messages)
	if start == 0 {
		// Nothing older than the protected tail exists, so compaction would only
		// replace the summary-worthy head it has not produced yet.
		return messages, compactionStats{}, false
	}
	for start < len(messages) && messages[start].Role != llm.RoleAssistant {
		start++
	}
	if start >= len(messages) {
		start = -1
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].Role == llm.RoleAssistant {
				start = i
				break
			}
		}
	}
	if start <= 0 {
		// Nothing older than the kept tail exists, or the transcript holds no
		// assistant turn to keep: compaction would lose the whole conversation.
		return messages, compactionStats{}, false
	}

	summary := summarize(goal, messages[:start])
	kept := copyMessages(messages[start:])
	compacted := make([]llm.Message, 0, len(kept)+1)
	compacted = append(compacted, llm.TextMessage(llm.RoleUser, summary.Render()))
	compacted = append(compacted, kept...)
	return compacted, compactionStats{
		Summary:         summary,
		DroppedMessages: start,
		KeptMessages:    len(kept),
	}, true
}
