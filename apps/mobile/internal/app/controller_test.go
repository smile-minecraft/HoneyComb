package app

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testEvent wraps a fixture payload into a broker event of the given kind.
func testEvent(t *testing.T, kind string, payload any) protocol.Event {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return protocol.Event{
		Seq:       1,
		EventID:   "evt-1",
		Kind:      kind,
		Payload:   raw,
		CreatedAt: testTime,
	}
}

func TestTabBarOrderAndSelection(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	if got := controller.ActiveTab(); got != TabBots {
		t.Fatalf("ActiveTab = %q, want %q", got, TabBots)
	}
	want := []Tab{TabBots, TabHive, TabApprovals, TabUsage}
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
	cards := []protocol.ApprovalCard{
		testApprovalCard("approval-1", protocol.ApprovalStatusPending, "https://broker.example/diff/1"),
		testApprovalCard("approval-2", protocol.ApprovalStatusPending, ""),
	}
	if err := controller.Approvals().ApplyCards(cards); err != nil {
		t.Fatalf("ApplyCards: %v", err)
	}

	badges := map[Tab]int64{}
	for _, item := range controller.TabItems() {
		badges[item.Tab] = item.Badge
	}
	if badges[TabBots] != 7 {
		t.Errorf("Bots badge = %d, want 7", badges[TabBots])
	}
	if badges[TabApprovals] != 2 {
		t.Errorf("Approvals badge = %d, want 2", badges[TabApprovals])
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
		event  func(t *testing.T) protocol.Event
		verify func(t *testing.T, controller *Controller)
	}{
		{
			name: "badge update",
			event: func(t *testing.T) protocol.Event {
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
			event: func(t *testing.T) protocol.Event {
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
			name: "approval update",
			event: func(t *testing.T) protocol.Event {
				return testEvent(t, KindApprovalUpdated, testApprovalCard("approval-1", protocol.ApprovalStatusPending, "https://broker.example/diff/1"))
			},
			verify: func(t *testing.T, controller *Controller) {
				if got := controller.Approvals().Pending(); got != 1 {
					t.Fatalf("Pending = %d, want 1", got)
				}
			},
		},
		{
			name: "usage update",
			event: func(t *testing.T) protocol.Event {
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
			name: "unrelated kind is ignored",
			event: func(t *testing.T) protocol.Event {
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

func TestApplyEventRejectsMalformedPayload(t *testing.T) {
	controller := NewController(testTheme(t), nil)
	broken := protocol.Event{Seq: 1, EventID: "evt-1", Kind: KindBadgeUpdated, Payload: json.RawMessage("{"), CreatedAt: testTime}
	if err := controller.ApplyEvent(broken); err == nil {
		t.Fatal("ApplyEvent accepted a malformed payload")
	}
	empty := protocol.Event{Seq: 2, EventID: "evt-2", Kind: KindUsageUpdated, CreatedAt: testTime}
	if err := controller.ApplyEvent(empty); !errors.Is(err, ErrEmptyPayload) {
		t.Fatalf("ApplyEvent(empty payload) = %v, want %v", err, ErrEmptyPayload)
	}
	invalid := protocol.Event{
		Seq:       3,
		EventID:   "evt-3",
		Kind:      KindPlanHexMapUpdated,
		Payload:   json.RawMessage("{}"),
		CreatedAt: testTime,
	}
	if err := controller.ApplyEvent(invalid); err == nil {
		t.Fatal("ApplyEvent accepted an invalid hex map snapshot")
	}
	if got := len(controller.Hive().Layout().Tiles); got != 0 {
		t.Fatalf("hive tiles = %d after a rejected snapshot, want 0", got)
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
