package mobileui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// TestTabletResizeKeepsStudioGeometryAndMap turns one tablet view through the
// widths it is used at and checks the desktop Studio geometry of each: the 36
// DIP title bar over the workspace, the 64 DIP project rail, the 248 DIP studio
// sidebar and the 48 DIP stage header. The deck at the right edge follows the
// window and the operator, so only its reach is pinned: it opens and closes on
// the stage header control and never covers the hex map.
func TestTabletResizeKeepsStudioGeometryAndMap(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	if err := v.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatal(err)
	}
	v.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	v.apply(app.KindUsageUpdated, testUsageSnapshot())
	v.applyAgent(testSessions()...)
	if err := v.model.SelectTab(app.TabHive); err != nil {
		t.Fatal(err)
	}
	v.tt.Frame()

	// One view is resized through every width in turn, so each measurement
	// reads the layout the previous width left behind.
	for _, size := range []ui.Size{
		{Width: 768, Height: 1024},
		{Width: 1024, Height: 768},
		{Width: 1366, Height: 1024},
	} {
		t.Run(fmt.Sprintf("%gx%g", size.Width, size.Height), func(t *testing.T) {
			v.tt.Resize(size.Width, size.Height)
			v.tt.Frame()
			find := func(name string) ui.Rect {
				t.Helper()
				rect, ok := v.tt.Find(name)
				if !ok {
					t.Fatalf("%s is missing at %g wide", name, size.Width)
				}
				return rect
			}
			workspace := find("Tablet workspace")
			if workspace.W < size.Width-1 || workspace.H <= 0 {
				t.Fatalf("tablet workspace = %v, want the %g wide window", workspace, size.Width)
			}
			titleBar := find("Title bar")
			if titleBar.H != tabletTitleBarHeight || titleBar.W != workspace.W {
				t.Fatalf("title bar = %v, want %d tall over %g wide", titleBar, tabletTitleBarHeight, workspace.W)
			}
			rail := find("Destinations")
			if rail.W != railWidth || rail.H < workspace.H-titleBar.H-1 {
				t.Fatalf("project rail = %v, want %d wide through %v", rail, railWidth, workspace)
			}
			sidebar := find("Sidebar")
			if sidebar.W != sidebarWidth || sidebar.X < rail.X+rail.W-.5 || sidebar.H < rail.H-1 {
				t.Fatalf("studio sidebar = %v, want %d wide beside %v", sidebar, sidebarWidth, rail)
			}
			header := find("Stage header")
			if header.H != stageHeaderHeight || header.X < sidebar.X+sidebar.W-.5 {
				t.Fatalf("stage header = %v, want %d tall beside %v", header, stageHeaderHeight, sidebar)
			}
			// The map keeps the whole stage and the deck only ever opens to
			// its right, so a toggle never leaves the hex map under a panel.
			checkMap := func() {
				t.Helper()
				hive := find("Hive map")
				if hive.W <= 0 || hive.H <= 0 || hive.X < sidebar.X+sidebar.W-.5 || hive.X+hive.W > workspace.X+workspace.W+.5 {
					t.Fatalf("hex map = %v escapes the stage beside %v", hive, sidebar)
				}
				if hive.Y < header.Y+header.H-.5 || hive.Y+hive.H > workspace.Y+workspace.H+.5 {
					t.Fatalf("hex map = %v does not sit under the stage header %v", hive, header)
				}
				deck, open := v.tt.Find("Workspace deck")
				if !open {
					return
				}
				if deck.W <= 0 || deck.X+deck.W > workspace.X+workspace.W+.5 {
					t.Fatalf("workspace deck = %v overflows %v", deck, workspace)
				}
				if hive.X+hive.W > deck.X+.5 {
					t.Fatalf("workspace deck = %v covers the hex map %v at %g wide", deck, hive, size.Width)
				}
			}
			checkMap()
			_, open := v.tt.Find("Workspace deck")
			for _, want := range []bool{!open, open} {
				v.click("Toggle deck")
				if _, got := v.tt.Find("Workspace deck"); got != want {
					t.Fatalf("deck open after toggling = %v at %g wide, want %v", got, size.Width, want)
				}
				checkMap()
			}
		})
	}
}
