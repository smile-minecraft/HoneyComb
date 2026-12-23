package studio

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/intellect"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// intellectTestReason is the reason every directive of these tests carries, so
// a test can look for the line the suggestion strip explains a finding with.
const intellectTestReason = "Token spend is 3.4x the session median"

// intellectTestClock is the injected clock of the Intellect window tests: the
// debounce, the focus cool down and the follow interval run out because the
// test moves this clock, not because a wall clock second passed.
type intellectTestClock struct{ at time.Time }

// Now returns the instant the test moved the clock to.
func (c *intellectTestClock) Now() time.Time { return c.at }

// advance moves the clock forward by d.
func (c *intellectTestClock) advance(d time.Duration) { c.at = c.at.Add(d) }

// newIntellectTestWindow mounts the demo window on the injected clock.
func newIntellectTestWindow(t *testing.T) (*Model, *ui.Tester, *intellectTestClock) {
	t.Helper()
	clock := &intellectTestClock{at: fixedNow()}
	model, err := NewDemoModel(clock.Now, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	t.Cleanup(model.Close)
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: clock.Now()})
	t.Cleanup(tt.Close)
	return model, tt, clock
}

// intellectTestDirective builds one directive a live daemon would publish.
func intellectTestDirective(tier protocol.IntellectTier, area protocol.IntellectTargetArea, action, key string, priority protocol.Priority, at time.Time) protocol.IntellectDirective {
	return protocol.IntellectDirective{
		ID:         "dir-" + key,
		ProjectID:  "prj-intellect",
		Tier:       tier,
		RuleID:     "rule-token-spend",
		Priority:   priority,
		TargetArea: area,
		Action:     action,
		Reason:     intellectTestReason,
		DedupeKey:  key,
		ExpiresAt:  at.Add(5 * time.Minute),
	}
}

// publishIntellectDirective hands one directive to the window the way the genui
// feed does, on the stream event of its own type, and paints the frame the
// posted work of that event lands on.
func publishIntellectDirective(t *testing.T, model *Model, tt *ui.Tester, seq int64, d protocol.IntellectDirective) {
	t.Helper()
	if pull := model.applyGenUIEvent(genuiDeckEvent(t, protocol.GenUIEventIntellectDirective, seq, d)); pull {
		t.Fatal("an Intellect directive asked the feed for a fresh snapshot")
	}
	tt.Frame()
}

// TestIntellectSuggestionWaitsOutTheDebounce proves the window paints no
// suggestion for a finding that has not held its standing for the debounce, and
// explains it in one line once it has.
func TestIntellectSuggestionWaitsOutTheDebounce(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierSuggestion, protocol.IntellectAreaUsage,
		"usage.open_breakdown", "usage-spike-1", protocol.PriorityHigh, clock.Now()))

	if _, shown := model.Shell().Intellect().Suggestion(); shown {
		t.Fatal("the finding took the suggestion slot before the debounce ran out")
	}
	if _, painted := tt.Find("Intellect suggestion"); painted {
		t.Fatalf("the strip painted before the debounce ran out: %q", tt.Texts())
	}

	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()

	shown, ok := model.Shell().Intellect().Suggestion()
	if !ok {
		t.Fatal("the finding never reached the suggestion slot after the debounce")
	}
	if shown.DedupeKey != "usage-spike-1" {
		t.Fatalf("suggestion key = %q, want %q", shown.DedupeKey, "usage-spike-1")
	}
	if !tt.HasText(intellectTestReason) {
		t.Fatalf("the strip does not explain the finding: %q", tt.Texts())
	}
	if _, found := tt.Find("Ignore the suggestion"); !found {
		t.Fatal("the strip carries no ignore button")
	}
	if _, found := tt.Find("Intellect suggestion"); !found {
		t.Fatal("the suggestion strip is not painted")
	}
}

// TestIntellectAutoFollowIsOffUntilTheUserSwitchesItOn proves the window never
// moves on its own initiative: with the switch off a tier 2 finding still
// explains itself in the strip and leaves every pane where the user put it.
func TestIntellectAutoFollowIsOffUntilTheUserSwitchesItOn(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	if model.Shell().Intellect().AutoFollow() {
		t.Fatal("automatic follow is on before the user switched it on")
	}
	before := model.Shell().Deck().Active()

	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaDeck,
		"deck.open_review_diff", "blocked-work-1", protocol.PriorityUrgent, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()

	if got := model.Shell().Deck().Active(); got != before {
		t.Fatalf("the deck moved to %q with automatic follow off, want %q", got, before)
	}
	if got := model.Shell().Stage().View(); got != stage.ViewHexMap {
		t.Fatalf("the stage view = %q, want the map the user was on", got)
	}
	if _, shown := model.Shell().Intellect().Suggestion(); !shown {
		t.Fatal("the finding lost its suggestion strip because it could not follow")
	}
}

// TestIntellectAutoFollowOpensTheSurfaceTheFindingNames proves the switch is
// what lets An Intellect finding move a pane, and that the pane it moves to is
// the surface the finding names.
func TestIntellectAutoFollowOpensTheSurfaceTheFindingNames(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	click(t, tt, "Auto-follow toggle")
	if !model.Shell().Intellect().AutoFollow() {
		t.Fatal("the automatic follow switch did not turn on")
	}

	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaDeck,
		"deck.open_review_diff", "blocked-work-1", protocol.PriorityUrgent, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()

	if got := model.Shell().Deck().Active(); got != deck.TabEditor {
		t.Fatalf("deck active tab = %q, want %q", got, deck.TabEditor)
	}
	if model.Shell().Deck().Collapsed() {
		t.Fatal("the deck is still collapsed after the follow")
	}
	if got := model.Shell().Deck().Editor().Mode(); got != deck.EditorModeDiff {
		t.Fatalf("editor mode = %q, want %q", got, deck.EditorModeDiff)
	}
}

// TestIntellectFollowPacesItselfAtMinFollowInterval proves two automatic
// follows never land closer together than the follow interval: the second
// finding waits, keeps its strip, and moves the stage only once the interval
// has run out.
func TestIntellectFollowPacesItselfAtMinFollowInterval(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	click(t, tt, "Auto-follow toggle")

	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaDeck,
		"deck.open_review_diff", "blocked-work-1", protocol.PriorityUrgent, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if got := model.Shell().Deck().Active(); got != deck.TabEditor {
		t.Fatalf("deck active tab = %q, want %q", got, deck.TabEditor)
	}

	// Ignoring the finding frees the single slot for the next one.
	click(t, tt, "Ignore the suggestion")
	tt.Frame()
	if _, shown := model.Shell().Intellect().Suggestion(); shown {
		t.Fatal("the ignored finding is still in the suggestion slot")
	}

	publishIntellectDirective(t, model, tt, 2, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaKanban,
		"kanban.focus_blocked", "blocked-work-2", protocol.PriorityUrgent, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if got := model.Shell().Stage().View(); got != stage.ViewHexMap {
		t.Fatalf("the stage moved to %q inside the follow interval", got)
	}
	if _, shown := model.Shell().Intellect().Suggestion(); !shown {
		t.Fatal("the waiting finding lost its suggestion strip")
	}

	clock.advance(intellect.MinFollowInterval)
	model.evaluateIntellect()
	tt.Frame()
	if got := model.Shell().Stage().View(); got != stage.ViewKanban {
		t.Fatalf("the stage view = %q after the follow interval ran out, want %q", got, stage.ViewKanban)
	}
}

// TestIntellectFollowNeverLeavesAPinnedDeckTab proves a pinned surface is the
// user's: an automatic follow refuses to leave it instead of queueing.
func TestIntellectFollowNeverLeavesAPinnedDeckTab(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	click(t, tt, "Auto-follow toggle")

	d := model.Shell().Deck()
	if err := d.PinEphemeralSurface(deck.DemoEphemeralArtifactID, true); err != nil {
		t.Fatalf("PinEphemeralSurface: %v", err)
	}
	pinnedTab := deck.EphemeralTabID(deck.DemoEphemeralArtifactID)
	if err := d.Activate(pinnedTab); err != nil {
		t.Fatalf("Activate(%q): %v", pinnedTab, err)
	}

	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaDeck,
		"deck.open_review_diff", "blocked-work-1", protocol.PriorityUrgent, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()

	if got := d.Active(); got != pinnedTab {
		t.Fatalf("the deck left the pinned tab %q for %q", pinnedTab, got)
	}
	if got := d.Editor().Mode(); got == deck.EditorModeDiff {
		t.Fatal("the follow switched the pinned surface into diff mode")
	}
	if _, shown := model.Shell().Intellect().Suggestion(); !shown {
		t.Fatal("the finding lost its suggestion strip because the pin refused the follow")
	}
}

// TestIntellectCoolDownKeepsTheUsersTypingUndisturbed proves a focused or
// typing user is protected for the whole cool down: the finding falls back to
// the ambient hint of its area, paints no strip, and returns once the cool down
// has run out.
func TestIntellectCoolDownKeepsTheUsersTypingUndisturbed(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	model.noteIntellectInput(intellect.FocusTextInput)
	if !model.Shell().Intellect().Cooling() {
		t.Fatal("typing in a text input did not open the cool down")
	}

	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierSuggestion, protocol.IntellectAreaUsage,
		"usage.open_breakdown", "usage-spike-1", protocol.PriorityHigh, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()

	if _, shown := model.Shell().Intellect().Suggestion(); shown {
		t.Fatal("a suggestion took the slot while the user was typing")
	}
	if _, painted := tt.Find("Intellect suggestion"); painted {
		t.Fatalf("the strip painted while the user was typing: %q", tt.Texts())
	}
	hint, ok := model.Shell().Intellect().Hint(protocol.IntellectAreaUsage)
	if !ok || hint.DedupeKey != "usage-spike-1" {
		t.Fatalf("the finding lost its ambient hint under the cool down: %+v (ok=%v)", hint, ok)
	}

	clock.advance(intellect.FocusCooldown)
	model.evaluateIntellect()
	tt.Frame()
	if _, shown := model.Shell().Intellect().Suggestion(); !shown {
		t.Fatal("the suggestion did not come back once the cool down ran out")
	}
	if !tt.HasText(intellectTestReason) {
		t.Fatalf("the strip does not explain the finding: %q", tt.Texts())
	}
}

// TestDeckTabCarriesTheTierZeroHintDot proves a tier 0 finding of the deck is
// the quiet dot on the tab it addresses: the tab is marked and nothing opens.
func TestDeckTabCarriesTheTierZeroHintDot(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	if _, painted := tt.Find("Deck hint"); painted {
		t.Fatalf("a hint dot is painted with no finding: %q", tt.Texts())
	}
	before := model.Shell().Deck().Active()

	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierHint, protocol.IntellectAreaDeck,
		"deck.open_review_diff", "diff-ready-1", protocol.PriorityNormal, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()

	if _, painted := tt.Find("Deck hint"); !painted {
		t.Fatalf("the deck tab of the finding carries no hint dot: %q", tt.Texts())
	}
	if got := model.Shell().Deck().Active(); got != before {
		t.Fatalf("the tier 0 hint dot moved the deck to %q, want %q", got, before)
	}
	if _, painted := tt.Find("Intellect suggestion"); painted {
		t.Fatal("a tier 0 finding painted the suggestion strip")
	}
}

// TestIntellectMuteSilencesEverySurface proves the one-click mute silences the
// strip, the tab dot and the ambient hints at once, and releases them again.
func TestIntellectMuteSilencesEverySurface(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierSuggestion, protocol.IntellectAreaUsage,
		"usage.open_breakdown", "usage-spike-1", protocol.PriorityHigh, clock.Now()))
	publishIntellectDirective(t, model, tt, 2, intellectTestDirective(
		protocol.IntellectTierHint, protocol.IntellectAreaDeck,
		"deck.open_review_diff", "diff-ready-1", protocol.PriorityNormal, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if _, shown := model.Shell().Intellect().Suggestion(); !shown {
		t.Fatal("the suggestion never reached the slot")
	}
	if _, painted := tt.Find("Deck hint"); !painted {
		t.Fatal("the deck tab carries no hint dot before the mute")
	}

	click(t, tt, "Mute Intellect")
	tt.Frame()
	if !model.Shell().Intellect().Muted() {
		t.Fatal("the mute switch did not engage")
	}
	if _, shown := model.Shell().Intellect().Suggestion(); shown {
		t.Fatal("the suggestion outlived the mute")
	}
	if _, hinted := model.Shell().Intellect().Hint(protocol.IntellectAreaDeck); hinted {
		t.Fatal("the deck hint outlived the mute")
	}
	if _, painted := tt.Find("Deck hint"); painted {
		t.Fatal("the deck tab still carries its hint dot while Intellect is muted")
	}
	if _, painted := tt.Find("Intellect suggestion"); painted {
		t.Fatal("the suggestion strip is still painted while Intellect is muted")
	}

	click(t, tt, "Unmute Intellect")
	tt.Frame()
	if model.Shell().Intellect().Muted() {
		t.Fatal("the unmute switch did not release the mute")
	}
	if _, shown := model.Shell().Intellect().Suggestion(); !shown {
		t.Fatal("the suggestion did not come back after the unmute")
	}
	if _, painted := tt.Find("Deck hint"); !painted {
		t.Fatal("the deck hint dot did not come back after the unmute")
	}
}

// TestHexMapLensSwitchesOnlyByTheUsersHand proves the four projection lenses
// are the user's choice: a click switches the projection, and an Intellect
// finding never changes it, not even with automatic follow on.
func TestHexMapLensSwitchesOnlyByTheUsersHand(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	hexMap := model.Shell().Stage().HexMap()
	if got := hexMap.Lens(); got != stage.LensStatus {
		t.Fatalf("the hex map opened on lens %q, want %q", got, stage.LensStatus)
	}

	for _, lens := range []stage.Lens{stage.LensRisk, stage.LensTokenCost, stage.LensCriticalPath} {
		click(t, tt, "Hex map lens "+lens.Label())
		if got := hexMap.Lens(); got != lens {
			t.Fatalf("lens after clicking %q = %q, want %q", lens.Label(), got, lens)
		}
	}

	click(t, tt, "Auto-follow toggle")
	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaHexMap,
		"hexmap.focus_blocked", "blocked-work-1", protocol.PriorityUrgent, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()

	if got := hexMap.Lens(); got != stage.LensCriticalPath {
		t.Fatalf("an Intellect finding moved the lens to %q", got)
	}
	if got := model.Shell().Stage().View(); got != stage.ViewHexMap {
		t.Fatalf("the stage view = %q, want the map the user was on", got)
	}
}

// TestHexLensProjectsTheWorkItemsAndAdmitsWhatItNeverMeasured proves the lens
// data comes from the work items the window holds: a risk level shows, while a
// projection the desktop has no data for reports the explicit no data state
// instead of a number nothing measured.
func TestHexLensProjectsTheWorkItemsAndAdmitsWhatItNeverMeasured(t *testing.T) {
	model, tt, _ := newIntellectTestWindow(t)
	blocked := protocol.AxialCoord{Q: 0, R: 1}
	hexMap := model.Shell().Stage().HexMap()

	data := model.hexLensData()
	if got := data.Risk["native-window"]; got != protocol.RiskMedium {
		t.Fatalf("risk of the demo work item = %q, want %q (risk %v)", got, protocol.RiskMedium, data.Risk)
	}
	if len(data.Tokens) != 0 {
		t.Fatalf("the projection invented token usage: %v", data.Tokens)
	}

	click(t, tt, "Hex map lens Risk")
	cell, ok := hexMap.Cell(blocked)
	if !ok {
		t.Fatal("the demo tile is not on the map")
	}
	if !cell.Known || cell.Text() != string(protocol.RiskMedium) {
		t.Fatalf("risk cell = %q (known=%v), want %q", cell.Text(), cell.Known, protocol.RiskMedium)
	}

	click(t, tt, "Hex map lens Token Cost")
	cell, ok = hexMap.Cell(blocked)
	if !ok {
		t.Fatal("the demo tile left the map with the lens switch")
	}
	if cell.Known || cell.Text() != stage.LensNoData {
		t.Fatalf("token cost cell = %q (known=%v), want the no data state", cell.Text(), cell.Known)
	}

	// The protocol work item carries no dependency field, so the critical path
	// lens falls back to what the tile itself proves.
	click(t, tt, "Hex map lens Critical Path")
	cell, ok = hexMap.Cell(blocked)
	if !ok {
		t.Fatal("the demo tile left the map with the lens switch")
	}
	if !cell.Known || cell.Text() != "blocked" {
		t.Fatalf("critical path cell of the blocked tile = %q (known=%v), want blocked", cell.Text(), cell.Known)
	}
}

// TestSearchFieldInputOpensTheIntellectCoolDown proves a text input of the
// window reports its input to the controller: the field is not the composer,
// and typing in it still protects the window.
func TestSearchFieldInputOpensTheIntellectCoolDown(t *testing.T) {
	model, tt, _ := newIntellectTestWindow(t)
	if model.Shell().Intellect().Cooling() {
		t.Fatal("the window cooled down before the user typed anything")
	}
	model.botQuery.Set("blocked")
	tt.Frame()
	if !model.Shell().Intellect().Cooling() {
		t.Fatal("typing in a search field did not open the cool down")
	}
	if got := model.Shell().Intellect().CoolingKind(); got != intellect.FocusTextInput {
		t.Fatalf("cooling kind = %q, want %q", got, intellect.FocusTextInput)
	}
}

// TestDeckEditorTabTakesFocusAndCoolsTheIntellect proves opening the editor
// surface of the deck protects the window for the cool down, the way every
// guarded surface does.
func TestDeckEditorTabTakesFocusAndCoolsTheIntellect(t *testing.T) {
	model, tt, _ := newIntellectTestWindow(t)
	click(t, tt, "Editor")
	if got := model.Shell().Intellect().CoolingKind(); got != intellect.FocusEditor {
		t.Fatalf("cooling kind = %q, want %q", got, intellect.FocusEditor)
	}
	if got := model.Shell().Deck().Active(); got != deck.TabEditor {
		t.Fatalf("deck active tab = %q, want %q", got, deck.TabEditor)
	}
}

// TestGenuiFormCardFieldTypingCoolsTheIntellect proves a text field of a GenUI
// form card is a guarded input of the window too: typing in it renews the cool
// down as a form, so no automatic follow takes the card, and the answer being
// written in it, away.
func TestGenuiFormCardFieldTypingCoolsTheIntellect(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	click(t, tt, "Open a surface")
	click(t, tt, "Review notes")
	if !tt.HasText("Record Review Note") {
		t.Fatalf("the demo form card did not open: %q", tt.Texts())
	}
	click(t, tt, "Auto-follow toggle")
	if err := tt.Focus("Field item"); err != nil {
		t.Fatalf("Focus(Field item): %v", err)
	}
	tt.Type("Plugin UI verified")
	if !model.Shell().Intellect().Cooling() {
		t.Fatal("typing in a form card field did not open the cool down")
	}
	if got := model.Shell().Intellect().CoolingKind(); got != intellect.FocusForm {
		t.Fatalf("cooling kind = %q, want %q", got, intellect.FocusForm)
	}

	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaKanban,
		"kanban.focus_blocked", "blocked-work-1", protocol.PriorityUrgent, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if got := model.Shell().Stage().View(); got != stage.ViewHexMap {
		t.Fatalf("the stage moved to %q while the form card was being filled in", got)
	}
	if _, shown := model.Shell().Intellect().Suggestion(); shown {
		t.Fatal("a suggestion took the slot while the form card was being filled in")
	}
	if _, kept := tt.Find("Field item"); !kept {
		t.Fatalf("the form field left the window: %q", tt.Texts())
	}
}

// TestTerminalTypingKeepsTheFollowAway proves the terminal renews the cool down
// with every key: a session longer than the cool down never has the window
// interrupted, and the follow lands once the user stops typing.
func TestTerminalTypingKeepsTheFollowAway(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	click(t, tt, "Auto-follow toggle")
	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaKanban,
		"kanban.focus_blocked", "blocked-work-1", protocol.PriorityUrgent, clock.Now()))

	term := model.Terminal()
	for elapsed := time.Duration(0); elapsed < 20*time.Second; elapsed += 2 * time.Second {
		if !term.key(ui.KeyEvent{Key: ui.KeyEnter}) {
			t.Fatalf("the terminal refused a key after %s", elapsed)
		}
		if got := model.Shell().Intellect().CoolingKind(); got != intellect.FocusTerminal {
			t.Fatalf("cooling kind after %s of typing = %q, want %q", elapsed, got, intellect.FocusTerminal)
		}
		clock.advance(2 * time.Second)
		model.evaluateIntellect()
		if got := model.Shell().Stage().View(); got != stage.ViewHexMap {
			t.Fatalf("the stage moved to %q after %s of typing in the terminal", got, elapsed)
		}
		if _, shown := model.Shell().Intellect().Suggestion(); shown {
			t.Fatalf("a suggestion took the slot after %s of typing in the terminal", elapsed)
		}
	}

	// The user stops typing: the cool down runs out and the follow lands.
	clock.advance(intellect.FocusCooldown)
	model.evaluateIntellect()
	tt.Frame()
	if got := model.Shell().Stage().View(); got != stage.ViewKanban {
		t.Fatalf("the stage view = %q after the typing stopped, want %q", got, stage.ViewKanban)
	}
}

// TestDeckEditorTabHoldsTheAutomaticFollow proves the deck keeps the surface
// the user works in: while the editor is the tab the deck shows, an automatic
// follow refuses to take it away, exactly as it refuses to leave a pinned tab,
// and the finding keeps its strip and its place in the queue.
func TestDeckEditorTabHoldsTheAutomaticFollow(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	click(t, tt, "Auto-follow toggle")
	click(t, tt, "Editor")
	// The cool down outlives the tab click, so what refuses the follow below
	// is the editor holding the deck, not the cool down.
	clock.advance(intellect.FocusCooldown)
	model.evaluateIntellect()
	if model.Shell().Intellect().Cooling() {
		t.Fatal("the cool down outlived the cooldown window")
	}

	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaDeck,
		"deck.open_review_diff", "blocked-work-1", protocol.PriorityUrgent, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if got := model.Shell().Deck().Active(); got != deck.TabEditor {
		t.Fatalf("the deck left the editor for %q", got)
	}
	if _, shown := model.Shell().Intellect().Suggestion(); !shown {
		t.Fatal("the finding lost its suggestion strip because the editor held the deck")
	}

	// The follow was refused, not recorded: the moment the user leaves the
	// editor the window evaluates again and lands it, with no further event.
	click(t, tt, "Files")
	tt.Frame()
	if got := model.Shell().Deck().Editor().Mode(); got != deck.EditorModeDiff {
		t.Fatalf("editor mode = %q after the user left the editor, want the review diff", got)
	}
	if got := model.Shell().Deck().Active(); got != deck.TabEditor {
		t.Fatalf("deck active tab = %q after the user left the editor, want %q", got, deck.TabEditor)
	}
}

// TestIntellectFollowWithoutASurfaceSpendsNoInterval proves the follow the
// window cannot apply costs nothing: the failing verify output has no pane of
// its own on the desktop, so the finding keeps its strip and the next finding
// follows at once instead of waiting out a follow interval nobody spent.
func TestIntellectFollowWithoutASurfaceSpendsNoInterval(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	click(t, tt, "Auto-follow toggle")
	before := model.Shell().Deck().Active()

	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaDeck,
		"deck.open_verify_output", "verify-1", protocol.PriorityNormal, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if got := model.Shell().Deck().Active(); got != before {
		t.Fatalf("the deck moved to %q for an action with no surface", got)
	}
	if got := model.Shell().Deck().Editor().Mode(); got == deck.EditorModeDiff {
		t.Fatal("the follow opened the diff for an action that has no surface")
	}
	if _, shown := model.Shell().Intellect().Suggestion(); !shown {
		t.Fatal("the finding lost its suggestion strip")
	}
	if _, found := tt.Find("Open the suggested surface"); found {
		t.Fatal("the strip offers an Open button for an action the desktop has no surface for")
	}
	if _, found := tt.Find("Ignore the suggestion"); !found {
		t.Fatal("the strip without a surface lost its Ignore action")
	}

	publishIntellectDirective(t, model, tt, 2, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaKanban,
		"kanban.focus_blocked", "blocked-work-1", protocol.PriorityUrgent, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if got := model.Shell().Stage().View(); got != stage.ViewKanban {
		t.Fatalf("the stage view = %q, want %q: an unapplied follow spent the interval", got, stage.ViewKanban)
	}
}

// TestNotificationsFindingOpensTheDrawerAndMarksTheBell proves the notifications
// area has a surface of its own: a tier 0 hint marks the bell, the way into the
// drawer, and the urgent decision card is followed into the drawer once the
// user allowed automatic follow.
func TestNotificationsFindingOpensTheDrawerAndMarksTheBell(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierHint, protocol.IntellectAreaNotifications,
		"notifications.open_gate", "gate-1", protocol.PriorityHigh, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if _, found := tt.Find("Notifications hint"); !found {
		t.Fatalf("the notification entrance carries no hint dot: %q", tt.Texts())
	}
	if model.Shell().Notifications().IsOpen() {
		t.Fatal("a tier 0 hint opened the notification drawer")
	}

	click(t, tt, "Auto-follow toggle")
	publishIntellectDirective(t, model, tt, 2, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaNotifications,
		"notifications.open_gate", "gate-2", protocol.PriorityUrgent, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if !model.Shell().Notifications().IsOpen() {
		t.Fatal("the follow did not open the notification drawer")
	}
}

// TestUnpinningLetsTheDeferredFollowLand proves the pin is one of the guards the
// follow waits for, not a dead end: lifting it proposes the follow that was
// refused again and lands it at once.
func TestUnpinningLetsTheDeferredFollowLand(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	click(t, tt, "Auto-follow toggle")
	d := model.Shell().Deck()
	if err := d.PinEphemeralSurface(deck.DemoEphemeralArtifactID, true); err != nil {
		t.Fatalf("PinEphemeralSurface: %v", err)
	}
	pinned := deck.EphemeralTabID(deck.DemoEphemeralArtifactID)
	if err := d.Activate(pinned); err != nil {
		t.Fatalf("Activate(%q): %v", pinned, err)
	}
	tt.Frame()

	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierInterrupt, protocol.IntellectAreaDeck,
		"deck.open_review_diff", "blocked-work-1", protocol.PriorityUrgent, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if got := d.Active(); got != pinned {
		t.Fatalf("the deck left the pinned tab %q for %q", pinned, got)
	}

	// The user lifts the pin from the surface header.
	click(t, tt, "Pin ephemeral surface")
	tt.Frame()
	if d.IsPinned(pinned) {
		t.Fatal("the pin pill did not lift the pin")
	}
	if got := d.Active(); got != deck.TabEditor {
		t.Fatalf("deck active tab = %q after the pin was lifted, want %q", got, deck.TabEditor)
	}
}

// TestSuggestionStripOffersOpenOnlyWithASurface proves the Open button of the
// suggestion strip appears exactly when the desktop has a surface to open.
func TestSuggestionStripOffersOpenOnlyWithASurface(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierSuggestion, protocol.IntellectAreaDeck,
		"deck.open_review_diff", "review-1", protocol.PriorityNormal, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	if _, shown := model.Shell().Intellect().Suggestion(); !shown {
		t.Fatal("the review finding shows no suggestion strip")
	}
	if _, found := tt.Find("Open the suggested surface"); !found {
		t.Fatalf("the strip offers no Open button for the review diff: %q", tt.Texts())
	}
}

// TestStageHintStaysInTheHeader proves the hint of the board is drawn in the
// header, where it covers no column.
func TestStageHintStaysInTheHeader(t *testing.T) {
	model, tt, clock := newIntellectTestWindow(t)
	click(t, tt, "Task Board")
	publishIntellectDirective(t, model, tt, 1, intellectTestDirective(
		protocol.IntellectTierHint, protocol.IntellectAreaKanban,
		"kanban.show_parallel_batch", "batch-1", protocol.PriorityNormal, clock.Now()))
	clock.advance(intellect.Debounce)
	model.evaluateIntellect()
	tt.Frame()
	hint, ok := tt.Find("Stage hint")
	if !ok {
		t.Fatalf("the board shows no hint: %q", tt.Texts())
	}
	header, _ := tt.Find("Stage header")
	buttons, _ := tt.Find("Auto-follow toggle")
	if hint.W <= 0 || hint.Y < header.Y || hint.Y+hint.H > header.Y+header.H || hint.X+hint.W > buttons.X {
		t.Errorf("hint at %+v, want it inside the header %+v and left of %+v", hint, header, buttons)
	}
}
