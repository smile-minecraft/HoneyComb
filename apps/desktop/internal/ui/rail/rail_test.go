package rail

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testTime is a fixed snapshot timestamp so badge expectations stay stable.
var testTime = time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

// newTestController builds a rail controller with two projects.
func newTestController(t *testing.T) *Controller {
	t.Helper()
	c, err := NewController([]ProjectSlot{
		{ID: "p1", Name: "HoneyComb"},
		{ID: "p2", Name: "Studio Site", Icon: IconHexagon},
	})
	if err != nil {
		t.Fatalf("NewController returned an unexpected error: %v", err)
	}
	return c
}

// findSlot returns the slot with the given kind and ID.
func findSlot(t *testing.T, slots []Slot, kind Kind, id string) Slot {
	t.Helper()
	for _, slot := range slots {
		if slot.Kind == kind && slot.ID == id {
			return slot
		}
	}
	t.Fatalf("slot %q/%q not found in %d slots", kind, id, len(slots))
	return Slot{}
}

// paletteTokenKeys returns the JSON field names of protocol.ThemePalette, which
// are the semantic token keys a theme resolves.
func paletteTokenKeys(t *testing.T) map[string]struct{} {
	t.Helper()
	typ := reflect.TypeOf(protocol.ThemePalette{})
	keys := make(map[string]struct{}, typ.NumField())
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		keys[name] = struct{}{}
	}
	return keys
}

// requireTokenSet asserts that every key resolves against the palette.
func requireTokenSet(t *testing.T, keys []string) {
	t.Helper()
	palette := paletteTokenKeys(t)
	for _, key := range keys {
		if _, ok := palette[key]; !ok {
			t.Errorf("token %q is not a protocol.ThemePalette field", key)
		}
	}
}

func TestGeometryConstants(t *testing.T) {
	cases := []struct {
		name string
		got  int
		want int
	}{
		{"rail width is 64", Width, 64},
		{"button edge is 42", ButtonSize, 42},
		{"button radius is 12", ButtonRadius, 12},
		{"horizontal padding centres the button", Padding, 11},
		{"divider width is 32", DividerWidth, 32},
		{"divider height is 1", DividerHeight, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Errorf("got %d, want %d", tc.got, tc.want)
			}
		})
	}
	if ButtonRadius >= ButtonSize/2 {
		t.Errorf("radius %d must stay below half the edge %d so buttons are squircles", ButtonRadius, ButtonSize)
	}
	if Padding*2+ButtonSize != Width {
		t.Errorf("padding %d and button %d must fill the rail width %d", Padding, ButtonSize, Width)
	}
}

func TestSlotsGeometry(t *testing.T) {
	c := newTestController(t)
	slots := c.Slots(640)

	wantKinds := []Kind{
		KindBotDM, KindDivider, KindProject, KindProject, KindAddProject, KindNotificationBell, KindSettings,
	}
	if len(slots) != len(wantKinds) {
		t.Fatalf("got %d slots, want %d", len(slots), len(wantKinds))
	}
	for i, want := range wantKinds {
		if slots[i].Kind != want {
			t.Errorf("slots[%d].Kind = %q, want %q", i, slots[i].Kind, want)
		}
	}

	for _, slot := range slots {
		if slot.Kind == KindDivider {
			if slot.Rect.Width != DividerWidth || slot.Rect.Height != DividerHeight {
				t.Errorf("divider rect = %+v, want %dx%d", slot.Rect, DividerWidth, DividerHeight)
			}
			if slot.Rect.X != (Width-DividerWidth)/2 {
				t.Errorf("divider X = %v, want %v", slot.Rect.X, float64(Width-DividerWidth)/2)
			}
			continue
		}
		if slot.Rect.Width != ButtonSize || slot.Rect.Height != ButtonSize {
			t.Errorf("slot %q rect = %vx%v, want %dx%d", slot.ID, slot.Rect.Width, slot.Rect.Height, ButtonSize, ButtonSize)
		}
		if slot.Rect.Radius != ButtonRadius {
			t.Errorf("slot %q radius = %v, want %d", slot.ID, slot.Rect.Radius, ButtonRadius)
		}
		if !slot.Rect.IsSquircle() {
			t.Errorf("slot %q rect %+v is not a squircle", slot.ID, slot.Rect)
		}
		if slot.Rect.X != Padding {
			t.Errorf("slot %q X = %v, want %v", slot.ID, slot.Rect.X, float64(Padding))
		}
	}

	for i := 1; i < len(slots); i++ {
		prev, cur := slots[i-1], slots[i]
		if cur.Rect.Y < prev.Rect.Y+prev.Rect.Height {
			t.Errorf("slot %q overlaps slot %q: %v < %v", cur.ID, prev.ID, cur.Rect.Y, prev.Rect.Y+prev.Rect.Height)
		}
	}

	bell := findSlot(t, slots, KindNotificationBell, NotificationBellSlotID)
	settings := findSlot(t, slots, KindSettings, SettingsSlotID)
	if settings.Rect.Y+settings.Rect.Height != 640-TopInset {
		t.Errorf("settings bottom = %v, want %v", settings.Rect.Y+settings.Rect.Height, float64(640-TopInset))
	}
	if bell.Rect.Y+bell.Rect.Height+ButtonGap != settings.Rect.Y {
		t.Errorf("bell gap to settings = %v, want %d", settings.Rect.Y-(bell.Rect.Y+bell.Rect.Height), ButtonGap)
	}
}

func TestSlotsClampBottomClusterOnShortViewport(t *testing.T) {
	c := newTestController(t)
	slots := c.Slots(120)
	add := findSlot(t, slots, KindAddProject, AddProjectSlotID)
	bell := findSlot(t, slots, KindNotificationBell, NotificationBellSlotID)
	if bell.Rect.Y < add.Rect.Y+add.Rect.Height+ButtonGap {
		t.Errorf("bell Y = %v must stay below the add project button (bottom %v)", bell.Rect.Y, add.Rect.Y+add.Rect.Height)
	}
	settings := findSlot(t, slots, KindSettings, SettingsSlotID)
	if settings.Rect.Y+settings.Rect.Height < bell.Rect.Y+bell.Rect.Height {
		t.Errorf("settings rect %+v must not overlap the bell rect %+v", settings.Rect, bell.Rect)
	}
}

func TestSlotsDefaultHeight(t *testing.T) {
	c := newTestController(t)
	natural := c.Slots(0)
	explicit := c.Slots(640)
	bellNatural := findSlot(t, natural, KindNotificationBell, NotificationBellSlotID)
	bellExplicit := findSlot(t, explicit, KindNotificationBell, NotificationBellSlotID)
	if bellNatural.Rect.Y >= bellExplicit.Rect.Y {
		t.Errorf("natural height must stack the bottom cluster directly below the list: %v >= %v",
			bellNatural.Rect.Y, bellExplicit.Rect.Y)
	}
}

func TestSetModeTable(t *testing.T) {
	cases := []struct {
		name        string
		mode        Mode
		wantActions int
		wantTarget  Kind
		wantID      string
		wantErr     bool
	}{
		{name: "switch to bot DM", mode: ModeBotDM, wantActions: 1, wantTarget: KindBotDM},
		{name: "switch back to project", mode: ModeProject, wantActions: 0},
		{name: "invalid mode is rejected", mode: Mode("chat"), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestController(t)
			actions, err := c.SetMode(tc.mode)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				if c.Mode() != ModeProject {
					t.Errorf("mode = %q, want %q after a rejected switch", c.Mode(), ModeProject)
				}
				return
			}
			if err != nil {
				t.Fatalf("SetMode returned an unexpected error: %v", err)
			}
			if len(actions) != tc.wantActions {
				t.Fatalf("got %d actions, want %d", len(actions), tc.wantActions)
			}
			if c.Mode() != tc.mode {
				t.Errorf("mode = %q, want %q", c.Mode(), tc.mode)
			}
			if tc.wantActions == 0 {
				return
			}
			action := actions[0]
			if action.Kind != ActionSelectMode {
				t.Errorf("action kind = %q, want %q", action.Kind, ActionSelectMode)
			}
			if action.Mode != tc.mode {
				t.Errorf("action mode = %q, want %q", action.Mode, tc.mode)
			}
			if action.Target != tc.wantTarget {
				t.Errorf("action target = %q, want %q", action.Target, tc.wantTarget)
			}
			if action.TargetID != tc.wantID {
				t.Errorf("action target id = %q, want %q", action.TargetID, tc.wantID)
			}
		})
	}
}

func TestToggleBotDMRoundTrip(t *testing.T) {
	c := newTestController(t)
	actions := c.ToggleBotDM()
	if len(actions) != 1 || actions[0].Mode != ModeBotDM {
		t.Fatalf("bot DM toggle emitted %+v, want one select_mode action for bot DM", actions)
	}
	if c.Mode() != ModeBotDM {
		t.Fatalf("mode = %q, want %q", c.Mode(), ModeBotDM)
	}
	slots := c.Slots(640)
	botDM := findSlot(t, slots, KindBotDM, BotDMSlotID)
	if !botDM.Active || botDM.Foreground != TokenAccentBot || botDM.Background != TokenBgActive {
		t.Errorf("active bot DM slot = %+v, want active accent bot styling", botDM)
	}
	project := findSlot(t, slots, KindProject, "p1")
	if project.Active {
		t.Error("project slot must not be active while the rail is in bot DM mode")
	}

	actions = c.ToggleBotDM()
	if len(actions) != 1 || actions[0].Mode != ModeProject || actions[0].TargetID != "p1" {
		t.Fatalf("second toggle emitted %+v, want one select_mode action targeting p1", actions)
	}
	slots = c.Slots(640)
	project = findSlot(t, slots, KindProject, "p1")
	if !project.Active || project.Foreground != TokenTextPrimary {
		t.Errorf("active project slot = %+v, want active text primary styling", project)
	}
}

func TestActivateTable(t *testing.T) {
	cases := []struct {
		name       string
		kind       Kind
		id         string
		wantKind   ActionKind
		wantTarget Kind
		wantID     string
		wantErr    bool
	}{
		{name: "bot DM toggle", kind: KindBotDM, wantKind: ActionSelectMode, wantTarget: KindBotDM},
		{name: "project select", kind: KindProject, id: "p2", wantKind: ActionSelectProject, wantTarget: KindProject, wantID: "p2"},
		{name: "unknown project", kind: KindProject, id: "nope", wantErr: true},
		{name: "add project", kind: KindAddProject, wantKind: ActionAddProject, wantTarget: KindAddProject},
		{name: "notification bell", kind: KindNotificationBell, wantKind: ActionOpenNotifications, wantTarget: KindNotificationBell, wantID: NotificationBellSlotID},
		{name: "settings", kind: KindSettings, wantKind: ActionOpenSettings, wantTarget: KindSettings, wantID: SettingsSlotID},
		{name: "divider is inert", kind: KindDivider, wantErr: true},
		{name: "unknown kind", kind: Kind("mystery"), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestController(t)
			actions, err := c.Activate(tc.kind, tc.id)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("Activate returned an unexpected error: %v", err)
			}
			if len(actions) != 1 {
				t.Fatalf("got %d actions, want 1", len(actions))
			}
			action := actions[0]
			if action.Kind != tc.wantKind {
				t.Errorf("action kind = %q, want %q", action.Kind, tc.wantKind)
			}
			if action.Target != tc.wantTarget {
				t.Errorf("action target = %q, want %q", action.Target, tc.wantTarget)
			}
			if action.TargetID != tc.wantID {
				t.Errorf("action target id = %q, want %q", action.TargetID, tc.wantID)
			}
		})
	}
}

func TestSelectProjectIsIdempotent(t *testing.T) {
	c := newTestController(t)
	actions, err := c.SelectProject("p1")
	if err != nil {
		t.Fatalf("SelectProject returned an unexpected error: %v", err)
	}
	if len(actions) != 0 {
		t.Errorf("re-selecting the active project emitted %+v, want no action", actions)
	}
	actions, err = c.SelectProject("p2")
	if err != nil {
		t.Fatalf("SelectProject returned an unexpected error: %v", err)
	}
	if len(actions) != 1 || actions[0].TargetID != "p2" {
		t.Fatalf("selecting p2 emitted %+v, want one select_project action", actions)
	}
	if c.ActiveProjectID() != "p2" {
		t.Errorf("active project = %q, want p2", c.ActiveProjectID())
	}
}

func TestApplyBadgesTable(t *testing.T) {
	cases := []struct {
		name         string
		state        protocol.NotificationBadgeState
		wantErr      bool
		wantBotDM    int64
		wantBotLabel string
		wantP1       int64
		wantP1Label  string
		wantP2Any    bool
		wantBell     int64
		wantBellLbl  string
		wantAlert    bool
		wantBellFg   string
	}{
		{
			name: "maps counts per slot",
			state: protocol.NotificationBadgeState{
				TotalUnread: 7, BotDMUnread: 3, ByProject: map[string]int64{"p1": 4, "ghost": 5},
				HasAlert: true, UpdatedAt: testTime,
			},
			wantBotDM: 3, wantBotLabel: "3", wantP1: 4, wantP1Label: "4",
			wantBell: 7, wantBellLbl: "7", wantAlert: true, wantBellFg: TokenSignalRed,
		},
		{
			name: "caps the visible digits",
			state: protocol.NotificationBadgeState{
				TotalUnread: 150, BotDMUnread: 0, ByProject: map[string]int64{"p2": 120},
				UpdatedAt: testTime,
			},
			wantBotLabel: "", wantP2Any: true, wantBell: 150, wantBellLbl: "99+", wantBellFg: TokenTextSecondary,
		},
		{
			name:       "clears badges",
			state:      protocol.NotificationBadgeState{UpdatedAt: testTime},
			wantBellFg: TokenTextSecondary,
		},
		{
			name: "alert without counts renders a dot",
			state: protocol.NotificationBadgeState{
				HasAlert: true, UpdatedAt: testTime,
			},
			wantAlert: true, wantBellFg: TokenSignalRed,
		},
		{
			name:    "rejects a snapshot without a timestamp",
			state:   protocol.NotificationBadgeState{TotalUnread: 1},
			wantErr: true, wantBellFg: TokenTextSecondary,
		},
		{
			name: "rejects a negative count",
			state: protocol.NotificationBadgeState{
				TotalUnread: -1, UpdatedAt: testTime,
			},
			wantErr: true, wantBellFg: TokenTextSecondary,
		},
		{
			name: "rejects a negative project count",
			state: protocol.NotificationBadgeState{
				ByProject: map[string]int64{"p1": -2}, UpdatedAt: testTime,
			},
			wantErr: true, wantBellFg: TokenTextSecondary,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestController(t)
			err := c.ApplyBadges(tc.state)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				if c.TotalUnread() != 0 || c.BotDMUnread() != 0 || c.HasAlert() {
					t.Errorf("a rejected snapshot must leave the projection untouched: total=%d botDM=%d alert=%v",
						c.TotalUnread(), c.BotDMUnread(), c.HasAlert())
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyBadges returned an unexpected error: %v", err)
			}
			if !c.BadgesUpdatedAt().Equal(testTime) {
				t.Errorf("updatedAt = %v, want %v", c.BadgesUpdatedAt(), testTime)
			}
			slots := c.Slots(640)
			botDM := findSlot(t, slots, KindBotDM, BotDMSlotID)
			if botDM.Badge.Count != tc.wantBotDM || botDM.Badge.Label != tc.wantBotLabel {
				t.Errorf("bot DM badge = %+v, want count %d label %q", botDM.Badge, tc.wantBotDM, tc.wantBotLabel)
			}
			p1 := findSlot(t, slots, KindProject, "p1")
			if p1.Badge.Count != tc.wantP1 || p1.Badge.Label != tc.wantP1Label {
				t.Errorf("p1 badge = %+v, want count %d label %q", p1.Badge, tc.wantP1, tc.wantP1Label)
			}
			p2 := findSlot(t, slots, KindProject, "p2")
			if p2.Badge.Visible != tc.wantP2Any {
				t.Errorf("p2 badge visible = %v, want %v", p2.Badge.Visible, tc.wantP2Any)
			}
			if p2.Badge.Visible && p2.Badge.Label != "99+" {
				t.Errorf("p2 badge label = %q, want 99+", p2.Badge.Label)
			}
			bell := findSlot(t, slots, KindNotificationBell, NotificationBellSlotID)
			if bell.Badge.Count != tc.wantBell || bell.Badge.Label != tc.wantBellLbl {
				t.Errorf("bell badge = %+v, want count %d label %q", bell.Badge, tc.wantBell, tc.wantBellLbl)
			}
			if bell.Badge.Alert != tc.wantAlert {
				t.Errorf("bell alert = %v, want %v", bell.Badge.Alert, tc.wantAlert)
			}
			if bell.Foreground != tc.wantBellFg {
				t.Errorf("bell foreground = %q, want %q", bell.Foreground, tc.wantBellFg)
			}
			if tc.wantAlert && !bell.Badge.Visible {
				t.Error("an alert must keep the bell badge visible")
			}
			if tc.wantBell == 0 && tc.wantAlert {
				if !bell.Badge.IsDot() {
					t.Errorf("zero count alert badge = %+v, want a dot", bell.Badge)
				}
			}
			if bell.Badge.Visible && (bell.Badge.Background != TokenSignalRed || bell.Badge.Foreground != TokenTextPrimary) {
				t.Errorf("badge tokens = %q/%q, want %q/%q",
					bell.Badge.Background, bell.Badge.Foreground, TokenSignalRed, TokenTextPrimary)
			}
			if c.ProjectUnread("ghost") != 0 {
				t.Errorf("unknown project unread = %d, want 0", c.ProjectUnread("ghost"))
			}
		})
	}
}

func TestAcknowledgeTable(t *testing.T) {
	seed := protocol.NotificationBadgeState{
		TotalUnread: 7,
		BotDMUnread: 3,
		ByProject:   map[string]int64{"p1": 4},
		HasAlert:    true,
		UpdatedAt:   testTime,
	}
	cases := []struct {
		name        string
		target      AcknowledgeTarget
		count       int64
		wantErr     bool
		wantActions int
		wantDelta   int64
		wantTotal   int64
		wantBotDM   int64
		wantP1      int64
		wantAlert   bool
	}{
		{
			name: "project partial read", target: AcknowledgeTarget{Kind: KindProject, ID: "p1"}, count: 2,
			wantActions: 1, wantDelta: 2, wantTotal: 5, wantBotDM: 3, wantP1: 2, wantAlert: true,
		},
		{
			name:   "project read beyond the unread count clears the badge",
			target: AcknowledgeTarget{Kind: KindProject, ID: "p1"}, count: 10,
			wantActions: 1, wantDelta: 4, wantTotal: 3, wantBotDM: 3, wantP1: 0, wantAlert: true,
		},
		{
			name: "bot DM read clears the toggle badge", target: AcknowledgeTarget{Kind: KindBotDM}, count: 3,
			wantActions: 1, wantDelta: 3, wantTotal: 4, wantBotDM: 0, wantP1: 4, wantAlert: true,
		},
		{
			name:   "bell read clears the aggregate and the alert",
			target: AcknowledgeTarget{Kind: KindNotificationBell}, count: 7,
			wantActions: 1, wantDelta: 7, wantTotal: 0, wantBotDM: 3, wantP1: 4, wantAlert: false,
		},
		{
			name: "bell read is clamped to the aggregate", target: AcknowledgeTarget{Kind: KindNotificationBell}, count: 100,
			wantActions: 1, wantDelta: 7, wantTotal: 0, wantBotDM: 3, wantP1: 4, wantAlert: false,
		},
		{
			name: "project without unread emits nothing", target: AcknowledgeTarget{Kind: KindProject, ID: "p2"}, count: 1,
			wantActions: 0, wantTotal: 7, wantBotDM: 3, wantP1: 4, wantAlert: true,
		},
		{
			name: "unknown project is rejected", target: AcknowledgeTarget{Kind: KindProject, ID: "ghost"}, count: 1,
			wantErr: true, wantTotal: 7, wantBotDM: 3, wantP1: 4, wantAlert: true,
		},
		{
			name: "non positive count is rejected", target: AcknowledgeTarget{Kind: KindBotDM}, count: 0,
			wantErr: true, wantTotal: 7, wantBotDM: 3, wantP1: 4, wantAlert: true,
		},
		{
			name: "slot without a badge is rejected", target: AcknowledgeTarget{Kind: KindSettings}, count: 1,
			wantErr: true, wantTotal: 7, wantBotDM: 3, wantP1: 4, wantAlert: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestController(t)
			if err := c.ApplyBadges(seed); err != nil {
				t.Fatalf("ApplyBadges returned an unexpected error: %v", err)
			}
			actions, err := c.Acknowledge(tc.target, tc.count)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
			} else {
				if err != nil {
					t.Fatalf("Acknowledge returned an unexpected error: %v", err)
				}
				if len(actions) != tc.wantActions {
					t.Fatalf("got %d actions, want %d", len(actions), tc.wantActions)
				}
				if tc.wantActions == 1 {
					action := actions[0]
					if action.Kind != ActionMarkRead {
						t.Errorf("action kind = %q, want %q", action.Kind, ActionMarkRead)
					}
					if action.Count != tc.wantDelta {
						t.Errorf("action count = %d, want %d", action.Count, tc.wantDelta)
					}
					if action.Target != tc.target.Kind {
						t.Errorf("action target = %q, want %q", action.Target, tc.target.Kind)
					}
					if action.TargetID != tc.target.ID {
						t.Errorf("action target id = %q, want %q", action.TargetID, tc.target.ID)
					}
					if action.Mode != ModeProject {
						t.Errorf("action mode = %q, want %q", action.Mode, ModeProject)
					}
				}
			}
			if c.TotalUnread() != tc.wantTotal {
				t.Errorf("total unread = %d, want %d", c.TotalUnread(), tc.wantTotal)
			}
			if c.BotDMUnread() != tc.wantBotDM {
				t.Errorf("bot DM unread = %d, want %d", c.BotDMUnread(), tc.wantBotDM)
			}
			if c.ProjectUnread("p1") != tc.wantP1 {
				t.Errorf("p1 unread = %d, want %d", c.ProjectUnread("p1"), tc.wantP1)
			}
			if c.HasAlert() != tc.wantAlert {
				t.Errorf("alert = %v, want %v", c.HasAlert(), tc.wantAlert)
			}
		})
	}
}

func TestAcknowledgeDecrementsStepByStep(t *testing.T) {
	c := newTestController(t)
	seed := protocol.NotificationBadgeState{
		TotalUnread: 3, ByProject: map[string]int64{"p1": 3}, UpdatedAt: testTime,
	}
	if err := c.ApplyBadges(seed); err != nil {
		t.Fatalf("ApplyBadges returned an unexpected error: %v", err)
	}
	for step, want := range []int64{2, 1, 0} {
		actions, err := c.Acknowledge(AcknowledgeTarget{Kind: KindProject, ID: "p1"}, 1)
		if err != nil {
			t.Fatalf("step %d: Acknowledge returned an unexpected error: %v", step, err)
		}
		if len(actions) != 1 || actions[0].Count != 1 {
			t.Fatalf("step %d: actions = %+v, want one read of one item", step, actions)
		}
		if c.ProjectUnread("p1") != want || c.TotalUnread() != want {
			t.Fatalf("step %d: p1=%d total=%d, want %d", step, c.ProjectUnread("p1"), c.TotalUnread(), want)
		}
	}
	actions, err := c.Acknowledge(AcknowledgeTarget{Kind: KindProject, ID: "p1"}, 1)
	if err != nil {
		t.Fatalf("Acknowledge returned an unexpected error: %v", err)
	}
	if len(actions) != 0 {
		t.Errorf("actions = %+v, want none once the badge is cleared", actions)
	}
	slots := c.Slots(640)
	if p1 := findSlot(t, slots, KindProject, "p1"); p1.Badge.Visible {
		t.Errorf("p1 badge = %+v, want it hidden after the last read", p1.Badge)
	}
}

func TestNewControllerValidation(t *testing.T) {
	cases := []struct {
		name     string
		projects []ProjectSlot
		wantErr  bool
	}{
		{name: "no projects is valid", projects: nil},
		{name: "defaults are applied", projects: []ProjectSlot{{ID: "p1", Name: "HoneyComb"}}},
		{name: "missing id", projects: []ProjectSlot{{Name: "HoneyComb"}}, wantErr: true},
		{name: "missing name", projects: []ProjectSlot{{ID: "p1"}}, wantErr: true},
		{name: "unknown icon key", projects: []ProjectSlot{{ID: "p1", Name: "HoneyComb", Icon: "rocket"}}, wantErr: true},
		{name: "unknown accent token", projects: []ProjectSlot{{ID: "p1", Name: "HoneyComb", Accent: "brandPurple"}}, wantErr: true},
		{
			name:     "duplicate id",
			projects: []ProjectSlot{{ID: "p1", Name: "One"}, {ID: "p1", Name: "Two"}},
			wantErr:  true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewController(tc.projects)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("NewController returned an unexpected error: %v", err)
			}
			for _, project := range c.Projects() {
				if project.Icon != IconHexagon {
					t.Errorf("project %q icon = %q, want %q", project.ID, project.Icon, IconHexagon)
				}
				if project.Accent != TokenAccentHoney {
					t.Errorf("project %q accent = %q, want %q", project.ID, project.Accent, TokenAccentHoney)
				}
			}
		})
	}
}

func TestEmptyProjectListRails(t *testing.T) {
	c, err := NewController(nil)
	if err != nil {
		t.Fatalf("NewController returned an unexpected error: %v", err)
	}
	if c.ActiveProjectID() != "" {
		t.Errorf("active project = %q, want empty", c.ActiveProjectID())
	}
	if actions, err := c.SelectProject("p1"); err == nil {
		t.Errorf("SelectProject on an empty rail emitted %+v, want an error", actions)
	}
	slots := c.Slots(640)
	for _, slot := range slots {
		if slot.Kind == KindProject {
			t.Errorf("empty rail must not render project slots: %+v", slot)
		}
	}
}

func TestSlotTokensResolveToPalette(t *testing.T) {
	requireTokenSet(t, RequiredTokens())

	c := newTestController(t)
	seed := protocol.NotificationBadgeState{
		TotalUnread: 7,
		BotDMUnread: 2,
		ByProject:   map[string]int64{"p1": 5},
		HasAlert:    true,
		UpdatedAt:   testTime,
	}
	if err := c.ApplyBadges(seed); err != nil {
		t.Fatalf("ApplyBadges returned an unexpected error: %v", err)
	}

	observed := make(map[string]struct{})
	for _, mode := range ModeValues() {
		if _, err := c.SetMode(mode); err != nil {
			t.Fatalf("SetMode(%q) returned an unexpected error: %v", mode, err)
		}
		for _, slot := range c.Slots(640) {
			if slot.Icon != "" && !IsIconKey(slot.Icon) {
				t.Errorf("slot %q uses unknown icon key %q", slot.ID, slot.Icon)
			}
			if slot.Kind != KindDivider && strings.TrimSpace(slot.Label) == "" {
				t.Errorf("slot %q/%q has no accessible label", slot.Kind, slot.ID)
			}
			if slot.Kind == KindDivider && slot.Label != "" {
				t.Errorf("divider slot must stay decorative, got label %q", slot.Label)
			}
			tokens := slot.Tokens()
			if len(tokens) == 0 {
				t.Errorf("slot %q references no theme token", slot.ID)
			}
			for _, token := range tokens {
				observed[token] = struct{}{}
				if !isTokenKey(token) {
					t.Errorf("slot %q references token %q outside RequiredTokens", slot.ID, token)
				}
			}
		}
	}

	for _, token := range RequiredTokens() {
		if _, ok := observed[token]; !ok {
			t.Errorf("RequiredTokens lists %q but no rendered slot references it", token)
		}
	}
}

func TestSlotRectSquircleRejectsCircles(t *testing.T) {
	cases := []struct {
		name string
		rect Rect
		want bool
	}{
		{"squircle button", Rect{Width: 42, Height: 42, Radius: 12}, true},
		{"circle radius half the edge", Rect{Width: 42, Height: 42, Radius: 21}, false},
		{"radius above half the edge", Rect{Width: 42, Height: 42, Radius: 24}, false},
		{"zero radius", Rect{Width: 42, Height: 42}, false},
		{"hairline divider", Rect{Width: 32, Height: 1, Radius: 0}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rect.IsSquircle(); got != tc.want {
				t.Errorf("IsSquircle() = %v, want %v for %+v", got, tc.want, tc.rect)
			}
		})
	}
}

// forbiddenRanges mirrors the repository UI guard ranges.
var forbiddenRanges = [][2]rune{
	{0x1F000, 0x1FAFF},
	{0x2600, 0x27BF},
	{0x231A, 0x231B},
	{0x23E9, 0x23F3},
	{0x23F8, 0x23FA},
	{0x25AA, 0x25AB},
	{0x25FB, 0x25FE},
	{0x2934, 0x2935},
	{0x2B05, 0x2B07},
	{0x2B1B, 0x2B1C},
	{0xE0020, 0xE007F},
}

// forbiddenCodepoints mirrors the repository UI guard code points.
var forbiddenCodepoints = map[rune]struct{}{
	0x20E3: {}, 0x2328: {}, 0x23CF: {}, 0x24C2: {}, 0x25B6: {}, 0x25C0: {},
	0x2B50: {}, 0x2B55: {}, 0x3030: {}, 0x303D: {}, 0x3297: {}, 0x3299: {}, 0xFE0F: {},
}

// isForbiddenEmoji reports whether r is a system emoji code point.
func isForbiddenEmoji(r rune) bool {
	if _, bad := forbiddenCodepoints[r]; bad {
		return true
	}
	for _, span := range forbiddenRanges {
		if r >= span[0] && r <= span[1] {
			return true
		}
	}
	return false
}

func TestSourcesUseNoColourLiteralsOrEmoji(t *testing.T) {
	colourLiteral := regexp.MustCompile(`#[0-9a-fA-F]{3,8}|rgba?[(]|hsla?[(]`)
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("cannot read the package directory: %v", err)
	}
	scanned := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		data, err := os.ReadFile(entry.Name())
		if err != nil {
			t.Fatalf("cannot read %s: %v", entry.Name(), err)
		}
		scanned++
		for i, line := range strings.Split(string(data), "\n") {
			if literal := colourLiteral.FindString(line); literal != "" {
				t.Errorf("%s:%d: hard-coded colour literal %q", entry.Name(), i+1, literal)
			}
			for _, r := range line {
				if isForbiddenEmoji(r) {
					t.Errorf("%s:%d: forbidden system emoji U+%04X", entry.Name(), i+1, r)
				}
			}
		}
	}
	if scanned == 0 {
		t.Fatal("no Go sources were scanned")
	}
}
