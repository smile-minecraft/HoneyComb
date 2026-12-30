package studio

import (
	"context"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// OpenKodo speaks three wire protocols. The catalog recommends the responses
// protocol and keeps openai and anthropic switchable per plan.
const openKodoProtocolRecommended = "openai-responses"

// openKodoProtocols are the protocols an OpenKodo plan may switch between, in
// display order with the recommended one first.
var openKodoProtocols = []string{"openai-responses", "openai", "anthropic"}

// openKodoProtocol normalizes a stored or selected OpenKodo protocol, falling
// back to the recommended option when it is empty or unknown.
func openKodoProtocol(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	for _, protocol := range openKodoProtocols {
		if normalized == protocol {
			return protocol
		}
	}
	return openKodoProtocolRecommended
}

// authPolicyLabel names the credential policy and classification tag of a
// plan in plain text: API Key, Coding Plan, OAuth + ACP or ACP Only.
func authPolicyLabel(plan daemonlink.SubscriptionPlan) string {
	switch plan.ResolvedAuthPolicy() {
	case daemonlink.AuthPolicyOAuthDirectACP:
		return "OAuth + ACP"
	case daemonlink.AuthPolicyACPOnly:
		return "ACP Only"
	}
	if subscriptionPlanAuthType(plan) == daemonlink.AuthTypeSubscription {
		return "Coding Plan"
	}
	return "API Key"
}

// candidatePolicyLabel names the policy tag of a CC Switch candidate.
func candidatePolicyLabel(policy string) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case daemonlink.AuthPolicyOAuthDirectACP:
		return "OAuth + ACP"
	case daemonlink.AuthPolicyACPOnly:
		return "ACP Only"
	default:
		return "API Key"
	}
}

// subscriptionPlanAuthType resolves the auth type of a plan. The daemon sends
// one for every plan; the kind list keeps a legacy plan readable.
func subscriptionPlanAuthType(plan daemonlink.SubscriptionPlan) string {
	switch strings.ToLower(strings.TrimSpace(plan.AuthType)) {
	case daemonlink.AuthTypeSubscription:
		return daemonlink.AuthTypeSubscription
	case daemonlink.AuthTypeAPIKey:
		return daemonlink.AuthTypeAPIKey
	}
	switch strings.ToLower(strings.TrimSpace(plan.Kind)) {
	case "copilot", "opencodego", "commandcode", "openkodo",
		"github-copilot", "opencode-go", "openai-codex", "openai-chatgpt",
		"google-ai-plan", "alibaba-coding-plan", "kimi-code-plan-global",
		"minimax-coding-plan", "zai-coding-plan", "tencent-coding-plan",
		"volcengine-coding-plan":
		return daemonlink.AuthTypeSubscription
	default:
		return daemonlink.AuthTypeAPIKey
	}
}

// togglePlanZDR flips the zero data retention switch of a Command Code plan
// and stores it.
func (m *Model) togglePlanZDR(plan daemonlink.SubscriptionPlan) {
	want := !plan.ZDR
	m.updatePlan(plan, func(updated *daemonlink.SubscriptionPlan) {
		updated.ZDR = want
	})
}

// setPlanProtocol switches the wire protocol of a multi-protocol plan such as
// OpenKodo and stores it.
func (m *Model) setPlanProtocol(plan daemonlink.SubscriptionPlan, protocol string) {
	m.updatePlan(plan, func(updated *daemonlink.SubscriptionPlan) {
		updated.WireProtocol = protocol
		updated.Protocol = protocol
	})
}

// updatePlan stores a plan after a local edit and reports whether the daemon
// took it, keeping the resolved protocol mirror so a daemon that predates the
// alias reads the same protocol.
func (m *Model) updatePlan(plan daemonlink.SubscriptionPlan, mutate func(*daemonlink.SubscriptionPlan)) bool {
	link := m.registryAvailable()
	if link == nil {
		return false
	}
	updated := plan
	mutate(&updated)
	if strings.TrimSpace(updated.Protocol) == "" {
		updated.Protocol = updated.ResolvedProtocol()
	}
	ctx, cancel := linkContext()
	defer cancel()
	if _, err := link.SubscriptionsUpsert(ctx, updated); err != nil {
		if !m.unsupportedError(err) {
			m.registry.notice.Set(err.Error())
		}
		return false
	}
	m.refreshRegistry()
	return true
}

// refreshIntegrations reloads the Magpie gateway status and cached quotas and,
// when a CC Switch folder is set, its scrubbed snapshot. A daemon that predates
// these methods simply leaves the zero state instead of failing the panels.
func (m *Model) refreshIntegrations(link *daemonlink.Link, ctx context.Context) {
	if status, err := link.MagpieStatus(ctx, ""); err == nil {
		m.registry.magpieStatus.Set(status)
	}
	if quotas, err := link.MagpieQuotas(ctx, ""); err == nil {
		m.registry.magpieQuotas.Set(quotas)
	}
	m.refreshCompanion(link, ctx)
	dir := strings.TrimSpace(m.registry.ccswitchDir.Peek())
	if dir == "" {
		return
	}
	if snapshot, err := link.CCSwitchInspect(ctx, dir, "", ""); err == nil {
		m.registry.ccswitchSnapshot.Set(snapshot)
	}
}

// inspectCCSwitch previews the injected CC Switch folder without storing any
// secret.
func (m *Model) inspectCCSwitch() {
	link := m.registryAvailable()
	if link == nil {
		return
	}
	dir := strings.TrimSpace(m.registry.ccswitchDir.Peek())
	if dir == "" {
		m.registry.notice.Set(m.t("Enter the CC Switch data folder first."))
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	snapshot, err := link.CCSwitchInspect(ctx, dir, "", "")
	if err != nil {
		if !m.unsupportedError(err) {
			m.registry.notice.Set(err.Error())
		}
		return
	}
	m.registry.ccswitchSnapshot.Set(snapshot)
	m.registry.notice.Set(fmt.Sprintf("CC Switch: %d provider(s), %d importable, %d ACP Only.", snapshot.TotalProviders, snapshot.ImportableCount, snapshot.ACPOnlyCount))
}

// importCCSwitch imports the direct key providers of the injected CC Switch
// folder. It sends includeSecrets false unless the person turned the switch on,
// and an acp_only subscription is always refused by the daemon.
func (m *Model) importCCSwitch() {
	link := m.registryAvailable()
	if link == nil {
		return
	}
	dir := strings.TrimSpace(m.registry.ccswitchDir.Peek())
	if dir == "" {
		m.registry.notice.Set(m.t("Enter the CC Switch data folder first."))
		return
	}
	includeSecrets := m.registry.ccswitchSecrets.Peek()
	ctx, cancel := linkContext()
	defer cancel()
	result, err := link.CCSwitchImport(ctx, daemonlink.CCSwitchImportRequest{ConfigDir: dir, IncludeSecrets: includeSecrets})
	if err != nil {
		if !m.unsupportedError(err) {
			m.registry.notice.Set(err.Error())
		}
		return
	}
	if includeSecrets {
		m.registry.notice.Set(fmt.Sprintf("Imported %d direct key provider(s); %d refused, %d need secrets.", result.Counts.Imported, result.Counts.Skipped, result.Counts.NeedsSecret))
	} else {
		m.registry.notice.Set(fmt.Sprintf("Previewed %d direct key provider(s); nothing was stored because secrets are off.", result.Counts.Importable))
	}
	m.refreshRegistry()
}

// openKodoProtocolOptions returns the protocols to show for a plan: the
// OpenKodo set for that vendor and the resolved protocol for any other.
func openKodoProtocolOptions(plan daemonlink.SubscriptionPlan) []string {
	if strings.ToLower(strings.TrimSpace(plan.Kind)) == "openkodo" {
		return openKodoProtocols
	}
	return nil
}
