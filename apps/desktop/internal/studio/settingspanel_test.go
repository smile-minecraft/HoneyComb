package studio

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// revealScrolls the page inside the panel until the element labeled name is on
// screen, the way a user scrolls to the form at the bottom of a long page.
func reveal(t *testing.T, tt *ui.Tester, panel, name string) {
	t.Helper()
	area, ok := tt.Find(panel)
	if !ok {
		t.Fatalf("the %q panel was not found", panel)
	}
	for tries := 0; tries < 14; tries++ {
		tt.Frame()
		box, ok := tt.Find(name)
		if ok && box.Y >= area.Y && box.Y+box.H <= area.Y+area.H {
			return
		}
		tt.Scroll(area.Center(), 0, 120)
	}
	t.Fatalf("the %q element never scrolled into the %q panel: %q", name, panel, tt.Texts())
}

// TestSettingsPanelShowsEveryPage walks the settings tab row and checks each
// page renders its own heading content.
func TestSettingsPanelShowsEveryPage(t *testing.T) {
	model, tt := newTestWindow(t)
	press(t, tt, "Settings")
	want := map[string]string{
		settingsTabAppearance:    "INTERFACE ZOOM",
		settingsTabFonts:         "TYPOGRAPHY",
		settingsTabSubscriptions: "IMPORT A SUBSCRIPTION",
		settingsTabAgents:        "ACP AGENTS",
		settingsTabBackground:    "BACKGROUND RUNNING",
	}
	for tab, heading := range want {
		label := settingsPageLabel(t, tab)
		press(t, tt, "Open the "+label+" settings page")
		if got := model.settingsTab.Peek(); got != tab {
			t.Fatalf("settings tab = %q, want %q", got, tab)
		}
		if !hasUpperText(tt.Texts(), heading) {
			t.Errorf("the %s page is missing the %q heading: %q", tab, heading, tt.Texts())
		}
	}
	press(t, tt, "Close settings")
	if model.Shell().SettingsOpen() {
		t.Error("Close settings left the panel open")
	}
}

// hasUpperText reports whether any rendered text holds the heading, ignoring
// case, since section headings are drawn upper case.
func hasUpperText(texts []string, heading string) bool {
	for _, text := range texts {
		if strings.Contains(strings.ToUpper(text), heading) {
			return true
		}
	}
	return false
}

// settingsPageLabel is the tab label of a settings page id.
func settingsPageLabel(t *testing.T, id string) string {
	t.Helper()
	for _, page := range settingsPages {
		if page.ID == id {
			return page.Label
		}
	}
	t.Fatalf("no settings page has id %q", id)
	return ""
}

// TestSubscriptionPanelReportsAMissingDaemon proves the subscriptions page
// stays usable without a daemon: it explains that honeycombd is not connected
// instead of failing the window, and it never invents a model list.
func TestSubscriptionPanelReportsAMissingDaemon(t *testing.T) {
	model, tt := newTestWindow(t)
	press(t, tt, "Settings")
	press(t, tt, "Open the Subscriptions & Magpie settings page")
	press(t, tt, "Discover the models of every plan")
	if got := model.registry.notice.Peek(); !strings.Contains(got, "honeycombd is not connected") {
		t.Fatalf("discover notice = %q, want the not connected explanation", got)
	}
	if got := model.registry.models.Peek(); len(got) != 0 {
		t.Errorf("models = %v, want none without a daemon", got)
	}
	press(t, tt, "Save the subscription")
	if got := model.registry.notice.Peek(); !strings.Contains(got, "honeycombd is not connected") {
		t.Errorf("save notice = %q, want the not connected explanation", got)
	}
}

// TestAgentPanelReportsAMissingDaemon proves the agents page explains why the
// registry search and the custom agent form cannot reach a daemon yet.
func TestAgentPanelReportsAMissingDaemon(t *testing.T) {
	model, tt := newTestWindow(t)
	press(t, tt, "Settings")
	press(t, tt, "Open the Agents & ACP settings page")
	if !tt.HasText("Claude Code") {
		t.Fatalf("the agents page does not list the mainstream agents: %q", tt.Texts())
	}
	reveal(t, tt, "Settings body", "Search the ACP registry")
	press(t, tt, "Search the ACP registry")
	if got := model.registry.notice.Peek(); !strings.Contains(got, "honeycombd is not connected") {
		t.Fatalf("search notice = %q, want the not connected explanation", got)
	}
	reveal(t, tt, "Settings body", "Register the custom ACP agent")
	press(t, tt, "Register the custom ACP agent")
	if got := model.registry.notice.Peek(); got == "" {
		t.Error("an empty custom agent form registered without telling the user")
	}
}

// TestBackgroundRunSwitchPersists proves the background page toggle reaches
// the shell settings the window close handler reads.
func TestBackgroundRunSwitchPersists(t *testing.T) {
	model, tt := newTestWindow(t)
	before := model.Shell().Settings().BackgroundRun()
	press(t, tt, "Settings")
	press(t, tt, "Open the Background & Plugins settings page")
	press(t, tt, "Toggle background running")
	if got := model.Shell().Settings().BackgroundRun(); got == before {
		t.Fatal("the switch did not flip background running")
	}
	if got := model.Shell().BackgroundRun(); got != !before {
		t.Errorf("the shell reports background running %v, want %v", got, !before)
	}
	press(t, tt, "Toggle background running")
	if got := model.Shell().Settings().BackgroundRun(); got != before {
		t.Errorf("the switch left background running at %v, want %v", got, before)
	}
}
