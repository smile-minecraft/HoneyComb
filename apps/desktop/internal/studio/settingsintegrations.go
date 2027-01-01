package studio

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// authPolicyTooltip explains the auth policy tags shown on stored plan rows.
const authPolicyTooltip = "Plan tags: API Key, Coding Plan, OAuth + ACP, ACP Only. An ACP Only subscription signs in through an agent and is never stored as a direct credential."

// magpieStatusSection renders the Magpie Gateway rows of the Integrations page:
// connection state, endpoint, model and route group counts and the cached quota
// summary. It never shows the gateway key.
func (m *Model) magpieStatusSection() {
	status := m.registry.magpieStatus.Get()
	quotas := m.registry.magpieQuotas.Get()
	if status.State == "" && quotas.State == "" {
		m.settingsHint("Magpie Gateway has not been checked yet. Connect the background service or add a Magpie gateway plan in Models & Keys.")
		return
	}
	ui.Column().Style(s.Gap(4)).Children(func() {
		m.integrationRow(m.t("Connection"), magpieConnectionText(status))
		if status.Endpoint != "" {
			m.integrationRow(m.t("Endpoint"), status.Endpoint)
		}
		if status.GatewayName != "" {
			name := status.GatewayName
			if status.Version != "" {
				name = name + " " + status.Version
			}
			m.integrationRow(m.t("Gateway"), name)
		}
		m.integrationRow(m.t("Models"), strconv.Itoa(status.ModelCount))
		m.integrationRow(m.t("Route groups"), strconv.Itoa(status.GroupCount))
		m.integrationRow(m.t("Cached quotas"), strconv.Itoa(magpieQuotaCount(status, quotas)))
		m.integrationRow(m.t("Gateway key"), m.t("held by the daemon"))
		if status.Error != "" {
			m.integrationRow(m.t("Last error"), status.Error)
		}
		if quotas.Error != "" && quotas.Error != status.Error {
			m.integrationRow(m.t("Quota error"), quotas.Error)
		}
		if len(quotas.Quotas) == 0 {
			if status.Reachable && status.QuotaCount == 0 {
				m.settingsHint("The gateway is online and has no cached quota yet.")
			}
			return
		}
		ui.Text(m.tDyn("Cached quota summary")).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		shown := 0
		for _, entry := range quotas.Quotas {
			if shown == 4 {
				m.settingsHint(m.tf("and %d more cached quota entries.", len(quotas.Quotas)-shown))
				break
			}
			ui.Text(func() string { return m.magpieQuotaSummary(entry) }).Style(m.metaText(), s.FontFeatures("tnum"), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
			shown++
		}
	})
}

// integrationRow draws one label and value row of an integration status card.
func (m *Model) integrationRow(label, value string) {
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(m.tDyn(label)).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		ui.Text(m.tDyn(value)).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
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
func (m *Model) magpieQuotaSummary(entry daemonlink.MagpieQuotaEntry) string {
	name := strings.TrimSpace(entry.Name)
	if name == "" {
		name = strings.TrimSpace(entry.Provider)
	}
	if name == "" {
		name = m.t("quota")
	}
	parts := []string{name}
	if entry.Plan != "" {
		parts = append(parts, entry.Plan)
	}
	if entry.Error != "" {
		parts = append(parts, m.tf("error: %s", entry.Error))
		return strings.Join(parts, "  -  ")
	}
	for _, window := range entry.Windows {
		if text := m.magpieQuotaWindowText(window); text != "" {
			parts = append(parts, text)
		}
	}
	if entry.Balance != nil {
		if text := m.magpieQuotaBalanceText(*entry.Balance); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "  -  ")
}

// magpieQuotaWindowText renders one quota window, preferring the display text
// the gateway sent.
func (m *Model) magpieQuotaWindowText(window daemonlink.MagpieQuotaWindow) string {
	label := strings.TrimSpace(window.Window)
	if window.Unlimited {
		if label != "" {
			return m.tf("%s: unlimited", label)
		}
		return m.t("unlimited")
	}
	value := strings.TrimSpace(window.Display)
	if value == "" {
		value = quotaPairText(window.Remaining, window.Limit, window.Unit)
	}
	if value == "" {
		return ""
	}
	if label != "" {
		return m.tf("%s %s", label, value)
	}
	return value
}

// magpieQuotaBalanceText renders one quota balance.
func (m *Model) magpieQuotaBalanceText(balance daemonlink.MagpieQuotaBalance) string {
	if balance.Unlimited {
		return m.t("balance unlimited")
	}
	value := strings.TrimSpace(balance.Display)
	if value == "" {
		value = quotaPairText(balance.Remaining, balance.Limit, balance.Unit)
	}
	if value == "" {
		return ""
	}
	return m.tf("balance %s", value)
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
	ui.TextInput(m.registry.ccswitchDir).Placeholder(m.tDyn("CC Switch data folder (absolute path)")).
		Tooltip(m.tDyn("Enter a CC Switch data folder and inspect it to preview providers. Subscriptions tied to an agent are never imported as direct credentials.")).
		Label("CC Switch data folder").Style(s.MinWidth(0))
	ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
		m.textButton("Inspect CC Switch", never, func() {
			m.act(func() error {
				m.inspectCCSwitch()
				return nil
			})
		}).Label("Inspect the CC Switch data folder")
		asSwitch(m.textButton("Store secrets", m.registry.ccswitchSecrets.Get, func() {
			m.registry.ccswitchSecrets.Set(!m.registry.ccswitchSecrets.Peek())
		}), m.registry.ccswitchSecrets.Get).Label("Store the secrets of CC Switch during an import")
		m.textButton("Import direct keys", never, func() {
			m.act(func() error {
				m.importCCSwitch()
				return nil
			})
		}).Label("Import the direct key providers of CC Switch")
	})
	snapshot := m.registry.ccswitchSnapshot.Get()
	if strings.TrimSpace(snapshot.ConfigDir) == "" && snapshot.TotalProviders == 0 && len(snapshot.Candidates) == 0 {
		return
	}
	ui.Column().Style(s.Gap(4)).Children(func() {
		m.integrationRow(m.t("Detected tools"), strconv.Itoa(snapshot.TotalProviders))
		m.integrationRow(m.t("Importable direct keys"), strconv.Itoa(snapshot.ImportableCount))
		m.integrationRow(m.t("ACP Only (refused)"), strconv.Itoa(snapshot.ACPOnlyCount))
		m.integrationRow("OAuth + ACP", strconv.Itoa(snapshot.OAuthDirectAndACPCount))
		m.integrationRow(m.t("Failover queue entries"), strconv.Itoa(snapshot.FailoverQueueCount))
		for _, warning := range snapshot.Warnings {
			m.settingsHint(warning)
		}
		if len(snapshot.Candidates) == 0 {
			m.settingsHint("CC Switch has no provider in that folder.")
			return
		}
		ui.Text(m.tDyn("Candidates")).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		shown := 0
		for _, candidate := range snapshot.Candidates {
			if shown == 12 {
				m.settingsHint(m.tf("and %d more candidates.", len(snapshot.Candidates)-shown))
				break
			}
			ui.Text(m.ccswitchCandidateText(candidate)).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
			shown++
		}
	})
}

// ccswitchCandidateText renders one CC Switch candidate with its policy tag
// and whether the import would store it.
func (m *Model) ccswitchCandidateText(candidate daemonlink.CCSwitchCandidate) string {
	name := strings.TrimSpace(candidate.Name)
	if name == "" {
		name = strings.TrimSpace(candidate.ProviderID)
	}
	if name == "" {
		name = candidate.ID
	}
	parts := []string{name, m.t(candidatePolicyLabel(candidate.Policy))}
	if candidate.AppType != "" {
		parts = append(parts, candidate.AppType)
	}
	if candidate.Importable {
		parts = append(parts, m.t("importable"))
	} else if candidate.Guidance != "" {
		parts = append(parts, candidate.Guidance)
	} else if candidate.Reason != "" {
		parts = append(parts, m.tf("refused: %s", candidate.Reason))
	} else {
		parts = append(parts, m.t("refused"))
	}
	if candidate.MaskedKey != "" {
		parts = append(parts, candidate.MaskedKey)
	}
	return strings.Join(parts, "  -  ")
}
