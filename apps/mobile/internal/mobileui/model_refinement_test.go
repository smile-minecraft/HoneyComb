package mobileui

import (
	"math"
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
	for _, tab := range phoneTabOrder {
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
	sidebarBtn, ok := h.tt.Find("Open sidebar")
	if !ok {
		t.Fatal("no sidebar button")
	}
	if title.X != sidebarBtn.X+sidebarBtn.W+2 {
		t.Errorf("title starts at %.0f, want %.0f (beside sidebar button)", title.X, sidebarBtn.X+sidebarBtn.W+2)
	}
	status, ok := h.tt.Find("Broker status")
	if !ok {
		t.Fatal("no broker status")
	}
	h.wantNoText("Arm emergency halt")
	if status.X+status.W > phoneWidth-15 || status.X < title.X+title.W {
		t.Errorf("status %v crowds header %v", status, title)
	}
	if _, ok := h.tt.AccessNamed(name); !ok {
		t.Error("the full broker name is not readable to assistive technology")
	}
	if got := h.model.Link().Label; got != name {
		t.Errorf("link label = %q, want the full name", got)
	}
}

// TestHaltConfirmationClearsTheArmTarget keeps the confirmation of the
// emergency halt below the header, where the tap that armed it cannot reach:
// arming and confirming never share a point, so a double tap cannot halt the
// fleet.
func TestHaltConfirmationClearsTheArmTarget(t *testing.T) {
	h := newHarness(t)
	h.model.SetLink(LinkState{Online: true})
	h.tt.Frame()
	h.openSettings()
	arm := wantTarget(t, h.tt, ui.RoleButton, app.KillSwitchLabelIdle, phoneWidth, phoneHeight)
	h.click(app.KillSwitchLabelIdle)
	if state := h.ctl.Usage().KillSwitch().State(); state != app.KillSwitchArmed {
		t.Fatalf("state after the first tap = %s, want armed", state)
	}
	confirm := wantTarget(t, h.tt, ui.RoleButton, app.KillSwitchLabelArmed, phoneWidth, phoneHeight)
	cancel := wantTarget(t, h.tt, ui.RoleButton, "Cancel halt", phoneWidth, phoneHeight)
	if cancel.Y < arm.Y+arm.H && arm.Y < confirm.Y+confirm.H {
		t.Errorf("confirmation area %v does not clear the arm target %v", cancel, arm)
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

// TestTabletRailNamesEveryDestination checks the desktop Studio project rail:
// a 64 DIP column with no captions, the bot direct message slot carrying the
// unread counter in its corner, the project badge below it and the settings
// control at the foot. The open slot is marked by a bar that sits half out of
// the left edge of the rail.
func TestTabletRailNamesEveryDestination(t *testing.T) {
	const width, height float32 = 768, 1024
	v := newGenUIView(t, &fakeGenUISender{})
	v.tt.Resize(width, height)
	long := testBadge()
	long.TotalUnread = 137
	v.apply(app.KindBadgeUpdated, long)

	rail, ok := v.tt.Find("Destinations")
	if !ok || rail.W != railWidth {
		t.Fatalf("rail bounds %v, want %d wide", rail, railWidth)
	}
	dm, ok := v.tt.AccessByRole(ui.RoleTab, railBotDMLabel)
	if !ok {
		t.Fatalf("no bot direct message slot; texts %q", v.tt.Texts())
	}
	slot := dm.Bounds
	if slot.W != railSlotSize || slot.H != railSlotSize {
		t.Errorf("bot direct message slot %v, want a %g DIP tile", slot, float32(railSlotSize))
	}
	if slot.X < rail.X-.5 || slot.X+slot.W > rail.X+rail.W+.5 {
		t.Errorf("bot direct message slot %v leaves the rail %v", slot, rail)
	}
	// The rail of the desktop Studio carries no captions under its tiles.
	for _, text := range v.tt.Texts() {
		if strings.HasPrefix(text, "Rail caption ") {
			t.Errorf("rail still carries the caption %q", text)
		}
	}
	badge, ok := v.tt.Find("99+")
	if !ok {
		t.Fatalf("no unread counter on the rail; texts %q", v.tt.Texts())
	}
	// The counter hangs off the bottom right corner of its tile, so it never
	// covers the glyph the tile carries.
	if math.Abs(float64(badge.X+badge.W-(slot.X+slot.W+5))) > 0.5 ||
		math.Abs(float64(badge.Y+badge.H-(slot.Y+slot.H+3))) > 0.5 {
		t.Errorf("unread counter %v does not sit in the corner of %v", badge, slot)
	}
	if math.Abs(float64(badge.H-18)) > 0.5 {
		t.Errorf("unread counter height = %g, want 18", badge.H)
	}
	// A single-digit counter must form a true 1:1 circle rather than a flat oval.
	oneDigit := testBadge()
	oneDigit.TotalUnread = 5
	v.apply(app.KindBadgeUpdated, oneDigit)
	v.tt.Frame()
	if single, ok := v.tt.Find("5"); !ok {
		t.Fatalf("no single-digit unread counter on the rail")
	} else if math.Abs(float64(single.W-18)) > 0.5 || math.Abs(float64(single.H-18)) > 0.5 {
		t.Errorf("single-digit unread counter %v is not a true 18x18 circle", single)
	}
	project, ok := v.tt.AccessByRole(ui.RoleTab, railProjectLabel)
	if !ok {
		t.Fatal("no project badge on the rail")
	}
	if project.Bounds.Y <= slot.Y {
		t.Errorf("project badge %v does not sit below the bot slot %v", project.Bounds, slot)
	}
	settings, ok := v.tt.AccessByRole(ui.RoleButton, "Settings")
	if !ok {
		t.Fatal("no settings control at the foot of the rail")
	}
	if settings.Bounds.Y <= project.Bounds.Y {
		t.Errorf("settings control %v does not sit at the foot of the rail", settings.Bounds)
	}
	indicator, ok := v.tt.Find("Active tab indicator")
	if !ok {
		t.Fatal("no active tab indicator")
	}
	if math.Abs(float64(indicator.X-(rail.X-4))) > 0.5 ||
		indicator.W != railIndicatorWidth || indicator.H != railIndicatorHeight {
		t.Errorf("indicator %v, want a %gx%g bar at %.0f", indicator, float32(railIndicatorWidth), float32(railIndicatorHeight), rail.X-4)
	}
	if indicator.X+indicator.W > slot.X {
		t.Errorf("indicator %v overlaps rail slot %v", indicator, slot)
	}
}

func TestTabletSidebarSearch(t *testing.T) {
	h := chatHarness(t)
	h.tt.Resize(1024, 768)
	if err := h.ctl.Bots().ApplyBots(testBots()); err != nil {
		t.Fatal(err)
	}
	h.model.Changed()
	h.tt.Frame()
	if err := h.tt.Focus("Search sessions and bots"); err != nil {
		t.Fatal(err)
	}
	h.tt.Type("REVIEW")
	h.tt.Frame()
	h.wantText("Review Buddy")
	h.wantNoText("Core refactor")
	h.tt.Type("xxx")
	h.tt.Frame()
	h.wantText("No matches")
	h.model.sidebarQuery.Set("")
	h.tt.Frame()
	h.wantText("Core refactor")
	h.click("Agent")
	h.wantText(AgentNewSessionLabel)
}
