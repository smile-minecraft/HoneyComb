package app

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testEvent wraps a fixture payload into a broker event of the given type.
func testEvent(t *testing.T, eventType string, payload any) client.Event {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return client.Event{Seq: 1, Type: eventType, Payload: raw, Timestamp: testTime}
}

func TestTabBarOrderAndSelection(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	if got := controller.ActiveTab(); got != TabBots {
		t.Fatalf("ActiveTab = %q, want %q", got, TabBots)
	}
	want := []Tab{TabBots, TabHive, TabAgent, TabUsage}
	values := TabValues()
	if len(values) != len(want) {
		t.Fatalf("TabValues = %v, want %v", values, want)
	}
	for i, tab := range want {
		if values[i] != tab {
			t.Fatalf("TabValues[%d] = %q, want %q", i, values[i], tab)
		}
		if !tab.IsValid() {
			t.Errorf("%q is not reported as a valid tab", tab)
		}
		if tab.Title() == "" {
			t.Errorf("%q has no title", tab)
		}
	}
	if Tab("settings").IsValid() {
		t.Error("unknown tab reported as valid")
	}
	if Tab("settings").Title() != "" {
		t.Error("unknown tab rendered a title")
	}

	for _, tab := range want {
		if err := controller.SelectTab(tab); err != nil {
			t.Fatalf("SelectTab(%q): %v", tab, err)
		}
		if controller.ActiveTab() != tab {
			t.Fatalf("ActiveTab = %q after SelectTab(%q)", controller.ActiveTab(), tab)
		}
		items := controller.TabItems()
		if len(items) != len(want) {
			t.Fatalf("TabItems = %d items, want %d", len(items), len(want))
		}
		selected := 0
		for i, item := range items {
			if item.Tab != want[i] {
				t.Errorf("TabItems[%d].Tab = %q, want %q", i, item.Tab, want[i])
			}
			if item.Title != want[i].Title() {
				t.Errorf("TabItems[%d].Title = %q", i, item.Title)
			}
			if item.Selected {
				selected++
				if item.Tab != tab {
					t.Errorf("TabItems selected %q while %q is active", item.Tab, tab)
				}
			}
		}
		if selected != 1 {
			t.Errorf("TabItems reported %d selected tabs, want 1", selected)
		}
	}

	if err := controller.SelectTab(Tab("settings")); !errors.Is(err, ErrUnknownTab) {
		t.Fatalf("SelectTab(unknown) = %v, want %v", err, ErrUnknownTab)
	}
	if controller.ActiveTab() != TabUsage {
		t.Fatalf("ActiveTab = %q after a rejected switch", controller.ActiveTab())
	}
}

func TestTabItemsCarryCounters(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	if err := controller.Bots().ApplyBots(testBots()); err != nil {
		t.Fatalf("ApplyBots: %v", err)
	}
	if err := controller.Bots().ApplyBadge(testBadge()); err != nil {
		t.Fatalf("ApplyBadge: %v", err)
	}
	controller.Agent().SetSessions([]client.Session{testSession("session-core", "Roses")})
	if err := controller.Agent().SelectSession("session-core"); err != nil {
		t.Fatalf("SelectSession: %v", err)
	}
	if err := controller.Agent().SetState(testState("session-core", client.SessionStatusAwaitingPermission, testQuestion("ask-1"))); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	snapshot := protocol.GenUISnapshot{
		BootID: "boot-a", LastSeq: 1,
		Artifacts: []protocol.UIArtifact{
			genuiDecisionArtifact(t, "art_one", "Release approval", protocol.UISurfaceNotificationAction, protocol.ApprovalRiskHigh),
		},
	}
	if err := controller.ApplyGenUISnapshot(snapshot); err != nil {
		t.Fatalf("ApplyGenUISnapshot: %v", err)
	}

	badges := map[Tab]int64{}
	for _, item := range controller.TabItems() {
		badges[item.Tab] = item.Badge
	}
	if badges[TabBots] != 7 {
		t.Errorf("Bots badge = %d, want 7", badges[TabBots])
	}
	if badges[TabAgent] != 2 {
		t.Errorf("Agent badge = %d, want 2 (one question and one decision card)", badges[TabAgent])
	}
	if badges[TabHive] != 0 || badges[TabUsage] != 0 {
		t.Errorf("Hive = %d and Usage = %d badges, want 0", badges[TabHive], badges[TabUsage])
	}
}

func TestThemeResolvesSemanticTokens(t *testing.T) {
	palette := testPalette()
	theme := testTheme(t)
	if theme.Palette().ID != palette.ID {
		t.Fatalf("Palette().ID = %q, want %q", theme.Palette().ID, palette.ID)
	}
	want := map[Token]string{
		TokenBgRail:         palette.BgRail,
		TokenBgSidebar:      palette.BgSidebar,
		TokenBgCanvas:       palette.BgCanvas,
		TokenBgDeck:         palette.BgDeck,
		TokenBgSurface:      palette.BgSurface,
		TokenBgElevated:     palette.BgElevated,
		TokenBgHover:        palette.BgHover,
		TokenBgActive:       palette.BgActive,
		TokenBorderHairline: palette.BorderHairline,
		TokenBorderDefault:  palette.BorderDefault,
		TokenTextPrimary:    palette.TextPrimary,
		TokenTextSecondary:  palette.TextSecondary,
		TokenTextMuted:      palette.TextMuted,
		TokenAccentHoney:    palette.AccentHoney,
		TokenAccentBot:      palette.AccentBot,
		TokenSignalRed:      palette.SignalRed,
		TokenStatusSuccess:  palette.StatusSuccess,
		TokenStatusReview:   palette.StatusReview,
		TokenTrackBg:        palette.TrackBg,
		TokenTrackFill:      palette.TrackFill,
	}
	tokens := TokenValues()
	if len(tokens) != len(want) {
		t.Fatalf("TokenValues = %d tokens, want %d", len(tokens), len(want))
	}
	for _, token := range tokens {
		if !token.IsValid() {
			t.Errorf("token %q is not reported as valid", token)
		}
		if got := theme.Color(token); got != want[token] || got == "" {
			t.Errorf("Color(%q) = %q, want %q", token, got, want[token])
		}
	}
	if Token("bgRainbow").IsValid() {
		t.Error("unknown token reported as valid")
	}
	if got := theme.Color(Token("bgRainbow")); got != "" {
		t.Errorf("Color(unknown) = %q, want the empty string", got)
	}
	if got := (Theme{}).Color(TokenBgCanvas); got != "" {
		t.Errorf("zero theme Color = %q, want the empty string", got)
	}
}

func TestNewThemeRejectsIncompletePalette(t *testing.T) {
	palette := testPalette()
	palette.SignalRed = ""
	if _, err := NewTheme(palette); err == nil {
		t.Fatal("NewTheme accepted a palette without the signal red token")
	}
	if _, err := NewTheme(protocol.ThemePalette{}); err == nil {
		t.Fatal("NewTheme accepted an empty palette")
	}
}

func TestApplyEventUpdatesMatchingDestination(t *testing.T) {
	cases := []struct {
		name   string
		event  func(t *testing.T) client.Event
		verify func(t *testing.T, controller *Controller)
	}{
		{
			name: "badge update",
			event: func(t *testing.T) client.Event {
				return testEvent(t, KindBadgeUpdated, testBadge())
			},
			verify: func(t *testing.T, controller *Controller) {
				if got := controller.Bots().TotalUnread(); got != 7 {
					t.Fatalf("TotalUnread = %d, want 7", got)
				}
				if !controller.Bots().ShowsAlert() {
					t.Fatal("alert flag was not applied")
				}
			},
		},
		{
			name: "hex map update",
			event: func(t *testing.T) client.Event {
				return testEvent(t, KindPlanHexMapUpdated, testPlanSnapshot())
			},
			verify: func(t *testing.T, controller *Controller) {
				if got := controller.Hive().PlanTitle(); got != "Companion rollout" {
					t.Fatalf("PlanTitle = %q", got)
				}
				if got := len(controller.Hive().Layout().Tiles); got != 5 {
					t.Fatalf("tiles = %d, want 5", got)
				}
			},
		},
		{
			name: "session created",
			event: func(t *testing.T) client.Event {
				return testEvent(t, KindSessionCreated, testSession("session-core", "Roses"))
			},
			verify: func(t *testing.T, controller *Controller) {
				sessions := controller.Agent().Sessions()
				if len(sessions) != 1 || sessions[0].ID != "session-core" {
					t.Fatalf("Sessions = %+v, want the created session", sessions)
				}
			},
		},
		{
			name: "session renamed",
			event: func(t *testing.T) client.Event {
				return testEvent(t, KindSessionRenamed, testSession("session-core", "Roses again"))
			},
			verify: func(t *testing.T, controller *Controller) {
				sessions := controller.Agent().Sessions()
				if len(sessions) != 1 || sessions[0].Title != "Roses again" {
					t.Fatalf("Sessions = %+v, want the renamed session", sessions)
				}
			},
		},
		{
			name: "session message",
			event: func(t *testing.T) client.Event {
				return testEvent(t, KindSessionMessage, testMessage("message-1", "session-core", "hello"))
			},
			verify: func(t *testing.T, controller *Controller) {
				messages := controller.Agent().MessagesOf("session-core")
				if len(messages) != 1 || messages[0].Text != "hello" {
					t.Fatalf("MessagesOf = %+v, want the pushed message", messages)
				}
			},
		},
		{
			name: "usage update",
			event: func(t *testing.T) client.Event {
				return testEvent(t, KindUsageUpdated, testUsageSnapshot())
			},
			verify: func(t *testing.T, controller *Controller) {
				if got := controller.Usage().SessionID(); got != "session-core" {
					t.Fatalf("SessionID = %q", got)
				}
				if got := len(controller.Usage().Quotas()); got != 2 {
					t.Fatalf("quotas = %d, want 2", got)
				}
			},
		},
		{
			name: "unrelated type is ignored",
			event: func(t *testing.T) client.Event {
				return testEvent(t, "hive.status.updated", map[string]string{"status": "green"})
			},
			verify: func(t *testing.T, controller *Controller) {
				if got := controller.Bots().TotalUnread(); got != 0 {
					t.Fatalf("TotalUnread = %d, want 0", got)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			controller := NewController(testTheme(t), nil)
			if err := controller.ApplyEvent(tc.event(t)); err != nil {
				t.Fatalf("ApplyEvent: %v", err)
			}
			tc.verify(t, controller)
		})
	}
}

// TestApplyEventSessionDeletedForgetsTheConversation covers a conversation the
// operator deleted on another surface: its row, its transcript and its live
// state leave the phone, so no later event of that session renders a line of a
// conversation the broker no longer holds.
func TestApplyEventSessionDeletedForgetsTheConversation(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	agent := controller.Agent()
	agent.SetSessions([]client.Session{
		testSession("session-core", "Roses"),
		testSession("session-keep", "Tulips"),
	})
	if err := agent.SelectSession("session-core"); err != nil {
		t.Fatalf("SelectSession: %v", err)
	}
	agent.SetMessages("session-core", []client.SessionMessage{testMessage("message-1", "session-core", "hello")})
	agent.SetMessages("session-keep", []client.SessionMessage{testMessage("message-2", "session-keep", "hello")})
	if err := agent.SetState(testState("session-core", client.SessionStatusAwaitingPermission, testQuestion("ask-1"))); err != nil {
		t.Fatalf("SetState: %v", err)
	}

	if err := controller.ApplyEvent(testEvent(t, KindSessionDeleted, map[string]string{
		"sessionId": "session-core",
		"projectId": "project-core",
	})); err != nil {
		t.Fatalf("ApplyEvent(session.deleted): %v", err)
	}

	if got := agent.Sessions(); len(got) != 1 || got[0].ID != "session-keep" {
		t.Fatalf("Sessions = %+v after the deletion, want only session-keep", got)
	}
	if got := agent.MessagesOf("session-core"); len(got) != 0 {
		t.Fatalf("MessagesOf(deleted) = %+v, want an empty transcript", got)
	}
	if got := agent.MessagesOf("session-keep"); len(got) != 1 {
		t.Fatalf("MessagesOf(kept) = %+v, want the untouched transcript", got)
	}
	if _, ok := agent.StateOf("session-core"); ok {
		t.Fatal("the deleted session still holds a live state")
	}
	if got := agent.SelectedSessionID(); got != "" {
		t.Fatalf("SelectedSessionID = %q after the deletion, want none", got)
	}
	if got := agent.PendingQuestions(); got != 0 {
		t.Fatalf("PendingQuestions = %d after the deletion, want 0", got)
	}
}

func TestApplyEventRejectsMalformedPayload(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	broken := client.Event{Seq: 1, Type: KindBadgeUpdated, Payload: json.RawMessage("{"), Timestamp: testTime}
	if err := controller.ApplyEvent(broken); err == nil {
		t.Fatal("ApplyEvent accepted a malformed payload")
	}
	empty := client.Event{Seq: 2, Type: KindUsageUpdated, Timestamp: testTime}
	if err := controller.ApplyEvent(empty); !errors.Is(err, ErrEmptyPayload) {
		t.Fatalf("ApplyEvent(empty payload) = %v, want %v", err, ErrEmptyPayload)
	}
	invalid := client.Event{
		Seq:       3,
		Type:      KindPlanHexMapUpdated,
		Payload:   json.RawMessage("{}"),
		Timestamp: testTime,
	}
	if err := controller.ApplyEvent(invalid); err == nil {
		t.Fatal("ApplyEvent accepted an invalid hex map snapshot")
	}
	if got := len(controller.Hive().Layout().Tiles); got != 0 {
		t.Fatalf("hive tiles = %d after a rejected snapshot, want 0", got)
	}
	unnamed := client.Event{
		Seq:       4,
		Type:      KindSessionRenamed,
		Payload:   json.RawMessage(`{"title":"Roses again"}`),
		Timestamp: testTime,
	}
	if err := controller.ApplyEvent(unnamed); !errors.Is(err, ErrEmptyPayload) {
		t.Fatalf("ApplyEvent(session.renamed without a session) = %v, want %v", err, ErrEmptyPayload)
	}
	nameless := client.Event{
		Seq:       5,
		Type:      KindSessionDeleted,
		Payload:   json.RawMessage(`{"projectId":"project-core"}`),
		Timestamp: testTime,
	}
	if err := controller.ApplyEvent(nameless); !errors.Is(err, ErrEmptyPayload) {
		t.Fatalf("ApplyEvent(session.deleted without a session) = %v, want %v", err, ErrEmptyPayload)
	}
}

func TestSetThemeSwitchesTheActiveTheme(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	palette := testPalette()
	palette.ID = "honeycomb-test-light"
	palette.Kind = protocol.ThemeKindLight
	palette.BgCanvas = "handle-bg-canvas-light"
	light, err := NewTheme(palette)
	if err != nil {
		t.Fatalf("NewTheme: %v", err)
	}
	if err := controller.SetTheme(light); err != nil {
		t.Fatalf("SetTheme: %v", err)
	}
	if got := controller.Theme().Color(TokenBgCanvas); got != "handle-bg-canvas-light" {
		t.Fatalf("canvas after SetTheme = %q", got)
	}
	if got := controller.Theme().Palette().ID; got != "honeycomb-test-light" {
		t.Fatalf("palette id after SetTheme = %q", got)
	}
	if err := controller.SetTheme(Theme{}); !errors.Is(err, ErrInvalidTheme) {
		t.Fatalf("SetTheme(zero) = %v, want ErrInvalidTheme", err)
	}
	if got := controller.Theme().Palette().ID; got != "honeycomb-test-light" {
		t.Fatalf("a rejected theme replaced the active one: %q", got)
	}
}

func TestKindUsageUpdatedAndThemeForID(t *testing.T) {
	if KindUsageUpdated != "usage.reported" {
		t.Fatalf("KindUsageUpdated = %q, want %q", KindUsageUpdated, "usage.reported")
	}
	for _, pal := range protocol.ThemeCatalog() {
		got, err := ThemeForID(pal.ID)
		if err != nil {
			t.Fatalf("ThemeForID(%q) error = %v", pal.ID, err)
		}
		if got.Palette().ID != pal.ID {
			t.Errorf("ThemeForID(%q) = %q, want %q", pal.ID, got.Palette().ID, pal.ID)
		}
	}
	if _, err := ThemeForID("no-such-theme"); !errors.Is(err, ErrUnknownTheme) {
		t.Fatalf("ThemeForID(unknown) error = %v, want ErrUnknownTheme", err)
	}
}
