package studio

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// catalogDrawerBodyLabel names the scroll view that holds the form of the
// drawer, the way "Settings body" names the scroll view of a page.
const catalogDrawerBodyLabel = "Catalog drawer body"

// catalogDrawerScrim is what the scrim of the drawer is called: the control
// that covers the list behind the form and takes the clicks that would reach
// it.
const catalogDrawerScrim = "Dismiss the form and return to the list"

// pressInCatalogDrawer scrolls one control of the open form into view inside
// the drawer and clicks it.
func pressInCatalogDrawer(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	reveal(t, tt, catalogDrawerBodyLabel, name)
	press(t, tt, name)
}

// typeInCatalogDrawer scrolls to a field of the open form inside the drawer
// and types into it.
func typeInCatalogDrawer(t *testing.T, tt *ui.Tester, field, text string) {
	t.Helper()
	reveal(t, tt, catalogDrawerBodyLabel, field)
	if err := tt.Focus(field); err != nil {
		t.Fatalf("focus %q: %v (texts %q)", field, err, tt.Texts())
	}
	tt.Type(text)
	tt.Frame()
}

// settingsPanelBox is the rect of the settings window: its navigation column on
// the left and the page body on the right, which shares the panel's right edge.
func settingsPanelBox(t *testing.T, tt *ui.Tester) ui.Rect {
	t.Helper()
	nav := box(t, tt, "Settings navigation")
	body := box(t, tt, "Settings body")
	return ui.Rect{X: nav.X, Y: nav.Y, W: body.X + body.W - nav.X, H: nav.H}
}

// TestCatalogDrawerHoldsTheBotFormAtTheRightEdgeOfTheSettingsWindow proves the
// form of a bot opens in a drawer of the settings window instead of inside the
// list: the drawer stands at the right edge, about 420 to 460 px wide, spans
// the window, and leaves the list it covers on screen beside it.
func TestCatalogDrawerHoldsTheBotFormAtTheRightEdgeOfTheSettingsWindow(t *testing.T) {
	stored := daemonlink.NativeBot{
		ID: "bot-1", Kind: daemonlink.BotKindNative, Name: "Triage",
		Description: "Sorts the inbox", Agent: "codex", Enabled: true,
		Status: daemonlink.BotStatusRunning,
	}
	model, tt, _ := botsPageModel(t, false, stored)
	openBotsPage(t, tt)
	pressInBotsPage(t, tt, "Edit the Triage bot")
	if !model.botsPanel().editor.open {
		t.Fatal("the edit control did not open the bot form")
	}
	tt.Frame()
	panel := settingsPanelBox(t, tt)
	drawer := box(t, tt, "Catalog drawer")
	const slack = 1.5
	if drawer.W < 420 || drawer.W > 460 {
		t.Errorf("the drawer is %.1f px wide, want between 420 and 460", drawer.W)
	}
	if got := drawer.X + drawer.W; got < panel.X+panel.W-slack || got > panel.X+panel.W+slack {
		t.Errorf("the drawer ends at %.1f, want the right edge of the settings window at %.1f", got, panel.X+panel.W)
	}
	if drawer.Y > panel.Y+slack || drawer.Y+drawer.H < panel.Y+panel.H-slack {
		t.Errorf("the drawer %+v does not span the settings window %+v", drawer, panel)
	}
	// The list stays on screen behind the drawer: the row it holds is still
	// drawn and starts to the left of the drawers edge.
	row := box(t, tt, "Bot Triage")
	if row.X >= drawer.X {
		t.Errorf("the bot row starts at %.1f, want it on screen beside the drawer at %.1f", row.X, drawer.X)
	}
	if !tt.HasText("Sorts the inbox") {
		t.Errorf("the bot row left the screen when the form opened: %q", tt.Texts())
	}
	if _, ok := tt.Find("Bot form"); !ok {
		t.Fatalf("the form is not drawn inside the drawer: %q", tt.Texts())
	}
}

// TestCatalogDrawerScrimTakesTheClicksOfTheListBehind proves the list a form
// covers cannot be changed while the form is open: a click on the list lands on
// the scrim, which cancels the form, and the row control under the drawer never
// runs.
func TestCatalogDrawerScrimTakesTheClicksOfTheListBehind(t *testing.T) {
	stored := daemonlink.NativeBot{
		ID: "bot-1", Kind: daemonlink.BotKindNative, Name: "Triage", Agent: "codex", Enabled: true,
	}
	model, tt, stub := botsPageModel(t, false, stored)
	openBotsPage(t, tt)
	pressInBotsPage(t, tt, "Edit the Triage bot")
	tt.Frame()
	row := box(t, tt, "Bot Triage")
	drawer := box(t, tt, "Catalog drawer")
	if row.X+20 >= drawer.X {
		t.Fatalf("the row %+v is not beside the drawer %+v", row, drawer)
	}
	// A click where the row shows behind the scrim closes the form and never
	// reaches the list.
	tt.ClickAt(ui.Point{X: row.X + 20, Y: row.Y + row.H/2})
	tt.Frame()
	if model.botsPanel().editor.open {
		t.Error("the scrim left the bot form open")
	}
	if _, ok := tt.Find("Catalog drawer"); ok {
		t.Error("the drawer is still on screen after the scrim cancelled the form")
	}
	for _, method := range []string{daemonlink.MethodBotUpdate, daemonlink.MethodBotCreate, daemonlink.MethodBotDelete} {
		if got := stub.asked(method); got != 0 {
			t.Errorf("%s ran %d times, want none while the form covered the list", method, got)
		}
	}
	// The switch of the row stands under the drawer, so a click on it leaves the
	// bot as the daemon holds it.
	pressInBotsPage(t, tt, "Edit the Triage bot")
	sw := box(t, tt, "Turn the Triage bot on or off")
	tt.ClickAt(sw.Center())
	tt.Frame()
	if got := stub.asked(daemonlink.MethodBotUpdate); got != 0 {
		t.Errorf("bot.update ran %d times, want none while the row is covered", got)
	}
	if got := stub.stored(); len(got) != 1 || !got[0].Enabled {
		t.Errorf("the daemon holds %+v, want the bot as the person left it", got)
	}
}

// TestCatalogDrawerScrollsTheLongMCPFormAndSaves proves the drawer holds a form
// longer than itself: the fields at its end only reach the screen by scrolling
// the drawer, and saving from there writes the whole form to the daemon.
func TestCatalogDrawerScrollsTheLongMCPFormAndSaves(t *testing.T) {
	model, tt, stub := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
		daemonlink.MethodMCPUpsert:          `{"id":"local-tools","enabled":true,"command":"npx","health":"healthy"}`,
	})
	openMCPPage(t, tt)
	pressInSettings(t, tt, "Add an MCP server")
	if !model.capabilities.mcp.open {
		t.Fatal("the add control did not open the MCP server form")
	}
	tt.Frame()
	body := box(t, tt, catalogDrawerBodyLabel)
	if save := box(t, tt, "Save the MCP server"); save.Y+save.H <= body.Y+body.H {
		t.Fatalf("the end of the MCP form %+v fits the drawer %+v without scrolling", save, body)
	}
	typeInCatalogDrawer(t, tt, "MCP server id", "local-tools")
	typeInCatalogDrawer(t, tt, "MCP server command", "npx")
	// The fields at the end of the form come back into view by scrolling the
	// drawer itself.
	typeInCatalogDrawer(t, tt, "MCP server scopes", "global, project")
	pressInCatalogDrawer(t, tt, "Save the MCP server")
	var sent daemonlink.MCPServerUpsert
	stub.sent(t, daemonlink.MethodMCPUpsert, &sent)
	if sent.ID != "local-tools" || sent.Command != "npx" {
		t.Fatalf("the upsert carried %+v, want the stdio server the form describes", sent)
	}
	if got := strings.Join(sent.Scopes, ","); got != "global,project" {
		t.Errorf("the upsert carried the scopes %q, want the ones typed at the end of the form", got)
	}
	if model.capabilities.mcp.open {
		t.Error("the form stayed open after the save")
	}
	if _, ok := tt.Find("Catalog drawer"); ok {
		t.Error("the drawer stayed on screen after the save")
	}
}

// TestCatalogDrawerClosesOnCancelAndOnTheScrim proves both ways out of the form
// work: the cancel control of the form and the scrim that covers the list.
func TestCatalogDrawerClosesOnCancelAndOnTheScrim(t *testing.T) {
	model, tt, _ := capabilityModel(t, map[string]string{
		daemonlink.MethodCapabilitySnapshot: capabilitySnapshotAnswer,
		daemonlink.MethodSkillGet:           `{"name":"release-notes","description":"Writes the release notes of a version.","layer":"canonical","content":"# Release notes"}`,
	})
	openSkillsPage(t, tt)
	pressInSettings(t, tt, "Edit the release-notes skill")
	if _, ok := tt.Find("Catalog drawer"); !ok {
		t.Fatalf("the skill form did not open in the drawer: %q", tt.Texts())
	}
	pressInCatalogDrawer(t, tt, "Cancel editing the skill")
	if model.capabilities.skill.open {
		t.Error("the cancel control left the skill form open")
	}
	if _, ok := tt.Find("Catalog drawer"); ok {
		t.Error("the drawer stayed on screen after the form was cancelled")
	}
	pressInSettings(t, tt, "Edit the release-notes skill")
	tt.Frame()
	scrim := box(t, tt, catalogDrawerScrim)
	tt.ClickAt(ui.Point{X: scrim.X + 20, Y: scrim.Y + scrim.H/2})
	tt.Frame()
	if model.capabilities.skill.open {
		t.Error("the scrim left the skill form open")
	}
	if _, ok := tt.Find("Catalog drawer"); ok {
		t.Error("the drawer stayed on screen after the scrim cancelled the form")
	}
	if !tt.HasText("release-notes") {
		t.Errorf("the catalog left the screen when the form closed: %q", tt.Texts())
	}
}

// TestCatalogDrawerShowsOnlyOnThePageItsFormBelongsTo proves the scrim keeps
// the person on the page the form belongs to while it is open, and that the
// form shows on that page alone: another settings page has no drawer and keeps
// the open form for the way back.
func TestCatalogDrawerShowsOnlyOnThePageItsFormBelongsTo(t *testing.T) {
	model, tt, _ := botsPageModel(t, false)
	openBotsPage(t, tt)
	pressInBotsPage(t, tt, "Create your first bot")
	if _, ok := tt.Find("Catalog drawer"); !ok {
		t.Fatalf("the bot form did not open in the drawer: %q", tt.Texts())
	}
	// A click on another page of the navigation lands on the scrim: the page
	// stays where it is and the form is cancelled instead.
	tt.ClickAt(box(t, tt, "Open the MCP settings page").Center())
	tt.Frame()
	if got := normalizeSettingsTab(model.settingsTab.Peek()); got != settingsTabBots {
		t.Errorf("the click reached the navigation: the settings page is %q, want %q", got, settingsTabBots)
	}
	if model.botsPanel().editor.open {
		t.Error("the scrim left the bot form open")
	}
	if _, ok := tt.Find("Catalog drawer"); ok {
		t.Error("the drawer stayed on screen after the scrim cancelled the form")
	}
	pressInBotsPage(t, tt, "Create your first bot")
	if _, ok := tt.Find("Catalog drawer"); !ok {
		t.Fatalf("the bot form did not open in the drawer: %q", tt.Texts())
	}
	model.settingsTab.Set(settingsTabMCP)
	tt.Frame()
	if _, ok := tt.Find("Catalog drawer"); ok {
		t.Error("the bot form showed on the MCP page")
	}
	if _, ok := tt.Find("Bot form"); ok {
		t.Error("the bot form was drawn outside the page it belongs to")
	}
	if !model.botsPanel().editor.open {
		t.Fatal("switching pages dropped the open bot form")
	}
	model.settingsTab.Set(settingsTabBots)
	tt.Frame()
	if _, ok := tt.Find("Catalog drawer"); !ok {
		t.Errorf("the open bot form did not come back on its page: %q", tt.Texts())
	}
}

// TestCatalogDrawerFitsANarrowSettingsWindow proves the drawer is capped on a
// narrow window: it never grows past the settings window it stands in, it still
// keeps a width a form can be written in, and the form is still saved from
// there.
func TestCatalogDrawerFitsANarrowSettingsWindow(t *testing.T) {
	model, tt := sizedWindow(t, 460, 640)
	tt.Frame()
	press(t, tt, "Settings")
	press(t, tt, "Open the Bots settings page")
	pressInSettings(t, tt, "Create a bot")
	if !model.botsPanel().editor.open {
		t.Fatal("the create control did not open the bot form on a narrow window")
	}
	tt.Frame()
	panel := settingsPanelBox(t, tt)
	drawer := box(t, tt, "Catalog drawer")
	const slack = 1.5
	if drawer.W > panel.W+slack {
		t.Errorf("the drawer is %.1f px wide in a settings window %.1f px wide", drawer.W, panel.W)
	}
	if drawer.W < panel.W*0.8-slack {
		t.Errorf("the drawer is %.1f px wide in a settings window %.1f px wide, want it to take most of the window", drawer.W, panel.W)
	}
	if drawer.X < panel.X-slack {
		t.Errorf("the drawer starts at %.1f before the settings window at %.1f", drawer.X, panel.X)
	}
	if got := drawer.X + drawer.W; got > panel.X+panel.W+slack {
		t.Errorf("the drawer ends at %.1f past the settings window at %.1f", got, panel.X+panel.W)
	}
	if _, ok := tt.Find("Bot form"); !ok {
		t.Errorf("the form is not drawn inside the narrow drawer: %q", tt.Texts())
	}
}
