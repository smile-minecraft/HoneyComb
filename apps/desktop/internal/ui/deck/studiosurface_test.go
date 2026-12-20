package deck_test

import (
	"fmt"
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// studioNow is the fixed clock the Studio windows of these tests run on.
func studioNow() time.Time { return time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC) }

// newStudioWindow mounts the Studio window over a fresh demo shell, headless.
// The tests here drive the window the way the desktop entry point does, so the
// deck surfaces and the Side Chat cards are covered end to end: what the deck
// model says about them has to reach the painted window.
func newStudioWindow(t *testing.T) (*studio.Model, *ui.Tester) {
	t.Helper()
	model, err := studio.NewDemoModel(studioNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	tt := ui.NewTesterWith(model.View, studio.DefaultWindowWidth, studio.DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: studioNow()})
	t.Cleanup(tt.Close)
	return model, tt
}

// waitForStudioFrame renders frames until the window reaches the state cond
// reports, so a test never depends on how many frames a shell action needs to
// reach the surfaces it changes.
func waitForStudioFrame(t *testing.T, tt *ui.Tester, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		tt.Frame()
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the window never reached %s (texts %q)", what, tt.Texts())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// clickStudio clicks an element of the window by its text or label.
func clickStudio(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if err := tt.Click(name); err != nil {
		t.Fatalf("Click(%q): %v (texts %q)", name, err, tt.Texts())
	}
}

// differingPixels counts the pixels two frames of the same window disagree on,
// sampled every other row and column to keep a large window cheap.
func differingPixels(a, b *image.RGBA) int {
	bounds := a.Bounds().Intersect(b.Bounds())
	count := 0
	for y := bounds.Min.Y; y < bounds.Max.Y; y += 2 {
		for x := bounds.Min.X; x < bounds.Max.X; x += 2 {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				count++
			}
		}
	}
	return count
}

// TestStudioWindowOpensDemoEphemeralSurfaceAndCard covers the demo workspace the
// window opens with: the ephemeral surface an agent opened is a marked tab that
// leaves the tab the user was on in front, and the Side Chat surface holds the
// compact card.
func TestStudioWindowOpensDemoEphemeralSurfaceAndCard(t *testing.T) {
	model, tt := newStudioWindow(t)
	d := model.Shell().Deck()
	tab, ok := d.Tab(deck.EphemeralTabID(deck.DemoEphemeralArtifactID))
	if !ok {
		t.Fatalf("the demo window has no ephemeral surface tab (tabs %+v)", d.Tabs())
	}
	if !tab.Ephemeral || tab.Plugin || tab.ArtifactID != deck.DemoEphemeralArtifactID {
		t.Fatalf("demo ephemeral tab markers = %+v, want an ephemeral agent tab", tab)
	}
	if got := d.Active(); got != deck.TabFiles {
		t.Fatalf("active tab = %q, want the seeded surface to leave %q in front", got, deck.TabFiles)
	}
	if _, ok := d.Surfaces().Entry(deck.DemoEphemeralArtifactID); ok {
		t.Fatal("the surface menu offers the demo ephemeral artifact")
	}
	if !tt.HasText("Release gates") {
		t.Errorf("the tab strip does not name the demo surface (texts %q)", tt.Texts())
	}
	cards := d.SideChatCards()
	if len(cards) != 1 || cards[0].Artifact.ID != deck.DemoSideChatCardID {
		t.Fatalf("side chat cards = %+v, want the demo checklist card", cards)
	}
}

// TestStudioEphemeralSurfacePaneRendersDemoArtifact covers the deck painting one
// agent-opened surface: the family marker, the pin and close controls and the
// demo artifact tree through the shared GenUI renderer.
func TestStudioEphemeralSurfacePaneRendersDemoArtifact(t *testing.T) {
	model, tt := newStudioWindow(t)
	clickStudio(t, tt, "Release gates")
	for _, want := range []string{
		"AGENT SURFACE", "DEMO", "Pin", "Close",
		"Two gates stand between this branch and the release.",
		"Release checks", "Gates green", "Approve the release", "Refresh gates",
	} {
		if !tt.HasText(want) {
			t.Errorf("the ephemeral surface pane is missing %q (texts %q)", want, tt.Texts())
		}
	}
	if tt.HasText("GenUI surface error") {
		t.Errorf("the demo artifact did not render cleanly: %q", tt.Texts())
	}
	if got := model.Shell().Deck().Active(); got != deck.EphemeralTabID(deck.DemoEphemeralArtifactID) {
		t.Fatalf("active tab = %q, want the ephemeral surface", got)
	}
}

// TestStudioEphemeralSurfacePinAndCloseControls covers the pin protection from
// the user's side: the header pill pins the tab, the pinned tab then refuses an
// automatic close and asks for the explicit one, and the explicit close retires
// the tab and the artifact.
func TestStudioEphemeralSurfacePinAndCloseControls(t *testing.T) {
	model, tt := newStudioWindow(t)
	d := model.Shell().Deck()
	tabID := deck.EphemeralTabID(deck.DemoEphemeralArtifactID)
	clickStudio(t, tt, "Release gates")
	clickStudio(t, tt, "Pin")
	if !d.IsPinned(tabID) {
		t.Fatalf("IsPinned(%q) = false after the Pin pill", tabID)
	}
	if err := d.AutoCloseEphemeralSurface(deck.DemoEphemeralArtifactID); err == nil {
		t.Fatal("a pinned demo surface was auto-closed")
	}
	tt.Frame()
	if !tt.HasText("PINNED") || !tt.HasText("Unpin") || !tt.HasText("Close pinned") {
		t.Fatalf("the pinned header does not offer the explicit close (texts %q)", tt.Texts())
	}
	if !tt.HasText("PIN") {
		t.Errorf("the pinned tab carries no strip marker (texts %q)", tt.Texts())
	}
	clickStudio(t, tt, "Close pinned")
	if _, ok := d.Tab(tabID); ok {
		t.Fatalf("tab %q survived the explicit close", tabID)
	}
	if _, ok := d.Artifact(deck.DemoEphemeralArtifactID); ok {
		t.Fatalf("artifact %q survived the explicit close", deck.DemoEphemeralArtifactID)
	}
	tt.Frame()
	if tt.HasText("AGENT SURFACE") {
		t.Error("the closed ephemeral surface still paints its header")
	}
}

// TestStudioDeckTabSwitchingKeepsEphemeralSurface covers the tab strip: leaving
// an ephemeral surface and coming back keeps the artifact revision it reached
// and the pin the user set, and the strip keeps both tab families apart.
func TestStudioDeckTabSwitchingKeepsEphemeralSurface(t *testing.T) {
	model, tt := newStudioWindow(t)
	d := model.Shell().Deck()
	tabID := deck.EphemeralTabID(deck.DemoEphemeralArtifactID)
	clickStudio(t, tt, "Release gates")
	clickStudio(t, tt, "Pin")
	patched := "Release gates: two of three checks green"
	if err := model.ApplyDeckArtifactPatch(deck.DemoEphemeralArtifactID, protocol.UIPatch{
		Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetText, NodeID: "ephemeral_badge", Text: &patched},
		},
	}); err != nil {
		t.Fatalf("ApplyDeckArtifactPatch: %v", err)
	}

	// Away to a static surface tab from the open-a-surface menu: the ephemeral
	// surface is not painted, and its artifact stays registered.
	clickStudio(t, tt, "Open a surface")
	clickStudio(t, tt, "Files")
	if got := d.Active(); got != deck.TabFiles {
		t.Fatalf("active tab = %q, want %q", got, deck.TabFiles)
	}
	tt.Frame()
	if tt.HasText("AGENT SURFACE") {
		t.Error("the ephemeral surface is painted while a core tab is active")
	}
	if _, ok := d.Artifact(deck.DemoEphemeralArtifactID); !ok {
		t.Fatalf("leaving the tab retired artifact %q", deck.DemoEphemeralArtifactID)
	}

	// Back again: the patched text and the pin are both still there.
	clickStudio(t, tt, "Release gates")
	if got := d.Active(); got != tabID {
		t.Fatalf("active tab = %q, want %q", got, tabID)
	}
	tt.Frame()
	if !tt.HasText(patched) {
		t.Fatalf("the surface lost the patched text across the tab switch (texts %q)", tt.Texts())
	}
	if !d.IsPinned(tabID) || !tt.HasText("PINNED") {
		t.Fatalf("the surface lost its pin across the tab switch (texts %q)", tt.Texts())
	}
}

// TestStudioEphemeralSurfacePatchRepaintsTheNextFrame covers the incremental
// update of an open surface: the deck applies the protocol patch to the
// artifact it hosts and the pane shows the patched text on the next frame.
func TestStudioEphemeralSurfacePatchRepaintsTheNextFrame(t *testing.T) {
	model, tt := newStudioWindow(t)
	d := model.Shell().Deck()
	clickStudio(t, tt, "Release gates")
	patched := "Release gates: two of three checks green"
	if err := model.ApplyDeckArtifactPatch(deck.DemoEphemeralArtifactID, protocol.UIPatch{
		Ops: []protocol.UIPatchOperation{
			{Op: protocol.UIPatchOpSetText, NodeID: "ephemeral_badge", Text: &patched},
		},
	}); err != nil {
		t.Fatalf("ApplyDeckArtifactPatch: %v", err)
	}
	tt.Frame()
	if !tt.HasText(patched) {
		t.Fatalf("the pane does not show the patched text (texts %q)", tt.Texts())
	}
	hosted, ok := d.Artifact(deck.DemoEphemeralArtifactID)
	if !ok || hosted.Revision != 2 {
		t.Fatalf("hosted artifact = %+v, %v, want revision 2", hosted, ok)
	}
}

// TestStudioTabStripKeepsEveryTabClearOfItsControls covers a crowded tab strip:
// with the core tabs, the demo surface and every surface the open-a-surface menu
// offers open, the tabs give way - they shrink towards their icons and truncate
// their titles - instead of running under the strip's controls or out of the
// deck, so every tab is painted at its own place in the strip and still takes a
// click.
func TestStudioTabStripKeepsEveryTabClearOfItsControls(t *testing.T) {
	model, tt := newStudioWindow(t)
	d := model.Shell().Deck()
	for _, name := range []string{"Terminal", "Pull request", "Device", "Side chat", "Linked items", "Review notes"} {
		clickStudio(t, tt, "Open a surface")
		clickStudio(t, tt, name)
		tt.Frame()
	}
	if got := len(d.Tabs()); got != 10 {
		t.Fatalf("tab count = %d, want the 3 core tabs, the demo surface and the 6 opened surfaces", got)
	}
	plus, ok := tt.Find("Open a surface")
	if !ok {
		t.Fatalf("the strip has no open-a-surface control (texts %q)", tt.Texts())
	}
	if hide, ok := tt.Find("Hide deck"); !ok || hide.X < plus.X {
		t.Fatalf("the hide control = %+v, %v, want it after the open-a-surface control at %.1f", hide, ok, plus.X)
	}
	for _, tab := range d.Tabs() {
		rect, ok := tt.Find(tab.Title)
		if !ok {
			t.Fatalf("tab %q is not in the strip (texts %q)", tab.Title, tt.Texts())
		}
		if rect.W <= 0 || rect.H <= 0 {
			t.Errorf("tab %q has no size: %+v", tab.Title, rect)
			continue
		}
		if rect.X+rect.W > plus.X {
			t.Errorf("tab %q ends at %.1f, under the open-a-surface control at %.1f", tab.Title, rect.X+rect.W, plus.X)
		}
		if err := tt.Click(tab.Title); err != nil {
			t.Errorf("Click(%q): %v", tab.Title, err)
			continue
		}
		if got := d.Active(); got != tab.ID {
			t.Errorf("clicking tab %q activated %q, want %q", tab.Title, got, tab.ID)
		}
		tt.Frame()
	}
}

// TestStudioLongEphemeralTitlesKeepTheirTabsReachable covers the titles an agent
// gives its surfaces: surfaces opened with titles far wider than the deck take
// room from their own titles rather than from the tabs beside them, and each one
// stays painted inside the strip, clear of the controls, and opens on a click.
func TestStudioLongEphemeralTitlesKeepTheirTabsReachable(t *testing.T) {
	model, tt := newStudioWindow(t)
	d := model.Shell().Deck()
	titles := []string{
		"Release gates for the desktop candidate build",
		"Review the Side Chat compact card dispatch",
		"A third agent surface with a long title",
	}
	ids := make([]string, 0, len(titles))
	for i, title := range titles {
		artifact := deck.DemoEphemeralArtifact()
		artifact.ID = fmt.Sprintf("art_long_title_surface_%d", i)
		artifact.Title = title
		if err := model.OpenDeckArtifact(artifact); err != nil {
			t.Fatalf("OpenDeckArtifact(%q): %v", title, err)
		}
		ids = append(ids, artifact.ID)
	}
	tt.Frame()
	plus, ok := tt.Find("Open a surface")
	if !ok {
		t.Fatalf("the strip has no open-a-surface control (texts %q)", tt.Texts())
	}
	for _, title := range titles {
		rect, ok := tt.Find(title)
		if !ok {
			t.Fatalf("tab %q is not in the strip (texts %q)", title, tt.Texts())
		}
		if rect.W <= 0 || rect.H <= 0 {
			t.Errorf("tab %q has no size: %+v", title, rect)
		}
		if rect.X+rect.W > plus.X {
			t.Errorf("tab %q ends at %.1f, under the open-a-surface control at %.1f", title, rect.X+rect.W, plus.X)
		}
	}
	for i, title := range titles {
		clickStudio(t, tt, title)
		if got, want := d.Active(), deck.EphemeralTabID(ids[i]); got != want {
			t.Fatalf("clicking tab %q activated %q, want %q", title, got, want)
		}
		tt.Frame()
		if !tt.HasText("AGENT SURFACE") || !tt.HasText(title) {
			t.Fatalf("the surface %q did not paint its pane (texts %q)", title, tt.Texts())
		}
		if tt.HasText("GenUI surface error") {
			t.Fatalf("the surface %q did not render cleanly", title)
		}
	}
}

// TestStudioSideChatCompactCardAnswersItsApproval covers the Side Chat surface:
// the compact card renders the inline demo artifact at compact density and
// answers its approval through the shared pipeline, so the decision shows on the
// card and the action the renderer raised is reported back.
func TestStudioSideChatCompactCardAnswersItsApproval(t *testing.T) {
	model, tt := newStudioWindow(t)
	clickStudio(t, tt, "Open a surface")
	clickStudio(t, tt, "Side chat")
	tt.Frame()
	if got := model.Shell().Deck().Active(); got != deck.TabSideChat {
		t.Fatalf("active tab = %q, want the side chat surface", got)
	}
	for _, want := range []string{"Release checklist", "COMPACT", "Ship the checklist", "Ask for a re-check"} {
		if !tt.HasText(want) {
			t.Fatalf("the Side Chat card is missing %q (texts %q)", want, tt.Texts())
		}
	}
	if tt.HasText("GenUI card error") {
		t.Fatalf("the demo card did not render cleanly: %q", tt.Texts())
	}
	clickStudio(t, tt, "Approve")
	tt.Frame()
	if !tt.HasText("Decision recorded: APPROVED") {
		t.Fatalf("the card does not show the recorded decision (texts %q)", tt.Texts())
	}
	if !tt.HasText("Last event: click card_approval (checklist.approve) - demo") {
		t.Errorf("the card does not report the dispatched action (texts %q)", tt.Texts())
	}
}

// TestStudioEphemeralSurfaceAndCardFollowThemeHotSwitchInOneFrame covers the
// VS Code theme hot switch on the new surfaces: the palette switches, and one
// frame later the deck surfaces and the Side Chat card paint their content
// again with the window repainted, in the single frame the switch allows.
func TestStudioEphemeralSurfaceAndCardFollowThemeHotSwitchInOneFrame(t *testing.T) {
	model, tt := newStudioWindow(t)
	clickStudio(t, tt, "Open a surface")
	clickStudio(t, tt, "Side chat")
	tt.Frame()
	frameBefore := tt.Image()
	before := model.Palette()
	if before == nil {
		t.Fatal("the window has no palette")
	}
	// The command palette names every selectable theme after the theme itself,
	// so the title it runs is the row the test clicks.
	targetID, target := "", ""
	for _, entry := range model.Shell().Themes().List() {
		if entry.ID == before.ThemeID || entry.Name == "" {
			continue
		}
		targetID, target = entry.ID, "Theme: "+entry.Name
		break
	}
	if target == "" {
		t.Fatal("the shell lists no second theme to switch to")
	}

	clickStudio(t, tt, "Command palette  Cmd K")
	tt.Type(target)
	tt.Frame()
	clickStudio(t, tt, target)

	// One frame later the new palette is the one the window paints.
	tt.Frame()
	after := model.Palette()
	if after == nil || after.ThemeID != targetID {
		t.Fatalf("theme = %v, want %q after the palette row named it", after, targetID)
	}
	if after.Generation == before.Generation {
		t.Fatalf("theme generation stayed at %d across the switch", before.Generation)
	}
	if after.Token("bgElevated") == before.Token("bgElevated") && after.Token("bgCanvas") == before.Token("bgCanvas") {
		t.Errorf("the palette tokens did not move with the theme %q", after.ThemeID)
	}
	if !tt.HasText("Release checklist") || !tt.HasText("Ship the checklist") {
		t.Errorf("the Side Chat card did not repaint after the theme switch (texts %q)", tt.Texts())
	}
	if tt.HasText("GenUI card error") {
		t.Errorf("the theme switch broke the card render: %q", tt.Texts())
	}
	clickStudio(t, tt, "Release gates")
	tt.Frame()
	if !tt.HasText("AGENT SURFACE") || !tt.HasText("Approve the release") {
		t.Errorf("the ephemeral surface did not paint after the theme switch (texts %q)", tt.Texts())
	}
	if differingPixels(frameBefore, tt.Image()) == 0 {
		t.Error("the window did not repaint after the theme switch")
	}
}
