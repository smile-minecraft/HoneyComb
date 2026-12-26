package studio

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
)

// At 1280px the deck shares the window with the stage, so a tab strip with
// several surfaces has to truncate tabs inside their own boxes instead of
// painting over the tab beside them.
func TestDeckTabsStayInsideTheirOwnBounds(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	for _, surface := range []string{deck.SurfaceIDTerminal, deck.SurfaceIDPullRequest} {
		if _, err := model.Shell().Deck().OpenSurface(surface); err != nil {
			t.Fatalf("OpenSurface(%s): %v", surface, err)
		}
	}
	model.refresh()
	tt.Frame()

	strip := box(t, tt, "Deck tabs")
	seen := map[string]bool{}
	var rects []ui.Rect
	for _, tab := range model.Shell().Deck().Tabs() {
		info, ok := tt.AccessByRole(ui.RoleTab, tab.Title)
		if !ok {
			t.Fatalf("tab %q is not exposed as a tab", tab.Title)
		}
		rect := info.Bounds
		if rect.W <= 0 || rect.H <= 0 {
			t.Errorf("tab %q bounds = %+v, want a visible box", tab.Title, rect)
		}
		if rect.X < strip.X-0.5 || rect.X+rect.W > strip.X+strip.W+0.5 || rect.Y < strip.Y-0.5 || rect.Y+rect.H > strip.Y+strip.H+0.5 {
			t.Errorf("tab %q at %+v falls outside the Deck tabs strip %+v", tab.Title, rect, strip)
		}
		if seen[tab.Title] {
			t.Errorf("tab %q appears twice", tab.Title)
		}
		seen[tab.Title] = true
		rects = append(rects, rect)
	}
	for _, title := range []string{"Pull request", "Release gates"} {
		if !seen[title] {
			t.Fatalf("expected the %q tab to be open; tabs = %v", title, model.Shell().Deck().Tabs())
		}
	}
	for i := 1; i < len(rects); i++ {
		if rects[i].X < rects[i-1].X+rects[i-1].W-0.5 {
			t.Errorf("tabs overlap: %+v then %+v", rects[i-1], rects[i])
		}
	}
}

// The action name in the usage drawer stays readable even when the branch
// detail beside it is a long branch name.
func TestUsageDrawerKeepsActionTitleReadable(t *testing.T) {
	model, tt := sizedWindow(t, 1280, 800)
	click(t, tt, "Toggle usage drawer")
	if !model.Shell().Usage().Expanded() {
		t.Fatal("usage drawer did not expand")
	}
	tt.Frame()

	row, ok := tt.AccessByRole(ui.RoleButton, "Switch Branch")
	if !ok {
		t.Fatalf("Switch Branch row is missing")
	}
	title, ok := tt.Find("Title of Switch Branch")
	if !ok {
		t.Fatal("Switch Branch title text is missing")
	}
	if title.W < 60 || title.W < row.Bounds.W*0.32 {
		t.Errorf("Switch Branch title width = %v in row %v, want it readable next to the branch name", title.W, row.Bounds)
	}
	if detail, ok := tt.Find("feat/studio-native-mac-app"); ok {
		if detail.X+detail.W > row.Bounds.X+row.Bounds.W+0.5 || detail.X < title.X+title.W-0.5 {
			t.Errorf("branch detail %+v overlaps the action title %+v in row %+v", detail, title, row.Bounds)
		}
	}
}
