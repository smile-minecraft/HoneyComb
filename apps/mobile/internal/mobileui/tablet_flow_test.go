package mobileui

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// TestTabletResizeKeepsStudioGeometryAndMap turns one tablet view through the
// widths it is used at and checks the desktop Studio geometry of each: no
// redundant title bar at the top, the 64 DIP project rail starting from y=0,
// the 248 DIP studio sidebar, the 48 DIP stage header, and a full-width hex
// map with no right-hand task deck.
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
			if workspace.W < size.Width-1 || workspace.H < size.Height-1 || workspace.Y > 0.5 {
				t.Fatalf("tablet workspace = %v, want full %gx%g window from top", workspace, size.Width, size.Height)
			}
			if _, ok := v.tt.Find("Title bar"); ok {
				t.Fatalf("unexpected tablet title bar at %g wide", size.Width)
			}
			rail := find("Destinations")
			if rail.W != railWidth || rail.H < workspace.H-1 {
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
			hive := find("Hive map")
			if hive.W < size.Width-railWidth-sidebarWidth-2 || hive.H <= 0 || hive.X < sidebar.X+sidebar.W-.5 || hive.X+hive.W > workspace.X+workspace.W+.5 {
				t.Fatalf("hex map = %v does not fill the stage beside %v", hive, sidebar)
			}
			if hive.Y < header.Y+header.H-.5 || hive.Y+hive.H > workspace.Y+workspace.H+.5 {
				t.Fatalf("hex map = %v does not sit under the stage header %v", hive, header)
			}
			if _, ok := v.tt.Find("Workspace deck"); ok {
				t.Fatalf("unexpected workspace deck at %g wide", size.Width)
			}
			if _, ok := v.tt.Find("Toggle deck"); ok {
				t.Fatalf("unexpected deck toggle at %g wide", size.Width)
			}
		})
	}
}
