package mobileui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
)

// iconSquareOf returns the tabIconSize square a destination icon is drawn in,
// centred in the target of the destination.
func iconSquareOf(target ui.Rect) ui.Rect {
	return ui.Rect{
		X: target.X + (target.W-tabIconSize)/2,
		Y: target.Y + (target.H-tabIconSize)/2,
		W: tabIconSize,
		H: tabIconSize,
	}
}

// wantBadgeClearOfIcon fails when a counter badge reaches into the square of
// its icon. No tab glyph inks past the outer eighth of that square, so a
// counter that starts there covers no stroke, and a counter that ends inside
// the target of its destination is clipped by nothing.
func wantBadgeClearOfIcon(t *testing.T, name string, badge, target ui.Rect) {
	t.Helper()
	icon := iconSquareOf(target)
	if limit := icon.X + tabIconSize*7/8 - 0.5; badge.X < limit {
		t.Errorf("%s badge %v reaches into the icon square %v: it must start at or after %.1f", name, badge, icon, limit)
	}
	if badge.X+badge.W > target.X+target.W+0.5 {
		t.Errorf("%s badge %v runs out of its target %v", name, badge, target)
	}
}

// wantTarget fails unless the accessible target exists and is a touch target
// inside the window.
func wantTarget(t *testing.T, tt *ui.Tester, role ui.AccessRole, name string, width, height float32) ui.Rect {
	t.Helper()
	node, ok := tt.AccessByRole(role, name)
	if !ok {
		t.Fatalf("no accessible target %s", name)
	}
	r := node.Bounds
	if r.W < 44 || r.H < 44 || r.X < 0 || r.Y < 0 || r.X+r.W > width+.5 || r.Y+r.H > height+.5 {
		t.Fatalf("%s target %v is not a touch target inside the window", name, r)
	}
	return r
}

// TestTabBarBadgesClearTheIconsAndKeepTabsEqual keeps the four destinations of
// the phone bar an equal quarter of the window and their counters in the corner
// of the icon square that no stroke of the glyph reaches, so a count of 99+
// covers no icon and moves neither the icon nor the title.
func TestTabBarBadgesClearTheIconsAndKeepTabsEqual(t *testing.T) {
	h := newHarness(t)
	h.applyAgent(testSessions()...)
	h.selectAgent("session-core", testSessionState("session-core"))
	long := testBadge()
	long.TotalUnread = 137
	h.apply(app.KindBadgeUpdated, long)

	if items := h.ctl.TabItems(); items[0].Badge != 137 || items[2].Badge != 1 {
		t.Fatalf("tab badges = %d and %d, want 137 and 1", items[0].Badge, items[2].Badge)
	}
	quarter := float32(phoneWidth) / float32(len(app.TabValues()))
	targets := make(map[string]ui.Rect, len(app.TabValues()))
	edge := float32(0)
	for _, tab := range app.TabValues() {
		r := wantTarget(t, h.tt, ui.RoleTab, tab.Title(), phoneWidth, phoneHeight)
		if r.W < quarter-0.5 || r.W > quarter+0.5 {
			t.Errorf("%s tab %v is not an equal quarter of %.1f", tab.Title(), r, quarter)
		}
		if r.X < edge-0.5 {
			t.Errorf("%s tab %v overlaps the one before it, which ends at %.1f", tab.Title(), r, edge)
		}
		edge = r.X + r.W
		targets[tab.Title()] = r
	}
	for label, title := range map[string]string{"99+": app.TabBots.Title(), "1": app.TabAgent.Title()} {
		badge, ok := h.tt.Find(label)
		if !ok {
			t.Fatalf("no badge %q; texts %q", label, h.tt.Texts())
		}
		wantBadgeClearOfIcon(t, label, badge, targets[title])
	}
}

// TestHeaderStatusGivesWayToTheActions keeps the header title at the content
// edge, the broker status before the controls and the full name of a long
// broker readable to assistive technology, while the status itself ends in an
// ellipsis instead of pushing the controls out of the bar.
func TestHeaderStatusGivesWayToTheActions(t *testing.T) {
	h := newHarness(t)
	name := strings.Repeat("Broker主機", 15)
	h.model.SetLink(LinkState{Online: true, Label: name})
	h.tt.Frame()

	title, ok := h.tt.Find(app.TabBots.Title())
	if !ok {
		t.Fatalf("no header title; texts %q", h.tt.Texts())
	}
	if title.X != 16 {
		t.Errorf("title starts at %.0f, want 16", title.X)
	}
	status, ok := h.tt.Find("Broker status")
	if !ok {
		t.Fatal("no broker status")
	}
	arm := wantTarget(t, h.tt, ui.RoleButton, "Arm emergency halt", phoneWidth, phoneHeight)
	if status.X+status.W > arm.X {
		t.Errorf("long broker name %v crowds the halt target %v", status, arm)
	}
	if arm.Y < 4 || arm.Y+arm.H > headerHeight-4 {
		t.Errorf("halt target %v does not sit inside the %d DIP header", arm, headerHeight)
	}
	if _, ok := h.tt.AccessNamed(name); !ok {
		t.Error("the full broker name is not readable to assistive technology")
	}
	if got := h.model.Link().Label; got != name {
		t.Errorf("link label = %q, want the full name", got)
	}
}

// TestHaltConfirmationStaysBelowTheArmTarget keeps the confirmation of the
// emergency halt below the header, where the tap that armed it cannot reach:
// arming and confirming never share a point, so a double tap cannot halt the
// fleet.
func TestHaltConfirmationStaysBelowTheArmTarget(t *testing.T) {
	h := newHarness(t)
	arm := wantTarget(t, h.tt, ui.RoleButton, "Arm emergency halt", phoneWidth, phoneHeight)
	h.click("Arm emergency halt")
	if state := h.ctl.Usage().KillSwitch().State(); state != app.KillSwitchArmed {
		t.Fatalf("state after the first tap = %s, want armed", state)
	}
	confirm := wantTarget(t, h.tt, ui.RoleButton, app.KillSwitchLabelArmed, phoneWidth, phoneHeight)
	cancel := wantTarget(t, h.tt, ui.RoleButton, "Cancel halt", phoneWidth, phoneHeight)
	if cancel.Y < arm.Y+arm.H {
		t.Errorf("cancel %v does not clear the arm target %v", cancel, arm)
	}
	if confirm.Y < cancel.Y+cancel.H+8 {
		t.Errorf("confirm %v sits %0.f DIP under cancel %v, want at least 8", confirm, confirm.Y-(cancel.Y+cancel.H), cancel)
	}
	// The tap that armed the switch, repeated at the same point, must not
	// confirm it: what lies there now is the panel, not the confirm control.
	h.tt.ClickAt(ui.Point{X: arm.X + arm.W/2, Y: arm.Y + arm.H/2})
	h.tt.Advance(time.Second)
	if state := h.ctl.Usage().KillSwitch().State(); state != app.KillSwitchArmed {
		t.Fatalf("state after a repeated tap = %s, want armed", state)
	}
	if h.halts != 0 {
		t.Fatal("a repeated tap halted the fleet")
	}
}

// TestTabletRailNamesEveryDestination gives every rail destination a caption
// under its icon and keeps its counter off the icon, so the rail reads without
// hovering a destination and a count of 99+ still shows the glyph.
func TestTabletRailNamesEveryDestination(t *testing.T) {
	const width, height float32 = 768, 1024
	v := newGenUIView(t, &fakeGenUISender{})
	v.tt.Resize(width, height)
	long := testBadge()
	long.TotalUnread = 137
	v.apply(app.KindBadgeUpdated, long)

	rail, ok := v.tt.Find("Destinations")
	if !ok || rail.W < 56 || rail.W > 76 {
		t.Fatalf("rail bounds %v", rail)
	}
	targets := make(map[string]ui.Rect, len(app.TabValues()))
	for _, tab := range app.TabValues() {
		r := wantTarget(t, v.tt, ui.RoleTab, tab.Title(), width, height)
		if r.X < rail.X-.5 || r.X+r.W > rail.X+rail.W+.5 {
			t.Errorf("%s rail item %v leaves the rail %v", tab.Title(), r, rail)
		}
		targets[tab.Title()] = r
		// The caption names the destination inside its own rail item.
		caption, found := v.tt.Find("Rail caption " + tab.Title())
		if !found || caption.X < r.X || caption.X+caption.W > r.X+r.W+.5 || caption.Y < r.Y || caption.Y+caption.H > r.Y+r.H+.5 {
			t.Errorf("rail item %s has caption %v outside %v", tab.Title(), caption, r)
		}

	}
	badge, ok := v.tt.Find("99+")
	if !ok {
		t.Fatalf("no badge; texts %q", v.tt.Texts())
	}
	wantBadgeClearOfIcon(t, "99+", badge, targets[app.TabBots.Title()])
	indicator, ok := v.tt.Find("Active tab indicator")
	if !ok {
		t.Fatal("no active tab indicator")
	}
	active := targets[v.ctl.ActiveTab().Title()]
	if indicator.X < active.X-.5 || indicator.X+indicator.W > active.X+active.W+.5 ||
		indicator.Y < active.Y-.5 || indicator.Y+indicator.H > active.Y+active.H+.5 {
		t.Errorf("indicator %v is not inside the active rail item %v", indicator, active)
	}
}
