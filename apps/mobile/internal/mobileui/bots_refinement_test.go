package mobileui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// botsLongName is a bot name long enough that a row can only fit it by giving
// the name column the space that is left.
var botsLongName = strings.Repeat("核對資料遷移 release/mobile-companion ", 3)

// testBotsWithLongName returns the bots of the Bots tab with one long name.
func testBotsWithLongName() []app.BotSummary {
	return []app.BotSummary{
		{ID: "bot-domain-core", Kind: app.BotKindDomain, Name: "Core Lead", DomainID: "domain-core", Role: "lead", Status: app.BotStatusOnline},
		{ID: "bot-custom-review", Kind: app.BotKindCustom, Name: botsLongName, Role: "reviewer", Status: app.BotStatusBusy},
	}
}

// testBadgeCounters returns a badge snapshot whose counters differ per bot, so
// a row badge, the total counter and the selected state never share one text.
func testBadgeCounters() protocol.NotificationBadgeState {
	return protocol.NotificationBadgeState{
		TotalUnread: 55,
		BotDMUnread: 13,
		ByDomain:    map[string]int64{"domain-core": 42},
		ByProject:   map[string]int64{"project-core": 42},
		UpdatedAt:   testTime,
	}
}

// shownCount reports how many text nodes of the view show exactly text.
func shownCount(tt *ui.Tester, text string) int {
	count := 0
	for _, shown := range tt.Texts() {
		if shown == text {
			count++
		}
	}
	return count
}

// boundsOf reports the bounds of one element by its label or text.
func boundsOf(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(name)
	if !ok {
		t.Fatalf("no element %q; texts %q", name, tt.Texts())
	}
	return r
}

// TestBotsPhoneShowsUnreadInTheListHeader guards the phone list header: the
// section title and the total unread counter share one row instead of the
// counter floating in a row of its own.
func TestBotsPhoneShowsUnreadInTheListHeader(t *testing.T) {
	h := newHarness(t)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	h.apply(app.KindBadgeUpdated, testBadge())

	h.wantText("Unread 7")
	if got := shownCount(h.tt, "Unread 7"); got != 1 {
		t.Fatalf("unread counter shown %d times, want 1; texts %q", got, h.tt.Texts())
	}
	header := boundsOf(t, h.tt, "Bots header")
	unread := boundsOf(t, h.tt, "Unread 7")
	if unread.X < header.X-.5 || unread.X+unread.W > header.X+header.W+.5 || unread.Y < header.Y-.5 || unread.Y+unread.H > header.Y+header.H+.5 {
		t.Fatalf("unread counter %v outside the list header %v", unread, header)
	}
	if header.W < phoneWidth-1 {
		t.Fatalf("list header %v does not span the screen", header)
	}
}

// TestBotsPhoneShowsSelectedBotDetails guards the phone selection summary: a
// selected bot shows its name and status once, in the selected row.
func TestBotsPhoneShowsSelectedBotDetails(t *testing.T) {
	h := newHarness(t)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	h.apply(app.KindBadgeUpdated, testBadge())
	h.wantNoText("Selected bot")

	h.click("Bot Review Buddy")
	// Keep the summary inside the selected row, without a second copy below.
	for _, text := range []string{"Review Buddy", "reviewer / busy", "Selected"} {
		if got := shownCount(h.tt, text); got != 1 {
			t.Fatalf("%q shown %d times, want once", text, got)
		}
	}
	row := boundsOf(t, h.tt, "Bot Review Buddy")
	label := boundsOf(t, h.tt, "Selected")
	if label.Y < row.Y || label.Y+label.H > row.Y+row.H {
		t.Fatalf("selected label %v outside bot row %v", label, row)
	}
	h.wantNoText("Selected bot")
	h.click("Bot Core Lead")
	if selected, ok := h.ctl.Bots().Selected(); !ok || selected.Name != "Core Lead" {
		t.Fatal("selection did not move to Core Lead")
	}
}

// TestBotsPhoneKeepsDecisionsApartFromSelection guards the phone separation of
// the global decision cards and the selection area: the decision entry stays
// reachable and the list never starts inside a decision card.
func TestBotsPhoneKeepsDecisionsApartFromSelection(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	if err := v.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	v.apply(app.KindBadgeUpdated, testBadge())
	v.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-bots",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{genuiDecisionCardArtifact(t, "art_bots", "Approve rollout", protocol.ApprovalRiskHigh)},
	})
	v.click("Bot Core Lead")

	v.wantText(GenUIDecisionsHeading)
	v.wantText("Unread 7")
	v.wantText("Selected")
	v.wantNoText("Selected bot")
	for _, action := range []string{"GenUI reject appr_art_bots art_bots", "GenUI approve appr_art_bots art_bots"} {
		if _, ok := v.tt.AccessByRole(ui.RoleButton, action); !ok {
			t.Fatalf("decision entry %q is gone", action)
		}
	}
	card := boundsOf(t, v.tt, "Decision card Approve rollout")
	unread := boundsOf(t, v.tt, "Unread 7")
	if unread.Y < card.Y+card.H+8 {
		t.Fatalf("bot list header text %v is crowded against decision card %v", unread, card)
	}
}

// TestBotsTabletEmptyListDoesNotAskForSelection guards the tablet stage of an
// empty bot list: with nothing to select the stage explains the empty list
// instead of asking for a selection that cannot be made.
func TestBotsTabletEmptyListDoesNotAskForSelection(t *testing.T) {
	for _, withDecisions := range []bool{false, true} {
		name := "without decisions"
		if withDecisions {
			name = "with decisions"
		}
		t.Run(name, func(t *testing.T) {
			v := newGenUIView(t, &fakeGenUISender{})
			v.tt.Resize(768, 1024)
			if withDecisions {
				v.snapshot(protocol.GenUISnapshot{
					BootID:    "boot-tablet-empty",
					LastSeq:   1,
					Artifacts: []protocol.UIArtifact{genuiDecisionCardArtifact(t, "art_tab", "Approve rollout", protocol.ApprovalRiskHigh)},
				})
				v.wantText(GenUIDecisionsHeading)
			}
			v.wantNoText(botsSelectTitle)
			v.wantText(botsEmptyTitle)
			v.wantText(botsEmptyStageTitle)
			v.wantText(botsEmptyOffline)
			v.tt.Frame()
		})
	}
}

// TestBotsTabletSeparatesDecisionsFromSelection guards the tablet stage: the
// global decision cards and the selected bot summary are two sections with a
// gap between them.
func TestBotsTabletSeparatesDecisionsFromSelection(t *testing.T) {
	v := newGenUIView(t, &fakeGenUISender{})
	v.tt.Resize(768, 1024)
	if err := v.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	v.apply(app.KindBadgeUpdated, testBadge())
	v.snapshot(protocol.GenUISnapshot{
		BootID:    "boot-tablet",
		LastSeq:   1,
		Artifacts: []protocol.UIArtifact{genuiDecisionCardArtifact(t, "art_tab", "Approve rollout", protocol.ApprovalRiskHigh)},
	})
	v.click("Bot Core Lead")

	v.wantText(GenUIDecisionsHeading)
	v.wantText("Unread 7")
	v.wantText(botsSelectedHeading)
	card := boundsOf(t, v.tt, "Decision card Approve rollout")
	summary := boundsOf(t, v.tt, botsSelectedDetailName)
	if summary.Y < card.Y+card.H+8 {
		t.Fatalf("selected bot summary %v is not separated from decision card %v", summary, card)
	}
	if got := shownCount(v.tt, "Unread 7"); got != 1 {
		t.Fatalf("unread counter shown %d times, want 1; texts %q", got, v.tt.Texts())
	}
	header := boundsOf(t, v.tt, "Bots header")
	rail := boundsOf(t, v.tt, "Destinations")
	if header.X < rail.X+rail.W-.5 || header.W > 288.5 {
		t.Fatalf("sidebar header %v is not inside the 288 DIP sidebar after rail %v", header, rail)
	}
}

// TestBotsEmptyListTellsOfflineFromNoAdapter guards the empty state copy: a
// broker that is not connected and a broker without an adapter are two
// different situations for the operator.
func TestBotsEmptyListTellsOfflineFromNoAdapter(t *testing.T) {
	h := newHarness(t)
	h.wantText(botsEmptyTitle)
	h.wantText(botsEmptyOffline)
	h.wantNoText(botsEmptyNoAdapter)

	h.model.SetLink(LinkState{Online: true, Label: "Connected"})
	h.tt.Frame()
	h.wantText(botsEmptyNoAdapter)
	h.wantNoText(botsEmptyOffline)
}

// botsImplementationTerms are the words behind the bot list that the operator
// never sees: the companion reaches a daemon that serves bots, but the empty
// state speaks only about the computer and the next step.
var botsImplementationTerms = []string{"honeycombd", "adapter", "daemon"}

// TestBotsEmptyCopyNamesTheNextStep guards the empty state copy: it names the
// next step in plain words instead of the daemon or the adapter behind the
// list, so an operator who sees no bot knows what to do.
func TestBotsEmptyCopyNamesTheNextStep(t *testing.T) {
	h := newHarness(t)
	assertNoImplementationTerms(t, h.tt.Texts())
	h.wantText(botsEmptyOffline)
	if !strings.Contains(botsEmptyOffline, "Reconnect") {
		t.Fatalf("offline empty state names no next step: %q", botsEmptyOffline)
	}

	h.model.SetLink(LinkState{Online: true, Label: "Connected"})
	h.tt.Frame()
	h.wantText(botsEmptyNoAdapter)
	if !strings.Contains(botsEmptyNoAdapter, "Start a bot") {
		t.Fatalf("empty bot list names no next step: %q", botsEmptyNoAdapter)
	}
	assertNoImplementationTerms(t, []string{botsEmptySidebar, botsEmptySidebarOff})
}

// assertNoImplementationTerms fails when any copy names a term the operator
// cannot act on.
func assertNoImplementationTerms(t *testing.T, texts []string) {
	t.Helper()
	for _, text := range texts {
		lower := strings.ToLower(text)
		for _, term := range botsImplementationTerms {
			if strings.Contains(lower, term) {
				t.Fatalf("copy names the implementation term %q in %q", term, text)
			}
		}
	}
}

// TestBotsPhoneListDropsTheRedundantHeading guards the phone list header: the
// tab bar already names the destination, so the list shows the unread counter
// alone, on the trailing edge and in a row as short as one line, while the
// selection stays in the list.
func TestBotsPhoneListDropsTheRedundantHeading(t *testing.T) {
	h := newHarness(t)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	h.apply(app.KindBadgeUpdated, testBadge())

	h.wantNoText("Directory")
	header := boundsOf(t, h.tt, botsHeaderLabel)
	unread := boundsOf(t, h.tt, "Unread 7")
	if unread.Y < header.Y-.5 || unread.Y+unread.H > header.Y+header.H+.5 {
		t.Fatalf("unread counter %v is outside the list header %v", unread, header)
	}
	if gutter := header.X + header.W - unread.X - unread.W; gutter < 15.5 || gutter > 16.5 {
		t.Fatalf("unread counter gutter = %g DIP, want the 16 DIP edge of the list", gutter)
	}
	// Font metrics vary across platforms. Measure the space around the
	// rendered line so extra padding cannot hide behind a shorter font.
	if top := unread.Y - header.Y; top < 9.5 || top > 10.5 {
		t.Fatalf("unread counter top padding = %g DIP, want 10", top)
	}
	if bottom := header.Y + header.H - unread.Y - unread.H; bottom < 1.5 || bottom > 2.5 {
		t.Fatalf("unread counter bottom padding = %g DIP, want 2", bottom)
	}

	h.click("Bot Review Buddy")
	h.wantText("Selected")
}

// TestBotsPhoneListWithoutUnreadSkipsTheCounterRow guards the phone list
// whitespace: a list with no unread bot would show an empty band above its
// first row, so the counter row is only drawn when there is a counter.
func TestBotsPhoneListWithoutUnreadSkipsTheCounterRow(t *testing.T) {
	h := newHarness(t)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	h.model.Changed()
	h.tt.Frame()
	if _, ok := h.tt.Find(botsHeaderLabel); ok {
		t.Fatalf("counter row drawn with no unread bot; texts %q", h.tt.Texts())
	}
	bare, ok := h.tt.AccessByRole(ui.RoleButton, "Bot Core Lead")
	if !ok {
		t.Fatalf("no bot row; texts %q", h.tt.Texts())
	}

	h.apply(app.KindBadgeUpdated, testBadge())
	boundsOf(t, h.tt, botsHeaderLabel)
	counted, ok := h.tt.AccessByRole(ui.RoleButton, "Bot Core Lead")
	if !ok {
		t.Fatalf("no bot row after the unread update; texts %q", h.tt.Texts())
	}
	if counted.Bounds.Y <= bare.Bounds.Y {
		t.Fatalf("first bot row %g did not follow the counter row %g", counted.Bounds.Y, bare.Bounds.Y)
	}
}

// TestBotsRowKeepsLongNameBadgeAndSelectionApart guards one bot row: with a
// long name the selected state and the unread badge keep their own space and
// stay inside the row.
func TestBotsRowKeepsLongNameBadgeAndSelectionApart(t *testing.T) {
	h := newHarness(t)
	if err := h.ctl.Bots().ApplyBots(testBotsWithLongName()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	h.apply(app.KindBadgeUpdated, testBadgeCounters())
	h.wantText("Unread 55")
	h.wantText("42")

	h.click("Bot " + botsLongName)
	row, ok := h.tt.AccessByRole(ui.RoleButton, "Bot "+botsLongName)
	if !ok {
		t.Fatalf("no bot row; texts %q", h.tt.Texts())
	}
	bounds := row.Bounds
	if bounds.X < 0 || bounds.X+bounds.W > phoneWidth+.5 {
		t.Fatalf("bot row %v leaves the screen", bounds)
	}
	name := boundsOf(t, h.tt, "Bot detail "+botsLongName)
	selected := boundsOf(t, h.tt, "Selected")
	badge := boundsOf(t, h.tt, "13")
	for _, part := range []struct {
		name string
		rect ui.Rect
	}{{"name column", name}, {"selected state", selected}, {"unread badge", badge}} {
		if part.rect.X < bounds.X-.5 || part.rect.X+part.rect.W > bounds.X+bounds.W+.5 {
			t.Fatalf("%s %v is outside the row %v", part.name, part.rect, bounds)
		}
	}
	if name.X+name.W > selected.X+.5 {
		t.Fatalf("name column %v overlaps the selected state %v", name, selected)
	}
	if selected.X+selected.W > badge.X+.5 {
		t.Fatalf("selected state %v overlaps the unread badge %v", selected, badge)
	}
}
