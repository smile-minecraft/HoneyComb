package studio

import (
	"math"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

func assertApprox(t *testing.T, label string, got, want float32) {
	t.Helper()
	if math.Abs(float64(got-want)) > 1.5 {
		t.Fatalf("%s = %.1f, want %.1f", label, got, want)
	}
}

func TestSidebarDividerDragClampResetAndStatusCardSync(t *testing.T) {
	model, tt := sizedWindow(t, 1440, 900)
	tt.Frame()

	handle := box(t, tt, "Resize sidebar")
	if err := tt.Hover("Resize sidebar"); err != nil {
		t.Fatalf("Hover sidebar divider: %v", err)
	}
	if got := tt.Cursor(); got != s.CursorResizeColumn {
		t.Fatalf("hover cursor = %v, want %v", got, s.CursorResizeColumn)
	}

	// Drag right by +72 px: 248 -> 320.
	start := handle.Center()
	tt.Drag(start, ui.Point{X: start.X + 72, Y: start.Y})
	tt.Frame()
	assertApprox(t, "widened sidebar width", box(t, tt, "Sidebar").W, 320)
	assertApprox(t, "widened status card left edge", box(t, tt, "Usage drawer").X, app.RailWidth)
	assertApprox(t, "widened status card width", box(t, tt, "Usage drawer").W, 320)
	assertApprox(t, "stage width after widening sidebar", box(t, tt, "Stage").W, 1440-app.RailWidth-320-app.DeckDefaultWidth)

	// Drag left far past minimum -> clamps to SidebarMinWidth (180).
	handle = box(t, tt, "Resize sidebar")
	start = handle.Center()
	tt.Drag(start, ui.Point{X: start.X - 300, Y: start.Y})
	tt.Frame()
	assertApprox(t, "clamped min sidebar width", box(t, tt, "Sidebar").W, app.SidebarMinWidth)
	assertApprox(t, "clamped min status card width", box(t, tt, "Usage drawer").W, app.SidebarMinWidth)

	// Drag right far past maximum -> clamps to SidebarMaxWidth (420).
	handle = box(t, tt, "Resize sidebar")
	start = handle.Center()
	tt.Drag(start, ui.Point{X: start.X + 400, Y: start.Y})
	tt.Frame()
	assertApprox(t, "clamped max sidebar width", box(t, tt, "Sidebar").W, app.SidebarMaxWidth)
	assertApprox(t, "clamped max status card width", box(t, tt, "Usage drawer").W, app.SidebarMaxWidth)

	// Double-click resets sidebar back to default 248 px.
	handle = box(t, tt, "Resize sidebar")
	tt.ClickCount(handle.Center(), 2)
	tt.Frame()
	assertApprox(t, "reset sidebar width", box(t, tt, "Sidebar").W, app.SidebarDefaultWidth)
	assertApprox(t, "reset status card width", box(t, tt, "Usage drawer").W, app.SidebarDefaultWidth)

	// Collapsing the sidebar hides its resize handle.
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	if _, visible := tt.Find("Resize sidebar"); visible {
		t.Fatal("sidebar resize divider stayed visible while sidebar was collapsed")
	}
	if model.Shell().SidebarVisible() {
		t.Fatal("sidebar did not collapse")
	}
}

func TestDeckDividerDragClampAndReset(t *testing.T) {
	model, tt := sizedWindow(t, 1512, 900)
	tt.Frame()

	handle := box(t, tt, "Resize workspace deck")
	if err := tt.Hover("Resize workspace deck"); err != nil {
		t.Fatalf("Hover deck divider: %v", err)
	}
	if got := tt.Cursor(); got != s.CursorResizeColumn {
		t.Fatalf("hover cursor = %v, want %v", got, s.CursorResizeColumn)
	}

	// Drag left by 120 px widens the right-hand deck: 480 -> 600.
	start := handle.Center()
	tt.Drag(start, ui.Point{X: start.X - 120, Y: start.Y})
	tt.Frame()
	wantDeck := float32(app.DeckDefaultWidth + 120)
	assertApprox(t, "widened deck width", box(t, tt, "Workspace deck").W, wantDeck)
	assertApprox(t, "stage width after widening deck", box(t, tt, "Stage").W, 1512-app.RailWidth-app.SidebarDefaultWidth-wantDeck)

	// Drag right past minimum -> clamps to DeckMinWidth (380).
	handle = box(t, tt, "Resize workspace deck")
	start = handle.Center()
	tt.Drag(start, ui.Point{X: start.X + 400, Y: start.Y})
	tt.Frame()
	assertApprox(t, "clamped min deck width", box(t, tt, "Workspace deck").W, app.DeckMinWidth)

	// Drag left past maximum -> clamps to DeckMaxWidth (720).
	handle = box(t, tt, "Resize workspace deck")
	start = handle.Center()
	tt.Drag(start, ui.Point{X: start.X - 600, Y: start.Y})
	tt.Frame()
	assertApprox(t, "clamped max deck width", box(t, tt, "Workspace deck").W, app.DeckMaxWidth)

	// Double-click resets deck back to default 420 px.
	handle = box(t, tt, "Resize workspace deck")
	tt.ClickCount(handle.Center(), 2)
	tt.Frame()
	assertApprox(t, "reset deck width", box(t, tt, "Workspace deck").W, app.DeckDefaultWidth)

	// Collapsing the deck hides its resize handle.
	click(t, tt, "Deck")
	tt.Frame()
	if _, visible := tt.Find("Resize workspace deck"); visible {
		t.Fatal("deck resize divider stayed visible while deck was collapsed")
	}
	if !model.Shell().Deck().Collapsed() {
		t.Fatal("deck did not collapse")
	}
}

func TestDividerDragPersistsOnReleaseAndProtectsStageMinWidth(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "studio.json")
	demo := NewDemo(fixedNow())
	opts := demo.Options(fixedNow, app.PlatformMacOS)
	opts.ConfigPath = cfgPath
	shell, err := app.NewShell(opts)
	if err != nil {
		t.Fatalf("NewShell: %v", err)
	}
	if err := demo.Load(shell); err != nil {
		t.Fatalf("demo.Load: %v", err)
	}
	model, err := NewModel(shell, demo, fixedNow)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	t.Cleanup(model.Close)

	tt := ui.NewTesterWith(model.View, 1200, 800, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	tt.Frame()

	// Dragging sidebar +200 px in a 1200 px window must still preserve
	// StageMinWidth (420 px): the default 480 px deck already fits at 468 px
	// so sidebar caps at 1200 - 64 - 468 - 420 = 248.
	sbHandle := box(t, tt, "Resize sidebar")
	tt.Drag(sbHandle.Center(), ui.Point{X: sbHandle.Center().X + 200, Y: sbHandle.Center().Y})
	tt.Frame()
	if got := box(t, tt, "Stage").W; got < app.StageMinWidth {
		t.Fatalf("stage width = %.1f after wide sidebar drag, want at least %d", got, app.StageMinWidth)
	}
	assertApprox(t, "sidebar capped by stage min width", box(t, tt, "Sidebar").W, 248)

	// Narrow sidebar from 248 to 210 (-38 px) and widen deck from 480 to 500 (-20 px),
	// then verify persistence on reload.
	sbHandle = box(t, tt, "Resize sidebar")
	tt.Drag(sbHandle.Center(), ui.Point{X: sbHandle.Center().X - 38, Y: sbHandle.Center().Y})
	tt.Frame()
	deckHandle := box(t, tt, "Resize workspace deck")
	tt.Drag(deckHandle.Center(), ui.Point{X: deckHandle.Center().X - 20, Y: deckHandle.Center().Y})
	tt.Frame()

	loaded, err := app.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if loaded.Layout.SidebarWidth != 210 {
		t.Fatalf("persisted sidebarWidth = %d, want 210", loaded.Layout.SidebarWidth)
	}
	if loaded.Layout.DeckWidth != 500 {
		t.Fatalf("persisted deckWidth = %d, want 500", loaded.Layout.DeckWidth)
	}
}
