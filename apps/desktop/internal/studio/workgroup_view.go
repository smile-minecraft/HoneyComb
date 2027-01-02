package studio

import (
	"encoding/json"
	"fmt"
	pathpkg "path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Work group layout metrics.
const (
	// workgroupStepIndent keeps the steps of a work group indented under its
	// summary header.
	workgroupStepIndent = 18
	// workgroupSummaryMinSteps is the point where a list of steps is long
	// enough that naming what the turn did saves the reader a scan.
	workgroupSummaryMinSteps = 4
	// workgroupScrollThreshold and workgroupScrollHeight bound a long activity
	// log so the latest work stays in view without scrolling the transcript.
	workgroupScrollThreshold   = 12
	workgroupScrollHeight      = 320
	workgroupRowHeight         = 22
	workgroupInputMaxHeight    = 180
	workgroupOutputMaxHeight   = 220
	workgroupDiffMaxHeight     = 260
	workgroupThinkingMaxHeight = 220
	workgroupThinkingPreview   = 120
	workgroupDiffMaxLines      = 400
)

// conversationGroupView renders a collapsible turn work group: the capsule that
// names how long the turn worked, and, while it is open, the steps and the
// subagent result cards inside it.
func (m *Model) conversationGroupView(group protocol.TurnWorkGroup) {
	groupID := group.ID
	statusToken := conversationGroupToken(group.Status)
	// named is what the capsule says before translation, so the group's title is
	// compared with the words the capsule shows in any language.
	named := stage.CapsuleLabel(group)
	label := m.t(named)
	ui.Column().Label(m.t("Work group")+" "+groupID).Style(s.Width(s.Fill), s.Gap(6), s.Padding(0, 0, 0, conversationGutter)).Children(func() {
		capsule := asButton(ui.Row()).Expanded(!group.Collapsed).Label(label).Style(
			s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.MinHeight(30), s.Padding(3, 12), s.Gap(conversationStepGap),
			s.Align(s.Center), s.Radius(cornerPill), s.Background(m.tok("bgSurface")), s.Cursor(s.CursorPointer),
			jellyButtonMotion(),
		).OnClick(func() {
			m.act(func() error {
				m.shell.Stage().Conversation().ToggleGroup(groupID)
				return nil
			})
		})
		m.hoverFill(capsule, 15)
		capsule.Children(func() {
			chevron := "chevron-right"
			if !group.Collapsed {
				chevron = "chevron-down"
			}
			m.iconView(chevron, conversationStepIcon, "textMuted")
			ui.Text(label).Style(
				m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok(statusToken))),
			)
			if len(group.Steps) > 1 {
				ui.Text(m.tf("%d steps", len(group.Steps))).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			}
			if group.Title != "" && group.Title != named {
				ui.Text(group.Title).Style(m.metaText(), s.SingleLine(true), s.MinWidth(0), s.TextColor(m.tok("textMuted"))).TooltipTruncated()
			}
		})
		if group.Collapsed {
			return
		}
		if len(group.Steps) > 0 || len(group.SubagentResults) > 0 {
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(m.tok("borderHairline")))
		}
		m.activityLog(groupID, group.Steps)
		for _, result := range group.SubagentResults {
			m.conversationResultCard(result)
		}
	})
}

// activityLog renders the steps of one work group as a T3 Code-style activity
// list: a summary header for long turns, indented rows with muted icons, and a
// bounded scroll area once the list grows past a screenful.
func (m *Model) activityLog(groupID string, steps []protocol.TurnWorkStep) {
	if len(steps) == 0 {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(0, 0, 11, 0)).Children(func() {
		if len(steps) >= workgroupSummaryMinSteps {
			if summary := m.workgroupActivitySummary(steps); summary != "" {
				m.activitySummaryRow(summary, workgroupActivityIcon(steps))
			}
		}
		rows := func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(0, 0, 0, workgroupStepIndent)).Children(func() {
				for i, step := range steps {
					m.activityRow(groupID, i, step)
				}
			})
		}
		if len(steps) <= workgroupScrollThreshold {
			rows()
			return
		}
		ui.ScrollView().FollowEnd().Label("Activity history").Style(
			s.Width(s.Fill), s.MaxHeight(workgroupScrollHeight),
		).Children(rows)
	})
}

// activitySummaryRow names what a long list of steps did in one muted line.
func (m *Model) activitySummaryRow(summary, icon string) {
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(workgroupRowHeight), s.Gap(conversationStepGap), s.Align(s.Center)).Children(func() {
		m.iconView(icon, conversationStepIcon, "textMuted")
		ui.Text(summary).Style(
			m.uiText(11, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok("textMuted"))),
			s.MinWidth(0), s.Shrink(1),
		).TooltipTruncated()
	})
}

// workgroupStepKey returns the stable expansion key of one step inside a work
// group.
func workgroupStepKey(groupID string, index int, step protocol.TurnWorkStep) string {
	if id := strings.TrimSpace(step.ID); id != "" {
		return groupID + "/" + id
	}
	return fmt.Sprintf("%s/#%d", groupID, index)
}

// stepHasExpandableDetails reports whether a step carries structured Input,
// Output, or Diff payloads that can be expanded inline.
func stepHasExpandableDetails(step protocol.TurnWorkStep) bool {
	return strings.TrimSpace(step.Input) != "" ||
		strings.TrimSpace(step.Output) != "" ||
		strings.TrimSpace(step.Diff) != ""
}

// stepDeckPath converts a step's FilePath into a clean project-relative path
// suitable for openProjectFileInDeck. Paths outside the project root (such as
// absolute paths outside root, sibling directories sharing a prefix, or "../"
// escapes) return "" so Deck never opens the wrong file.
func stepDeckPath(filePath, root string) string {
	raw := strings.TrimSpace(filePath)
	if raw == "" || strings.ContainsAny(raw, "\r\n\t") {
		return ""
	}
	slash := strings.ReplaceAll(raw, `\`, "/")
	// A session worktree checkout path explicitly maps into the project tree.
	if loc := sessionPath.FindStringIndex(slash); loc != nil && loc[0] == 0 {
		slash = slash[loc[1]:]
	} else if isAbsSlashPath(slash) {
		cleanRoot := pathpkg.Clean(strings.ReplaceAll(strings.TrimSpace(root), `\`, "/"))
		if cleanRoot == "" || cleanRoot == "." || !isAbsSlashPath(cleanRoot) {
			return ""
		}
		cleanPath := pathpkg.Clean(slash)
		prefix := strings.TrimRight(cleanRoot, "/") + "/"
		if !strings.HasPrefix(cleanPath, prefix) {
			return ""
		}
		slash = cleanPath[len(prefix):]
	}
	cleaned := pathpkg.Clean(slash)
	if cleaned == "" || cleaned == "." || cleaned == ".." ||
		strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") || isAbsSlashPath(cleaned) {
		return ""
	}
	return cleaned
}

func isAbsSlashPath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && p[2] == '/'
}

// stepThinkingText extracts the full thinking text while preserving line breaks
// and stripping workspace/worktree path prefixes.
func stepThinkingText(step protocol.TurnWorkStep, root string) string {
	raw := strings.TrimSpace(step.Detail)
	if raw == "" {
		raw = strings.TrimSpace(step.Output)
	}
	if raw == "" {
		label := strings.TrimSpace(step.Label)
		if !strings.EqualFold(label, "Thinking") && !strings.EqualFold(label, "Reasoning") {
			raw = label
		}
	}
	if raw == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for i, line := range lines {
		lines[i] = cleanActivityPath(line, root)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// isLongThinking reports whether a thought should collapse behind a toggle
// rather than expanding inline by default.
func isLongThinking(thought string) bool {
	return strings.Contains(thought, "\n") || utf8.RuneCountInString(thought) > workgroupThinkingPreview
}

// thinkingPreview returns a bounded first-line preview for a collapsed long
// thinking block.
func thinkingPreview(thought string) string {
	firstLine, _, hasMoreLines := strings.Cut(thought, "\n")
	firstLine = strings.TrimSpace(firstLine)
	runes := []rune(firstLine)
	if len(runes) > workgroupThinkingPreview {
		return strings.TrimSpace(string(runes[:workgroupThinkingPreview])) + "..."
	}
	if hasMoreLines {
		return firstLine + "..."
	}
	return firstLine
}

// activityRow draws one step: thinking blocks render with a distinct visual
// treatment, and tool steps with Input/Output/Diff are clickable to expand or
// collapse their structured viewer.
func (m *Model) activityRow(groupID string, index int, step protocol.TurnWorkStep) {
	key := workgroupStepKey(groupID, index, step)
	if isThinkingStep(step) {
		m.activityThinkingRow(key, step)
		return
	}
	m.activityToolRow(key, step)
}

// activityThinkingRow renders a Thinking/Reasoning step visually distinct from
// tool calls so long thoughts are never silently truncated into half a line.
func (m *Model) activityThinkingRow(key string, step protocol.TurnWorkStep) {
	thought := stepThinkingText(step, m.Root())
	collapsible := isLongThinking(thought) || stepHasExpandableDetails(step)
	expanded := collapsible && m.stream.isStepExpanded(key)
	toggle := func() {
		m.stream.toggleStepExpanded(key)
		m.refresh()
	}

	ui.Row().Style(
		s.Width(s.Fill), s.Radius(8), s.Background(m.tok("bgSurface")),
		s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")), s.Overflow(s.Clip),
	).Children(func() {
		ui.Box().Style(s.Width(3), s.Height(s.Fill), s.NoShrink(true), s.Background(func() s.Color {
			return m.pal.Get().Bot.Alpha(0.45)
		}))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Padding(6, 10)).Children(func() {
			headerContent := func() {
				if collapsible {
					chevron := "chevron-right"
					if expanded {
						chevron = "chevron-down"
					}
					m.iconView(chevron, 12, "textMuted")
				}
				m.iconView("inspect", conversationStepIcon, conversationStepToken(step.Status))
				ui.Text(m.t("Thinking")).Style(
					m.uiText(11, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok("textSecondary"))),
					s.NoShrink(true),
				)
				ui.Box().Style(s.Grow(1))
				if collapsible {
					hint := m.t("Show full thinking")
					if expanded {
						hint = m.t("Show less")
					}
					ui.Text(hint).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
				}
				if step.DurationMs > 0 {
					m.stepDurationBadge(step.DurationMs)
				}
			}
			if collapsible {
				btn := asButton(ui.Row()).Expanded(expanded).Label(m.t("Thinking")).Style(
					s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Cursor(s.CursorPointer), s.Radius(4),
				).OnClick(toggle)
				m.hoverFill(btn, 4)
				btn.Children(headerContent)
			} else {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(headerContent)
			}
			if thought != "" {
				if !collapsible || expanded {
					body := func() {
						ui.Text(thought).Style(
							m.uiText(12, s.SingleLine(false), s.TextColor(m.tok("textSecondary"))),
							s.Width(s.Fill),
						)
					}
					if collapsible {
						ui.ScrollView().Label(m.t("Thinking")).Style(
							s.Width(s.Fill), s.MaxHeight(workgroupThinkingMaxHeight),
						).Children(body)
					} else {
						body()
					}
				} else {
					ui.Text(thinkingPreview(thought)).Style(
						m.uiText(12, s.SingleLine(false), s.TextColor(m.tok("textMuted"))),
						s.Width(s.Fill),
					)
				}
			}
			if expanded && stepHasExpandableDetails(step) {
				m.activityStepDetails(key, step, stepDeckPath(step.FilePath, m.Root()))
			}
		})
	})
}

// activityToolRow renders one tool or file step with an optional expand/collapse
// chevron, clickable FilePath Deck link, and structured Input/Output/Diff panel.
func (m *Model) activityToolRow(key string, step protocol.TurnWorkStep) {
	label, detail := m.stepActivitySummary(step)
	expandable := stepHasExpandableDetails(step)
	expanded := expandable && m.stream.isStepExpanded(key)
	deckPath := stepDeckPath(step.FilePath, m.Root())
	isErr := step.IsError || step.Status == protocol.TurnStatusFailed

	labelTone := "textSecondary"
	if isErr {
		labelTone = "signalRed"
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(workgroupRowHeight), s.Gap(conversationStepGap), s.Align(s.Center)).Children(func() {
			mainContent := func() {
				if expandable {
					chevron := "chevron-right"
					if expanded {
						chevron = "chevron-down"
					}
					m.iconView(chevron, 12, "textMuted")
				}
				m.iconView(conversationStepIconName(step), conversationStepIcon, conversationStepToken(step.Status))
				ui.Text(label).Style(m.uiText(12, s.SingleLine(true), s.TextColor(m.tok(labelTone))), s.MinWidth(0), s.Shrink(1)).TooltipTruncated()
				if detail != "" {
					ui.Text(detail).Style(m.uiText(11, s.SingleLine(true), s.TextColor(m.tok("textMuted"))), s.Grow(1), s.Basis(0), s.MinWidth(0)).TooltipTruncated()
				} else {
					ui.Box().Style(s.Grow(1))
				}
			}
			if expandable {
				rowBtn := asButton(ui.Row()).Expanded(expanded).Label(label).Style(
					s.Grow(1), s.Basis(0), s.MinWidth(0), s.MinHeight(workgroupRowHeight),
					s.Gap(conversationStepGap), s.Align(s.Center), s.Padding(1, 4),
					s.Radius(6), s.Cursor(s.CursorPointer),
				).OnClick(func() {
					m.stream.toggleStepExpanded(key)
					m.refresh()
				})
				m.hoverFill(rowBtn, 6)
				rowBtn.Children(mainContent)
			} else {
				ui.Row().Style(
					s.Grow(1), s.Basis(0), s.MinWidth(0), s.MinHeight(workgroupRowHeight),
					s.Gap(conversationStepGap), s.Align(s.Center),
				).Children(mainContent)
			}
			if deckPath != "" {
				fileBtn := asButton(ui.Row()).Label(deckPath).Tooltip(m.t("Open in Deck")).Style(
					s.Align(s.Center), s.Gap(4), s.Padding(1, 6), s.Radius(4),
					s.NoShrink(true), s.Cursor(s.CursorPointer), s.Background(m.tok("bgSurface")),
					s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
				).OnClick(func() {
					m.openProjectFileInDeck(deckPath)
				})
				m.hoverFill(fileBtn, 4)
				fileBtn.Children(func() {
					m.iconView("files", 11, "accentBot")
					ui.Text(deckPath).Style(m.codeText(10.5, s.SingleLine(true)), s.TextColor(m.tok("accentBot")))
				})
			}
			if step.DurationMs > 0 {
				m.stepDurationBadge(step.DurationMs)
			}
		})
		if expanded {
			m.activityStepDetails(key, step, deckPath)
		}
	})
}

func (m *Model) stepDurationBadge(durationMs int64) {
	duration := stage.FormatDuration(durationMs)
	if durationMs < 1000 {
		duration = fmt.Sprintf("%d ms", durationMs)
	}
	ui.Text(duration).Style(m.metaText(), s.FontFeatures("tnum"), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
}

// activityStepDetails renders the expanded Input, Output, and colorized Diff
// sections of one work step inside bounded scroll containers.
func (m *Model) activityStepDetails(key string, step protocol.TurnWorkStep, deckPath string) {
	isErr := step.IsError || step.Status == protocol.TurnStatusFailed
	ui.Column().Label(m.t("Step details")).Style(
		s.Width(s.Fill), s.Gap(8), s.Padding(8, 10), s.Radius(8),
		s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		if input := strings.TrimSpace(step.Input); input != "" {
			m.stepCodeSection(m.t("Input"), step.ToolName, input, "textSecondary", workgroupInputMaxHeight)
		}
		if output := strings.TrimSpace(step.Output); output != "" {
			heading := m.t("Output")
			tone := "textSecondary"
			if isErr {
				heading = m.t("Error output")
				tone = "signalRed"
			}
			m.stepCodeSection(heading, "", output, tone, workgroupOutputMaxHeight)
		}
		if strings.TrimSpace(step.Diff) != "" {
			m.stepDiffSection(key+":diff", step.Diff, deckPath)
		}
	})
}

func (m *Model) stepCodeSection(heading, badge, text, textTone string, maxHeight float32) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			headingTone := "textMuted"
			if textTone == "signalRed" {
				headingTone = "signalRed"
			}
			ui.Text(heading).Style(m.uiText(11, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok(headingTone))))
			if strings.TrimSpace(badge) != "" {
				ui.Text(badge).Style(m.codeText(10.5, s.SingleLine(true)), s.TextColor(m.tok("textMuted")))
			}
		})
		ui.ScrollView().Label(heading).Style(
			s.Width(s.Fill), s.MaxHeight(maxHeight), s.Radius(6),
			s.Background(m.tok("bgCanvas")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")), s.Padding(6, 8),
		).Children(func() {
			ui.Text(text).Style(
				m.codeText(11, s.SingleLine(false)),
				s.TextColor(m.tok(textTone)), s.Width(s.Fill),
			)
		})
	})
}

func (m *Model) stepDiffSection(copyKey, diff, deckPath string) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(m.t("Diff")).Style(m.uiText(11, s.FontWeight(s.Semibold), s.SingleLine(true), s.TextColor(m.tok("textMuted"))))
			ui.Box().Style(s.Grow(1))
			if deckPath != "" {
				openBtn := asButton(ui.Row()).Label(m.t("Open in Deck")).Style(
					s.Align(s.Center), s.Gap(4), s.Padding(2, 6), s.Radius(4),
					s.Cursor(s.CursorPointer), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
				).OnClick(func() {
					m.openProjectFileInDeck(deckPath)
				})
				m.hoverFill(openBtn, 4)
				openBtn.Children(func() {
					m.iconView("diff", 11, "textSecondary")
					ui.Text(m.t("Open in Deck")).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
				})
			}
			copyBtn := asButton(ui.Row()).Label(m.t("Copy diff")).Style(
				s.Align(s.Center), s.Gap(4), s.Padding(2, 6), s.Radius(4),
				s.Cursor(s.CursorPointer), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
			).OnClick(func() {
				m.copyStepDiff(copyKey, diff)
			})
			m.hoverFill(copyBtn, 4)
			copyBtn.Children(func() {
				ui.DynamicOn(func() bool {
					return conversationCopiedMessage.Get() == copyKey
				}, func(copied bool) {
					icon := "copy"
					label := m.t("Copy diff")
					if copied {
						icon = "check"
						label = m.t("Copied")
					}
					m.iconView(icon, 11, "textSecondary")
					ui.Text(label).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
				})
			})
		})
		ui.ScrollView().Label(m.t("Diff")).Style(
			s.Width(s.Fill), s.MaxHeight(workgroupDiffMaxHeight), s.Radius(6),
			s.Background(m.tok("bgCanvas")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")), s.Padding(4, 0),
		).Children(func() {
			lines := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
			ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
				limit := len(lines)
				if limit > workgroupDiffMaxLines {
					limit = workgroupDiffMaxLines
				}
				for _, line := range lines[:limit] {
					m.diffCodeLine(line)
				}
				if len(lines) > limit {
					rest := strings.Join(lines[limit:], "\n")
					ui.Text(rest).Style(
						m.codeText(11, s.SingleLine(false)),
						s.TextColor(m.tok("textSecondary")), s.Padding(2, 8), s.Width(s.Fill),
					)
				}
			})
		})
	})
}

// diffLineKind classifies one unified diff line for syntax coloring.
type diffLineKind int

const (
	diffLineContext diffLineKind = iota
	diffLineAdded
	diffLineRemoved
	diffLineHunk
	diffLineHeader
)

func classifyDiffLine(line string) diffLineKind {
	switch {
	case strings.HasPrefix(line, "@@"):
		return diffLineHunk
	case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "diff "):
		return diffLineHeader
	case strings.HasPrefix(line, "+"):
		return diffLineAdded
	case strings.HasPrefix(line, "-"):
		return diffLineRemoved
	default:
		return diffLineContext
	}
}

func (m *Model) diffCodeLine(line string) {
	kind := classifyDiffLine(line)
	textTone := "textSecondary"
	var bg s.Attr
	hasBg := false
	switch kind {
	case diffLineAdded:
		textTone = "statusSuccess"
		bg = s.Background(func() s.Color { return m.pal.Get().Success.Alpha(0.11) })
		hasBg = true
	case diffLineRemoved:
		textTone = "signalRed"
		bg = s.Background(func() s.Color { return m.pal.Get().Danger.Alpha(0.11) })
		hasBg = true
	case diffLineHunk:
		textTone = "accentBot"
		bg = s.Background(func() s.Color { return m.pal.Get().Bot.Alpha(0.10) })
		hasBg = true
	case diffLineHeader:
		textTone = "textMuted"
	}
	display := line
	if display == "" {
		display = " "
	}
	row := ui.Row().Style(s.Width(s.Fill), s.Padding(1, 8))
	if hasBg {
		row.Style(bg)
	}
	row.Children(func() {
		ui.Text(display).Style(
			m.codeText(11, s.SingleLine(false)),
			s.TextColor(m.tok(textTone)), s.Width(s.Fill),
		)
	})
}

func (m *Model) copyStepDiff(key, diff string) {
	if m.ctx == nil {
		m.status.Set(m.t("Could not copy the diff: this window has no clipboard."))
		return
	}
	m.status.Set("")
	m.ctx.WriteClipboardThen(diff, func(err error) {
		if err != nil {
			m.status.Set(m.tf("Could not copy the diff: %s", err.Error()))
			return
		}
		copied := conversationCopiedMessage
		copied.Set(key)
		m.ctx.After(conversationCopiedShown, func() {
			if copied.Peek() == key {
				copied.Set("")
			}
		})
	})
}

// workgroupActivityCounts tallies the kinds of work a turn did, ignoring
// whether a step failed so the summary still names the work it tried.
type workgroupActivityCounts struct {
	files, edits, commands, searches, mcp int
}

func countWorkgroupActivity(steps []protocol.TurnWorkStep) workgroupActivityCounts {
	var counts workgroupActivityCounts
	for _, step := range steps {
		probe := step
		probe.Status = protocol.TurnStatusCompleted
		switch conversationStepIconName(probe) {
		case "plug":
			counts.mcp++
		case "terminal":
			counts.commands++
		case "editor":
			counts.edits++
		case "files":
			counts.files++
		case "search":
			counts.searches++
		}
	}
	return counts
}

// workgroupActivitySummary names what the steps of a turn did, for example
// "Read 5 files, ran 2 commands and used 6 MCP tools".
func (m *Model) workgroupActivitySummary(steps []protocol.TurnWorkStep) string {
	counts := countWorkgroupActivity(steps)
	parts := make([]string, 0, 5)
	if counts.files > 0 {
		parts = append(parts, m.tf("Read %d file(s)", counts.files))
	}
	if counts.edits > 0 {
		parts = append(parts, m.tf("Edited %d file(s)", counts.edits))
	}
	if counts.commands > 0 {
		parts = append(parts, m.tf("Ran %d command(s)", counts.commands))
	}
	if counts.searches > 0 {
		parts = append(parts, m.tf("Searched %d time(s)", counts.searches))
	}
	if counts.mcp > 0 {
		parts = append(parts, m.tf("Used %d MCP tool(s)", counts.mcp))
	}
	return joinActivityParts(m, parts)
}

func joinActivityParts(m *Model, parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	joined := parts[0]
	for i := 1; i < len(parts); i++ {
		part := lowerFirstRune(parts[i])
		if i < len(parts)-1 {
			joined = m.tf("%s, %s", joined, part)
			continue
		}
		joined = m.tf("%s and %s", joined, part)
	}
	return joined
}

// workgroupActivityIcon picks the icon of the summary header: a plug for MCP
// tool work, else the tool that names the busiest kind of work.
func workgroupActivityIcon(steps []protocol.TurnWorkStep) string {
	counts := countWorkgroupActivity(steps)
	switch {
	case counts.mcp > 0:
		return "plug"
	case counts.commands > 0:
		return "terminal"
	case counts.files > 0 || counts.edits > 0:
		return "files"
	case counts.searches > 0:
		return "search"
	default:
		return "inspect"
	}
}

func lowerFirstRune(text string) string {
	if text == "" {
		return text
	}
	r, size := utf8.DecodeRuneInString(text)
	return string(unicode.ToLower(r)) + text[size:]
}

// stepDetailLine puts what a step reported on one line, without the Markdown
// fences agents wrap the output of a command in.
func stepDetailLine(detail string) string {
	var words []string
	for line := range strings.Lines(detail) {
		if !strings.HasPrefix(strings.TrimSpace(line), "```") {
			words = append(words, strings.Fields(line)...)
		}
	}
	return strings.Join(words, " ")
}

// Strip a session checkout prefix only, never rewrite the original command.
var sessionPath = regexp.MustCompile(`(?:\.\./)*(?:/|[A-Za-z]:/)?(?:[^/\s]+/)*worktrees/sessions/[^/\s]+/`)

// leadingParentDirs drops the "../" runs a relative checkout path starts with.
var leadingParentDirs = regexp.MustCompile(`(^|\s)(?:\.\./)+`)

// activitySummary is the rootless form of stepActivitySummary, used by the
// formatting tests and anywhere no workspace root is known.
func activitySummary(step protocol.TurnWorkStep) (string, string) {
	return activitySummaryAt(step, "")
}

func (m *Model) stepActivitySummary(step protocol.TurnWorkStep) (string, string) {
	return activitySummaryAt(step, m.Root())
}

// activitySummary cleans one step for the activity row: MCP tool names become
// readable words, worktree prefixes disappear, raw JSON is hidden behind the
// text field it carries, and a Thinking step shows what it thought.
func activitySummaryAt(step protocol.TurnWorkStep, root string) (string, string) {
	label := strings.TrimSpace(step.Label)
	detail := stepDetailLine(step.Detail)
	if name, ok := strings.CutPrefix(label, "MCP Tool "); ok {
		raw := strings.TrimSpace(name)
		if detail == raw {
			detail = ""
		}
		label = prettifyToolName(raw)
	} else if name, ok := strings.CutPrefix(label, "Call "); ok {
		raw := strings.TrimSpace(name)
		if detail == raw {
			detail = ""
		}
		label = prettifyToolName(raw)
	}
	if label == "File" && step.FilePath != "" {
		label += " " + step.FilePath
	}
	if isJSONDetail(detail) {
		detail = jsonDetailSummary(detail, step.Status == protocol.TurnStatusFailed)
	}
	label = cleanActivityPath(label, root)
	detail = cleanActivityPath(detail, root)
	if isThinkingStep(step) && detail != "" {
		// The placeholder "Thinking" says less than the thought itself.
		label = detail
		detail = ""
	}
	if detail != "" && step.Status != protocol.TurnStatusFailed && isExitSuccessNoise(detail) {
		detail = ""
	}
	if strings.HasPrefix(label, "File ") {
		label = "Read " + strings.TrimSpace(strings.TrimPrefix(label, "File "))
	}
	if detail == label || (detail != "" && strings.HasSuffix(label, " "+detail)) {
		detail = ""
	}
	return label, detail
}

// prettifyToolName turns a tool identifier into the words a person reads:
// "smilework_work_get" becomes "Work get", "verify_run" becomes "Verify run".
func prettifyToolName(name string) string {
	name = strings.TrimSpace(name)
	if strings.HasPrefix(name, "mcp__") {
		if parts := strings.Split(name, "__"); len(parts) > 2 {
			name = strings.Join(parts[2:], "_")
		}
	}
	name = strings.TrimPrefix(name, "smilework_")
	name = strings.ReplaceAll(name, "_", " ")
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return ""
	}
	r, size := utf8.DecodeRuneInString(name)
	return string(unicode.ToUpper(r)) + name[size:]
}

func isJSONDetail(detail string) bool {
	return strings.HasPrefix(detail, "{") || strings.HasPrefix(detail, "[{") || strings.HasPrefix(detail, "[\"")
}

// jsonDetailSummary hides raw JSON payloads: on success it surfaces a summary
// field when the tool provided one, and on failure the error it reported. A
// stream preview cut off mid-object surfaces nothing.
func jsonDetailSummary(detail string, failed bool) string {
	var result struct {
		Summary string
		Error   string
		Message string
	}
	if json.Unmarshal([]byte(detail), &result) != nil {
		return ""
	}
	fields := []string{result.Summary}
	if failed {
		fields = []string{result.Error, result.Message, result.Summary}
	}
	for _, value := range fields {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return stepDetailLine(trimmed)
		}
	}
	return ""
}

// isExitSuccessNoise reports whether a completed command detail only says that
// the command succeeded, which the row's label already tells.
func isExitSuccessNoise(detail string) bool {
	lowered := strings.ToLower(strings.TrimSpace(strings.TrimRight(detail, ".!; ")))
	if lowered == "exit code 0" || lowered == "exit 0" {
		return true
	}
	return strings.HasSuffix(lowered, " exited with code 0")
}

func isThinkingStep(step protocol.TurnWorkStep) bool {
	switch strings.ToLower(strings.TrimSpace(step.Kind)) {
	case "thinking", "thought", "reasoning":
		return true
	}
	return strings.EqualFold(strings.TrimSpace(step.Label), "Thinking")
}

// cleanActivityPath strips the workspace root, a session worktree prefix and
// leading "../" runs from a label or detail without rewriting commands.
func cleanActivityPath(text, root string) string {
	if text == "" {
		return text
	}
	if root = strings.TrimRight(strings.TrimSpace(root), "/\\"); len(root) > 1 && root != "." && strings.ContainsAny(root, "/\\") {
		text = strings.ReplaceAll(text, root+"/", "")
		text = strings.ReplaceAll(text, root+"\\", "")
		text = strings.ReplaceAll(text, root, "")
	}
	text = sessionPath.ReplaceAllString(text, "")
	text = leadingParentDirs.ReplaceAllString(text, "$1")
	return strings.TrimSpace(text)
}

func conversationGroupToken(status protocol.TurnWorkGroupStatus) string {
	switch status {
	case protocol.TurnStatusRunning:
		return "accentBot"
	case protocol.TurnStatusFailed:
		return "signalRed"
	case protocol.TurnStatusCancelled:
		return "textMuted"
	default:
		return "textSecondary"
	}
}

// conversationStepToken names the tone of one work step status.
func conversationStepToken(status protocol.TurnWorkGroupStatus) string {
	switch status {
	case protocol.TurnStatusRunning:
		return "accentBot"
	case protocol.TurnStatusFailed:
		return "signalRed"
	case protocol.TurnStatusCancelled:
		return "textMuted"
	default:
		return "textMuted"
	}
}

// conversationStepIconDefault names the icon of a step that says nothing about
// the work it did: the agent that ran it.
const conversationStepIconDefault = "bot"

// conversationStepKindIcons names the icon of each kind a step reports doing.
var conversationStepKindIcons = map[string]string{
	"thinking": "inspect", "thought": "inspect", "reasoning": "inspect",
	"file_change": "files", "file": "files",
	"permission_request": "warning", "subagent_report": "bot", "error": "warning",

	"read": "files", "list": "files", "view": "files", "open": "files", "load": "files",
	"edit": "editor", "write": "editor", "apply": "editor",
	"run": "terminal", "command": "terminal", "shell": "terminal", "exec": "terminal",
	"build": "terminal", "test": "terminal",
	"search": "search", "grep": "search", "find": "search", "query": "search",
	"browse": "browser", "browser": "browser", "fetch": "browser", "web": "browser",
	"diff": "diff", "compare": "diff", "review": "diff",
	"git": "branch", "branch": "branch", "commit": "branch", "worktree": "branch", "pr": "branch",
	"tool": "plug", "mcp": "plug", "plugin": "plug", "integration": "plug", "connect": "plug",
	"check": "check", "verify": "check", "validate": "check",
	"inspect": "inspect", "plan": "inspect", "think": "inspect", "reason": "inspect",
	"agent": "bot", "subagent": "bot", "delegate": "bot", "ask": "bot", "model": "bot",
}

// conversationStepIconWords reads the icon of the work a step describes from
// the words of its label and detail, in the order the words win: a step that
// names a diff is a diff before it is an edit, and one that names a command is
// a command before it is the file it mentions.
var conversationStepIconWords = []struct {
	icon  string
	words []string
}{
	{"diff", []string{"diff", "patch", "compare", "review"}},
	{"browser", []string{"browser", "page", "web", "url", "screenshot", "navigat", "http"}},
	{"files", []string{"read", "file", "open", "list", "load", "folder"}},
	{"search", []string{"search", "grep", "find", "query", "lookup", "locate"}},
	{"branch", []string{"branch", "git", "commit", "worktree", "merge", "rebase", "checkout", "push", "pull"}},
	{"plug", []string{"plugin", "mcp", "integration", "install", "connect", "api"}},
	{"terminal", []string{"run", "command", "shell", "script", "terminal", "build", "test", "compile", "exec"}},
	{"editor", []string{"edit", "write", "appl", "refactor", "rename", "add", "draft", "creat"}},
	{"inspect", []string{"inspect", "plan", "think", "reason", "decide", "analyz", "analys", "consider"}},
	{"bot", []string{"agent", "subagent", "delegate", "model", "ask", "spawn"}},
	{"check", []string{"check", "verif", "confirm", "validat"}},
}

// conversationStepIconName picks the icon of one work step: the icon of what it
// failed to do or stopped doing, else of the kind of work it reports, else of
// the work its label and detail describe, and the agent's own icon for a step
// that says nothing about either.
func conversationStepIconName(step protocol.TurnWorkStep) string {
	switch step.Status {
	case protocol.TurnStatusFailed:
		return "warning"
	case protocol.TurnStatusCancelled:
		return "pause"
	}
	kind := strings.ToLower(strings.TrimSpace(step.Kind))
	label := strings.TrimSpace(step.Label)
	if kind == "thinking" || kind == "thought" || kind == "reasoning" || strings.EqualFold(label, "Thinking") {
		return "inspect"
	}
	if icon, ok := conversationStepKindIcons[kind]; ok {
		return icon
	}
	if kind == "tool_call" || kind == "tool_result" {
		if icon := conversationToolLabelIcon(label); icon != "" {
			return icon
		}
		if step.FilePath != "" {
			return "files"
		}
	} else {
		// Look at the label alone first, so a keyword in a detail never
		// overrides what the step says it is doing.
		for _, guess := range conversationStepIconWords {
			if conversationStepSaid(label, guess.words) {
				return guess.icon
			}
		}
	}
	said := label + " " + step.Detail
	for _, guess := range conversationStepIconWords {
		if conversationStepSaid(said, guess.words) {
			return guess.icon
		}
	}
	if kind == "tool_call" || kind == "tool_result" {
		return "plug"
	}
	return conversationStepIconDefault
}

// conversationToolLabelIcon names the icon of a tool call from its label
// alone: the tool's own name says what it did, and its arguments in the detail
// must not turn a file tool into a command or a search into a diff.
func conversationToolLabelIcon(label string) string {
	lowered := strings.ToLower(strings.TrimSpace(label))
	switch {
	case strings.HasPrefix(lowered, "mcp tool "), strings.HasPrefix(lowered, "mcp "):
		return "plug"
	case strings.HasPrefix(lowered, "call "), strings.HasPrefix(lowered, "result "):
		_, rest, _ := strings.Cut(lowered, " ")
		name := strings.TrimSpace(rest)
		switch {
		case strings.Contains(name, "read"), strings.Contains(name, "file"), strings.Contains(name, "list"), strings.Contains(name, "view"), strings.Contains(name, "open"):
			return "files"
		case strings.Contains(name, "edit"), strings.Contains(name, "write"), strings.Contains(name, "apply"):
			return "editor"
		case strings.Contains(name, "search"), strings.Contains(name, "grep"), strings.Contains(name, "find"):
			return "search"
		case strings.Contains(name, "git"), strings.Contains(name, "branch"), strings.Contains(name, "commit"):
			return "branch"
		case strings.Contains(name, "bash"), strings.Contains(name, "shell"), strings.Contains(name, "run"), strings.Contains(name, "exec"), strings.Contains(name, "command"):
			return "terminal"
		case strings.Contains(name, "browser"), strings.Contains(name, "fetch"), strings.Contains(name, "web"):
			return "browser"
		}
		return "plug"
	case strings.HasPrefix(lowered, "file "):
		return "files"
	case strings.HasPrefix(lowered, "read "):
		return "files"
	case strings.HasPrefix(lowered, "edit "), strings.HasPrefix(lowered, "write "):
		return "editor"
	case strings.HasPrefix(lowered, "rg "), strings.HasPrefix(lowered, "grep "), strings.HasPrefix(lowered, "search "), strings.HasPrefix(lowered, "find "):
		return "search"
	case strings.HasPrefix(lowered, "git "):
		return "branch"
	case strings.HasPrefix(lowered, "$ "), strings.HasPrefix(lowered, "go "), strings.HasPrefix(lowered, "ls "), strings.HasPrefix(lowered, "bash "), strings.HasPrefix(lowered, "sh "), strings.HasPrefix(lowered, "run "):
		return "terminal"
	}
	return ""
}

// conversationStepSaid reports whether any word of what a step said starts with
// one of the words of a guess, so that a step that ran is a run and one that
// edited is an edit.
func conversationStepSaid(said string, words []string) bool {
	for _, word := range strings.FieldsFunc(strings.ToLower(said), func(r rune) bool { return r < 'a' || r > 'z' }) {
		for _, want := range words {
			if strings.HasPrefix(word, want) {
				return true
			}
		}
	}
	return false
}
