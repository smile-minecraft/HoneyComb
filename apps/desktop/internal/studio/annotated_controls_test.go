package studio

import (
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"testing"
)

func TestDeckPreviewSizingAndReopen(t *testing.T) {
	m, tt := sizedWindow(t, 1440, 900)
	d := m.Shell().Deck()
	height := func() float32 { return box(t, tt, "Files tree").H }
	before := height()
	click(t, tt, "Grow preview")
	if height() >= before {
		t.Fatal("preview did not grow")
	}
	click(t, tt, "Shrink preview")
	if height() != before {
		t.Fatal("preview did not restore its size")
	}
	click(t, tt, "Toggle preview")
	if height() <= before {
		t.Fatal("preview did not fold")
	}
	click(t, tt, "Toggle preview")
	if height() != before {
		t.Fatal("preview did not reopen")
	}
	click(t, tt, "Close Files")
	if _, ok := d.Tab(deck.TabFiles); ok {
		t.Fatal("files stayed open")
	}
	click(t, tt, "Open a surface")
	click(t, tt, "Files")
	if d.Active() != deck.TabFiles {
		t.Fatal("Files did not reopen")
	}
}

func TestBoardOwnerOpensLinkedSession(t *testing.T) {
	m, tt := sizedWindow(t, 1440, 900)
	if err := m.ShowView(stage.ViewKanban); err != nil {
		t.Fatal(err)
	}
	board := m.shell.Stage().Kanban()
	items := board.Items()
	for i := range items {
		if items[i].ID == "native-window" {
			items[i].WorkerSessionID = "theme-engine"
		}
	}
	board.Apply(items)
	tt.Frame()
	card, ok := board.Card("native-window")
	if !ok {
		t.Fatal("missing card")
	}
	p := stage.Point{X: card.Rect.X + 26, Y: card.Rect.Y + card.Rect.Height - 26}
	if _, ok := board.OwnerAt(p); !ok {
		t.Fatalf("no hit %v", card.Rect)
	}
	b := m.shell.Stage().Bounds()
	m.clickStage(float32(p.X-b.X), float32(p.Y-b.Y))
	if m.shell.Sidebar().SelectedID() != "theme-engine" {
		t.Fatal("linked session not opened")
	}
}
