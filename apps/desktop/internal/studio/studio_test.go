package studio

import (
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// fixedNow is the deterministic clock of every Studio window test.
func fixedNow() time.Time { return time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC) }

// newTestWindow mounts the Studio window over a fresh demo shell, headless.
func newTestWindow(t *testing.T) (*Model, *ui.Tester) {
	t.Helper()
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	return model, tt
}

// click clicks an element by its text or label and fails the test when it
// cannot be found.
func click(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if err := tt.Click(name); err != nil {
		t.Fatalf("Click(%q): %v (texts %q)", name, err, tt.Texts())
	}
}

// stagePoint converts a point in stage coordinates into window coordinates.
func stagePoint(t *testing.T, model *Model, tt *ui.Tester, p stage.Point) ui.Point {
	t.Helper()
	box, ok := tt.Find("Stage")
	if !ok {
		t.Fatal("stage canvas not found")
	}
	bounds := model.Shell().Stage().Bounds()
	return ui.Point{X: box.X + float32(p.X-bounds.X), Y: box.Y + float32(p.Y-bounds.Y)}
}

func TestInitialRenderShowsTheFourColumns(t *testing.T) {
	model, tt := newTestWindow(t)
	for _, want := range []string{
		"Project rail", "Bot direct messages", "HoneyComb", "WorkBee", "Notifications", "Settings",
		"Sidebar", "Hex Map", "Task Board", "studio-native-app", "workbee-release", "Scorecard", "docs-hub",
		"Usage drawer", "44%",
		"Stage", "Command palette  Cmd K",
		"Workspace deck", "Files", "Editor", "Browser", "view.go",
	} {
		if !tt.HasText(want) {
			t.Errorf("initial window is missing %q", want)
		}
	}
	if got := model.Shell().Stage().View(); got != stage.ViewHexMap {
		t.Errorf("start view = %q, want hex map", got)
	}
	for _, column := range []string{"Project rail", "Sidebar", "Stage", "Workspace deck"} {
		box, ok := tt.Find(column)
		if !ok || box.W <= 0 || box.H < DefaultWindowHeight-app.TitleBarHeight-1 {
			t.Errorf("column %q box = %+v, want a column from the title bar down", column, box)
		}
	}
	rail, _ := tt.Find("Project rail")
	if rail.W != app.RailWidth {
		t.Errorf("rail width = %v, want %d", rail.W, app.RailWidth)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
}

func TestStageViewsSwitchFromTheSidebarAndTheKeys(t *testing.T) {
	model, tt := newTestWindow(t)
	click(t, tt, "Task Board")
	if got := model.Shell().Stage().View(); got != stage.ViewKanban {
		t.Fatalf("after Task Board view = %q, want kanban", got)
	}
	click(t, tt, "studio-native-app")
	if got := model.Shell().Stage().View(); got != stage.ViewConversation {
		t.Fatalf("after session view = %q, want conversation", got)
	}
	if !tt.HasText("Message composer") {
		t.Error("conversation view shows no native composer")
	}
	click(t, tt, "Hex Map")
	if got := model.Shell().Stage().View(); got != stage.ViewHexMap {
		t.Fatalf("after Hex Map view = %q, want hex map", got)
	}
	if tt.HasText("Message composer") {
		t.Error("composer stays on the hex map")
	}
	// The focused stage takes the view digits through the shell keymap.
	if err := tt.Focus("Stage"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.Key3)
	if got := model.Shell().Stage().View(); got != stage.ViewConversation {
		t.Fatalf("after key 3 view = %q, want conversation", got)
	}
}

func TestHexTileAndBoardCardSelection(t *testing.T) {
	model, tt := newTestWindow(t)
	hex := model.Shell().Stage().HexMap()
	center := hex.Layout().Center(protocol.AxialCoord{Q: 1, R: -1})
	tt.ClickAt(stagePoint(t, model, tt, center))
	if got := hex.Selection(); got.WorkID != "rail-view" {
		t.Fatalf("hex selection = %+v, want rail-view", got)
	}
	if _, ok := hex.Card(); !ok {
		t.Error("selecting a tile shows no info card")
	}

	click(t, tt, "Task Board")
	board := model.Shell().Stage().Kanban()
	var target stage.KanbanCard
	for _, column := range board.Columns() {
		if column.Status == protocol.WorkStatusReview && len(column.Cards) > 0 {
			target = column.Cards[0]
		}
	}
	if target.Item.ID == "" {
		t.Fatal("review column has no card")
	}
	tt.ClickAt(stagePoint(t, model, tt, stage.Point{X: target.Rect.X + 20, Y: target.Rect.Y + 12}))
	if !board.Expanded(target.Item.ID) {
		t.Fatalf("card %s did not expand", target.Item.ID)
	}
}

func TestThemeSwitchRepaintsTheWindow(t *testing.T) {
	model, tt := newTestWindow(t)
	box, _ := tt.Find("Stage")
	probe := func() color.RGBA {
		img := tt.Image()
		return img.RGBAAt(int(box.X+box.W/2), int(box.Y+box.H-80))
	}
	before := probe()
	click(t, tt, "Settings")
	if !model.Shell().SettingsOpen() {
		t.Fatal("settings did not open")
	}
	click(t, tt, "Open the Appearance settings page")
	click(t, tt, "Theme Daylight Honeycomb")
	if got := model.Palette().ThemeID; got != theme.PresetDaylightHoneycombID {
		t.Fatalf("palette theme = %q, want daylight", got)
	}
	if model.Palette().Dark {
		t.Error("daylight palette is marked dark")
	}
	click(t, tt, "Close settings")
	after := probe()
	if luminance(after) <= luminance(before)+60 {
		t.Errorf("stage background did not lighten: before %v after %v", before, after)
	}
}

func luminance(c color.RGBA) int { return (int(c.R)*299 + int(c.G)*587 + int(c.B)*114) / 1000 }

func TestUsageDrawerExpands(t *testing.T) {
	model, tt := newTestWindow(t)
	if tt.HasText("Publish repository") {
		t.Fatal("collapsed drawer already shows its rows")
	}
	click(t, tt, "Toggle usage drawer")
	if !model.Shell().Usage().Expanded() {
		t.Fatal("usage drawer did not expand")
	}
	for _, want := range []string{"Publish repository", "Context", "Session", "Monthly", "Check"} {
		if !tt.HasText(want) {
			t.Errorf("expanded drawer is missing %q", want)
		}
	}
	drawer, _ := tt.Find("Usage drawer")
	if drawer.H != app.UsageDrawerHeight {
		t.Errorf("drawer height = %v, want %d", drawer.H, app.UsageDrawerHeight)
	}
	click(t, tt, "Toggle usage drawer")
	if model.Shell().Usage().Expanded() {
		t.Fatal("usage drawer did not collapse")
	}
}

func TestCommandPaletteFiltersRunsAndCloses(t *testing.T) {
	model, tt := newTestWindow(t)
	tt.Key(ui.Cmd, ui.KeyK)
	if !model.Shell().Palette().IsOpen() || !tt.HasText("Command query") {
		t.Fatal("Cmd+K did not open the palette")
	}
	if !tt.HasText("Toggle Sidebar") {
		t.Error("open palette lists no shell commands")
	}
	tt.Type("kanban")
	matches := model.Shell().Palette().Matches()
	if len(matches) == 0 || matches[0].Command.ID != "stage.kanban" {
		t.Fatalf("matches for kanban = %+v", matches)
	}
	if tt.HasText("Toggle Sidebar") {
		t.Error("filtered palette still lists unrelated commands")
	}
	tt.Key(0, ui.KeyEnter)
	if got := model.Shell().Stage().View(); got != stage.ViewKanban {
		t.Fatalf("after Enter view = %q, want kanban", got)
	}
	if model.Shell().Palette().IsOpen() || tt.HasText("Command query") {
		t.Fatal("palette stays open after running a command")
	}

	tt.Key(ui.Cmd, ui.KeyK)
	tt.Type("theme")
	tt.Key(0, ui.KeyDown)
	if model.Shell().Palette().Cursor() != 1 {
		t.Errorf("Down moved the cursor to %d, want 1", model.Shell().Palette().Cursor())
	}
	tt.Key(0, ui.KeyEscape)
	if model.Shell().Palette().IsOpen() || tt.HasText("Command query") {
		t.Fatal("Escape did not close the palette")
	}

	// A session row of the palette opens the conversation.
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Type("hivework")
	click(t, tt, "Open Session: hivework-events")
	if got := model.Shell().Sidebar().SelectedID(); got != "hivework-events" {
		t.Errorf("selected channel = %q, want hivework-events", got)
	}
}

func TestBotModeShowsTheBotInbox(t *testing.T) {
	model, tt := newTestWindow(t)
	click(t, tt, "Bot direct messages")
	if model.Shell().Rail().Mode() != rail.ModeBotDM {
		t.Fatal("rail did not switch to bot mode")
	}
	for _, want := range []string{"Direct Messages", "Dorothy", "OpenKodo", "Search bots"} {
		if !tt.HasText(want) {
			t.Errorf("bot sidebar is missing %q", want)
		}
	}
	if tt.HasText("studio-native-app") {
		t.Error("bot sidebar still lists project sessions")
	}
	// Until a bot is open there is nobody to write to.
	if _, ok := tt.Find("Conversation composer"); ok {
		t.Error("the bot inbox takes a message with no bot open")
	}
	if !tt.HasText("Messages of the Discord and Telegram bots you connect") {
		t.Errorf("the bot inbox does not say what it is for: %q", tt.Texts())
	}
	if err := tt.Focus("Search bots"); err != nil {
		t.Fatalf("Focus(Search bots): %v", err)
	}
	tt.Type("kodo")
	if tt.HasText("Dorothy") || !tt.HasText("OpenKodo") {
		t.Errorf("search kodo shows %q", tt.Texts())
	}
	click(t, tt, "OpenKodo")
	if got := model.Shell().Stage().View(); got != stage.ViewConversation {
		t.Errorf("bot row opened view %q, want conversation", got)
	}
	if _, ok := tt.Find("Conversation composer"); !ok {
		t.Error("the conversation of a bot has no composer")
	}
	click(t, tt, "HoneyComb")
	if model.Shell().Rail().Mode() != rail.ModeProject || !tt.HasText("Task Board") {
		t.Error("project slot did not bring the project sidebar back")
	}
}

func TestDeckTabsFilesAndDiff(t *testing.T) {
	model, tt := newTestWindow(t)
	click(t, tt, "palette.go")
	if preview, ok := model.Shell().Deck().InlinePreview(); !ok || !strings.HasSuffix(preview.Path, "palette.go") {
		t.Fatalf("inline preview = %+v, %v", preview, ok)
	}
	click(t, tt, "Editor")
	if model.Shell().Deck().Active() != deck.TabEditor {
		t.Fatal("editor tab did not activate")
	}
	click(t, tt, "Diff")
	if model.Shell().Deck().Editor().Mode() != deck.EditorModeDiff || !tt.HasText("Diff viewer") {
		t.Fatal("diff mode did not show the diff viewer")
	}
	layout := model.Shell().Deck().Editor().DiffLayout()
	click(t, tt, "Toggle diff layout")
	if got := model.Shell().Deck().Editor().DiffLayout(); got == layout {
		t.Errorf("diff layout stayed %q", got)
	}
	click(t, tt, "Open a surface")
	click(t, tt, "Terminal")
	if model.Shell().Deck().Active() != deck.TabTerminal {
		t.Error("surface menu did not open the terminal tab")
	}
	click(t, tt, "Deck")
	if !model.Shell().Deck().Collapsed() {
		t.Fatal("deck did not collapse")
	}
	if box, ok := tt.Find("Stage"); !ok || box.W < DefaultWindowWidth-app.RailWidth-app.SidebarWidth-2 {
		t.Errorf("stage did not take the deck's room: %+v", box)
	}
}

func TestComposerSendsIntoTheTranscript(t *testing.T) {
	model, tt := newTestWindow(t)
	click(t, tt, "studio-native-app")
	before := len(model.Shell().Stage().Conversation().Entries())
	if err := tt.Focus("Message composer"); err != nil {
		t.Fatalf("Focus(Message composer): %v", err)
	}
	tt.Type("ship the window")
	if got := model.Shell().Stage().Conversation().Composer().Draft; got != "ship the window" {
		t.Fatalf("draft = %q", got)
	}
	tt.Key(0, ui.KeyEnter)
	entries := model.Shell().Stage().Conversation().Entries()
	// The demo workspace answers the message it was given, so one send adds the
	// prompt and the answer to it.
	if len(entries) != before+2 {
		t.Fatalf("entries = %d, want %d", len(entries), before+2)
	}
	if model.Shell().Stage().Conversation().Composer().Draft != "" {
		t.Error("draft not cleared after send")
	}
}

func TestNotificationsAcknowledgeFromTheBell(t *testing.T) {
	model, tt := newTestWindow(t)
	if model.Shell().Notifications().Unread() != 3 {
		t.Fatalf("demo unread = %d, want 3", model.Shell().Notifications().Unread())
	}
	click(t, tt, "Notifications")
	if !tt.HasText("Notification center") {
		t.Fatal("bell did not open the notification center")
	}
	click(t, tt, "Mark all read")
	if model.Shell().Notifications().Unread() != 0 {
		t.Errorf("unread after mark all = %d", model.Shell().Notifications().Unread())
	}
	click(t, tt, "Close notifications")
	if tt.HasText("Notification center") {
		t.Error("notification center stays open")
	}
}

func TestParseColor(t *testing.T) {
	for _, tc := range []struct {
		in string
		ok bool
	}{
		{"#E5A93B", true}, {"#abc", true}, {"rgba(210,200,240,0.06)", true}, {"rgb(1, 2, 3)", true},
		{"", false}, {"blue", false}, {"rgba(300,0,0,1)", false}, {"rgba(1,2,3,2)", false}, {"rgba(1,2)", false},
	} {
		if _, ok := parseColor(tc.in); ok != tc.ok {
			t.Errorf("parseColor(%q) ok = %v, want %v", tc.in, ok, tc.ok)
		}
	}
}

func TestEditorThemeFollowsTokenRules(t *testing.T) {
	model, _ := newTestWindow(t)
	pal := model.Palette()
	rules := []protocol.TokenColorRule{{Name: "kw", Scope: []string{"keyword"}, Foreground: "#112233", FontStyle: "bold"}}
	th := pal.EditorTheme(pal.UITheme(), rules)
	want, _ := parseColor("#112233")
	if got := th.Tokens[editor.TokenKeyword]; got.Color != want || !got.Bold {
		t.Errorf("keyword style = %+v, want %v bold", got, want)
	}
}
