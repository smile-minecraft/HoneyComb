package mobileui

import (
	"image/color"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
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

	h.selectTab(app.TabApprovals)
	h.wantText("Nothing to approve")

	h.selectTab(app.TabUsage)
	h.wantText("Claude Max")

	h.selectTab(app.TabBots)
	h.wantText("No bots yet")

	// A programmatic switch goes through the controller too.
	if err := h.model.SelectTab(app.TabUsage); err != nil {
		t.Fatalf("SelectTab: %v", err)
	}
	h.tt.Frame()
	h.wantText("Kill switch")
	if err := h.model.SelectTab(app.Tab("settings")); err == nil {
		t.Fatal("SelectTab accepted an unknown tab")
	}
	if u := h.tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
}

func TestTabBarShowsControllerBadges(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindApprovalUpdated, testApprovalCard("approval-1", "Merge companion shell", ""))
	h.apply(app.KindApprovalUpdated, testApprovalCard("approval-2", "Merge usage meters", ""))
	items := h.ctl.TabItems()
	if items[2].Badge != 2 {
		t.Fatalf("approvals badge = %d, want 2", items[2].Badge)
	}
	h.wantText("2")
	h.selectTab(app.TabApprovals)
	h.click("Approve Merge companion shell")
	if got := h.ctl.TabItems()[2].Badge; got != 1 {
		t.Fatalf("approvals badge after approving = %d, want 1", got)
	}
	if !h.tt.HasExactText("1") {
		t.Fatalf("tab bar badge did not drop to 1; texts %q", h.tt.Texts())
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
	h.wantText("Unread 7")
	h.click("Bot Review Buddy")
	selected, ok := h.ctl.Bots().Selected()
	if !ok || selected.ID != "bot-custom-review" {
		t.Fatalf("selected bot = %+v, %v", selected, ok)
	}
}

func TestApprovalCardsApproveAndReject(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindApprovalUpdated, testApprovalCard("approval-1", "Merge companion shell", ""))
	h.apply(app.KindApprovalUpdated, testApprovalCard("approval-2", "Merge usage meters", ""))
	h.selectTab(app.TabApprovals)
	h.wantText("2 pending")
	h.wantText("Merge companion shell")
	h.wantText("Merge usage meters")

	h.click("Approve Merge companion shell")
	if got := h.ctl.Approvals().Pending(); got != 1 {
		t.Fatalf("pending after approve = %d, want 1", got)
	}
	h.wantNoText("Merge companion shell")
	h.wantText("1 pending")

	h.click("Reject Merge usage meters")
	if got := h.ctl.Approvals().Pending(); got != 0 {
		t.Fatalf("pending after reject = %d, want 0", got)
	}
	h.wantText("Nothing to approve")

	want := []app.ApprovalDecision{
		{CardID: "approval-1", Action: app.ApprovalApprove},
		{CardID: "approval-2", Action: app.ApprovalReject},
	}
	if got := h.ctl.Approvals().Decisions(); !equalDecisions(got, want) {
		t.Fatalf("controller decisions = %+v, want %+v", got, want)
	}
	if !equalDecisions(h.decisions, want) {
		t.Fatalf("hook decisions = %+v, want %+v", h.decisions, want)
	}
}

func TestApprovalSwipeActionsResolveCards(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindApprovalUpdated, testApprovalCard("approval-1", "Merge companion shell", ""))
	h.selectTab(app.TabApprovals)
	card, ok := h.tt.Find("Approval Merge companion shell")
	if !ok {
		t.Fatalf("approval card not found; texts %q", h.tt.Texts())
	}
	rejects := func() int {
		n := 0
		for _, text := range h.tt.Texts() {
			if text == "Reject" {
				n++
			}
		}
		return n
	}
	if got := rejects(); got != 1 {
		t.Fatalf("at rest the card shows %d Reject texts, want only its button", got)
	}
	from := ui.Point{X: card.X + card.W - 20, Y: card.Y + card.H/2}
	h.tt.FingerDown(from)
	for i := 1; i <= 8; i++ {
		h.tt.FingerMove(ui.Point{X: from.X - float32(i)*25, Y: from.Y})
	}
	h.tt.FingerUp(ui.Point{X: from.X - 200, Y: from.Y})
	h.tt.Advance(time.Second)
	if got := rejects(); got != 2 {
		t.Fatalf("after the swipe the card shows %d Reject texts, want the revealed action too", got)
	}
	if got := h.ctl.Approvals().Pending(); got != 1 {
		t.Fatalf("the swipe alone resolved the card: pending %d", got)
	}
	// Tap the revealed action at the trailing edge, where the finger lifted.
	tap := ui.Point{X: card.X + card.W - 30, Y: card.Y + card.H/2}
	h.tt.FingerDown(tap)
	h.tt.FingerUp(tap)
	h.tt.Advance(time.Second)
	if got := h.ctl.Approvals().Decisions(); len(got) != 1 || got[0].Action != app.ApprovalReject {
		t.Fatalf("decisions after swipe reject = %+v", got)
	}
	h.wantText("Nothing to approve")
}

func TestDiffSheetShowsDownloadedPatch(t *testing.T) {
	h := newHarness(t)
	h.diffs.text = testPatch
	h.apply(app.KindApprovalUpdated, testApprovalCard("approval-1", "Merge companion shell", "https://broker.example/diff/1"))
	h.selectTab(app.TabApprovals)

	h.click("View diff Merge companion shell")
	if sheet := h.ctl.Approvals().Sheet(); !sheet.Open || sheet.CardID != "approval-1" {
		t.Fatalf("controller sheet = %+v", sheet)
	}
	if len(h.diffs.asked) != 1 || h.diffs.asked[0] != "https://broker.example/diff/1" {
		t.Fatalf("diff source asked for %q", h.diffs.asked)
	}
	h.wantText("apps/mobile/main.go")
	h.wantText("README.md")
	h.wantText("+2")
	h.wantText("-1")
	if _, ok := h.tt.Find("Diff of apps/mobile/main.go"); !ok {
		t.Fatalf("diff viewer not shown; texts %q", h.tt.Texts())
	}

	h.click("Close diff")
	if h.ctl.Approvals().Sheet().Open {
		t.Fatal("closing the sheet left the controller sheet open")
	}
	h.wantNoText("apps/mobile/main.go")

	// A broker update that resolves the card closes the open sheet.
	h.click("View diff Merge companion shell")
	h.wantText("README.md")
	resolved := testApprovalCard("approval-1", "Merge companion shell", "https://broker.example/diff/1")
	resolved.Status = protocol.ApprovalStatusApproved
	resolvedAt := testTime.Add(time.Minute)
	resolved.ResolvedAt = &resolvedAt
	h.apply(app.KindApprovalUpdated, resolved)
	h.tt.Advance(time.Second)
	if h.ctl.Approvals().Sheet().Open {
		t.Fatal("controller kept the sheet of a resolved card")
	}
	h.wantNoText("README.md")
	h.wantText("Nothing to approve")
}

func TestDiffSheetReportsDownloadFailure(t *testing.T) {
	h := newHarness(t)
	h.diffs.err = errDiffUnavailable
	h.apply(app.KindApprovalUpdated, testApprovalCard("approval-1", "Merge companion shell", "https://broker.example/diff/1"))
	h.selectTab(app.TabApprovals)
	h.click("View diff Merge companion shell")
	h.wantText("Could not load the diff: broker answered 503")
	h.click("Close diff")
	if h.ctl.Approvals().Sheet().Open {
		t.Fatal("sheet stayed open")
	}
}

func TestDiffButtonHiddenWithoutDiffLink(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindApprovalUpdated, testApprovalCard("approval-1", "Merge companion shell", ""))
	h.selectTab(app.TabApprovals)
	if _, ok := h.tt.Find("View diff Merge companion shell"); ok {
		t.Fatal("a card without a diff link offers a diff")
	}
}

func TestKillSwitchConfirmAndCancel(t *testing.T) {
	h := newHarness(t)
	h.selectTab(app.TabUsage)
	kill := h.ctl.Usage().KillSwitch()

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
	h.wantText(app.KillSwitchLabelIdle)
}

func TestKillSwitchDisarmsAfterConfirmWindow(t *testing.T) {
	h := newHarness(t)
	h.selectTab(app.TabUsage)
	h.click(app.KillSwitchLabelIdle)
	h.wantText(KillSwitchArmedPrompt)

	h.clock.Advance(app.KillSwitchConfirmWindow + time.Second)
	h.tt.Advance(app.KillSwitchConfirmWindow + time.Second)
	if state := h.ctl.Usage().KillSwitch().State(); state != app.KillSwitchIdle {
		t.Fatalf("state after the window = %s, want idle", state)
	}
	h.wantNoText(KillSwitchArmedPrompt)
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
		"Session session-core",
		"120K of 200K tokens",
		"60%",
		"Prune at 65%, compact at 80%",
		"Claude Max",
		"anthropic / 5h",
		"42%",
		"Codex Pro",
		"88%",
		"88 of 100, ahead of pace",
		"resets Apr 5 09:07 UTC",
	} {
		h.wantText(text)
	}
	// A new snapshot replaces the meters.
	next := testUsageSnapshot()
	next.Context.Percent = 82
	next.Context.UsedTokens = 164000
	h.apply(app.KindUsageUpdated, next)
	h.wantText("Compaction due")
	h.wantText("164K of 200K tokens")
}

func TestHiveSelectsBeesByListAndMap(t *testing.T) {
	h := newHarness(t)
	h.apply(app.KindPlanHexMapUpdated, testPlanSnapshot())
	h.selectTab(app.TabHive)
	h.wantText("Tap a bee to see what it is working on.")

	h.click("Task Companion API")
	bee, ok := h.ctl.Hive().Selected()
	if !ok || bee.RunID != "run-api" {
		t.Fatalf("selected bee = %+v, %v", bee, ok)
	}
	h.wantText("Bee run-api")
	h.wantText("running the test suite")
	h.wantText("3m 07s")
	h.wantText("feat/task-api")

	h.click("Close bee card")
	if _, ok := h.ctl.Hive().Selected(); ok {
		t.Fatal("closing the card left a bee selected")
	}

	// A tap on the map lands on the tile under the finger.
	canvas, ok := h.tt.Find("Hive map")
	if !ok {
		t.Fatalf("hive map not found; texts %q", h.tt.Texts())
	}
	var target app.HexTileView
	for _, tile := range h.ctl.Hive().Layout().Tiles {
		if tile.WorkID == "task-ui" {
			target = tile
		}
	}
	h.tt.ClickAt(ui.Point{X: canvas.X + float32(target.Center.X), Y: canvas.Y + float32(target.Center.Y)})
	h.tt.Frame()
	bee, ok = h.ctl.Hive().Selected()
	if !ok || bee.RunID != "run-ui" {
		t.Fatalf("map tap selected %+v, %v", bee, ok)
	}
	h.wantText("Bee run-ui")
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
	h.selectTab(app.TabApprovals)
	done := make(chan struct{})
	go func() {
		defer close(done)
		card := testApprovalCard("approval-9", "Merge from the stream", "")
		if err := h.ctl.Approvals().Upsert(card); err != nil {
			t.Errorf("Upsert: %v", err)
		}
		h.model.Changed()
		h.model.SetLink(LinkState{Label: "Connected", Online: true})
		h.model.SetNotice("stream resumed")
	}()
	<-done
	h.tt.Frame()
	h.wantText("Merge from the stream")
	h.wantText("Connected")
	h.wantText("stream resumed")
	h.click("Dismiss")
	h.wantNoText("stream resumed")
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

// equalDecisions compares two decision lists.
func equalDecisions(a, b []app.ApprovalDecision) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPairingSheetHandsCredentialsToHost(t *testing.T) {
	theme, err := DefaultTheme()
	if err != nil {
		t.Fatal(err)
	}
	ctl := app.NewController(theme, nil)
	var got []PairRequest
	fail := true
	model, err := NewModel(ctl, Options{Connect: func(req PairRequest) error {
		got = append(got, req)
		if fail {
			return errDiffUnavailable
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(model.View, phoneWidth, phoneHeight)
	t.Cleanup(tt.Close)
	if err := tt.Click("Pair with broker"); err != nil {
		t.Fatalf("pair button: %v (texts %q)", err, tt.Texts())
	}
	tt.Advance(time.Second)
	fill := func(label, text string) {
		t.Helper()
		if err := tt.Focus(label + " field"); err != nil {
			t.Fatalf("focus %q: %v (texts %q)", label, err, tt.Texts())
		}
		tt.Type(text)
	}
	fill("Broker address", "wss://hive.example.ts.net/companion/events")
	fill("Pairing session", "pair-1")
	fill("Pairing code", "secret-1")
	if err := tt.Click("Connect"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	want := PairRequest{Endpoint: "wss://hive.example.ts.net/companion/events", SessionID: "pair-1", Secret: "secret-1"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("host received %+v, want %+v", got, want)
	}
	if !tt.HasText("broker answered 503") {
		t.Fatalf("pairing error not shown; texts %q", tt.Texts())
	}
	if model.pair.secret.Peek() != "" {
		t.Fatal("the pairing code stayed in its field after a connect attempt")
	}

	fail = false
	fill("Pairing code", "secret-2")
	if err := tt.Click("Connect"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if len(got) != 2 || got[1].Secret != "secret-2" {
		t.Fatalf("second attempt = %+v", got)
	}
	if model.pair.open.Peek() || tt.HasText("Pair with honeycombd") {
		t.Fatal("a successful pairing left the sheet open")
	}

	// Once events flow the header drops the pair button.
	model.SetLink(LinkState{Label: "connected", Online: true})
	tt.Frame()
	if _, ok := tt.Find("Pair with broker"); ok {
		t.Fatal("the pair button shows while connected")
	}
}

func TestPairButtonHiddenWithoutHostConnect(t *testing.T) {
	h := newHarness(t)
	if _, ok := h.tt.Find("Pair with broker"); ok {
		t.Fatal("a host without Connect shows the pair button")
	}
}
