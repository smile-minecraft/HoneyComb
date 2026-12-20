package studio

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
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
		settingsTabAPIKeys:       "SAVE AN API KEY",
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
	press(t, tt, "Open the Subscriptions settings page")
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

// TestSubscriptionAndAPIKeyVendorsAreSeparate pins the two vendor lists: the
// subscriptions form offers the subscription and gateway vendors only, and
// the API keys form offers the direct vendor API key providers.
func TestSubscriptionAndAPIKeyVendorsAreSeparate(t *testing.T) {
	if got := vendorIDs(subscriptionVendors); got != "magpie,copilot" {
		t.Errorf("subscription vendors = %q, want magpie,copilot", got)
	}
	if got := vendorIDs(apiKeyVendors); got != "openai,anthropic,gemini,openrouter,deepseek,custom" {
		t.Errorf("api key vendors = %q, want openai,anthropic,gemini,openrouter,deepseek,custom", got)
	}
	if got := authTypeLabel(daemonlink.AuthTypeSubscription); got != "Subscription" {
		t.Errorf("subscription auth type label = %q, want Subscription", got)
	}
	if got := authTypeLabel(daemonlink.AuthTypeAPIKey); got != "API Key" {
		t.Errorf("api key auth type label = %q, want API Key", got)
	}
}

func vendorIDs(vendors []subscriptionVendor) string {
	ids := make([]string, 0, len(vendors))
	for _, vendor := range vendors {
		ids = append(ids, vendor.ID)
	}
	return strings.Join(ids, ",")
}

// TestSubscriptionAndAPIKeyFormsAreIndependent proves the two forms keep
// separate input state and each stored-plan list shows only its own
// classification, including a plan a daemon stored before the classification
// existed.
func TestSubscriptionAndAPIKeyFormsAreIndependent(t *testing.T) {
	model, _ := newTestWindow(t)

	if got := model.registry.subVendor.Peek(); got != "magpie" {
		t.Fatalf("subscriptions form vendor = %q, want magpie", got)
	}
	if got := model.registry.keyVendor.Peek(); got != "openai" {
		t.Fatalf("API keys form vendor = %q, want openai", got)
	}

	model.registry.subVendor.Set("copilot")
	model.registry.keyVendor.Set("deepseek")
	model.registry.subBaseURL.Set("https://subscription.example/v1")
	model.registry.keyBaseURL.Set("https://key.example/v1")
	model.registry.subToken.Set("subscription-token")
	model.registry.apiKey.Set("api-key-value")
	model.registry.document.Set("{\"id\":\"doc\"}")
	checks := []struct {
		name string
		got  string
		want string
	}{
		{"subscription vendor", model.registry.subVendor.Peek(), "copilot"},
		{"api key vendor", model.registry.keyVendor.Peek(), "deepseek"},
		{"subscription base URL", model.registry.subBaseURL.Peek(), "https://subscription.example/v1"},
		{"api key base URL", model.registry.keyBaseURL.Peek(), "https://key.example/v1"},
		{"subscription token", model.registry.subToken.Peek(), "subscription-token"},
		{"api key", model.registry.apiKey.Peek(), "api-key-value"},
		{"subscription document", model.registry.document.Peek(), "{\"id\":\"doc\"}"},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("%s = %q, want %q", check.name, check.got, check.want)
		}
	}

	model.registry.plans.Set([]daemonlink.SubscriptionPlan{
		{ID: "magpie-main", Kind: "magpie"},
		{ID: "openai-subscription", Kind: "openai", AuthType: daemonlink.AuthTypeSubscription},
		{ID: "openai-legacy", Kind: "openai"},
		{ID: "openai-api-key", Kind: "openai", AuthType: daemonlink.AuthTypeAPIKey},
	})
	if got := planIDs(model.subscriptionPlans()); got != "magpie-main,openai-subscription" {
		t.Errorf("subscription plans = %q, want magpie-main,openai-subscription", got)
	}
	if got := planIDs(model.apiKeyPlans()); got != "openai-legacy,openai-api-key" {
		t.Errorf("api key plans = %q, want openai-legacy,openai-api-key", got)
	}
}

func planIDs(plans []daemonlink.SubscriptionPlan) string {
	ids := make([]string, 0, len(plans))
	for _, plan := range plans {
		ids = append(ids, plan.ID)
	}
	return strings.Join(ids, ",")
}

// TestAPIKeyPanelReportsAMissingDaemon proves the API keys page stays usable
// without a daemon the same way the subscriptions page does.
func TestAPIKeyPanelReportsAMissingDaemon(t *testing.T) {
	model, tt := newTestWindow(t)
	press(t, tt, "Settings")
	press(t, tt, "Open the API Keys settings page")
	press(t, tt, "Save the API key")
	if got := model.registry.notice.Peek(); !strings.Contains(got, "honeycombd is not connected") {
		t.Fatalf("save notice = %q, want the not connected explanation", got)
	}
}
