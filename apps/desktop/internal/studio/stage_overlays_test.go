package studio

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// overlayWorkID is the demo work item the rail view tile of the hex map names.
const overlayWorkID = "rail-view"

// overlayHexCard selects the demo hex tile so the map resolves its info card and
// returns the card the map holds.
func overlayHexCard(t *testing.T, model *Model, tt *ui.Tester) stage.InfoCard {
	t.Helper()
	hex := model.Shell().Stage().HexMap()
	tt.ClickAt(stagePoint(t, model, tt, hex.Layout().Center(protocol.AxialCoord{Q: 1, R: -1})))
	card, ok := hex.Card()
	if !ok {
		t.Fatal("selecting the rail-view tile shows no info card")
	}
	if card.Selection.WorkID != overlayWorkID {
		t.Fatalf("card selection = %+v, want the %s work item", card.Selection, overlayWorkID)
	}
	tt.Frame()
	return card
}

// overlayHexArtifact builds a compact hex popover artifact bound to one work
// item, with the micro action a WorkBee offers on the tile.
func overlayHexArtifact(t *testing.T, workID string) protocol.UIArtifact {
	t.Helper()
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	artifact := protocol.UIArtifact{
		ID:          "genui-hex-overlay",
		SurfaceKind: protocol.UISurfaceHexPopover,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		WorkID:      workID,
		OwnerActor:  "workbee",
		OwnerTier:   protocol.TierSubagent,
		Title:       "Rail view diagnostics",
		Revision:    1,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree: protocol.DeclarativeUINode{
			ID:    "hex-overlay-root",
			Type:  protocol.UINodeStack,
			Props: json.RawMessage(`{"gap":6}`),
			Children: []protocol.DeclarativeUINode{{
				ID:       "hex-unblock",
				Type:     protocol.UINodeButton,
				Text:     "Unblock the WorkBee",
				ActionID: "hex-unblock",
			}},
		},
		ResolvedActions: []protocol.UIResolvedAction{{
			ActionID: "hex-unblock",
			Target:   protocol.UIActionTargetAgentReply,
		}},
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("hex popover artifact is not valid: %v", err)
	}
	return artifact
}

// insideBox reports whether an inner rectangle sits inside an outer one. The
// overlay geometry assertions use it, so a control that a wide font pushes out
// of the overlay fails the test instead of a click that silently misses.
func insideBox(inner, outer ui.Rect) bool {
	return inner.X >= outer.X-0.5 && inner.Y >= outer.Y-0.5 &&
		inner.X+inner.W <= outer.X+outer.W+0.5 && inner.Y+inner.H <= outer.Y+outer.H+0.5
}

// TestHexCardPopoverReplacesTheCanvasCard proves the hex info card reaches the
// window as one native popover anchored to the card rectangle the map resolved:
// the map keeps producing its card commands, the popover carries the card's own
// rows and actions, and both the popover and its actions sit inside the stage
// canvas so they stay clickable on a wide font.
func TestHexCardPopoverReplacesTheCanvasCard(t *testing.T) {
	model, tt := newTestWindow(t)
	card := overlayHexCard(t, model, tt)

	cardCommands := 0
	for _, cmd := range model.Shell().Stage().Render(0) {
		if isHexCardCommand(cmd.Tag) {
			cardCommands++
		}
	}
	if cardCommands == 0 {
		t.Fatal("the hex map stopped producing the card commands its hit testing reads")
	}

	stageBox, ok := tt.Find("Stage")
	if !ok {
		t.Fatal("stage canvas not found")
	}
	popover, ok := tt.Find("Hex card popover")
	if !ok {
		t.Fatalf("hex card popover missing after selecting a tile (texts %q)", tt.Texts())
	}
	if popover.W <= 0 || popover.H <= 0 {
		t.Fatalf("hex card popover has no size: %+v", popover)
	}
	if !insideBox(popover, stageBox) {
		t.Errorf("hex card popover %+v leaves the stage canvas %+v", popover, stageBox)
	}
	if !tt.HasText(card.Title) {
		t.Errorf("the popover does not carry the card title %q", card.Title)
	}
	for _, row := range card.Rows {
		if !tt.HasText(row.Value) {
			t.Errorf("the popover does not carry the %q row of the card", row.Label)
		}
	}
	if len(card.Actions) == 0 {
		t.Fatal("the demo card has no Diff or Terminal action")
	}
	for _, action := range card.Actions {
		box, found := tt.Find("Open " + action.Label)
		if !found {
			t.Fatalf("the popover has no %s action", action.Label)
		}
		if box.W <= 0 || box.H <= 0 {
			t.Errorf("the %s action has no size: %+v", action.Label, box)
		}
		if !insideBox(box, popover) {
			t.Errorf("the %s action %+v leaves the popover %+v", action.Label, box, popover)
		}
	}
}

// TestHexCardPopoverOwnsThePressesOverIt proves the popover swallows a press
// inside the panel it painted, so the map under it never reads that press as a
// press outside the card and clears the selection the popover shows. The room
// the layout reserves for the tallest card reaches past the panel: a press on
// the tiles that room covers belongs to the tile, not to the popover.
func TestHexCardPopoverOwnsThePressesOverIt(t *testing.T) {
	model, tt := newTestWindow(t)
	overlayHexCard(t, model, tt)
	rect, ok := model.hexPopoverRect()
	if !ok {
		t.Fatal("the map has a card but no popover rectangle")
	}
	panel := box(t, tt, "Hex card popover")
	canvas := model.stageCanvasEl.Bounds()
	if !model.stageOverlayPress(panel.X-canvas.X+panel.W/2, panel.Y-canvas.Y+panel.H/2) {
		t.Error("a press inside the popover reaches the map under it")
	}
	if model.stageOverlayPress(2, 2) {
		t.Error("a press on the header was swallowed by the popover")
	}
	below := float32(rect.Y + rect.Height - 4)
	if below > panel.Y-canvas.Y+panel.H {
		if model.stageOverlayPress(float32(rect.X+rect.Width/2), below) {
			t.Error("a press on the tiles below the panel was swallowed by the room reserved for it")
		}
	}
	if _, still := model.Shell().Stage().HexMap().Card(); !still {
		t.Error("routing a press over the popover closed the hex card")
	}
}

// TestHexCardPopoverActionOpensTheDeck proves the Diff action of the popover
// opens the same deck surface the canvas card action opened.
func TestHexCardPopoverActionOpensTheDeck(t *testing.T) {
	model, tt := newTestWindow(t)
	overlayHexCard(t, model, tt)
	click(t, tt, "Open Diff")
	// The diff surface is the editor tab in diff mode, which is what the canvas
	// card action opens through the stage outcome.
	if got := model.Shell().Deck().Editor().Mode(); got != deck.EditorModeDiff {
		t.Fatalf("editor mode = %q, want the diff surface", got)
	}
	tt.Frame()
	if !tt.HasText("Diff viewer") {
		t.Fatalf("the diff surface panel is not painted: %q", tt.Texts())
	}
}

// TestHexCardPopoverEscapeClosesTheCard proves Escape closes the popover by
// clearing the selection that anchors it.
func TestHexCardPopoverEscapeClosesTheCard(t *testing.T) {
	model, tt := newTestWindow(t)
	overlayHexCard(t, model, tt)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, ok := model.Shell().Stage().HexMap().Card(); ok {
		t.Error("Escape left the hex card open")
	}
	if _, ok := tt.Find("Hex card popover"); ok {
		t.Error("Escape left the hex card popover painted")
	}
}

// TestHexCardPopoverShowsWorkBeeGenuiBlock proves the popover renders the
// compact GenUI artifact a WorkBee owns for the selected work item and that its
// micro action dispatches through the existing GenUI pipeline.
func TestHexCardPopoverShowsWorkBeeGenuiBlock(t *testing.T) {
	model, tt := newTestWindow(t)
	artifact := overlayHexArtifact(t, overlayWorkID)
	if !model.genui.Upsert("", artifact) {
		t.Fatal("the hex popover artifact was refused by the feed")
	}
	overlayHexCard(t, model, tt)
	if !tt.HasText(artifact.Title) {
		t.Fatalf("the popover does not show the WorkBee block %q (texts %q)", artifact.Title, tt.Texts())
	}
	click(t, tt, "Unblock the WorkBee")
	if got := model.genui.LastActionLine(artifact.ID); got != string(protocol.UIActionAckDelivered) {
		t.Fatalf("the micro action outcome = %q, want the delivered ack", got)
	}
	if model.genuiState.Artifact(artifact.ID).Pending(genuiClickScope("hex-unblock")) {
		t.Error("the micro action left its in-flight lock held")
	}
}
