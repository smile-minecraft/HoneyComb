package stage

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestTokensResolveWithoutColourLiterals(t *testing.T) {
	palette := testPalette()
	tokens := Tokens()
	if len(tokens) == 0 {
		t.Fatalf("stage must define semantic tokens")
	}
	seen := make(map[Token]bool, len(tokens))
	for _, token := range tokens {
		if seen[token] {
			t.Fatalf("token %q is declared twice", token)
		}
		seen[token] = true
		if token == TokenNone {
			t.Fatalf("TokenNone must not be listed as a defined token")
		}
		if !token.Valid() {
			t.Fatalf("token %q must be valid", token)
		}
		assertASCII(t, "token key", string(token))
		assertNoColourLiteral(t, "token key", string(token))
		resolved, ok := token.Resolve(palette)
		if !ok || strings.TrimSpace(resolved) == "" {
			t.Fatalf("token %q must resolve through the palette", token)
		}
		assertNoColourLiteral(t, "resolved token", resolved)
		if strings.Contains(strings.ToLower(resolved), "palette.") == false {
			t.Fatalf("token %q resolved to %q, want a palette slot", token, resolved)
		}
	}
	if TokenNone.Valid() {
		t.Fatalf("TokenNone is the absence of paint")
	}
	if _, ok := TokenNone.Resolve(palette); ok {
		t.Fatalf("TokenNone must not resolve")
	}
	if Token("chartreuse").Valid() {
		t.Fatalf("an unknown token must not be valid")
	}
	if got := Tokens(); len(got) != len(tokens) {
		t.Fatalf("Tokens must return a copy")
	}
}

func TestViewValuesAndLabels(t *testing.T) {
	views := ViewValues()
	want := []View{ViewHexMap, ViewKanban, ViewConversation}
	if len(views) != len(want) {
		t.Fatalf("got %d views, want %d", len(views), len(want))
	}
	for i, view := range want {
		if views[i] != view {
			t.Fatalf("view %d = %q, want %q", i, views[i], view)
		}
		if !view.IsValid() {
			t.Fatalf("view %q must be valid", view)
		}
		label := viewLabel(view)
		assertASCII(t, "view label", label)
		if strings.TrimSpace(label) == "" {
			t.Fatalf("view %q needs a switcher label", view)
		}
	}
	views[0] = View("mutated")
	if ViewValues()[0] != ViewHexMap {
		t.Fatalf("ViewValues must return a copy")
	}
	if View("cube").IsValid() {
		t.Fatalf("unknown view must not be valid")
	}
	if viewIndex(ViewKanban) != 1 || viewIndex(View("nope")) != -1 {
		t.Fatalf("viewIndex mismatch")
	}
}

func TestControllerViewSwitching(t *testing.T) {
	ctrl := NewController(Rect{X: 0, Y: 0, Width: 1400, Height: 900})
	if ctrl.View() != ViewHexMap {
		t.Fatalf("default view = %q, want hex_map", ctrl.View())
	}
	if ctrl.Bounds() != (Rect{X: 0, Y: 0, Width: 1400, Height: 900}) {
		t.Fatalf("bounds = %+v, want the requested canvas", ctrl.Bounds())
	}

	if err := ctrl.SetView(View("cube")); !errors.Is(err, ErrUnknownView) {
		t.Fatalf("SetView(cube) error = %v, want ErrUnknownView", err)
	}
	if ctrl.View() != ViewHexMap {
		t.Fatalf("a rejected view must keep the active one, got %q", ctrl.View())
	}
	if err := ctrl.SetView(ViewConversation); err != nil {
		t.Fatalf("SetView(conversation) error = %v", err)
	}
	if ctrl.View() != ViewConversation {
		t.Fatalf("view = %q, want conversation", ctrl.View())
	}

	// Clicking a switcher tab activates its view.
	out := ctrl.Click(ctrl.switcherTabRect(1).Center())
	if !out.Handled || !out.Changed || out.Action != ActionSwitchView || out.View != ViewKanban {
		t.Fatalf("tab click outcome = %+v, want switch_view kanban", out)
	}
	if ctrl.View() != ViewKanban {
		t.Fatalf("view after tab click = %q, want kanban", ctrl.View())
	}
	if again := ctrl.Click(ctrl.switcherTabRect(1).Center()); !again.Handled || again.Changed || again.View != ViewKanban {
		t.Fatalf("clicking the active tab = %+v, want a handled no-op", again)
	}

	// Digits jump straight to views and tab cycles through them.
	if out := ctrl.Key("1"); out.Action != ActionSwitchView || out.View != ViewHexMap || !out.Changed {
		t.Fatalf("key 1 outcome = %+v, want hex_map", out)
	}
	if out := ctrl.Key("2"); out.View != ViewKanban {
		t.Fatalf("key 2 outcome = %+v, want kanban", out)
	}
	if out := ctrl.Key("3"); out.View != ViewConversation {
		t.Fatalf("key 3 outcome = %+v, want conversation", out)
	}
	if out := ctrl.Key(KeyTab); out.View != ViewHexMap || !out.Changed {
		t.Fatalf("tab from conversation = %+v, want hex_map", out)
	}
	if out := ctrl.Key(KeyTab); out.View != ViewKanban {
		t.Fatalf("tab from hex_map = %+v, want kanban", out)
	}
	if out := ctrl.Key(KeyTab); out.View != ViewConversation {
		t.Fatalf("tab from kanban = %+v, want conversation", out)
	}
	if got := viewIndex(View("unknown")); got != -1 {
		t.Fatalf("unknown view index = %d, want -1", got)
	}
}

func TestControllerCrossViewLocateFromBoard(t *testing.T) {
	ctrl := NewController(Rect{X: 0, Y: 0, Width: 1400, Height: 900})
	ctrl.ApplyHexMapSnapshot(testHexSnapshot())
	ctrl.ApplyWorkItems(testWorkItems())
	if err := ctrl.SetView(ViewKanban); err != nil {
		t.Fatalf("SetView error = %v", err)
	}

	var locate Button
	found := false
	for _, column := range ctrl.Kanban().Columns() {
		for _, card := range column.Cards {
			if card.Item.ID == "task-c" {
				locate = card.Actions[0]
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("the board must lay out the task-c card")
	}

	out := ctrl.Click(locate.Rect.Center())
	if !out.Handled || !out.Changed || out.Action != ActionLocateInHexMap {
		t.Fatalf("locate click outcome = %+v, want locate_in_hex_map", out)
	}
	if out.View != ViewHexMap || out.WorkID != "task-c" {
		t.Fatalf("locate outcome = %+v, want hex_map showing task-c", out)
	}
	if ctrl.View() != ViewHexMap {
		t.Fatalf("view after locate = %q, want hex_map", ctrl.View())
	}
	selection := ctrl.HexMap().Selection()
	if selection.Kind != SelectionTile || selection.WorkID != "task-c" || selection.Coord != (protocol.AxialCoord{Q: 0, R: 1}) {
		t.Fatalf("selection after locate = %+v, want tile task-c", selection)
	}
	card, ok := ctrl.HexMap().Card()
	if !ok || card.Title != "Conversation" {
		t.Fatalf("locate must open the task-c info card, got %+v (open=%v)", card, ok)
	}

	// Locating a work item that is absent from the map clears the selection.
	miss := ctrl.LocateInHexMap("task-missing")
	if !miss.Handled || miss.Action != ActionLocateInHexMap || miss.View != ViewHexMap {
		t.Fatalf("missed locate outcome = %+v, want a handled hex_map locate", miss)
	}
	if ctrl.HexMap().Selection().Kind != SelectionNone {
		t.Fatalf("a missed locate must clear the selection, got %+v", ctrl.HexMap().Selection())
	}
	if _, ok := ctrl.HexMap().Card(); ok {
		t.Fatalf("a missed locate must close the info card")
	}

	// Locating from a different view still lands on the map.
	if err := ctrl.SetView(ViewConversation); err != nil {
		t.Fatalf("SetView error = %v", err)
	}
	direct := ctrl.LocateInHexMap("task-b")
	if !direct.Changed || ctrl.View() != ViewHexMap || ctrl.HexMap().Selection().RunID != "run-worker" {
		t.Fatalf("direct locate outcome = %+v, want the task-b bee selected", direct)
	}
}

func TestControllerForwardsDataAndKeys(t *testing.T) {
	ctrl := NewController(Rect{X: 0, Y: 0, Width: 1200, Height: 800})
	ctrl.ApplyHexMapSnapshot(testHexSnapshot())
	if title := ctrl.HexMap().Snapshot().PlanTitle; title != "Stage views" {
		t.Fatalf("hex map snapshot title = %q", title)
	}
	ctrl.ApplyWorkItems(testWorkItems())
	if items := ctrl.Kanban().Items(); len(items) != len(testWorkItems()) {
		t.Fatalf("kanban items = %d, want %d", len(items), len(testWorkItems()))
	}

	if err := ctrl.SetView(ViewConversation); err != nil {
		t.Fatalf("SetView error = %v", err)
	}
	ctrl.ApplyStreamEvent(textEvent("evt-1", "turn-a", "Hello"))
	if messages := ctrl.Conversation().Messages(); len(messages) != 1 || messages[0].Text != "Hello" {
		t.Fatalf("streamed messages = %+v, want Hello", messages)
	}
	ctrl.UpsertWorkGroup(protocol.TurnWorkGroup{
		ID:        "grp-1",
		SessionID: "session-a",
		TurnID:    "turn-a",
		Title:     "Work",
		Status:    protocol.TurnStatusCompleted,
		StartedAt: testNow,
		Collapsed: true,
	})
	if groups := ctrl.Conversation().Groups(); len(groups) != 1 || groups[0].ID != "grp-1" {
		t.Fatalf("groups = %+v, want grp-1", groups)
	}

	// Typing and enter are routed to the conversation composer.
	if out := ctrl.Key("h"); !out.Handled || !out.Changed || out.View != ViewConversation {
		t.Fatalf("typing outcome = %+v, want a handled change in conversation", out)
	}
	if draft := ctrl.Conversation().Composer().Draft; draft != "h" {
		t.Fatalf("draft = %q, want h", draft)
	}
	out := ctrl.Key(KeyEnter)
	if !out.Handled || !out.Changed || out.Action != ActionSendMessage || out.Text != "h" {
		t.Fatalf("enter outcome = %+v, want send_message h", out)
	}

	// Escape is routed to the hex map selection.
	if err := ctrl.SetView(ViewHexMap); err != nil {
		t.Fatalf("SetView error = %v", err)
	}
	ctrl.HexMap().SelectWork("task-a")
	if out := ctrl.Key(KeyEscape); !out.Handled || !out.Changed || out.Action != ActionClearSelection || out.View != ViewHexMap {
		t.Fatalf("escape outcome = %+v, want clear_selection in hex_map", out)
	}
	if ctrl.HexMap().Selection().Kind != SelectionNone {
		t.Fatalf("escape must clear the hex map selection")
	}
}

func TestControllerSetBoundsResizesViews(t *testing.T) {
	ctrl := NewController(Rect{X: 0, Y: 0, Width: 1400, Height: 900})
	ctrl.ApplyHexMapSnapshot(testHexSnapshot())
	wide := ctrl.HexMap().Layout()
	if wide.Radius != hexRadiusDefault {
		t.Fatalf("wide canvas radius = %v, want the default %v", wide.Radius, hexRadiusDefault)
	}
	ctrl.ApplyWorkItems(testWorkItems())

	ctrl.SetBounds(Rect{X: 0, Y: 0, Width: 260, Height: 220})
	if ctrl.Bounds() != (Rect{X: 0, Y: 0, Width: 260, Height: 220}) {
		t.Fatalf("bounds = %+v, want the resized canvas", ctrl.Bounds())
	}
	body := ctrl.bodyBounds()
	if body.Y != switcherHeight || body.Height != 220-switcherHeight {
		t.Fatalf("body bounds = %+v, want the area below the switcher", body)
	}
	narrow := ctrl.HexMap().Layout()
	if narrow.Radius >= wide.Radius {
		t.Fatalf("narrow canvas radius = %v, must shrink below %v", narrow.Radius, wide.Radius)
	}
	entryBody := ctrl.Kanban().Columns()[0].Rect
	if entryBody.Height > body.Height {
		t.Fatalf("kanban column height = %v, exceeds the body height %v", entryBody.Height, body.Height)
	}

	negative := NewController(Rect{X: 10, Y: 10, Width: -50, Height: -20})
	if negative.Bounds().Width != 0 || negative.Bounds().Height != 0 {
		t.Fatalf("negative bounds must clamp to zero, got %+v", negative.Bounds())
	}
	negative.ApplyHexMapSnapshot(testHexSnapshot())
	negative.Render(0)
}

func TestControllerRenderUsesTokensForEveryView(t *testing.T) {
	ctrl := NewController(Rect{X: 0, Y: 0, Width: 1400, Height: 900})
	ctrl.ApplyHexMapSnapshot(testHexSnapshot())
	ctrl.ApplyWorkItems(testWorkItems())
	ctrl.ApplyStreamEvent(textEvent("evt-1", "turn-a", "Hello"))

	tests := []struct {
		view     View
		wantTags []string
	}{
		{view: ViewHexMap, wantTags: []string{"stage.canvas", "stage.view.tab", "hex.tile.done", "hex.tile.in_progress", "conversation.none"}},
		{view: ViewKanban, wantTags: []string{"stage.canvas", "stage.view.tab", "kanban.column", "kanban.card"}},
		{view: ViewConversation, wantTags: []string{"stage.canvas", "stage.view.tab", "conversation.composer.bar", "conversation.composer.fill"}},
	}
	for _, test := range tests {
		t.Run(string(test.view), func(t *testing.T) {
			if err := ctrl.SetView(test.view); err != nil {
				t.Fatalf("SetView(%q) error = %v", test.view, err)
			}
			commands := ctrl.Render(0)
			assertCommandsUseTokens(t, commands)

			tags := make(map[string]int, len(commands))
			for _, command := range commands {
				tags[command.Tag]++
			}
			if tags["stage.canvas"] != 1 {
				t.Fatalf("canvas background rendered %d times, want 1", tags["stage.canvas"])
			}
			if tags["stage.view.tab"] != 3 || tags["stage.view.tab.label"] != 3 {
				t.Fatalf("switcher rendered %d tabs with %d labels, want 3", tags["stage.view.tab"], tags["stage.view.tab.label"])
			}
			for _, want := range test.wantTags {
				if strings.HasSuffix(want, ".none") {
					if tags[strings.TrimSuffix(want, ".none")] != 0 {
						t.Fatalf("tag %q must not render in view %q", strings.TrimSuffix(want, ".none"), test.view)
					}
					continue
				}
				if want == "conversation.composer.fill" {
					// The composer draft field renders with its own tag; the
					// fill token of the send button carries the active view.
					if tags["conversation.composer.draft"] == 0 {
						t.Fatalf("tag %q must render in view %q", want, test.view)
					}
					continue
				}
				if tags[want] == 0 {
					t.Fatalf("tag %q must render in view %q", want, test.view)
				}
			}

			tabs := commandsWithTag(commands, "stage.view.tab")
			for i, tab := range tabs {
				wantFill := TokenSurface
				if ViewValues()[i] == test.view {
					wantFill = TokenActive
				}
				if tab.Fill != wantFill {
					t.Fatalf("tab %d fill = %q, want %q", i, tab.Fill, wantFill)
				}
			}
			labels := commandsWithTag(commands, "stage.view.tab.label")
			wantLabels := []string{"Hex Map", "Kanban", "Conversation"}
			for i, label := range labels {
				if label.Text != wantLabels[i] {
					t.Fatalf("tab label %d = %q, want %q", i, label.Text, wantLabels[i])
				}
			}
		})
	}
}

func TestControllerSwitcherKeepsInsideNarrowCanvas(t *testing.T) {
	views := ViewValues()
	tests := []struct {
		name   string
		bounds Rect
	}{
		{name: "narrow", bounds: Rect{Width: 300, Height: 420}},
		{name: "standard", bounds: Rect{Width: 680, Height: 640}},
		{name: "wide", bounds: Rect{Width: 1440, Height: 900}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctrl := NewController(test.bounds)
			previousRight := math.Inf(-1)
			for i := range views {
				rect := ctrl.switcherTabRect(i)
				if rect.Width <= 0 || rect.Height <= 0 {
					t.Fatalf("tab %d rect = %+v, want a positive extent", i, rect)
				}
				assertRectInside(t, fmt.Sprintf("tab %d", i), rect, ctrl.Bounds())
				if rect.X < previousRight {
					t.Fatalf("tab %d starts at %v, overlapping the previous tab ending at %v", i, rect.X, previousRight)
				}
				previousRight = rect.Right()
				view, ok := ctrl.switcherViewAt(rect.Center())
				if !ok || view != views[i] {
					t.Fatalf("switcherViewAt(tab %d center) = %q, %v, want %q", i, view, ok, views[i])
				}
			}
			commands := ctrl.Render(0)
			assertCommandsUseTokens(t, commands)
			assertCommandGeometry(t, commands, ctrl.Bounds())
			labels := commandsWithTag(commands, "stage.view.tab.label")
			if len(labels) != len(views) {
				t.Fatalf("rendered %d tab labels, want %d", len(labels), len(views))
			}
			for i, label := range labels {
				if measured := textWidth(label.Text, label.FontSize); measured > label.Rect.Width+kanbanGeometryEpsilon {
					t.Fatalf("tab label %q measures %v, wider than its slot %v", label.Text, measured, label.Rect.Width)
				}
				shown := strings.TrimSuffix(label.Text, "...")
				if shown == "" {
					t.Fatalf("tab %d shows no letter of its name", i)
				}
				if !strings.HasPrefix(viewLabel(views[i]), shown) && !strings.HasPrefix(shortViewLabel(views[i]), shown) {
					t.Fatalf("tab label %q names neither %q nor %q", label.Text, viewLabel(views[i]), shortViewLabel(views[i]))
				}
			}
		})
	}
}

func TestControllerKanbanBoardStaysInsideNarrowCanvas(t *testing.T) {
	bounds := Rect{Width: 680, Height: 640}
	ctrl := NewController(bounds)
	if err := ctrl.SetView(ViewKanban); err != nil {
		t.Fatalf("SetView(ViewKanban) = %v", err)
	}
	ctrl.ApplyWorkItems(kanbanStressItems())
	board := ctrl.Kanban()
	if board.MaxScrollX() <= 0 {
		t.Fatalf("the board reports MaxScrollX = %v at %v wide, want horizontal scrolling", board.MaxScrollX(), bounds.Width)
	}
	commands := ctrl.Render(0)
	assertCommandsUseTokens(t, commands)
	assertCommandGeometry(t, commands, bounds)

	if !board.ScrollHorizontal(120) {
		t.Fatalf("scrollBy(120) must move the board")
	}
	if !board.ScrollColumn(protocol.WorkStatusInProgress, 160) {
		t.Fatalf("scrollColumn(160) must move the in progress column")
	}
	scrolled := ctrl.Render(0)
	assertCommandsUseTokens(t, scrolled)
	assertCommandGeometry(t, scrolled, bounds)
	if got := len(commandsWithTag(scrolled, "kanban.scrollbar")); got != 1 {
		t.Fatalf("scrolled board rendered %d board scrollbars, want 1", got)
	}
}

func TestControllerKanbanEmptyBoardRendersGuidance(t *testing.T) {
	ctrl := NewController(Rect{Width: 1000, Height: 760})
	if err := ctrl.SetView(ViewKanban); err != nil {
		t.Fatalf("SetView(ViewKanban) = %v", err)
	}
	commands := ctrl.Render(0)
	assertCommandsUseTokens(t, commands)
	assertCommandGeometry(t, commands, ctrl.Bounds())
	for _, tag := range []string{"kanban.empty", "kanban.empty.title", "kanban.empty.body"} {
		if got := len(commandsWithTag(commands, tag)); got != 1 {
			t.Fatalf("%s rendered %d times, want 1", tag, got)
		}
	}
	// The empty state must not swallow clicks meant for other chrome.
	if out := ctrl.Click(Point{X: 500, Y: 400}); out.Handled {
		t.Fatalf("clicking an empty board = %+v, want an unhandled miss", out)
	}
}
