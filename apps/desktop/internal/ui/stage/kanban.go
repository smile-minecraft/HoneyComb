package stage

import (
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Kanban layout metrics.
const (
	kanbanPadding          = 16.0
	kanbanColumnGap        = 12.0
	kanbanCollapsedWidth   = 48.0
	kanbanColumnMinWidth   = 220.0
	kanbanHeaderHeight     = 40.0
	kanbanCardGap          = 10.0
	kanbanCardPadding      = 10.0
	kanbanCardInset        = 16.0
	kanbanCardBaseHeight   = 62.0
	kanbanCardActionHeight = 30.0
	kanbanRowHeight        = 20.0
	kanbanColumnCorner     = 12.0
	kanbanCardCorner       = 10.0
	kanbanAcceptanceGap    = 6.0
	kanbanReviewLines      = 2
)

// kanbanColumns lists the five lifecycle columns in render order.
var kanbanColumns = []protocol.WorkStatus{
	protocol.WorkStatusOpen,
	protocol.WorkStatusInProgress,
	protocol.WorkStatusReview,
	protocol.WorkStatusBlocked,
	protocol.WorkStatusDone,
}

// KanbanColumns returns the five lifecycle columns in render order.
func KanbanColumns() []protocol.WorkStatus {
	return append([]protocol.WorkStatus(nil), kanbanColumns...)
}

// columnTitle returns the display title of a lifecycle column.
func columnTitle(status protocol.WorkStatus) string {
	switch status {
	case protocol.WorkStatusOpen:
		return "Open"
	case protocol.WorkStatusInProgress:
		return "In Progress"
	case protocol.WorkStatusReview:
		return "Review"
	case protocol.WorkStatusBlocked:
		return "Blocked"
	case protocol.WorkStatusDone:
		return "Done"
	default:
		return string(status)
	}
}

// ColumnStyle is the token styling of one board column.
type ColumnStyle struct {
	Status  protocol.WorkStatus
	Surface Token
	Border  Token
	Title   Token
	Accent  Token
}

// KanbanColumnStyle returns the token styling of a lifecycle column.
func KanbanColumnStyle(status protocol.WorkStatus) ColumnStyle {
	style := ColumnStyle{
		Status:  status,
		Surface: TokenSurface,
		Border:  TokenHairline,
		Title:   TokenTextPrimary,
		Accent:  TokenTextMuted,
	}
	switch status {
	case protocol.WorkStatusInProgress:
		style.Border = TokenBotAccent
		style.Accent = TokenBotAccent
	case protocol.WorkStatusReview:
		style.Border = TokenReview
		style.Accent = TokenReview
	case protocol.WorkStatusBlocked:
		style.Border = TokenDanger
		style.Accent = TokenDanger
	case protocol.WorkStatusDone:
		style.Border = TokenHoney
		style.Accent = TokenHoney
	}
	return style
}

// AcceptanceRow is one acceptance criterion with its recorded result.
type AcceptanceRow struct {
	Criterion string
	Met       bool
	Recorded  bool
}

// ReviewSummary is the recorded review state of one work item.
type ReviewSummary struct {
	Verdict    protocol.ReviewVerdict
	Reviewer   string
	Note       string
	ReviewedAt time.Time
}

// KanbanCard is one work item rendered inside a column.
type KanbanCard struct {
	Item       protocol.WorkItem
	Expanded   bool
	Rect       Rect
	Acceptance []AcceptanceRow
	Review     *ReviewSummary
	Actions    []Button
}

// KanbanColumn is one rendered lifecycle column.
type KanbanColumn struct {
	Status     protocol.WorkStatus
	Title      string
	Collapsed  bool
	Count      int
	HeaderRect Rect
	Rect       Rect
	Style      ColumnStyle
	Cards      []KanbanCard
}

// KanbanView renders the five-column work board.
type KanbanView struct {
	items           []protocol.WorkItem
	bounds          Rect
	expanded        map[string]bool
	columnCollapsed map[protocol.WorkStatus]bool
	statusFilter    map[protocol.WorkStatus]bool
	columns         []KanbanColumn
}

// NewKanbanView returns a board whose done column starts collapsed in rail mode.
func NewKanbanView() *KanbanView {
	return &KanbanView{
		expanded:        make(map[string]bool),
		columnCollapsed: map[protocol.WorkStatus]bool{protocol.WorkStatusDone: true},
		statusFilter:    make(map[protocol.WorkStatus]bool),
	}
}

// Apply replaces the board items and reflows the columns.
func (v *KanbanView) Apply(items []protocol.WorkItem) {
	v.items = append([]protocol.WorkItem(nil), items...)
	v.relayout()
}

// Items returns the applied work items.
func (v *KanbanView) Items() []protocol.WorkItem {
	return append([]protocol.WorkItem(nil), v.items...)
}

// SetBounds records the viewport and reflows the columns.
func (v *KanbanView) SetBounds(bounds Rect) {
	v.bounds = normalizeRect(bounds)
	v.relayout()
}

// Columns returns a snapshot of the laid-out columns.
func (v *KanbanView) Columns() []KanbanColumn {
	out := make([]KanbanColumn, len(v.columns))
	for i, column := range v.columns {
		copied := column
		copied.Cards = make([]KanbanCard, len(column.Cards))
		for j, card := range column.Cards {
			cardCopy := card
			cardCopy.Acceptance = append([]AcceptanceRow(nil), card.Acceptance...)
			cardCopy.Actions = append([]Button(nil), card.Actions...)
			if card.Review != nil {
				reviewCopy := *card.Review
				cardCopy.Review = &reviewCopy
			}
			copied.Cards[j] = cardCopy
		}
		out[i] = copied
	}
	return out
}

// ToggleCard flips the expanded state of one work card and reports whether
// the card exists on the board.
func (v *KanbanView) ToggleCard(workID string) bool {
	workID = strings.TrimSpace(workID)
	if workID == "" || !v.hasItem(workID) {
		return false
	}
	v.expanded[workID] = !v.expanded[workID]
	v.relayout()
	return true
}

// hasItem reports whether the board holds a work item with workID.
func (v *KanbanView) hasItem(workID string) bool {
	for _, item := range v.items {
		if item.ID == workID {
			return true
		}
	}
	return false
}

// Expanded reports whether a work card is expanded.
func (v *KanbanView) Expanded(workID string) bool { return v.expanded[workID] }

// ToggleColumn flips the collapsed state of a lifecycle column and returns the
// new collapsed state.
func (v *KanbanView) ToggleColumn(status protocol.WorkStatus) bool {
	v.columnCollapsed[status] = !v.columnCollapsed[status]
	v.relayout()
	return v.columnCollapsed[status]
}

// ColumnCollapsed reports whether a column renders in collapsed rail mode.
func (v *KanbanView) ColumnCollapsed(status protocol.WorkStatus) bool {
	return v.columnCollapsed[status]
}

// ToggleStatusFilter flips whether a status is part of the active board filter
// and returns whether the status is now included.
func (v *KanbanView) ToggleStatusFilter(status protocol.WorkStatus) bool {
	if v.statusFilter[status] {
		delete(v.statusFilter, status)
	} else {
		v.statusFilter[status] = true
	}
	v.relayout()
	return v.statusFilter[status]
}

// ClearStatusFilter removes every status filter and reports whether one was set.
func (v *KanbanView) ClearStatusFilter() bool {
	if len(v.statusFilter) == 0 {
		return false
	}
	v.statusFilter = make(map[protocol.WorkStatus]bool)
	v.relayout()
	return true
}

// StatusFilter returns the active filter in column order.
func (v *KanbanView) StatusFilter() []protocol.WorkStatus {
	out := make([]protocol.WorkStatus, 0, len(v.statusFilter))
	for _, status := range kanbanColumns {
		if v.statusFilter[status] {
			out = append(out, status)
		}
	}
	return out
}

// visibleStatuses returns the columns left by the active status filter.
func (v *KanbanView) visibleStatuses() []protocol.WorkStatus {
	if len(v.statusFilter) == 0 {
		return kanbanColumns
	}
	out := make([]protocol.WorkStatus, 0, len(v.statusFilter))
	for _, status := range kanbanColumns {
		if v.statusFilter[status] {
			out = append(out, status)
		}
	}
	return out
}

// matchingItems returns the items of one status in applied order.
func (v *KanbanView) matchingItems(status protocol.WorkStatus) []protocol.WorkItem {
	items := make([]protocol.WorkItem, 0, len(v.items))
	for _, item := range v.items {
		if item.Status == status {
			items = append(items, item)
		}
	}
	return items
}

// relayout recomputes the column and card rectangles.
func (v *KanbanView) relayout() {
	statuses := v.visibleStatuses()
	v.columns = make([]KanbanColumn, 0, len(statuses))
	if len(statuses) == 0 {
		return
	}
	collapsedCount := 0
	for _, status := range statuses {
		if v.columnCollapsed[status] {
			collapsedCount++
		}
	}
	expandedCount := len(statuses) - collapsedCount
	available := v.bounds.Width - 2*kanbanPadding - kanbanColumnGap*float64(len(statuses)-1)
	flexible := available - float64(collapsedCount)*kanbanCollapsedWidth
	expandedWidth := kanbanColumnMinWidth
	if expandedCount > 0 {
		expandedWidth = flexible / float64(expandedCount)
		if expandedWidth < kanbanColumnMinWidth {
			expandedWidth = kanbanColumnMinWidth
		}
	}
	height := v.bounds.Height - 2*kanbanPadding
	if height < 0 {
		height = 0
	}
	x := v.bounds.X + kanbanPadding
	y := v.bounds.Y + kanbanPadding
	for _, status := range statuses {
		collapsed := v.columnCollapsed[status]
		width := expandedWidth
		if collapsed {
			width = kanbanCollapsedWidth
		}
		column := KanbanColumn{
			Status:     status,
			Title:      columnTitle(status),
			Collapsed:  collapsed,
			Count:      len(v.matchingItems(status)),
			Rect:       Rect{X: x, Y: y, Width: width, Height: height},
			HeaderRect: Rect{X: x, Y: y, Width: width, Height: kanbanHeaderHeight},
			Style:      KanbanColumnStyle(status),
		}
		if !collapsed {
			column.Cards = v.layoutCards(status, column.Rect)
		}
		v.columns = append(v.columns, column)
		x += width + kanbanColumnGap
	}
}

// layoutCards stacks the cards of one status column top to bottom.
func (v *KanbanView) layoutCards(status protocol.WorkStatus, columnRect Rect) []KanbanCard {
	items := v.matchingItems(status)
	cards := make([]KanbanCard, 0, len(items))
	cardX := columnRect.X + kanbanCardInset/2
	cardWidth := columnRect.Width - kanbanCardInset
	y := columnRect.Y + kanbanHeaderHeight + kanbanCardGap
	for _, item := range items {
		card := v.buildCard(item)
		card.Rect = Rect{X: cardX, Y: y, Width: cardWidth, Height: kanbanCardHeight(card)}
		layoutKanbanCardActions(&card)
		cards = append(cards, card)
		y += card.Rect.Height + kanbanCardGap
	}
	return cards
}

// buildCard fills one board card from a work item.
func (v *KanbanView) buildCard(item protocol.WorkItem) KanbanCard {
	card := KanbanCard{Item: item, Expanded: v.expanded[item.ID]}
	results := make(map[string]protocol.AcceptanceItemResult, len(item.Acceptance))
	if item.AcceptanceResults != nil {
		for _, result := range item.AcceptanceResults.Items {
			results[result.Criterion] = result
		}
	}
	for _, criterion := range item.Acceptance {
		result, recorded := results[criterion]
		card.Acceptance = append(card.Acceptance, AcceptanceRow{
			Criterion: criterion,
			Met:       recorded && result.Met,
			Recorded:  recorded,
		})
	}
	if item.Review != nil {
		card.Review = &ReviewSummary{
			Verdict:    item.Review.Verdict,
			Reviewer:   item.Review.Reviewer,
			Note:       item.Review.Note,
			ReviewedAt: item.Review.ReviewedAt,
		}
	}
	card.Actions = []Button{{
		Label:   "Locate in Hex Map",
		Action:  ActionLocateInHexMap,
		WorkID:  item.ID,
		Fill:    TokenSurface,
		Text:    TokenTextPrimary,
		Enabled: strings.TrimSpace(item.ID) != "",
	}}
	return card
}

// kanbanCardHeight returns the height of a card, including its expanded
// acceptance list and review block.
func kanbanCardHeight(card KanbanCard) float64 {
	height := kanbanCardBaseHeight + kanbanCardPadding + kanbanCardActionHeight
	if card.Expanded {
		if len(card.Acceptance) > 0 {
			height += kanbanAcceptanceGap + float64(len(card.Acceptance))*kanbanRowHeight
		}
		if card.Review != nil {
			height += kanbanReviewLines * kanbanRowHeight
		}
	}
	return height
}

// layoutKanbanCardActions places the card actions along the card bottom.
func layoutKanbanCardActions(card *KanbanCard) {
	inner := card.Rect.Inset(kanbanCardPadding)
	y := card.Rect.Bottom() - kanbanCardPadding - kanbanCardActionHeight
	for i := range card.Actions {
		card.Actions[i].Rect = Rect{X: inner.X, Y: y, Width: inner.Width, Height: kanbanCardActionHeight}
		y -= kanbanCardActionHeight + kanbanAcceptanceGap
	}
}

// Click resolves one board click: card actions first, then column headers,
// then card bodies.
func (v *KanbanView) Click(p Point) Outcome {
	for i := range v.columns {
		column := v.columns[i]
		for j := range column.Cards {
			card := column.Cards[j]
			if button, ok := buttonAt(card.Actions, p); ok {
				return Outcome{Handled: true, Action: button.Action, WorkID: button.WorkID}
			}
		}
	}
	for i := range v.columns {
		column := v.columns[i]
		if !column.HeaderRect.Contains(p) {
			continue
		}
		collapsed := v.ToggleColumn(column.Status)
		return Outcome{Handled: true, Changed: true, Action: ActionToggleColumn, Status: column.Status, Collapsed: collapsed}
	}
	for i := range v.columns {
		column := v.columns[i]
		for j := range column.Cards {
			card := column.Cards[j]
			if !card.Rect.Contains(p) {
				continue
			}
			if !v.ToggleCard(card.Item.ID) {
				continue
			}
			return Outcome{Handled: true, Changed: true, Action: ActionToggleWorkCard, WorkID: card.Item.ID, Collapsed: !v.Expanded(card.Item.ID)}
		}
	}
	return Outcome{}
}

// Key handles a key press while the board is active.
func (v *KanbanView) Key(key string) Outcome {
	if key == KeyEscape && v.ClearStatusFilter() {
		return Outcome{Handled: true, Changed: true, Action: ActionClearFilter}
	}
	return Outcome{}
}

// Render emits the declarative draw commands of the board.
func (v *KanbanView) Render(int64) []DrawCommand {
	commands := make([]DrawCommand, 0, len(v.columns)*4)
	for _, column := range v.columns {
		commands = append(commands,
			roundRectCmd("kanban.column", column.Rect, kanbanColumnCorner, column.Style.Surface, 1, column.Style.Border, 1, LayerSurface),
			textCmd(
				"kanban.column.title",
				column.Title,
				Rect{X: column.Rect.X + 12, Y: column.Rect.Y + 10, Width: column.Rect.Width - 24, Height: 20},
				column.Style.Title,
				FontSizeBody,
				AlignLeft,
				LayerContent,
			),
			textCmd(
				"kanban.column.count",
				strconv.Itoa(column.Count),
				column.HeaderRect,
				column.Style.Accent,
				FontSizeButton,
				AlignRight,
				LayerContent,
			),
		)
		if column.Collapsed {
			continue
		}
		for _, card := range column.Cards {
			commands = append(commands, kanbanCardCommands(card)...)
		}
	}
	return commands
}

// cardMetaLine renders the one-line work meta of a board card.
func cardMetaLine(item protocol.WorkItem) string {
	return string(item.Status) + " / " + string(item.Priority) + " / " + string(item.WorkType)
}

// acceptanceToken returns the token of one acceptance row.
func acceptanceToken(row AcceptanceRow) Token {
	switch {
	case !row.Recorded:
		return TokenTextMuted
	case row.Met:
		return TokenSuccess
	default:
		return TokenDanger
	}
}

// kanbanCardCommands builds the draw commands of one board card.
func kanbanCardCommands(card KanbanCard) []DrawCommand {
	inner := card.Rect.Inset(kanbanCardPadding)
	commands := []DrawCommand{
		roundRectCmd("kanban.card", card.Rect, kanbanCardCorner, TokenElevated, 1, TokenHairline, 1, LayerContent),
		textCmd(
			"kanban.card.title",
			truncateText(card.Item.Title, 40),
			Rect{X: inner.X, Y: inner.Y, Width: inner.Width, Height: 20},
			TokenTextPrimary,
			FontSizeBody,
			AlignLeft,
			LayerContent,
		),
		textCmd(
			"kanban.card.meta",
			cardMetaLine(card.Item),
			Rect{X: inner.X, Y: inner.Y + 22, Width: inner.Width, Height: 16},
			TokenTextMuted,
			FontSizeMeta,
			AlignLeft,
			LayerContent,
		),
	}
	y := inner.Y + 42
	if card.Expanded {
		if len(card.Acceptance) > 0 {
			y += kanbanAcceptanceGap
		}
		for _, row := range card.Acceptance {
			rowRect := Rect{X: inner.X, Y: y, Width: inner.Width, Height: kanbanRowHeight}
			commands = append(commands,
				textCmd("kanban.card.acceptance", truncateText(row.Criterion, 34), rowRect, TokenTextSecondary, FontSizeMeta, AlignLeft, LayerContent),
				textCmd("kanban.card.acceptance.state", acceptanceLabel(row), rowRect, acceptanceToken(row), FontSizeMeta, AlignRight, LayerContent),
			)
			y += kanbanRowHeight
		}
		if card.Review != nil {
			reviewRect := Rect{X: inner.X, Y: y, Width: inner.Width, Height: kanbanRowHeight}
			commands = append(commands,
				textCmd("kanban.card.review", "Review: "+string(card.Review.Verdict), reviewRect, TokenReview, FontSizeMeta, AlignLeft, LayerContent),
				textCmd("kanban.card.reviewer", truncateText(card.Review.Reviewer, 24), reviewRect, TokenTextMuted, FontSizeMeta, AlignRight, LayerContent),
			)
			y += kanbanRowHeight
			if strings.TrimSpace(card.Review.Note) != "" {
				commands = append(commands, textCmd(
					"kanban.card.review.note",
					truncateText(card.Review.Note, 44),
					Rect{X: inner.X, Y: y, Width: inner.Width, Height: kanbanRowHeight},
					TokenTextMuted,
					FontSizeMeta,
					AlignLeft,
					LayerContent,
				))
			}
			y += kanbanRowHeight
		}
	}
	for _, action := range card.Actions {
		fill := TokenSurface
		textToken := TokenTextPrimary
		if !action.Enabled {
			fill = TokenTrackBg
			textToken = TokenTextMuted
		}
		commands = append(commands,
			roundRectCmd("kanban.card.action", action.Rect, 8, fill, 1, TokenHairline, 1, LayerContent),
			textCmd("kanban.card.action.label", action.Label, action.Rect, textToken, FontSizeButton, AlignCenter, LayerContent),
		)
	}
	return commands
}

// acceptanceLabel renders the recorded state of an acceptance row.
func acceptanceLabel(row AcceptanceRow) string {
	switch {
	case !row.Recorded:
		return "pending"
	case row.Met:
		return "met"
	default:
		return "missed"
	}
}
