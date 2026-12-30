package mobileui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestNoTextChevronGlyphsRemainInCompanion verifies that phone Inbox section
// headers, the slide-out sidebar drawer, and Agent views use rounded vector
// chevron icons instead of raw Unicode chevron text glyphs.
func TestNoTextChevronGlyphsRemainInCompanion(t *testing.T) {
	h := newHarness(t)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatal(err)
	}
	h.applyAgent(testSessions()...)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.apply(app.KindBadgeUpdated, testBadge())

	checkNoChevron := func(where string) {
		t.Helper()
		for _, txt := range h.tt.Texts() {
			if strings.ContainsAny(txt, "⌄›‹⌃") {
				t.Fatalf("%s rendered raw chevron glyph in %q", where, txt)
			}
		}
	}
	checkNoChevron("bots")
	if _, ok := h.tt.Find("Section chevron"); !ok {
		t.Fatal("missing rounded section chevron icon on phone Bots inbox")
	}
	h.selectTab(app.TabAgent)
	checkNoChevron("agent")
	h.openDrawer()
	checkNoChevron("sidebar drawer")
	if _, ok := h.tt.Find("Section chevron"); !ok {
		t.Fatal("missing rounded section chevron icon in phone sidebar drawer")
	}
}

// TestUsageGroupsFiveHourAndWeeklyQuotasPerProvider checks that a provider
// reporting both 5-hour and weekly buckets renders both windows in canonical
// order inside one provider card using the provider's brand token.
func TestUsageGroupsFiveHourAndWeeklyQuotasPerProvider(t *testing.T) {
	h := newHarness(t)
	reset5h := testTime.Add(3 * time.Hour)
	resetWeek := testTime.Add(5 * 24 * time.Hour)
	snap := testUsageSnapshot()
	snap.Quotas = []protocol.QuotaBucket{
		{Provider: "anthropic", Label: "Claude Max", Window: protocol.QuotaWindowWeekly, Used: 61, Limit: 100, Percent: 61, PaceMarkerPercent: 55, ResetAt: &resetWeek},
		{Provider: "anthropic", Label: "Claude Max", Window: protocol.QuotaWindowFiveHour, Used: 42, Limit: 100, Percent: 42, PaceMarkerPercent: 50, ResetAt: &reset5h},
		{Provider: "openai", Label: "Codex Pro", Window: protocol.QuotaWindowFiveHour, Used: 88, Limit: 100, Percent: 88, PaceMarkerPercent: 60, ResetAt: &reset5h},
		{Provider: "openai", Label: "Codex Pro", Window: protocol.QuotaWindowWeekly, Used: 54, Limit: 100, Percent: 54, PaceMarkerPercent: 40, ResetAt: &resetWeek},
		{Provider: "google", Label: "Gemini Ultra", Window: protocol.QuotaWindowFiveHour, Used: 28, Limit: 100, Percent: 28, PaceMarkerPercent: 45, ResetAt: &reset5h},
		{Provider: "google", Label: "Gemini Ultra", Window: protocol.QuotaWindowWeekly, Used: 35, Limit: 100, Percent: 35, PaceMarkerPercent: 50, ResetAt: &resetWeek},
	}
	h.apply(app.KindUsageUpdated, snap)
	h.selectTab(app.TabUsage)

	for _, want := range []string{"Claude Max", "Codex Pro", "Gemini Ultra", "5-hour", "Weekly", "58% left", "39% left", "12% left", "46% left", "72% left", "65% left"} {
		h.wantText(want)
	}
	h.wantNoText("Kill switch")
	h.wantNoText("Accent colour")

	fiveH := boundsOf(t, h.tt, "Quota bar anthropic Claude Max 5h")
	weekly := boundsOf(t, h.tt, "Quota bar anthropic Claude Max weekly")
	if fiveH.Y >= weekly.Y {
		t.Fatalf("5-hour bar %v should appear above weekly bar %v", fiveH, weekly)
	}
}

// TestTabletBotChatStageSendsMessages verifies that the tablet Bots stage
// behaves as a persistent agent chat interface: reconnecting unlocks the
// composer reactively, and sending consecutive messages works without locking
// the composer or duplicating entries in the transcript.
func TestTabletBotChatStageSendsMessages(t *testing.T) {
	h := chatHarness(t)
	h.tt.Resize(1024, 768)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatal(err)
	}
	sessions := append(testSessions(), client.Session{
		ID: "bot-domain-core", ProjectID: "project-core", Title: "Core Lead",
		Tier: string(protocol.TierBot), Running: true, Agent: "claude",
		CreatedAt: testTime, UpdatedAt: testTime,
	})
	h.applyAgent(sessions...)
	h.ctl.Agent().SetMessages("bot-domain-core", []client.SessionMessage{
		{ID: "b1", SessionID: "bot-domain-core", Role: client.SessionRoleUser, Author: "Operator", Text: "Status update?", CreatedAt: testTime},
		{ID: "b2", SessionID: "bot-domain-core", Role: client.SessionRoleBot, Author: "Core Lead", Text: "All checks are green.", CreatedAt: testTime.Add(time.Minute)},
	})
	h.model.Changed()
	h.tt.Frame()

	// Select while offline, then reconnect via SetLink alone (no bump) to verify
	// reactive link subscription unlocks the bot composer.
	h.click("Bot Core Lead")
	h.wantText("Status update?")
	h.wantText("All checks are green.")
	h.model.SetLink(LinkState{Label: "Studio · Connected", Online: true})
	h.tt.Frame()

	send := func(text string) {
		t.Helper()
		if err := h.tt.Focus("Message Core Lead"); err != nil {
			t.Fatalf("focus bot composer: %v", err)
		}
		h.tt.Type(text)
		h.tt.Frame()
		h.click("Send message")
	}
	send("Ship the release")
	if h.ctl.Agent().Sending("bot-domain-core") {
		t.Fatal("bot session remained stuck in Sending state after first message")
	}
	send("Also tag v1.0")
	if len(h.sent) != 2 || h.sent[0].Text != "Ship the release" || h.sent[1].Text != "Also tag v1.0" {
		t.Fatalf("sent = %+v, want two consecutive messages", h.sent)
	}
	if h.ctl.Agent().Sending("bot-domain-core") {
		t.Fatal("bot session remained stuck in Sending state after second message")
	}
	if got := countShownTexts(h.tt.Texts(), "Ship the release"); got != 1 {
		t.Fatalf("first message rendered %d times, want 1", got)
	}
}

// TestPhoneDrawerOpensBotChatWhenSessionExists verifies that tapping a bot with
// an active broker session from the phone slide-out drawer opens its chat view.
func TestPhoneDrawerOpensBotChatWhenSessionExists(t *testing.T) {
	h := chatHarness(t)
	h.model.SetLink(LinkState{Label: "Studio · Connected", Online: true})
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatal(err)
	}
	sessions := append(testSessions(), client.Session{
		ID: "bot-domain-core", ProjectID: "project-core", Title: "Core Lead",
		Tier: string(protocol.TierBot), Running: true, Agent: "claude",
		CreatedAt: testTime, UpdatedAt: testTime,
	})
	h.applyAgent(sessions...)
	h.afterSelect = func(id string) {
		if err := h.ctl.Agent().SelectSession(id); err != nil {
			t.Errorf("SelectSession %s: %v", id, err)
			return
		}
		h.ctl.Agent().SetMessages(id, []client.SessionMessage{
			{ID: "b-msg", SessionID: id, Role: client.SessionRoleBot, Author: "Core Lead", Text: "Bot chat ready.", CreatedAt: testTime},
		})
	}
	h.selectTab(app.TabAgent)
	h.openDrawer()
	h.click("Bot Core Lead")
	h.wantText("Bot chat ready.")
	h.wantText("Back to inbox")
}

// TestPhoneTabBarIsTallerAndClearsBadges guards the raised bottom tab bar
// height and [Sidebar(Bots), Agent, Hive, Usage] tab order on phone.
func TestPhoneTabBarIsTallerAndClearsBadges(t *testing.T) {
	h := newHarness(t)
	bar := boundsOf(t, h.tt, "Destinations")
	if bar.H < 64 {
		t.Fatalf("phone tab bar height = %g, want >= 64", bar.H)
	}
	prevX := float32(-1)
	for _, tab := range phoneTabOrder {
		node, ok := h.tt.AccessByRole(ui.RoleTab, tab.Title())
		if !ok {
			t.Fatalf("missing tab %s", tab.Title())
		}
		if node.Bounds.H < 64 {
			t.Fatalf("tab %s height = %g, want >= 64", tab.Title(), node.Bounds.H)
		}
		if node.Bounds.X <= prevX {
			t.Fatalf("tab %s at X=%g is not to the right of previous tab X=%g", tab.Title(), node.Bounds.X, prevX)
		}
		prevX = node.Bounds.X
	}
}

// TestPhoneSwipeRightOpensSidebarDrawer checks that swiping right on phone
// screens opens the slide-out sidebar drawer, while Hive only accepts a
// left-edge swipe so canvas gestures stay unobstructed.
func TestPhoneSwipeRightOpensSidebarDrawer(t *testing.T) {
	h := chatHarness(t)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatal(err)
	}
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)

	// Swiping right across the Agent chat opens the drawer.
	h.tt.Drag(ui.Point{X: 20, Y: 300}, ui.Point{X: 160, Y: 304})
	h.tt.Advance(time.Second)
	if _, ok := h.tt.Find("Sidebar drawer"); !ok {
		t.Fatalf("right swipe on Agent did not open Sidebar drawer; texts %q", h.tt.Texts())
	}
	h.wantText("Inbox")
	h.wantText("Working")
	h.wantText("Settled")
	h.wantText("Core Lead")
	h.wantText(AgentNewSessionLabel)
	h.wantText("Settings")

	// Close drawer and switch to Hive: a mid-canvas drag must not open drawer.
	h.model.CloseDrawer()
	h.tt.Advance(time.Second)
	h.selectTab(app.TabHive)
	h.tt.Drag(ui.Point{X: 140, Y: 300}, ui.Point{X: 260, Y: 304})
	h.tt.Advance(time.Second)
	if _, ok := h.tt.Find("Sidebar drawer"); ok {
		t.Fatal("mid-canvas drag on Hive unexpectedly opened Sidebar drawer")
	}
	// A left-edge swipe on Hive opens the drawer cleanly.
	h.tt.Drag(ui.Point{X: 14, Y: 300}, ui.Point{X: 130, Y: 304})
	h.tt.Advance(time.Second)
	if _, ok := h.tt.Find("Sidebar drawer"); !ok {
		t.Fatalf("left-edge swipe on Hive did not open Sidebar drawer; texts %q", h.tt.Texts())
	}
}

// TestPhoneAgentCompactPermissionCardLayout verifies that the phone Agent view
// removes the top switcher and status banner and docks the compact permission
// card directly above the composer with deny (×) on the left and always/once
// on the right.
func TestPhoneAgentCompactPermissionCardLayout(t *testing.T) {
	h := chatHarness(t)
	h.selectAgent("session-core", testSessionState("session-core"))
	h.selectTab(app.TabAgent)

	if _, ok := h.tt.Find("Switch session"); ok {
		t.Fatal("phone Agent view should not render the removed Switch session bar")
	}
	if _, ok := h.tt.Find("Agent state Core refactor"); ok {
		t.Fatal("phone Agent view should not render the removed status banner")
	}

	perm := boundsOf(t, h.tt, "Agent question "+testPermission().Title)
	composer := boundsOf(t, h.tt, AgentComposerLabel)
	if perm.Y+perm.H > composer.Y {
		t.Fatalf("permission card %v should dock above composer %v", perm, composer)
	}
	deny := boundsOf(t, h.tt, "Answer Run the test suite? with No thanks")
	always := boundsOf(t, h.tt, "Answer Run the test suite? with Allow for this session")
	once := boundsOf(t, h.tt, "Answer Run the test suite? with Allow this time")
	if deny.X+deny.W >= always.X || always.X+always.W > once.X {
		t.Fatalf("expected deny (%v) on left and always (%v) + once (%v) on right", deny, always, once)
	}
}
