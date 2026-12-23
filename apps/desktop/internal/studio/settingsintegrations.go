package studio

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// authPolicyLegend states the plain text auth policy tags every subscription
// page shows, including the ACP Only rule.
func (m *Model) authPolicyLegend() {
	m.settingsHint("Plan tags: API Key, Coding Plan, OAuth + ACP, ACP Only. An ACP Only subscription is signed in through an ACP agent and is never stored as a direct credential.")
}

// magpieStatusSection renders the Magpie Gateway rows of the Background and
// Plugins page: connection state, endpoint, model and route group counts and
// the cached quota summary. It never shows the gateway key.
func (m *Model) magpieStatusSection() {
	status := m.registry.magpieStatus.Get()
	quotas := m.registry.magpieQuotas.Get()
	if status.State == "" && quotas.State == "" {
		m.settingsHint("Magpie Gateway has not been probed yet. Connect honeycombd and open this page again, or add a Magpie gateway plan on the API Keys page.")
		return
	}
	ui.Column().Style(s.Gap(4)).Children(func() {
		m.integrationRow("Connection", magpieConnectionText(status))
		if status.Endpoint != "" {
			m.integrationRow("Endpoint", status.Endpoint)
		}
		if status.GatewayName != "" {
			name := status.GatewayName
			if status.Version != "" {
				name = name + " " + status.Version
			}
			m.integrationRow("Gateway", name)
		}
		m.integrationRow("Models", strconv.Itoa(status.ModelCount))
		m.integrationRow("Route groups", strconv.Itoa(status.GroupCount))
		m.integrationRow("Cached quotas", strconv.Itoa(magpieQuotaCount(status, quotas)))
		m.integrationRow("Gateway key", "held by the daemon")
		if status.Error != "" {
			m.integrationRow("Last error", status.Error)
		}
		if quotas.Error != "" && quotas.Error != status.Error {
			m.integrationRow("Quota error", quotas.Error)
		}
		if len(quotas.Quotas) == 0 {
			if status.Reachable && status.QuotaCount == 0 {
				m.settingsHint("The gateway is online and has no cached quota yet.")
			}
			return
		}
		ui.Text("Cached quota summary").Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		shown := 0
		for _, entry := range quotas.Quotas {
			if shown == 4 {
				m.settingsHint(fmt.Sprintf("and %d more cached quota entries.", len(quotas.Quotas)-shown))
				break
			}
			ui.Text(magpieQuotaSummary(entry)).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
			shown++
		}
	})
}

// integrationRow draws one label and value row of an integration status card.
func (m *Model) integrationRow(label, value string) {
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		ui.Text(value).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
	})
}

// magpieConnectionText names the gateway state in plain words.
func magpieConnectionText(status daemonlink.MagpieStatus) string {
	if status.State == "unconfigured" || (status.State == "" && status.PlanID == "") {
		return "Not configured"
	}
	if status.Reachable || status.State == "online" {
		return "Online"
	}
	if status.State == "offline" {
		return "Offline"
	}
	return status.State
}

// magpieQuotaCount prefers the cached quota list length the quota read model
// carries and falls back to the status count.
func magpieQuotaCount(status daemonlink.MagpieStatus, quotas daemonlink.MagpieQuotas) int {
	if len(quotas.Quotas) > 0 {
		return len(quotas.Quotas)
	}
	return status.QuotaCount
}

// magpieQuotaSummary renders one cached quota entry as plain text.
func magpieQuotaSummary(entry daemonlink.MagpieQuotaEntry) string {
	name := strings.TrimSpace(entry.Name)
	if name == "" {
		name = strings.TrimSpace(entry.Provider)
	}
	if name == "" {
		name = "quota"
	}
	parts := []string{name}
	if entry.Plan != "" {
		parts = append(parts, entry.Plan)
	}
	if entry.Error != "" {
		parts = append(parts, "error: "+entry.Error)
		return strings.Join(parts, "  -  ")
	}
	for _, window := range entry.Windows {
		if text := magpieQuotaWindowText(window); text != "" {
			parts = append(parts, text)
		}
	}
	if entry.Balance != nil {
		if text := magpieQuotaBalanceText(*entry.Balance); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "  -  ")
}

// magpieQuotaWindowText renders one quota window, preferring the display text
// the gateway sent.
func magpieQuotaWindowText(window daemonlink.MagpieQuotaWindow) string {
	label := strings.TrimSpace(window.Window)
	if window.Unlimited {
		if label != "" {
			return label + ": unlimited"
		}
		return "unlimited"
	}
	value := strings.TrimSpace(window.Display)
	if value == "" {
		value = quotaPairText(window.Remaining, window.Limit, window.Unit)
	}
	if value == "" {
		return ""
	}
	if label != "" {
		return label + " " + value
	}
	return value
}

// magpieQuotaBalanceText renders one quota balance.
func magpieQuotaBalanceText(balance daemonlink.MagpieQuotaBalance) string {
	if balance.Unlimited {
		return "balance unlimited"
	}
	value := strings.TrimSpace(balance.Display)
	if value == "" {
		value = quotaPairText(balance.Remaining, balance.Limit, balance.Unit)
	}
	if value == "" {
		return ""
	}
	return "balance " + value
}

// quotaPairText formats a remaining and limit pair with an optional unit.
func quotaPairText(remaining, limit *float64, unit string) string {
	if remaining == nil && limit == nil {
		return ""
	}
	format := func(value *float64) string {
		if value == nil {
			return "?"
		}
		return strconv.FormatFloat(*value, 'f', -1, 64)
	}
	text := format(remaining) + "/" + format(limit)
	if strings.TrimSpace(unit) != "" {
		text = text + " " + strings.TrimSpace(unit)
	}
	return text
}

// ccswitchSection renders the CC Switch status and import rows of the
// Background and Plugins page: the detected tool count, the policy statistics
// the import can take and the ones it refuses, and the candidate list.
func (m *Model) ccswitchSection() {
	ui.TextInput(m.registry.ccswitchDir).Placeholder("CC Switch data folder (absolute path)").
		Label("CC Switch data folder").Style(s.MinWidth(0))
	ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
		m.textButton("Inspect CC Switch", func() bool { return false }, func() {
			m.act(func() error {
				m.inspectCCSwitch()
				return nil
			})
		}).Label("Inspect the CC Switch data folder")
		asSwitch(m.textButton("Store secrets", m.registry.ccswitchSecrets.Get, func() {
			m.registry.ccswitchSecrets.Set(!m.registry.ccswitchSecrets.Peek())
		}), m.registry.ccswitchSecrets.Get).Label("Store the secrets of CC Switch during an import")
		m.textButton("Import direct keys", func() bool { return false }, func() {
			m.act(func() error {
				m.importCCSwitch()
				return nil
			})
		}).Label("Import the direct key providers of CC Switch")
	})
	snapshot := m.registry.ccswitchSnapshot.Get()
	if strings.TrimSpace(snapshot.ConfigDir) == "" && snapshot.TotalProviders == 0 && len(snapshot.Candidates) == 0 {
		m.settingsHint("Enter a CC Switch data folder and inspect it to preview its providers. Nothing is read until you do, and an ACP Only subscription is never imported as a direct credential.")
		return
	}
	ui.Column().Style(s.Gap(4)).Children(func() {
		m.integrationRow("Detected tools", strconv.Itoa(snapshot.TotalProviders))
		m.integrationRow("Importable direct keys", strconv.Itoa(snapshot.ImportableCount))
		m.integrationRow("ACP Only (refused)", strconv.Itoa(snapshot.ACPOnlyCount))
		m.integrationRow("OAuth + ACP", strconv.Itoa(snapshot.OAuthDirectAndACPCount))
		m.integrationRow("Failover queue entries", strconv.Itoa(snapshot.FailoverQueueCount))
		for _, warning := range snapshot.Warnings {
			m.settingsHint(warning)
		}
		if len(snapshot.Candidates) == 0 {
			m.settingsHint("CC Switch has no provider in that folder.")
			return
		}
		ui.Text("Candidates").Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		shown := 0
		for _, candidate := range snapshot.Candidates {
			if shown == 12 {
				m.settingsHint(fmt.Sprintf("and %d more candidates.", len(snapshot.Candidates)-shown))
				break
			}
			ui.Text(ccswitchCandidateText(candidate)).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
			shown++
		}
	})
}

// ccswitchCandidateText renders one CC Switch candidate with its policy tag
// and whether the import would store it.
func ccswitchCandidateText(candidate daemonlink.CCSwitchCandidate) string {
	name := strings.TrimSpace(candidate.Name)
	if name == "" {
		name = strings.TrimSpace(candidate.ProviderID)
	}
	if name == "" {
		name = candidate.ID
	}
	parts := []string{name, candidatePolicyLabel(candidate.Policy)}
	if candidate.AppType != "" {
		parts = append(parts, candidate.AppType)
	}
	if candidate.Importable {
		parts = append(parts, "importable")
	} else if candidate.Guidance != "" {
		parts = append(parts, candidate.Guidance)
	} else if candidate.Reason != "" {
		parts = append(parts, "refused: "+candidate.Reason)
	} else {
		parts = append(parts, "refused")
	}
	if candidate.MaskedKey != "" {
		parts = append(parts, candidate.MaskedKey)
	}
	return strings.Join(parts, "  -  ")
}
