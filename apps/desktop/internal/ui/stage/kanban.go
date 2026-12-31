package stage

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Kanban layout metrics. The board keeps kanbanPadding to every edge of the
// stage and between its columns, so a column past the edge starts right behind it. A column is a tray that keeps kanbanGutter around its cards on the
// left, the right and the bottom, and the scroll bar of a column lives in the
// right one.
const (
	kanbanPadding            = 16.0
	kanbanColumnGap          = kanbanPadding
	kanbanColumnCorner       = 12.0
	kanbanCollapsedWidth     = 48.0
	kanbanColumnMinWidth     = 212.0
	kanbanColumnMaxWidth     = 340.0
	kanbanGutter             = 8.0
	kanbanHeaderHeight       = 44.0
	kanbanHeaderText         = 20.0
	kanbanHeaderDotRadius    = 4.0
	kanbanHeaderToggleSize   = 20.0
	kanbanLabelGap           = 8.0
	kanbanCardGap            = 8.0
	kanbanCardPadding        = 16.0
	kanbanCardCorner         = 10.0
	kanbanCardActionHeight   = 28.0
	kanbanCardTitleLines     = 2
	kanbanCardTitleHeight    = 20.0
	kanbanCardChipHeight     = 20.0
	kanbanCardChipPadding    = 4.0
	kanbanChipRowGap         = 4.0
	kanbanChipGap            = 4.0
	kanbanCardAvatar         = 20.0
	kanbanCardRowGap         = 8.0
	kanbanCardTrackWidth     = 32.0
	kanbanProgressIconSize   = 13.0
	kanbanRowHeight          = 20.0
	kanbanReviewLines        = 2
	kanbanAcceptanceMaxLines = 3
	kanbanAcceptanceIndent   = 10.0
	kanbanChipCorner         = 5.0
	kanbanScrollbarThickness = 6.0
	kanbanScrollbarMinThumb  = 24.0
	kanbanScrollStep         = 96.0
	kanbanEmptyCardWidth     = 380.0
	kanbanEmptyCardHeight    = 176.0
	kanbanEmptyBadgeRadius   = 18.0
	kanbanEmptyBadgeHeight   = 46.0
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
	Status protocol.WorkStatus
	Title  Token
	Accent Token
}

// KanbanColumnStyle returns the token styling of a lifecycle column.
func KanbanColumnStyle(status protocol.WorkStatus) ColumnStyle {
	style := ColumnStyle{
		Status: status,
		Title:  TokenTextPrimary,
		Accent: TokenTextMuted,
	}
	switch status {
	case protocol.WorkStatusInProgress:
		style.Accent = TokenHoney
	case protocol.WorkStatusReview:
		style.Accent = TokenReview
	case protocol.WorkStatusBlocked:
		style.Accent = TokenDanger
	case protocol.WorkStatusDone:
		style.Accent = TokenSuccess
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

// KanbanColumn is one rendered lifecycle column. Rect is the column surface in
// viewport coordinates, ViewportRect is the card viewport below the header, and
// ScrollY carries the vertical scroll offset applied to the column cards.
type KanbanColumn struct {
	Status       protocol.WorkStatus
	Title        string
	Collapsed    bool
	Count        int
	HeaderRect   Rect
	Rect         Rect
	ViewportRect Rect
	ScrollY      float64
	MaxScrollY   float64
	Style        ColumnStyle
	Cards        []KanbanCard
}

// KanbanView renders the five-column work board.
type KanbanView struct {
	items           []protocol.WorkItem
	bounds          Rect
	expanded        map[string]bool
	columnCollapsed map[protocol.WorkStatus]bool
	statusFilter    map[protocol.WorkStatus]bool
	columns         []KanbanColumn
	scrollX         float64
	maxScrollX      float64
	scrollY         map[protocol.WorkStatus]float64
	maxScrollY      map[protocol.WorkStatus]float64
	// lastExpanded names the card the user opened last, or the empty string
	// while no card is expanded. The board opens one native Inspector, so this
	// is the card the Inspect control names rather than the first card column
	// order happens to lay out.
	lastExpanded string
	// locale selects the language of the empty-state guidance this board draws.
	locale i18n.Locale
}

// SetLocale selects the display language of the board's guidance text.
func (v *KanbanView) SetLocale(locale i18n.Locale) {
	v.locale = i18n.Normalize(string(locale))
}

// NewKanbanView returns a board whose done column starts collapsed in rail mode.
func NewKanbanView() *KanbanView {
	return &KanbanView{
		locale:          i18n.LocaleEN,
		expanded:        make(map[string]bool),
		columnCollapsed: map[protocol.WorkStatus]bool{protocol.WorkStatusDone: true},
		statusFilter:    make(map[protocol.WorkStatus]bool),
		scrollY:         make(map[protocol.WorkStatus]float64),
		maxScrollY:      make(map[protocol.WorkStatus]float64),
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

// NavigationHeight reserves a fixed jump row above horizontally scrolling columns.
func (v *KanbanView) NavigationHeight() float64 {
	if v.maxScrollX > 0 && v.bounds.Width < 720 && v.bounds.Height >= 250 {
		return 38
	}
	return 0
}

// ScrollX returns the horizontal scroll offset of the board in pixels.
func (v *KanbanView) ScrollX() float64 { return v.scrollX }

// MaxScrollX returns how far the board can scroll horizontally. It is zero
// while every column fits inside the viewport.
func (v *KanbanView) MaxScrollX() float64 { return v.maxScrollX }

// ScrollHorizontal moves the board horizontally by delta pixels, clamped to the
// scrollable range, and reports whether the offset changed.
func (v *KanbanView) ScrollHorizontal(delta float64) bool {
	if delta == 0 || math.IsNaN(delta) {
		return false
	}
	next := clampRange(v.scrollX+delta, 0, v.maxScrollX)
	if next == v.scrollX {
		return false
	}
	v.scrollX = next
	v.relayout()
	return true
}

// ScrollY returns the vertical scroll offset of one column in pixels.
func (v *KanbanView) ScrollY(status protocol.WorkStatus) float64 { return v.scrollY[status] }

// MaxScrollY returns how far one column can scroll vertically. It is zero while
// every card of the column fits inside its viewport.
func (v *KanbanView) MaxScrollY(status protocol.WorkStatus) float64 { return v.maxScrollY[status] }

// ScrollColumn moves one column vertically by delta pixels, clamped to the
// scrollable range, and reports whether the offset changed.
func (v *KanbanView) ScrollColumn(status protocol.WorkStatus, delta float64) bool {
	if delta == 0 || math.IsNaN(delta) {
		return false
	}
	if !v.columnExpandable(status) {
		return false
	}
	previous := v.scrollY[status]
	next := clampRange(previous+delta, 0, v.maxScrollY[status])
	if next == previous {
		return false
	}
	if v.scrollY == nil {
		v.scrollY = make(map[protocol.WorkStatus]float64)
	}
	v.scrollY[status] = next
	v.relayout()
	return true
}

// columnExpandable reports whether status is currently laid out as an expanded
// card column.
func (v *KanbanView) columnExpandable(status protocol.WorkStatus) bool {
	for _, column := range v.columns {
		if column.Status == status {
			return !column.Collapsed
		}
	}
	return false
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
	if v.expanded[workID] {
		// The card the user just opened is the one the single native Inspector
		// names, whatever the column order of the board is.
		v.lastExpanded = workID
	} else if v.lastExpanded == workID {
		v.lastExpanded = v.otherExpandedCard(workID)
	}
	v.relayout()
	return true
}

// otherExpandedCard names one card that is still expanded after the most
// recently expanded one collapsed, in board order, or the empty string while
// nothing else is open. It reads the layout of the frame before the toggle:
// only the card that toggled changed state, and that card is excluded by id.
func (v *KanbanView) otherExpandedCard(except string) string {
	for _, column := range v.columns {
		for _, card := range column.Cards {
			if card.Expanded && card.Item.ID != except {
				return card.Item.ID
			}
		}
	}
	return ""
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

// Card returns the rendered card of one work item. A native overlay that
// inspects a card reads it here, so the inspector paints the card the board laid
// out on the same frame instead of a second copy of the board state.
func (v *KanbanView) Card(workID string) (KanbanCard, bool) {
	for _, column := range v.columns {
		for _, card := range column.Cards {
			if card.Item.ID == workID {
				return card, true
			}
		}
	}
	return KanbanCard{}, false
}

// ExpandedCard returns the card the user expanded last, which is the card the
// board's Inspect control inspects: the board opens one native Inspector, so it
// names the card the user just opened rather than the first one in column
// order. A card the board no longer holds, and a board whose last expanded card
// collapsed, fall back to the first card still expanded.
func (v *KanbanView) ExpandedCard() (KanbanCard, bool) {
	if workID := v.lastExpanded; workID != "" && v.expanded[workID] {
		if card, ok := v.Card(workID); ok {
			return card, true
		}
	}
	for _, column := range v.columns {
		for _, card := range column.Cards {
			if card.Expanded {
				return card, true
			}
		}
	}
	return KanbanCard{}, false
}

// ToggleColumn flips the collapsed state of a lifecycle column and returns the
// new collapsed state.
func (v *KanbanView) ToggleColumn(status protocol.WorkStatus) bool {
	v.columnCollapsed[status] = !v.columnCollapsed[status]
	if v.columnCollapsed[status] {
		delete(v.scrollY, status)
	}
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

// isEmptyBoard reports whether the board holds no work to show.
func (v *KanbanView) isEmptyBoard() bool {
	return len(v.items) == 0 || len(v.columns) == 0
}

// relayout recomputes the responsive column widths, card rectangles and scroll
// extents. Columns keep a readable minimum width and scroll horizontally when
// the viewport cannot hold them; each column scrolls its cards vertically.
func (v *KanbanView) relayout() {
	if v.scrollY == nil {
		v.scrollY = make(map[protocol.WorkStatus]float64)
	}
	if v.maxScrollY == nil {
		v.maxScrollY = make(map[protocol.WorkStatus]float64)
	}
	statuses := v.visibleStatuses()
	visibleSet := make(map[protocol.WorkStatus]bool, len(statuses))
	for _, st := range statuses {
		visibleSet[st] = true
	}
	for st := range v.scrollY {
		if !visibleSet[st] {
			delete(v.scrollY, st)
			delete(v.maxScrollY, st)
		}
	}
	v.columns = make([]KanbanColumn, 0, len(statuses))
	if len(statuses) == 0 {
		v.scrollX = 0
		v.maxScrollX = 0
		return
	}
	collapsedCount := 0
	for _, status := range statuses {
		if v.columnCollapsed[status] {
			collapsedCount++
		}
	}
	expandedCount := len(statuses) - collapsedCount
	gaps := kanbanColumnGap * float64(len(statuses)-1)
	inner := v.bounds.Width - 2*kanbanPadding
	flexible := inner - gaps - float64(collapsedCount)*kanbanCollapsedWidth
	expandedWidth := kanbanColumnMinWidth
	if expandedCount > 0 {
		expandedWidth = math.Min(flexible/float64(expandedCount), kanbanColumnMaxWidth)
		if expandedWidth < kanbanColumnMinWidth {
			// The columns do not fit side by side. As many as do fill the board
			// edge to edge, so the last one in view is never cut in half.
			whole := math.Max(1, math.Floor((inner+kanbanColumnGap)/(kanbanColumnMinWidth+kanbanColumnGap)))
			expandedWidth = math.Max(kanbanColumnMinWidth, (inner-kanbanColumnGap*(whole-1))/whole)
		}
	}
	contentWidth := 2*kanbanPadding + gaps
	for _, status := range statuses {
		if v.columnCollapsed[status] {
			contentWidth += kanbanCollapsedWidth
			continue
		}
		contentWidth += expandedWidth
	}
	v.maxScrollX = math.Max(0, contentWidth-v.bounds.Width)
	if v.maxScrollX < 1 {
		// Column widths that divide the board carry float noise, not a scroll.
		v.maxScrollX = 0
	}
	if v.bounds.Width <= 0 || v.bounds.Height <= 0 || len(v.items) == 0 {
		// A canvas without area or an empty board has nothing to scroll.
		v.maxScrollX = 0
	}
	v.scrollX = clampRange(v.scrollX, 0, v.maxScrollX)
	offset := 0.0
	if contentWidth < v.bounds.Width {
		offset = (v.bounds.Width - contentWidth) / 2
	}
	height := math.Max(0, v.bounds.Height-2*kanbanPadding-v.NavigationHeight())
	x := v.bounds.X + kanbanPadding + offset - v.scrollX
	y := v.bounds.Y + kanbanPadding + v.NavigationHeight()
	for _, status := range statuses {
		collapsed := v.columnCollapsed[status]
		width := expandedWidth
		if collapsed {
			width = kanbanCollapsedWidth
		}
		headerHeight := math.Min(kanbanHeaderHeight, height)
		rect := Rect{X: x, Y: y, Width: width, Height: height}
		header := Rect{X: x, Y: y, Width: width, Height: headerHeight}
		viewport := Rect{
			X:      x,
			Y:      y + headerHeight,
			Width:  width,
			Height: math.Max(0, height-headerHeight-kanbanGutter),
		}
		column := KanbanColumn{
			Status:       status,
			Title:        columnTitle(status),
			Collapsed:    collapsed,
			Count:        len(v.matchingItems(status)),
			Rect:         rect,
			HeaderRect:   header,
			ViewportRect: viewport,
			Style:        KanbanColumnStyle(status),
		}
		if collapsed {
			delete(v.maxScrollY, status)
		} else {
			column.Cards = v.layoutCards(status, &column)
		}
		v.columns = append(v.columns, column)
		x += width + kanbanColumnGap
	}
}

// layoutCards stacks the cards of one status column top to bottom inside the
// column viewport and records the resulting vertical scroll extents.
func (v *KanbanView) layoutCards(status protocol.WorkStatus, column *KanbanColumn) []KanbanCard {
	items := v.matchingItems(status)
	cards := make([]KanbanCard, 0, len(items))
	cardX := column.Rect.X + kanbanGutter
	cardWidth := math.Max(0, column.Rect.Width-2*kanbanGutter)
	contentHeight := 0.0
	for _, item := range items {
		card := v.buildCard(item)
		card.Rect = Rect{X: cardX, Width: cardWidth}
		card.Rect.Height = kanbanCardHeight(card)
		contentHeight += card.Rect.Height + kanbanCardGap
		cards = append(cards, card)
	}
	// The gutter of the column already stands under the last card.
	maxScroll := math.Max(0, contentHeight-kanbanCardGap-column.ViewportRect.Height)
	if column.ViewportRect.Height <= 0 {
		maxScroll = 0
	}
	v.maxScrollY[status] = maxScroll
	offset := clampRange(v.scrollY[status], 0, maxScroll)
	v.scrollY[status] = offset
	column.ScrollY = offset
	column.MaxScrollY = maxScroll
	cardsY := column.ViewportRect.Y - offset
	for i := range cards {
		cards[i].Rect.Y = cardsY
		layoutKanbanCardActions(&cards[i])
		cardsY += cards[i].Rect.Height + kanbanCardGap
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
	if card.Expanded {
		card.Actions = []Button{{
			Label:   "Locate in Hex Map",
			Action:  ActionLocateInHexMap,
			WorkID:  item.ID,
			Fill:    TokenSurface,
			Text:    TokenTextPrimary,
			Enabled: strings.TrimSpace(item.ID) != "",
		}}
	}
	return card
}

// kanbanCardHeight returns the height of a card of its width, including its
// expanded acceptance list, review block and actions.
func kanbanCardHeight(card KanbanCard) float64 {
	height := kanbanCardDetailTop(card) + kanbanCardPadding
	if card.Expanded {
		if len(card.Acceptance) > 0 {
			height += kanbanCardRowGap + kanbanAcceptanceRowsHeight(card)
		}
		if card.Review != nil {
			height += kanbanReviewLines * kanbanRowHeight
		}
	}
	return height + float64(len(card.Actions))*(kanbanCardRowGap+kanbanCardActionHeight)
}

// kanbanAcceptanceRowsHeight returns the stacked height of the acceptance rows
// of a card. An expanded card wraps a criterion instead of clipping it, so a
// row is as tall as the lines it wraps to and the cards under it never overlap.
func kanbanAcceptanceRowsHeight(card KanbanCard) float64 {
	_, contentWidth := kanbanCardContent(card.Rect)
	height := 0.0
	for _, row := range card.Acceptance {
		height += float64(max(1, len(kanbanAcceptanceLines(row, contentWidth)))) * kanbanRowHeight
	}
	return height
}

// kanbanAcceptanceStateWidth returns the room the state label of an acceptance
// row reserves at its right edge.
func kanbanAcceptanceStateWidth(label string, contentWidth float64) float64 {
	return math.Max(0, math.Min(textWidth(label, FontSizeMeta)+2, contentWidth*0.4))
}

// kanbanAcceptanceCriterionWidth returns the width left for the criterion of an
// acceptance row once its state label and its marker are placed.
func kanbanAcceptanceCriterionWidth(stateWidth, contentWidth float64) float64 {
	return math.Max(0, contentWidth-kanbanAcceptanceIndent-stateWidth-kanbanLabelGap)
}

// kanbanAcceptanceLines returns the criterion lines of one acceptance row of an
// expanded card. Wrapping gives a criterion more room to read than the single
// clipped line it used to get, and stays bounded so one long criterion cannot
// push the rest of the column out of reach.
func kanbanAcceptanceLines(row AcceptanceRow, contentWidth float64) []string {
	stateWidth := kanbanAcceptanceStateWidth(acceptanceLabel(row), contentWidth)
	width := kanbanAcceptanceCriterionWidth(stateWidth, contentWidth)
	if width <= 0 {
		return nil
	}
	return wrapTextWidth(row.Criterion, width, FontSizeMeta, kanbanAcceptanceMaxLines)
}

// kanbanCardTitle returns the lines of the title of a card.
func kanbanCardTitle(card KanbanCard) []string {
	_, width := kanbanCardContent(card.Rect)
	return wrapTextWidth(card.Item.Title, width, FontSizeBody, kanbanCardTitleLines)
}

// kanbanHasFooter reports whether a board card carries an assigned owner/worker
// or acceptance criteria progress. Unassigned cards with no criteria collapse
// their footer row so columns stack tightly in a variable-height waterfall.
func kanbanHasFooter(card KanbanCard) bool {
	return strings.TrimSpace(card.Item.Owner) != "" ||
		strings.TrimSpace(card.Item.WorkerSessionID) != "" ||
		len(card.Acceptance) > 0
}

// kanbanCardDetailTop returns how far below the top of a card the expanded
// details begin: under the title, the kind of work, and (when present) the
// owner/progress footer row.
func kanbanCardDetailTop(card KanbanCard) float64 {
	top := kanbanCardPadding + float64(max(1, len(kanbanCardTitle(card))))*kanbanCardTitleHeight
	if card.Expanded {
		top += kanbanCardRowGap + kanbanCardChipHeight*2 + kanbanChipRowGap
	} else if card.Item.Risk == protocol.RiskHigh || card.Item.Priority == protocol.PriorityHigh || card.Item.Priority == protocol.PriorityUrgent {
		top += kanbanCardRowGap + kanbanCardChipHeight
	}
	if kanbanHasFooter(card) {
		top += kanbanCardRowGap + kanbanCardAvatar
	}
	return top
}

// layoutKanbanCardActions places the card actions along the card bottom.
func layoutKanbanCardActions(card *KanbanCard) {
	contentX, contentWidth := kanbanCardContent(card.Rect)
	y := card.Rect.Bottom() - kanbanCardPadding - kanbanCardActionHeight
	for i := range card.Actions {
		// A button is as wide as its label, not as wide as the card.
		width := math.Min(contentWidth, textWidth(card.Actions[i].Label, FontSizeButton)+20)
		card.Actions[i].Rect = Rect{X: contentX, Y: y, Width: width, Height: kanbanCardActionHeight}
		y -= kanbanCardActionHeight + kanbanCardRowGap
	}
}

// kanbanCardContent returns the left edge and width of the text column inside a
// card, which stands the same padding away from both sides.
func kanbanCardContent(card Rect) (float64, float64) {
	return card.X + kanbanCardPadding, math.Max(0, card.Width-2*kanbanCardPadding)
}

// Click resolves one board click: card actions first, then column headers,
// then card bodies.
func (v *KanbanView) Click(p Point) Outcome {
	if v.isEmptyBoard() {
		return Outcome{}
	}
	for i := range v.columns {
		column := v.columns[i]
		if !column.Rect.Contains(p) {
			continue
		}
		if column.Collapsed || column.HeaderRect.Contains(p) {
			collapsed := v.ToggleColumn(column.Status)
			return Outcome{Handled: true, Changed: true, Action: ActionToggleColumn, Status: column.Status, Collapsed: collapsed}
		}
		if !column.ViewportRect.Contains(p) {
			continue
		}
		for j := range column.Cards {
			card := column.Cards[j]
			visible, ok := intersectRect(card.Rect, column.ViewportRect)
			if !ok || !visible.Contains(p) {
				continue
			}
			if button, ok := buttonAt(card.Actions, p); ok {
				return Outcome{Handled: true, Action: button.Action, WorkID: button.WorkID}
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
	switch key {
	case KeyEscape:
		if v.ClearStatusFilter() {
			return Outcome{Handled: true, Changed: true, Action: ActionClearFilter}
		}
	case "left":
		if v.isEmptyBoard() {
			return Outcome{}
		}
		if v.ScrollHorizontal(-kanbanScrollStep) {
			return Outcome{Handled: true, Changed: true}
		}
	case "right":
		if v.isEmptyBoard() {
			return Outcome{}
		}
		if v.ScrollHorizontal(kanbanScrollStep) {
			return Outcome{Handled: true, Changed: true}
		}
	}
	return Outcome{}
}

// Render emits the declarative draw commands of the board. Only the parts that
// intersect the viewport are emitted, so cards never paint outside their column.
func (v *KanbanView) Render(int64) []DrawCommand {
	if v.bounds.Width <= 0 || v.bounds.Height <= 0 {
		return nil
	}
	if v.isEmptyBoard() {
		return finalizeStageCommands(v.emptyBoardCommands())
	}
	commands := make([]DrawCommand, 0, len(v.columns)*12)
	for _, column := range v.columns {
		commands = append(commands, clipKanbanCommands(kanbanColumnCommands(column), v.bounds)...)
	}
	commands = append(commands, v.horizontalScrollbarCommands()...)
	return finalizeStageCommands(commands)
}

// kanbanTrayOpacity is how much of its status colour the tray of a column shows.
const kanbanTrayOpacity = 0.08

// kanbanColumnCommands builds the draw commands of one column.
func kanbanColumnCommands(column KanbanColumn) []DrawCommand {
	if column.Rect.Width <= 0 || column.Rect.Height <= 0 {
		return nil
	}
	commands := []DrawCommand{
		roundRectCmd("kanban.column", column.Rect, kanbanColumnCorner, column.Style.Accent, kanbanTrayOpacity, TokenNone, 0, LayerSurface),
	}
	if column.Collapsed {
		return append(commands, clipKanbanCommands(kanbanCollapsedColumnCommands(column), column.Rect)...)
	}
	commands = append(commands, clipKanbanCommands(kanbanColumnHeaderCommands(column), column.Rect)...)
	if column.Count == 0 {
		commands = append(commands, kanbanColumnEmptyCommands(column)...)
	}
	for _, card := range column.Cards {
		commands = append(commands, kanbanCardViewCommands(card, column)...)
	}
	commands = append(commands, kanbanColumnScrollbarCommands(column)...)
	return commands
}

// kanbanColumnHeaderCommands builds the status dot, the title, the count and the
// collapse toggle of an expanded column header. It keeps the left and right
// edges of the text inside the cards under it.
func kanbanColumnHeaderCommands(column KanbanColumn) []DrawCommand {
	header := column.HeaderRect
	left, width := kanbanCardContent(Rect{X: header.X + kanbanGutter, Width: header.Width - 2*kanbanGutter})
	if width <= 0 || header.Height <= 0 {
		return nil
	}
	textY := header.Y + (header.Height-kanbanHeaderText)/2
	toggle := Rect{X: left + width - kanbanHeaderToggleSize, Y: textY, Width: kanbanHeaderToggleSize, Height: kanbanHeaderText}
	countLabel := strconv.Itoa(column.Count)
	countWidth := math.Max(kanbanCardChipHeight, textWidth(countLabel, FontSizeMeta)+2*kanbanCardChipPadding)
	titleX := left + 2*kanbanHeaderDotRadius + kanbanLabelGap
	title := truncateTextWidth(column.Title, toggle.X-2*kanbanLabelGap-countWidth-titleX, FontSizeBody)
	titleWidth := min(textWidth(title, FontSizeBody)+4, toggle.X-2*kanbanLabelGap-countWidth-titleX)
	count := Rect{
		X:      titleX + titleWidth + kanbanLabelGap,
		Y:      header.Y + (header.Height-kanbanCardChipHeight)/2,
		Width:  countWidth,
		Height: kanbanCardChipHeight,
	}
	return []DrawCommand{
		circleCmd(
			"kanban.column.dot",
			Point{X: left + kanbanHeaderDotRadius, Y: header.Y + header.Height/2},
			kanbanHeaderDotRadius,
			column.Style.Accent,
			1,
			TokenNone,
			0,
			LayerContent,
		),
		textCmd("kanban.column.title", title, Rect{X: titleX, Y: textY, Width: titleWidth, Height: kanbanHeaderText},
			column.Style.Title, FontSizeBody, AlignLeft, LayerContent),
		roundRectCmd("kanban.column.count.pill", count, kanbanCardChipHeight/2, column.Style.Accent, 0.2, TokenNone, 0, LayerContent),
		textCmd("kanban.column.count", countLabel, count, column.Style.Title, FontSizeMeta, AlignCenter, LayerContent),
		textCmd("kanban.column.toggle", kanbanToggleGlyph(false), toggle, TokenTextMuted, FontSizeBody, AlignRight, LayerContent),
	}
}

// kanbanToggleGlyph returns the sign drawn on a column toggle: a plus marks a
// collapsed rail that expands, a minus an expanded column that folds.
func kanbanToggleGlyph(collapsed bool) string {
	if collapsed {
		return "+"
	}
	return "-"
}

// kanbanCollapsedColumnCommands builds the narrow rail of a collapsed column:
// its dot on the line of the other headers, then its title, its count and the
// sign that unfolds it.
func kanbanCollapsedColumnCommands(column KanbanColumn) []DrawCommand {
	rect := column.Rect
	commands := []DrawCommand{circleCmd(
		"kanban.column.dot",
		Point{X: rect.X + rect.Width/2, Y: rect.Y + column.HeaderRect.Height/2},
		kanbanHeaderDotRadius,
		column.Style.Accent,
		1,
		TokenNone,
		0,
		LayerContent,
	)}
	y := rect.Y + column.HeaderRect.Height
	for _, line := range []struct {
		tag, text string
		token     Token
	}{
		{"kanban.column.title", column.Title, column.Style.Title},
		{"kanban.column.count", strconv.Itoa(column.Count), TokenTextMuted},
		{"kanban.column.toggle", kanbanToggleGlyph(true), TokenTextMuted},
	} {
		commands = append(commands, textCmd(line.tag, truncateTextWidth(line.text, rect.Width, FontSizeMeta),
			Rect{X: rect.X, Y: y, Width: rect.Width, Height: kanbanRowHeight}, line.token, FontSizeMeta, AlignCenter, LayerContent))
		y += kanbanRowHeight
	}
	return commands
}

// kanbanColumnEmptyCommands says that a column is empty, where its first card
// would start.
func kanbanColumnEmptyCommands(column KanbanColumn) []DrawCommand {
	left, width := kanbanCardContent(Rect{X: column.Rect.X + kanbanGutter, Width: column.Rect.Width - 2*kanbanGutter})
	rect := Rect{
		X:      left,
		Y:      column.ViewportRect.Y,
		Width:  width,
		Height: kanbanRowHeight,
	}
	if rect.Width <= 0 || rect.Bottom() > column.ViewportRect.Bottom() {
		return nil
	}
	return []DrawCommand{textCmd("kanban.column.empty", truncateTextWidth("No work items", rect.Width, FontSizeMeta),
		rect, TokenTextMuted, FontSizeMeta, AlignLeft, LayerContent)}
}

// kanbanColumnScrollbarCommands draws the thin vertical scroll indicator of a
// column whose cards overflow its viewport.
func kanbanColumnScrollbarCommands(column KanbanColumn) []DrawCommand {
	if column.Collapsed || column.MaxScrollY <= 0 {
		return nil
	}
	viewport := column.ViewportRect
	trackHeight := viewport.Height - 12
	if trackHeight < kanbanScrollbarMinThumb {
		return nil
	}
	track := Rect{
		X:      column.Rect.Right() - (kanbanGutter+kanbanScrollbarThickness)/2,
		Y:      viewport.Y + 6,
		Width:  kanbanScrollbarThickness,
		Height: trackHeight,
	}
	thumbHeight := trackHeight * (viewport.Height / (viewport.Height + column.MaxScrollY))
	thumbHeight = clampRange(thumbHeight, kanbanScrollbarMinThumb, trackHeight)
	progress := column.ScrollY / column.MaxScrollY
	thumb := Rect{
		X:      track.X,
		Y:      track.Y + (trackHeight-thumbHeight)*progress,
		Width:  track.Width,
		Height: thumbHeight,
	}
	return []DrawCommand{
		roundRectCmd("kanban.column.scrollbar", track, kanbanScrollbarThickness/2, TokenTrackBg, 0.75, TokenNone, 0, LayerContent),
		roundRectCmd("kanban.column.scrollbar.thumb", thumb, kanbanScrollbarThickness/2, TokenBorder, 1, TokenNone, 0, LayerContent),
	}
}

// horizontalScrollbarCommands draws the board scrollbar shown while the columns
// overflow the viewport horizontally.
func (v *KanbanView) horizontalScrollbarCommands() []DrawCommand {
	if v.maxScrollX <= 0 {
		return nil
	}
	if v.bounds.Height < 2*kanbanPadding+kanbanScrollbarThickness {
		return nil
	}
	trackWidth := v.bounds.Width - 2*kanbanPadding
	if trackWidth <= kanbanScrollbarMinThumb {
		return nil
	}
	track := Rect{
		X:      v.bounds.X + kanbanPadding,
		Y:      v.bounds.Bottom() - (kanbanPadding+kanbanScrollbarThickness)/2,
		Width:  trackWidth,
		Height: kanbanScrollbarThickness,
	}
	if track.Y < v.bounds.Y {
		return nil
	}
	thumbWidth := trackWidth * (v.bounds.Width / (v.bounds.Width + v.maxScrollX))
	thumbWidth = clampRange(thumbWidth, kanbanScrollbarMinThumb, trackWidth)
	progress := v.scrollX / v.maxScrollX
	thumb := Rect{
		X:      track.X + (trackWidth-thumbWidth)*progress,
		Y:      track.Y,
		Width:  thumbWidth,
		Height: track.Height,
	}
	return []DrawCommand{
		roundRectCmd("kanban.scrollbar", track, kanbanScrollbarThickness/2, TokenTrackBg, 0.8, TokenNone, 0, LayerChrome),
		roundRectCmd("kanban.scrollbar.thumb", thumb, kanbanScrollbarThickness/2, TokenBorder, 1, TokenNone, 0, LayerChrome),
	}
}

// emptyBoardCommands builds the centered guidance card of a board with no work.
func (v *KanbanView) emptyBoardCommands() []DrawCommand {
	width := math.Min(kanbanEmptyCardWidth, math.Max(0, v.bounds.Width-2*kanbanPadding))
	height := math.Min(kanbanEmptyCardHeight, math.Max(0, v.bounds.Height-2*kanbanPadding))
	if width < 96 || height < 72 {
		return nil
	}
	rect := Rect{
		X:      v.bounds.X + (v.bounds.Width-width)/2,
		Y:      v.bounds.Y + (v.bounds.Height-height)/2,
		Width:  width,
		Height: height,
	}
	commands := []DrawCommand{
		roundRectCmd("kanban.empty", rect, kanbanCardCorner, TokenSurface, 1, TokenHairline, 1, LayerSurface),
	}
	emptyTitle := i18n.T(v.locale, "No work items yet")
	emptyBody := i18n.T(v.locale, "The tasks your agents track show up here, from Open to Done.")
	emptyHint := i18n.T(v.locale, "Start a session and ask for a plan.")
	if len(v.items) > 0 && len(v.columns) == 0 {
		emptyTitle = i18n.T(v.locale, "No matching columns")
		emptyBody = i18n.T(v.locale, "Clear the active status filter to show board columns.")
		emptyHint = i18n.T(v.locale, "Press Esc to reset filters.")
	}
	innerWidth := rect.Width - 2*kanbanPadding
	rows := []kanbanEmptyRow{
		{"kanban.empty.title", emptyTitle, TokenTextPrimary, FontSizeTitle, 22},
	}
	rows = append(rows, wrapEmptyRow(kanbanEmptyRow{"kanban.empty.body", emptyBody, TokenTextSecondary, FontSizeBody, 18}, innerWidth, 3)...)
	rows = append(rows, kanbanEmptyRow{"kanban.empty.hint", emptyHint, TokenTextMuted, FontSizeMeta, 16})
	badge := kanbanEmptyBadgeHeight
	included := rows
	for len(included) > 0 {
		if badge+kanbanEmptyRowsHeight(included) <= height {
			break
		}
		if len(included) > 1 {
			included = included[:len(included)-1]
			continue
		}
		if badge > 0 {
			badge = 0
			continue
		}
		included = nil
	}
	y := rect.Y + (height-(badge+kanbanEmptyRowsHeight(included)))/2
	if badge > 0 {
		center := Point{X: rect.Center().X, Y: y + kanbanEmptyBadgeRadius}
		commands = append(commands, polygonCmd(
			"kanban.empty.badge",
			HexLayout{Radius: kanbanEmptyBadgeRadius}.Vertices(center),
			TokenHoney,
			0.16,
			TokenHoney,
			1,
			LayerContent,
		))
		y += badge
	}
	for _, row := range included {
		commands = append(commands, textCmd(
			row.tag,
			row.text,
			Rect{X: rect.X + kanbanPadding, Y: y, Width: rect.Width - 2*kanbanPadding, Height: row.height},
			row.token,
			row.size,
			AlignCenter,
			LayerContent,
		))
		y += row.height
	}
	return commands
}

// wrapEmptyRow breaks one caption row into lines that fit maxWidth, so a long
// empty-state sentence wraps instead of ending mid-word. The first line keeps
// the row tag existing tests and hosts look for; continuation lines get a
// numbered suffix.
func wrapEmptyRow(row kanbanEmptyRow, maxWidth float64, maxLines int) []kanbanEmptyRow {
	lines := wrapTextWidth(row.text, maxWidth, row.size, maxLines)
	if len(lines) <= 1 {
		return []kanbanEmptyRow{row}
	}
	wrapped := make([]kanbanEmptyRow, 0, len(lines))
	lineHeight := row.size * 1.35
	for i, line := range lines {
		part := row
		part.text = line
		part.height = lineHeight
		if i > 0 {
			part.tag = fmt.Sprintf("%s.line%d", row.tag, i+1)
		}
		wrapped = append(wrapped, part)
	}
	return wrapped
}

// kanbanEmptyRow is one caption row of the board empty state.
type kanbanEmptyRow struct {
	tag    string
	text   string
	token  Token
	size   float64
	height float64
}

// kanbanEmptyRowsHeight returns the stacked height of the empty-state text rows.
func kanbanEmptyRowsHeight(rows []kanbanEmptyRow) float64 {
	total := 0.0
	for _, row := range rows {
		total += row.height
	}
	return total
}

// kanbanCardViewCommands emits the commands of one card, clipped to the column
// viewport. Cards that scrolled fully out of view emit nothing.
func kanbanCardViewCommands(card KanbanCard, column KanbanColumn) []DrawCommand {
	if _, ok := intersectRect(card.Rect, column.ViewportRect); !ok {
		return nil
	}
	return clipKanbanCommands(kanbanCardCommands(card), column.ViewportRect)
}

// clipKanbanCommands trims the primitives of one group to clip. Rounded rects
// are intersected with the clip and dropped once nothing is left; text and
// circles survive only while they lie wholly inside clip so hosts never re-align
// a partially clipped label or bleed glyphs across viewport edges.
func clipKanbanCommands(commands []DrawCommand, clip Rect) []DrawCommand {
	if clip.Width <= 0 || clip.Height <= 0 {
		return nil
	}
	out := make([]DrawCommand, 0, len(commands))
	for _, command := range commands {
		switch command.Kind {
		case DrawRoundRect:
			clipped, ok := intersectRect(command.Rect, clip)
			if !ok {
				continue
			}
			command.Rect = clipped
			out = append(out, command)
		case DrawText:
			if command.Rect.Width <= 0 || command.Rect.Height <= 0 {
				continue
			}
			if command.Rect.X < clip.X || command.Rect.Y < clip.Y || command.Rect.Right() > clip.Right() || command.Rect.Bottom() > clip.Bottom() {
				continue
			}
			out = append(out, command)
		case DrawCircle:
			box := Rect{
				X:      command.Center.X - command.Radius,
				Y:      command.Center.Y - command.Radius,
				Width:  2 * command.Radius,
				Height: 2 * command.Radius,
			}
			if box.X < clip.X || box.Y < clip.Y || box.Right() > clip.Right() || box.Bottom() > clip.Bottom() {
				continue
			}
			out = append(out, command)
		}
	}
	return out
}

// cardTypeLabel names the kind of work. The status is the column the card
// stands in and the priority is a chip of its own.
func cardTypeLabel(item protocol.WorkItem) string {
	return sentenceCase(string(item.WorkType))
}

// cardPriorityLabel names the priority of a card when it is not the usual one,
// so a high priority card reads as its own signal instead of a suffix on the
// kind of work.
func cardPriorityLabel(priority protocol.Priority) string {
	if priority == "" {
		return ""
	}
	return sentenceCase(string(priority)) + " priority"
}

// priorityToken returns the token of one priority chip.
func priorityToken(priority protocol.Priority) Token {
	switch priority {
	case protocol.PriorityUrgent:
		return TokenDanger
	case protocol.PriorityHigh:
		return TokenBotAccent
	default:
		return TokenTextMuted
	}
}

// cardRiskLabel names the risk of a card.
func cardRiskLabel(risk protocol.RiskLevel) string {
	if risk == "" {
		return ""
	}
	return sentenceCase(string(risk) + " risk")
}

// sentenceCase turns a wire value such as in_progress into words.
func sentenceCase(value string) string {
	words := strings.ReplaceAll(strings.TrimSpace(value), "_", " ")
	if words == "" {
		return ""
	}
	return strings.ToUpper(words[:1]) + words[1:]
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

// acceptanceProgress counts the met and total criteria of a card.
func acceptanceProgress(rows []AcceptanceRow) (int, int) {
	met := 0
	for _, row := range rows {
		if row.Recorded && row.Met {
			met++
		}
	}
	return met, len(rows)
}

// riskToken returns the token of one risk label.
func riskToken(risk protocol.RiskLevel) Token {
	switch risk {
	case protocol.RiskLow:
		return TokenSuccess
	case protocol.RiskHigh:
		return TokenDanger
	default:
		return TokenHoney
	}
}

// kanbanCardCommands builds the draw commands of one board card: the title, the
// risk and kind labels, and a line for the owner and the acceptance criteria met
// so far.
func kanbanCardCommands(card KanbanCard) []DrawCommand {
	contentX, contentWidth := kanbanCardContent(card.Rect)
	if contentWidth <= 0 || card.Rect.Height <= 0 {
		return nil
	}
	commands := []DrawCommand{
		roundRectCmd("kanban.card", card.Rect, kanbanCardCorner, TokenElevated, 1, TokenHairline, 1, LayerContent),
	}
	y := card.Rect.Y + kanbanCardPadding
	for _, line := range kanbanCardTitle(card) {
		commands = append(commands, textCmd("kanban.card.title", line,
			Rect{X: contentX, Y: y, Width: contentWidth, Height: kanbanCardTitleHeight},
			TokenTextPrimary, FontSizeBody, AlignLeft, LayerContent))
		y += kanbanCardTitleHeight
	}
	detailTop := card.Rect.Y + kanbanCardDetailTop(card)
	chips := Rect{X: contentX, Y: y + kanbanCardRowGap, Width: contentWidth, Height: kanbanCardChipHeight}
	// Risk, priority and the kind of work are three chips of their own: a risky
	// card and a high priority card are different signals and never share a
	// label, so a reader can tell one from the other at a glance.
	for _, chip := range []struct {
		tag   string
		label string
		tint  Token
		ink   Token
	}{
		{"kanban.card.risk", cardRiskLabel(card.Item.Risk), riskToken(card.Item.Risk), TokenTextPrimary},
		{"kanban.card.priority", cardPriorityLabel(card.Item.Priority), priorityToken(card.Item.Priority), TokenTextPrimary},
		{"kanban.card.type", cardTypeLabel(card.Item), TokenTextMuted, TokenTextSecondary},
	} {
		if !card.Expanded {
			switch chip.tag {
			case "kanban.card.type":
				continue
			case "kanban.card.risk":
				if card.Item.Risk != protocol.RiskHigh {
					continue
				}
			case "kanban.card.priority":
				if card.Item.Priority != protocol.PriorityHigh && card.Item.Priority != protocol.PriorityUrgent {
					continue
				}
			}
		}
		if chip.tag == "kanban.card.type" {
			chips.X = contentX
			chips.Y += kanbanCardChipHeight + kanbanChipRowGap
			chips.Width = contentWidth
		}
		placed := kanbanChip(chip.tag, chip.label, chips, chip.tint, chip.ink)
		if len(placed) == 0 {
			continue
		}
		taken := placed[0].Rect.Width + kanbanChipGap
		chips.X += taken
		chips.Width -= taken
		commands = append(commands, placed...)
	}

	if kanbanHasFooter(card) {
		footer := Rect{X: contentX, Y: detailTop - kanbanCardAvatar, Width: contentWidth, Height: kanbanCardAvatar}
		commands = append(commands, kanbanCardProgress(card, &footer)...)
		owners := kanbanCardOwner(card, footer)
		for i := range owners {
			owners[i].WorkID = card.Item.ID
		}
		commands = append(commands, owners...)
	}
	if card.Expanded {
		commands = append(commands, kanbanCardDetailCommands(card, contentX, contentWidth, detailTop)...)
	}
	return append(commands, kanbanCardActionCommands(card)...)
}

// kanbanChip builds one short rounded-rectangle tag at the left edge of slot,
// as wide as its text, or nothing when the slot has no room for it. The colour
// is in the tint alone: a tinted word on its own tint does not read on a light theme.
func kanbanChip(tag, label string, slot Rect, tint, ink Token) []DrawCommand {
	// Proportional UI text is narrower than the monospace estimate in textWidth;
	// scale by 0.90 so pairs like "Medium risk" + "Normal priority" fit cleanly.
	chipTextW := func(s string) float64 { return textWidth(s, FontSizeMeta) * 0.90 }
	avail := slot.Width - 2*kanbanCardChipPadding
	text := label
	if chipTextW(text) > avail {
		text = truncateTextWidth(label, avail/0.90, FontSizeMeta)
	}
	if text == "" {
		return nil
	}
	extra := 4.0
	if tag == "kanban.card.type" {
		// Reserve room for the leading "#" rendered in the studio painter.
		extra = 10.0
	}
	slot.Width = min(slot.Width, chipTextW(text)+2*kanbanCardChipPadding+extra)
	return []DrawCommand{
		roundRectCmd(tag, slot, kanbanChipCorner, tint, 0.16, TokenNone, 0, LayerContent),
		textCmd(tag+".label", text, slot, ink, FontSizeMeta, AlignCenter, LayerContent),
	}
}

// kanbanCardProgress builds the acceptance-check badge, progress track and met
// count at the right edge of line and takes the room it needs from it.
func kanbanCardProgress(card KanbanCard, line *Rect) []DrawCommand {
	met, total := acceptanceProgress(card.Acceptance)
	if total == 0 {
		return nil
	}
	label := fmt.Sprintf("%d/%d", met, total)
	width := math.Min(textWidth(label, FontSizeMeta), line.Width*0.3)
	track := Rect{
		X:      line.Right() - width - kanbanLabelGap - kanbanCardTrackWidth,
		Y:      line.Center().Y - 2,
		Width:  kanbanCardTrackWidth,
		Height: 4,
	}
	iconToken := TokenTextMuted
	if met == total {
		iconToken = TokenSuccess
	} else if met > 0 {
		iconToken = TokenHoney
	}
	iconRect := Rect{
		X:      track.X - 5 - kanbanProgressIconSize,
		Y:      line.Center().Y - kanbanProgressIconSize/2,
		Width:  kanbanProgressIconSize,
		Height: kanbanProgressIconSize,
	}
	commands := []DrawCommand{
		roundRectCmd("kanban.card.progress.icon", iconRect, 3.5, iconToken, 0.16, iconToken, 1.2, LayerContent),
		textCmd("kanban.card.progress", label, Rect{X: line.Right() - width, Y: line.Y, Width: width, Height: line.Height},
			TokenTextSecondary, FontSizeMeta, AlignRight, LayerContent),
		roundRectCmd("kanban.card.progress.track", track, 2, TokenTrackBg, 1, TokenNone, 0, LayerContent),
	}
	if met > 0 {
		fill := track
		fill.Width *= float64(met) / float64(total)
		token := TokenSuccess
		if met < total {
			token = TokenHoney
		}
		commands = append(commands, roundRectCmd("kanban.card.progress.fill", fill, 2, token, 1, TokenNone, 0, LayerContent))
	}
	line.Width = math.Max(0, iconRect.X-kanbanLabelGap-line.X)
	return commands
}

// CardAt returns the card whose visible rectangle holds p, and whether one
// does. A host that floats something for the card the person pressed reads it
// here instead of walking the columns itself.
func (v *KanbanView) CardAt(p Point) (KanbanCard, bool) {
	for _, col := range v.columns {
		if col.Collapsed || !col.ViewportRect.Contains(p) {
			continue
		}
		for _, card := range col.Cards {
			visible, ok := intersectRect(card.Rect, col.ViewportRect)
			if !ok || !visible.Contains(p) {
				continue
			}
			return card, true
		}
	}
	return KanbanCard{}, false
}

// OwnerAt uses the same footer geometry and clipping as the rendered card.
func (v *KanbanView) OwnerAt(p Point) (protocol.WorkItem, bool) {
	for _, col := range v.columns {
		if col.Collapsed || !col.ViewportRect.Contains(p) {
			continue
		}
		for _, card := range col.Cards {
			if !card.Rect.Contains(p) || (card.Item.Owner == "" && card.Item.WorkerSessionID == "") {
				continue
			}
			x, w := kanbanCardContent(card.Rect)
			line := Rect{X: x, Y: card.Rect.Y + kanbanCardDetailTop(card) - kanbanCardAvatar, Width: w, Height: kanbanCardAvatar}
			kanbanCardProgress(card, &line)
			if line.Contains(p) {
				return card.Item, true
			}
		}
	}
	return protocol.WorkItem{}, false
}

// kanbanCardOwner leaves unassigned footers empty.
func kanbanCardOwner(card KanbanCard, line Rect) []DrawCommand {
	owner := strings.TrimSpace(card.Item.Owner)
	if owner == "" {
		owner = strings.TrimSpace(card.Item.WorkerSessionID)
	}
	radius := kanbanCardAvatar / 2
	center := Point{X: line.X + radius, Y: line.Center().Y}
	name := Rect{X: line.X + kanbanCardAvatar + kanbanLabelGap, Y: line.Y, Width: line.Width - kanbanCardAvatar - kanbanLabelGap, Height: line.Height}
	ink := TokenTextSecondary
	var commands []DrawCommand
	if owner == "" {
		return nil
	}
	{
		initial := strings.ToUpper(string([]rune(owner)[:1]))
		commands = append(commands,
			circleCmd("kanban.card.avatar", center, radius, TokenBotAccent, 0.28, TokenNone, 0, LayerContent),
			textCmd("kanban.card.avatar.label", initial, Rect{X: line.X, Y: line.Y, Width: kanbanCardAvatar, Height: kanbanCardAvatar},
				TokenTextPrimary, FontSizeAvatar, AlignCenter, LayerContent))
	}
	if text := truncateTextWidth(owner, name.Width, FontSizeMeta); text != "" {
		commands = append(commands, textCmd("kanban.card.owner", text, name, ink, FontSizeMeta, AlignLeft, LayerContent))
	}
	return commands
}

// kanbanCardDetailCommands builds the expanded acceptance rows and review block
// of a card, starting at y.
func kanbanCardDetailCommands(card KanbanCard, contentX, contentWidth, y float64) []DrawCommand {
	commands := make([]DrawCommand, 0, len(card.Acceptance)*3+3)
	if len(card.Acceptance) > 0 {
		y += kanbanCardRowGap
	}
	for _, row := range card.Acceptance {
		stateLabel := acceptanceLabel(row)
		stateWidth := kanbanAcceptanceStateWidth(stateLabel, contentWidth)
		criterionWidth := kanbanAcceptanceCriterionWidth(stateWidth, contentWidth)
		if stateWidth > 0 {
			commands = append(commands, textCmd(
				"kanban.card.acceptance.state",
				truncateTextWidth(stateLabel, stateWidth, FontSizeMeta),
				Rect{X: contentX + contentWidth - stateWidth, Y: y, Width: stateWidth, Height: kanbanRowHeight},
				acceptanceToken(row),
				FontSizeMeta,
				AlignRight,
				LayerContent,
			))
		}
		lines := kanbanAcceptanceLines(row, contentWidth)
		if criterionWidth > 0 && len(lines) > 0 {
			commands = append(commands, roundRectCmd(
				"kanban.card.acceptance.dot",
				Rect{X: contentX, Y: y + 7, Width: 6, Height: 6},
				3,
				acceptanceToken(row),
				1,
				TokenNone,
				0,
				LayerContent,
			))
			for i, line := range lines {
				// The first line carries the criterion and keeps the row tag;
				// the wrapped lines that follow say the criterion is longer than
				// the slot it reads in.
				tag := "kanban.card.acceptance"
				if i > 0 {
					tag = "kanban.card.acceptance.line"
				}
				commands = append(commands, textCmd(
					tag,
					line,
					Rect{X: contentX + kanbanAcceptanceIndent, Y: y + float64(i)*kanbanRowHeight, Width: criterionWidth, Height: kanbanRowHeight},
					TokenTextSecondary,
					FontSizeMeta,
					AlignLeft,
					LayerContent,
				))
			}
		}
		y += float64(max(1, len(lines))) * kanbanRowHeight
	}
	if card.Review != nil {
		reviewer := strings.TrimSpace(card.Review.Reviewer)
		reviewerWidth := 0.0
		if reviewer != "" {
			reviewerWidth = math.Max(0, math.Min(textWidth(reviewer, FontSizeMeta)+2, contentWidth*0.4))
		}
		verdictWidth := contentWidth - reviewerWidth
		if reviewerWidth > 0 {
			verdictWidth -= kanbanLabelGap
		}
		verdictWidth = math.Max(0, verdictWidth)
		if verdictWidth > 0 {
			commands = append(commands, textCmd(
				"kanban.card.review",
				truncateTextWidth("Review: "+string(card.Review.Verdict), verdictWidth, FontSizeMeta),
				Rect{X: contentX, Y: y, Width: verdictWidth, Height: kanbanRowHeight},
				TokenReview,
				FontSizeMeta,
				AlignLeft,
				LayerContent,
			))
		}
		if reviewerWidth > 0 {
			commands = append(commands, textCmd(
				"kanban.card.reviewer",
				truncateTextWidth(reviewer, reviewerWidth, FontSizeMeta),
				Rect{X: contentX + contentWidth - reviewerWidth, Y: y, Width: reviewerWidth, Height: kanbanRowHeight},
				TokenTextMuted,
				FontSizeMeta,
				AlignRight,
				LayerContent,
			))
		}
		y += kanbanRowHeight
		if note := strings.TrimSpace(card.Review.Note); note != "" && contentWidth > 0 {
			commands = append(commands, textCmd(
				"kanban.card.review.note",
				truncateTextWidth(note, contentWidth, FontSizeMeta),
				Rect{X: contentX, Y: y, Width: contentWidth, Height: kanbanRowHeight},
				TokenTextMuted,
				FontSizeMeta,
				AlignLeft,
				LayerContent,
			))
		}
		y += kanbanRowHeight
	}
	return commands
}

// kanbanCardActionCommands builds the action buttons of a card.
func kanbanCardActionCommands(card KanbanCard) []DrawCommand {
	commands := make([]DrawCommand, 0, len(card.Actions)*2)
	for _, action := range card.Actions {
		fill := TokenActive
		textToken := TokenTextPrimary
		if !action.Enabled {
			fill = TokenTrackBg
			textToken = TokenTextMuted
		}
		rect := action.Rect
		if rect.Width <= 0 || rect.Height <= 0 {
			continue
		}
		commands = append(commands,
			roundRectCmd("kanban.card.action", rect, 5, fill, 1, TokenNone, 0, LayerContent),
			textCmd(
				"kanban.card.action.label",
				truncateTextWidth(action.Label, math.Max(0, rect.Width-12), FontSizeButton),
				rect,
				textToken,
				FontSizeButton,
				AlignCenter,
				LayerContent,
			),
		)
	}
	return commands
}
