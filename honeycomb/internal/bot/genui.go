package bot

import (
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// GenUIActionStyle names the visual weight of one translated GenUI button. Each
// adapter maps it to its own button style.
type GenUIActionStyle string

// The button weights a translated GenUI card uses.
const (
	// GenUIActionPrimary is the confirming button of a card.
	GenUIActionPrimary GenUIActionStyle = "primary"
	// GenUIActionDanger is the destructive or rejecting button of a card.
	GenUIActionDanger GenUIActionStyle = "danger"
	// GenUIActionSecondary is every other button of a card.
	GenUIActionSecondary GenUIActionStyle = "secondary"
)

// GenUIAction is one button of a GenUI card. A button either carries the signed
// callback payload of one GenUI action or, when URL is set, opens a link.
type GenUIAction struct {
	// NodeID is the declarative node the button belongs to.
	NodeID string
	// ActionID is the GenUI action id the press dispatches.
	ActionID string
	// Label is the text the human reads on the button.
	Label string
	// Target is the resolved target of the action, from the artifact.
	Target protocol.UIActionTarget
	// Decision is the approval status the press records. It is empty for
	// actions that are not an approval decision.
	Decision protocol.ApprovalStatus
	// Style is the visual weight of the button.
	Style GenUIActionStyle
	// URL turns the button into a link. A link button carries no callback data
	// and is never signed.
	URL string
	// CallbackData is the signed payload of the button. The gateway fills it
	// when it publishes the card, so a translated card is not pressable before
	// that step.
	CallbackData string
	// Disabled reports that the button can no longer be pressed because the
	// card has been decided.
	Disabled bool
}

// GenUIBlockKind names the shape of one card block.
type GenUIBlockKind string

// The block kinds a translated GenUI card is built of.
const (
	// GenUIBlockText is prose, a markdown node flattened for the platform.
	GenUIBlockText GenUIBlockKind = "text"
	// GenUIBlockCallout is a toned notice.
	GenUIBlockCallout GenUIBlockKind = "callout"
	// GenUIBlockMetric is one labelled metric.
	GenUIBlockMetric GenUIBlockKind = "metric"
	// GenUIBlockBadge is a compact label or counter.
	GenUIBlockBadge GenUIBlockKind = "badge"
	// GenUIBlockList is a vertical list of items.
	GenUIBlockList GenUIBlockKind = "list"
	// GenUIBlockTable is a compact table.
	GenUIBlockTable GenUIBlockKind = "table"
	// GenUIBlockCode is a short monospaced block.
	GenUIBlockCode GenUIBlockKind = "code"
	// GenUIBlockProgress is a labelled percentage bar.
	GenUIBlockProgress GenUIBlockKind = "progress"
	// GenUIBlockApproval is a human approval request.
	GenUIBlockApproval GenUIBlockKind = "approval"
	// GenUIBlockFallback is the readable summary of a primitive the platform
	// cannot render, with the Companion link that opens it.
	GenUIBlockFallback GenUIBlockKind = "fallback"
)

// GenUIBlock is one section of a GenUI card.
type GenUIBlock struct {
	// Kind is the shape of the block.
	Kind GenUIBlockKind
	// Tone is the semantic colour of the block, empty when it carries none.
	Tone protocol.UITone
	// Title is the headline of a callout, code, approval or fallback block.
	Title string
	// Text is the body of a text, callout, badge, progress or fallback block.
	Text string
	// Lines carries the items of a list, the rows of a table or the lines of a
	// code block.
	Lines []string
	// Columns names the header of a table block.
	Columns []string
	// Metric, Progress and Approval carry the typed props of their primitive.
	Metric   *protocol.MetricProps
	Progress *protocol.ProgressProps
	Approval *protocol.ApprovalProps
	// CompanionURL opens this block in HoneyComb Companion. It is set on every
	// fallback block and on every approval block.
	CompanionURL string
}

// GenUICard is the platform neutral card a declarative GenUI artifact degrades
// into. Both adapters render the same card into their own native components, so
// the degradation rules live in one place.
type GenUICard struct {
	// ArtifactID and Revision name the artifact revision the card shows.
	ArtifactID string
	Revision   int
	// Title is the headline of the card.
	Title string
	// Blocks are the sections of the card in reading order.
	Blocks []GenUIBlock
	// Actions are the buttons of the card in display order.
	Actions []GenUIAction
	// CompanionURL opens the artifact in HoneyComb Companion.
	CompanionURL string
	// Decided carries the approval status the card was resolved to. It is empty
	// while the card still waits for a decision.
	Decided protocol.ApprovalStatus
}

// Resolved returns a copy of the card whose buttons carry the outcome the human
// decided. Every callback button turns disabled and keeps the payload it was
// published with, so the message shows the decision instead of offering a
// second one. Link buttons stay pressable.
func (c GenUICard) Resolved(decision protocol.ApprovalStatus) GenUICard {
	out := c
	out.Decided = decision
	out.Blocks = append([]GenUIBlock(nil), c.Blocks...)
	label := decisionLabel(decision)
	out.Actions = make([]GenUIAction, 0, len(c.Actions))
	for _, action := range c.Actions {
		if action.URL != "" {
			out.Actions = append(out.Actions, action)
			continue
		}
		action.Disabled = true
		if label != "" && action.Decision == decision {
			action.Label = label
		}
		out.Actions = append(out.Actions, action)
	}
	return out
}

// decisionLabel renders the button label of a decided approval. A status without
// a label (pending, or an empty status) keeps the original button label.
func decisionLabel(status protocol.ApprovalStatus) string {
	switch status {
	case protocol.ApprovalStatusApproved:
		return "Approved"
	case protocol.ApprovalStatusRejected:
		return "Rejected"
	case protocol.ApprovalStatusCancelled:
		return "Cancelled"
	case protocol.ApprovalStatusExpired:
		return "Expired"
	default:
		return ""
	}
}

// Text renders the card as one plain text message. It is the readable fallback
// both adapters share and the whole message of a platform without embeds.
func (c GenUICard) Text() string {
	lines := make([]string, 0, 16)
	if title := strings.TrimSpace(c.Title); title != "" {
		lines = append(lines, title)
	}
	for _, block := range c.Blocks {
		rendered := genUIBlockText(block, false)
		if len(rendered) == 0 {
			continue
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, rendered...)
	}
	for _, action := range c.Actions {
		label := strings.TrimSpace(action.Label)
		if label == "" {
			continue
		}
		if action.Disabled {
			lines = append(lines, "["+label+"]")
			continue
		}
		lines = append(lines, "Button: "+label)
	}
	if footer := genUIFooter(c); footer != "" {
		lines = append(lines, "", footer)
	}
	return strings.Join(lines, "\n")
}

// genUIFooter is the last line every card carries: the artifact it shows, its
// revision, the Companion link and the decision once one was taken.
func genUIFooter(card GenUICard) string {
	parts := make([]string, 0, 3)
	if id := strings.TrimSpace(card.ArtifactID); id != "" {
		parts = append(parts, fmt.Sprintf("HoneyComb artifact %s (revision %d)", id, card.Revision))
	}
	if card.Decided != "" {
		parts = append(parts, "Decision: "+string(card.Decided))
	}
	footer := strings.Join(parts, " | ")
	if link := strings.TrimSpace(card.CompanionURL); link != "" {
		if footer != "" {
			footer += "\n"
		}
		footer += "Open in HoneyComb Companion: " + link
	}
	return footer
}

// genUIBlockText renders one block as readable lines. Markdown prose keeps its
// markup when markdown is true and is flattened to plain text otherwise, which
// is what a platform without markdown rendering needs.
func genUIBlockText(block GenUIBlock, markdown bool) []string {
	switch block.Kind {
	case GenUIBlockText:
		return genUIProseLines(block.Text, markdown)
	case GenUIBlockCallout:
		return genUICalloutLines(block, markdown)
	case GenUIBlockBadge:
		return genUIBadgeLines(block)
	case GenUIBlockList:
		return genUIListLines(block, markdown)
	case GenUIBlockTable:
		return genUITableLines(block, markdown)
	case GenUIBlockCode:
		return genUICodeLines(block, markdown)
	case GenUIBlockMetric:
		return genUIMetricLines(block)
	case GenUIBlockProgress:
		return genUIProgressLines(block)
	case GenUIBlockApproval:
		return genUIApprovalLines(block, markdown)
	case GenUIBlockFallback:
		return genUIFallbackLines(block)
	default:
		return genUIProseLines(block.Text, markdown)
	}
}

// genUIProseLines renders prose, flattening markdown markers when the platform
// does not render them.
func genUIProseLines(text string, markdown bool) []string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	if !markdown {
		trimmed = genUIPlainMarkdown(trimmed)
	}
	return strings.Split(trimmed, "\n")
}

// genUICalloutLines renders a toned notice with its title.
func genUICalloutLines(block GenUIBlock, markdown bool) []string {
	title := strings.TrimSpace(block.Title)
	tone := strings.TrimSpace(string(block.Tone))
	head := title
	switch {
	case head != "" && tone != "":
		head = fmt.Sprintf("%s (%s)", head, tone)
	case head == "" && tone != "":
		head = strings.ToUpper(tone)
	}
	lines := make([]string, 0, 4)
	if head != "" {
		if markdown {
			head = "**" + head + "**"
		}
		lines = append(lines, head)
	}
	quote := "  "
	if markdown {
		quote = "> "
	}
	for _, line := range genUIProseLines(block.Text, markdown) {
		lines = append(lines, quote+line)
	}
	return lines
}

// genUIBadgeLines renders one compact label with its tone.
func genUIBadgeLines(block GenUIBlock) []string {
	text := strings.TrimSpace(block.Text)
	if text == "" {
		return nil
	}
	if tone := strings.TrimSpace(string(block.Tone)); tone != "" {
		return []string{"[" + text + "] (" + tone + ")"}
	}
	return []string{"[" + text + "]"}
}

// genUIListLines renders the items of a list block.
func genUIListLines(block GenUIBlock, markdown bool) []string {
	lines := make([]string, 0, len(block.Lines)+1)
	if title := strings.TrimSpace(block.Title); title != "" {
		lines = append(lines, genUIHeading(title, markdown))
	}
	for _, item := range block.Lines {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if !markdown {
			trimmed = genUIPlainMarkdown(trimmed)
		}
		lines = append(lines, "- "+trimmed)
	}
	return lines
}

// genUITableLines renders a compact table. A platform that renders markdown gets
// a fenced monospaced block, a plain text platform gets the pipe rows.
func genUITableLines(block GenUIBlock, markdown bool) []string {
	rows := make([]string, 0, len(block.Lines)+2)
	if len(block.Columns) > 0 {
		cells := make([]string, 0, len(block.Columns))
		for _, column := range block.Columns {
			cells = append(cells, genUISafeCell(column))
		}
		rows = append(rows, "| "+strings.Join(cells, " | ")+" |")
	}
	for _, row := range block.Lines {
		rows = append(rows, "| "+genUISafeCell(row)+" |")
	}
	if len(rows) == 0 {
		return nil
	}
	lines := make([]string, 0, len(rows)+2)
	if title := strings.TrimSpace(block.Title); title != "" {
		lines = append(lines, genUIHeading(title, markdown))
	}
	if markdown {
		lines = append(lines, "```")
	}
	lines = append(lines, rows...)
	if markdown {
		lines = append(lines, "```")
	}
	return lines
}

// genUICodeLines renders a short monospaced block. The fence opens with the
// language tag of the block and every line of it is defused, so artifact text
// can neither carry a fence of its own nor close the fence the card opened.
func genUICodeLines(block GenUIBlock, markdown bool) []string {
	if len(block.Lines) == 0 {
		return nil
	}
	lines := make([]string, 0, len(block.Lines)+3)
	if title := strings.TrimSpace(block.Title); title != "" {
		lines = append(lines, genUIHeading(genUISafeCell(title), markdown))
	}
	if markdown {
		lines = append(lines, "```"+genUIFenceLanguage(block.Title))
	}
	for _, line := range block.Lines {
		lines = append(lines, genUINeutralizeFences(line))
	}
	if markdown {
		lines = append(lines, "```")
	}
	return lines
}

// genUINeutralizeFences replaces every run of three or more backticks with
// apostrophes of the same length. A shorter run cannot close a code fence, so
// text inside a fence stays inside it while the text stays visible ASCII.
func genUINeutralizeFences(in string) string {
	if !strings.Contains(in, "```") {
		return in
	}
	var b strings.Builder
	b.Grow(len(in))
	run := 0
	flush := func() {
		if run == 0 {
			return
		}
		replacement := "`"
		if run >= 3 {
			replacement = "'"
		}
		b.WriteString(strings.Repeat(replacement, run))
		run = 0
	}
	for _, r := range in {
		if r == '`' {
			run++
			continue
		}
		flush()
		b.WriteRune(r)
	}
	flush()
	return b.String()
}

// genUISafeCell flattens one rendered table cell: line breaks and tabs become
// spaces, runs of whitespace collapse and every backtick turns into an
// apostrophe, so a cell can neither start a new row nor close the fence the
// table is rendered inside.
func genUISafeCell(in string) string {
	flattened := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ", "`", "'").Replace(in)
	return genUINeutralizeFences(strings.Join(strings.Fields(flattened), " "))
}

// genUIFenceLanguage keeps the language tag of a code block readable as one
// fence label: only ASCII letters, digits, underscore, plus and hyphen survive
// and the label is capped, so a title can never break out of the fence.
func genUIFenceLanguage(in string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(in) {
		if b.Len() >= genUIMaxFenceLabelBytes {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '_', r == '+', r == '-':
			b.WriteRune(r)
		}
	}
	return b.String()
}

// genUIMetricLines renders one metric as a single readable line.
func genUIMetricLines(block GenUIBlock) []string {
	if block.Metric == nil {
		return genUIProseLines(block.Text, false)
	}
	return []string{strings.TrimSpace(block.Metric.Label) + ": " + genUIMetricValue(block.Metric)}
}

// genUIMetricValue renders the value of one metric: the value with its unit,
// the delta and the trend when set and the tone when set.
func genUIMetricValue(metric *protocol.MetricProps) string {
	if metric == nil {
		return ""
	}
	value := strings.TrimSpace(metric.Value)
	if unit := strings.TrimSpace(metric.Unit); unit != "" {
		value += " " + unit
	}
	details := make([]string, 0, 2)
	if delta := strings.TrimSpace(metric.Delta); delta != "" {
		details = append(details, "delta "+delta)
	}
	if trend := strings.TrimSpace(string(metric.Trend)); trend != "" {
		details = append(details, "trend "+trend)
	}
	if len(details) > 0 {
		value += " (" + strings.Join(details, ", ") + ")"
	}
	if tone := strings.TrimSpace(string(metric.Tone)); tone != "" {
		value += " [" + tone + "]"
	}
	return value
}

// genUIProgressLines renders a labelled percentage bar with its markers.
func genUIProgressLines(block GenUIBlock) []string {
	if block.Progress == nil {
		return genUIProseLines(block.Text, false)
	}
	const barWidth = 10
	filled := int(block.Progress.Percent / 100 * barWidth)
	if filled < 0 {
		filled = 0
	}
	if filled > barWidth {
		filled = barWidth
	}
	bar := "[" + strings.Repeat("#", filled) + strings.Repeat("-", barWidth-filled) + "]"
	line := fmt.Sprintf("%s: %.0f%% %s", strings.TrimSpace(block.Progress.Label), block.Progress.Percent, bar)
	if len(block.Progress.Markers) > 0 {
		markers := make([]string, 0, len(block.Progress.Markers))
		for _, marker := range block.Progress.Markers {
			markers = append(markers, fmt.Sprintf("%.0f%%", marker))
		}
		line += " (markers " + strings.Join(markers, ", ") + ")"
	}
	return []string{line}
}

// genUIApprovalLines renders an approval request with its risk and status.
func genUIApprovalLines(block GenUIBlock, markdown bool) []string {
	if block.Approval == nil {
		return genUIProseLines(block.Text, markdown)
	}
	lines := []string{genUIHeading("Approval: "+strings.TrimSpace(block.Approval.Title), markdown)}
	if risk := strings.TrimSpace(string(block.Approval.Risk)); risk != "" {
		lines = append(lines, "Risk: "+risk)
	}
	if status := strings.TrimSpace(string(block.Approval.Status)); status != "" {
		lines = append(lines, "Status: "+status)
	}
	if summary := strings.TrimSpace(block.Approval.Summary); summary != "" {
		lines = append(lines, genUIProseLines(summary, markdown)...)
	}
	if link := strings.TrimSpace(block.CompanionURL); link != "" {
		lines = append(lines, "Open in HoneyComb Companion: "+link)
	}
	return lines
}

// genUIFallbackLines renders the readable summary of a primitive the platform
// cannot render, together with the link that opens it in HoneyComb Companion.
func genUIFallbackLines(block GenUIBlock) []string {
	lines := make([]string, 0, 3)
	title := strings.TrimSpace(block.Title)
	if title == "" {
		title = "Not rendered in this client"
	}
	lines = append(lines, title)
	if text := strings.TrimSpace(block.Text); text != "" {
		lines = append(lines, text)
	}
	if link := strings.TrimSpace(block.CompanionURL); link != "" {
		lines = append(lines, "Open in HoneyComb Companion: "+link)
	}
	return lines
}

// genUIHeading renders one block headline.
func genUIHeading(title string, markdown bool) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return ""
	}
	if markdown {
		return "**" + trimmed + "**"
	}
	return trimmed
}

// genUIPlainMarkdown flattens markdown prose into plain text. Fenced code keeps
// its literal body, exactly as protocol.SplitMarkdownFences splits it, and every
// inline emphasis marker is dropped so a plain text platform never shows raw
// markup.
func genUIPlainMarkdown(in string) string {
	var b strings.Builder
	for _, segment := range protocol.SplitMarkdownFences(in) {
		if segment.Literal {
			b.WriteString("\n")
			b.WriteString(segment.Text)
			b.WriteString("\n")
			continue
		}
		b.WriteString(genUIPlainProse(segment.Text))
	}
	return strings.TrimSpace(strings.ReplaceAll(b.String(), "\n\n\n", "\n\n"))
}

// genUIPlainProse drops the inline markup of one prose segment.
func genUIPlainProse(in string) string {
	lines := strings.Split(in, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		for {
			switch {
			case strings.HasPrefix(trimmed, "# "), strings.HasPrefix(trimmed, "## "),
				strings.HasPrefix(trimmed, "### "), strings.HasPrefix(trimmed, "#### "):
				trimmed = strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
				continue
			case strings.HasPrefix(trimmed, ">"):
				trimmed = strings.TrimSpace(strings.TrimLeft(trimmed, ">"))
				continue
			}
			break
		}
		trimmed = strings.ReplaceAll(trimmed, "**", "")
		trimmed = strings.ReplaceAll(trimmed, "__", "")
		trimmed = strings.ReplaceAll(trimmed, "`", "")
		lines[i] = trimmed
	}
	return strings.Join(lines, "\n")
}
