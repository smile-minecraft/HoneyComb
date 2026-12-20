package studio

import (
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// containsText reports whether any rendered text holds needle.
func containsRenderedText(texts []string, needle string) bool {
	for _, text := range texts {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

// TestAuthPolicyLabelsArePlainText pins the four plain text policy tags and
// the OpenKodo protocol default.
func TestAuthPolicyLabelsArePlainText(t *testing.T) {
	cases := []struct {
		name string
		plan daemonlink.SubscriptionPlan
		want string
	}{
		{"api key", daemonlink.SubscriptionPlan{Kind: "openai", AuthType: daemonlink.AuthTypeAPIKey}, "API Key"},
		{"coding plan", daemonlink.SubscriptionPlan{Kind: "opencodego", AuthType: daemonlink.AuthTypeSubscription}, "Coding Plan"},
		{"codex dual track", daemonlink.SubscriptionPlan{Kind: "openai-codex", AuthPolicy: daemonlink.AuthPolicyOAuthDirectACP}, "OAuth + ACP"},
		{"google ai plan", daemonlink.SubscriptionPlan{Kind: "google-ai-plan", AuthPolicy: daemonlink.AuthPolicyACPOnly}, "ACP Only"},
		{"command code plan", daemonlink.SubscriptionPlan{Kind: "commandcode", AuthType: daemonlink.AuthTypeSubscription}, "Coding Plan"},
	}
	for _, tc := range cases {
		if got := authPolicyLabel(tc.plan); got != tc.want {
			t.Errorf("%s: authPolicyLabel() = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := candidatePolicyLabel(daemonlink.AuthPolicyACPOnly); got != "ACP Only" {
		t.Errorf("candidatePolicyLabel(acp_only) = %q, want ACP Only", got)
	}
	if got := candidatePolicyLabel(daemonlink.AuthPolicyDirectKey); got != "API Key" {
		t.Errorf("candidatePolicyLabel(direct_key) = %q, want API Key", got)
	}
	if got := openKodoProtocol(""); got != openKodoProtocolRecommended {
		t.Errorf("openKodoProtocol(empty) = %q, want the recommended responses protocol", got)
	}
	if got := openKodoProtocol("ANTHROPIC"); got != "anthropic" {
		t.Errorf("openKodoProtocol(ANTHROPIC) = %q, want anthropic", got)
	}
	if got := openKodoProtocol("bogus"); got != openKodoProtocolRecommended {
		t.Errorf("openKodoProtocol(bogus) = %q, want the recommended protocol", got)
	}
	if got := strings.Join(openKodoProtocolOptions(daemonlink.SubscriptionPlan{Kind: "openkodo"}), ","); got != "openai-responses,openai,anthropic" {
		t.Errorf("openKodoProtocolOptions() = %q", got)
	}
	if got := openKodoProtocolOptions(daemonlink.SubscriptionPlan{Kind: "openai"}); len(got) != 0 {
		t.Errorf("openKodoProtocolOptions(openai) = %v, want none", got)
	}
}

// TestPlanTagsAndControlsRender proves the Subscriptions and API Keys pages
// show the plain text policy tags, the Command Code ZDR state and the OpenKodo
// protocol switch, and that every subscription page carries the legend.
func TestPlanTagsAndControlsRender(t *testing.T) {
	model, tt := newTestWindow(t)
	model.registry.subVendor.Set("openkodo")
	model.registry.plans.Set([]daemonlink.SubscriptionPlan{
		{ID: "coding", Name: "OpenCode Go", Kind: "opencodego", AuthType: daemonlink.AuthTypeSubscription, WireProtocol: "openai", AuthPolicy: daemonlink.AuthPolicyDirectKey},
		{ID: "command-zdr", Name: "Command Code", Kind: "commandcode", AuthType: daemonlink.AuthTypeSubscription, ZDR: true, AuthPolicy: daemonlink.AuthPolicyDirectKey},
		{ID: "kodo", Name: "OpenKodo", Kind: "openkodo", AuthType: daemonlink.AuthTypeSubscription, WireProtocol: "openai-responses", Protocol: "openai-responses", AuthPolicy: daemonlink.AuthPolicyDirectKey},
		{ID: "codex", Name: "OpenAI Codex", Kind: "openai-codex", AuthType: daemonlink.AuthTypeSubscription, AuthPolicy: daemonlink.AuthPolicyOAuthDirectACP},
		{ID: "google", Name: "Google AI Plan", Kind: "google-ai-plan", AuthType: daemonlink.AuthTypeSubscription, AuthPolicy: daemonlink.AuthPolicyACPOnly},
		{ID: "openai-key", Name: "OpenAI key", Kind: "openai", AuthType: daemonlink.AuthTypeAPIKey, AuthPolicy: daemonlink.AuthPolicyDirectKey},
	})
	press(t, tt, "Settings")
	press(t, tt, "Open the Subscriptions settings page")
	texts := tt.Texts()
	for _, want := range []string{"Coding Plan", "OAuth + ACP", "ACP Only", "ZDR on", "OpenKodo speaks openai-responses (recommended), openai and anthropic"} {
		// The legend and the OpenKodo hint sit on the subscription page; the
		// protocol pills are drawn once an OpenKodo plan exists.
		if !containsRenderedText(texts, want) {
			t.Errorf("the Subscriptions page is missing %q: %q", want, texts)
		}
	}
	if !containsRenderedText(texts, "API Key") {
		t.Errorf("the Subscriptions page legend is missing the API Key tag: %q", texts)
	}
	if !containsRenderedText(texts, "openai-responses") || !containsRenderedText(texts, "anthropic") {
		t.Errorf("the OpenKodo protocol switch is missing: %q", texts)
	}

	press(t, tt, "Open the API Keys settings page")
	if !containsRenderedText(tt.Texts(), "API Key") || !containsRenderedText(tt.Texts(), "ACP Only") {
		t.Errorf("the API Keys page legend is missing: %q", tt.Texts())
	}
	if !containsRenderedText(tt.Texts(), "SAVE AN API KEY") && !hasUpperText(tt.Texts(), "SAVE AN API KEY") {
		t.Errorf("the API Keys page is missing its heading: %q", tt.Texts())
	}

	press(t, tt, "Open the Agents & ACP settings page")
	if !containsRenderedText(tt.Texts(), "OAuth + ACP") || !containsRenderedText(tt.Texts(), "ACP Only") {
		t.Errorf("the Agents & ACP page legend is missing: %q", tt.Texts())
	}
}

// TestBackgroundShowsMagpieAndCCSwitch proves the Background and Plugins page
// renders the Magpie gateway state with its route group count and cached quota
// summary, and the CC Switch tool count with its importable versus ACP Only
// statistics.
func TestBackgroundShowsMagpieAndCCSwitch(t *testing.T) {
	model, tt := newTestWindow(t)
	model.registry.magpieStatus.Set(daemonlink.MagpieStatus{
		PlanID: "magpie-local", Endpoint: "https://magpie.example", Reachable: true,
		State: "online", GatewayName: "magpie", Version: "0.9.1", ModelCount: 4, GroupCount: 2, QuotaCount: 1,
	})
	model.registry.magpieQuotas.Set(daemonlink.MagpieQuotas{
		PlanID: "magpie-local", Endpoint: "https://magpie.example", Reachable: true,
		State: "online", Kept: true,
		Quotas: []daemonlink.MagpieQuotaEntry{{
			Provider: "openai", Name: "ChatGPT Pro", Plan: "pro",
			Windows: []daemonlink.MagpieQuotaWindow{{Window: "5h", Display: "250/1000"}},
		}},
	})
	model.registry.ccswitchSnapshot.Set(daemonlink.CCSwitchSnapshot{
		ConfigDir: "/tmp/cc-switch", TotalProviders: 3, ImportableCount: 1,
		ACPOnlyCount: 1, OAuthDirectAndACPCount: 1, FailoverQueueCount: 2,
		Candidates: []daemonlink.CCSwitchCandidate{
			{ID: "claude-claude-official", ProviderID: "claude-official", AppType: "claude", Name: "Claude Official", Policy: daemonlink.AuthPolicyACPOnly, Guidance: "use an ACP agent"},
			{ID: "claude-claude-gateway", ProviderID: "claude-gateway", AppType: "claude", Name: "Anthropic Gateway", Policy: daemonlink.AuthPolicyDirectKey, Importable: true, MaskedKey: "sk-ant-****"},
		},
	})
	press(t, tt, "Settings")
	press(t, tt, "Open the Background & Plugins settings page")
	texts := tt.Texts()
	for _, want := range []string{
		"MAGPIE GATEWAY", "CC SWITCH", "Online", "magpie 0.9.1", "Route groups", "Cached quotas",
		"ChatGPT Pro", "5h 250/1000", "Detected tools", "Importable direct keys", "ACP Only (refused)",
		"OAuth + ACP", "Claude Official", "Anthropic Gateway",
	} {
		if want == "MAGPIE GATEWAY" || want == "CC SWITCH" {
			if !hasUpperText(texts, want) {
				t.Errorf("the Background page is missing the %q heading: %q", want, texts)
			}
			continue
		}
		if !containsRenderedText(texts, want) {
			t.Errorf("the Background page is missing %q: %q", want, texts)
		}
	}
	if !containsRenderedText(texts, "ACP Only") {
		t.Errorf("the CC Switch candidates are missing the ACP Only classification: %q", texts)
	}
	if !containsRenderedText(texts, "unsupported") && !containsRenderedText(texts, "CC Switch data folder") {
		t.Errorf("the CC Switch folder input is missing: %q", texts)
	}
}

// TestPlanActionsAgainstLiveDaemon proves the ZDR toggle and the OpenKodo
// protocol switch store their changes through the real daemon.
func TestPlanActionsAgainstLiveDaemon(t *testing.T) {
	model, _ := liveRegistryModel(t)
	link := model.registryAvailable()
	if link == nil {
		t.Fatal("live model has no daemon link")
	}
	ctx, cancel := linkContext()
	defer cancel()

	command, err := link.SubscriptionsUpsert(ctx, daemonlink.SubscriptionPlan{
		ID: "command-zdr", Name: "Command Code", Kind: "commandcode",
		AuthType: daemonlink.AuthTypeSubscription, APIKey: "command-secret", Enabled: true,
	})
	if err != nil {
		t.Fatalf("SubscriptionsUpsert(commandcode) error = %v", err)
	}
	if command.ZDR {
		t.Fatalf("stored commandcode plan ZDR = true, want false")
	}
	model.registry.plans.Set([]daemonlink.SubscriptionPlan{command})
	model.togglePlanZDR(command)

	updated := planByID(t, model.registry.plans.Peek(), "command-zdr")
	if !updated.ZDR {
		t.Fatalf("commandcode plan after the ZDR toggle = %+v, want ZDR on", updated)
	}
	model.togglePlanZDR(updated)
	updated = planByID(t, model.registry.plans.Peek(), "command-zdr")
	if updated.ZDR {
		t.Fatalf("commandcode plan after the second ZDR toggle = %+v, want ZDR off", updated)
	}

	openKodo, err := link.SubscriptionsUpsert(ctx, daemonlink.SubscriptionPlan{
		ID: "openkodo-plan", Name: "OpenKodo", Kind: "openkodo",
		AuthType: daemonlink.AuthTypeSubscription, APIKey: "openkodo-secret",
		WireProtocol: openKodoProtocolRecommended, Protocol: openKodoProtocolRecommended, Enabled: true,
	})
	if err != nil {
		t.Fatalf("SubscriptionsUpsert(openkodo) error = %v", err)
	}
	if openKodo.WireProtocol != openKodoProtocolRecommended {
		t.Fatalf("stored openkodo protocol = %q, want %q", openKodo.WireProtocol, openKodoProtocolRecommended)
	}
	model.registry.plans.Set([]daemonlink.SubscriptionPlan{openKodo})
	model.setPlanProtocol(openKodo, "anthropic")

	updated = planByID(t, model.registry.plans.Peek(), "openkodo-plan")
	if updated.ResolvedProtocol() != "anthropic" {
		t.Fatalf("openkodo plan after the protocol switch = %+v, want anthropic", updated)
	}
}

// planByID finds a stored plan by its id.
func planByID(t *testing.T, plans []daemonlink.SubscriptionPlan, id string) daemonlink.SubscriptionPlan {
	t.Helper()
	for _, plan := range plans {
		if plan.ID == id {
			return plan
		}
	}
	t.Fatalf("plan %q not found in %+v", id, plans)
	return daemonlink.SubscriptionPlan{}
}

// TestImportSubscriptionSendsTheSelectedOpenKodoProtocol pins the form: picking
// OpenKodo and the anthropic protocol stores that protocol.
func TestImportSubscriptionSendsTheSelectedOpenKodoProtocol(t *testing.T) {
	model, _ := liveRegistryModel(t)
	server := gatewayModelServer(t)
	model.registry.subVendor.Set("openkodo")
	model.registry.subProtocol.Set("anthropic")
	model.registry.subBaseURL.Set(server.URL + "/v1")
	model.registry.subToken.Set("openkodo-token")
	model.importSubscription()

	plans := model.subscriptionPlans()
	if len(plans) != 1 || plans[0].Kind != "openkodo" {
		t.Fatalf("subscription plans = %+v, want the openkodo plan", plans)
	}
	if got := plans[0].ResolvedProtocol(); got != "anthropic" {
		t.Errorf("openkodo plan protocol = %q, want anthropic", got)
	}
	if got := openKodoProtocol(""); got != openKodoProtocolRecommended {
		t.Errorf("default OpenKodo protocol = %q, want %q", got, openKodoProtocolRecommended)
	}
}
