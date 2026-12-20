package stage

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Kanban layout metrics.
const (
	kanbanPadding             = 16.0
	kanbanColumnGap           = 12.0
	kanbanCollapsedWidth      = 48.0
	kanbanColumnMinWidth      = 200.0
	kanbanColumnMaxWidth      = 320.0
	kanbanHeaderHeight        = 40.0
	kanbanHeaderInset         = 12.0
	kanbanHeaderDotInset      = 14.0
	kanbanHeaderDotRadius     = 4.0
	kanbanHeaderTitleInset    = 24.0
	kanbanHeaderToggleSize    = 18.0
	kanbanCountPillHeight     = 16.0
	kanbanCountPillGap        = 6.0
	kanbanCardGap             = 10.0
	kanbanCardPadding         = 10.0
	kanbanCardInset           = 16.0
	kanbanCardScrollGutter    = 12.0
	kanbanCardBaseHeight      = 62.0
	kanbanCardActionHeight    = 30.0
	kanbanCardTitleHeight     = 18.0
	kanbanCardMetaHeight      = 16.0
	kanbanCardFooterHeight    = 12.0
	kanbanRowHeight           = 20.0
	kanbanColumnCorner        = 12.0
	kanbanCardCorner          = 10.0
	kanbanAcceptanceGap       = 6.0
	kanbanReviewLines         = 2
	kanbanAccentWidth         = 3.0
	kanbanAccentInset         = 8.0
	kanbanColumnFooter        = 8.0
	kanbanScrollbarThickness  = 6.0
	kanbanScrollbarGutter     = 12.0
	kanbanScrollbarInset      = 8.0
	kanbanScrollbarMinThumb   = 24.0
	kanbanScrollStep          = 96.0
	kanbanEmptyCardWidth      = 380.0
	kanbanEmptyCardHeight     = 176.0
	kanbanEmptyBadgeRadius    = 18.0
	kanbanEmptyBadgeHeight    = 46.0
	kanbanEmptyPlaceholder    = 64.0
	kanbanEmptyPlaceholderMin = 32.0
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
}

// NewKanbanView returns a board whose done column starts collapsed in rail mode.
func NewKanbanView() *KanbanView {
	return &KanbanView{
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
	available := v.bounds.Width - 2*kanbanPadding - gaps
	flexible := available - float64(collapsedCount)*kanbanCollapsedWidth
	expandedWidth := kanbanColumnMinWidth
	if expandedCount > 0 {
		expandedWidth = clampRange(flexible/float64(expandedCount), kanbanColumnMinWidth, kanbanColumnMaxWidth)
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
	if v.bounds.Width <= 0 || v.bounds.Height <= 0 || len(v.items) == 0 {
		// A canvas without area or an empty board has nothing to scroll.
		v.maxScrollX = 0
	}
	v.scrollX = clampRange(v.scrollX, 0, v.maxScrollX)
	offset := 0.0
	if contentWidth < v.bounds.Width {
		offset = (v.bounds.Width - contentWidth) / 2
	}
	height := v.bounds.Height - 2*kanbanPadding - kanbanScrollbarGutter
	if height < 0 {
		height = 0
	}
	x := v.bounds.X + kanbanPadding + offset - v.scrollX
	y := v.bounds.Y + kanbanPadding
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
			Height: math.Max(0, height-headerHeight-kanbanColumnFooter),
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
	cardX := column.Rect.X + kanbanCardInset/2
	cardWidth := math.Max(0, column.Rect.Width-kanbanCardInset-kanbanCardScrollGutter)
	contentHeight := kanbanCardGap
	heights := make([]float64, len(items))
	for i, item := range items {
		heights[i] = kanbanCardHeight(v.buildCard(item))
		contentHeight += heights[i] + kanbanCardGap
	}
	maxScroll := math.Max(0, contentHeight-column.ViewportRect.Height)
	if column.ViewportRect.Height <= 0 {
		maxScroll = 0
	}
	v.maxScrollY[status] = maxScroll
	offset := clampRange(v.scrollY[status], 0, maxScroll)
	v.scrollY[status] = offset
	column.ScrollY = offset
	column.MaxScrollY = maxScroll
	cardsY := column.ViewportRect.Y + kanbanCardGap - offset
	for _, item := range items {
		card := v.buildCard(item)
		card.Rect = Rect{X: cardX, Y: cardsY, Width: cardWidth, Height: kanbanCardHeight(card)}
		layoutKanbanCardActions(&card)
		cards = append(cards, card)
		cardsY += card.Rect.Height + kanbanCardGap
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
	if len(card.Actions) == 0 {
		return
	}
	contentX, contentWidth := kanbanCardContent(card.Rect)
	y := card.Rect.Bottom() - kanbanCardPadding - kanbanCardActionHeight
	for i := range card.Actions {
		card.Actions[i].Rect = Rect{X: contentX, Y: y, Width: contentWidth, Height: kanbanCardActionHeight}
		y -= kanbanCardActionHeight + kanbanAcceptanceGap
	}
}

// kanbanCardContent returns the left edge and width of the text column inside a
// card: the card padding plus the accent bar on the left, padding on the right.
func kanbanCardContent(card Rect) (float64, float64) {
	x := card.X + kanbanCardPadding + kanbanAccentWidth
	width := math.Max(0, card.Width-2*kanbanCardPadding-kanbanAccentWidth)
	return x, width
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

// kanbanColumnCommands builds the draw commands of one column.
func kanbanColumnCommands(column KanbanColumn) []DrawCommand {
	if column.Rect.Width <= 0 || column.Rect.Height <= 0 {
		return nil
	}
	commands := []DrawCommand{
		roundRectCmd("kanban.column", column.Rect, kanbanColumnCorner, column.Style.Surface, 1, column.Style.Border, 1, LayerSurface),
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

// kanbanColumnHeaderCommands builds the status dot, truncated title, count pill
// and collapse toggle of an expanded column header.
func kanbanColumnHeaderCommands(column KanbanColumn) []DrawCommand {
	header := column.HeaderRect
	if header.Width <= 0 || header.Height <= 0 {
		return nil
	}
	commands := []DrawCommand{
		circleCmd(
			"kanban.column.dot",
			Point{X: header.X + kanbanHeaderDotInset, Y: header.Y + header.Height/2},
			kanbanHeaderDotRadius,
			column.Style.Accent,
			1,
			TokenNone,
			0,
			LayerContent,
		),
	}
	countLabel := strconv.Itoa(column.Count)
	toggle := Rect{
		X:      header.Right() - kanbanHeaderInset - kanbanHeaderToggleSize,
		Y:      header.Y + (header.Height-kanbanHeaderToggleSize)/2,
		Width:  kanbanHeaderToggleSize,
		Height: kanbanHeaderToggleSize,
	}
	pillWidth := clampRange(textWidth(countLabel, FontSizeMeta)+12, 20, math.Max(20, header.Width*0.3))
	pill := Rect{
		X:      toggle.X - kanbanCountPillGap - pillWidth,
		Y:      header.Y + (header.Height-kanbanCountPillHeight)/2,
		Width:  pillWidth,
		Height: kanbanCountPillHeight,
	}
	titleX := header.X + kanbanHeaderTitleInset
	titleWidth := math.Max(0, pill.X-kanbanCountPillGap-titleX)
	commands = append(commands,
		textCmd(
			"kanban.column.title",
			truncateTextWidth(column.Title, titleWidth, FontSizeBody),
			Rect{X: titleX, Y: header.Y + (header.Height-20)/2, Width: titleWidth, Height: 20},
			column.Style.Title,
			FontSizeBody,
			AlignLeft,
			LayerContent,
		),
		roundRectCmd("kanban.column.count.pill", pill, kanbanCountPillHeight/2, column.Style.Accent, 0.16, column.Style.Accent, 1, LayerContent),
		textCmd("kanban.column.count", countLabel, pill, column.Style.Accent, FontSizeMeta, AlignCenter, LayerContent),
		roundRectCmd("kanban.column.toggle", toggle, 6, TokenHover, 1, TokenHairline, 1, LayerContent),
		textCmd("kanban.column.toggle.label", kanbanToggleGlyph(false), toggle, TokenTextMuted, FontSizeMeta, AlignCenter, LayerContent),
	)
	return commands
}

// kanbanToggleGlyph returns the ASCII chevron drawn on a column toggle: a plus
// marks a collapsed rail that expands, a minus an expanded column that folds.
func kanbanToggleGlyph(collapsed bool) string {
	if collapsed {
		return "+"
	}
	return "-"
}

// kanbanCollapsedColumnCommands builds the narrow rail of a collapsed column:
// a status dot, an abbreviated title, and the count pill.
func kanbanCollapsedColumnCommands(column KanbanColumn) []DrawCommand {
	rect := column.Rect
	centerX := rect.X + rect.Width/2
	countLabel := strconv.Itoa(column.Count)
	commands := []DrawCommand{
		circleCmd(
			"kanban.column.dot",
			Point{X: centerX, Y: rect.Y + kanbanHeaderDotInset},
			kanbanHeaderDotRadius,
			column.Style.Accent,
			1,
			TokenNone,
			0,
			LayerContent,
		),
	}
	titleRect := Rect{X: rect.X + 4, Y: rect.Y + 22, Width: math.Max(0, rect.Width-8), Height: 16}
	commands = append(commands, textCmd(
		"kanban.column.title",
		truncateTextWidth(column.Title, titleRect.Width, FontSizeMeta),
		titleRect,
		column.Style.Title,
		FontSizeMeta,
		AlignCenter,
		LayerContent,
	))
	pillWidth := clampRange(textWidth(countLabel, FontSizeMeta)+12, 20, math.Max(0, rect.Width-8))
	if pillWidth > 0 {
		pill := Rect{
			X:      centerX - pillWidth/2,
			Y:      rect.Y + column.HeaderRect.Height + 4,
			Width:  pillWidth,
			Height: kanbanCountPillHeight,
		}
		commands = append(commands,
			roundRectCmd("kanban.column.count.pill", pill, kanbanCountPillHeight/2, column.Style.Accent, 0.16, column.Style.Accent, 1, LayerContent),
			textCmd("kanban.column.count", countLabel, pill, column.Style.Accent, FontSizeMeta, AlignCenter, LayerContent),
		)
	}
	return commands
}

// kanbanColumnEmptyCommands draws the soft placeholder box of an empty column.
func kanbanColumnEmptyCommands(column KanbanColumn) []DrawCommand {
	viewport := column.ViewportRect
	width := column.Rect.Width - kanbanCardInset - kanbanCardScrollGutter
	height := math.Min(kanbanEmptyPlaceholder, viewport.Height-kanbanCardGap)
	if width < 24 || height < kanbanEmptyPlaceholderMin {
		return nil
	}
	rect := Rect{
		X:      column.Rect.X + kanbanCardInset/2,
		Y:      viewport.Y + kanbanCardGap,
		Width:  width,
		Height: height,
	}
	return []DrawCommand{
		roundRectCmd("kanban.column.empty", rect, kanbanCardCorner, TokenTrackBg, 0.35, TokenHairline, 1, LayerContent),
		textCmd(
			"kanban.column.empty.label",
			truncateTextWidth("No work items", rect.Width-16, FontSizeMeta),
			rect,
			TokenTextMuted,
			FontSizeMeta,
			AlignCenter,
			LayerContent,
		),
	}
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
		X:      column.Rect.Right() - kanbanScrollbarInset - kanbanScrollbarThickness,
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
		roundRectCmd("kanban.column.scrollbar", track, kanbanScrollbarThickness/2, TokenTrackBg, 0.5, TokenNone, 0, LayerContent),
		roundRectCmd("kanban.column.scrollbar.thumb", thumb, kanbanScrollbarThickness/2, TokenTrackFill, 1, TokenNone, 0, LayerContent),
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
		Y:      v.bounds.Bottom() - kanbanPadding - kanbanScrollbarThickness,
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
		roundRectCmd("kanban.scrollbar", track, kanbanScrollbarThickness/2, TokenTrackBg, 0.6, TokenNone, 0, LayerChrome),
		roundRectCmd("kanban.scrollbar.thumb", thumb, kanbanScrollbarThickness/2, TokenTrackFill, 1, TokenNone, 0, LayerChrome),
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
		roundRectCmd("kanban.empty", rect, kanbanColumnCorner, TokenSurface, 1, TokenHairline, 1, LayerSurface),
	}
	emptyTitle := "No work items yet"
	emptyBody := "Create a work item to track it from Open to Done."
	emptyHint := "Items appear here as soon as a plan starts."
	if len(v.items) > 0 && len(v.columns) == 0 {
		emptyTitle = "No matching columns"
		emptyBody = "Clear the active status filter to show board columns."
		emptyHint = "Press Esc to reset filters."
	}
	rows := []kanbanEmptyRow{
		{"kanban.empty.title", emptyTitle, TokenTextPrimary, FontSizeTitle, 22},
		{"kanban.empty.body", emptyBody, TokenTextSecondary, FontSizeBody, 18},
		{"kanban.empty.hint", emptyHint, TokenTextMuted, FontSizeMeta, 16},
	}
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
			truncateTextWidth(row.text, rect.Width-2*kanbanPadding, row.size),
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
	return clipKanbanCommands(kanbanCardCommands(card, column.Style.Accent), column.ViewportRect)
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

// riskToken returns the token of one risk pill.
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

// ownerLabel returns the owner caption of a card.
func ownerLabel(owner string) string {
	trimmed := strings.TrimSpace(owner)
	if trimmed == "" {
		return "Unassigned"
	}
	return trimmed
}

// kanbanCardCommands builds the draw commands of one board card.
func kanbanCardCommands(card KanbanCard, accent Token) []DrawCommand {
	if card.Rect.Width <= 4 || card.Rect.Height <= 0 {
		return nil
	}
	accentWidth := math.Min(kanbanAccentWidth, math.Max(0, card.Rect.Width-6))
	commands := []DrawCommand{
		roundRectCmd("kanban.card", card.Rect, kanbanCardCorner, TokenElevated, 1, TokenHairline, 1, LayerContent),
		roundRectCmd("kanban.card.accent", Rect{
			X:      card.Rect.X + 3,
			Y:      card.Rect.Y + kanbanAccentInset,
			Width:  accentWidth,
			Height: math.Max(0, card.Rect.Height-2*kanbanAccentInset),
		}, accentWidth/2, accent, 1, TokenNone, 0, LayerContent),
	}
	contentX, contentWidth := kanbanCardContent(card.Rect)
	if contentWidth <= 0 {
		return commands
	}
	top := card.Rect.Y + kanbanCardPadding

	commands = append(commands, textCmd(
		"kanban.card.title",
		truncateTextWidth(card.Item.Title, contentWidth, FontSizeBody),
		Rect{X: contentX, Y: top, Width: contentWidth, Height: kanbanCardTitleHeight},
		TokenTextPrimary,
		FontSizeBody,
		AlignLeft,
		LayerContent,
	))

	riskLabel := strings.ToUpper(strings.TrimSpace(string(card.Item.Risk)))
	riskPillWidth := 0.0
	if riskLabel != "" {
		riskPillWidth = textWidth(riskLabel, FontSizeMeta) + 12
		if limit := contentWidth * 0.45; riskPillWidth > limit {
			riskPillWidth = limit
		}
		if riskPillWidth < 18 {
			riskPillWidth = 0
		}
	}
	metaWidth := contentWidth - riskPillWidth
	if riskPillWidth > 0 {
		metaWidth -= kanbanCountPillGap
	}
	metaWidth = math.Max(0, metaWidth)
	metaRect := Rect{X: contentX, Y: top + 19, Width: metaWidth, Height: kanbanCardMetaHeight}
	if metaWidth > 0 {
		commands = append(commands, textCmd(
			"kanban.card.meta",
			truncateTextWidth(cardMetaLine(card.Item), metaWidth, FontSizeMeta),
			metaRect,
			TokenTextMuted,
			FontSizeMeta,
			AlignLeft,
			LayerContent,
		))
	}
	if riskPillWidth > 0 {
		pill := Rect{X: contentX + contentWidth - riskPillWidth, Y: top + 20, Width: riskPillWidth, Height: 14}
		commands = append(commands,
			roundRectCmd("kanban.card.risk", pill, 7, riskToken(card.Item.Risk), 0.18, riskToken(card.Item.Risk), 1, LayerContent),
			textCmd(
				"kanban.card.risk.label",
				truncateTextWidth(riskLabel, pill.Width-8, FontSizeMeta),
				pill,
				riskToken(card.Item.Risk),
				FontSizeMeta,
				AlignCenter,
				LayerContent,
			),
		)
	}

	met, total := acceptanceProgress(card.Acceptance)
	progressLabel := fmt.Sprintf("%d/%d", met, total)
	labelWidth := math.Min(textWidth(progressLabel, FontSizeMeta), contentWidth*0.3)
	ownerWidth := contentWidth * 0.42
	rowY := top + kanbanCardTitleHeight + kanbanCardMetaHeight + 3
	commands = append(commands, textCmd(
		"kanban.card.owner",
		truncateTextWidth(ownerLabel(card.Item.Owner), ownerWidth, FontSizeMeta),
		Rect{X: contentX, Y: rowY, Width: ownerWidth, Height: kanbanCardFooterHeight},
		TokenTextSecondary,
		FontSizeMeta,
		AlignLeft,
		LayerContent,
	))
	trackX := contentX + ownerWidth + 4
	trackWidth := contentX + contentWidth - labelWidth - trackX
	if trackWidth >= 4 {
		track := Rect{X: trackX, Y: rowY + 4, Width: trackWidth, Height: 4}
		commands = append(commands, roundRectCmd("kanban.card.progress.track", track, 2, TokenTrackBg, 1, TokenNone, 0, LayerContent))
		if total > 0 && met > 0 {
			fillToken := TokenSuccess
			if met < total {
				fillToken = TokenHoney
			}
			commands = append(commands, roundRectCmd("kanban.card.progress.fill", Rect{
				X:      track.X,
				Y:      track.Y,
				Width:  track.Width * float64(met) / float64(total),
				Height: track.Height,
			}, 2, fillToken, 1, TokenNone, 0, LayerContent))
		}
	}
	if labelWidth > 0 {
		commands = append(commands, textCmd(
			"kanban.card.progress",
			progressLabel,
			Rect{X: contentX + contentWidth - labelWidth, Y: rowY, Width: labelWidth, Height: kanbanCardFooterHeight},
			TokenTextMuted,
			FontSizeMeta,
			AlignRight,
			LayerContent,
		))
	}

	y := card.Rect.Y + kanbanCardBaseHeight
	if card.Expanded {
		commands = append(commands, kanbanCardDetailCommands(card, contentX, contentWidth, y)...)
	}
	commands = append(commands, kanbanCardActionCommands(card)...)
	return commands
}

// kanbanCardDetailCommands builds the expanded acceptance rows and review block
// of a card, starting at the top edge the action region has when the card is
// collapsed: every detail row pushes the action region down by its own height.
func kanbanCardDetailCommands(card KanbanCard, contentX, contentWidth, y float64) []DrawCommand {
	commands := make([]DrawCommand, 0, len(card.Acceptance)*3+3)
	if len(card.Acceptance) > 0 {
		y += kanbanAcceptanceGap
	}
	for _, row := range card.Acceptance {
		stateLabel := acceptanceLabel(row)
		stateWidth := math.Max(0, math.Min(textWidth(stateLabel, FontSizeMeta)+2, contentWidth*0.4))
		criterionWidth := math.Max(0, contentWidth-10-stateWidth-kanbanCountPillGap)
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
		if criterionWidth > 0 {
			commands = append(commands,
				roundRectCmd(
					"kanban.card.acceptance.dot",
					Rect{X: contentX, Y: y + 7, Width: 6, Height: 6},
					3,
					acceptanceToken(row),
					1,
					TokenNone,
					0,
					LayerContent,
				),
				textCmd(
					"kanban.card.acceptance",
					truncateTextWidth(row.Criterion, criterionWidth, FontSizeMeta),
					Rect{X: contentX + 10, Y: y, Width: criterionWidth, Height: kanbanRowHeight},
					TokenTextSecondary,
					FontSizeMeta,
					AlignLeft,
					LayerContent,
				),
			)
		}
		y += kanbanRowHeight
	}
	if card.Review != nil {
		reviewer := strings.TrimSpace(card.Review.Reviewer)
		reviewerWidth := 0.0
		if reviewer != "" {
			reviewerWidth = math.Max(0, math.Min(textWidth(reviewer, FontSizeMeta)+2, contentWidth*0.4))
		}
		verdictWidth := contentWidth - reviewerWidth
		if reviewerWidth > 0 {
			verdictWidth -= kanbanCountPillGap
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
		fill := TokenSurface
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
			roundRectCmd("kanban.card.action", rect, 8, fill, 1, TokenHairline, 1, LayerContent),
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
