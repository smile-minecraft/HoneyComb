package bot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// DefaultCompanionBaseURL is the deep link that opens the HoneyComb Companion
// client of one artifact node. A deployment overrides it with an https base to
// turn the Companion link into a real link button; any other base keeps the
// link in the card text without offering a button for it.
const DefaultCompanionBaseURL = "honeycomb://companion/artifact"

// The size budgets the translator keeps, so a hostile or simply large tree
// degrades into a readable card instead of a message no platform accepts.
const (
	// genUIMaxBlocks caps how many blocks one card carries.
	genUIMaxBlocks = 24
	// genUIMaxActions caps how many buttons one card carries.
	genUIMaxActions = 20
	// genUIMaxTableColumns and genUIMaxTableRows decide when a table stops
	// being compact enough for a chat message.
	genUIMaxTableColumns = 4
	genUIMaxTableRows    = 8
	// genUIMaxTableCellBytes caps one rendered table cell.
	genUIMaxTableCellBytes = 64
	// genUIMaxFenceLabelBytes caps the language tag a code fence carries.
	genUIMaxFenceLabelBytes = 16
	// genUIMaxCodeLines and genUIMaxCodeBytes decide when a code view stops
	// being readable inside a chat message.
	genUIMaxCodeLines = 12
	genUIMaxCodeBytes = 1200
)

// GenUIOptions configures how a declarative artifact degrades into an IM card.
type GenUIOptions struct {
	// CompanionBaseURL is the base of the HoneyComb Companion deep link. Empty
	// selects DefaultCompanionBaseURL.
	CompanionBaseURL string
}

// genUITableColumn, genUITableRow, genUItableProps, genUICodeProps,
// genUIFormProps and genUIHexProps are the props the bot reads of the node
// types that carry no protocol level props contract.
type genUITableColumn struct {
	Key   string `json:"key"`
	Title string `json:"title"`
}

type genUITableRow struct {
	Cells map[string]string `json:"cells"`
}

type genUITableProps struct {
	Columns []genUITableColumn `json:"columns"`
	Rows    []genUITableRow    `json:"rows"`
}

type genUICodeProps struct {
	Lines    []string `json:"lines"`
	Language string   `json:"language"`
}

type genUIFormField struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Kind     string `json:"kind"`
	Required bool   `json:"required"`
}

type genUIFormProps struct {
	Fields      []genUIFormField `json:"fields"`
	SubmitLabel string           `json:"submitLabel"`
}

type genUIHexTile struct {
	Label  string `json:"label"`
	WorkID string `json:"workId"`
}

type genUIHexProps struct {
	Tiles          []genUIHexTile `json:"tiles"`
	SelectedWorkID string         `json:"selectedWorkId"`
}

// TranslateGenUIArtifact validates the declarative tree of artifact and degrades
// it into the platform neutral card both adapters render. The tree is validated
// with protocol.ValidateUITree before a single node is read, so a malformed or
// oversized tree never reaches a chat message.
//
// Every primitive IM can render becomes a native looking block. Every primitive
// it cannot (hexCanvas, diffView, an oversized table, a form) becomes a fallback
// block: a readable summary plus the HoneyComb Companion link that opens it.
func TranslateGenUIArtifact(artifact protocol.UIArtifact, opts GenUIOptions) (GenUICard, error) {
	if err := protocol.ValidateUITree(artifact.Tree); err != nil {
		return GenUICard{}, fmt.Errorf("%w: %v", ErrInvalidGenUIArtifact, err)
	}
	id := strings.TrimSpace(artifact.ID)
	if id == "" {
		return GenUICard{}, fmt.Errorf("%w: artifact id is required", ErrInvalidGenUIArtifact)
	}
	title := strings.TrimSpace(artifact.Title)
	if title == "" {
		return GenUICard{}, fmt.Errorf("%w: artifact title is required", ErrInvalidGenUIArtifact)
	}
	base := strings.TrimSpace(opts.CompanionBaseURL)
	if base == "" {
		base = DefaultCompanionBaseURL
	}
	tr := &genUITranslator{
		artifact: artifact,
		base:     base,
		actions:  make(map[string]protocol.UIResolvedAction, len(artifact.ResolvedActions)),
	}
	for _, action := range artifact.ResolvedActions {
		actionID := strings.TrimSpace(action.ActionID)
		if actionID == "" {
			continue
		}
		if _, taken := tr.actions[actionID]; taken {
			continue
		}
		tr.actions[actionID] = action
	}
	tr.node(artifact.Tree)

	card := GenUICard{
		ArtifactID:   id,
		Revision:     artifact.Revision,
		Title:        title,
		Blocks:       tr.blocks,
		CompanionURL: genUICompanionLink(base, id, ""),
	}
	if len(card.Blocks) > genUIMaxBlocks {
		card.Blocks = append(card.Blocks[:genUIMaxBlocks-1:genUIMaxBlocks-1], GenUIBlock{
			Kind:         GenUIBlockFallback,
			Title:        "Card truncated",
			Text:         fmt.Sprintf("The card carries more than %d sections.", genUIMaxBlocks),
			CompanionURL: card.CompanionURL,
		})
	}
	actions := tr.buttons
	if len(actions) > genUIMaxActions {
		actions = actions[:genUIMaxActions:genUIMaxActions]
		if genUILinkButton(card.CompanionURL) {
			actions = append(actions[:genUIMaxActions-1:genUIMaxActions-1], GenUIAction{
				Label: "Open in HoneyComb Companion",
				URL:   card.CompanionURL,
			})
		}
	}
	if genUILinkButton(card.CompanionURL) {
		actions = append(actions, GenUIAction{
			Label: "Open in HoneyComb Companion",
			URL:   card.CompanionURL,
		})
	}
	if len(actions) > genUIMaxActions {
		actions = actions[:genUIMaxActions]
	}
	card.Actions = actions
	return card, nil
}

// genUITranslator walks one validated tree and collects the blocks and buttons
// of the card.
type genUITranslator struct {
	artifact protocol.UIArtifact
	base     string
	actions  map[string]protocol.UIResolvedAction
	blocks   []GenUIBlock
	buttons  []GenUIAction
}

// node translates one node and its children.
func (t *genUITranslator) node(n protocol.DeclarativeUINode) {
	switch n.Type {
	case protocol.UINodeStack, protocol.UINodeSplit:
		t.children(n)
	case protocol.UINodeList:
		t.list(n)
	case protocol.UINodeTable:
		t.table(n)
	case protocol.UINodeCodeView:
		t.codeView(n)
	case protocol.UINodeBadge:
		t.badge(n)
	case protocol.UINodeButton:
		t.button(n)
	case protocol.UINodeForm:
		t.form(n)
	case protocol.UINodeHexCanvas:
		t.hexCanvas(n)
	case protocol.UINodeMarkdown:
		t.markdown(n)
	case protocol.UINodeCallout:
		t.callout(n)
	case protocol.UINodeMetric:
		t.metric(n)
	case protocol.UINodeProgress:
		t.progress(n)
	case protocol.UINodeDiffView:
		t.diffView(n)
	case protocol.UINodeApproval:
		t.approval(n)
	case protocol.UINodeTabs:
		t.tabs(n)
	default:
		t.fallback(n, fmt.Sprintf("The %s primitive cannot be rendered in a chat message.", n.Type))
	}
}

// children translates every child of a container in order.
func (t *genUITranslator) children(n protocol.DeclarativeUINode) {
	for _, child := range n.Children {
		t.node(child)
	}
}

// sub translates the children of one node into a detached translator, so a
// container can decide whether it inlines its children or keeps them as blocks.
func (t *genUITranslator) sub(n protocol.DeclarativeUINode) *genUITranslator {
	sub := &genUITranslator{artifact: t.artifact, base: t.base, actions: t.actions}
	sub.children(n)
	return sub
}

// list renders a vertical list. Leaf items that read as one line become the
// items of a single list block, every other child keeps its own block.
func (t *genUITranslator) list(n protocol.DeclarativeUINode) {
	items := make([]string, 0, len(n.Children))
	for _, child := range n.Children {
		item, ok := t.listItem(child)
		if !ok {
			if len(items) > 0 {
				t.blocks = append(t.blocks, GenUIBlock{Kind: GenUIBlockList, Title: t.listTitle(n), Lines: items})
				items = nil
			}
			t.node(child)
			continue
		}
		items = append(items, item)
	}
	if len(items) > 0 {
		t.blocks = append(t.blocks, GenUIBlock{Kind: GenUIBlockList, Title: t.listTitle(n), Lines: items})
	}
}

// listTitle renders the optional headline of a list node.
func (t *genUITranslator) listTitle(n protocol.DeclarativeUINode) string {
	return strings.TrimSpace(n.Text)
}

// listItem reports whether a child of a list reads as one list item.
func (t *genUITranslator) listItem(n protocol.DeclarativeUINode) (string, bool) {
	switch n.Type {
	case protocol.UINodeBadge:
		lines := genUIBadgeLines(GenUIBlock{Kind: GenUIBlockBadge, Text: n.Text, Tone: genUIPropTone(n.Props)})
		if len(lines) == 0 {
			return "", false
		}
		return lines[0], true
	case protocol.UINodeMarkdown:
		var props protocol.MarkdownProps
		if !genUIDecodeProps(n.Props, &props) {
			return "", false
		}
		content := strings.TrimSpace(props.Content)
		if content == "" || strings.Contains(content, "\n") {
			return "", false
		}
		return content, true
	default:
		return "", false
	}
}

// table renders a compact table and degrades a wide or long one into a fallback
// block.
func (t *genUITranslator) table(n protocol.DeclarativeUINode) {
	var props genUITableProps
	if !genUIDecodeProps(n.Props, &props) {
		t.fallback(n, "The table props of this node are not readable.")
		return
	}
	if len(props.Columns) == 0 {
		t.fallback(n, "The table names no columns.")
		return
	}
	if len(props.Columns) > genUIMaxTableColumns || len(props.Rows) > genUIMaxTableRows {
		t.fallback(n, fmt.Sprintf(
			"The table carries %d columns and %d rows, which is more than a chat message renders (at most %d columns and %d rows).",
			len(props.Columns), len(props.Rows), genUIMaxTableColumns, genUIMaxTableRows))
		return
	}
	columns := make([]string, 0, len(props.Columns))
	for _, column := range props.Columns {
		title := strings.TrimSpace(column.Title)
		if title == "" {
			title = strings.TrimSpace(column.Key)
		}
		columns = append(columns, clipCell(title))
	}
	rows := make([]string, 0, len(props.Rows))
	for _, row := range props.Rows {
		cells := make([]string, 0, len(props.Columns))
		for _, column := range props.Columns {
			cells = append(cells, clipCell(row.Cells[column.Key]))
		}
		joined := strings.Join(cells, " | ")
		if len(joined) > genUIMaxTableCellBytes*genUIMaxTableColumns {
			t.fallback(n, fmt.Sprintf("The table row %q is too long for a chat message.", clipCell(row.Cells[props.Columns[0].Key])))
			return
		}
		rows = append(rows, joined)
	}
	t.blocks = append(t.blocks, GenUIBlock{
		Kind:    GenUIBlockTable,
		Title:   strings.TrimSpace(n.Text),
		Columns: columns,
		Lines:   rows,
	})
}

// codeView renders a short monospaced block and degrades a long one.
func (t *genUITranslator) codeView(n protocol.DeclarativeUINode) {
	var props genUICodeProps
	if !genUIDecodeProps(n.Props, &props) {
		t.fallback(n, "The code props of this node are not readable.")
		return
	}
	total := 0
	for _, line := range props.Lines {
		total += len(line)
	}
	if len(props.Lines) > genUIMaxCodeLines || total > genUIMaxCodeBytes {
		t.fallback(n, fmt.Sprintf(
			"The code view carries %d lines and %d bytes, which is more than a chat message renders (at most %d lines and %d bytes).",
			len(props.Lines), total, genUIMaxCodeLines, genUIMaxCodeBytes))
		return
	}
	title := strings.TrimSpace(props.Language)
	if title == "" {
		title = strings.TrimSpace(n.Text)
	}
	t.blocks = append(t.blocks, GenUIBlock{
		Kind:  GenUIBlockCode,
		Title: title,
		Lines: append([]string(nil), props.Lines...),
	})
}

// badge renders one compact label.
func (t *genUITranslator) badge(n protocol.DeclarativeUINode) {
	text := strings.TrimSpace(n.Text)
	if text == "" {
		return
	}
	t.blocks = append(t.blocks, GenUIBlock{
		Kind: GenUIBlockBadge,
		Text: text,
		Tone: genUIPropTone(n.Props),
	})
}

// button turns a button node into a pressable action. A button whose action id
// is not resolved by the artifact cannot be dispatched from a chat message, so
// it degrades into a fallback block.
func (t *genUITranslator) button(n protocol.DeclarativeUINode) {
	actionID := strings.TrimSpace(n.ActionID)
	resolved, ok := t.actions[actionID]
	if !ok {
		t.fallback(n, fmt.Sprintf(
			"The button \"%s\" is not available in a chat message: the artifact does not resolve the action %q.",
			genUILabel(n.Text, actionID), actionID))
		return
	}
	t.buttons = append(t.buttons, GenUIAction{
		NodeID:   n.ID,
		ActionID: actionID,
		Label:    genUILabel(n.Text, genUIActionLabel(resolved, actionID)),
		Target:   resolved.Target,
		Style:    GenUIActionSecondary,
	})
}

// form degrades a form: a chat message cannot collect structured input, so the
// form becomes a summary of its fields and the Companion link.
func (t *genUITranslator) form(n protocol.DeclarativeUINode) {
	var props genUIFormProps
	if !genUIDecodeProps(n.Props, &props) {
		t.fallback(n, "The form props of this node are not readable.")
		return
	}
	parts := make([]string, 0, len(props.Fields))
	for _, field := range props.Fields {
		name := strings.TrimSpace(field.Label)
		identifier := strings.TrimSpace(field.Name)
		if name == "" {
			name = identifier
		}
		if name == "" {
			continue
		}
		kind := strings.TrimSpace(field.Kind)
		if kind == "" {
			kind = "text"
		}
		entry := name + " (" + kind
		if field.Required {
			entry += ", required"
		}
		entry += ")"
		parts = append(parts, entry)
	}
	summary := fmt.Sprintf("The form carries %d fields", len(props.Fields))
	if len(parts) > 0 {
		summary += ": " + strings.Join(parts, ", ")
	}
	summary += ". Open HoneyComb Companion to fill it in."
	if submit := strings.TrimSpace(props.SubmitLabel); submit != "" {
		summary += " Submit: " + submit + "."
	}
	t.fallback(n, summary)
}

// hexCanvas degrades the plan hex map into a summary and the Companion link.
func (t *genUITranslator) hexCanvas(n protocol.DeclarativeUINode) {
	var props genUIHexProps
	if !genUIDecodeProps(n.Props, &props) {
		t.fallback(n, "The hex canvas props of this node are not readable.")
		return
	}
	labelled := 0
	for _, tile := range props.Tiles {
		if strings.TrimSpace(tile.Label) != "" || strings.TrimSpace(tile.WorkID) != "" {
			labelled++
		}
	}
	summary := fmt.Sprintf("The hex map carries %d tiles, %d of them labelled.", len(props.Tiles), labelled)
	if selected := strings.TrimSpace(props.SelectedWorkID); selected != "" {
		summary += " Selected work: " + selected + "."
	}
	summary += " Open HoneyComb Companion to see the map."
	t.fallback(n, summary)
}

// markdown renders prose.
func (t *genUITranslator) markdown(n protocol.DeclarativeUINode) {
	var props protocol.MarkdownProps
	if !genUIDecodeProps(n.Props, &props) {
		t.fallback(n, "The markdown props of this node are not readable.")
		return
	}
	content := strings.TrimSpace(props.Content)
	if content == "" {
		return
	}
	t.blocks = append(t.blocks, GenUIBlock{Kind: GenUIBlockText, Title: strings.TrimSpace(n.Text), Text: content})
}

// callout renders a toned notice. Children that themselves read as text are
// inlined into the notice, every other child keeps its own block.
func (t *genUITranslator) callout(n protocol.DeclarativeUINode) {
	var props protocol.CalloutProps
	if !genUIDecodeProps(n.Props, &props) {
		t.fallback(n, "The callout props of this node are not readable.")
		return
	}
	sub := t.sub(n)
	t.buttons = append(t.buttons, sub.buttons...)
	block := GenUIBlock{Kind: GenUIBlockCallout, Title: props.Title, Tone: props.Tone}
	if inlined, ok := genUIInlineBlocks(sub.blocks); ok {
		block.Text = inlined
		t.blocks = append(t.blocks, block)
		return
	}
	t.blocks = append(t.blocks, block)
	t.blocks = append(t.blocks, sub.blocks...)
}

// metric renders one labelled metric.
func (t *genUITranslator) metric(n protocol.DeclarativeUINode) {
	var props protocol.MetricProps
	if !genUIDecodeProps(n.Props, &props) {
		t.fallback(n, "The metric props of this node are not readable.")
		return
	}
	if strings.TrimSpace(props.Label) == "" || strings.TrimSpace(props.Value) == "" {
		t.fallback(n, "The metric names no label or no value.")
		return
	}
	t.blocks = append(t.blocks, GenUIBlock{Kind: GenUIBlockMetric, Metric: &props})
}

// progress renders one labelled percentage bar.
func (t *genUITranslator) progress(n protocol.DeclarativeUINode) {
	var props protocol.ProgressProps
	if !genUIDecodeProps(n.Props, &props) {
		t.fallback(n, "The progress props of this node are not readable.")
		return
	}
	if strings.TrimSpace(props.Label) == "" {
		t.fallback(n, "The progress node names no label.")
		return
	}
	t.blocks = append(t.blocks, GenUIBlock{Kind: GenUIBlockProgress, Progress: &props})
}

// diffView degrades a literal diff: a chat message cannot show two revisions
// side by side, so the card summarises it and links to the Companion.
func (t *genUITranslator) diffView(n protocol.DeclarativeUINode) {
	var props protocol.DiffViewProps
	if !genUIDecodeProps(n.Props, &props) {
		t.fallback(n, "The diff props of this node are not readable.")
		return
	}
	layout := strings.TrimSpace(string(props.Layout))
	if layout == "" {
		layout = string(protocol.UIDiffLayoutUnified)
	}
	summary := fmt.Sprintf("The diff of %s (%s) carries %d lines before and %d lines after the change.",
		genUILabel(props.Path, "an unnamed file"), layout, genUICountLines(props.OldText), genUICountLines(props.NewText))
	if language := strings.TrimSpace(props.Language); language != "" {
		summary += " Language: " + language + "."
	}
	summary += " Open HoneyComb Companion to read it."
	t.fallback(n, summary)
}

// approval renders an approval request and its approve and reject buttons.
func (t *genUITranslator) approval(n protocol.DeclarativeUINode) {
	var props protocol.ApprovalProps
	if !genUIDecodeProps(n.Props, &props) {
		t.fallback(n, "The approval props of this node are not readable.")
		return
	}
	link := genUICompanionLink(t.base, t.artifact.ID, n.ID)
	t.blocks = append(t.blocks, GenUIBlock{
		Kind:         GenUIBlockApproval,
		Title:        strings.TrimSpace(props.Title),
		Approval:     &props,
		CompanionURL: link,
	})
	if props.Status != protocol.ApprovalStatusPending {
		return
	}
	approve, ok := t.actions[strings.TrimSpace(props.ApproveActionID)]
	if !ok {
		t.fallback(n, fmt.Sprintf("The approval cannot be decided here: the artifact does not resolve the action %q.",
			strings.TrimSpace(props.ApproveActionID)))
		return
	}
	reject, ok := t.actions[strings.TrimSpace(props.RejectActionID)]
	if !ok {
		t.fallback(n, fmt.Sprintf("The approval cannot be decided here: the artifact does not resolve the action %q.",
			strings.TrimSpace(props.RejectActionID)))
		return
	}
	t.buttons = append(t.buttons,
		GenUIAction{
			NodeID:   n.ID,
			ActionID: approve.ActionID,
			Label:    genUILabel(approve.Label, "Approve"),
			Target:   approve.Target,
			Decision: protocol.ApprovalStatusApproved,
			Style:    GenUIActionPrimary,
		},
		GenUIAction{
			NodeID:   n.ID,
			ActionID: reject.ActionID,
			Label:    genUILabel(reject.Label, "Reject"),
			Target:   reject.Target,
			Decision: protocol.ApprovalStatusRejected,
			Style:    GenUIActionDanger,
		},
	)
}

// tabs shows the active panel and degrades the panels a chat message cannot
// stack.
func (t *genUITranslator) tabs(n protocol.DeclarativeUINode) {
	var props protocol.TabsProps
	if !genUIDecodeProps(n.Props, &props) {
		t.fallback(n, "The tabs props of this node are not readable.")
		return
	}
	labels := make([]string, 0, len(props.Labels))
	for _, label := range props.Labels {
		labels = append(labels, strings.TrimSpace(label))
	}
	active := props.ActiveIndex
	if active < 0 || active >= len(n.Children) {
		active = 0
	}
	headline := fmt.Sprintf("Tabs: %s", strings.Join(labels, " | "))
	if active < len(labels) && labels[active] != "" {
		headline = fmt.Sprintf("Tab %d of %d (%s)", active+1, len(labels), labels[active])
	}
	t.blocks = append(t.blocks, GenUIBlock{Kind: GenUIBlockText, Title: n.Text, Text: headline})
	if len(n.Children) > 0 {
		t.node(n.Children[active])
	}
	if len(n.Children) > 1 {
		t.fallback(n, fmt.Sprintf("The card shows panel %d of %d. Open HoneyComb Companion to read the others.",
			active+1, len(n.Children)))
	}
}

// fallback records the readable summary of a node the platform cannot render.
func (t *genUITranslator) fallback(n protocol.DeclarativeUINode, summary string) {
	t.blocks = append(t.blocks, GenUIBlock{
		Kind:         GenUIBlockFallback,
		Title:        "Not rendered in this client",
		Text:         summary,
		CompanionURL: genUICompanionLink(t.base, t.artifact.ID, n.ID),
	})
}

// genUIDecodeProps decodes raw node props into dst. Absent or null props keep
// the zero value of dst and report true.
func genUIDecodeProps(raw json.RawMessage, dst any) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return true
	}
	return json.Unmarshal(trimmed, dst) == nil
}

// genUIPropTone reads the tone prop of a node that carries no protocol level
// props contract.
func genUIPropTone(raw json.RawMessage) protocol.UITone {
	var props struct {
		Tone protocol.UITone `json:"tone"`
	}
	if !genUIDecodeProps(raw, &props) {
		return ""
	}
	if !props.Tone.IsValid() {
		return ""
	}
	return props.Tone
}

// genUIInlineBlocks flattens text carrying blocks into one body, so a container
// can inline them. It reports false as soon as one block needs its own section.
func genUIInlineBlocks(blocks []GenUIBlock) (string, bool) {
	if len(blocks) == 0 {
		return "", true
	}
	lines := make([]string, 0, len(blocks)*2)
	for _, block := range blocks {
		switch block.Kind {
		case GenUIBlockText, GenUIBlockList, GenUIBlockBadge:
			rendered := genUIBlockText(block, true)
			if block.Title != "" && block.Kind == GenUIBlockText {
				rendered = append([]string{genUIHeading(block.Title, true)}, rendered...)
			}
			lines = append(lines, rendered...)
		default:
			return "", false
		}
	}
	return strings.Join(lines, "\n"), true
}

// genUICompanionLink builds the deep link that opens one artifact node in the
// HoneyComb Companion client.
func genUICompanionLink(base, artifactID, nodeID string) string {
	link := strings.TrimRight(strings.TrimSpace(base), "/")
	if link == "" {
		return ""
	}
	params := url.Values{}
	if id := strings.TrimSpace(artifactID); id != "" {
		params.Set("artifact", id)
	}
	if id := strings.TrimSpace(nodeID); id != "" {
		params.Set("node", id)
	}
	if encoded := params.Encode(); encoded != "" {
		link += "?" + encoded
	}
	return link
}

// genUILinkButton reports whether a Companion link can be offered as a native
// link button. Only an https base becomes a button: a plain http link would
// open the Companion over a channel the gateway does not protect, so such a
// base keeps the link in the card text and offers no button for it.
func genUILinkButton(link string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(link)), "https://")
}

// genUILabel picks the first non empty label of a button or a summary.
func genUILabel(preferred, fallback string) string {
	if label := strings.TrimSpace(preferred); label != "" {
		return label
	}
	return strings.TrimSpace(fallback)
}

// genUIActionLabel reads the label of a resolved action, falling back to its id.
func genUIActionLabel(action protocol.UIResolvedAction, actionID string) string {
	return genUILabel(action.Label, actionID)
}

// clipCell flattens and shortens one rendered table cell, so a cell stays one
// row of the table and cannot carry a code fence of its own.
func clipCell(in string) string {
	return clipText(genUISafeCell(in), genUIMaxTableCellBytes)
}

// genUICountLines counts the lines of one literal revision.
func genUICountLines(in string) int {
	if in == "" {
		return 0
	}
	return strings.Count(in, "\n") + 1
}
