package daemonlink

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// botDaemon serves every native bot method and records what the link sent, so a
// test can check both the method and the payload of each call.
func botDaemon(t *testing.T) (*Link, map[string]map[string]any) {
	t.Helper()
	sent := map[string]map[string]any{}
	link := fakeDaemon(t, func(method string, params map[string]any) (any, map[string]any) {
		sent[method] = params
		switch method {
		case MethodBotList:
			return []map[string]any{{
				"id": "bot-1", "kind": BotKindNative, "name": "Reviewer", "description": "reviews changes",
				"domain": "work", "enabled": true, "status": BotStatusIdle, "sessionId": "sess-bot",
			}}, nil
		case MethodBotGet, MethodBotReset:
			return map[string]any{"id": params["id"], "kind": BotKindNative, "name": "Reviewer"}, nil
		case MethodBotCreate:
			return map[string]any{"id": "bot-2", "kind": BotKindNative, "name": params["name"]}, nil
		case MethodBotUpdate:
			return map[string]any{"id": params["id"], "kind": BotKindNative, "name": "Renamed"}, nil
		case MethodBotDelete:
			return map[string]any{"deleted": true}, nil
		case MethodBotEscalate:
			return map[string]any{"id": "esc-1", "botId": params["botId"], "status": BotEscalationPending}, nil
		case MethodBotEscalationList:
			return []map[string]any{{"id": "esc-1", "botId": "bot-1", "status": BotEscalationPending}}, nil
		case MethodBotEscalationDecide:
			return map[string]any{
				"id": params["escalationId"], "botId": "bot-1", "status": BotEscalationApproved, "decision": params["decision"],
			}, nil
		}
		return nil, nil
	})
	return link, sent
}

// TestBotRPCsReachTheNativeMethods walks every native bot call and checks the
// method the link sends and the payload it sends with it.
func TestBotRPCsReachTheNativeMethods(t *testing.T) {
	ctx := context.Background()
	link, sent := botDaemon(t)

	bots, err := link.Bots(ctx, BotListFilter{Domain: "work"})
	if err != nil {
		t.Fatalf("Bots: %v", err)
	}
	if len(bots) != 1 || bots[0].ID != "bot-1" || bots[0].DisplayName() != "Reviewer" || !bots[0].IsNative() {
		t.Fatalf("bots = %+v, want the bot the daemon stored", bots)
	}
	if sent[MethodBotList]["domain"] != "work" {
		t.Errorf("bot.list params = %+v, want the domain filter", sent[MethodBotList])
	}

	bot, err := link.Bot(ctx, "bot-1")
	if err != nil {
		t.Fatalf("Bot: %v", err)
	}
	if bot.ID != "bot-1" || sent[MethodBotGet]["id"] != "bot-1" {
		t.Errorf("bot.get = %+v params %+v, want bot-1", bot, sent[MethodBotGet])
	}

	enabled := true
	created, err := link.CreateBot(ctx, BotCreate{Name: "Planner", Description: "plans the day", Enabled: &enabled})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	if created.ID != "bot-2" || sent[MethodBotCreate]["name"] != "Planner" || sent[MethodBotCreate]["enabled"] != true {
		t.Errorf("bot.create = %+v params %+v, want the name and the enabled flag", created, sent[MethodBotCreate])
	}

	name := "Renamed"
	updated, err := link.UpdateBot(ctx, BotUpdate{ID: "bot-1", Name: &name})
	if err != nil {
		t.Fatalf("UpdateBot: %v", err)
	}
	if updated.Name != "Renamed" || sent[MethodBotUpdate]["id"] != "bot-1" || sent[MethodBotUpdate]["name"] != "Renamed" {
		t.Errorf("bot.update = %+v params %+v, want the new name", updated, sent[MethodBotUpdate])
	}
	if _, carried := sent[MethodBotUpdate]["domain"]; carried {
		t.Errorf("bot.update params = %+v, want a nil field left out of the payload", sent[MethodBotUpdate])
	}

	if err := link.DeleteBot(ctx, "bot-1"); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	if sent[MethodBotDelete]["id"] != "bot-1" {
		t.Errorf("bot.delete params = %+v, want bot-1", sent[MethodBotDelete])
	}

	reset, err := link.ResetBot(ctx, "bot-1")
	if err != nil {
		t.Fatalf("ResetBot: %v", err)
	}
	if reset.ID != "bot-1" || sent[MethodBotReset]["id"] != "bot-1" {
		t.Errorf("bot.reset = %+v params %+v, want bot-1", reset, sent[MethodBotReset])
	}

	escalation, err := link.EscalateBot(ctx, BotEscalate{BotID: "bot-1", Title: "Ship it?", Options: []string{"yes", "no"}})
	if err != nil {
		t.Fatalf("EscalateBot: %v", err)
	}
	if escalation.ID != "esc-1" || !escalation.Pending() || sent[MethodBotEscalate]["botId"] != "bot-1" {
		t.Errorf("bot.escalate = %+v params %+v, want a pending escalation of bot-1", escalation, sent[MethodBotEscalate])
	}

	escalations, err := link.BotEscalations(ctx, BotEscalationFilter{BotID: "bot-1", Limit: 10})
	if err != nil {
		t.Fatalf("BotEscalations: %v", err)
	}
	if len(escalations) != 1 || escalations[0].BotID != "bot-1" || sent[MethodBotEscalationList]["botId"] != "bot-1" {
		t.Errorf("bot.escalation.list = %+v params %+v, want the escalations of bot-1", escalations, sent[MethodBotEscalationList])
	}

	decided, err := link.DecideBotEscalation(ctx, BotEscalationDecision{
		EscalationID: "esc-1", Decision: BotEscalationApprove, Note: "go ahead",
	})
	if err != nil {
		t.Fatalf("DecideBotEscalation: %v", err)
	}
	if decided.Status != BotEscalationApproved || decided.Pending() || decided.Decision != BotEscalationApprove {
		t.Errorf("decided escalation = %+v, want an approved escalation", decided)
	}
	if sent[MethodBotEscalationDecide]["escalationId"] != "esc-1" || sent[MethodBotEscalationDecide]["decision"] != BotEscalationApprove {
		t.Errorf("bot.escalation.decide params = %+v, want the escalation and the decision", sent[MethodBotEscalationDecide])
	}
}

// TestBotCallsRefuseAnIncompleteRequest proves a call that names no bot, no
// name or no decision never reaches the daemon: the daemon ships no bot of its
// own, so an incomplete request has nothing to fall back on.
func TestBotCallsRefuseAnIncompleteRequest(t *testing.T) {
	ctx := context.Background()
	link, sent := botDaemon(t)
	cases := []struct {
		name string
		call func() error
	}{
		{"bot.get without an id", func() error { _, err := link.Bot(ctx, "  "); return err }},
		{"bot.create without a name", func() error { _, err := link.CreateBot(ctx, BotCreate{}); return err }},
		{"bot.update without an id", func() error { _, err := link.UpdateBot(ctx, BotUpdate{}); return err }},
		{"bot.delete without an id", func() error { return link.DeleteBot(ctx, "") }},
		{"bot.reset without an id", func() error { _, err := link.ResetBot(ctx, ""); return err }},
		{"bot.escalate without a bot", func() error { _, err := link.EscalateBot(ctx, BotEscalate{}); return err }},
		{"bot.escalation.decide without an escalation", func() error {
			_, err := link.DecideBotEscalation(ctx, BotEscalationDecision{Decision: BotEscalationApprove})
			return err
		}},
		{"bot.escalation.decide without a decision", func() error {
			_, err := link.DecideBotEscalation(ctx, BotEscalationDecision{EscalationID: "esc-1"})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, ErrIncompleteBotRequest) {
				t.Errorf("error = %v, want %v", err, ErrIncompleteBotRequest)
			}
		})
	}
	if len(sent) != 0 {
		t.Errorf("the daemon was asked %v, want no call for an incomplete request", sent)
	}
}

// TestDecodeBotEventReadsEveryBotEvent proves the four bot events of the gateway
// stream decode into the state a host caches, and that every other event is
// passed over.
func TestDecodeBotEventReadsEveryBotEvent(t *testing.T) {
	stamp := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name   string
		event  Event
		wantOK bool
		check  func(t *testing.T, got BotEvent)
	}{
		{
			name: "bot updated",
			event: Event{Type: BotEventUpdated, Seq: 7, Timestamp: stamp, Payload: json.RawMessage(
				`{"id":"bot-1","kind":"native","name":"Reviewer","domain":"work","status":"running"}`)},
			wantOK: true,
			check: func(t *testing.T, got BotEvent) {
				if got.Bot.ID != "bot-1" || got.Bot.Name != "Reviewer" || got.Bot.Status != BotStatusRunning {
					t.Errorf("bot = %+v, want the bot the event carried", got.Bot)
				}
				if got.BotID != "bot-1" || got.Seq != 7 || !got.Timestamp.Equal(stamp) {
					t.Errorf("event = %+v, want the bot id, the sequence and the timestamp", got)
				}
			},
		},
		{
			name: "bot updated under a wrapper",
			event: Event{Type: BotEventUpdated, Payload: json.RawMessage(
				`{"bot":{"id":"bot-2","kind":"native","name":"Planner"}}`)},
			wantOK: true,
			check: func(t *testing.T, got BotEvent) {
				if got.Bot.ID != "bot-2" || got.Bot.Name != "Planner" {
					t.Errorf("bot = %+v, want the wrapped bot", got.Bot)
				}
			},
		},
		{
			name:   "bot deleted",
			event:  Event{Type: BotEventDeleted, Payload: json.RawMessage(`{"id":"bot-1"}`)},
			wantOK: true,
			check: func(t *testing.T, got BotEvent) {
				if got.BotID != "bot-1" {
					t.Errorf("bot id = %q, want bot-1", got.BotID)
				}
			},
		},
		{
			name:   "bot deleted with a bot id field",
			event:  Event{Type: BotEventDeleted, Payload: json.RawMessage(`{"botId":"bot-3"}`)},
			wantOK: true,
			check: func(t *testing.T, got BotEvent) {
				if got.BotID != "bot-3" {
					t.Errorf("bot id = %q, want bot-3", got.BotID)
				}
			},
		},
		{
			name: "escalation created",
			event: Event{Type: BotEventEscalationCreated, Payload: json.RawMessage(
				`{"id":"esc-1","botId":"bot-1","title":"Ship it?","status":"pending"}`)},
			wantOK: true,
			check: func(t *testing.T, got BotEvent) {
				if got.Escalation.ID != "esc-1" || got.Escalation.BotID != "bot-1" || !got.Escalation.Pending() {
					t.Errorf("escalation = %+v, want a pending escalation of bot-1", got.Escalation)
				}
				if got.BotID != "bot-1" {
					t.Errorf("bot id = %q, want the bot that raised it", got.BotID)
				}
			},
		},
		{
			name: "escalation decided",
			event: Event{Type: BotEventEscalationDecided, Payload: json.RawMessage(
				`{"escalation":{"id":"esc-1","botId":"bot-1","status":"approved","decision":"approve"}}`)},
			wantOK: true,
			check: func(t *testing.T, got BotEvent) {
				if got.Escalation.Status != BotEscalationApproved || got.Escalation.Pending() {
					t.Errorf("escalation = %+v, want the approved escalation", got.Escalation)
				}
			},
		},
		{name: "session event", event: Event{Type: "session.message", Payload: json.RawMessage(`{"id":"s"}`)}, wantOK: false},
		{name: "bot updated without an id", event: Event{Type: BotEventUpdated, Payload: json.RawMessage(`{"name":"Nameless"}`)}, wantOK: false},
		{name: "bot deleted without an id", event: Event{Type: BotEventDeleted, Payload: json.RawMessage(`{}`)}, wantOK: false},
		{name: "escalation without an id", event: Event{Type: BotEventEscalationCreated, Payload: json.RawMessage(`{"botId":"bot-1"}`)}, wantOK: false},
		{name: "empty payload", event: Event{Type: BotEventUpdated}, wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DecodeBotEvent(tc.event)
			if ok != tc.wantOK {
				t.Fatalf("DecodeBotEvent(%s) ok = %v, want %v", tc.event.Type, ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if got.Kind != tc.event.Type {
				t.Errorf("kind = %q, want %q", got.Kind, tc.event.Type)
			}
			tc.check(t, got)
		})
	}
}

// TestForwardBotEventsPassesTheBotEventsOn proves the stream a host follows
// carries the bot events in order and nothing else, and closes with its source.
func TestForwardBotEventsPassesTheBotEventsOn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan Event, 4)
	forwarded := ForwardBotEvents(ctx, events)
	events <- Event{Type: "session.message", Seq: 1}
	events <- Event{Type: BotEventUpdated, Seq: 2, Payload: json.RawMessage(`{"id":"bot-1","name":"Reviewer"}`)}
	events <- Event{Type: "notifications.push", Seq: 3}
	events <- Event{Type: BotEventDeleted, Seq: 4, Payload: json.RawMessage(`{"id":"bot-1"}`)}
	close(events)

	var got []BotEvent
	for event := range forwarded {
		got = append(got, event)
	}
	if len(got) != 2 {
		t.Fatalf("forwarded %d events, want the two bot events", len(got))
	}
	if got[0].Kind != BotEventUpdated || got[0].Bot.ID != "bot-1" || got[0].Seq != 2 {
		t.Errorf("first event = %+v, want the bot.updated event", got[0])
	}
	if got[1].Kind != BotEventDeleted || got[1].BotID != "bot-1" || got[1].Seq != 4 {
		t.Errorf("second event = %+v, want the bot.deleted event", got[1])
	}
}

// TestForwardBotEventsStopsWithItsContext proves a host that leaves stops the
// forwarder instead of leaking the goroutine.
func TestForwardBotEventsStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	events := make(chan Event)
	forwarded := ForwardBotEvents(ctx, events)
	cancel()
	select {
	case _, open := <-forwarded:
		if open {
			t.Fatal("the forwarder delivered an event after the context ended")
		}
	case <-time.After(time.Second):
		t.Fatal("the forwarder did not stop when its context ended")
	}
}

// TestSidebarSessionsDropBotSessions proves a session a bot runs never joins the
// project session list of the sidebar, while the project sessions stay.
func TestSidebarSessionsDropBotSessions(t *testing.T) {
	sessions := []Session{
		{ID: "sess-project", Title: "Fix the sidebar", Tier: "lead", Kind: SessionKindProject},
		{ID: "sess-bot", Title: "Reviewer", Tier: "bot", Kind: SessionKindBot, BotID: "bot-1"},
		{ID: "sess-legacy", Title: "Earlier daemon", Tier: "subagent"},
	}
	rows := SidebarSessions(sessions, protocol.NotificationBadgeState{ByChannel: map[string]int64{"sess-bot": 3}})
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want the two project sessions", rows)
	}
	for _, row := range rows {
		if row.ID == "sess-bot" || row.Kind == SessionKindBot {
			t.Errorf("row = %+v, want the bot session left out", row)
		}
	}
	if rows[0].ID != "sess-project" || rows[0].Kind != SessionKindProject || rows[1].ID != "sess-legacy" {
		t.Errorf("rows = %+v, want the project sessions in order", rows)
	}
}

// TestSidebarBotsShowTheBotsTheUserCreated proves the bot list shows a native bot
// the user designed, with the name, the optional domain label and the live
// status it reported, and no built-in bot.
func TestSidebarBotsShowTheBotsTheUserCreated(t *testing.T) {
	bots := []NativeBot{
		{ID: "bot-1", Kind: BotKindNative, Name: "Reviewer", Description: "reviews changes", Domain: "work", Status: BotStatusRunning, Enabled: true},
		{ID: "bot-2", Kind: BotKindNative, Name: "Planner"},
		{ID: "bot-legacy", Title: "Discord bridge", Adapters: []string{"discord"}, Online: true},
	}
	rows := SidebarBots(bots, protocol.NotificationBadgeState{ByDomain: map[string]int64{"work": 2}})
	if len(rows) != 3 {
		t.Fatalf("rows = %+v, want the three bots the daemon reported", rows)
	}
	reviewer := rows[0]
	if reviewer.ID != "bot-1" || reviewer.Title != "Reviewer" || reviewer.Detail != "reviews changes" {
		t.Errorf("reviewer = %+v, want the bot the user created", reviewer)
	}
	if reviewer.Kind != BotKindNative || reviewer.Domain != "work" || reviewer.Status != BotStatusRunning || reviewer.Unread != 2 {
		t.Errorf("reviewer = %+v, want the kind, the domain, the status and the unread count", reviewer)
	}
	if rows[1].Domain != "" || rows[1].Status != "" || rows[1].Detail != "" {
		t.Errorf("ordinary bot = %+v, want a bot with no domain, no session and no description", rows[1])
	}
	if rows[2].Kind != BotKindAdapter || !rows[2].Online || rows[2].Detail != "via discord" {
		t.Errorf("adapter bot = %+v, want the adapter bot of an earlier release", rows[2])
	}
	for _, row := range rows {
		if err := row.Validate(); err != nil {
			t.Errorf("row %q is invalid: %v", row.ID, err)
		}
	}
}

// TestNativeBotsMirrorTheDaemonState proves the cached domain state carries
// everything the shell needs to render and update a bot.
func TestNativeBotsMirrorTheDaemonState(t *testing.T) {
	bots := NativeBots([]NativeBot{{
		ID: "bot-1", Name: "Reviewer", Description: "reviews changes", Domain: "work", Agent: "opencode",
		Account: "work-account", Options: map[string]string{"model": "fast"}, SessionID: "sess-bot",
		Enabled: true, Status: BotStatusAwaitingDecision,
	}})
	if len(bots) != 1 {
		t.Fatalf("bots = %+v, want the one bot", bots)
	}
	bot := bots[0]
	if bot.ID != "bot-1" || bot.Name != "Reviewer" || bot.Kind != sidebar.BotKindNative {
		t.Errorf("bot = %+v, want the native bot the daemon reported", bot)
	}
	if bot.Domain != "work" || bot.Agent != "opencode" || bot.Account != "work-account" || bot.SessionID != "sess-bot" {
		t.Errorf("bot = %+v, want the agent, the account, the domain and the session", bot)
	}
	if bot.Options["model"] != "fast" || bot.Status != BotStatusAwaitingDecision || !bot.Enabled {
		t.Errorf("bot = %+v, want the options, the status and the enabled flag", bot)
	}
}

func TestBotUpdateMarshalJSONDistinguishesNilAndEmptyOptions(t *testing.T) {
	untouched, err := json.Marshal(BotUpdate{ID: "bot-1"})
	if err != nil {
		t.Fatalf("marshal untouched: %v", err)
	}
	if strings.Contains(string(untouched), `"options"`) {
		t.Fatalf("nil Options should omit field, got %s", untouched)
	}

	cleared, err := json.Marshal(BotUpdate{ID: "bot-1", Options: map[string]string{}})
	if err != nil {
		t.Fatalf("marshal cleared: %v", err)
	}
	if !strings.Contains(string(cleared), `"options":{}`) {
		t.Fatalf("non-nil empty Options should encode as empty object, got %s", cleared)
	}

	updated, err := json.Marshal(BotUpdate{ID: "bot-1", Options: map[string]string{"model": "sonnet"}})
	if err != nil {
		t.Fatalf("marshal updated: %v", err)
	}
	if !strings.Contains(string(updated), `"options":{"model":"sonnet"}`) {
		t.Fatalf("non-empty Options should encode map entries, got %s", updated)
	}
}
