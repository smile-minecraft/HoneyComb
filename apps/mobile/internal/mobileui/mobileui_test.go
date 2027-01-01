package mobileui

import (
	"context"
	"errors"
	"image/color"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/session"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

func TestNewModelRequiresController(t *testing.T) {
	if _, err := NewModel(nil, Options{}); err != ErrNoController {
		t.Fatalf("NewModel(nil) = %v, want ErrNoController", err)
	}
}

func TestTabBarSwitchesThroughController(t *testing.T) {
	h := newHarness(t)
	if got := h.ctl.ActiveTab(); got != app.TabBots {
		t.Fatalf("first tab = %s, want bots", got)
	}
	h.wantText("No bots yet")
	h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	h.apply(app.KindUsageUpdated, testUsageSnapshot())

	h.selectTab(app.TabHive)
	h.wantText("Companion rollout")
	h.wantNoText("No bots yet")

	h.selectTab(app.TabAgent)
	h.wantText(AgentEmptyTitle)
	h.wantText(AgentEmptyDetail)

	h.selectTab(app.TabUsage)
	h.wantText("Claude Max")

	// Tapping the leftmost Sidebar slot opens the slide-out sidebar drawer.
	h.openDrawer()
	h.wantText("No bots yet")
	h.model.CloseDrawer()
	h.tt.Advance(time.Second)

	// A programmatic switch goes through the controller too.
	if err := h.model.SelectTab(app.TabBots); err != nil {
		t.Fatalf("SelectTab bots: %v", err)
	}
	h.tt.Frame()
	h.wantText("No bots yet")
	if err := h.model.SelectTab(app.TabUsage); err != nil {
		t.Fatalf("SelectTab: %v", err)
	}
	h.tt.Frame()
	h.wantText("Quotas")
	h.wantNoText("Kill switch")
	if err := h.model.SelectTab(app.Tab("settings")); err == nil {
		t.Fatal("SelectTab accepted an unknown tab")
	}
	if u := h.tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
}

func TestTabBarShowsControllerBadges(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	h.selectAgent("session-core", testSessionState("session-core"))
	items := h.ctl.TabItems()
	if items[2].Badge != 1 {
		t.Fatalf("agent badge = %d, want 1", items[2].Badge)
	}
	h.wantText("1")
	h.selectTab(app.TabAgent)
	h.afterAnswer = func(req app.AnswerRequest) {
		state := testSessionState("session-core")
		state.Permissions = nil
		state.Status = client.SessionStatusRunning
		if err := h.ctl.Agent().SetState(state); err != nil {
			h.t.Errorf("SetState: %v", err)
		}
		h.model.Changed()
	}
	h.click("Answer Run the test suite? with Allow this time")
	if got := h.ctl.TabItems()[2].Badge; got != 0 {
		t.Fatalf("agent badge after answering = %d, want 0", got)
	}
	if h.tt.HasExactText("1") {
		t.Fatalf("tab bar badge did not drop; texts %q", h.tt.Texts())
	}
}

func TestBotsListSelectsThroughController(t *testing.T) {
	h := newHarness(t)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	h.apply(app.KindBadgeUpdated, testBadge())
	h.wantText("Core Lead")
	h.wantText("Review Buddy")
	h.wantNoText("Unread 7")
	h.wantText("7")
	h.click("Bot Review Buddy")
	selected, ok := h.ctl.Bots().Selected()
	if !ok || selected.ID != "bot-custom-review" {
		t.Fatalf("selected bot = %+v, %v", selected, ok)
	}
}

func TestAgentTabListsSessionsAndSelects(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	h.selectTab(app.TabAgent)
	h.wantText(AgentNoSelectionHint)
	h.click("Open sidebar")
	h.wantText("Core refactor")
	h.wantText("Docs pass")
	h.wantText("opencode / Running")

	h.afterSelect = func(id string) {
		if err := h.ctl.Agent().SelectSession(id); err != nil {
			t.Errorf("SelectSession %s: %v", id, err)
			return
		}
		h.ctl.Agent().SetMessages(id, testSessionMessages(id))
		if err := h.ctl.Agent().SetState(testSessionState(id)); err != nil {
			t.Errorf("SetState %s: %v", id, err)
		}
	}
	h.click("Session Core refactor")
	if len(h.selected) != 1 || h.selected[0] != "session-core" {
		t.Fatalf("host received select %q, want session-core", h.selected)
	}
	h.wantNoText(AgentNoSelectionHint)
	h.wantText("OpenCode")
	h.wantText("I will start with the tab bar.")
	h.wantText("Run the mobile tests please.")
	h.wantText("The mobile suite is green.")
	h.wantNoText("Operator")
	if _, ok := h.tt.Find("Sent message msg-user"); !ok {
		t.Fatal("outgoing bubble missing")
	}
}

func TestAgentQuestionAnswerSendsChoiceIDs(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)
	h.wantText("Run the test suite?")
	h.wantText("The agent wants to run go test in the workspace.")
	h.wantText("Once")
	h.wantText("This session")
	h.wantText("Allow this time")
	h.wantText("Allow for this session")
	h.wantText("No thanks")
	// The phone renders the agent's own choices; it invents no approve or
	// reject of its own.
	if _, ok := h.tt.Find("Approve"); ok {
		t.Fatal("question card shows an invented Approve control")
	}
	if _, ok := h.tt.Find("Reject"); ok {
		t.Fatal("question card shows an invented Reject control")
	}
	h.click("Answer Run the test suite? with Allow for this session")
	want := app.AnswerRequest{
		SessionID:    "session-core",
		PermissionID: "perm-run-tests",
		ChoiceID:     "choice-allow-session",
	}
	if len(h.answered) != 1 || h.answered[0] != want {
		t.Fatalf("host received answers %+v, want [%+v]", h.answered, want)
	}
}

func TestAgentStopButtonOnlyWorksWhileRunning(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	running := testSessionState("session-core")
	running.Status = client.SessionStatusRunning
	running.Permissions = nil
	h.selectAgent("session-core", running)
	h.selectTab(app.TabAgent)

	if _, ok := h.tt.Find(AgentStopActionLabel); !ok {
		t.Fatalf("running agent shows no stop button; texts %q", h.tt.Texts())
	}
	h.afterStop = func(req app.StopRequest) {
		idle := running
		idle.Status = client.SessionStatusIdle
		if err := h.ctl.Agent().SetState(idle); err != nil {
			h.t.Errorf("SetState: %v", err)
		}
		h.model.Changed()
	}
	h.click(AgentStopActionLabel)
	want := app.StopRequest{SessionID: "session-core"}
	if len(h.stopped) != 1 || h.stopped[0] != want {
		t.Fatalf("host received stops %+v, want [%+v]", h.stopped, want)
	}
	// Once the agent rests the inline composer stop control hides itself so the
	// phone composer stays clean and cannot send another stop.
	if _, ok := h.tt.Find(AgentStopActionLabel); ok {
		t.Fatalf("idle phone session still renders stop button; texts %q", h.tt.Texts())
	}
}

func TestAgentShowsErrorsAndFriendlyNotices(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	failed := testSessionState("session-core")
	failed.Status = client.SessionStatusFailed
	failed.Permissions = nil
	failed.Error = "the agent process exited"
	h.selectAgent("session-core", failed)
	h.selectTab(app.TabAgent)
	h.wantText("the agent process exited")

	// An answer the agent is no longer waiting on shows its own line.
	h.ctl.Agent().SetState(func() client.SessionState {
		state := testSessionState("session-core")
		return state
	}())
	h.model.Changed()
	h.tt.Frame()
	h.answerErr = app.ErrNoQuestion
	h.click("Answer Run the test suite? with Allow this time")
	h.wantText(AgentNoQuestionNotice)

	// A stop failure keeps the internal error text off the screen.
	running := testSessionState("session-core")
	running.Status = client.SessionStatusRunning
	running.Permissions = nil
	if err := h.ctl.Agent().SetState(running); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	h.model.Changed()
	h.tt.Frame()
	h.stopErr = errors.New("dial tcp 10.0.0.1:7727: connection refused")
	h.click(AgentStopActionLabel)
	h.wantText(AgentStopFailedNotice)
	h.wantNoText("dial tcp 10.0.0.1:7727: connection refused")

	// A session that could not be opened says so without the host error.
	h.selectErr = errors.New("rpc error 503: broker unavailable")
	h.openDrawer()
	h.click("Session Docs pass")
	h.wantText(AgentSelectFailedNotice)
	h.wantNoText("rpc error 503: broker unavailable")
}

func TestKillSwitchConfirmAndCancel(t *testing.T) {
	h := newHarness(t)
	h.model.SetLink(LinkState{Online: true})
	h.tt.Frame()
	kill := h.ctl.Usage().KillSwitch()

	h.openSettings()
	h.click(app.KillSwitchLabelIdle)
	if kill.State() != app.KillSwitchArmed {
		t.Fatalf("state after first tap = %s, want armed", kill.State())
	}
	h.wantText(KillSwitchArmedPrompt)
	if h.halts != 0 {
		t.Fatal("arming the switch halted the fleet")
	}

	h.click("Cancel halt")
	if kill.State() != app.KillSwitchIdle {
		t.Fatalf("state after cancel = %s, want idle", kill.State())
	}
	h.wantNoText(KillSwitchArmedPrompt)

	h.openSettings()
	h.wantText(app.KillSwitchLabelIdle)
	h.click(app.KillSwitchLabelIdle)
	h.click(app.KillSwitchLabelArmed)
	if kill.State() != app.KillSwitchEngaged {
		t.Fatalf("state after confirm = %s, want engaged", kill.State())
	}
	if h.halts != 1 {
		t.Fatalf("OnHalt calls = %d, want 1", h.halts)
	}
	h.wantText(app.KillSwitchLabelEngaged)

	h.click(KillSwitchResumeLabel)
	if kill.State() != app.KillSwitchIdle {
		t.Fatalf("state after resume = %s, want idle", kill.State())
	}
	if h.resumes != 1 {
		t.Fatalf("OnResume calls = %d, want 1", h.resumes)
	}
	h.openSettings()
	h.wantText(app.KillSwitchLabelIdle)
}

func TestKillSwitchDisarmsAfterConfirmWindow(t *testing.T) {
	h := newHarness(t)
	h.model.SetLink(LinkState{Online: true})
	h.tt.Frame()
	h.openSettings()
	h.click(app.KillSwitchLabelIdle)
	h.wantText(KillSwitchArmedPrompt)

	h.clock.Advance(app.KillSwitchConfirmWindow + time.Second)
	h.tt.Advance(app.KillSwitchConfirmWindow + time.Second)
	if state := h.ctl.Usage().KillSwitch().State(); state != app.KillSwitchIdle {
		t.Fatalf("state after the window = %s, want idle", state)
	}
	h.wantNoText(KillSwitchArmedPrompt)
	h.openSettings()
	h.wantText(app.KillSwitchLabelIdle)
	if h.halts != 0 {
		t.Fatal("an expired arm halted the fleet")
	}
}

func TestUsageShowsMeters(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindUsageUpdated, testUsageSnapshot())
	h.selectTab(app.TabUsage)
	for _, text := range []string{
		"Claude Max",
		"anthropic",
		"5-hour",
		"58% left",
		"Codex Pro",
		"Daily",
		"12% left",
		"88 of 100, ahead of pace",
		"resets Apr 5 09:07 UTC",
	} {
		h.wantText(text)
	}
	h.wantNoText("Kill switch")
	h.wantNoText("Accent colour")
	h.wantNoText("120K of 200K tokens")
	// A new snapshot replaces the quota meters.
	next := testUsageSnapshot()
	next.Quotas[0].Used = 65
	next.Quotas[0].Percent = 65
	h.apply(app.KindUsageUpdated, next)
	h.wantText("35% left")
}

// hiveRoomPoint is the canvas point at the centre of one room of the map, as
// the canvas paints it: the same fit the view uses to centre the projection.
func hiveRoomPoint(layout app.HiveLayout, workID string, scale float32, origin ui.Point) ui.Point {
	for _, tile := range layout.Tiles {
		if tile.WorkID == workID {
			return ui.Point{
				X: origin.X + float32(tile.Center.X)*scale,
				Y: origin.Y + float32(tile.Center.Y)*scale,
			}
		}
	}
	return ui.Point{}
}

func TestHiveSelectsBeesByListAndMap(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	h.selectTab(app.TabHive)
	h.wantText("Tap a task for details.")

	// The phone stage is the map alone: a tap on a room raises the compact
	// info bar from the bottom of the screen.
	layout := h.ctl.Hive().Layout()
	canvas, ok := h.tt.Find("Hive map")
	if !ok {
		t.Fatalf("hive map not found; texts %q", h.tt.Texts())
	}
	scale, origin := hiveMapFit(canvas, layout)
	h.tt.ClickAt(hiveRoomPoint(layout, "task-api", scale, origin))
	h.tt.Frame()
	bee, ok := h.ctl.Hive().Selected()
	if !ok || bee.RunID != "run-api" {
		t.Fatalf("map tap selected %+v, %v", bee, ok)
	}
	h.wantText("Bee run-api")
	h.wantText("running the test suite")
	h.wantText("3m 07s")
	h.wantText("feat/task-api")

	h.click("Close bee card")
	if _, ok := h.ctl.Hive().Selected(); ok {
		t.Fatal("closing the card left a bee selected")
	}
	h.wantText("Tap a task for details.")

	// A second tap lands on the other running room.
	canvas, ok = h.tt.Find("Hive map")
	if !ok {
		t.Fatalf("hive map not found; texts %q", h.tt.Texts())
	}
	scale, origin = hiveMapFit(canvas, layout)
	h.tt.ClickAt(hiveRoomPoint(layout, "task-ui", scale, origin))
	h.tt.Frame()
	bee, ok = h.ctl.Hive().Selected()
	if !ok || bee.RunID != "run-ui" {
		t.Fatalf("map tap selected %+v, %v", bee, ok)
	}
	h.wantText("Bee run-ui")
	h.click("Close bee card")

	// The tablet opens the same card directly from the full-bleed map.
	h.tt.Resize(1024, 768)
	h.tt.Frame()
	canvas, ok = h.tt.Find("Hive map")
	if !ok {
		t.Fatalf("tablet hive map not found; texts %q", h.tt.Texts())
	}
	scale, origin = hiveMapFit(canvas, layout)
	h.tt.ClickAt(hiveRoomPoint(layout, "task-api", scale, origin))
	h.tt.Frame()
	bee, ok = h.ctl.Hive().Selected()
	if !ok || bee.RunID != "run-api" {
		t.Fatalf("tablet map tap selected %+v, %v", bee, ok)
	}
	h.wantText("Bee run-api")
	h.wantText("running the test suite")
	h.wantText("3m 07s")
	h.wantText("feat/task-api")
	h.click("Close bee card")
	if _, ok := h.ctl.Hive().Selected(); ok {
		t.Fatal("closing the popover left a bee selected")
	}

	canvas, ok = h.tt.Find("Hive map")
	if !ok {
		t.Fatalf("tablet hive map not found; texts %q", h.tt.Texts())
	}
	scale, origin = hiveMapFit(canvas, layout)
	h.tt.ClickAt(hiveRoomPoint(layout, "task-ui", scale, origin))
	h.tt.Frame()
	bee, ok = h.ctl.Hive().Selected()
	if !ok || bee.RunID != "run-ui" {
		t.Fatalf("tablet map tap selected %+v, %v", bee, ok)
	}
	h.wantText("Bee run-ui")
	h.click("Close bee card")
}

func TestThemeAppliesToTheWindow(t *testing.T) {
	h := newHarness(t)
	if got := h.model.Palette().ThemeID; got != DefaultThemeID {
		t.Fatalf("starting theme = %q", got)
	}
	dark := h.model.Palette().Color(app.TokenBgCanvas)
	assertPixel(t, h.tt, 4, phoneHeight/2, color.RGBA{R: dark.R, G: dark.G, B: dark.B, A: 255})

	light, err := app.NewTheme(DaylightPalette())
	if err != nil {
		t.Fatalf("NewTheme: %v", err)
	}
	if err := h.model.ApplyTheme(light); err != nil {
		t.Fatalf("ApplyTheme: %v", err)
	}
	h.tt.Frame()
	if got := h.ctl.Theme().Palette().ID; got != DaylightThemeID {
		t.Fatalf("controller theme = %q", got)
	}
	if h.model.Palette().Dark {
		t.Fatal("daylight palette reports dark")
	}
	canvas := h.model.Palette().Color(app.TokenBgCanvas)
	assertPixel(t, h.tt, 4, phoneHeight/2, color.RGBA{R: canvas.R, G: canvas.G, B: canvas.B, A: 255})
	if err := h.model.ApplyTheme(app.Theme{}); err == nil {
		t.Fatal("ApplyTheme accepted a zero theme")
	}
}

func TestChangedFromAnotherGoroutineRefreshesView(t *testing.T) {
	h := newHarness(t)
	h.selectTab(app.TabAgent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ctl.Agent().SetSessions(testSessions())
		if err := h.ctl.Agent().SelectSession("session-core"); err != nil {
			t.Errorf("SelectSession: %v", err)
		}
		h.ctl.Agent().SetMessages("session-core", testSessionMessages("session-core"))
		if err := h.ctl.Agent().SetState(testSessionState("session-core")); err != nil {
			t.Errorf("SetState: %v", err)
		}
		h.model.Changed()
		h.model.SetLink(LinkState{Label: "Connected", Online: true})
		h.model.SetNotice("stream resumed")
	}()
	<-done
	h.tt.Frame()
	h.wantText("The mobile suite is green.")
	h.wantText("Connected")
	h.wantText("stream resumed")
	h.click("Dismiss")
	h.wantNoText("stream resumed")
	h.openDrawer()
	h.wantText("Core refactor")
}

func TestPaletteParsesThemeNotations(t *testing.T) {
	cases := []struct {
		raw  string
		want [4]uint8
		ok   bool
	}{
		{raw: "#1A1726", want: [4]uint8{0x1A, 0x17, 0x26, 255}, ok: true},
		{raw: "rgba(210, 200, 240, 0.5)", want: [4]uint8{210, 200, 240, 128}, ok: true},
		{raw: "rgb(1,2,3)", want: [4]uint8{1, 2, 3, 255}, ok: true},
		{raw: "rgba(300, 0, 0, 1)"},
		{raw: "rgba(1, 2, 3, 2)"},
		{raw: "handle-bg"},
		{raw: ""},
	}
	for _, tc := range cases {
		c, ok := parseColor(tc.raw)
		if ok != tc.ok {
			t.Errorf("parseColor(%q) ok = %v, want %v", tc.raw, ok, tc.ok)
			continue
		}
		if !ok {
			continue
		}
		got := [4]uint8{c.R, c.G, c.B, c.A}
		if got != tc.want {
			t.Errorf("parseColor(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
	// Every built-in palette is a valid theme whose tokens all resolve.
	for _, palette := range BuiltinPalettes() {
		theme, err := app.NewTheme(palette)
		if err != nil {
			t.Fatalf("%s: %v", palette.ID, err)
		}
		p := NewPalette(theme)
		for _, token := range app.TokenValues() {
			if _, ok := p.colors[token]; !ok {
				t.Errorf("%s: token %s does not resolve to a colour", palette.ID, token)
			}
		}
	}
	if got, want := NewPalette(app.Theme{}).Color(app.TokenBgCanvas), ui.LightTheme().Text; got != want {
		t.Errorf("zero theme canvas = %v, want the text fallback %v", got, want)
	}
}

// assertPixel compares one pixel of the last frame with want, allowing for
// rounding in the renderer's colour pipeline.
func assertPixel(t *testing.T, tt *ui.Tester, x, y int, want color.RGBA) {
	t.Helper()
	img := tt.Image()
	if img == nil {
		t.Fatal("tester rendered no image")
	}
	scale := float64(img.Bounds().Dx()) / phoneWidth
	got := img.RGBAAt(int(math.Round(float64(x)*scale)), int(math.Round(float64(y)*scale)))
	near := func(a, b uint8) bool { return math.Abs(float64(a)-float64(b)) <= 3 }
	if !near(got.R, want.R) || !near(got.G, want.G) || !near(got.B, want.B) {
		t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, got, want)
	}
}

// pairingView builds a phone sized view whose host pairing callback records
// the requests and fails with fail.
func pairingView(t *testing.T, connect func(PairRequest) error) (*Model, *ui.Tester) {
	t.Helper()
	theme, err := DefaultTheme()
	if err != nil {
		t.Fatal(err)
	}
	ctl := app.NewController(theme, nil)
	model, err := NewModel(ctl, Options{Connect: connect, Async: func(fn func()) { fn() }})
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(model.View, phoneWidth, phoneHeight)
	t.Cleanup(tt.Close)
	if err := tt.Click("Pair with broker"); err != nil {
		t.Fatalf("pair button: %v (texts %q)", err, tt.Texts())
	}
	tt.Advance(time.Second)
	return model, tt
}

// fillPairingField focuses one field of the pairing sheet and types text into
// it.
func fillPairingField(t *testing.T, tt *ui.Tester, label, text string) {
	t.Helper()
	if err := tt.Focus(label + " field"); err != nil {
		t.Fatalf("focus %q: %v (texts %q)", label, err, tt.Texts())
	}
	tt.Type(text)
}

// textsContain reports whether any shown text contains want.
func textsContain(tt *ui.Tester, want string) bool {
	for _, text := range tt.Texts() {
		if strings.Contains(text, want) {
			return true
		}
	}
	return false
}

func TestPairingValidatesInputLocally(t *testing.T) {
	const pairingCode = "pair-code-4f21"
	cases := []struct {
		name     string
		endpoint string
		code     string
		device   string
		want     string
	}{
		{name: "missing endpoint", code: pairingCode, device: "My Phone", want: PairMissingEndpointNotice},
		{name: "insecure endpoint", endpoint: "http://broker.example", code: pairingCode, device: "My Phone", want: PairInsecureAddressNotice},
		{name: "invalid endpoint", endpoint: "mailto:broker@example", code: pairingCode, device: "My Phone", want: PairInvalidAddressNotice},
		{name: "missing code", endpoint: "https://broker.example", device: "My Phone", want: PairMissingCodeNotice},
		{name: "missing device", endpoint: "https://broker.example", code: pairingCode, want: PairMissingDeviceNotice},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			model, tt := pairingView(t, func(req PairRequest) error {
				calls++
				return nil
			})
			if tc.endpoint != "" {
				fillPairingField(t, tt, PairEndpointLabel, tc.endpoint)
			}
			if tc.code != "" {
				fillPairingField(t, tt, PairCodeLabel, tc.code)
			}
			if tc.device != "" {
				fillPairingField(t, tt, PairDeviceLabel, tc.device)
			}
			if err := tt.Click("Connect to broker"); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			if calls != 0 {
				t.Fatalf("host was asked to pair despite %s", tc.name)
			}
			if !tt.HasText(tc.want) {
				t.Fatalf("error %q not shown; texts %q", tc.want, tt.Texts())
			}
			if model.pair.code.Peek() != "" {
				t.Fatal("the pairing code stayed in its field")
			}
			if textsContain(tt, pairingCode) {
				t.Fatalf("the pairing code is shown on screen; texts %q", tt.Texts())
			}
		})
	}
}

func TestPairingSheetHandsCredentialsToHost(t *testing.T) {
	var got []PairRequest
	fail := true
	model, tt := pairingView(t, func(req PairRequest) error {
		got = append(got, req)
		if fail {
			return session.ErrNeedsPairing
		}
		return nil
	})
	fillPairingField(t, tt, PairEndpointLabel, "wss://hive.example.ts.net/companion/events")
	fillPairingField(t, tt, PairCodeLabel, "pair-code-4f21")
	fillPairingField(t, tt, PairDeviceLabel, "My Phone")
	if err := tt.Click("Connect to broker"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	want := PairRequest{
		Endpoint:   "wss://hive.example.ts.net/companion/events",
		Code:       "pair-code-4f21",
		DeviceName: "My Phone",
	}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("host received %+v, want %+v", got, want)
	}
	if !tt.HasText(PairNeedsPairingNotice) {
		t.Fatalf("pairing refusal not shown; texts %q", tt.Texts())
	}
	if model.pair.code.Peek() != "" {
		t.Fatal("the pairing code stayed in its field after a connect attempt")
	}
	if textsContain(tt, "pair-code-4f21") {
		t.Fatalf("the pairing code is shown on screen; texts %q", tt.Texts())
	}

	fail = false
	fillPairingField(t, tt, PairCodeLabel, "secret-2")
	if err := tt.Click("Connect to broker"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if len(got) != 2 || got[1].Code != "secret-2" || got[1].Endpoint != want.Endpoint || got[1].DeviceName != want.DeviceName {
		t.Fatalf("second attempt = %+v", got)
	}
	if model.pair.open.Peek() || tt.HasText(PairSheetTitle) {
		t.Fatal("a successful pairing left the sheet open")
	}

	// Once events flow the header drops the pair button.
	model.SetLink(LinkState{Label: "connected", Online: true})
	tt.Frame()
	if _, ok := tt.Find("Pair with broker"); ok {
		t.Fatal("the pair button shows while connected")
	}
}

func TestPairingSheetShowsFallbackForHostFailure(t *testing.T) {
	calls := 0
	_, tt := pairingView(t, func(req PairRequest) error {
		calls++
		return errors.New("rpc error 500: broker failed with secret pair-code-4f21")
	})
	fillPairingField(t, tt, PairEndpointLabel, "https://broker.example")
	fillPairingField(t, tt, PairCodeLabel, "pair-code-4f21")
	fillPairingField(t, tt, PairDeviceLabel, "My Phone")
	if err := tt.Click("Connect to broker"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if calls != 1 {
		t.Fatalf("host calls = %d, want 1", calls)
	}
	if !tt.HasText(PairFailedNotice) {
		t.Fatalf("fallback pairing error not shown; texts %q", tt.Texts())
	}
	if textsContain(tt, "broker failed") || textsContain(tt, "pair-code-4f21") {
		t.Fatalf("host error text reached the screen; texts %q", tt.Texts())
	}
}

func TestPairingRunsInBackgroundAndKeepsFieldsOnFailure(t *testing.T) {
	const (
		endpoint = "https://broker.example"
		code     = "pair-code-4f21"
		device   = "My Phone"
	)
	theme, err := DefaultTheme()
	if err != nil {
		t.Fatal(err)
	}
	ctl := app.NewController(theme, nil)
	var queue []func()
	var got []PairRequest
	model, err := NewModel(ctl, Options{
		Connect: func(req PairRequest) error {
			got = append(got, req)
			return remote.ErrTooManyAttempts
		},
		Async: func(fn func()) { queue = append(queue, fn) },
	})
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(model.View, phoneWidth, phoneHeight)
	t.Cleanup(tt.Close)
	if err := tt.Click("Pair with broker"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	fillPairingField(t, tt, PairEndpointLabel, endpoint)
	fillPairingField(t, tt, PairCodeLabel, code)
	fillPairingField(t, tt, PairDeviceLabel, device)

	if err := tt.Click("Connect to broker"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(50 * time.Millisecond)
	if len(got) != 0 {
		t.Fatalf("Connect ran on the UI thread: got %+v", got)
	}
	if len(queue) != 1 {
		t.Fatalf("queued work = %d, want 1", len(queue))
	}
	if !tt.HasText("Pairing...") {
		t.Fatalf("Pairing... not shown; texts %q", tt.Texts())
	}
	if model.pair.code.Peek() != "" {
		t.Fatal("the pairing code stayed in its field while pairing")
	}
	if textsContain(tt, code) {
		t.Fatalf("the pairing code is shown on screen; texts %q", tt.Texts())
	}
	// A second tap while the first pairing is in flight must not start another.
	if err := tt.Click("Pairing..."); err == nil {
		tt.Advance(50 * time.Millisecond)
	}
	if len(queue) != 1 || len(got) != 0 {
		t.Fatalf("a second tap queued work: queue=%d got=%d", len(queue), len(got))
	}

	queue[0]()
	tt.Advance(time.Second)
	if len(got) != 1 || got[0] != (PairRequest{Endpoint: endpoint, Code: code, DeviceName: device}) {
		t.Fatalf("host received %+v", got)
	}
	if !tt.HasText(PairTooManyAttemptsNotice) {
		t.Fatalf("lockout notice not shown; texts %q", tt.Texts())
	}
	if model.pair.endpoint.Peek() != endpoint || model.pair.deviceName.Peek() != device {
		t.Fatalf("fields after a failed pairing = %q / %q, want them kept", model.pair.endpoint.Peek(), model.pair.deviceName.Peek())
	}
	if model.pair.code.Peek() != "" {
		t.Fatal("the pairing code stayed in its field after a failed pairing")
	}
	if model.pair.busy.Peek() {
		t.Fatal("the pair button stayed busy after the attempt finished")
	}
	if !tt.HasText("Connect to broker") {
		t.Fatalf("the pair button did not return to Connect; texts %q", tt.Texts())
	}
}

func TestPairButtonHiddenWithoutHostConnect(t *testing.T) {
	h := newHarness(t)
	if _, ok := h.tt.Find("Pair with broker"); ok {
		t.Fatal("a host without Connect shows the pair button")
	}
}

// TestPairingButtonsStayAboveTheKeyboard opens the keyboard over the pairing
// sheet, on a tall phone and on the shortest one the app supports.
func TestPairingButtonsStayAboveTheKeyboard(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		width, height, top, keyboard float32
		field                        string
	}{
		{"tall phone, first field", 402, 874, 62, 336, PairEndpointLabel},
		{"tall phone, last field", 402, 874, 62, 336, PairDeviceLabel},
		{"short phone, first field", 375, 667, 20, 260, PairEndpointLabel},
		{"short phone, last field", 375, 667, 20, 260, PairDeviceLabel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			theme, err := DefaultTheme()
			if err != nil {
				t.Fatal(err)
			}
			model, err := NewModel(app.NewController(theme, nil), Options{
				Connect: func(PairRequest) error { return nil },
				Async:   func(fn func()) { fn() },
			})
			if err != nil {
				t.Fatal(err)
			}
			tt := ui.NewTester(model.View, tc.width, tc.height)
			t.Cleanup(tt.Close)
			tt.SetInsets(tc.top, 0, 34, 0)
			if err := tt.Click("Pair with broker"); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			if err := tt.Focus(tc.field + " field"); err != nil {
				t.Fatal(err)
			}
			tt.SetInsets(tc.top, 0, tc.keyboard, 0)
			tt.Advance(time.Second)

			free := tc.height - tc.keyboard
			caret, ok := tt.TextCaret()
			if !ok {
				t.Fatalf("no caret in %q", tc.field)
			}
			for _, label := range []string{"Connect to broker", "Cancel pairing"} {
				button, ok := tt.Find(label)
				if !ok {
					t.Fatalf("no button %q", label)
				}
				if button.Y+button.H > free {
					t.Errorf("%s ends at %.0f, under the keyboard that starts at %.0f", label, button.Y+button.H, free)
				}
				if caret.Y+caret.H > button.Y {
					t.Errorf("the line being typed ends at %.0f, under %s at %.0f", caret.Y+caret.H, label, button.Y)
				}
			}
		})
	}
}

// TestOneTapConnectsWithTheKeyboardUp taps Connect like a finger does: the
// keyboard goes away between the press and the release when the press takes the
// focus of the field, and the sheet lays out anew.
func TestOneTapConnectsWithTheKeyboardUp(t *testing.T) {
	calls := 0
	_, tt := pairingView(t, func(PairRequest) error { calls++; return nil })
	tt.SetInsets(62, 0, 34, 0)
	fillPairingField(t, tt, PairEndpointLabel, "https://broker.example")
	fillPairingField(t, tt, PairDeviceLabel, "My Phone")
	fillPairingField(t, tt, PairCodeLabel, "12345678")
	tt.SetInsets(62, 0, 300, 0)
	tt.Advance(time.Second)

	button, ok := tt.Find("Connect to broker")
	if !ok {
		t.Fatal("no connect button")
	}
	at := ui.Point{X: button.X + button.W/2, Y: button.Y + button.H/2}
	tt.FingerDown(at)
	if active, _ := tt.TextInputActive(); !active {
		tt.SetInsets(62, 0, 34, 0)
	}
	tt.FingerUp(at)
	tt.Advance(time.Second)
	if calls != 1 {
		t.Fatalf("one tap on Connect reached the host %d times, want 1", calls)
	}
}

// TestHeaderLinesUpWithTheContent keeps the title at the left edge of the
// content and the connection at the right one, in every connection state.
// fillComposer focuses the message input of the Agent tab and types text into
// it.
func fillComposer(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	if err := tt.Focus(AgentComposerLabel); err != nil {
		t.Fatalf("focus the composer: %v (texts %q)", err, tt.Texts())
	}
	tt.Type(text)
}

// chatHarness builds a phone sized view whose broker lists two registered
// projects and two coding agents, one of which the computer has installed.
func chatHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.ctl.Agent().SetProjects([]app.ProjectOption{
		{ID: "project-core", Name: "Core"},
		{ID: "project-blog", Name: "Blog"},
	})
	h.ctl.Agent().SetAgents([]app.AgentOption{
		{ID: "opencode", Name: "OpenCode", Installed: true},
		{ID: "claude", Name: "Claude Code"},
	})
	h.applyAgent(testSessions()...)
	return h
}

// TestNewSessionSheetOpensASessionFromThePickers walks the new session sheet:
// the projects and the agents the broker listed, the title the operator types,
// and the conversation that opens once the broker answered.
func TestNewSessionSheetOpensASessionFromThePickers(t *testing.T) {
	h := chatHarness(t)
	h.selectTab(app.TabAgent)
	h.wantNoText(AgentNewSessionTitle)

	h.openDrawer()
	h.click(AgentNewSessionActionLabel)
	h.wantText(AgentNewSessionTitle)
	h.wantText("Core")
	h.wantText("Blog")
	h.wantText(AgentDefaultAgentLabel)
	h.wantText("OpenCode")
	// A phone can not install an agent, so an agent the computer does not have
	// is not offered.
	h.wantNoText("Claude Code")

	// The first registered project is the one the sheet starts on.
	if got := h.model.newSession.project.Peek(); got != "project-core" {
		t.Fatalf("project picker starts on %q, want project-core", got)
	}
	h.click("New session project Blog")
	h.click("New session agent OpenCode")
	fillPairingField(t, h.tt, AgentTitleLabel, "Tidy the docs")
	h.click(AgentCreateActionLabel)
	h.tt.Advance(time.Second)

	want := app.CreateRequest{ProjectID: "project-blog", Title: "Tidy the docs", Agent: "opencode"}
	if len(h.created) != 1 || h.created[0].ProjectID != want.ProjectID || h.created[0].Title != want.Title ||
		h.created[0].Agent != want.Agent || len(h.created[0].Options) != 0 {
		t.Fatalf("host received %+v, want %+v", h.created, want)
	}
	if len(h.selected) != 1 || h.selected[0] != "session-new" {
		t.Fatalf("host received select %q, want the new session", h.selected)
	}
	if h.model.newSession.open.Peek() || h.tt.HasText(AgentNewSessionTitle) {
		t.Fatal("a session that was opened left the sheet open")
	}
	if got := h.model.newSession.title.Peek(); got != "" {
		t.Fatalf("the title field still holds %q", got)
	}
	// The conversation the broker answered is in the sidebar drawer list at once.
	h.openDrawer()
	h.wantText("Tidy the docs")
}

// TestNewSessionSheetRefusesASessionWithNoTitle proves the sheet asks for a
// title instead of asking the broker.
func TestNewSessionSheetRefusesASessionWithNoTitle(t *testing.T) {
	h := chatHarness(t)
	h.selectTab(app.TabAgent)
	h.openDrawer()
	h.click(AgentNewSessionActionLabel)
	h.click(AgentCreateActionLabel)
	h.tt.Advance(time.Second)

	if len(h.created) != 0 {
		t.Fatalf("host was asked to open %+v, want nothing", h.created)
	}
	h.wantText(AgentMissingTitleNotice)
	h.wantText(AgentNewSessionTitle)
}

// TestNewSessionSheetRefusesASessionWithNoProject proves a broker that lists no
// project leaves the operator nothing to open a session in, and says so.
func TestNewSessionSheetRefusesASessionWithNoProject(t *testing.T) {
	h := newHarness(t)
	h.selectTab(app.TabAgent)
	h.openDrawer()
	h.click(AgentNewSessionActionLabel)
	h.wantText(AgentNoProjectsHint)
	fillPairingField(t, h.tt, AgentTitleLabel, "Tidy the docs")
	h.click(AgentCreateActionLabel)
	h.tt.Advance(time.Second)

	if len(h.created) != 0 {
		t.Fatalf("host was asked to open %+v, want nothing", h.created)
	}
	h.wantText(AgentNoProjectsHint)
	if got := h.model.newSession.title.Peek(); got != "Tidy the docs" {
		t.Fatalf("lost draft: %q", got)
	}
}

// TestNewSessionSheetKeepsTheTitleWhenTheBrokerRefuses proves a session the
// broker did not open leaves the sheet open with the operator's title, so it
// never has to be typed again.
func TestNewSessionSheetKeepsTheTitleWhenTheBrokerRefuses(t *testing.T) {
	h := chatHarness(t)
	h.createErr = errors.New("rpc error -32603: the project folder is gone")
	h.selectTab(app.TabAgent)
	h.openDrawer()
	h.click(AgentNewSessionActionLabel)
	fillPairingField(t, h.tt, AgentTitleLabel, "Tidy the docs")
	h.click(AgentCreateActionLabel)
	h.tt.Advance(time.Second)

	if len(h.created) != 1 {
		t.Fatalf("host was asked to open %+v, want once", h.created)
	}
	h.wantText(AgentCreateFailedNotice)
	h.wantText(AgentNewSessionTitle)
	if got := h.model.newSession.title.Peek(); got != "Tidy the docs" {
		t.Fatalf("the title field holds %q after a refusal, want the title", got)
	}
	if len(h.selected) != 0 {
		t.Fatalf("host was asked to select %q, want nothing", h.selected)
	}
}

// TestComposerSendsTheMessageAndClearsTheInput proves the message the operator
// wrote reaches the host and leaves the input empty, and that the line stands
// in the transcript while the broker takes it.
func TestComposerSendsTheMessageAndClearsTheInput(t *testing.T) {
	h := chatHarness(t)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)
	h.model.SetLink(LinkState{Label: "Connected", Online: true})
	h.tt.Frame()
	h.wantNoText(AgentOfflineHint)
	h.wantNoText(AgentNoSessionHint)

	fillComposer(t, h.tt, "Ship it")
	h.click(AgentSendActionLabel)
	h.tt.Advance(time.Second)

	want := app.SendRequest{SessionID: "session-core", Text: "Ship it"}
	if len(h.sent) != 1 || h.sent[0] != want {
		t.Fatalf("host received %+v, want %+v", h.sent, want)
	}
	if got := h.model.composer.text.Peek(); got != "" {
		t.Fatalf("the input still holds %q after the message was sent", got)
	}
	// The line the operator wrote stands in the conversation before the reply
	// comes, so the agent tab never looks as if nothing happened.
	h.wantText("Ship it")
}

// TestComposerIsDisabledOfflineAndWithoutASession proves the composer can not
// send while the phone is away from the broker or no conversation is open, and
// says why.
func TestComposerIsDisabledOfflineAndWithoutASession(t *testing.T) {
	h := chatHarness(t)
	h.applyAgent(testSessions()...)
	h.selectTab(app.TabAgent)

	// Nothing is selected yet.
	h.wantText(AgentNoSelectionHint)
	h.wantNoText(AgentNoSessionHint)
	for _, name := range []string{AgentComposerLabel, AgentSendActionLabel} {
		if _, ok := h.tt.Find(name); ok {
			t.Fatalf("unexpected %s before session selection", name)
		}
	}
	h.model.sendMessage()
	if len(h.sent) != 0 {
		t.Fatalf("host received %+v with no conversation open, want nothing", h.sent)
	}

	h.selectAgent("session-core", testSessionState("session-core"))
	h.wantText(AgentOfflineHint)
	h.click(AgentSendActionLabel)
	if len(h.sent) != 0 {
		t.Fatalf("host received %+v while offline, want nothing", h.sent)
	}

	// With the link up and the conversation open the composer sends.
	h.model.SetLink(LinkState{Label: "Connected", Online: true})
	h.tt.Frame()
	h.wantNoText(AgentOfflineHint)
	fillComposer(t, h.tt, "Ship it")
	h.click(AgentSendActionLabel)
	if len(h.sent) != 1 || h.sent[0].Text != "Ship it" {
		t.Fatalf("host received %+v, want the message", h.sent)
	}
}

// TestComposerKeepsTheMessageWhenTheSendFails proves a message the host could
// not send comes back into the input, with a notice that says what happened.
func TestComposerKeepsTheMessageWhenTheSendFails(t *testing.T) {
	h := chatHarness(t)
	h.sendErr = errors.New("rpc error -32603: the session is gone")
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)
	h.model.SetLink(LinkState{Label: "Connected", Online: true})
	h.tt.Frame()

	fillComposer(t, h.tt, "Ship it")
	h.click(AgentSendActionLabel)
	h.tt.Advance(time.Second)

	if len(h.sent) != 1 || h.sent[0].Text != "Ship it" {
		t.Fatalf("host received %+v, want the message once", h.sent)
	}
	h.wantText(AgentSendFailedNotice)
	if got := h.model.composer.text.Peek(); got != "Ship it" {
		t.Fatalf("the input holds %q after a failed send, want the message back", got)
	}
}

// TestComposerRefusesAnEmptyMessage proves an input with no words asks for them
// instead of asking the host.
func TestComposerRefusesAnEmptyMessage(t *testing.T) {
	h := chatHarness(t)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)
	h.model.SetLink(LinkState{Label: "Connected", Online: true})
	h.tt.Frame()

	fillComposer(t, h.tt, "   ")
	h.click(AgentSendActionLabel)
	h.tt.Advance(time.Second)

	if len(h.sent) != 0 {
		t.Fatalf("host received %+v, want nothing", h.sent)
	}
	h.wantText(AgentEmptyMessageNotice)
}

// TestComposerSaysItIsSendingAndTakesNoSecondTap holds a message in flight:
// the button says so, a second tap reaches nothing, and the composer is free
// again once the broker holds the message.
func TestComposerSaysItIsSendingAndTakesNoSecondTap(t *testing.T) {
	theme, err := DefaultTheme()
	if err != nil {
		t.Fatal(err)
	}
	ctl := app.NewController(theme, nil)
	sends := 0
	var model *Model
	model, err = NewModel(ctl, Options{
		SelectSession: func(context.Context, string) error { return nil },
		SendMessage: func(_ context.Context, req app.SendRequest) error {
			sends++
			// The host shows the line while the broker takes it, which is what
			// the composer reports as sending.
			ctl.Agent().BeginSend(req)
			model.Changed()
			return nil
		},
		Async: func(fn func()) { fn() },
	})
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(model.View, phoneWidth, phoneHeight)
	t.Cleanup(tt.Close)

	ctl.Agent().SetSessions(testSessions())
	if err := ctl.Agent().SelectSession("session-core"); err != nil {
		t.Fatal(err)
	}
	model.SetLink(LinkState{Label: "Connected", Online: true})
	if err := model.SelectTab(app.TabAgent); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	fillComposer(t, tt, "Ship it")
	if err := tt.Click(AgentSendActionLabel); err != nil {
		t.Fatalf("send: %v (texts %q)", err, tt.Texts())
	}
	tt.Advance(time.Second)
	if sends != 1 {
		t.Fatalf("host received %d messages, want 1", sends)
	}
	if !tt.HasText(AgentSendingLabel) {
		t.Fatalf("the send button does not say %q; texts %q", AgentSendingLabel, tt.Texts())
	}
	if got := model.composer.text.Peek(); got != "" {
		t.Fatalf("the input still holds %q while the message is on its way", got)
	}
	// A second tap while the broker is still taking the message reaches
	// nothing.
	if err := tt.Click(AgentSendingLabel); err == nil {
		tt.Advance(time.Second)
	}
	if sends != 1 {
		t.Fatalf("host received %d messages while one was in flight, want 1", sends)
	}

	// The broker stores the message: the line the phone was sending becomes
	// that message and the composer sends again.
	ctl.Agent().SetMessages("session-core", []client.SessionMessage{
		{ID: "message-sent", SessionID: "session-core", Role: client.SessionRoleUser, Text: "Ship it", CreatedAt: testTime},
	})
	model.Changed()
	tt.Frame()
	if tt.HasText(AgentSendingLabel) {
		t.Fatalf("the send button still says %q after the broker stored the message; texts %q", AgentSendingLabel, tt.Texts())
	}
	if got := ctl.Agent().MessagesOf("session-core"); len(got) != 1 || got[0].ID != "message-sent" {
		t.Fatalf("transcript = %+v, want the message the broker stored once", got)
	}
}

// TestComposerStaysAboveTheKeyboard opens the keyboard over the composer, on a
// tall phone and on the shortest one the app supports: the line being typed and
// the send button stay clear of it.
func TestComposerStaysAboveTheKeyboard(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		width, height, top, keyboard float32
	}{
		{"tall phone", 402, 874, 62, 336},
		{"short phone", 375, 667, 20, 260},
	} {
		t.Run(tc.name, func(t *testing.T) {
			theme, err := DefaultTheme()
			if err != nil {
				t.Fatal(err)
			}
			ctl := app.NewController(theme, nil)
			model, err := NewModel(ctl, Options{
				SelectSession: func(context.Context, string) error { return nil },
				SendMessage:   func(context.Context, app.SendRequest) error { return nil },
				Async:         func(fn func()) { fn() },
			})
			if err != nil {
				t.Fatal(err)
			}
			tt := ui.NewTester(model.View, tc.width, tc.height)
			t.Cleanup(tt.Close)
			tt.SetInsets(tc.top, 0, 34, 0)

			ctl.Agent().SetSessions(testSessions())
			if err := ctl.Agent().SelectSession("session-core"); err != nil {
				t.Fatal(err)
			}
			model.SetLink(LinkState{Label: "Connected", Online: true})
			if err := model.SelectTab(app.TabAgent); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if err := tt.Focus(AgentComposerLabel); err != nil {
				t.Fatalf("focus composer: %v (texts %q)", err, tt.Texts())
			}
			tt.SetInsets(tc.top, 0, tc.keyboard, 0)
			tt.Advance(time.Second)

			free := tc.height - tc.keyboard
			caret, ok := tt.TextCaret()
			if !ok {
				t.Fatal("no caret in the composer")
			}
			button, ok := tt.Find(AgentSendActionLabel)
			if !ok {
				t.Fatalf("no send button; texts %q", tt.Texts())
			}
			if button.Y+button.H > free {
				t.Errorf("the send button ends at %.0f, under the keyboard that starts at %.0f", button.Y+button.H, free)
			}
			if caret.Y+caret.H > free {
				t.Errorf("the line being typed ends at %.0f, under the keyboard that starts at %.0f", caret.Y+caret.H, free)
			}
		})
	}
}

// TestChatFitsATablet proves the new session sheet and the composer of a
// tablet window are laid out for it: the sheet opens, the send button sits in
// reach and the composer does not span the whole width.
func TestChatFitsATablet(t *testing.T) {
	theme, err := DefaultTheme()
	if err != nil {
		t.Fatal(err)
	}
	ctl := app.NewController(theme, nil)
	model, err := NewModel(ctl, Options{
		SelectSession: func(context.Context, string) error { return nil },
		CreateSession: func(_ context.Context, req app.CreateRequest) (client.Session, error) {
			return client.Session{ID: "session-new", ProjectID: req.ProjectID, Title: req.Title}, nil
		},
		SendMessage: func(context.Context, app.SendRequest) error { return nil },
		Async:       func(fn func()) { fn() },
	})
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(model.View, 1024, 1366)
	t.Cleanup(tt.Close)

	ctl.Agent().SetProjects([]app.ProjectOption{{ID: "project-core", Name: "Core"}})
	ctl.Agent().SetAgents([]app.AgentOption{{ID: "opencode", Name: "OpenCode", Installed: true}})
	ctl.Agent().SetSessions(testSessions())
	if err := ctl.Agent().SelectSession("session-core"); err != nil {
		t.Fatal(err)
	}
	model.SetLink(LinkState{Label: "Connected", Online: true})
	if err := model.SelectTab(app.TabAgent); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	button, ok := tt.Find(AgentSendActionLabel)
	if !ok {
		t.Fatalf("no send button on a tablet; texts %q", tt.Texts())
	}
	if button.H < 44 {
		t.Errorf("the send button is %.0f DIPs tall, want at least 44", button.H)
	}
	input, ok := tt.Find(AgentComposerLabel)
	if !ok {
		t.Fatalf("no composer on a tablet; texts %q", tt.Texts())
	}
	if input.W > tabletComposerWidth {
		t.Errorf("the composer is %.0f DIPs wide, want at most %d", input.W, tabletComposerWidth)
	}
	if button.X+button.W > 1024 || button.Y+button.H > 1366 {
		t.Errorf("the send button %+v does not sit inside the tablet window", button)
	}

	if err := tt.Click(AgentNewSessionActionLabel); err != nil {
		t.Fatalf("new session button: %v (texts %q)", err, tt.Texts())
	}
	tt.Advance(time.Second)
	if !tt.HasText(AgentNewSessionTitle) {
		t.Fatalf("the new session sheet did not open on a tablet; texts %q", tt.Texts())
	}
	create, ok := tt.Find(AgentCreateActionLabel)
	if !ok {
		t.Fatalf("no start button on a tablet; texts %q", tt.Texts())
	}
	if create.Y+create.H > 1366 {
		t.Errorf("the start button ends at %.0f, outside the tablet window", create.Y+create.H)
	}
}

func TestHeaderLinesUpWithTheContent(t *testing.T) {
	model, tt := pairingView(t, func(PairRequest) error { return nil })
	model.pair.open.Set(false)
	tt.Advance(time.Second)
	title := func() ui.Rect {
		t.Helper()
		r, ok := tt.Find(app.TabBots.Title())
		if !ok {
			t.Fatalf("no title; texts %q", tt.Texts())
		}
		return r
	}
	sidebarBtn, ok := tt.Find("Open sidebar")
	if !ok {
		t.Fatal("no sidebar button")
	}
	if sidebarBtn.X != 4 {
		t.Errorf("sidebar button starts at %.0f, want 4 (icon aligns at 16)", sidebarBtn.X)
	}
	if got := title().X; got != sidebarBtn.X+sidebarBtn.W+2 {
		t.Errorf("title starts at %.0f, want %.0f (beside sidebar button)", got, sidebarBtn.X+sidebarBtn.W+2)
	}
	pair, ok := tt.Find("Pair with broker")
	if !ok {
		t.Fatal("no pair button")
	}
	if got := float32(phoneWidth) - (pair.X + pair.W); got != 4 {
		t.Errorf("pair button ends %.0f before the edge, want 4 (icon aligns at 16)", got)
	}
	if pair.H < 44 || pair.Y < 4 || pair.Y+pair.H > headerHeight-4 {
		t.Errorf("pair button %+v does not sit inside the %d DIP header", pair, headerHeight)
	}
	model.SetLink(LinkState{Label: "Connected", Online: true})
	tt.Frame()
	if got := title().X; got != sidebarBtn.X+sidebarBtn.W+2 {
		t.Errorf("title moved to %.0f when connected, want %.0f", got, sidebarBtn.X+sidebarBtn.W+2)
	}
}

func TestPhoneNewSessionLivesInDrawerFooter(t *testing.T) {
	h := chatHarness(t)
	h.selectTab(app.TabAgent)
	h.openDrawer()
	footer := boundsOf(t, h.tt, "Drawer footer")
	action := boundsOf(t, h.tt, AgentNewSessionActionLabel)
	settings := boundsOf(t, h.tt, "Settings")
	if action.H < 44 || action.Y < footer.Y || action.Y+action.H > footer.Y+footer.H+0.5 || settings.X < action.X+action.W {
		t.Fatalf("drawer footer %v must hold New session %v on the left and Settings %v on the right", footer, action, settings)
	}
	h.click(AgentNewSessionActionLabel)
	h.wantText(AgentNewSessionTitle)
}
