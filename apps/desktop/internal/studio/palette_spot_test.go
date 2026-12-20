package studio

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// spotWidgetArtifact builds one spot_widget artifact the host serves: a light
// parameter card with a title and a text field to fill in.
func spotWidgetArtifact(t *testing.T) protocol.UIArtifact {
	t.Helper()
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	artifact := protocol.UIArtifact{
		ID:          "genui-spot-queue-depth",
		SurfaceKind: protocol.UISurfaceSpotWidget,
		ProjectID:   demoProjectID,
		SessionID:   demoGenUIConversationSession,
		OwnerActor:  "workbee",
		OwnerTier:   protocol.TierSubagent,
		Title:       "Queue depth",
		Revision:    1,
		CreatedAt:   at,
		UpdatedAt:   at,
		Tree: protocol.DeclarativeUINode{
			ID:    "spot-root",
			Type:  protocol.UINodeStack,
			Props: json.RawMessage(`{"direction":"vertical","gap":8}`),
			Children: []protocol.DeclarativeUINode{
				{ID: "spot-heading", Type: protocol.UINodeMarkdown, Props: json.RawMessage(`{"content":"WorkBee queue depth"}`)},
				{
					ID:       "spot-form",
					Type:     protocol.UINodeForm,
					ActionID: "spot-apply",
					Props:    json.RawMessage(`{"submitLabel":"Apply depth","fields":[{"name":"depth","label":"Depth","required":true}]}`),
				},
			},
		},
		ResolvedActions: []protocol.UIResolvedAction{{
			ActionID: "spot-apply",
			Target:   protocol.UIActionTargetAgentReply,
		}},
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("spot widget artifact is not valid: %v", err)
	}
	return artifact
}

// openSpotPalette opens the command palette and types a query.
func openSpotPalette(t *testing.T, model *Model, tt *ui.Tester, query string) {
	t.Helper()
	tt.Key(ui.Cmd, ui.KeyK)
	if !model.Shell().Palette().IsOpen() {
		t.Fatal("Cmd+K did not open the palette")
	}
	tt.Type(query)
	tt.Frame()
}

// TestCommandPaletteOpensASpotWidgetParamCard proves the command palette offers
// the spot widgets the host serves beside the shell commands and opens the
// parameter card of one over the stage: the card is the light parameter widget
// of that artifact, sits inside the stage canvas so its controls stay clickable
// on a wide font, swallows a press over it, and closes on Escape and on a press
// on the blank stage.
func TestCommandPaletteOpensASpotWidgetParamCard(t *testing.T) {
	model, tt := newTestWindow(t)
	artifact := spotWidgetArtifact(t)
	if !model.genui.Upsert("", artifact) {
		t.Fatal("the spot widget artifact was refused by the feed")
	}

	openSpotPalette(t, model, tt, "depth")
	row := "Spot widget: " + artifact.Title
	if !tt.HasText(row) {
		t.Fatalf("the palette does not list the spot widget: %q", tt.Texts())
	}
	click(t, tt, row)
	tt.Frame()

	if got := model.spotWidgetID.Peek(); got != artifact.ID {
		t.Fatalf("spot widget = %q, want %q", got, artifact.ID)
	}
	if model.Shell().Palette().IsOpen() {
		t.Error("the palette stayed open over the card")
	}
	stageBox, ok := tt.Find("Stage")
	if !ok {
		t.Fatal("stage canvas not found")
	}
	card, ok := tt.Find("Spot widget")
	if !ok {
		t.Fatalf("the spot parameter card is not painted: %q", tt.Texts())
	}
	if card.W <= 0 || card.H <= 0 {
		t.Fatalf("the spot parameter card has no size: %+v", card)
	}
	if !insideBox(card, stageBox) {
		t.Errorf("the spot parameter card %+v leaves the stage canvas %+v", card, stageBox)
	}
	if !tt.HasText("WorkBee queue depth") || !tt.HasText("Apply depth") {
		t.Errorf("the parameter card does not paint the artifact: %q", tt.Texts())
	}

	// Escape closes the card.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, open := tt.Find("Spot widget"); open {
		t.Fatal("Escape left the spot widget card open")
	}

	// Enter reaches the matched spot widget when the command index has nothing
	// to run for the query, so the palette is a keyboard route to the card too.
	openSpotPalette(t, model, tt, "depth")
	if matches := model.Shell().Palette().Matches(); len(matches) != 0 {
		t.Fatalf("the query matched shell commands %v, so Enter would run one of them", matches)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := model.spotWidgetID.Peek(); got != artifact.ID {
		t.Fatalf("Enter opened spot widget %q, want %q", got, artifact.ID)
	}

	// A press on the blank stage closes the card without opening anything.
	bounds := model.Shell().Stage().Bounds()
	tt.ClickAt(stagePoint(t, model, tt, stage.Point{X: bounds.X + 4, Y: bounds.Y + bounds.Height - 8}))
	tt.Frame()
	if _, open := tt.Find("Spot widget"); open {
		t.Error("a press on the blank stage left the spot widget card open")
	}
}

// TestSpotWidgetKeepsItsParamDraftAndDispatches proves the parameter card holds
// its draft in the window's component state across a repaint, and that its
// submit answers through the existing GenUI dispatch pipeline with the delivered
// ack.
func TestSpotWidgetKeepsItsParamDraftAndDispatches(t *testing.T) {
	model, tt := newTestWindow(t)
	artifact := spotWidgetArtifact(t)
	if !model.genui.Upsert("", artifact) {
		t.Fatal("the spot widget artifact was refused by the feed")
	}
	openSpotPalette(t, model, tt, "depth")
	click(t, tt, "Spot widget: "+artifact.Title)
	tt.Frame()

	form := &pluginui.Node{ID: "spot-form"}
	draft := model.genuiState.Artifact(artifact.ID).Form(form).Text("depth", "")
	draft.Set("6")
	tt.Frame()
	if _, open := tt.Find("Spot widget"); !open {
		t.Fatal("the repaint took the spot widget card away")
	}
	if again := model.genuiState.Artifact(artifact.ID).Form(form).Text("depth", ""); again != draft {
		t.Error("the spot widget card rebuilt its form signal instead of reading the shared store")
	}

	click(t, tt, "Apply depth")
	if got := model.genui.LastActionLine(artifact.ID); got != string(protocol.UIActionAckDelivered) {
		t.Fatalf("the submit outcome = %q, want the delivered ack", got)
	}
	if model.genuiState.Artifact(artifact.ID).Pending(genuiFormScope("spot-form")) {
		t.Error("the submit left its in-flight lock held")
	}
}
