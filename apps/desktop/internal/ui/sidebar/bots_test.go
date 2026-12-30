package sidebar

import (
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// botConfig builds a bot list of the bots a user designed: a running one, one
// that waits for a decision, one whose last turn failed, one that rests and one
// with no session at all. None of them is built in and none needs a domain.
func botConfig() Config {
	return Config{
		Bots: []BotDM{
			{ID: "bot-running", Title: "Reviewer", Detail: "reviews changes", Kind: BotKindNative, Status: BotStatusRunning, Unread: 1},
			{ID: "bot-waiting", Title: "Planner", Kind: BotKindNative, Domain: "work", Status: BotStatusAwaitingDecision},
			{ID: "bot-failed", Title: "Shipper", Kind: BotKindNative, Status: BotStatusFailed},
			{ID: "bot-idle", Title: "Notetaker", Kind: BotKindNative, Status: BotStatusIdle},
			{ID: "bot-quiet", Title: "Sleeper", Kind: BotKindNative},
		},
	}
}

// TestBotStatusLightFollowsTheLiveStatus proves the dot of a bot row is the live
// status of the bot and not a fixed online flag.
func TestBotStatusLightFollowsTheLiveStatus(t *testing.T) {
	c := newTestController(t, botConfig())
	if _, err := c.SetMode(rail.ModeBotDM); err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	section := c.Sections()[0]
	cases := []struct {
		id        string
		wantToken string
		wantState string
	}{
		{"bot-running", TokenStatusSuccess, BotStatusRunning},
		{"bot-waiting", TokenAccentHoney, BotStatusAwaitingDecision},
		{"bot-failed", TokenSignalRed, BotStatusFailed},
		{"bot-idle", TokenTextMuted, BotStatusIdle},
		{"bot-quiet", "", ""},
	}
	for _, tc := range cases {
		row := rowByID(t, section, tc.id)
		if row.DotToken != tc.wantToken {
			t.Errorf("bot %q dot token = %q, want %q", tc.id, row.DotToken, tc.wantToken)
		}
		if row.Status != tc.wantState {
			t.Errorf("bot %q status = %q, want %q", tc.id, row.Status, tc.wantState)
		}
	}
}

// TestBotRowKeepsTheOptionalDomainLabel proves the domain of a bot is the label
// the user picked: it is carried on the row and searchable, and a bot without one
// is an ordinary bot rather than an unfiled one.
func TestBotRowKeepsTheOptionalDomainLabel(t *testing.T) {
	c := newTestController(t, botConfig())
	if _, err := c.SetMode(rail.ModeBotDM); err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	section := c.Sections()[0]
	if got := rowByID(t, section, "bot-waiting").Domain; got != "work" {
		t.Errorf("domain = %q, want the label the user picked", got)
	}
	if got := rowByID(t, section, "bot-running").Domain; got != "" {
		t.Errorf("domain = %q, want an ordinary bot to carry no domain", got)
	}
	c.SetSearch("work")
	rows := c.Sections()[0].Rows
	if len(rows) != 1 || rows[0].ID != "bot-waiting" {
		t.Fatalf("rows = %+v, want the bot filed under the searched label", rows)
	}
}

// TestBotListShipsNoBuiltInBot proves the bot list renders only the bots the
// config carries: a sidebar with no bot renders an empty bot section, so no
// built-in bot and no domain group is invented for the user.
func TestBotListShipsNoBuiltInBot(t *testing.T) {
	c := newTestController(t, Config{})
	if _, err := c.SetMode(rail.ModeBotDM); err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	sections := c.Sections()
	if len(sections) != 1 {
		t.Fatalf("got %d sections, want the one bot section", len(sections))
	}
	if len(sections[0].Rows) != 0 {
		t.Errorf("rows = %+v, want no built-in bot", sections[0].Rows)
	}
	if sections[0].Section != SectionBots || sections[0].Title != BotSectionTitle {
		t.Errorf("section = %q/%q, want %q/%q", sections[0].Section, sections[0].Title, SectionBots, BotSectionTitle)
	}
}

// TestAddBotSlotIsReservedNotListed proves the add bot row is a slot a renderer
// places after the list: it never joins the rendered bot list, and selecting it
// asks the shell to open the editor of a new bot.
func TestAddBotSlotIsReservedNotListed(t *testing.T) {
	c := newTestController(t, botConfig())
	if _, err := c.SetMode(rail.ModeBotDM); err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	for _, row := range c.Sections()[0].Rows {
		if row.ID == BotAddRowID || row.Kind == RowKindBotAdd {
			t.Fatalf("row %+v is listed, want the add slot reserved beside the list", row)
		}
	}
	slot := c.AddBotRow()
	if slot.ID != BotAddRowID || slot.Kind != RowKindBotAdd || slot.Section != SectionBots {
		t.Errorf("add slot = %+v, want the reserved add bot row", slot)
	}
	if slot.Title != BotAddTitle || slot.Icon != IconPlus {
		t.Errorf("add slot title = %q icon = %q, want %q/%q", slot.Title, slot.Icon, BotAddTitle, IconPlus)
	}
	if !IsIconKey(slot.Icon) {
		t.Errorf("add slot icon %q is not a sidebar icon key", slot.Icon)
	}
	if slot.Foreground != TokenTextMuted || slot.Background != TokenBgSidebar {
		t.Errorf("add slot colours = %q/%q, want the muted resting row", slot.Foreground, slot.Background)
	}
	events, err := c.Select(BotAddRowID)
	if err != nil {
		t.Fatalf("Select(add slot) returned an unexpected error: %v", err)
	}
	if len(events) != 1 || events[0].Kind != NavigationAddBot || events[0].ChannelID != BotAddRowID {
		t.Fatalf("events = %+v, want the add bot navigation", events)
	}
	if c.SelectedID() != "" {
		t.Errorf("selection = %q, want the add slot to leave the selection alone", c.SelectedID())
	}
	if _, err := c.SetMode(rail.ModeProject); err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	if _, err := c.Select(BotAddRowID); err == nil {
		t.Error("selecting the add slot in project mode must fail")
	}
}

// TestUpdateBotStatusRelightsTheRow proves a live status update relights the row
// of the bot without reloading the list, and that an unknown bot or status is
// refused instead of cached.
func TestUpdateBotStatusRelightsTheRow(t *testing.T) {
	c := newTestController(t, botConfig())
	if _, err := c.SetMode(rail.ModeBotDM); err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	if err := c.UpdateBotStatus("bot-quiet", BotStatusRunning); err != nil {
		t.Fatalf("UpdateBotStatus returned an unexpected error: %v", err)
	}
	row := rowByID(t, c.Sections()[0], "bot-quiet")
	if row.Status != BotStatusRunning || row.DotToken != TokenStatusSuccess {
		t.Errorf("row = %+v, want a running status light", row)
	}
	if row.Title != "Sleeper" || row.Icon != IconBot {
		t.Errorf("row = %+v, want the rest of the row untouched", row)
	}
	if err := c.UpdateBotStatus("bot-quiet", "bogus"); err == nil {
		t.Error("an unknown status must be refused")
	}
	if err := c.UpdateBotStatus("bot-missing", BotStatusIdle); err == nil {
		t.Error("an unknown bot must be refused")
	}
	if got := rowByID(t, c.Sections()[0], "bot-quiet"); got.Status != BotStatusRunning {
		t.Errorf("status = %q, want the refused update to leave the row alone", got.Status)
	}
}

// TestUpdateBotUnreadKeepsTheStatus proves the unread badge and the live status
// of one bot are independent updates of the same row.
func TestUpdateBotUnreadKeepsTheStatus(t *testing.T) {
	c := newTestController(t, botConfig())
	if _, err := c.SetMode(rail.ModeBotDM); err != nil {
		t.Fatalf("SetMode returned an unexpected error: %v", err)
	}
	if err := c.UpdateBotUnread("bot-failed", 4); err != nil {
		t.Fatalf("UpdateBotUnread returned an unexpected error: %v", err)
	}
	row := rowByID(t, c.Sections()[0], "bot-failed")
	if row.Badge.Count != 4 || row.Badge.Label != "4" {
		t.Errorf("badge = %+v, want the unread count 4", row.Badge)
	}
	if row.Status != BotStatusFailed || row.DotToken != TokenSignalRed {
		t.Errorf("row = %+v, want the failed status light kept", row)
	}
	if err := c.UpdateBotStatus("bot-failed", BotStatusIdle); err != nil {
		t.Fatalf("UpdateBotStatus returned an unexpected error: %v", err)
	}
	row = rowByID(t, c.Sections()[0], "bot-failed")
	if row.Badge.Count != 4 || row.DotToken != TokenTextMuted {
		t.Errorf("row = %+v, want the unread count kept and the dot muted", row)
	}
}

// TestBotAndSessionValidationRefusesUnknownVocabulary proves a bot of an unknown
// kind or status and a session of an unknown kind are refused when the list is
// built, so a newer daemon cannot silently render a state the sidebar cannot show.
func TestBotAndSessionValidationRefusesUnknownVocabulary(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{"unknown bot kind", Config{Bots: []BotDM{{ID: "b1", Title: "Bot", Kind: "robot"}}}},
		{"unknown bot status", Config{Bots: []BotDM{{ID: "b1", Title: "Bot", Status: "sleeping"}}}},
		{"unknown session kind", Config{Sessions: []Session{{ID: "s1", Title: "Session", Tier: protocol.TierLead, Kind: "thread"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewController(tc.cfg); err == nil {
				t.Fatal("NewController accepted an unknown value")
			} else if !strings.Contains(err.Error(), "unknown") {
				t.Errorf("error = %v, want it to name the unknown value", err)
			}
		})
	}
	valid := Config{
		Bots: []BotDM{
			{ID: "b1", Title: "Bot", Kind: BotKindNative, Status: BotStatusIdle},
			{ID: "b2", Title: "Bridge", Kind: BotKindAdapter, Online: true},
		},
		Sessions: []Session{
			{ID: "s1", Title: "Project session", Tier: protocol.TierLead, Kind: SessionKindProject},
			{ID: "s2", Title: "Bot session", Tier: protocol.TierBot, Kind: SessionKindBot},
		},
	}
	if _, err := NewController(valid); err != nil {
		t.Fatalf("NewController refused a valid list: %v", err)
	}
}
