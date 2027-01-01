package studio

import (
	"math"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// openAppearanceSettings walks the settings navigation to the Appearance page.
func openAppearanceSettings(t *testing.T, tt *ui.Tester) {
	t.Helper()
	press(t, tt, "Settings")
	press(t, tt, "Open the Appearance settings page")
	for range 2 {
		tt.Frame()
	}
}

// fieldText is what the field labeled label shows now.
func fieldText(t *testing.T, tt *ui.Tester, label string) string {
	t.Helper()
	info, ok := tt.AccessNamed(label)
	if !ok {
		t.Fatalf("no field labeled %q (texts %q)", label, tt.Texts())
	}
	return info.Value
}

// zoomFieldText is what the zoom field of the settings panel shows.
func zoomFieldText(t *testing.T, tt *ui.Tester) string {
	t.Helper()
	return fieldText(t, tt, "Interface zoom percent")
}

// typeInField clears the field labeled label and types text into it, as a
// person would before pressing Enter or leaving the field.
func typeInField(t *testing.T, tt *ui.Tester, label, text string) {
	t.Helper()
	reveal(t, tt, "Settings body", label)
	if err := tt.Focus(label); err != nil {
		t.Fatalf("focus %q: %v (texts %q)", label, err, tt.Texts())
	}
	for range len(fieldText(t, tt, label)) {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Type(text)
	tt.Frame()
}

// installedTestFamilies is the list of families the font menus offer while a
// test runs, in place of the ones the machine has.
func installedTestFamilies(t *testing.T) {
	t.Helper()
	held := systemFontFamilies
	systemFontFamilies = func() []ui.FontFamily {
		return []ui.FontFamily{
			{Name: "Helvetica Neue", Registered: true},
			{Name: "Menlo", Monospaced: true, Registered: true},
			{Name: "Inter", Registered: true},
			{Name: "JetBrains Mono", Monospaced: true},
		}
	}
	t.Cleanup(func() { systemFontFamilies = held })
}

// TestZoomStepperStepsTypesAndFollowsTheShortcut proves the zoom is a
// "− value +" control: the buttons step by ten points, a percentage typed in is
// taken on Enter, anything else writes nothing, and the field follows a zoom
// the keyboard shortcut set.
func TestZoomStepperStepsTypesAndFollowsTheShortcut(t *testing.T) {
	model, tt := newTestWindow(t)
	openAppearanceSettings(t, tt)
	const field = "Interface zoom percent"
	if got := fieldText(t, tt, field); got != "100" {
		t.Fatalf("the zoom field shows %q, want 100", got)
	}
	press(t, tt, "Zoom in")
	if got := fieldText(t, tt, field); got != "110" {
		t.Errorf("after Zoom in the field shows %q, want 110", got)
	}
	if zoom := model.Shell().Zoom(); math.Abs(zoom-1.1) > 0.001 {
		t.Errorf("zoom after one step = %v, want 1.1", zoom)
	}
	press(t, tt, "Zoom out")
	if got := fieldText(t, tt, field); got != "100" {
		t.Errorf("after Zoom out the field shows %q, want 100", got)
	}

	typeInField(t, tt, field, "125")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if zoom := model.Shell().Zoom(); math.Abs(zoom-1.25) > 0.001 {
		t.Fatalf("zoom after typing 125 = %v, want 1.25", zoom)
	}
	if got := fieldText(t, tt, field); got != "125" {
		t.Errorf("the zoom field shows %q, want 125", got)
	}

	for _, typed := range []string{"200", "50", "0", "-", "1 5", "abc", "12.5", ""} {
		typeInField(t, tt, field, typed)
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if zoom := model.Shell().Zoom(); math.Abs(zoom-1.25) > 0.001 {
			t.Fatalf("typing %q changed the zoom to %v, want it kept at 1.25", typed, zoom)
		}
		if got := fieldText(t, tt, field); got != "125" {
			t.Errorf("after typing %q the field shows %q, want the zoom in use, 125", typed, got)
		}
	}

	// The shortcut the interface offers reaches the same zoom, and the field
	// shows where it went.
	if err := tt.Focus("Settings body"); err != nil {
		tt.Key(0, ui.KeyEscape)
	}
	tt.Key(ui.Cmd, ui.KeyEqual)
	tt.Frame()
	if zoom := model.Shell().Zoom(); math.Abs(zoom-1.35) > 0.001 {
		t.Fatalf("zoom after the zoom in shortcut = %v, want 1.35", zoom)
	}
	if got := fieldText(t, tt, field); got != "135" {
		t.Errorf("the zoom field shows %q after the shortcut, want 135", got)
	}

	press(t, tt, "Reset the interface zoom")
	if zoom := model.Shell().Zoom(); math.Abs(zoom-1) > 0.001 {
		t.Errorf("zoom after the reset = %v, want 1", zoom)
	}
	if got := fieldText(t, tt, field); got != "100" {
		t.Errorf("after the reset the field shows %q, want 100", got)
	}
}

// TestFontSizeStepperTakesTypedAndSteppedPoints proves the three text roles
// keep their own range: a size typed in is taken when the field is left, one
// outside the range writes nothing, and the buttons step by a point and stop at
// the ends of the range.
func TestFontSizeStepperTakesTypedAndSteppedPoints(t *testing.T) {
	model, tt := newTestWindow(t)
	openAppearanceSettings(t, tt)
	press(t, tt, "Settings section Typography")
	const uiField = "Interface text font size in points"
	if got := fieldText(t, tt, uiField); got != "13" {
		t.Fatalf("the interface text size field shows %q, want 13", got)
	}

	// Leaving the field commits what was typed into it.
	typeInField(t, tt, uiField, "15")
	if err := tt.Focus("Code and diff font size in points"); err != nil {
		t.Fatalf("focus the zoom field: %v", err)
	}
	tt.Frame()
	if got := model.appearance().UIFontSize; got != 15 {
		t.Errorf("interface text size after leaving the field = %d, want 15", got)
	}

	press(t, tt, "Larger Interface text font")
	if got := model.appearance().UIFontSize; got != 16 {
		t.Errorf("interface text size after Larger = %d, want 16", got)
	}
	if got := fieldText(t, tt, uiField); got != "16" {
		t.Errorf("the interface text size field shows %q, want 16", got)
	}
	press(t, tt, "Smaller Interface text font")
	if got := model.appearance().UIFontSize; got != 15 {
		t.Errorf("interface text size after Smaller = %d, want 15", got)
	}

	// 20 pt is the largest the interface text takes, and anything outside the
	// range writes nothing.
	for _, typed := range []string{"21", "10", "999", "wide"} {
		typeInField(t, tt, uiField, typed)
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if got := model.appearance().UIFontSize; got != 15 {
			t.Fatalf("typing %q set the interface text size to %d, want it kept at 15", typed, got)
		}
		if got := fieldText(t, tt, uiField); got != "15" {
			t.Errorf("after typing %q the field shows %q, want 15", typed, got)
		}
	}
	typeInField(t, tt, uiField, "20")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := model.appearance().UIFontSize; got != app.MaxUIFontSize {
		t.Fatalf("interface text size = %d, want the largest, %d", got, app.MaxUIFontSize)
	}
	press(t, tt, "Larger Interface text font")
	if got := model.appearance().UIFontSize; got != app.MaxUIFontSize {
		t.Errorf("Larger past the top set the interface text size to %d, want %d", got, app.MaxUIFontSize)
	}

	// The code and terminal roles keep their own range: 24 pt is theirs.
	for _, role := range []string{"Code and diff", "Terminal"} {
		field := role + " font size in points"
		typeInField(t, tt, field, "24")
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		fonts := model.appearance()
		got := fonts.CodeFontSize
		if role == "Terminal" {
			got = fonts.TerminalFontSize
		}
		if got != app.MaxCodeFontSize {
			t.Errorf("%s size = %d, want 24", role, got)
		}
		if got := fieldText(t, tt, field); got != "24" {
			t.Errorf("the %s size field shows %q, want 24", role, got)
		}
	}
}

// TestFontFamiliesOfferMonospacedFirstAndFilterBySearch proves the families a
// font menu offers: those the system reports, filtered by the search, and the
// fixed-column ones first for the code and terminal roles.
func TestFontFamiliesOfferMonospacedFirstAndFilterBySearch(t *testing.T) {
	installedTestFamilies(t)
	if got := fontChoices(app.FontRoleUI, ""); !slices.Equal(got, []string{"Inter", "system-ui", "Helvetica Neue", "Menlo", "JetBrains Mono"}) {
		t.Errorf("families for the interface text = %q, want bundled and system-ui first", got)
	}
	if got := fontChoices(app.FontRoleCode, ""); !slices.Equal(got, []string{"Fira Code", "monospace", "Menlo", "JetBrains Mono", "Helvetica Neue", "Inter"}) {
		t.Errorf("families for the code = %q, want bundled, monospace, then monospaced ones first", got)
	}
	if got := fontChoices(app.FontRoleUI, " MeN "); !slices.Equal(got, []string{"Menlo"}) {
		t.Errorf("families matching %q = %q, want only Menlo", " MeN ", got)
	}
	if got := fontChoices(app.FontRoleTerminal, "mono"); !slices.Equal(got, []string{"monospace", "JetBrains Mono"}) {
		t.Errorf("terminal families matching mono = %q, want monospace then JetBrains Mono", got)
	}
	if got := fontChoices(app.FontRoleUI, "no such family"); len(got) != 0 {
		t.Errorf("families matching nothing = %q, want none", got)
	}
}

// TestFontFamilyMenuFiltersAndAppliesTheFamilyPressed proves a font family is
// picked from the installed ones the search leaves: the menu shows what the
// search matches and nothing else, pressing a family sets it for the role, and
// unmatched searches cannot overwrite a saved family.
func TestFontFamilyMenuFiltersAndAppliesTheFamilyPressed(t *testing.T) {
	installedTestFamilies(t)
	model, tt := newTestWindow(t)
	openAppearanceSettings(t, tt)
	press(t, tt, "Settings section Typography")
	const search = "Search Interface text fonts"
	press(t, tt, "Choose "+search)
	reveal(t, tt, "Settings body", search)
	if err := tt.Focus(search); err != nil {
		t.Fatalf("focus %q: %v (texts %q)", search, err, tt.Texts())
	}
	tt.Type("men")
	tt.Frame()
	if !tt.HasText("Menlo") {
		t.Errorf("the menu does not offer the family the search named: %q", tt.Texts())
	}
	if _, ok := tt.Find("Select Inter"); ok {
		t.Errorf("the menu offers families the search left out: %q", tt.Texts())
	}

	press(t, tt, "Select Menlo")
	if got := model.appearance().UIFontFamily; got != "Menlo" {
		t.Fatalf("interface text family = %q, want Menlo", got)
	}
	if got := model.uiFontFamily(); got != "Menlo" {
		t.Errorf("the interface draws in %q, want Menlo", got)
	}
	if _, ok := tt.Find(search); ok {
		t.Error("menu stayed open after selection")
	}
	const codeSearch = "Search Code and diff fonts"
	reveal(t, tt, "Settings body", "Choose "+codeSearch)
	press(t, tt, "Choose "+codeSearch)
	reveal(t, tt, "Settings body", codeSearch)
	if err := tt.Focus(codeSearch); err != nil {
		t.Fatalf("focus %q: %v", codeSearch, err)
	}
	tt.Type("Melno Mono")
	tt.Frame()
	if !hasTextWith(tt, "No installed font matches") {
		t.Errorf("the menu says nothing about a search that matched none: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := model.appearance().CodeFontFamily; got != app.DefaultCodeFontFamily {
		t.Errorf("code family = %q, a query must not change the font", got)
	}
	// Close the menu before clicking other controls.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	// One-click revert to system default and back to bundled default.
	reveal(t, tt, "Settings body", "Use system default for Interface text")
	press(t, tt, "Use system default for Interface text")
	if got := model.appearance().UIFontFamily; got != systemUIFallback {
		t.Errorf("after system default button, ui family = %q, want %q", got, systemUIFallback)
	}
	reveal(t, tt, "Settings body", "Reset Interface text font to Inter")
	press(t, tt, "Reset Interface text font to Inter")
	if got := model.appearance().UIFontFamily; got != app.DefaultUIFontFamily {
		t.Errorf("after reset button, ui family = %q, want %q", got, app.DefaultUIFontFamily)
	}
	// Programming ligatures switch toggles code ligatures.
	reveal(t, tt, "Settings body", "Toggle code ligatures")
	press(t, tt, "Toggle code ligatures")
	if model.appearance().CodeLigatures {
		t.Error("code ligatures stayed on after toggling switch")
	}
}

// TestFontFamilyMenuFallsBackToTypedNamesWithoutASystemList proves a system
// that reports no family keeps the field the settings always had: the name is
// typed and applied, and no menu of families is drawn.
func TestFontFamilyMenuFallsBackToTypedNamesWithoutASystemList(t *testing.T) {
	held := systemFontFamilies
	systemFontFamilies = func() []ui.FontFamily { return nil }
	t.Cleanup(func() { systemFontFamilies = held })
	model, tt := newTestWindow(t)
	openAppearanceSettings(t, tt)
	press(t, tt, "Settings section Typography")
	if _, ok := tt.Find("Search Interface text fonts"); ok {
		t.Error("the page drew a menu of families a system that lists none cannot fill")
	}
	const field = "Custom Interface text family"
	reveal(t, tt, "Settings body", field)
	if err := tt.Focus(field); err != nil {
		t.Fatalf("focus %q: %v (texts %q)", field, err, tt.Texts())
	}
	tt.Type("Charter")
	tt.Frame()
	press(t, tt, "Apply the custom Interface text family")
	if got := model.appearance().UIFontFamily; got != "Charter" {
		t.Errorf("interface text family = %q, want Charter", got)
	}
}

// TestBotAgentPickerOffersTheAgentsTheDaemonReported proves a bot's agent is
// picked from the agents this computer reported, the installed ones first, and
// that an agent the daemon never listed can still be typed in and saved.
func TestBotAgentPickerOffersTheAgentsTheDaemonReported(t *testing.T) {
	model, tt, stub := botsPageModel(t, false)
	model.registry.agents.Set([]daemonlink.ACPAgent{
		{ID: "opencode"},
		{ID: "claude", Installed: true},
		{ID: "codex", Installed: true},
	})
	openBotsPage(t, tt)
	pressInBotsPage(t, tt, "Create a bot")
	state := model.botsPanel()
	if !state.editor.open {
		t.Fatal("the create control did not open the bot form")
	}
	if got := model.botAgentOptions(""); !slices.Equal(got, []string{"claude", "codex", "opencode"}) {
		t.Errorf("agents offered = %q, want the installed ones first", got)
	}
	if got := model.botAgentOptions("codex"); !slices.Equal(got, []string{"codex"}) {
		t.Errorf("agents matching codex = %q, want only codex", got)
	}

	typeInCatalogDrawer(t, tt, "Bot name", "Inbox triage")
	pressInCatalogDrawer(t, tt, "Choose Bot agent")
	typeInCatalogDrawer(t, tt, "Bot agent", "cl")
	if !tt.HasText("claude") {
		t.Errorf("the form does not offer the agent the search named: %q", tt.Texts())
	}
	if _, ok := tt.Find("Select opencode"); ok {
		t.Errorf("the form offers an agent the search left out: %q", tt.Texts())
	}
	pressInCatalogDrawer(t, tt, "Select claude")
	if got := state.editor.agent.Peek(); got != "claude" {
		t.Fatalf("the form holds the agent %q, want claude", got)
	}
	pressInCatalogDrawer(t, tt, "Save the bot")
	var create daemonlink.BotCreate
	stub.sent(t, daemonlink.MethodBotCreate, &create)
	if create.Agent != "claude" {
		t.Errorf("bot.create agent = %q, want claude", create.Agent)
	}

	// Without a registry the original free-text field remains available.
	model.registry.agents.Set(nil)
	pressInBotsPage(t, tt, "Create a bot")
	typeInCatalogDrawer(t, tt, "Bot name", "Nightly sweep")
	typeInCatalogDrawer(t, tt, "Bot agent", "my-own-agent")
	pressInCatalogDrawer(t, tt, "Save the bot")
	var second daemonlink.BotCreate
	stub.sent(t, daemonlink.MethodBotCreate, &second)
	if second.Agent != "my-own-agent" {
		t.Errorf("bot.create agent = %q, want the id that was typed", second.Agent)
	}
}
