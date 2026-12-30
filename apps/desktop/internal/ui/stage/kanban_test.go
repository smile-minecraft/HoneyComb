package stage

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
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
		wantAccent Token
	}{
		{status: protocol.WorkStatusOpen, wantTitle: "Open", wantAccent: TokenTextMuted},
		{status: protocol.WorkStatusInProgress, wantTitle: "In Progress", wantAccent: TokenHoney},
		{status: protocol.WorkStatusReview, wantTitle: "Review", wantAccent: TokenReview},
		{status: protocol.WorkStatusBlocked, wantTitle: "Blocked", wantAccent: TokenDanger},
		{status: protocol.WorkStatusDone, wantTitle: "Done", wantAccent: TokenSuccess},
	}
	palette := testPalette()
	for _, test := range tests {
		t.Run(test.wantTitle, func(t *testing.T) {
			if got := columnTitle(test.status); got != test.wantTitle {
				t.Fatalf("columnTitle(%q) = %q, want %q", test.status, got, test.wantTitle)
			}
			style := KanbanColumnStyle(test.status)
			if style.Status != test.status || style.Accent != test.wantAccent {
				t.Fatalf("style = %+v, want accent %q", style, test.wantAccent)
			}
			for _, token := range []Token{style.Title, style.Accent} {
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
			if len(card.Actions) != 0 {
				t.Fatalf("collapsed card %q offers %+v, want its action only once it is open", card.Item.ID, card.Actions)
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
	wantExtra := kanbanCardRowGap + kanbanCardChipHeight*2 + kanbanChipRowGap + kanbanCardRowGap + 2*kanbanRowHeight + kanbanReviewLines*kanbanRowHeight + kanbanCardRowGap + kanbanCardActionHeight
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
	if out := view.Click(card.Rect.Center()); !out.Handled || !out.Changed || out.Action != ActionToggleWorkCard || out.WorkID != "task-c" {
		t.Fatalf("card click outcome = %+v, want toggle_work_card task-c", out)
	}
	if !view.Expanded("task-c") {
		t.Fatalf("card click must expand the card")
	}
	card = cardOf(t, view, "task-c")
	if len(card.Actions) != 1 {
		t.Fatalf("open card actions = %+v, want one locate action", card.Actions)
	}
	assertRectInside(t, "locate action", card.Actions[0].Rect, card.Rect)
	if out := view.Click(card.Actions[0].Rect.Center()); !out.Handled || out.Action != ActionLocateInHexMap || out.WorkID != "task-c" {
		t.Fatalf("locate click outcome = %+v, want locate_in_hex_map task-c", out)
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
	for i, want := range []Token{TokenTextMuted, TokenHoney, TokenReview, TokenDanger, TokenSuccess} {
		if columns[i].Fill != want || columns[i].FillOpacity > 0.12 || columns[i].StrokeWidth != 0 {
			t.Fatalf("column %d = %+v, want a faint %q tray without an outline", i, columns[i], want)
		}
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
	if len(commandsWithTag(commands, "kanban.card.action.label")) != 1 {
		t.Fatalf("only the open card must render its locate action")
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
	if kind := commandsWithTag(expanded, "kanban.card.type.label"); len(kind) != 1 || kind[0].Text != "Feature" {
		t.Fatalf("card type label = %+v, want Feature", kind)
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

// kanbanStressItems returns a realistic board: long titles, long owners, every
// risk level, acceptance criteria, and reviews spread across every column.
func kanbanStressItems() []protocol.WorkItem {
	risks := protocol.RiskLevelValues()
	items := make([]protocol.WorkItem, 0, 26)
	for i := 0; i < 26; i++ {
		status := kanbanColumns[i%len(kanbanColumns)]
		item := testWorkItem("task-"+strconv.Itoa(i), status)
		item.Title = "Rebuild the responsive lane layout so no card clips at the viewport edge " + strconv.Itoa(i)
		item.Owner = "worker-with-a-long-owner-name-" + strconv.Itoa(i)
		item.Risk = risks[i%len(risks)]
		item.Acceptance = []string{
			"Vet stays clean across the stage package and every dependent module",
			"Race tests cover narrow, standard, and wide stage viewports",
			"Titles truncate with an ellipsis instead of bleeding into neighbours",
		}
		item.AcceptanceResults = &protocol.AcceptanceResults{Items: []protocol.AcceptanceItemResult{
			{Criterion: item.Acceptance[0], Met: i%2 == 0},
			{Criterion: item.Acceptance[1], Met: i%3 == 0},
		}}
		item.Review = &protocol.ReviewRecord{
			Verdict:    protocol.VerdictConcerns,
			Reviewer:   "independent-reviewer-bot",
			Note:       "Add a regression test for the narrow viewport before merging this branch",
			ReviewedAt: testNow,
		}
		items = append(items, item)
	}
	return items
}

// kanbanDeepColumnItems returns count items of one status, enough to force the
// column to scroll vertically.
func kanbanDeepColumnItems(status protocol.WorkStatus, count int) []protocol.WorkItem {
	items := make([]protocol.WorkItem, 0, count)
	for i := 0; i < count; i++ {
		item := testWorkItem("deep-"+strconv.Itoa(i), status)
		item.Title = "Stacked card " + strconv.Itoa(i)
		items = append(items, item)
	}
	return items
}

// kanbanCardFixture returns an expanded card carrying acceptance rows and a
// review note, so a test can assert every card row stays inside its slot.
func kanbanCardFixture() KanbanCard {
	item := testWorkItem("task-fixture", protocol.WorkStatusInProgress)
	item.Title = "A deliberately long card title that must be truncated with an ellipsis"
	item.Owner = "owner-with-a-long-name"
	item.Risk = protocol.RiskHigh
	item.Acceptance = []string{
		"Vet stays clean across the stage package and every dependent module",
		"Titles truncate with an ellipsis instead of bleeding into neighbours",
	}
	item.AcceptanceResults = &protocol.AcceptanceResults{Items: []protocol.AcceptanceItemResult{
		{Criterion: item.Acceptance[0], Met: true},
	}}
	item.Review = &protocol.ReviewRecord{
		Verdict:    protocol.VerdictConcerns,
		Reviewer:   "independent-reviewer-bot",
		Note:       "Add a regression test for the narrow viewport before merging this branch",
		ReviewedAt: testNow,
	}
	results := make(map[string]protocol.AcceptanceItemResult, len(item.Acceptance))
	for _, result := range item.AcceptanceResults.Items {
		results[result.Criterion] = result
	}
	card := KanbanCard{Item: item, Expanded: true}
	for _, criterion := range item.Acceptance {
		result, recorded := results[criterion]
		card.Acceptance = append(card.Acceptance, AcceptanceRow{Criterion: criterion, Met: recorded && result.Met, Recorded: recorded})
	}
	card.Review = &ReviewSummary{Verdict: item.Review.Verdict, Reviewer: item.Review.Reviewer, Note: item.Review.Note, ReviewedAt: item.Review.ReviewedAt}
	card.Actions = []Button{{
		Label:   "Locate in Hex Map",
		Action:  ActionLocateInHexMap,
		WorkID:  item.ID,
		Fill:    TokenSurface,
		Text:    TokenTextPrimary,
		Enabled: true,
	}}
	return card
}

// kanbanGeometryEpsilon absorbs float noise from layout arithmetic.
const kanbanGeometryEpsilon = 1e-6

// assertRectInside fails when inner is not contained in outer.
func assertRectInside(t *testing.T, label string, inner, outer Rect) {
	t.Helper()
	if inner.X < outer.X-kanbanGeometryEpsilon || inner.Y < outer.Y-kanbanGeometryEpsilon ||
		inner.Right() > outer.Right()+kanbanGeometryEpsilon || inner.Bottom() > outer.Bottom()+kanbanGeometryEpsilon {
		t.Fatalf("%s rect %+v escapes %+v", label, inner, outer)
	}
}

// assertRectsDisjoint fails when any two rectangles overlap with positive area.
func assertRectsDisjoint(t *testing.T, label string, rects []Rect) {
	t.Helper()
	for i := 0; i < len(rects); i++ {
		for j := i + 1; j < len(rects); j++ {
			if _, overlaps := intersectRect(rects[i], rects[j]); overlaps {
				t.Fatalf("%s rects %d (%+v) and %d (%+v) overlap", label, i, rects[i], j, rects[j])
			}
		}
	}
}

// assertCommandGeometry fails when a command carries a non-finite number, a
// non-positive extent, or a rectangle outside bounds.
func assertCommandGeometry(t *testing.T, commands []DrawCommand, bounds Rect) {
	t.Helper()
	finite := func(values ...float64) bool {
		for _, value := range values {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return false
			}
		}
		return true
	}
	for _, command := range commands {
		switch command.Kind {
		case DrawCircle:
			if !finite(command.Center.X, command.Center.Y, command.Radius) || command.Radius <= 0 {
				t.Fatalf("%s circle = %+v, want a positive finite radius", command.Tag, command)
			}
			box := Rect{
				X:      command.Center.X - command.Radius,
				Y:      command.Center.Y - command.Radius,
				Width:  2 * command.Radius,
				Height: 2 * command.Radius,
			}
			assertRectInside(t, command.Tag, box, bounds)
		case DrawPolygon:
			if len(command.Points) < 3 {
				t.Fatalf("%s polygon carries %d points", command.Tag, len(command.Points))
			}
			for _, point := range command.Points {
				if !finite(point.X, point.Y) {
					t.Fatalf("%s polygon point = %+v, want finite coordinates", command.Tag, point)
				}
				assertRectInside(t, command.Tag, Rect{X: point.X, Y: point.Y, Width: kanbanGeometryEpsilon, Height: kanbanGeometryEpsilon}, bounds)
			}
		default:
			if !finite(command.Rect.X, command.Rect.Y, command.Rect.Width, command.Rect.Height) {
				t.Fatalf("%s rect = %+v, want finite numbers", command.Tag, command.Rect)
			}
			if command.Rect.Width <= 0 || command.Rect.Height <= 0 {
				t.Fatalf("%s rect = %+v, want a positive extent", command.Tag, command.Rect)
			}
			assertRectInside(t, command.Tag, command.Rect, bounds)
		}
	}
}

// commandsOverlapping returns the commands whose area overlaps region.
func commandsOverlapping(commands []DrawCommand, region Rect) []DrawCommand {
	out := make([]DrawCommand, 0, 4)
	for _, command := range commands {
		if command.Kind == DrawCircle {
			box := Rect{
				X:      command.Center.X - command.Radius,
				Y:      command.Center.Y - command.Radius,
				Width:  2 * command.Radius,
				Height: 2 * command.Radius,
			}
			if _, ok := intersectRect(box, region); ok {
				out = append(out, command)
			}
			continue
		}
		if _, ok := intersectRect(command.Rect, region); ok {
			out = append(out, command)
		}
	}
	return out
}

func TestKanbanResponsiveColumnWidths(t *testing.T) {
	tests := []struct {
		name       string
		bounds     Rect
		wantScroll bool
	}{
		{name: "narrow", bounds: Rect{Width: 680, Height: 640}, wantScroll: true},
		{name: "standard", bounds: Rect{Width: 1000, Height: 760}, wantScroll: false},
		{name: "wide", bounds: Rect{Width: 1440, Height: 900}, wantScroll: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			view := NewKanbanView()
			view.SetBounds(test.bounds)
			view.Apply(testWorkItems())
			columns := view.Columns()
			if len(columns) != 5 {
				t.Fatalf("got %d columns, want 5", len(columns))
			}
			expandedWidth := 0.0
			contentWidth := 2 * kanbanPadding
			previousRight := math.Inf(-1)
			for _, column := range columns {
				if column.Rect.Width <= 0 || column.Rect.Height <= 0 {
					t.Fatalf("column %q has an empty rect %+v", column.Status, column.Rect)
				}
				if column.Rect.X < previousRight {
					t.Fatalf("column %q starts at %v, overlapping the previous column ending at %v", column.Status, column.Rect.X, previousRight)
				}
				previousRight = column.Rect.Right()
				contentWidth += column.Rect.Width
				if column.Rect.X >= previousRight-kanbanGeometryEpsilon {
					contentWidth += kanbanColumnGap
				}
				if column.Collapsed {
					if column.Rect.Width != kanbanCollapsedWidth {
						t.Fatalf("collapsed column %q width = %v, want %v", column.Status, column.Rect.Width, kanbanCollapsedWidth)
					}
					continue
				}
				if column.Rect.Width < kanbanColumnMinWidth || column.Rect.Width > kanbanColumnMaxWidth {
					t.Fatalf("column %q width = %v, want it inside [%v, %v]", column.Status, column.Rect.Width, kanbanColumnMinWidth, kanbanColumnMaxWidth)
				}
				if expandedWidth == 0 {
					expandedWidth = column.Rect.Width
				} else if expandedWidth != column.Rect.Width {
					t.Fatalf("expanded column %q width = %v, want every expanded column to share %v", column.Status, column.Rect.Width, expandedWidth)
				}
				assertRectInside(t, "column "+string(column.Status), column.HeaderRect, column.Rect)
				assertRectInside(t, "viewport of "+string(column.Status), column.ViewportRect, column.Rect)
			}
			if test.wantScroll {
				if view.MaxScrollX() <= 0 {
					t.Fatalf("narrow board reports MaxScrollX = %v, want horizontal scrolling", view.MaxScrollX())
				}
			} else if view.MaxScrollX() != 0 {
				t.Fatalf("board reports MaxScrollX = %v at %v wide, want every column to fit", view.MaxScrollX(), test.bounds.Width)
			}
			if view.ScrollX() != 0 {
				t.Fatalf("a fresh board must start unscrolled, got %v", view.ScrollX())
			}
			commands := view.Render(0)
			scrollbars := commandsWithTag(commands, "kanban.scrollbar")
			if test.wantScroll != (len(scrollbars) == 1) {
				t.Fatalf("rendered %d scrollbars, want %v", len(scrollbars), test.wantScroll)
			}
			for _, column := range columns {
				if column.Rect.Height > test.bounds.Height {
					t.Fatalf("column %q height %v exceeds the board height %v", column.Status, column.Rect.Height, test.bounds.Height)
				}
			}
		})
	}
}

func TestKanbanHorizontalScrollRevealsEveryColumn(t *testing.T) {
	bounds := Rect{Width: 680, Height: 640}
	view := NewKanbanView()
	view.SetBounds(bounds)
	view.Apply(testWorkItems())
	start := view.Columns()
	if !view.ScrollHorizontal(40) {
		t.Fatalf("ScrollHorizontal(40) must move a board with MaxScrollX %v", view.MaxScrollX())
	}
	if view.ScrollX() != 40 {
		t.Fatalf("ScrollX = %v, want 40", view.ScrollX())
	}
	shifted := view.Columns()
	for i := range shifted {
		if !almostEqual(shifted[i].Rect.X, start[i].Rect.X-40, kanbanGeometryEpsilon) {
			t.Fatalf("column %q moved to %v, want %v", shifted[i].Status, shifted[i].Rect.X, start[i].Rect.X-40)
		}
	}
	if !view.ScrollHorizontal(100000) {
		t.Fatalf("scrolling past the end must still clamp and report a change")
	}
	if view.ScrollX() != view.MaxScrollX() {
		t.Fatalf("ScrollX = %v, want it clamped to MaxScrollX %v", view.ScrollX(), view.MaxScrollX())
	}
	if view.ScrollHorizontal(10) {
		t.Fatalf("scrolling past the end again must report no change")
	}
	last := view.Columns()[4]
	if last.Rect.Right() > bounds.Right()+kanbanGeometryEpsilon {
		t.Fatalf("the last column ends at %v, want it inside %v", last.Rect.Right(), bounds.Right())
	}
	if !view.ScrollHorizontal(-100000) || view.ScrollX() != 0 {
		t.Fatalf("scrolling back must return ScrollX to 0, got %v", view.ScrollX())
	}
	if view.ScrollHorizontal(0) {
		t.Fatalf("a zero delta must report no change")
	}

	view.ScrollHorizontal(80)
	commands := view.Render(0)
	assertCommandsUseTokens(t, commands)
	assertCommandGeometry(t, commands, bounds)
	tracks := commandsWithTag(commands, "kanban.scrollbar")
	thumbs := commandsWithTag(commands, "kanban.scrollbar.thumb")
	if len(tracks) != 1 || len(thumbs) != 1 {
		t.Fatalf("rendered %d tracks and %d thumbs, want one scrollbar", len(tracks), len(thumbs))
	}
	assertRectInside(t, "scrollbar thumb", thumbs[0].Rect, tracks[0].Rect)
	assertRectInside(t, "scrollbar track", tracks[0].Rect, bounds)
}

func TestKanbanColumnVerticalScrollKeepsCardsInViewport(t *testing.T) {
	status := protocol.WorkStatusInProgress
	view := NewKanbanView()
	view.SetBounds(Rect{Width: 680, Height: 640})
	view.Apply(kanbanDeepColumnItems(status, 16))
	columns := view.Columns()
	column := columnOfStatus(t, columns, status)
	if column.MaxScrollY <= 0 {
		t.Fatalf("column MaxScrollY = %v, want a scrollable stack of 16 cards", column.MaxScrollY)
	}
	if column.ScrollY != 0 {
		t.Fatalf("a fresh column must start unscrolled, got %v", column.ScrollY)
	}
	if !view.ScrollColumn(status, 120) || view.ScrollY(status) != 120 {
		t.Fatalf("ScrollColumn(120) = scrollY %v, want 120", view.ScrollY(status))
	}
	if !view.ScrollColumn(status, 100000) || view.ScrollY(status) != view.MaxScrollY(status) {
		t.Fatalf("ScrollColumn past the end = scrollY %v, want the clamp %v", view.ScrollY(status), view.MaxScrollY(status))
	}
	if view.ScrollColumn(status, 10) {
		t.Fatalf("scrolling past the end again must report no change")
	}
	if view.ScrollColumn(protocol.WorkStatusDone, 10) {
		t.Fatalf("the collapsed done rail must not scroll")
	}
	if view.ScrollColumn(protocol.WorkStatusCancelled, 10) {
		t.Fatalf("an unknown status must not scroll")
	}

	scrolled := columnOfStatus(t, view.Columns(), status)
	lastCard := scrolled.Cards[len(scrolled.Cards)-1]
	assertRectInside(t, "the last card at full scroll", lastCard.Rect, scrolled.ViewportRect)
	if len(scrolled.Cards) != 16 {
		t.Fatalf("column laid out %d cards, want 16", len(scrolled.Cards))
	}
	kanbanRects := make([]Rect, 0, len(scrolled.Cards))
	for _, card := range scrolled.Cards {
		kanbanRects = append(kanbanRects, card.Rect)
	}
	assertRectsDisjoint(t, "scrolled cards", kanbanRects)

	commands := view.Render(0)
	assertCommandsUseTokens(t, commands)
	assertCommandGeometry(t, commands, Rect{Width: 680, Height: 640})
	rendered := commandsWithTag(commands, "kanban.card")
	if len(rendered) == 0 || len(rendered) >= len(scrolled.Cards) {
		t.Fatalf("rendered %d card surfaces at full scroll, want a clipped subset of %d", len(rendered), len(scrolled.Cards))
	}
	for _, command := range rendered {
		assertRectInside(t, "rendered card", command.Rect, scrolled.ViewportRect)
	}
	for _, command := range commandsWithTag(commands, "kanban.column.scrollbar.thumb") {
		assertRectInside(t, "column scrollbar thumb", command.Rect, scrolled.Rect)
	}
	if thumbs := commandsWithTag(commands, "kanban.column.scrollbar.thumb"); len(thumbs) != 1 {
		t.Fatalf("rendered %d column scrollbar thumbs, want 1", len(thumbs))
	}
}

func TestKanbanRenderGeometryInvariants(t *testing.T) {
	tests := []struct {
		name   string
		bounds Rect
	}{
		{name: "narrow", bounds: Rect{Width: 680, Height: 640}},
		{name: "standard", bounds: Rect{Width: 1000, Height: 760}},
		{name: "wide", bounds: Rect{Width: 1440, Height: 900}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			view := NewKanbanView()
			view.SetBounds(test.bounds)
			view.Apply(kanbanStressItems())
			view.ToggleCard("task-1")
			view.ToggleColumn(protocol.WorkStatusDone)
			states := []struct {
				name string
				move func()
			}{
				{name: "at rest", move: func() {}},
				{name: "scrolled", move: func() {
					view.ScrollHorizontal(73)
					view.ScrollColumn(protocol.WorkStatusInProgress, 137)
					view.ScrollColumn(protocol.WorkStatusDone, 41)
				}},
			}
			for _, state := range states {
				state.move()
				commands := view.Render(0)
				assertCommandsUseTokens(t, commands)
				assertCommandGeometry(t, commands, test.bounds)

				columnRects := make([]Rect, 0, len(view.Columns()))
				for _, column := range view.Columns() {
					columnRects = append(columnRects, column.Rect)
				}
				assertRectsDisjoint(t, "columns", columnRects)

				cardRects := make([]Rect, 0, 32)
				for _, command := range commandsWithTag(commands, "kanban.card") {
					cardRects = append(cardRects, command.Rect)
				}
				assertRectsDisjoint(t, "cards", cardRects)
				for _, command := range commands {
					if !strings.HasPrefix(command.Tag, "kanban.card.") {
						continue
					}
					box := command.Rect
					if command.Kind == DrawCircle {
						box = Rect{X: command.Center.X - command.Radius, Y: command.Center.Y - command.Radius, Width: 2 * command.Radius, Height: 2 * command.Radius}
					}
					if !rectInsideAny(box, cardRects) {
						t.Fatalf("%s rect %+v escapes every rendered card in the %s state", command.Tag, box, state.name)
					}
				}
			}
		})
	}
}

// rectInsideAny reports whether r lies inside one of the candidate rectangles.
func rectInsideAny(r Rect, candidates []Rect) bool {
	for _, candidate := range candidates {
		if r.X >= candidate.X-kanbanGeometryEpsilon && r.Y >= candidate.Y-kanbanGeometryEpsilon &&
			r.Right() <= candidate.Right()+kanbanGeometryEpsilon && r.Bottom() <= candidate.Bottom()+kanbanGeometryEpsilon {
			return true
		}
	}
	return false
}

// columnOfStatus returns the laid-out column of one lifecycle status.
func columnOfStatus(t *testing.T, columns []KanbanColumn, status protocol.WorkStatus) KanbanColumn {
	t.Helper()
	for _, column := range columns {
		if column.Status == status {
			return column
		}
	}
	t.Fatalf("column %q is not laid out on the board", status)
	return KanbanColumn{}
}

func TestKanbanCardRowsNeverOverlap(t *testing.T) {
	// Card widths produced by the narrow, standard, and wide column widths.
	for _, width := range []float64{172, 262, 292} {
		card := kanbanCardFixture()
		card.Rect = Rect{X: 20, Y: 40, Width: width}
		card.Rect.Height = kanbanCardHeight(card)
		layoutKanbanCardActions(&card)
		commands := kanbanCardCommands(card)
		assertCommandsUseTokens(t, commands)
		assertCommandGeometry(t, commands, card.Rect)

		siblings := make([]Rect, 0, 12)
		for _, command := range commands {
			switch command.Tag {
			case "kanban.card.title", "kanban.card.type", "kanban.card.risk", "kanban.card.owner", "kanban.card.avatar.label",
				"kanban.card.progress.track", "kanban.card.progress", "kanban.card.action",
				"kanban.card.acceptance.dot", "kanban.card.acceptance", "kanban.card.acceptance.state",
				"kanban.card.review", "kanban.card.reviewer", "kanban.card.review.note":
				siblings = append(siblings, command.Rect)
			}
		}
		if len(siblings) < 8 {
			t.Fatalf("card width %v emitted %d sibling rows, want the full card chrome", width, len(siblings))
		}
		assertRectsDisjoint(t, fmt.Sprintf("card %v rows", width), siblings)

		for _, nested := range []struct {
			label string
			outer string
			inner string
		}{
			{"risk label", "kanban.card.risk", "kanban.card.risk.label"},
			{"type label", "kanban.card.type", "kanban.card.type.label"},
			{"action label", "kanban.card.action", "kanban.card.action.label"},
			{"progress fill", "kanban.card.progress.track", "kanban.card.progress.fill"},
		} {
			outer := commandsWithTag(commands, nested.outer)
			inner := commandsWithTag(commands, nested.inner)
			if len(outer) != 1 || len(inner) != 1 {
				t.Fatalf("card width %v rendered %d %s and %d %s, want one of each", width, len(outer), nested.outer, len(inner), nested.inner)
			}
			assertRectInside(t, nlb(nested.label, width), inner[0].Rect, outer[0].Rect)
		}
	}
}

// nlb labels a card width for assertion messages.
func nlb(label string, width float64) string {
	return fmt.Sprintf("%s at card width %.0f", label, width)
}

func TestKanbanLongTitlesTruncateToCardWidth(t *testing.T) {
	item := testWorkItem("task-cjk", protocol.WorkStatusInProgress)
	item.Title = "修復看板在窄視窗下的破圖問題並且確保所有文字都能正確裁切不會溢位或重疊 neighboring labels"
	item.Owner = "擁有者名稱非常長需要被裁切處理"
	item.Acceptance = []string{"驗收條件文字非常長必須被安全裁切成卡片寬度之內而不會超出邊界"}
	view := NewKanbanView()
	view.SetBounds(Rect{Width: 680, Height: 640})
	view.Apply([]protocol.WorkItem{item})
	view.ToggleCard("task-cjk")
	column := columnOfStatus(t, view.Columns(), protocol.WorkStatusInProgress)
	if len(column.Cards) != 1 {
		t.Fatalf("column laid out %d cards, want 1", len(column.Cards))
	}
	card := column.Cards[0]
	contentX, contentWidth := kanbanCardContent(card.Rect)
	if contentWidth <= 0 {
		t.Fatalf("card content width = %v, want a positive slot", contentWidth)
	}
	commands := kanbanCardCommands(card)
	for _, tag := range []string{"kanban.card.title", "kanban.card.type.label", "kanban.card.owner", "kanban.card.acceptance", "kanban.card.action.label"} {
		matched, want := commandsWithTag(commands, tag), 1
		if tag == "kanban.card.title" {
			want = kanbanCardTitleLines
		}
		if len(matched) != want {
			t.Fatalf("%s rendered %d times, want %d", tag, len(matched), want)
		}
		for _, command := range matched {
			if command.Rect.X < contentX-kanbanGeometryEpsilon || command.Rect.Right() > contentX+contentWidth+kanbanGeometryEpsilon {
				t.Fatalf("%s rect %+v escapes the card content slot [%v, %v]", tag, command.Rect, contentX, contentX+contentWidth)
			}
			if measured := textWidth(command.Text, command.FontSize); measured > command.Rect.Width+kanbanGeometryEpsilon {
				t.Fatalf("%s = %q measures %v, wider than its slot %v", tag, command.Text, measured, command.Rect.Width)
			}
		}
	}
	titles := commandsWithTag(commands, "kanban.card.title")
	if strings.HasSuffix(titles[0].Text, "...") || !strings.HasSuffix(titles[1].Text, "...") {
		t.Fatalf("a long CJK title = %q, %q, want a full first line and an ellipsis on the last", titles[0].Text, titles[1].Text)
	}
}

func TestKanbanEmptyBoardState(t *testing.T) {
	bounds := Rect{Width: 1000, Height: 760}
	view := NewKanbanView()
	view.SetBounds(bounds)
	commands := view.Render(0)
	assertCommandsUseTokens(t, commands)
	assertCommandGeometry(t, commands, bounds)
	for _, tag := range []string{"kanban.empty", "kanban.empty.title", "kanban.empty.body", "kanban.empty.hint"} {
		if len(commandsWithTag(commands, tag)) != 1 {
			t.Fatalf("%s rendered %d times, want 1", tag, len(commandsWithTag(commands, tag)))
		}
	}
	if len(commandsWithTag(commands, "kanban.column")) != 0 {
		t.Fatalf("an empty board must not render column surfaces")
	}
	if len(commandsWithTag(commands, "kanban.card")) != 0 {
		t.Fatalf("an empty board must not render cards")
	}
	card := commandsWithTag(commands, "kanban.empty")[0].Rect
	if !almostEqual(card.Center().X, bounds.Center().X, 1) || !almostEqual(card.Center().Y, bounds.Center().Y, 1) {
		t.Fatalf("empty state card %+v is not centered on the board %+v", card, bounds)
	}
	if len(view.Columns()) != 5 {
		t.Fatalf("an empty board still lays out %d columns, want 5", len(view.Columns()))
	}
	if out := view.Click(card.Center()); out.Handled {
		t.Fatalf("clicking the empty state = %+v, want an unhandled miss", out)
	}

	tiny := NewKanbanView()
	tiny.SetBounds(Rect{Width: 240, Height: 180})
	tinyCommands := tiny.Render(0)
	assertCommandsUseTokens(t, tinyCommands)
	assertCommandGeometry(t, tinyCommands, Rect{Width: 240, Height: 180})
}

func TestKanbanEmptyColumnPlaceholder(t *testing.T) {
	view := NewKanbanView()
	view.SetBounds(Rect{Width: 1440, Height: 900})
	view.Apply([]protocol.WorkItem{testWorkItem("task-a", protocol.WorkStatusOpen)})
	columns := view.Columns()
	commands := view.Render(0)
	assertCommandsUseTokens(t, commands)
	placeholders := commandsWithTag(commands, "kanban.column.empty")
	if len(placeholders) != 3 {
		t.Fatalf("rendered %d empty column placeholders, want 3", len(placeholders))
	}
	for i, command := range placeholders {
		if command.Text != "No work items" {
			t.Fatalf("empty column %d says %q, want No work items", i, command.Text)
		}
		assertRectInside(t, fmt.Sprintf("empty placeholder %d", i), command.Rect, columns[i+1].Rect)
	}
	open := columnOfStatus(t, columns, protocol.WorkStatusOpen)
	if open.Count != 1 || len(open.Cards) != 1 {
		t.Fatalf("the open column = %+v, want its single card", open)
	}
	for _, command := range commandsOverlapping(commands, open.Rect) {
		if command.Tag == "kanban.column.empty" {
			t.Fatalf("a populated column must not render an empty placeholder")
		}
	}
}

func TestKanbanCollapsedRailStaysInsideItsColumn(t *testing.T) {
	view := newTestKanban(t)
	commands := view.Render(0)
	done := columnOfStatus(t, view.Columns(), protocol.WorkStatusDone)
	if !done.Collapsed || done.Rect.Width != kanbanCollapsedWidth {
		t.Fatalf("done column = %+v, want a collapsed rail", done)
	}
	inside := commandsOverlapping(commands, done.Rect)
	if len(inside) == 0 {
		t.Fatalf("the collapsed rail rendered nothing")
	}
	tags := make(map[string]int, len(inside))
	rects := make([]Rect, 0, len(inside))
	for _, command := range inside {
		tags[command.Tag]++
		switch command.Tag {
		case "kanban.column":
			// The tray of the column holds every rail primitive.
			continue
		}
		switch command.Kind {
		case DrawCircle:
			rects = append(rects, Rect{
				X:      command.Center.X - command.Radius,
				Y:      command.Center.Y - command.Radius,
				Width:  2 * command.Radius,
				Height: 2 * command.Radius,
			})
		default:
			rects = append(rects, command.Rect)
			assertRectInside(t, command.Tag, command.Rect, done.Rect)
		}
	}
	if tags["kanban.column.dot"] != 1 || tags["kanban.column.title"] != 1 || tags["kanban.column.count"] != 1 {
		t.Fatalf("collapsed rail tags = %+v, want a dot, a title, and one count pill", tags)
	}
	if tags["kanban.card"] != 0 || tags["kanban.column.empty"] != 0 {
		t.Fatalf("collapsed rail tags = %+v, want no cards and no placeholder", tags)
	}
	assertRectsDisjoint(t, "collapsed rail", rects)
}

func TestKanbanRenderWithoutBounds(t *testing.T) {
	view := NewKanbanView()
	view.Apply(testWorkItems())
	if commands := view.Render(0); len(commands) != 0 {
		t.Fatalf("a board without bounds rendered %d commands, want none", len(commands))
	}
	if view.ScrollHorizontal(10) || view.ScrollColumn(protocol.WorkStatusOpen, 10) {
		t.Fatalf("a board without bounds must not scroll")
	}
	view.SetBounds(Rect{X: 10, Y: 10, Width: -400, Height: -200})
	if commands := view.Render(0); len(commands) != 0 {
		t.Fatalf("a negatively sized board rendered %d commands, want none", len(commands))
	}
	columns := view.Columns()
	if len(columns) != 5 {
		t.Fatalf("a negatively sized board laid out %d columns, want 5", len(columns))
	}
	for _, column := range columns {
		if column.Rect.Width < 0 || column.Rect.Height < 0 {
			t.Fatalf("column %q has a negative extent %+v", column.Status, column.Rect)
		}
	}
}

func TestKanbanReviewRegressions(t *testing.T) {
	// 1. Empty board never accumulates horizontal scroll or handles arrow scroll keys.
	empty := NewKanbanView()
	empty.SetBounds(Rect{Width: 680, Height: 640})
	if empty.MaxScrollX() != 0 {
		t.Fatalf("empty board MaxScrollX = %v, want 0", empty.MaxScrollX())
	}
	if out := empty.Key("right"); out.Handled || out.Changed {
		t.Fatalf("empty board Key(right) = %+v, want unhandled", out)
	}
	if empty.ScrollX() != 0 {
		t.Fatalf("empty board ScrollX = %v, want 0", empty.ScrollX())
	}

	// 2. Partially clipped text commands are dropped rather than shrunk and re-aligned.
	scrolled := NewKanbanView()
	scrolled.SetBounds(Rect{Width: 680, Height: 640})
	scrolled.Apply(kanbanDeepColumnItems(protocol.WorkStatusOpen, 12))
	scrolled.ScrollHorizontal(100)
	scrolled.ScrollColumn(protocol.WorkStatusOpen, 25)
	cmds := scrolled.Render(0)
	assertCommandGeometry(t, cmds, Rect{Width: 680, Height: 640})
	for _, cmd := range cmds {
		if cmd.Kind != DrawText {
			continue
		}
		if cmd.Rect.Height < cmd.FontSize {
			t.Fatalf("text command %q (%q) has clipped height %v < fontSize %v", cmd.Tag, cmd.Text, cmd.Rect.Height, cmd.FontSize)
		}
	}

	// 3. Very short canvases never emit negative-Y scrollbars or out-of-column chrome.
	for _, h := range []float64{10, 40, 70} {
		shortBounds := Rect{Width: 680, Height: h}
		shortView := NewKanbanView()
		shortView.SetBounds(shortBounds)
		shortView.Apply(testWorkItems())
		shortCmds := shortView.Render(0)
		assertCommandGeometry(t, shortCmds, shortBounds)
	}

	// 4. Hiding a scrolled column clears its residual scroll state.
	filtered := NewKanbanView()
	filtered.SetBounds(Rect{Width: 680, Height: 640})
	filtered.Apply(kanbanDeepColumnItems(protocol.WorkStatusInProgress, 16))
	if !filtered.ScrollColumn(protocol.WorkStatusInProgress, 100) {
		t.Fatal("expected in_progress column to scroll")
	}
	filtered.ToggleStatusFilter(protocol.WorkStatusOpen)
	if filtered.ScrollY(protocol.WorkStatusInProgress) != 0 || filtered.MaxScrollY(protocol.WorkStatusInProgress) != 0 {
		t.Fatalf("hidden column retained scroll state: scrollY=%v maxScrollY=%v",
			filtered.ScrollY(protocol.WorkStatusInProgress), filtered.MaxScrollY(protocol.WorkStatusInProgress))
	}
}

// TestKanbanMarginsAreEven pins the rhythm of the board: the same margin at
// every edge and between the columns, the same gutter around the cards of a
// column, and the same padding on both sides of what a card and a header say.
func TestKanbanMarginsAreEven(t *testing.T) {
	for _, width := range []float64{420, 680, 780, 1000, 1200, 1448} {
		t.Run(fmt.Sprintf("width %.0f", width), func(t *testing.T) {
			bounds := Rect{X: 5, Y: 48, Width: width, Height: 700}
			view := NewKanbanView()
			view.SetBounds(bounds)
			view.Apply(kanbanStressItems())
			columns := view.Columns()
			near := func(what string, got, want float64) {
				t.Helper()
				if !almostEqual(got, want, kanbanGeometryEpsilon) {
					t.Errorf("%s = %v, want %v", what, got, want)
				}
			}
			near("left margin", columns[0].Rect.X-bounds.X, kanbanPadding)
			near("top margin", columns[0].Rect.Y-bounds.Y-view.NavigationHeight(), kanbanPadding)
			near("bottom margin", bounds.Bottom()-columns[0].Rect.Bottom(), kanbanPadding)
			lastInView := columns[0]
			for i, column := range columns {
				if i > 0 {
					near("gap before "+column.Title, column.Rect.X-columns[i-1].Rect.Right(), kanbanPadding)
				}
				if column.Rect.X < bounds.Right()-kanbanGeometryEpsilon {
					lastInView = column
				}
				for _, card := range column.Cards {
					near("left gutter of "+column.Title, card.Rect.X-column.Rect.X, kanbanGutter)
					near("right gutter of "+column.Title, column.Rect.Right()-card.Rect.Right(), kanbanGutter)
				}
				near("bottom gutter of "+column.Title, column.Rect.Bottom()-column.ViewportRect.Bottom(), kanbanGutter)
			}
			near("right margin", bounds.Right()-lastInView.Rect.Right(), kanbanPadding)

			column := columns[1]
			textLeft, textWidth := kanbanCardContent(column.Cards[0].Rect)
			header := kanbanColumnHeaderCommands(column)
			near("header left edge", header[0].Center.X-header[0].Radius, textLeft)
			near("header right edge", header[len(header)-1].Rect.Right(), textLeft+textWidth)
		})
	}
}

func TestWrapTextWidth(t *testing.T) {
	tests := []struct {
		name  string
		text  string
		width float64
		want  []string
	}{
		{name: "fits", text: "Short title", width: 200, want: []string{"Short title"}},
		{name: "breaks between words", text: "Highlight files in the deck", width: 110, want: []string{"Highlight files in", "the deck"}},
		{name: "breaks between CJK characters", text: "修復看板破圖", width: 60, want: []string{"修復看板", "破圖"}},
		{name: "breaks a word that is longer than a line", text: "abcdefghijklmnop", width: 80, want: []string{"abcdefghijkl", "mnop"}},
		{name: "collapses blanks", text: "  a \n b  ", width: 200, want: []string{"a b"}},
		{name: "empty", text: "   ", width: 200},
		{name: "no room", text: "title", width: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := wrapTextWidth(test.text, test.width, FontSizeBody, 2)
			if !slices.Equal(got, test.want) {
				t.Fatalf("wrapTextWidth = %q, want %q", got, test.want)
			}
		})
	}
}
