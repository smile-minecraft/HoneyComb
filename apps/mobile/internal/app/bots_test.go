package app

import (
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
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

// botsChatBot is one custom bot the person created on this computer, which runs
// a session of its own.
func botsChatBot() BotSummary {
	return BotSummary{
		ID:          "bot-custom-roses",
		Kind:        BotKindCustom,
		Name:        "Roses",
		Status:      BotStatusOnline,
		SessionID:   "session-bot-roses",
		Agent:       "opencode",
		Description: "Reviews the migration plan.",
		Enabled:     true,
	}
}

func TestBotsStateMapsTheSessionOfACustomBot(t *testing.T) {
	state := NewBotsState()
	if err := state.ApplyBots([]BotSummary{botsChatBot()}); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	bot := state.Bots()[0]
	if !bot.HasSession() || bot.SessionID != "session-bot-roses" {
		t.Fatalf("bot session = %q, want the session the computer opened", bot.SessionID)
	}
	if bot.Agent != "opencode" || bot.Description == "" {
		t.Fatalf("bot = %+v, want the agent and the description of the bot", bot)
	}
	if !bot.Answers() {
		t.Fatal("an enabled custom bot answers nothing")
	}
	disabled := botsChatBot()
	disabled.Enabled = false
	if disabled.Answers() {
		t.Fatal("a disabled custom bot answers")
	}
	if !(BotSummary{Kind: BotKindDomain, DomainID: "domain-core"}).Answers() {
		t.Fatal("a domain bot serves nothing")
	}

	if !state.OwnsSession("session-bot-roses") {
		t.Fatal("the Bots tab does not hold the session of the bot it lists")
	}
	if state.OwnsSession("session-core") {
		t.Fatal("the Bots tab holds a session no bot runs")
	}
	selected, err := state.SelectSession("session-bot-roses")
	if err != nil {
		t.Fatalf("SelectSession: %v", err)
	}
	if selected.ID != "bot-custom-roses" {
		t.Fatalf("SelectSession opened %q, want the bot of that session", selected.ID)
	}
	if open, ok := state.Selected(); !ok || open.ID != "bot-custom-roses" {
		t.Fatalf("Selected = %+v (ok=%t), want the bot of that session", open, ok)
	}
	if _, err := state.SelectSession("session-missing"); !errors.Is(err, ErrUnknownBot) {
		t.Fatalf("SelectSession(unknown) = %v, want %v", err, ErrUnknownBot)
	}
}

func TestBotsStateStreamsTranscriptWithoutDoublingALine(t *testing.T) {
	state := NewBotsState()
	if err := state.ApplyBots([]BotSummary{botsChatBot()}); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	first := client.SessionMessage{ID: "m-1", SessionID: "session-bot-roses", Role: client.SessionRoleBot, Text: "The migration is green.", CreatedAt: testTime}
	state.SetMessages("session-bot-roses", []client.SessionMessage{first})
	// The event stream replays the line the transcript already holds.
	state.ApplyMessage(first)
	state.ApplyMessage(client.SessionMessage{ID: "m-2", SessionID: "session-bot-roses", Role: client.SessionRoleUser, Text: "Ship it.", CreatedAt: testTime})
	// A message of a session no listed bot runs is dropped.
	state.ApplyMessage(client.SessionMessage{ID: "m-3", SessionID: "session-core", Role: client.SessionRoleUser, Text: "Not a bot.", CreatedAt: testTime})

	messages := state.Messages("session-bot-roses")
	if len(messages) != 2 || messages[0].ID != "m-1" || messages[1].ID != "m-2" {
		t.Fatalf("messages = %+v, want the two lines once each", messages)
	}
	if got := state.Messages("session-core"); len(got) != 0 {
		t.Fatalf("a session no bot runs holds %+v", got)
	}
}

func TestBotsStateShowsTheLineBeingSentUntilTheBrokerStoresIt(t *testing.T) {
	state := NewBotsState()
	if err := state.ApplyBots([]BotSummary{botsChatBot()}); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	if _, err := state.Send("session-core", "hello"); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("Send to a session no bot runs = %v, want %v", err, ErrUnknownSession)
	}
	if _, err := state.Send("session-bot-roses", "   "); !errors.Is(err, ErrEmptyMessage) {
		t.Fatalf("Send(blank) = %v, want %v", err, ErrEmptyMessage)
	}
	disabled := NewBotsState()
	silent := botsChatBot()
	silent.Enabled = false
	if err := disabled.ApplyBots([]BotSummary{silent}); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	if _, err := disabled.Send("session-bot-roses", "hello"); !errors.Is(err, ErrBotSilent) {
		t.Fatalf("Send to a disabled bot = %v, want %v", err, ErrBotSilent)
	}

	request, err := state.Send("session-bot-roses", "  Check the migration  ")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if request.Text != "Check the migration" {
		t.Fatalf("Send text = %q, want the trimmed line", request.Text)
	}
	pendingID := state.BeginSend(request)
	if !state.Sending("session-bot-roses") {
		t.Fatal("the bot session is not sending while the line is pending")
	}
	lines := state.Messages("session-bot-roses")
	if len(lines) != 1 || lines[0].Text != "Check the migration" || lines[0].Role != client.SessionRoleUser {
		t.Fatalf("pending transcript = %+v, want the line the operator wrote", lines)
	}

	// The message the broker stored replaces the pending line, once.
	stored := client.SessionMessage{ID: "m-sent", SessionID: "session-bot-roses", Role: client.SessionRoleUser, Text: "Check the migration", CreatedAt: testTime}
	state.ConfirmSend("session-bot-roses", pendingID, stored)
	if state.Sending("session-bot-roses") {
		t.Fatal("the bot session is still sending after the broker stored the message")
	}
	lines = state.Messages("session-bot-roses")
	if len(lines) != 1 || lines[0].ID != "m-sent" {
		t.Fatalf("transcript after the send = %+v, want the stored message once", lines)
	}

	// A send the broker refused leaves no line behind.
	second := state.BeginSend(request)
	state.AbortSend("session-bot-roses", second)
	if state.Sending("session-bot-roses") {
		t.Fatal("a refused send stayed pending")
	}
	if got := len(state.Messages("session-bot-roses")); got != 1 {
		t.Fatalf("transcript after a refused send holds %d lines, want 1", got)
	}

	// A transcript that carries the line settles the pending one as well.
	third := state.BeginSend(request)
	state.SetMessages("session-bot-roses", []client.SessionMessage{stored})
	if state.Sending("session-bot-roses") {
		t.Fatal("the pending line outlived the transcript that carries it")
	}
	state.AbortSend("session-bot-roses", third)
}

func TestBotsStateAnswersAndStopsTheSessionOfABot(t *testing.T) {
	state := NewBotsState()
	if err := state.ApplyBots([]BotSummary{botsChatBot()}); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	if _, err := state.Answer("session-bot-roses", "ask-1", "once"); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("Answer with no state = %v, want %v", err, ErrUnknownSession)
	}
	if _, err := state.Stop("session-bot-roses"); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("Stop with no state = %v, want %v", err, ErrUnknownSession)
	}
	if err := state.SetState(client.SessionState{Status: client.SessionStatusRunning}); err == nil {
		t.Fatal("SetState accepted a state without a session id")
	}
	if err := state.SetState(client.SessionState{
		SessionID: "session-bot-roses", Status: client.SessionStatusAwaitingPermission,
		Permissions: []client.SessionPermission{{
			ID: "ask-1", Title: "Run the test suite?",
			Choices: []client.SessionPermissionChoice{{ID: "once", Name: "Allow once", Kind: "allow_once"}},
		}},
	}); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	questions := state.Questions("session-bot-roses")
	if len(questions) != 1 || questions[0].ID != "ask-1" {
		t.Fatalf("Questions = %+v, want the question the agent waits on", questions)
	}
	answer, err := state.Answer("session-bot-roses", "ask-1", "once")
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if answer.SessionID != "session-bot-roses" || answer.PermissionID != "ask-1" || answer.ChoiceID != "once" {
		t.Fatalf("answer = %+v, want the question echoed back", answer)
	}
	if _, err := state.Answer("session-bot-roses", "ask-missing", "once"); !errors.Is(err, ErrNoQuestion) {
		t.Fatalf("Answer(unknown question) = %v, want %v", err, ErrNoQuestion)
	}
	if _, err := state.Answer("session-bot-roses", "ask-1", "always"); !errors.Is(err, ErrUnknownChoice) {
		t.Fatalf("Answer(unknown choice) = %v, want %v", err, ErrUnknownChoice)
	}
	// A turn that waits for a person is still a turn, so the operator stops it
	// the same way as one that works.
	stop, err := state.Stop("session-bot-roses")
	if err != nil {
		t.Fatalf("Stop while awaiting a permission: %v", err)
	}
	if stop.SessionID != "session-bot-roses" {
		t.Fatalf("stop = %+v, want the turn of the bot session", stop)
	}
	// A bot that rests has nothing to stop.
	if err := state.SetState(client.SessionState{SessionID: "session-bot-roses", Status: client.SessionStatusIdle}); err != nil {
		t.Fatalf("SetState(idle): %v", err)
	}
	if _, err := state.Stop("session-bot-roses"); !errors.Is(err, ErrAgentNotRunning) {
		t.Fatalf("Stop while resting = %v, want %v", err, ErrAgentNotRunning)
	}
}

func TestBotsStateDecidesTheEscalationsABotRaised(t *testing.T) {
	state := NewBotsState()
	if err := state.ApplyBots([]BotSummary{botsChatBot()}); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	state.ApplyEscalations([]client.BotEscalation{
		{ID: "esc-1", BotID: "bot-custom-roses", Title: "Approve the rollout", Status: client.BotEscalationPending, CreatedAt: testTime},
		{ID: "esc-2", BotID: "bot-custom-roses", Title: "Approve the deploy", Status: client.BotEscalationApproved, Decision: client.BotEscalationApprove, CreatedAt: testTime},
	})
	// A new request takes the head of the list, as the computer lists them.
	state.ApplyEscalation(client.BotEscalation{ID: "esc-3", BotID: "bot-custom-roses", Title: "Approve the tag", Status: client.BotEscalationPending, CreatedAt: testTime})
	if got := state.Escalations(); len(got) != 3 || got[0].ID != "esc-3" {
		t.Fatalf("Escalations = %+v, want the newest request first", got)
	}
	pending := state.PendingEscalations()
	if len(pending) != 2 || pending[0].ID != "esc-3" || pending[1].ID != "esc-1" {
		t.Fatalf("PendingEscalations = %+v, want the two unanswered requests", pending)
	}
	decision, err := state.Decide("esc-1", BotDecisionApprove)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if decision.EscalationID != "esc-1" || decision.Decision != BotDecisionApprove {
		t.Fatalf("decision = %+v, want the approval of the card", decision)
	}
	if _, err := state.Decide("esc-2", BotDecisionReject); !errors.Is(err, ErrEscalationAnswered) {
		t.Fatalf("Decide(answered) = %v, want %v", err, ErrEscalationAnswered)
	}
	if _, err := state.Decide("esc-missing", BotDecisionApprove); !errors.Is(err, ErrUnknownEscalation) {
		t.Fatalf("Decide(unknown) = %v, want %v", err, ErrUnknownEscalation)
	}
	if _, err := state.Decide("esc-1", "maybe"); !errors.Is(err, ErrUnknownDecision) {
		t.Fatalf("Decide(unknown decision) = %v, want %v", err, ErrUnknownDecision)
	}
	// The decision the computer stored replaces the request it answers.
	state.ApplyEscalation(client.BotEscalation{ID: "esc-1", BotID: "bot-custom-roses", Title: "Approve the rollout", Status: client.BotEscalationApproved, Decision: client.BotEscalationApprove, CreatedAt: testTime})
	if got := len(state.PendingEscalations()); got != 1 {
		t.Fatalf("PendingEscalations = %d after the decision, want 1", got)
	}
}

func TestBotsStateDropsTheConversationOfARemovedBot(t *testing.T) {
	state := NewBotsState()
	if err := state.ApplyBots([]BotSummary{botsChatBot()}); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	state.SetMessages("session-bot-roses", []client.SessionMessage{{ID: "m-1", SessionID: "session-bot-roses", Role: client.SessionRoleBot, Text: "The migration is green.", CreatedAt: testTime}})
	if err := state.SetState(client.SessionState{SessionID: "session-bot-roses", Status: client.SessionStatusRunning}); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	request, err := state.Send("session-bot-roses", "Check the migration")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	state.BeginSend(request)

	// The bot the operator removed on the computer takes its conversation with
	// it: a transcript of a session no bot runs would outlive the bot.
	if err := state.ApplyBots(nil); err != nil {
		t.Fatalf("ApplyBots(empty): %v", err)
	}
	if got := state.Messages("session-bot-roses"); len(got) != 0 {
		t.Fatalf("transcript after the bot left = %+v, want nothing", got)
	}
	if _, ok := state.StateOf("session-bot-roses"); ok {
		t.Fatal("the live state outlived the bot that left")
	}
	if state.Sending("session-bot-roses") {
		t.Fatal("a pending line outlived the bot that left")
	}
	if state.OwnsSession("session-bot-roses") {
		t.Fatal("the Bots tab still holds the session of the bot that left")
	}
}
