package studio

import "testing"

func TestRoomLocatorClose(t *testing.T) {
	for _, width := range []float32{960, 1280, 1440} {
		m, tt := sizedWindow(t, width, 800)
		hm := m.Shell().Stage().HexMap()
		for center, tile := range hm.Rooms {
			if tile.ShortTitle != "" && hm.TaskTitleAt(center) != tile.ShortTitle {
				t.Fatalf("wrong title for %s", tile.WorkID)
			}
		}
		card := overlayHexCard(t, m, tt)
		for _, r := range card.Rows {
			if r.Label == "Task" && !tt.HasText(r.Value) {
				t.Fatalf("missing task %s", r.Value)
			}
		}
		click(t, tt, "Close task details")
		if _, ok := m.Shell().Stage().HexMap().Card(); ok {
			t.Fatal("still selected after close")
		}
	}
}

func TestBlockedShortcutRevealsColumn(t *testing.T) {
	for _, width := range []float32{960, 1280, 1440} {
		m, tt := sizedWindow(t, width, 800)
		if !m.Shell().SidebarVisible() {
			click(t, tt, "Show sidebar")
		}
		click(t, tt, "Task Board")
		click(t, tt, "Show blocked tasks")
		c := m.Shell().Stage()
		for _, col := range c.Kanban().Columns() {
			if col.Status == "blocked" && (col.Rect.X < c.Bounds().X || col.Rect.Right() > c.Bounds().Right()+1) {
				t.Fatalf("width %v: blocked column %v outside %v", width, col.Rect, c.Bounds())
			}
		}
	}
}
