package studio

import (
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/automation"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// channelLuminance is the luminance of a channel of sRGB colour, as WCAG 2.1
// defines it: back to a linear value, then weighted for the eye.
func channelLuminance(v uint8) float64 {
	linear := float64(v) / 255
	if linear <= 0.03928 {
		return linear / 12.92
	}
	return math.Pow((linear+0.055)/1.055, 2.4)
}

// relativeLuminance is how much light a colour gives off, from 0 for black to 1
// for white.
func relativeLuminance(c s.Color) float64 {
	return 0.2126*channelLuminance(c.R) + 0.7152*channelLuminance(c.G) + 0.0722*channelLuminance(c.B)
}

// contrastRatio is how far apart two colours stand, from 1 for a colour on
// itself to 21 for black on white.
func contrastRatio(a, b s.Color) float64 {
	high, low := relativeLuminance(a), relativeLuminance(b)
	if high < low {
		high, low = low, high
	}
	return (high + 0.05) / (low + 0.05)
}

// TestBuiltInThemesKeepStudioTextReadable is the static contrast test of the
// four themes Studio ships: no window is opened and no pixel is painted, so the
// ratio of a text token over a surface token is the same in every window, and a
// theme that paints a label too close in colour to what it stands on fails here.
//
// The floors are WCAG 2.1's for text at a normal size: the words a person reads
// stand out from their surface by 4.5 to 1 at least, the quieter ones (a muted
// caption, a hairline of secondary text) by 3 to 1 at least.
func TestBuiltInThemesKeepStudioTextReadable(t *testing.T) {
	presets := theme.BuiltinPresets()
	if len(presets) != 4 {
		t.Fatalf("Studio ships %d built-in themes, want 4", len(presets))
	}
	const (
		readable = 4.5
		quieter  = 3.0
	)
	for _, preset := range presets {
		palette, err := newPalette(preset.Palette, preset.Entry, 1)
		if err != nil {
			t.Fatalf("newPalette(%s): %v", preset.Entry.ID, err)
		}
		surfaces := map[string]s.Color{
			"bgCanvas":   palette.Canvas,
			"bgSurface":  palette.Surface,
			"bgElevated": palette.Elevated,
			"bgDeck":     palette.Deck,
			"bgSidebar":  palette.Sidebar,
		}
		texts := map[string]struct {
			color s.Color
			floor float64
		}{
			"textPrimary":   {palette.Text, readable},
			"textSecondary": {palette.TextSecondary, readable},
			"textMuted":     {palette.Muted, quieter},
		}
		for surface, bg := range surfaces {
			if !bg.IsSet() {
				t.Errorf("%s: surface %s is unset", preset.Entry.ID, surface)
				continue
			}
			for name, text := range texts {
				if !text.color.IsSet() {
					t.Errorf("%s: text token %s is unset", preset.Entry.ID, name)
					continue
				}
				if got := contrastRatio(text.color, bg); got < text.floor {
					t.Errorf("%s: %s over %s reads at %.2f:1, want at least %.1f:1", preset.Entry.ID, name, surface, got, text.floor)
				}
			}
		}
	}
}

// TestCanvasDumpDescribesWhatTheCanvasPaints covers the read-only node dump of
// the two canvases: a driver that reads the window learns what the hex map and
// the task board show, though neither has an element for it.
func TestCanvasDumpDescribesWhatTheCanvasPaints(t *testing.T) {
	ui.TakeTurn(t)
	model, tt := newTestWindow(t)
	tt.Frame()
	if err := model.ShowView(stage.ViewHexMap); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	dump := model.CanvasNodes()
	tiles := dump.Nodes(automation.CanvasHexMap)
	if len(tiles) == 0 {
		t.Fatalf("the hex map dump is empty while the map is on screen (canvases %v)", dump)
	}
	if got := dump.Nodes(automation.CanvasTaskBoard); len(got) != 0 {
		t.Errorf("the hex map dump carries %d task board nodes, want none", len(got))
	}
	for _, node := range tiles {
		if node.Kind != automation.KindTile {
			t.Errorf("hex map node %q is a %s, want a tile", node.ID, node.Kind)
		}
		if node.ID == "" || node.Label == "" {
			t.Errorf("hex map node %+v has no id or nothing to read", node)
		}
		if node.Bounds.W <= 0 || node.Bounds.H <= 0 {
			t.Errorf("hex map node %q has no room on the canvas: %+v", node.ID, node.Bounds)
		}
	}

	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	dump = model.CanvasNodes()
	board := dump.Nodes(automation.CanvasTaskBoard)
	if len(board) == 0 {
		t.Fatalf("the task board dump is empty while the board is on screen (canvases %v)", dump)
	}
	if got := dump.Nodes(automation.CanvasHexMap); len(got) != 0 {
		t.Errorf("the task board dump carries %d hex map nodes, want none", len(got))
	}
	var columns, cards int
	for _, node := range board {
		switch node.Kind {
		case automation.KindColumn:
			columns++
			if node.Value == "" {
				t.Errorf("column %q shows no count", node.Label)
			}
		case automation.KindCard:
			cards++
			if node.Parent == "" {
				t.Errorf("card %q sits in no column", node.Label)
			}
		case automation.KindAction:
			if node.Parent == "" {
				t.Errorf("action %q belongs to no card", node.Label)
			}
		default:
			t.Errorf("task board node %q is a %s, want a column, a card or an action", node.ID, node.Kind)
		}
	}
	if columns == 0 {
		t.Error("the task board dump names no column")
	}
	if cards == 0 {
		t.Error("the task board dump names no card")
	}
	// The dump is what a driver reads instead of looking at the window: it has
	// to be the JSON it can be handed.
	if _, err := dump.JSON(); err != nil {
		t.Errorf("CanvasNodes().JSON(): %v", err)
	}
}

// framesIn is how many frames the window painted while a second of clock
// passed: a window that asks for no frame of its own paints none, and a window
// that animates paints the frames its animation asks for.
func framesIn(tt *ui.Tester) (frames, made, shaped int) {
	before := tt.Stats()
	tt.Advance(time.Second)
	after := tt.Stats()
	return after.Frames - before.Frames, after.Made - before.Made, after.Shaped - before.Shaped
}

// TestAConversationNothingIsHappeningInAsksForNoFrames holds the 0 FPS of an
// idle Studio: a window on a conversation with no run in flight and no input has
// nothing to animate, so it asks for no animation frame, paints no frame, makes
// no node and shapes no text while the clock passes. An idle window costs the
// machine nothing.
func TestAConversationNothingIsHappeningInAsksForNoFrames(t *testing.T) {
	ui.TakeTurn(t)
	model, tt := newTestWindow(t)
	if err := model.ShowView(stage.ViewConversation); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	frames, made, shaped := framesIn(tt)
	if frames != 0 {
		t.Errorf("an idle window painted %d frames in a second, want none", frames)
	}
	if made != 0 {
		t.Errorf("an idle window made %d nodes in a second, want none", made)
	}
	if shaped != 0 {
		t.Errorf("an idle window shaped %d texts in a second, want none", shaped)
	}
}

// TestTheHexMapAnimatesWhileItIsOnScreen is the other half of the 0 FPS test: a
// canvas with work in flight does animate, and its animation stays inside the
// budget it declares: it repaints, it does not lay the window out again.
func TestTheHexMapAnimatesWhileItIsOnScreen(t *testing.T) {
	ui.TakeTurn(t)
	model, tt := newTestWindow(t)
	if err := model.ShowView(stage.ViewHexMap); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	frames, made, _ := framesIn(tt)
	if frames == 0 {
		t.Fatal("the hex map with work in flight painted no frame in a second")
	}
	if frames > 60 {
		t.Errorf("the hex map painted %d frames in a second, want no more than 60", frames)
	}
	if made != 0 {
		t.Errorf("the hex map made %d nodes in a second of animation, want it to repaint and not lay out again", made)
	}
}

// TestAWindowInTheBackgroundAsksForNoFrames holds what a window in the
// background costs: it animates nothing, so an animating canvas asks for no
// animation frame at all while the window is hidden to the menu bar or
// minimized, and the machine it sits on has nothing to paint.
func TestAWindowInTheBackgroundAsksForNoFrames(t *testing.T) {
	ui.TakeTurn(t)
	model, tt := newTestWindow(t)
	if err := model.ShowView(stage.ViewHexMap); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if model.Dormant() {
		t.Fatal("a window on screen is dormant")
	}
	model.SetDormant(true)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	frames, made, shaped := framesIn(tt)
	if frames != 0 || made != 0 || shaped != 0 {
		t.Errorf("a window in the background painted %d frames, made %d nodes and shaped %d texts in a second, want none", frames, made, shaped)
	}
	// The window comes back and animates again.
	model.SetDormant(false)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if frames, _, _ := framesIn(tt); frames == 0 {
		t.Error("the hex map painted no frame after the window came back")
	}
}

// cutEllipsis is the ellipsis the studio puts where it cut text short.
const cutEllipsis = "\u2026"

// cutTexts returns the texts the window shows cut short.
func cutTexts(tt *ui.Tester) []string {
	var cut []string
	for _, text := range tt.Texts() {
		if strings.Contains(text, cutEllipsis) {
			cut = append(cut, text)
		}
	}
	return cut
}

// saysItWhole reports whether the window says what a text it cut short says:
// the element that shows it carries the whole of it as its description, which
// is the tooltip a person sees and what a screen reader and the automation tree
// read.
func saysItWhole(tt *ui.Tester, cut string) bool {
	fragments := strings.Split(cut, cutEllipsis)
	for _, info := range tt.AccessAll() {
		if info.Name != cut || info.Description == "" {
			continue
		}
		whole := info.Description
		if len([]rune(whole)) <= len([]rune(cut)) {
			continue
		}
		ok := true
		for _, fragment := range fragments {
			if fragment != "" && !strings.Contains(whole, fragment) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// TestTextTheWindowCutsShortSaysItWholeInItsTooltip is the truncation check of
// the window: what the studio cuts short (a path in a narrow deck) has to be
// readable whole in the tooltip of the element that shows it. Text cut with
// nothing behind it is a defect, and this is what finds it.
func TestTextTheWindowCutsShortSaysItWholeInItsTooltip(t *testing.T) {
	ui.TakeTurn(t)
	model, tt := sizedWindow(t, 1280, 800)
	tt.Frame()
	// The narrowest deck cuts the path of the file it previews short.
	model.shell.SetDeckWidthLive(app.DeckMinWidth)
	model.refresh()
	tt.Frame()
	cut := cutTexts(tt)
	if len(cut) == 0 {
		t.Fatalf("nothing is cut short at the narrowest deck, so the check has nothing to read (texts %q)", tt.Texts())
	}
	for _, text := range cut {
		if !saysItWhole(tt, text) {
			t.Errorf("the window shows %q cut short and says nothing of the rest", text)
		}
	}
	// The same path in a deck wide enough shows whole: what was cut was the
	// room, not the text, and a wide deck has the room.
	model.shell.SetDeckWidthLive(app.DeckMaxWidth)
	model.refresh()
	tt.Frame()
	if got := cutTexts(tt); len(got) != 0 {
		t.Errorf("a deck at its widest still cuts %q short", got)
	}
}
