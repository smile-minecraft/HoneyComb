package mobileui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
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

func TestPhoneInboxFoldsIndependently(t *testing.T) {
	h := newHarness(t)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatal(err)
	}
	h.applyAgent(testSessions()...)
	h.apply(app.KindBadgeUpdated, testBadge())
	h.wantNoText("Unread 7")
	badge := boundsOf(t, h.tt, "7")
	tab := boundsOf(t, h.tt, "Destinations")
	if badge.Y < tab.Y || badge.Y+badge.H > tab.Y+tab.H {
		t.Fatalf("badge %v outside %v", badge, tab)
	}
	for i, label := range []string{"Inbox", "Working", "Settled"} {
		target := boundsOf(t, h.tt, "Toggle "+label)
		if target.H < 44 || target.W < phoneWidth-1 {
			t.Fatalf("toggle %v", target)
		}
		h.click("Toggle " + label)
		for j, item := range []string{"Core Lead", "Core refactor", "Docs pass"} {
			if i == j {
				h.wantNoText(item)
			} else {
				h.wantText(item)
			}
		}
		h.click("Toggle " + label)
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
	v.wantNoText("Unread 7")
	v.wantText("7")
	v.wantText("Selected")
	v.wantNoText("Selected bot")
	for _, action := range []string{"GenUI reject appr_art_bots art_bots", "GenUI approve appr_art_bots art_bots"} {
		if _, ok := v.tt.AccessByRole(ui.RoleButton, action); !ok {
			t.Fatalf("decision entry %q is gone", action)
		}
	}
	card := boundsOf(t, v.tt, "Decision card Approve rollout")
	unread := boundsOf(t, v.tt, "Toggle Inbox")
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
			v.wantText(botsEmptyNoAdapter)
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
	v.wantText("Message Core Lead")
	card := boundsOf(t, v.tt, "Decision card Approve rollout")
	empty := boundsOf(t, v.tt, "No messages yet")
	if empty.Y < card.Y+card.H+8 {
		t.Fatalf("bot chat body %v is not separated from decision card %v", empty, card)
	}
	if _, ok := v.tt.Find("Bot chat Core Lead"); !ok {
		t.Fatalf("tablet bots stage did not render chat interface; texts %q", v.tt.Texts())
	}
	botRow := boundsOf(t, v.tt, "Bot Core Lead")
	if botRow.H < 48 {
		t.Fatalf("tablet sidebar bot row height = %g, want >= 48", botRow.H)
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
	if !strings.Contains(botsEmptyNoAdapter, "Create a bot") {
		t.Fatalf("empty bot list names no next step: %q", botsEmptyNoAdapter)
	}
	// The bot is created on the computer: the companion never offers a create
	// form of its own, so the empty state says where the next step is taken.
	if !strings.Contains(botsEmptyNoAdapter, "HoneyComb Studio") {
		t.Fatalf("empty bot list does not name the computer's Studio: %q", botsEmptyNoAdapter)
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
// alone as a compact jelly chip on the trailing edge, while the selection stays
// in the list.
func TestBotsPhoneListDropsTheRedundantHeading(t *testing.T) {
	h := newHarness(t)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	h.apply(app.KindBadgeUpdated, testBadge())

	h.wantNoText("Directory")
	h.wantNoText("Unread 7")
	header := boundsOf(t, h.tt, "Toggle Inbox")
	title := boundsOf(t, h.tt, "Inbox")
	if title.X != 16 || header.H != 44 || title.Y < header.Y || title.Y+title.H > header.Y+header.H {
		t.Fatalf("inbox title %v in %v", title, header)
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
	h.wantNoText(botsHeaderLabel)
	counted, ok := h.tt.AccessByRole(ui.RoleButton, "Bot Core Lead")
	if !ok {
		t.Fatalf("no bot row after the unread update; texts %q", h.tt.Texts())
	}
	if counted.Bounds.Y != bare.Bounds.Y {
		t.Fatalf("first bot row %g moved after unread update %g", counted.Bounds.Y, bare.Bounds.Y)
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
	h.wantNoText("Unread 55")
	h.wantText("55")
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

// botsChatFixture is one custom bot the person created on this computer, with
// the session the computer opened for it.
const (
	botsChatBotID     = "bot-custom-roses"
	botsChatBotName   = "Roses"
	botsChatSessionID = "session-bot-roses"
)

// testCustomBot returns the bot of the chat tests: a custom bot the person
// created on this computer, which answers while the computer reports it
// enabled.
func testCustomBot() []app.BotSummary {
	return []app.BotSummary{{
		ID:          botsChatBotID,
		Kind:        app.BotKindCustom,
		Name:        botsChatBotName,
		Status:      app.BotStatusOnline,
		SessionID:   botsChatSessionID,
		Agent:       "opencode",
		Description: "Reviews the migration plan.",
		Enabled:     true,
	}}
}

// botChatHarness builds a tablet sized view with the connected link and the one
// custom bot the chat tests talk to.
func botChatHarness(t *testing.T) *harness {
	t.Helper()
	h := chatHarness(t)
	h.model.SetLink(LinkState{Label: "Studio · Connected", Online: true})
	h.tt.Resize(1024, 768)
	if err := h.ctl.Bots().ApplyBots(testCustomBot()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	h.model.Changed()
	h.tt.Frame()
	return h
}

// typeIntoBotComposer writes one line into the composer of a bot chat stage.
func typeIntoBotComposer(t *testing.T, tt *ui.Tester, bot, text string) {
	t.Helper()
	if err := tt.Focus("Message " + bot); err != nil {
		t.Fatalf("focus the bot composer: %v (texts %q)", err, tt.Texts())
	}
	tt.Type(text)
	tt.Frame()
}

// TestBotsTabletChatSendsAndStreamsReplies guards the unlocked bot chat: a bot
// the person created on this computer takes a message from the phone, the
// reply streams into the stage without a refetch, and the question its agent
// waits on is answered from the same stage.
func TestBotsTabletChatSendsAndStreamsReplies(t *testing.T) {
	h := botChatHarness(t)
	h.click("Bot " + botsChatBotName)
	h.wantText("Message " + botsChatBotName)
	h.wantText("No messages yet")

	// The operator writes a line and the host takes it.
	typeIntoBotComposer(t, h.tt, botsChatBotName, "Check the migration")
	h.click("Send message")
	if len(h.sent) != 1 || h.sent[0].SessionID != botsChatSessionID || h.sent[0].Text != "Check the migration" {
		t.Fatalf("host received %+v, want one message of the bot session", h.sent)
	}

	// The reply of the bot streams in without the phone asking again.
	h.ctl.Bots().ApplyMessage(client.SessionMessage{
		ID: "bot-reply-1", SessionID: botsChatSessionID, Role: client.SessionRoleBot,
		Author: botsChatBotName, Text: "The migration is green.", CreatedAt: testTime,
	})
	h.model.Changed()
	h.tt.Frame()
	h.wantText("The migration is green.")

	// The agent of the bot asks a question, which the operator answers here.
	if err := h.ctl.Bots().SetState(client.SessionState{
		SessionID: botsChatSessionID, Status: client.SessionStatusAwaitingPermission,
		Permissions: []client.SessionPermission{{
			ID: "ask-1", Title: "Run the test suite?",
			Choices: []client.SessionPermissionChoice{{ID: "once", Name: "Allow once", Kind: "allow_once"}},
		}},
	}); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	h.model.Changed()
	h.tt.Frame()
	h.wantText("Run the test suite?")
	h.click("Answer Run the test suite? with Allow once")
	if len(h.answered) != 1 {
		t.Fatalf("host received %+v, want one answer", h.answered)
	}
	if got := h.answered[0]; got.SessionID != botsChatSessionID || got.PermissionID != "ask-1" || got.ChoiceID != "once" {
		t.Fatalf("answer = %+v, want the question of the bot session", got)
	}
}

// TestBotsTabletChatStopsTheRunningTurn guards the stop control of the bot
// chat: it is offered while the bot is inside a turn, interrupts that turn, and
// is away while the bot rests.
func TestBotsTabletChatStopsTheRunningTurn(t *testing.T) {
	h := botChatHarness(t)
	h.click("Bot " + botsChatBotName)
	if _, ok := h.tt.Find(botsStopAction + " " + botsChatBotName); ok {
		t.Fatalf("a resting bot offers a stop; texts %q", h.tt.Texts())
	}

	if err := h.ctl.Bots().SetState(client.SessionState{SessionID: botsChatSessionID, Status: client.SessionStatusRunning}); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	h.model.Changed()
	h.tt.Frame()
	h.click(botsStopAction + " " + botsChatBotName)
	if len(h.stopped) != 1 || h.stopped[0].SessionID != botsChatSessionID {
		t.Fatalf("host received %+v, want one stop of the bot session", h.stopped)
	}
}

// TestBotsTabletChatAnswersEscalations guards the escalation card: a bot that
// waits for a person names what it asks, and the two decisions a paired device
// may take echo the escalation the card shows.
func TestBotsTabletChatAnswersEscalations(t *testing.T) {
	h := botChatHarness(t)
	h.ctl.Bots().ApplyEscalations([]client.BotEscalation{{
		ID: "esc-1", BotID: botsChatBotID, SessionID: botsChatSessionID,
		Title: "Approve the rollout", Question: "Ship the migration plan?",
		Context: "The plan touches two projects.", Status: client.BotEscalationPending,
		CreatedAt: testTime,
	}})
	h.click("Bot " + botsChatBotName)
	h.wantText("Approve the rollout")
	h.wantText("Ship the migration plan?")
	h.click(botsApproveLabel + " esc-1")
	if len(h.answered) != 1 {
		t.Fatalf("host received %+v, want one decision", h.answered)
	}
	if got := h.answered[0]; got.PermissionID != "esc-1" || got.ChoiceID != app.BotDecisionApprove {
		t.Fatalf("decision = %+v, want the approval of the card", got)
	}

	// An escalation a person already answered leaves no card behind.
	h.ctl.Bots().ApplyEscalation(client.BotEscalation{
		ID: "esc-1", BotID: botsChatBotID, Status: client.BotEscalationApproved,
		Decision: client.BotEscalationApprove, DecidedAt: func() *time.Time { at := testTime; return &at }(),
	})
	h.model.Changed()
	h.tt.Frame()
	if _, ok := h.tt.Find(botsApproveLabel + " esc-1"); ok {
		t.Fatalf("an answered escalation still offers a decision; texts %q", h.tt.Texts())
	}
}

// TestBotsChatKeepsSilentBotReadOnly guards the boundary of the composer: a bot
// the computer reports disabled keeps the line read-only, so the phone never
// sends a message nobody answers.
func TestBotsChatKeepsSilentBotReadOnly(t *testing.T) {
	h := botChatHarness(t)
	disabled := testCustomBot()
	disabled[0].Enabled = false
	disabled[0].Status = app.BotStatusOffline
	if err := h.ctl.Bots().ApplyBots(disabled); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	h.model.Changed()
	h.tt.Frame()
	h.click("Bot " + botsChatBotName)

	typeIntoBotComposer(t, h.tt, botsChatBotName, "Are you there?")
	h.click("Send message")
	if len(h.sent) != 0 {
		t.Fatalf("host received %+v for a disabled bot, want nothing", h.sent)
	}
}

// TestBotsChatOffersNoManagementWrites guards the remote boundary of the
// companion: a paired device talks to the bots of the computer and never
// creates, changes, resets or removes one, so no such control is offered.
func TestBotsChatOffersNoManagementWrites(t *testing.T) {
	h := botChatHarness(t)
	h.click("Bot " + botsChatBotName)
	forbidden := []string{"create", "delete", "remove", "reset", "rename", "edit"}
	for _, text := range h.tt.Texts() {
		lower := strings.ToLower(text)
		for _, term := range forbidden {
			if strings.Contains(lower, term) {
				t.Fatalf("the bot chat offers the management control %q", text)
			}
		}
	}
	for _, label := range []string{"Create bot", "New bot", "Delete bot", "Reset conversation"} {
		if _, ok := h.tt.AccessByRole(ui.RoleButton, label); ok {
			t.Fatalf("the bot chat offers the management control %q", label)
		}
	}
}

// TestBotsPhoneRowOpensTheSessionOfTheBot guards the phone row of a bot the
// person created on this computer: the conversation it opens is the session the
// computer gave the bot, never a session the phone invented from its name.
func TestBotsPhoneRowOpensTheSessionOfTheBot(t *testing.T) {
	h := newHarness(t)
	h.model.SetLink(LinkState{Label: "Studio · Connected", Online: true})
	if err := h.ctl.Bots().ApplyBots(testCustomBot()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	h.model.Changed()
	h.tt.Frame()

	h.click("Bot " + botsChatBotName)
	if len(h.selected) != 1 || h.selected[0] != botsChatSessionID {
		t.Fatalf("host was asked to open %+v, want the session of the bot", h.selected)
	}
	if selected, ok := h.ctl.Bots().Selected(); !ok || selected.ID != botsChatBotID {
		t.Fatalf("selected bot = %+v (ok=%t), want the tapped bot", selected, ok)
	}
}

// botPhoneChatHarness builds a phone sized view with the connected link and the
// one custom bot the chat tests talk to.
func botPhoneChatHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.model.SetLink(LinkState{Label: "Studio · Connected", Online: true})
	if err := h.ctl.Bots().ApplyBots(testCustomBot()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	h.model.Changed()
	h.tt.Frame()
	return h
}

// TestBotsPhoneOpensTheBotChatAndSendsMessages guards the phone route into a
// bot the person created on this computer: the tap opens the conversation the
// tablet shows instead of the project chat, the phone writes a line the host
// takes for the session of the bot, the reply streams into the transcript, and
// the back control returns to the inbox list.
func TestBotsPhoneOpensTheBotChatAndSendsMessages(t *testing.T) {
	h := botPhoneChatHarness(t)
	h.click("Bot " + botsChatBotName)
	h.wantText("Message " + botsChatBotName)
	h.wantText("No messages yet")

	typeIntoBotComposer(t, h.tt, botsChatBotName, "Check the migration")
	h.click("Send message")
	if len(h.sent) != 1 || h.sent[0].SessionID != botsChatSessionID || h.sent[0].Text != "Check the migration" {
		t.Fatalf("host received %+v, want one message of the bot session", h.sent)
	}

	h.ctl.Bots().ApplyMessage(client.SessionMessage{
		ID: "bot-reply-1", SessionID: botsChatSessionID, Role: client.SessionRoleBot,
		Author: botsChatBotName, Text: "The migration is green.", CreatedAt: testTime,
	})
	h.model.Changed()
	h.tt.Frame()
	h.wantText("The migration is green.")

	h.click("Back to inbox")
	h.wantText("Bot " + botsChatBotName)
	h.wantNoText("The migration is green.")
}

func TestFailedBotSendRestoresOnlyOriginalDraft(t *testing.T) {
	for _, other := range []string{"", "next draft"} {
		h := botChatHarness(t)
		bots := testCustomBot()
		b := bots[0]
		b.ID = "second"
		b.Name = "Tulips"
		b.SessionID = "second-session"
		if err := h.ctl.Bots().ApplyBots(append(bots, b)); err != nil {
			t.Fatal(err)
		}
		h.model.Changed()
		h.tt.Frame()
		h.click("Bot Roses")
		var after func()
		h.model.opts.Async = func(fn func()) { after = fn }
		h.model.opts.SendMessage = func(_ context.Context, r app.SendRequest) error {
			if r.SessionID != botsChatSessionID {
				t.Fatal(r.SessionID)
			}
			return errors.New("offline")
		}
		typeIntoBotComposer(t, h.tt, "Roses", "message for A")
		h.click("Send message")
		if after == nil {
			t.Fatal("no send")
		}
		h.click("Bot Tulips")
		h.wantText("Message Tulips")
		if other != "" {
			typeIntoBotComposer(t, h.tt, "Tulips", other)
		}
		after()
		h.tt.Frame()
		h.tt.Frame()
		t.Logf("B before %q, B after %q, A saved %q", other, h.model.botDraft.Peek(), h.ctl.Bots().Draft(botsChatBotID))
		if h.model.botDraft.Peek() != other {
			t.Error("message to A appeared in B")
		}
		h.click("Bot Roses")
		if h.model.botDraft.Peek() != "message for A" {
			t.Error("A draft lost")
		}
	}
}
