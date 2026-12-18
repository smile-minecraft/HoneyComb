package app

import (
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestBotsStateListsAndSelects(t *testing.T) {
	state := NewBotsState()
	if len(state.Bots()) != 0 {
		t.Fatalf("fresh state lists %d bots, want 0", len(state.Bots()))
	}
	if _, ok := state.Selected(); ok {
		t.Fatal("fresh state has a selection")
	}
	if err := state.ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	bots := state.Bots()
	if len(bots) != 2 {
		t.Fatalf("Bots = %d entries, want 2", len(bots))
	}
	if bots[0].ID != "bot-domain-core" || bots[1].ID != "bot-custom-review" {
		t.Fatalf("Bots order = %q, %q", bots[0].ID, bots[1].ID)
	}

	if err := state.Select("bot-custom-review"); err != nil {
		t.Fatalf("Select: %v", err)
	}
	selected, ok := state.Selected()
	if !ok || selected.ID != "bot-custom-review" {
		t.Fatalf("Selected = %+v (ok=%t)", selected, ok)
	}
	rows := state.Rows()
	if len(rows) != 2 {
		t.Fatalf("Rows = %d entries, want 2", len(rows))
	}
	for _, row := range rows {
		wantSelected := row.Bot.ID == "bot-custom-review"
		if row.Selected != wantSelected {
			t.Errorf("row %q selected = %t, want %t", row.Bot.ID, row.Selected, wantSelected)
		}
	}
	if rows[0].Accent != TokenAccentHoney {
		t.Errorf("domain bot accent = %q, want %q", rows[0].Accent, TokenAccentHoney)
	}
	if rows[1].Accent != TokenAccentBot {
		t.Errorf("custom bot accent = %q, want %q", rows[1].Accent, TokenAccentBot)
	}
	if rows[0].StatusToken != TokenStatusSuccess {
		t.Errorf("online status token = %q, want %q", rows[0].StatusToken, TokenStatusSuccess)
	}
	if rows[1].StatusToken != TokenStatusReview {
		t.Errorf("busy status token = %q, want %q", rows[1].StatusToken, TokenStatusReview)
	}
	if rows[0].UnreadToken != TokenSignalRed {
		t.Errorf("unread token = %q, want %q", rows[0].UnreadToken, TokenSignalRed)
	}

	if err := state.Select("bot-missing"); !errors.Is(err, ErrUnknownBot) {
		t.Fatalf("Select(unknown) = %v, want %v", err, ErrUnknownBot)
	}
	if selected, ok := state.Selected(); !ok || selected.ID != "bot-custom-review" {
		t.Fatal("a rejected selection changed the selected bot")
	}
}

func TestBotsStateSelectionAndDraftsAcrossRefreshes(t *testing.T) {
	state := NewBotsState()
	if err := state.ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	if err := state.Select("bot-domain-core"); err != nil {
		t.Fatalf("Select: %v", err)
	}
	if err := state.SetDraft("bot-domain-core", "  ship the companion core  "); err != nil {
		t.Fatalf("SetDraft: %v", err)
	}
	if got := state.Draft("bot-domain-core"); got != "  ship the companion core  " {
		t.Fatalf("Draft = %q", got)
	}
	rows := state.Rows()
	if rows[0].Draft != "  ship the companion core  " {
		t.Fatalf("row draft = %q", rows[0].Draft)
	}

	// A refresh that still contains the selected bot keeps selection and draft.
	if err := state.ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots refresh: %v", err)
	}
	if selected, ok := state.Selected(); !ok || selected.ID != "bot-domain-core" {
		t.Fatal("selection was dropped by a refresh that still lists the bot")
	}
	if got := state.Draft("bot-domain-core"); got == "" {
		t.Fatal("draft was dropped by a refresh that still lists the bot")
	}

	// A refresh that removes the bot clears both.
	if err := state.ApplyBots(testBots()[1:]); err != nil {
		t.Fatalf("ApplyBots shrink: %v", err)
	}
	if _, ok := state.Selected(); ok {
		t.Fatal("selection survived the removal of its bot")
	}
	if got := state.Draft("bot-domain-core"); got != "" {
		t.Fatalf("draft %q survived the removal of its bot", got)
	}
}

func TestBotsStateSendsTrimmedDraft(t *testing.T) {
	state := NewBotsState()
	if err := state.ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	if err := state.SetDraft("bot-custom-review", "   "); err != nil {
		t.Fatalf("SetDraft: %v", err)
	}
	if _, err := state.SendDraft("bot-custom-review"); !errors.Is(err, ErrEmptyDraft) {
		t.Fatalf("SendDraft(blank) = %v, want %v", err, ErrEmptyDraft)
	}
	if got := state.Draft("bot-custom-review"); got != "   " {
		t.Fatalf("blank draft was changed to %q", got)
	}
	if err := state.SetDraft("bot-custom-review", "  review the diff  "); err != nil {
		t.Fatalf("SetDraft: %v", err)
	}
	sent, err := state.SendDraft("bot-custom-review")
	if err != nil {
		t.Fatalf("SendDraft: %v", err)
	}
	if sent != "review the diff" {
		t.Fatalf("SendDraft = %q", sent)
	}
	if got := state.Draft("bot-custom-review"); got != "" {
		t.Fatalf("draft after send = %q, want empty", got)
	}
	if _, err := state.SendDraft("bot-missing"); !errors.Is(err, ErrUnknownBot) {
		t.Fatalf("SendDraft(unknown) = %v, want %v", err, ErrUnknownBot)
	}
	if err := state.SetDraft("bot-missing", "hello"); !errors.Is(err, ErrUnknownBot) {
		t.Fatalf("SetDraft(unknown) = %v, want %v", err, ErrUnknownBot)
	}
}

func TestBotsStateRejectsInvalidBotLists(t *testing.T) {
	cases := []struct {
		name string
		bots []BotSummary
	}{
		{
			name: "empty id",
			bots: []BotSummary{{Kind: BotKindCustom, Name: "Review Buddy", Status: BotStatusOnline}},
		},
		{
			name: "empty name",
			bots: []BotSummary{{ID: "bot-1", Kind: BotKindCustom, Status: BotStatusOnline}},
		},
		{
			name: "unknown kind",
			bots: []BotSummary{{ID: "bot-1", Kind: BotKind("swarm"), Name: "Swarm", Status: BotStatusOnline}},
		},
		{
			name: "unknown status",
			bots: []BotSummary{{ID: "bot-1", Kind: BotKindCustom, Name: "Buddy", Status: BotStatus("sleeping")}},
		},
		{
			name: "domain bot without domain",
			bots: []BotSummary{{ID: "bot-1", Kind: BotKindDomain, Name: "Core Lead", Status: BotStatusOnline}},
		},
		{
			name: "duplicate id",
			bots: []BotSummary{
				{ID: "bot-1", Kind: BotKindCustom, Name: "First", Status: BotStatusOnline},
				{ID: "bot-1", Kind: BotKindCustom, Name: "Second", Status: BotStatusOnline},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := NewBotsState()
			if err := state.ApplyBots(testBots()); err != nil {
				t.Fatalf("ApplyBots: %v", err)
			}
			if err := state.ApplyBots(tc.bots); !errors.Is(err, ErrInvalidBot) {
				t.Fatalf("ApplyBots error = %v, want %v", err, ErrInvalidBot)
			}
			if got := len(state.Bots()); got != 2 {
				t.Fatalf("a rejected list replaced the bot list with %d entries", got)
			}
		})
	}
}

func TestBotsStateUnreadBadge(t *testing.T) {
	state := NewBotsState()
	if err := state.ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	if got := state.BadgeLabel(); got != "" {
		t.Fatalf("BadgeLabel with no snapshot = %q, want empty", got)
	}
	if err := state.ApplyBadge(testBadge()); err != nil {
		t.Fatalf("ApplyBadge: %v", err)
	}
	if got := state.TotalUnread(); got != 7 {
		t.Fatalf("TotalUnread = %d, want 7", got)
	}
	if got := state.BadgeLabel(); got != "7" {
		t.Fatalf("BadgeLabel = %q, want 7", got)
	}
	if !state.ShowsAlert() {
		t.Fatal("ShowsAlert = false, want true")
	}
	if got := state.Unread("bot-domain-core"); got != 5 {
		t.Fatalf("domain bot unread = %d, want 5", got)
	}
	if got := state.Unread("bot-custom-review"); got != 2 {
		t.Fatalf("custom bot unread = %d, want 2", got)
	}
	if got := state.Unread("bot-missing"); got != 0 {
		t.Fatalf("unknown bot unread = %d, want 0", got)
	}
	rows := state.Rows()
	if rows[0].Unread != 5 || rows[1].Unread != 2 {
		t.Fatalf("row unread = %d, %d, want 5, 2", rows[0].Unread, rows[1].Unread)
	}

	// A domain bot whose domain is absent from the snapshot reads zero.
	other := NewBotsState()
	if err := other.ApplyBots([]BotSummary{{
		ID: "bot-domain-other", Kind: BotKindDomain, Name: "Other Lead",
		DomainID: "domain-other", Status: BotStatusOffline,
	}}); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	if err := other.ApplyBadge(testBadge()); err != nil {
		t.Fatalf("ApplyBadge: %v", err)
	}
	if got := other.Unread("bot-domain-other"); got != 0 {
		t.Fatalf("unread of a domain outside the snapshot = %d, want 0", got)
	}
	if got := other.Rows()[0].StatusToken; got != TokenTextMuted {
		t.Fatalf("offline status token = %q, want %q", got, TokenTextMuted)
	}

	// Large counters render as 99+.
	big := protocol.NotificationBadgeState{TotalUnread: 150, UpdatedAt: testTime}
	if err := state.ApplyBadge(big); err != nil {
		t.Fatalf("ApplyBadge(big): %v", err)
	}
	if got := state.BadgeLabel(); got != "99+" {
		t.Fatalf("BadgeLabel = %q, want 99+", got)
	}
	if state.ShowsAlert() {
		t.Fatal("ShowsAlert = true for a snapshot without an alert")
	}

	// A snapshot that fails protocol validation leaves the counter unchanged.
	if err := state.ApplyBadge(protocol.NotificationBadgeState{TotalUnread: 3}); err == nil {
		t.Fatal("ApplyBadge accepted a snapshot without a timestamp")
	}
	if got := state.TotalUnread(); got != 150 {
		t.Fatalf("TotalUnread = %d after a rejected snapshot, want 150", got)
	}
}
