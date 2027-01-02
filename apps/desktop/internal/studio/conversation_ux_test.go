package studio

import (
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// dragAcross drags the pointer along the middle line of a box, from its left
// edge to its right one, as a reader selecting what it shows does.
func dragAcross(tt *ui.Tester, box ui.Rect) {
	mid := box.Y + box.H/2
	tt.Drag(ui.Point{X: box.X + 2, Y: mid}, ui.Point{X: box.X + box.W - 2, Y: mid})
}

// copiedText copies the selection with Cmd+C and returns what the clipboard
// holds.
func copiedText(tt *ui.Tester) string {
	tt.SetClipboard("")
	tt.Key(ui.Cmd, ui.KeyC)
	return tt.Clipboard()
}

// scrollIntoView wheels the transcript until the element labeled or showing s
// sits inside the viewport it scrolls in, and returns its box.
func scrollIntoView(t *testing.T, model *Model, tt *ui.Tester, s string) ui.Rect {
	t.Helper()
	viewport, ok := tt.Find("Conversation stream")
	if !ok {
		t.Fatalf("the stream viewport is not in the widget tree: %q", tt.Texts())
	}
	for range 60 {
		box, ok := tt.Find(s)
		if ok && box.Y >= viewport.Y && box.Y+box.H <= viewport.Y+viewport.H {
			return box
		}
		delta := float32(120)
		if ok && box.Y < viewport.Y {
			delta = -120
		}
		if !model.scrollConversation(ui.ScrollEvent{DY: delta}) {
			break
		}
		// One frame lays the wheeling out, the next paints it.
		tt.Frame()
		tt.Frame()
	}
	t.Fatalf("%q never came into the viewport of the stream", s)
	return ui.Rect{}
}

// TestConversationTextCanBeSelectedAndCopied drives the transcript the way a
// reader copies an answer out of it: a drag over a message or over the steps of
// a work group selects it, and Cmd+C puts it on the clipboard.
func TestConversationTextCanBeSelectedAndCopied(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	const said = "A line the reader drags across and copies."
	model.Shell().Stage().Conversation().AppendMessage(stage.BotMessage{
		ID:        "turn-selectable",
		SessionID: demoGenUIConversationSession,
		Timestamp: fixedNow(),
		Text:      said,
	})
	model.refresh()
	// One frame lays the new message out, the next one paints it where the
	// sticky scroll put it.
	tt.Frame()
	tt.Frame()

	message, ok := tt.Find(said)
	if !ok {
		t.Fatalf("the message is not in the widget tree: %q", tt.Texts())
	}
	dragAcross(tt, message)
	if got := copiedText(tt); got != said {
		t.Errorf("dragging across a message copied %q, want %q", got, said)
	}

	// The steps of an open work group are text of the same run, so a drag that
	// starts in the label of one and ends in what it reported copies both.
	label := scrollIntoView(t, model, tt, "Read the shell controllers")
	detail, ok := tt.Find("apps/desktop/internal/app")
	if !ok {
		t.Fatalf("what the first step reported is not in the widget tree: %q", tt.Texts())
	}
	tt.Drag(
		ui.Point{X: label.X + 2, Y: label.Y + label.H/2},
		ui.Point{X: detail.X + detail.W - 2, Y: detail.Y + detail.H/2},
	)
	got := copiedText(tt)
	if !strings.Contains(got, "Read the shell controllers") || !strings.Contains(got, "apps/desktop/internal/app") {
		t.Errorf("dragging across a step copied %q, want its label and what it reported", got)
	}
}

// TestStepIconsNameTheWorkAStepDid proves the marker of a work step names the
// work it did, and that every name it picks is an icon the window can draw.
func TestStepIconsNameTheWorkAStepDid(t *testing.T) {
	for _, tc := range []struct {
		name string
		step protocol.TurnWorkStep
		want string
	}{
		{"a step reading files", protocol.TurnWorkStep{Kind: "read", Label: "Read the shell controllers", Status: protocol.TurnStatusCompleted}, "files"},
		{"a step editing", protocol.TurnWorkStep{Kind: "edit", Label: "Add the native view package", Status: protocol.TurnStatusCompleted}, "editor"},
		{"a step running a command", protocol.TurnWorkStep{Kind: "run", Label: "Run scripts/verify.sh", Detail: "race, isolation", Status: protocol.TurnStatusCompleted}, "terminal"},
		{"a step searching", protocol.TurnWorkStep{Label: "Search the tree for a token", Status: protocol.TurnStatusRunning}, "search"},
		{"a step opening a page", protocol.TurnWorkStep{Label: "Open the release page", Status: protocol.TurnStatusCompleted}, "browser"},
		{"a step committing", protocol.TurnWorkStep{Label: "Commit the branch", Status: protocol.TurnStatusCompleted}, "branch"},
		{"a step comparing a patch", protocol.TurnWorkStep{Label: "Compare the patch", Status: protocol.TurnStatusCompleted}, "diff"},
		{"a step installing a plugin", protocol.TurnWorkStep{Label: "Install the plugin", Status: protocol.TurnStatusCompleted}, "plug"},
		{"a step asking an agent", protocol.TurnWorkStep{Label: "Ask the subagent", Status: protocol.TurnStatusCompleted}, "bot"},
		{"a step inspecting a plan", protocol.TurnWorkStep{Label: "Inspect the plan", Status: protocol.TurnStatusCompleted}, "inspect"},
		{"a step that failed", protocol.TurnWorkStep{Kind: "run", Label: "Run scripts/verify.sh", Status: protocol.TurnStatusFailed}, "warning"},
		{"a step that was cancelled", protocol.TurnWorkStep{Kind: "edit", Label: "Add the native view package", Status: protocol.TurnStatusCancelled}, "pause"},
		{"a step that says nothing", protocol.TurnWorkStep{Label: "Something else entirely", Status: protocol.TurnStatusCompleted}, conversationStepIconDefault},
	} {
		got := conversationStepIconName(tc.step)
		if got != tc.want {
			t.Errorf("%s: icon = %q, want %q", tc.name, got, tc.want)
		}
		if iconSVG(got) == nil {
			t.Errorf("%s: %q is no icon the window can draw", tc.name, got)
		}
	}
}

// TestConversationStepMarkersAreIconsNotDots proves the transcript paints the
// icon of a step where it used to paint a bare dot: the marker of the step that
// ran commands takes more of its column than the 6 DIP dot ever did.
func TestConversationStepMarkersAreIconsNotDots(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()

	label := scrollIntoView(t, model, tt, "Run scripts/verify.sh")
	picture := tt.Image()
	// The marker sits in its own column, one gap to the left of the label, and
	// is as tall as the icon the row keeps room for.
	top, left := label.Y+label.H/2-conversationStepIcon/2, label.X-conversationStepGap-conversationStepIcon
	ink, width, height := markerInk(picture, left, top)
	if ink == 0 {
		t.Fatal("the step paints no marker at all")
	}
	if width <= 6 || height <= 6 {
		t.Errorf("the step paints a %vx%v marker, no wider than the bare dot it replaced", width, height)
	}
}

// TestWorkGroupCapsuleStillFoldsWhileTheTranscriptIsSelectable proves the
// selection of the transcript never costs a press on a control inside it: the
// capsule of a work group still folds it and opens it again.
func TestWorkGroupCapsuleStillFoldsWhileTheTranscriptIsSelectable(t *testing.T) {
	model, tt := conversationWindow(t)
	tt.Frame()
	groups := model.Shell().Stage().Conversation().Groups()
	if len(groups) == 0 {
		t.Fatal("the demo conversation holds no work group")
	}
	group := groups[0]
	if group.Collapsed {
		t.Fatal("the first work group of the demo conversation is folded already")
	}
	capsule := stage.CapsuleLabel(group)
	scrollIntoView(t, model, tt, capsule)
	if err := tt.Click(capsule); err != nil {
		t.Fatalf("the capsule of the work group %q can not be pressed: %v", capsule, err)
	}
	tt.Frame()
	if !model.Shell().Stage().Conversation().Groups()[0].Collapsed {
		t.Error("pressing the capsule of the work group did not fold it")
	}
	scrollIntoView(t, model, tt, capsule)
	if err := tt.Click(capsule); err != nil {
		t.Fatalf("the capsule of the folded work group %q can not be pressed: %v", capsule, err)
	}
	tt.Frame()
	if model.Shell().Stage().Conversation().Groups()[0].Collapsed {
		t.Error("pressing the capsule again did not open the work group")
	}
}

// markerInk counts the pixels of one icon box that differ from the surface
// behind it, and how wide and tall the ink is, which tells an icon from a dot.
func markerInk(picture *image.RGBA, left, top float32) (ink, width, height int) {
	backdrop := picture.RGBAAt(int(left)-2, int(top)+int(conversationStepIcon)/2)
	minX, minY, maxX, maxY := 1<<30, 1<<30, -(1 << 30), -(1 << 30)
	for y := int(top); y < int(top+conversationStepIcon); y++ {
		for x := int(left); x < int(left+conversationStepIcon); x++ {
			if nearColor(picture.RGBAAt(x, y), backdrop) {
				continue
			}
			ink++
			minX, maxX = min(minX, x), max(maxX, x)
			minY, maxY = min(minY, y), max(maxY, y)
		}
	}
	if ink == 0 {
		return 0, 0, 0
	}
	return ink, maxX - minX + 1, maxY - minY + 1
}

// nearColor reports whether two pixels are the same colour to the eye, so that
// the antialiased edge of an icon is not the backdrop it fades into.
func nearColor(a, b color.RGBA) bool {
	difference := abs(int(a.R)-int(b.R)) + abs(int(a.G)-int(b.G)) + abs(int(a.B)-int(b.B))
	return difference <= 24
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func TestComposerAtFileFuzzyAutocompleteKeyboardAndClick(t *testing.T) {
	model, tt := conversationWindow(t)
	model.ws.tree.Entries = []deck.FileEntry{
		{Path: "README.md"},
		{Path: "apps/desktop/internal/studio/workgroup_view.go"},
		{Path: "apps/desktop/internal/studio/conversation_view.go"},
		{Path: "honeycomb/pkg/client/studio.go"},
	}
	tt.Frame()

	// Typing @ triggers fuzzy matching and keyboard Down + Enter inserts the relative path.
	model.composerDraft.Set("Check @view")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("apps/desktop/internal/studio/conversation_view.go") {
		t.Fatalf("missing fuzzy match in @ popup: %q", tt.Texts())
	}
	if !model.handleComposerAtKey(ui.TextKey{Key: ui.KeyDown}, model.composerDraft) {
		t.Fatal("Down key was not handled while @ popup is open")
	}
	if !model.handleComposerAtKey(ui.TextKey{Key: ui.KeyEnter}, model.composerDraft) {
		t.Fatal("Enter key was not handled while @ popup is open")
	}
	got := model.composerDraft.Peek()
	if !strings.Contains(got, "@apps/desktop/internal/studio/conversation_view.go ") {
		t.Fatalf("draft after Down+Enter = %q, want conversation_view.go", got)
	}

	// Clicking a popup item inserts its project-relative path.
	model.composerDraft.Set("Inspect @client")
	tt.Frame()
	tt.Frame()
	if err := tt.Click("honeycomb/pkg/client/studio.go"); err != nil {
		t.Fatalf("click @ popup item: %v", err)
	}
	tt.Frame()
	if got := model.composerDraft.Peek(); got != "Inspect @honeycomb/pkg/client/studio.go " {
		t.Fatalf("draft after click = %q, want %q", got, "Inspect @honeycomb/pkg/client/studio.go ")
	}
}
