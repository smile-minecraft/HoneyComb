package agent

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

// Compaction summary limits.
const (
	// summaryLineBytes caps one summary line so a single huge output cannot
	// dominate the summary.
	summaryLineBytes = 240
	// summaryFindingLimit caps the key findings kept by a summary.
	summaryFindingLimit = 4
	// summaryStepLimit caps the verification steps kept by a summary.
	summaryStepLimit = 6
)

// Summary is the structured transcript summary produced by context compaction.
// It keeps what the rest of the run needs: the goal, the files the run changed,
// the key findings and the verification steps that are still open.
type Summary struct {
	// Goal is the task statement of the run.
	Goal string
	// ModifiedFiles lists the workspace paths the run changed.
	ModifiedFiles []string
	// Findings lists the newest assistant statements and tool failures.
	Findings []string
	// VerificationSteps lists the verification commands and their last outcome.
	VerificationSteps []string
}

const (
	// summaryHeader marks a rendered compaction summary so subsequent
	// compactions can carry its state forward.
	summaryHeader = "[context compaction summary: the older transcript was replaced by this summary]"
	// defaultVerificationStep is emitted when no preset verification command
	// has been recorded yet.
	defaultVerificationStep = "re-run the scope verification commands, then re-read every changed file"
)

// Render renders s as a stable text block that replaces the dropped transcript.
func (s Summary) Render() string {
	var out strings.Builder
	out.WriteString(summaryHeader)
	out.WriteString("\n\n")
	out.WriteString("Goal:\n")
	if goal := strings.TrimSpace(s.Goal); goal != "" {
		out.WriteString(goal)
		out.WriteString("\n")
	} else {
		out.WriteString("(not recorded)\n")
	}
	out.WriteString("\nModified files:\n")
	writeSummaryBullets(&out, s.ModifiedFiles)
	out.WriteString("\nKey findings:\n")
	writeSummaryBullets(&out, s.Findings)
	out.WriteString("\nRemaining verification steps:\n")
	writeSummaryBullets(&out, s.VerificationSteps)
	return out.String()
}

// parseSummary reads back a rendered Summary block so repeated compactions
// retain modified files, findings, and verification steps from earlier drops.
func parseSummary(text string) (Summary, bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, summaryHeader) {
		return Summary{}, false
	}
	var (
		parsed  Summary
		section string
	)
	for _, rawLine := range strings.Split(trimmed[len(summaryHeader):], "\n") {
		line := strings.TrimSpace(rawLine)
		switch line {
		case "":
			continue
		case "Goal:":
			section = "goal"
			continue
		case "Modified files:":
			section = "files"
			continue
		case "Key findings:":
			section = "findings"
			continue
		case "Remaining verification steps:":
			section = "steps"
			continue
		}
		switch section {
		case "goal":
			if line != "(not recorded)" && parsed.Goal == "" {
				parsed.Goal = line
			}
		case "files":
			if item, ok := parseSummaryBullet(line); ok {
				parsed.ModifiedFiles = appendUnique(parsed.ModifiedFiles, item)
			}
		case "findings":
			if item, ok := parseSummaryBullet(line); ok {
				parsed.Findings = appendUnique(parsed.Findings, item)
			}
		case "steps":
			if item, ok := parseSummaryBullet(line); ok {
				parsed.VerificationSteps = appendUnique(parsed.VerificationSteps, item)
			}
		}
	}
	return parsed, true
}

func parseSummaryBullet(line string) (string, bool) {
	if !strings.HasPrefix(line, "- ") {
		return "", false
	}
	item := strings.TrimSpace(strings.TrimPrefix(line, "- "))
	if item == "" || item == "(none)" {
		return "", false
	}
	return item, true
}

// writeSummaryBullets writes list items, or an explicit empty marker.
func writeSummaryBullets(out *strings.Builder, items []string) {
	if len(items) == 0 {
		out.WriteString("- (none)\n")
		return
	}
	for _, item := range items {
		out.WriteString("- ")
		out.WriteString(item)
		out.WriteString("\n")
	}
}

// summarize derives a structured summary from the transcript that compaction
// drops. It is deterministic and never calls the model, so compaction cannot
// fail or amplify cost.
func summarize(goal string, dropped []llm.Message) Summary {
	summary := Summary{Goal: strings.TrimSpace(goal)}
	calls := make(map[string]llm.ToolCall)
	var (
		carriedFindings []string
		statements      []string
		failures        []string
		steps           []string
		stepIndex       = make(map[string]int)
	)

	for _, msg := range dropped {
		for _, block := range msg.Blocks {
			switch block.Kind {
			case llm.BlockToolCall:
				if block.ToolCall != nil {
					calls[block.ToolCall.ID] = *block.ToolCall
				}
			case llm.BlockText:
				if msg.Role == llm.RoleUser {
					if prior, ok := parseSummary(block.Text); ok {
						if summary.Goal == "" {
							summary.Goal = prior.Goal
						}
						for _, file := range prior.ModifiedFiles {
							summary.ModifiedFiles = appendUnique(summary.ModifiedFiles, file)
						}
						for _, finding := range prior.Findings {
							carriedFindings = appendUnique(carriedFindings, finding)
						}
						for _, step := range prior.VerificationSteps {
							if step == defaultVerificationStep {
								continue
							}
							if cmd, ok := parseVerificationStepCommand(step); ok {
								if index, seen := stepIndex[cmd]; seen {
									steps[index] = step
								} else {
									stepIndex[cmd] = len(steps)
									steps = append(steps, step)
								}
							} else {
								steps = appendUnique(steps, step)
							}
						}
					}
					continue
				}
				if msg.Role != llm.RoleAssistant {
					continue
				}
				if text := oneLine(block.Text, summaryLineBytes); text != "" {
					statements = append(statements, text)
				}
			case llm.BlockToolResult:
				if block.ToolResult == nil {
					continue
				}
				call, ok := calls[block.ToolResult.CallID]
				if !ok {
					continue
				}
				if path := toolPath(call.Arguments); path != "" &&
					(call.Name == ToolWrite || call.Name == ToolEdit || call.Name == ToolDelete) {
					summary.ModifiedFiles = appendUnique(summary.ModifiedFiles, path)
				}
				if call.Name == ToolRunPreset {
					command, exit, parsed := parsePresetOutcome(block.ToolResult.Content)
					if parsed {
						step := describeVerificationStep(command, exit)
						if index, seen := stepIndex[command]; seen {
							steps[index] = step
						} else {
							stepIndex[command] = len(steps)
							steps = append(steps, step)
						}
					}
				}
				if block.ToolResult.IsError {
					text := oneLine(block.ToolResult.Content, summaryLineBytes)
					if text != "" {
						failures = append(failures, "tool "+call.Name+" failed: "+text)
					}
				}
			}
		}
	}

	// Preserve prior summary findings, then append the newest statements and failures.
	for _, finding := range carriedFindings {
		summary.Findings = appendUnique(summary.Findings, finding)
	}
	for _, finding := range lastItems(statements, summaryFindingLimit) {
		summary.Findings = appendUnique(summary.Findings, finding)
	}
	for _, finding := range lastItems(failures, summaryFindingLimit) {
		summary.Findings = appendUnique(summary.Findings, finding)
	}
	summary.VerificationSteps = lastItems(steps, summaryStepLimit)
	if len(summary.VerificationSteps) == 0 {
		summary.VerificationSteps = []string{
			defaultVerificationStep,
		}
	}
	return summary
}

// parseVerificationStepCommand extracts the command key from a line produced
// by describeVerificationStep so re-running the same command overwrites its
// previous outcome across compactions.
func parseVerificationStepCommand(step string) (string, bool) {
	first := strings.IndexByte(step, '`')
	last := strings.LastIndexByte(step, '`')
	if first < 0 || last <= first {
		return "", false
	}
	cmd := strings.TrimSpace(step[first+1 : last])
	if cmd == "" {
		return "", false
	}
	return cmd, true
}

// describeVerificationStep renders one verification command with its outcome.
func describeVerificationStep(command string, exitCode int) string {
	if exitCode == 0 {
		return "confirm `" + command + "` still passes (last attempt exited 0)"
	}
	return "re-run `" + command + "` and fix the failure (last attempt exited " +
		strconv.Itoa(exitCode) + ")"
}

// parsePresetOutcome reads the command and exit code lines of a runPreset
// result. The second return value is false when the content is not a preset
// result at all.
func parsePresetOutcome(content string) (command string, exitCode int, ok bool) {
	sawExit := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if value, found := strings.CutPrefix(trimmed, "command: "); found {
			command = strings.TrimSpace(value)
		}
		if value, found := strings.CutPrefix(trimmed, "exit code: "); found {
			parsed, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				continue
			}
			exitCode = parsed
			sawExit = true
		}
	}
	if command == "" || !sawExit {
		return "", 0, false
	}
	return command, exitCode, true
}

// toolPath reads the path argument of a filesystem tool call.
func toolPath(args json.RawMessage) string {
	if len(args) == 0 {
		return ""
	}
	var payload struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Path)
}

// oneLine collapses whitespace and truncates text for a summary line.
func oneLine(text string, limit int) string {
	collapsed := strings.Join(strings.Fields(text), " ")
	if len(collapsed) <= limit {
		return collapsed
	}
	return strings.TrimSpace(collapsed[:limit]) + "..."
}

// appendUnique appends value when it is not already present.
func appendUnique(items []string, value string) []string {
	for _, item := range items {
		if item == value {
			return items
		}
	}
	return append(items, value)
}

// lastItems returns the newest limit items, keeping their original order.
func lastItems(items []string, limit int) []string {
	if limit <= 0 || len(items) <= limit {
		return append([]string(nil), items...)
	}
	return append([]string(nil), items[len(items)-limit:]...)
}
