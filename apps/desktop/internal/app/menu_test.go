package app

import (
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

func TestDetectPlatform(t *testing.T) {
	table := []struct {
		goos string
		want Platform
	}{
		{goos: "darwin", want: PlatformMacOS},
		{goos: "windows", want: PlatformWindows},
		{goos: "linux", want: PlatformLinux},
		{goos: "freebsd", want: PlatformLinux},
		{goos: "  Darwin  ", want: PlatformMacOS},
		{goos: "", want: PlatformLinux},
	}
	for _, tc := range table {
		if got := DetectPlatform(tc.goos); got != tc.want {
			t.Fatalf("DetectPlatform(%q) = %q, want %q", tc.goos, got, tc.want)
		}
	}
}

// menuTestState is the shell state the menu model is rendered from in tests.
func menuTestState() MenuState {
	return MenuState{
		Platform:      PlatformMacOS,
		ActiveBees:    3,
		PendingReview: 2,
		Unread:        4,
		HasAlert:      true,
		ThemeName:     "Midnight Plum Dark",
		StageView:     string(stage.ViewKanban),
		PluginCount:   2,
		DeckWidth:     DeckMinWidth,
	}
}

func TestBuildSystemMenuModel(t *testing.T) {
	model := BuildSystemMenu(menuTestState())
	if model.Platform != PlatformMacOS {
		t.Fatalf("platform = %q, want %q", model.Platform, PlatformMacOS)
	}
	if len(model.MenuBar) == 0 {
		t.Fatal("the menu bar is empty")
	}
	for _, group := range model.MenuBar {
		if group.Title == "" {
			t.Fatalf("menu group %q has no title", group.ID)
		}
		if len(group.Submenu) == 0 {
			t.Fatalf("menu group %q has no entries", group.ID)
		}
	}
	for _, id := range []string{"app.quit", "view.palette", "view.notifications", "stage.kanban", "surface.diff", "theme.current"} {
		if _, ok := model.Lookup(id); !ok {
			t.Fatalf("the menu bar is missing %q", id)
		}
	}
	kanban, _ := model.Lookup("stage.kanban")
	if !kanban.Checked {
		t.Fatal("the active stage view must be checked in the menu")
	}
	hexMap, _ := model.Lookup("stage.hexMap")
	if hexMap.Checked {
		t.Fatal("an inactive stage view must not be checked")
	}
	notifications, _ := model.Lookup("view.notifications")
	if !strings.Contains(notifications.Title, "4 unread") {
		t.Fatalf("the notification entry must report the unread count, got %q", notifications.Title)
	}
	theme, _ := model.Lookup("theme.current")
	if theme.Title != "Midnight Plum Dark" || theme.Enabled {
		t.Fatalf("the current theme row must be a disabled label, got %+v", theme)
	}
	if _, ok := model.Lookup("not-a-menu-item"); ok {
		t.Fatal("Lookup must miss unknown ids")
	}
}

func TestSystemTrayReportsBeesAndPendingReview(t *testing.T) {
	state := menuTestState()
	model := BuildSystemMenu(state)
	tray := model.Tray
	if tray.ActiveBees != state.ActiveBees || tray.PendingReview != state.PendingReview {
		t.Fatalf("tray counters = %d bees / %d pending, want %d / %d",
			tray.ActiveBees, tray.PendingReview, state.ActiveBees, state.PendingReview)
	}
	if !tray.HasAlert {
		t.Fatal("a non-zero unread count must raise the tray alert")
	}
	if tray.Badge != "4" {
		t.Fatalf("tray badge = %q, want 4", tray.Badge)
	}
	if !strings.Contains(tray.Tooltip, "3 active bees") || !strings.Contains(tray.Tooltip, "2 pending review") {
		t.Fatalf("tray tooltip %q must report the bees and the review backlog", tray.Tooltip)
	}
	ids := map[string]MenuItem{}
	for _, entry := range tray.Items {
		if entry.ID != "" {
			ids[entry.ID] = entry
		}
	}
	for _, id := range []string{"tray.status", "tray.review", "tray.palette", "tray.notifications", "tray.surfaces", "tray.stage", "tray.settings", "tray.quit"} {
		if _, ok := ids[id]; !ok {
			t.Fatalf("the tray is missing %q", id)
		}
	}
	if ids["tray.status"].Title != "3 active bees" {
		t.Fatalf("tray status row = %q, want 3 active bees", ids["tray.status"].Title)
	}
	if ids["tray.review"].Title != "2 pending review" {
		t.Fatalf("tray review row = %q, want 2 pending review", ids["tray.review"].Title)
	}
	if ids["tray.palette"].Action != ActionOpenPalette {
		t.Fatalf("tray palette entry must dispatch the palette action, got %q", ids["tray.palette"].Action)
	}
	if len(ids["tray.surfaces"].Submenu) != 8 {
		t.Fatalf("the tray surfaces submenu holds %d rows, want 8", len(ids["tray.surfaces"].Submenu))
	}
	if ids["tray.status"].Enabled {
		t.Fatal("the tray status row must be a disabled label")
	}

	quiet := BuildSystemMenu(MenuState{Platform: PlatformWindows, ActiveBees: -1, PendingReview: -1})
	if quiet.Platform != PlatformWindows {
		t.Fatalf("platform = %q, want %q", quiet.Platform, PlatformWindows)
	}
	if quiet.Tray.ActiveBees != 0 || quiet.Tray.PendingReview != 0 {
		t.Fatalf("negative counters must clamp to zero, got %d / %d", quiet.Tray.ActiveBees, quiet.Tray.PendingReview)
	}
	if quiet.Tray.Badge != "" || quiet.Tray.HasAlert {
		t.Fatalf("a quiet tray must carry no badge or alert, got %+v", quiet.Tray)
	}
	if !strings.Contains(quiet.Tray.Tooltip, "0 active bees") {
		t.Fatalf("quiet tooltip = %q", quiet.Tray.Tooltip)
	}
	if defaulted := BuildSystemMenu(MenuState{}); defaulted.Platform != PlatformLinux {
		t.Fatalf("an unset platform must default to linux, got %q", defaulted.Platform)
	}
}

func TestShellMenuFollowsLiveState(t *testing.T) {
	shell := newTestShell(t)
	if err := shell.ApplyBadgeState(testBadgeState()); err != nil {
		t.Fatalf("ApplyBadgeState failed: %v", err)
	}
	if _, err := shell.SelectProject("proj-alpha"); err != nil {
		t.Fatalf("SelectProject failed: %v", err)
	}
	shell.ApplyWorkItems(testWorkItems())
	model := shell.Menu()
	if model.Platform != PlatformLinux {
		t.Fatalf("platform = %q, want the configured host platform", model.Platform)
	}
	if model.Tray.ActiveBees != shell.ActiveBees() {
		t.Fatalf("tray bees = %d, want %d", model.Tray.ActiveBees, shell.ActiveBees())
	}
	if model.Tray.PendingReview != shell.PendingReview() {
		t.Fatalf("tray pending review = %d, want %d", model.Tray.PendingReview, shell.PendingReview())
	}
	if model.Tray.Badge != "2" {
		t.Fatalf("tray badge = %q, want the two unread notifications", model.Tray.Badge)
	}
	notifications, ok := model.Lookup("view.notifications")
	if !ok || !strings.Contains(notifications.Title, "2 unread") {
		t.Fatalf("the menu must report the unread count, got %+v", notifications)
	}
	theme, ok := model.Lookup("theme.current")
	if !ok || theme.Title != shell.Settings().ActiveTheme().Name {
		t.Fatalf("the theme row = %+v, want %q", theme, shell.Settings().ActiveTheme().Name)
	}
}

func TestBuildSystemMenuRaisesAlertForPendingReviewOnly(t *testing.T) {
	model := BuildSystemMenu(MenuState{
		Platform:      PlatformMacOS,
		ActiveBees:    2,
		PendingReview: 3,
		Unread:        0,
		HasAlert:      false,
	})
	if !model.Tray.HasAlert {
		t.Fatal("tray HasAlert = false, want true when pending reviews exist")
	}
	if model.Tray.Badge != "3" {
		t.Fatalf("tray badge = %q, want 3", model.Tray.Badge)
	}
}
