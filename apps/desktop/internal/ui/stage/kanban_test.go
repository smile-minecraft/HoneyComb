package stage

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestKanbanColumnsOrderAndStyles(t *testing.T) {
	columns := KanbanColumns()
	want := []protocol.WorkStatus{
		protocol.WorkStatusOpen,
		protocol.WorkStatusInProgress,
		protocol.WorkStatusReview,
		protocol.WorkStatusBlocked,
		protocol.WorkStatusDone,
	}
	if len(columns) != len(want) {
		t.Fatalf("got %d columns, want %d", len(columns), len(want))
	}
	for i, status := range want {
		if columns[i] != status {
			t.Fatalf("column %d = %q, want %q", i, columns[i], status)
		}
	}
	columns[0] = protocol.WorkStatusCancelled
	if KanbanColumns()[0] != protocol.WorkStatusOpen {
		t.Fatalf("KanbanColumns must return a copy")
	}

	tests := []struct {
		status     protocol.WorkStatus
		wantTitle  string
		wantBorder Token
		wantAccent Token
	}{
		{status: protocol.WorkStatusOpen, wantTitle: "Open", wantBorder: TokenHairline, wantAccent: TokenTextMuted},
		{status: protocol.WorkStatusInProgress, wantTitle: "In Progress", wantBorder: TokenBotAccent, wantAccent: TokenBotAccent},
		{status: protocol.WorkStatusReview, wantTitle: "Review", wantBorder: TokenReview, wantAccent: TokenReview},
		{status: protocol.WorkStatusBlocked, wantTitle: "Blocked", wantBorder: TokenDanger, wantAccent: TokenDanger},
		{status: protocol.WorkStatusDone, wantTitle: "Done", wantBorder: TokenHoney, wantAccent: TokenHoney},
	}
	palette := testPalette()
	for _, test := range tests {
		t.Run(test.wantTitle, func(t *testing.T) {
			if got := columnTitle(test.status); got != test.wantTitle {
				t.Fatalf("columnTitle(%q) = %q, want %q", test.status, got, test.wantTitle)
			}
			style := KanbanColumnStyle(test.status)
			if style.Status != test.status || style.Border != test.wantBorder || style.Accent != test.wantAccent {
				t.Fatalf("style = %+v, want border %q and accent %q", style, test.wantBorder, test.wantAccent)
			}
			for _, token := range []Token{style.Surface, style.Border, style.Title, style.Accent} {
				if !token.Valid() {
					t.Fatalf("style token %q is not defined", token)
				}
				if _, ok := token.Resolve(palette); !ok {
					t.Fatalf("style token %q does not resolve", token)
				}
			}
		})
	}
}

func newTestKanban(t *testing.T) *KanbanView {
	t.Helper()
	view := NewKanbanView()
	view.SetBounds(Rect{X: 0, Y: 0, Width: 1400, Height: 900})
	view.Apply(testWorkItems())
	return view
}

func TestKanbanLayoutCollapsesDoneByDefault(t *testing.T) {
	view := newTestKanban(t)
	columns := view.Columns()
	if len(columns) != 5 {
		t.Fatalf("got %d columns, want 5", len(columns))
	}
	wantCounts := map[protocol.WorkStatus]int{
		protocol.WorkStatusOpen:       1,
		protocol.WorkStatusInProgress: 1,
		protocol.WorkStatusReview:     1,
		protocol.WorkStatusBlocked:    1,
		protocol.WorkStatusDone:       2,
	}
	previousRight := 0.0
	for i, column := range columns {
		if column.Count != wantCounts[column.Status] {
			t.Fatalf("column %q count = %d, want %d", column.Status, column.Count, wantCounts[column.Status])
		}
		if column.Status == protocol.WorkStatusDone {
			if !column.Collapsed {
				t.Fatalf("done column must start collapsed")
			}
			if len(column.Cards) != 0 {
				t.Fatalf("collapsed done column must not lay out cards, got %d", len(column.Cards))
			}
			if column.Rect.Width != kanbanCollapsedWidth {
				t.Fatalf("collapsed done column width = %v, want %v", column.Rect.Width, kanbanCollapsedWidth)
			}
		} else {
			if column.Collapsed {
				t.Fatalf("column %q must start expanded", column.Status)
			}
			if len(column.Cards) != wantCounts[column.Status] {
				t.Fatalf("column %q has %d cards, want %d", column.Status, len(column.Cards), wantCounts[column.Status])
			}
		}
		if i > 0 && column.Rect.X <= previousRight {
			t.Fatalf("column %q starts at %v, must start after the previous column right edge %v", column.Status, column.Rect.X, previousRight)
		}
		previousRight = column.Rect.Right()
		if column.Cards == nil {
			continue
		}
		previousBottom := column.HeaderRect.Bottom()
		for _, card := range column.Cards {
			if card.Rect.X < column.Rect.X || card.Rect.Right() > column.Rect.Right() {
				t.Fatalf("card %q escapes column %q horizontally: %+v", card.Item.ID, column.Status, card.Rect)
			}
			if card.Rect.Y < previousBottom {
				t.Fatalf("card %q overlaps the previous card or header", card.Item.ID)
			}
			previousBottom = card.Rect.Bottom() + kanbanCardGap
			if len(card.Actions) != 1 || card.Actions[0].Action != ActionLocateInHexMap || card.Actions[0].WorkID != card.Item.ID {
				t.Fatalf("card %q actions = %+v, want one locate action", card.Item.ID, card.Actions)
			}
			if card.Actions[0].Rect.Width <= 0 || !card.Rect.Contains(card.Actions[0].Rect.Center()) {
				t.Fatalf("card %q action rect %+v must sit inside the card %+v", card.Item.ID, card.Actions[0].Rect, card.Rect)
			}
			if len(card.Acceptance) != 0 {
				t.Fatalf("card %q has acceptance rows without criteria", card.Item.ID)
			}
		}
	}
}

func TestKanbanToggleColumnExpandsDone(t *testing.T) {
	view := newTestKanban(t)
	if collapsed := view.ToggleColumn(protocol.WorkStatusDone); collapsed {
		t.Fatalf("toggling done must expand it")
	}
	if view.ColumnCollapsed(protocol.WorkStatusDone) {
		t.Fatalf("done column must be expanded after the toggle")
	}
	columns := view.Columns()
	done := columns[len(columns)-1]
	if done.Status != protocol.WorkStatusDone || done.Collapsed || len(done.Cards) != 2 {
		t.Fatalf("done column = %+v, want expanded with two cards", done)
	}
	if done.Count != 2 {
		t.Fatalf("done column count = %d, want 2", done.Count)
	}
	if collapsed := view.ToggleColumn(protocol.WorkStatusDone); !collapsed {
		t.Fatalf("second toggle must collapse done again")
	}
	if collapsed := view.ColumnCollapsed(protocol.WorkStatusInProgress); collapsed {
		t.Fatalf("untoggled columns stay expanded")
	}
}

func TestKanbanToggleCardShowsAcceptanceAndReview(t *testing.T) {
	item := testWorkItem("task-r", protocol.WorkStatusReview)
	item.Acceptance = []string{"tests pass", "docs updated"}
	item.AcceptanceResults = &protocol.AcceptanceResults{Items: []protocol.AcceptanceItemResult{
		{Criterion: "tests pass", Met: true},
	}}
	item.Review = &protocol.ReviewRecord{
		Verdict:    protocol.VerdictConcerns,
		Reviewer:   "reviewer-bot",
		Note:       "Add the missing docs",
		ReviewedAt: testNow,
	}
	view := NewKanbanView()
	view.SetBounds(Rect{X: 0, Y: 0, Width: 1400, Height: 900})
	view.Apply([]protocol.WorkItem{item})

	card := cardOf(t, view, "task-r")
	if card.Expanded {
		t.Fatalf("cards start collapsed")
	}
	collapsedHeight := card.Rect.Height
	if len(card.Acceptance) != 2 {
		t.Fatalf("card acceptance rows = %d, want 2", len(card.Acceptance))
	}
	if card.Acceptance[0] != (AcceptanceRow{Criterion: "tests pass", Met: true, Recorded: true}) {
		t.Fatalf("first acceptance row = %+v, want recorded and met", card.Acceptance[0])
	}
	if card.Acceptance[1] != (AcceptanceRow{Criterion: "docs updated", Met: false, Recorded: false}) {
		t.Fatalf("second acceptance row = %+v, want pending", card.Acceptance[1])
	}
	if card.Review == nil || card.Review.Verdict != protocol.VerdictConcerns || card.Review.Reviewer != "reviewer-bot" || card.Review.Note != "Add the missing docs" {
		t.Fatalf("card review = %+v, want the recorded concerns review", card.Review)
	}

	if !view.ToggleCard("task-r") {
		t.Fatalf("ToggleCard(task-r) must find the card")
	}
	if !view.Expanded("task-r") {
		t.Fatalf("card must be expanded after the toggle")
	}
	expanded := cardOf(t, view, "task-r")
	if !expanded.Expanded {
		t.Fatalf("expanded card must report Expanded")
	}
	wantExtra := kanbanAcceptanceGap + 2*kanbanRowHeight + kanbanReviewLines*kanbanRowHeight
	if !almostEqual(expanded.Rect.Height-collapsedHeight, wantExtra, 1e-9) {
		t.Fatalf("expanded height delta = %v, want %v", expanded.Rect.Height-collapsedHeight, wantExtra)
	}
	if expanded.Rect.Height != kanbanCardHeight(expanded) {
		t.Fatalf("card rect height %v differs from kanbanCardHeight %v", expanded.Rect.Height, kanbanCardHeight(expanded))
	}
	if !view.ToggleCard("task-r") || view.Expanded("task-r") {
		t.Fatalf("second toggle must collapse the card")
	}
	if view.ToggleCard("task-missing") || view.ToggleCard("") {
		t.Fatalf("toggling unknown or blank ids must be rejected")
	}
}

// cardOf returns the laid-out card with workID.
func cardOf(t *testing.T, view *KanbanView, workID string) KanbanCard {
	t.Helper()
	for _, column := range view.Columns() {
		for _, card := range column.Cards {
			if card.Item.ID == workID {
				return card
			}
		}
	}
	t.Fatalf("card %q is not laid out on the board", workID)
	return KanbanCard{}
}

func TestKanbanClickLocateAndToggles(t *testing.T) {
	view := newTestKanban(t)

	card := cardOf(t, view, "task-c")
	locate := card.Actions[0]
	out := view.Click(locate.Rect.Center())
	if !out.Handled || out.Action != ActionLocateInHexMap || out.WorkID != "task-c" {
		t.Fatalf("locate click outcome = %+v, want locate_in_hex_map task-c", out)
	}

	if out := view.Click(card.Rect.Center()); !out.Handled || !out.Changed || out.Action != ActionToggleWorkCard || out.WorkID != "task-c" {
		t.Fatalf("card click outcome = %+v, want toggle_work_card task-c", out)
	}
	if !view.Expanded("task-c") {
		t.Fatalf("card click must expand the card")
	}

	columns := view.Columns()
	open := columns[0]
	headerOut := view.Click(open.HeaderRect.Center())
	if !headerOut.Handled || !headerOut.Changed || headerOut.Action != ActionToggleColumn || headerOut.Status != protocol.WorkStatusOpen || !headerOut.Collapsed {
		t.Fatalf("header click outcome = %+v, want the open column collapsed", headerOut)
	}
	if !view.ColumnCollapsed(protocol.WorkStatusOpen) {
		t.Fatalf("open column must be collapsed after the header click")
	}
	collapsedColumns := view.Columns()
	if !collapsedColumns[0].Collapsed || len(collapsedColumns[0].Cards) != 0 || collapsedColumns[0].Count != 1 {
		t.Fatalf("collapsed open column = %+v, want a card-less rail with count 1", collapsedColumns[0])
	}

	if out := view.Click(Point{X: 1390, Y: 890}); out.Handled {
		t.Fatalf("click on empty board = %+v, want an unhandled miss", out)
	}
}

func TestKanbanStatusFilter(t *testing.T) {
	view := newTestKanban(t)
	if !view.ToggleStatusFilter(protocol.WorkStatusReview) {
		t.Fatalf("enabling the review filter must report inclusion")
	}
	columns := view.Columns()
	if len(columns) != 1 || columns[0].Status != protocol.WorkStatusReview {
		t.Fatalf("filtered columns = %+v, want only review", columns)
	}
	if got := view.StatusFilter(); len(got) != 1 || got[0] != protocol.WorkStatusReview {
		t.Fatalf("StatusFilter = %v, want [review]", got)
	}

	view.ToggleStatusFilter(protocol.WorkStatusInProgress)
	columns = view.Columns()
	if len(columns) != 2 || columns[0].Status != protocol.WorkStatusInProgress || columns[1].Status != protocol.WorkStatusReview {
		t.Fatalf("filtered columns = %+v, want in_progress then review", columns)
	}

	if view.ToggleStatusFilter(protocol.WorkStatusReview) {
		t.Fatalf("disabling the review filter must report exclusion")
	}
	if len(view.Columns()) != 1 || view.Columns()[0].Status != protocol.WorkStatusInProgress {
		t.Fatalf("filtered columns after exclusion = %+v, want only in_progress", view.Columns())
	}

	out := view.Key(KeyEscape)
	if !out.Handled || !out.Changed || out.Action != ActionClearFilter {
		t.Fatalf("escape outcome = %+v, want clear_filter", out)
	}
	if len(view.StatusFilter()) != 0 || len(view.Columns()) != 5 {
		t.Fatalf("clearing the filter must restore five columns")
	}
	if out := view.Key(KeyEscape); out.Handled {
		t.Fatalf("escape without a filter = %+v, want an unhandled no-op", out)
	}

	view.ToggleStatusFilter(protocol.WorkStatusDone)
	doneColumns := view.Columns()
	if len(doneColumns) != 1 || doneColumns[0].Status != protocol.WorkStatusDone || doneColumns[0].Count != 2 {
		t.Fatalf("done-only filter = %+v, want one done column with two cards", doneColumns)
	}
	if !doneColumns[0].Collapsed {
		t.Fatalf("the done column stays collapsed under a filter")
	}
}

func TestKanbanApplyCopiesItems(t *testing.T) {
	items := testWorkItems()
	view := NewKanbanView()
	view.Apply(items)
	items[0].Status = protocol.WorkStatusDone
	got := view.Items()
	if len(got) != len(testWorkItems()) || got[0].Status != protocol.WorkStatusOpen {
		t.Fatalf("Apply must copy the item slice, got %+v", got[0])
	}
	got[0].Title = "mutated"
	if view.Items()[0].Title == "mutated" {
		t.Fatalf("Items must return a copy")
	}
	empty := NewKanbanView()
	empty.SetBounds(Rect{X: 0, Y: 0, Width: 800, Height: 600})
	emptyColumns := empty.Columns()
	if len(emptyColumns) != 5 {
		t.Fatalf("an empty board lays out %d columns, want 5", len(emptyColumns))
	}
	for _, column := range emptyColumns {
		if column.Count != 0 || len(column.Cards) != 0 {
			t.Fatalf("empty board column %q = %+v, want count 0", column.Status, column)
		}
	}
}

func TestKanbanRenderTokens(t *testing.T) {
	view := newTestKanban(t)
	view.ToggleCard("task-b")
	commands := view.Render(0)
	assertCommandsUseTokens(t, commands)

	columns := commandsWithTag(commands, "kanban.column")
	if len(columns) != 5 {
		t.Fatalf("rendered %d column surfaces, want 5", len(columns))
	}
	if columns[4].Stroke != TokenHoney || columns[1].Stroke != TokenBotAccent || columns[2].Stroke != TokenReview || columns[3].Stroke != TokenDanger {
		t.Fatalf("column strokes = %q/%q/%q/%q, want in_progress/review/blocked/done accents", columns[1].Stroke, columns[2].Stroke, columns[3].Stroke, columns[4].Stroke)
	}
	counts := commandsWithTag(commands, "kanban.column.count")
	if len(counts) != 5 {
		t.Fatalf("rendered %d column counts, want 5", len(counts))
	}
	if counts[4].Text != "2" {
		t.Fatalf("done column count label = %q, want 2", counts[4].Text)
	}
	titles := commandsWithTag(commands, "kanban.column.title")
	wantTitles := []string{"Open", "In Progress", "Review", "Blocked", "Done"}
	for i, title := range titles {
		if title.Text != wantTitles[i] {
			t.Fatalf("column title %d = %q, want %q", i, title.Text, wantTitles[i])
		}
	}
	// The collapsed done column hides its cards; the other columns show theirs.
	cards := commandsWithTag(commands, "kanban.card")
	if len(cards) != 4 {
		t.Fatalf("rendered %d cards, want 4 visible cards", len(cards))
	}
	if len(commandsWithTag(commands, "kanban.card.action.label")) != 4 {
		t.Fatalf("every visible card must render its locate action")
	}

	// Expanded cards render acceptance rows and the review block.
	item := testWorkItem("task-expanded", protocol.WorkStatusInProgress)
	item.Acceptance = []string{"vet clean", "tests green"}
	item.Review = &protocol.ReviewRecord{Verdict: protocol.VerdictApprove, Reviewer: "reviewer-bot", Note: "Ship it", ReviewedAt: testNow}
	view.Apply([]protocol.WorkItem{item})
	view.ToggleCard("task-expanded")
	expanded := view.Render(0)
	assertCommandsUseTokens(t, expanded)
	states := commandsWithTag(expanded, "kanban.card.acceptance.state")
	if len(states) != 2 || states[0].Text != "pending" || states[1].Text != "pending" {
		t.Fatalf("acceptance states = %+v, want two pending rows", states)
	}
	if pendingToken := states[0].TextToken; pendingToken != TokenTextMuted {
		t.Fatalf("pending acceptance token = %q, want %q", pendingToken, TokenTextMuted)
	}
	reviews := commandsWithTag(expanded, "kanban.card.review")
	if len(reviews) != 1 || reviews[0].Text != "Review: approve" || reviews[0].TextToken != TokenReview {
		t.Fatalf("review command = %+v, want Review: approve", reviews)
	}
	if notes := commandsWithTag(expanded, "kanban.card.review.note"); len(notes) != 1 || notes[0].Text != "Ship it" {
		t.Fatalf("review note command = %+v, want Ship it", notes)
	}
	if meta := commandsWithTag(expanded, "kanban.card.meta"); len(meta) != 1 || meta[0].Text != "in_progress / normal / feature" {
		t.Fatalf("card meta = %+v, want in_progress / normal / feature", meta)
	}
}

func TestKanbanAcceptanceTokens(t *testing.T) {
	tests := []struct {
		name  string
		row   AcceptanceRow
		want  Token
		label string
	}{
		{name: "pending", row: AcceptanceRow{Criterion: "c"}, want: TokenTextMuted, label: "pending"},
		{name: "met", row: AcceptanceRow{Criterion: "c", Recorded: true, Met: true}, want: TokenSuccess, label: "met"},
		{name: "missed", row: AcceptanceRow{Criterion: "c", Recorded: true, Met: false}, want: TokenDanger, label: "missed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := acceptanceToken(test.row); got != test.want {
				t.Fatalf("acceptanceToken = %q, want %q", got, test.want)
			}
			if got := acceptanceLabel(test.row); got != test.label {
				t.Fatalf("acceptanceLabel = %q, want %q", got, test.label)
			}
		})
	}
}
