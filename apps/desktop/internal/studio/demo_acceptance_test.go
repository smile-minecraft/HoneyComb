package studio

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/intellect"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The demo workspace of the acceptance test stands in for an unreachable
// daemon, the way the app opens it.
const demoAcceptanceReason = "demo mode requested"

// newDemoAcceptanceWindow mounts the demo workspace on the injected clock.
func newDemoAcceptanceWindow(t *testing.T) (*Model, *ui.Tester, *intellectTestClock) {
	t.Helper()
	clock := &intellectTestClock{at: fixedNow()}
	model, err := Open(context.Background(), Options{
		Now:        clock.Now,
		Platform:   app.PlatformMacOS,
		DemoReason: demoAcceptanceReason,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(model.Close)
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: clock.Now()})
	t.Cleanup(tt.Close)
	return model, tt, clock
}

// hasTextWith reports whether any painted label carries a phrase, so a test can
// look for a sentence a surface wraps over several spans.
func hasTextWith(tt *ui.Tester, phrase string) bool {
	for _, text := range tt.Texts() {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// TestDemoWorkspaceShowsTheFiveGenUIElements proves the demo workspace a window
// falls back to shows every GenUI element the milestone demonstrates: the inline
// cards of the conversation, the ephemeral surface the host opened in the deck,
// the diagnostic card of the hex map, the card of the board inspector and the
// Intellect suggestion strip.
func TestDemoWorkspaceShowsTheFiveGenUIElements(t *testing.T) {
	model, tt, clock := newDemoAcceptanceWindow(t)

	// 1. The conversation carries the three inline cards and paints them.
	if inline := model.genui.Inline(demoGenUIConversationSession); len(inline) != 3 {
		t.Fatalf("inline demo cards = %d, want the three conversation cards", len(inline))
	}
	click(t, tt, "studio-native-app")
	tt.Frame()
	if got := model.Shell().Stage().View(); got != stage.ViewConversation {
		t.Fatalf("after opening the session view = %q, want conversation", got)
	}
	if !hasTextWith(tt, demoPlanComparePhrase) {
		t.Fatalf("the conversation paints no inline GenUI card (texts %q)", tt.Texts())
	}

	// 2. The Open a surface menu offers the ephemeral surface of the demo
	// workspace: the release gates card opens in the deck under the ephemeral
	// marker, holding the approval the release waits on.
	click(t, tt, "Open a surface")
	click(t, tt, "Open release gates surface")
	tt.Frame()
	surface, held := model.genui.Artifact(demoEphemeralArtifactID)
	if !held || surface.SurfaceKind != protocol.UISurfaceEphemeralSurface {
		t.Fatalf("ephemeral surface = %+v (held %t), want the demo surface", surface, held)
	}
	if !model.genui.DeckClaimed(surface.ID) {
		t.Fatal("the deck did not claim the ephemeral surface it opened")
	}
	if !tt.HasText("Ephemeral surface") {
		t.Errorf("the deck does not mark the open surface as ephemeral (texts %q)", tt.Texts())
	}
	if !hasTextWith(tt, demoEphemeralPhrase) {
		t.Fatalf("the deck paints no ephemeral surface (texts %q)", tt.Texts())
	}

	// 3. The hex map opens the diagnostic floating card of the blocked hex.
	click(t, tt, "Hex Map")
	tt.Frame()
	hex := model.Shell().Stage().HexMap()
	tt.ClickAt(stagePoint(t, model, tt, hex.Layout().Center(protocol.AxialCoord{Q: 0, R: 1})))
	tt.Frame()
	if got := hex.Selection(); got.WorkID != demoHexDiagnosticWorkID {
		t.Fatalf("hex selection = %+v, want %q", got, demoHexDiagnosticWorkID)
	}
	if surfaces := model.genui.SurfaceOfKind(protocol.UISurfaceHexPopover, demoHexDiagnosticWorkID); len(surfaces) != 1 {
		t.Fatalf("hex surfaces = %d, want the one diagnostic card", len(surfaces))
	}
	if !hasTextWith(tt, demoHexDiagnosticPhrase) {
		t.Fatalf("the hex map paints no diagnostic card (texts %q)", tt.Texts())
	}

	// 4. The board inspector carries the card of the work item it inspects.
	click(t, tt, "Task Board")
	board := model.Shell().Stage().Kanban()
	var target stage.KanbanCard
	for _, column := range board.Columns() {
		for _, card := range column.Cards {
			if card.Item.ID == demoInspectorWorkID {
				target = card
			}
		}
	}
	if target.Item.ID == "" {
		t.Fatalf("the board holds no card for %q", demoInspectorWorkID)
	}
	tt.ClickAt(stagePoint(t, model, tt, stage.Point{X: target.Rect.X + 20, Y: target.Rect.Y + 12}))
	tt.Frame()
	if !board.Expanded(target.Item.ID) {
		t.Fatalf("card %q did not expand", target.Item.ID)
	}
	click(t, tt, "Inspect")
	tt.Frame()
	if surfaces := model.genui.SurfaceOfKind(protocol.UISurfaceKanbanInspector, demoInspectorWorkID); len(surfaces) != 1 {
		t.Fatalf("inspector surfaces = %d, want the one inspector card", len(surfaces))
	}
	if !hasTextWith(tt, demoInspectorPhrase) {
		t.Fatalf("the inspector paints no card (texts %q)", tt.Texts())
	}

	// 5. The suggestion strip explains the demo finding once the debounce ran.
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if !tt.HasText("Intellect suggestion") {
		t.Fatalf("the demo workspace paints no suggestion strip (texts %q)", tt.Texts())
	}
	if !hasTextWith(tt, demoIntellectReasonPhrase) {
		t.Fatalf("the suggestion strip explains no demo finding (texts %q)", tt.Texts())
	}
}
