package studio

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
)

// revealScrolls the page inside the panel until the element labeled name is on
// screen, the way a user scrolls to the form at the bottom of a long page.
func reveal(t *testing.T, tt *ui.Tester, panel, name string) {
	t.Helper()
	area, ok := tt.Find(panel)
	if !ok {
		t.Fatalf("the %q panel was not found", panel)
	}
	// A box that ends on the edge of the panel is on screen: a font whose
	// lines land on a fraction of a pixel leaves it a fraction out.
	const slack = 1.5
	// An element can arrive with the answer of the daemon, which a busy
	// machine takes a moment to make: wait for it before scrolling to it.
	deadline := time.Now().Add(5 * time.Second)
	scrolls := 0
	for {
		tt.Frame()
		box, ok := tt.Find(name)
		if ok {
			if box.Y >= area.Y-slack && (box.Y+box.H <= area.Y+area.H+slack || box.H > area.H) {
				return
			}
			// Scroll by what the element is out of the panel, and toward it,
			// so a page that grew under the pointer brings it back.
			dy := float32(120)
			if box.Y < area.Y+slack {
				dy = box.Y - area.Y - 8
			} else {
				dy = box.Y + box.H - area.Y - area.H + 8
			}
			tt.Scroll(area.Center(), 0, dy)
			scrolls++
			if scrolls > 40 {
				t.Fatalf("the %q element never scrolled into the %q panel: %q", name, panel, tt.Texts())
			}
			time.Sleep(2 * time.Millisecond)
			continue
		}
		if time.Now().After(deadline) {
			t.Fatalf("the %q element never showed in the %q panel: %q", name, panel, tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestSettingsPanelShowsEveryPage walks the settings left navigation and checks
// each page renders its own heading content.
func TestSettingsPanelShowsEveryPage(t *testing.T) {
	model, tt := newTestWindow(t)
	press(t, tt, "Settings")
	want := map[string]string{
		settingsTabGeneral:      "BACKGROUND SERVICE",
		settingsTabAppearance:   "COLOUR THEME",
		settingsTabAgents:       "AGENTS",
		settingsTabModels:       "WORKBEE MODEL",
		settingsTabIntegrations: "PLUGINS",
		settingsTabMCP:          "MCP SERVERS",
		settingsTabSkills:       "SKILLS",
	}
	for _, page := range settingsPages {
		tab := page.ID
		heading := want[tab]
		press(t, tt, "Open the "+page.Label+" settings page")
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

// TestLegacyCapabilitiesTabLandsOnTheMCPPage proves the old Capabilities page
// ID still opens a page, and that it is the MCP page the split left behind.
func TestLegacyCapabilitiesTabLandsOnTheMCPPage(t *testing.T) {
	if got := normalizeSettingsTab(settingsTabCapabilities); got != settingsTabMCP {
		t.Fatalf("normalizeSettingsTab(%q) = %q, want %q", settingsTabCapabilities, got, settingsTabMCP)
	}
	model, tt := newTestWindow(t)
	model.openSettingsPage(settingsTabCapabilities)
	tt.Frame()
	if got := model.settingsTab.Peek(); got != settingsTabMCP {
		t.Errorf("openSettingsPage(%q) landed on %q, want %q", settingsTabCapabilities, got, settingsTabMCP)
	}
	if !hasUpperText(tt.Texts(), "MCP SERVERS") {
		t.Errorf("the page the legacy ID opened is not the MCP page: %q", tt.Texts())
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
	press(t, tt, "Open the Models & Keys settings page")
	press(t, tt, "Settings section WorkBee model")
	press(t, tt, "Discover the models of every plan")
	if got := model.registry.notice.Peek(); !strings.Contains(got, "Background service is not connected") {
		t.Fatalf("discover notice = %q, want the not connected explanation", got)
	}
	if got := model.registry.models.Peek(); len(got) != 0 {
		t.Errorf("models = %v, want none without a daemon", got)
	}
	press(t, tt, "Settings section Linked accounts")
	press(t, tt, "Link account")
	reveal(t, tt, "Account editor body", "Save the subscription")
	press(t, tt, "Save the subscription")
	if got := model.registry.notice.Peek(); !strings.Contains(got, "Background service is not connected") {
		t.Errorf("save notice = %q, want the not connected explanation", got)
	}
}

// TestAgentPanelReportsAMissingDaemon proves the agents page explains why the
// registry search and the custom agent form cannot reach a daemon yet.
func TestAgentPanelReportsAMissingDaemon(t *testing.T) {
	model, tt := newTestWindow(t)
	press(t, tt, "Settings")
	press(t, tt, "Open the Agents settings page")
	if _, ok := tt.Find("Background service"); !ok {
		t.Fatalf("the agents page does not say why it lists none: %q", tt.Texts())
	}
	reveal(t, tt, "Settings body", "Search the agent registry")
	press(t, tt, "Search the agent registry")
	if got := model.registry.notice.Peek(); !strings.Contains(got, "Background service is not connected") {
		t.Fatalf("search notice = %q, want the not connected explanation", got)
	}
	reveal(t, tt, "Settings body", "Register custom agent")
	press(t, tt, "Register custom agent")
	if got := model.registry.notice.Peek(); got == "" {
		t.Error("an empty custom agent form registered without telling the user")
	}
}

// TestBackgroundRunSwitchPersists proves the general page toggle reaches
// the shell settings the window close handler reads.
func TestBackgroundRunSwitchPersists(t *testing.T) {
	model, tt := newTestWindow(t)
	before := model.Shell().Settings().BackgroundRun()
	press(t, tt, "Settings")
	press(t, tt, "Open the General settings page")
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
// subscriptions form offers the scheme subscriptions only (OpenCode Go, Command
// Code, OpenKodo and Copilot), and the API keys form offers the direct vendor
// API keys plus the Magpie gateway, which is addressed with an API key.
func TestSubscriptionAndAPIKeyVendorsAreSeparate(t *testing.T) {
	if got := vendorIDs(subscriptionVendors); got != "opencode-go,command-code,openkodo,copilot" {
		t.Errorf("subscription vendors = %q, want opencode-go,command-code,openkodo,copilot", got)
	}
	if got := vendorIDs(apiKeyVendors); got != "openai,anthropic,gemini,openrouter,deepseek,magpie,custom" {
		t.Errorf("api key vendors = %q, want openai,anthropic,gemini,openrouter,deepseek,magpie,custom", got)
	}
	if got := apiKeyVendors[0].ID; got != "openai" {
		t.Errorf("first api key vendor = %q, want openai as the default sub tab", got)
	}
	for _, want := range []struct {
		id    string
		kind  string
		proto string
		url   string
	}{
		{"opencode-go", "opencodego", "openai", "https://opencode.ai/inference/go/openai/v1"},
		{"command-code", "commandcode", "openai", "https://api.commandcode.ai/provider/v1"},
		{"openkodo", "openkodo", "openai", "https://api.openkodo.dev/v1"},
		{"copilot", "copilot", "openai", ""},
	} {
		vendor := subscriptionVendorByID(want.id)
		if vendor.ID != want.id || vendor.Kind != want.kind || vendor.WireProtocol != want.proto || vendor.BaseURL != want.url {
			t.Errorf("subscription vendor %q = %+v, want kind %q on %q at %q", want.id, vendor, want.kind, want.proto, want.url)
		}
	}
	magpie := apiKeyVendorByID("magpie")
	if magpie.Kind != "magpie" || magpie.WireProtocol != "openai" || magpie.BaseURL != "" {
		t.Errorf("magpie vendor = %+v, want the magpie gateway on the OpenAI protocol without a default endpoint", magpie)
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

	if got := model.registry.subVendor.Peek(); got != "opencode-go" {
		t.Fatalf("subscriptions form vendor = %q, want opencode-go", got)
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
		{ID: "opencode-go", Kind: "opencodego"},
		{ID: "openai-legacy", Kind: "openai"},
		{ID: "openai-api-key", Kind: "openai", AuthType: daemonlink.AuthTypeAPIKey},
	})
	if got := planIDs(model.subscriptionPlans()); got != "openai-subscription,opencode-go" {
		t.Errorf("subscription plans = %q, want openai-subscription,opencode-go", got)
	}
	if got := planIDs(model.apiKeyPlans()); got != "magpie-main,openai-legacy,openai-api-key" {
		t.Errorf("api key plans = %q, want magpie-main,openai-legacy,openai-api-key", got)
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
	press(t, tt, "Open the Models & Keys settings page")
	press(t, tt, "Link account")
	press(t, tt, "Use API key credentials")
	if _, ok := tt.Find("Subscription token"); ok {
		t.Fatal("two credential forms are visible")
	}
	reveal(t, tt, "Account editor body", "Save the API key")
	press(t, tt, "Save the API key")
	if got := model.registry.notice.Peek(); !strings.Contains(got, "Background service is not connected") {
		t.Fatalf("save notice = %q, want the not connected explanation", got)
	}
}

// liveRegistryModel connects a Studio window to a real honeycombd so the
// subscription and API key forms can be driven end to end.
func liveRegistryModel(t *testing.T) (*Model, *ui.Tester) {
	t.Helper()
	daemon := daemontest.Start(t)
	link, err := daemonlink.Dial(app.Endpoint{SocketPath: daemon.Socket}, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })
	model, tt := newTestWindow(t)
	model.mode = ModeLive
	model.live.link = link
	return model, tt
}

// gatewayModelServer serves the OpenAI model list a subscription or gateway
// endpoint exposes, so discovery runs without reaching the network.
func gatewayModelServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o-mini"}]}`))
	}))
	t.Cleanup(server.Close)
	return server
}

// TestMagpieIsSavedAsAnAPIKeyPlan proves a Magpie gateway belongs in the API
// keys form: the form refuses to store a plan without the gateway base URL it
// has no default for, and the stored plan is magpie-api-key classified api_key.
func TestMagpieIsSavedAsAnAPIKeyPlan(t *testing.T) {
	model, _ := liveRegistryModel(t)
	server := gatewayModelServer(t)

	model.registry.keyVendor.Set("magpie")
	model.registry.apiKey.Set("magpie-gateway-key")
	model.saveAPIKey()
	if got := model.registry.notice.Peek(); got != "Enter the base URL for Magpie first." {
		t.Fatalf("save notice = %q, want the Magpie base URL request", got)
	}
	if got := model.apiKeyPlans(); len(got) != 0 {
		t.Fatalf("api key plans = %+v, want none while the gateway URL is empty", got)
	}

	model.registry.keyBaseURL.Set(server.URL + "/v1")
	model.saveAPIKey()
	plans := model.apiKeyPlans()
	if len(plans) != 1 || plans[0].ID != "magpie-api-key" {
		t.Fatalf("api key plans = %+v, want the magpie-api-key plan", plans)
	}
	if plans[0].Kind != "magpie" || plans[0].WireProtocol != "openai" || plans[0].BaseURL != server.URL+"/v1" {
		t.Errorf("magpie plan = %+v, want the gateway on the OpenAI protocol at the entered URL", plans[0])
	}
	if got := plans[0].ResolvedAuthType(); got != daemonlink.AuthTypeAPIKey {
		t.Errorf("magpie plan classification = %q, want %q", got, daemonlink.AuthTypeAPIKey)
	}
	if got := model.subscriptionPlans(); len(got) != 0 {
		t.Errorf("subscription plans = %+v, want the Magpie gateway out of the subscriptions list", got)
	}
	if got := model.registry.apiKey.Peek(); got != "" {
		t.Errorf("API key field = %q, want it cleared after the save", got)
	}
	models := model.registry.models.Peek()
	if len(models) != 1 {
		t.Fatalf("models = %+v, want the discovered gateway model", models)
	}
	if got := authTypeLabel(models[0].ResolvedAuthType()); got != "API Key" {
		t.Errorf("model row label = %q, want %q for a Magpie gateway model", got, "API Key")
	}
}

// TestOpenCodeGoIsSavedAsASubscriptionPlan proves the OpenCode Go vendor fills
// its own kind, wire protocol and endpoint and stores the plan token as the
// API key of a scheme subscription.
func TestOpenCodeGoIsSavedAsASubscriptionPlan(t *testing.T) {
	model, _ := liveRegistryModel(t)
	server := gatewayModelServer(t)

	if got := model.registry.subVendor.Peek(); got != "opencode-go" {
		t.Fatalf("subscriptions form vendor = %q, want opencode-go", got)
	}
	model.registry.subBaseURL.Set(server.URL + "/v1")
	model.registry.subToken.Set("opencode-go-token")
	model.importSubscription()

	plans := model.subscriptionPlans()
	if len(plans) != 1 || plans[0].ID != "opencode-go" {
		t.Fatalf("subscription plans = %+v, want the opencode-go plan", plans)
	}
	if plans[0].Kind != "opencodego" || plans[0].WireProtocol != "openai" {
		t.Errorf("plan = %q/%q, want the opencodego kind on the OpenAI protocol", plans[0].Kind, plans[0].WireProtocol)
	}
	if got := plans[0].ResolvedAuthType(); got != daemonlink.AuthTypeSubscription {
		t.Errorf("plan classification = %q, want %q", got, daemonlink.AuthTypeSubscription)
	}
	if got := model.apiKeyPlans(); len(got) != 0 {
		t.Errorf("api key plans = %+v, want the scheme plan out of the API keys list", got)
	}
	if got := model.registry.subToken.Peek(); got != "" {
		t.Errorf("subscription token field = %q, want it cleared after the save", got)
	}
	models := model.registry.models.Peek()
	if len(models) != 1 || models[0].ResolvedAuthType() != daemonlink.AuthTypeSubscription {
		t.Fatalf("models = %+v, want the discovered model classified subscription", models)
	}
	if got := authTypeLabel(models[0].ResolvedAuthType()); got != "Subscription" {
		t.Errorf("model row label = %q, want %q for a scheme subscription model", got, "Subscription")
	}
}

// TestSettingsAgentsPageShowsPromptSettingsAndSwarmQuota checks the Agents page
// carries the Agent instructions and the Swarm concurrency sections, and that
// each says why a window without a background service cannot show a setting.
func TestSettingsAgentsPageShowsPromptSettingsAndSwarmQuota(t *testing.T) {
	_, tt := newTestWindow(t)
	click(t, tt, "Settings")
	press(t, tt, "Open the "+settingsPageLabel(t, settingsTabAgents)+" settings page")

	texts := strings.Join(tt.Texts(), " ")
	for _, section := range []string{"Agent instructions", "Swarm concurrency"} {
		if !strings.Contains(texts, section) {
			t.Fatalf("missing section %s", section)
		}
	}
	if _, ok := tt.Find("Background service"); !ok || strings.Contains(texts, "This setting shows here once the background service runs.") {
		t.Fatalf("want one shared offline explanation: %q", texts)
	}
	if strings.Contains(texts, "Inject agent instructions") {
		t.Error("the agent instructions show without a background service to store them")
	}
	if strings.Contains(texts, "Save the swarm limits") {
		t.Error("the swarm limits show without a background service to store them")
	}
}
