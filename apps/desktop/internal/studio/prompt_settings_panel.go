package studio

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The two run roles the live preview of the Agent instructions section renders
// the injected prompt for: a session that leads a swarm and one that takes its
// share of the work.
const (
	promptPreviewLead   = protocol.RunRoleLead
	promptPreviewWorker = protocol.RunRoleWorker
)

// The sentences the Agent instructions and Swarm concurrency sections say while
// they wait for the daemon or cannot reach it. The rest of their words are the
// messages of the language plugins, which the section looks up by their English
// text.
const (
	promptSectionUnavailable  = "This setting shows here once the background service runs."
	swarmQuotaUnsupported     = "In this background service the swarm limits cannot be set yet. Update the background service to use it."
	promptSettingsUnsupported = "In this background service agent instructions cannot be set yet. Update the background service to use it."
	promptPreviewBuilding     = "Building the preview..."
)

// promptInstructionSection draws the Agent instructions section of the Agents
// page: the switches that inject the HoneyComb instructions, the response
// language chooser, the additional rules and the collapsible live preview of
// the prompt a session would receive.
func (m *Model) promptInstructionSection() {
	m.prompt.rev.Get()
	state := m.prompt
	switch {
	case m.registryLink() == nil:
		m.settingsHint(promptSectionUnavailable)
		return
	case state.unsupported:
		m.settingsHint(promptSettingsUnsupported)
		return
	}
	if state.known {
		m.settingsHint("Agent instructions are sent to every new session before your first message. The conversation stays unchanged.")
		m.promptSwitchRow("Inject agent instructions", "When disabled, sessions start without the HoneyComb instructions.",
			state.view.Policy.IsEnabled(), state.saving, m.setPromptInjection)
		m.promptSwitchRow("Also inject agent instructions into subagents", "Subagents inherit the same instructions when this is on.",
			state.view.Policy.InjectsSubagents(), state.saving, m.setPromptSubagents)
		m.promptResponseLanguageRow(state)
		m.promptRulesRow(state)
		m.promptPreviewRow(state)
	} else if state.err == "" {
		m.settingsHint("Reading the agent instructions...")
	}
	m.promptErrorRow(state)
}

// promptSwitchRow draws one injection switch beside the setting it turns on and
// off. The switch is named after the setting, and its tooltip explains what the
// setting does.
func (m *Model) promptSwitchRow(name, tooltip string, on, saving bool, set func(bool)) {
	ui.Row().Tooltip(m.t(tooltip)).Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text(m.t(name)).Style(m.uiText(12, s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0)), s.TextColor(m.tok("textPrimary")))
		label := m.t("Off")
		if on {
			label = m.t("On")
		}
		settled := on
		asSwitch(m.textButton(label, func() bool { return settled }, func() { set(!settled) }), func() bool { return settled }).
			Label(m.t(name)).Tooltip(m.t(tooltip)).Disabled(saving)
	})
}

// promptResponseLanguageRow draws the response language chooser: one choice per
// preset the daemon serves, plus the custom language field for a language that
// has no preset.
func (m *Model) promptResponseLanguageRow(state promptSettingsState) {
	language := state.view.Policy.ResponseLanguage
	custom := promptIsCustomLanguage(language, state.view.ResponseLanguages)
	ui.Column().Style(s.Gap(6)).Children(func() {
		ui.Text(m.t("Response language")).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		ui.Text(m.t("The agent replies in this language unless you ask for another one in the conversation.")).Style(
			m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")),
		)
		ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label(m.t("Response language")).Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, preset := range state.view.ResponseLanguages {
				code := preset
				label := m.t(responseLanguageLabel(code))
				taken := code == language
				asChoice(m.textButton(label, func() bool { return taken }, func() { m.setResponseLanguage(code) }), taken).
					Label(m.t("Response language") + " " + label).Disabled(state.saving)
			}
			asChoice(m.textButton(m.t("Custom"), func() bool { return custom }, m.openCustomLanguage), custom).
				Label(m.t("Response language") + " " + m.t("Custom")).Disabled(state.saving)
		})
		if !state.customOpen {
			return
		}
		ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
			ui.TextInput(state.customLanguage).Placeholder(m.t("Language name, for example Korean")).
				Tooltip(m.t("Enter the language the agent should reply in.")).
				Label("Custom response language").Style(s.Grow(1), s.MinWidth(0))
			m.textButton(m.t("Save"), never, m.saveCustomLanguage).
				Label("Save the response language").Disabled(state.saving)
		})
	})
}

// promptRulesRow draws the additional rules field, the cap the daemon enforces
// on it and the buttons that store and clear the rules.
func (m *Model) promptRulesRow(state promptSettingsState) {
	ui.Column().Label("Additional rules").Style(s.Gap(4)).Children(func() {
		ui.Text(m.t("Additional rules")).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
		ui.TextArea(state.rules).Lines(2, 5).Label("Additional rules").
			Placeholder(m.t("Extra rules the agent follows in every session.")).
			OnChange(func() { m.prompt.rulesDirty = true }).
			Style(m.uiText(12), s.Width(s.Fill), s.MinWidth(0), s.Radius(cornerControl))
		ui.Text(m.t("Additional rules are limited to 8 KiB.")).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			m.textButton(m.t("Save"), never, m.setAdditionalRules).Label("Save the additional rules").Disabled(state.saving)
			m.textButton(m.t("Reset"), never, m.resetAdditionalRules).Label("Reset the additional rules").Disabled(state.saving)
		})
	})
}

// promptPreviewRow draws the collapsible live preview of the prompt a session
// would receive: the role it renders for, the button that builds it again and
// the prompt the daemon rendered with its estimated token count.
func (m *Model) promptPreviewRow(state promptSettingsState) {
	ui.Column().Style(s.Gap(6)).Children(func() {
		label := m.t("Show preview")
		if state.previewOpen {
			label = m.t("Hide preview")
		}
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(m.t("Live preview")).Style(
				m.uiText(12, s.FontWeight(s.Medium)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")),
			)
			m.textButton(label, func() bool { return state.previewOpen }, m.togglePromptPreview).Label(label)
		})
		if !state.previewOpen {
			return
		}
		ui.Row().Role(ui.RoleRadioGroup).FocusGroup(ui.Horizontal).Label(m.t("Role")).Style(s.Gap(6), s.Wrap(true)).Children(func() {
			for _, role := range []string{promptPreviewLead, promptPreviewWorker} {
				picked := role
				name := m.t(promptPreviewRoleLabel(picked))
				taken := state.previewRole == picked
				asChoice(m.textButton(name, func() bool { return taken }, func() { m.setPromptPreviewRole(picked) }), taken).
					Label(m.t("Role") + " " + name)
			}
		})
		m.textButton(m.t("Refresh"), never, m.refreshPromptPreview).Label("Refresh the preview")
		switch {
		case state.previewErr != "":
			ui.Text(state.previewErr).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
		case !state.previewKnown:
			m.settingsHint(promptPreviewBuilding)
		case strings.TrimSpace(state.preview.Rendered) == "":
			m.settingsHint("No preview yet. Turn on agent instructions, then refresh.")
		default:
			ui.Column().Style(
				s.Gap(4), s.Padding(10), s.Radius(cornerCard), s.Background(m.tok("bgSurface")), s.Width(s.Fill),
			).Children(func() {
				ui.Text(state.preview.Rendered).Style(
					m.monoText(), s.SingleLine(false), s.Width(s.Fill), s.TextColor(m.tok("textSecondary")),
				)
				ui.Text(m.tf("Estimated %d tokens", state.preview.EstimatedTokens)).Style(
					m.metaText(), s.TextColor(m.tok("textMuted")),
				)
			})
		}
	})
}

// promptErrorRow says why the last read or change of the agent instructions
// failed, and offers the read again while nothing is known yet.
func (m *Model) promptErrorRow(state promptSettingsState) {
	if state.err == "" {
		return
	}
	ui.Text(state.err).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
	if state.known {
		return
	}
	ui.Row().Children(func() {
		m.textButton("Try again", never, m.readPromptSettings).Label("Read the agent instructions again")
	})
}

// swarmQuotaSection draws the Swarm concurrency section: the four limits of the
// two pools, the buttons that store and reset them, and what the last change
// said.
func (m *Model) swarmQuotaSection() {
	m.swarm.rev.Get()
	state := m.swarm
	switch {
	case m.registryLink() == nil:
		m.settingsHint(promptSectionUnavailable)
		return
	case state.unsupported:
		m.settingsHint(swarmQuotaUnsupported)
		return
	case state.known:
		m.settingsHint("Limits how many dispatched tasks run at the same time.")
	default:
		if state.err == "" {
			m.settingsHint("Reading the swarm limits...")
		}
	}
	if state.known {
		ui.Column().Style(s.Gap(8)).Children(func() {
			m.swarmQuotaField("WorkBee per session", state.fields.workBeePerSession, state.view.Limits.MaxWorkBeeConcurrency)
			m.swarmQuotaField("WorkBee overall", state.fields.workBeeOverall, state.view.Limits.MaxWorkBeeConcurrency)
			m.swarmQuotaField("Peer agent per session", state.fields.peerPerSession, state.view.Limits.MaxPeerConcurrency)
			m.swarmQuotaField("Peer agent overall", state.fields.peerOverall, state.view.Limits.MaxPeerConcurrency)
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			m.textButton(m.t("Save"), never, m.saveSwarmQuota).Label("Save the swarm limits").Disabled(state.saving)
			m.textButton(m.t("Reset"), never, m.resetSwarmQuota).Label("Reset the swarm limits").Disabled(state.saving)
		})
		ui.Text(state.notice).Hidden(func() bool { return state.notice == "" }).Style(
			m.metaText(), s.SingleLine(false), s.TextColor(m.tok("statusSuccess")),
		)
	}
	if state.err == "" {
		return
	}
	ui.Text(state.err).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
	if state.known {
		return
	}
	ui.Row().Children(func() {
		m.textButton("Try again", never, m.readSwarmQuota).Label("Read the swarm limits again")
	})
}

// swarmQuotaField draws one numeric limit of the Swarm concurrency section. The
// tooltip names the numbers it takes, and it is what an invalid entry is
// reported with.
func (m *Model) swarmQuotaField(key string, field *ui.Signal[string], ceiling int) {
	limit := ceiling
	if limit <= 0 {
		limit = protocol.MaxWorkBeeConcurrency
	}
	tip := m.tf("Enter a number between 1 and %d.", limit)
	ui.Row().Tooltip(tip).Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text(m.t(key)).Style(
			m.uiText(12, s.FontWeight(s.Medium)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")),
		)
		ui.TextInput(field).Label(m.t(key)).Tooltip(tip).OnChange(func() { m.swarm.dirty = true }).Style(
			m.uiText(12), s.Width(92), s.MinWidth(0), s.Radius(cornerControl),
		)
	})
}

// responseLanguageLabel is the English name of a response language preset, which
// is also the key of the language plugins hold the name under. A language
// without a preset is its own name.
func responseLanguageLabel(code string) string {
	switch code {
	case protocol.ResponseLanguageAuto:
		return "Auto"
	case protocol.ResponseLanguageEnglish:
		return "English"
	case protocol.ResponseLanguageTraditionalChinese:
		return "Traditional Chinese"
	case protocol.ResponseLanguageSimplifiedChinese:
		return "Simplified Chinese"
	case protocol.ResponseLanguageJapanese:
		return "Japanese"
	default:
		return code
	}
}

// promptIsCustomLanguage reports whether a response language is none of the
// presets the daemon serves, so the custom field is the one that holds it.
func promptIsCustomLanguage(language string, presets []string) bool {
	return !slices.Contains(presets, language)
}

// promptPreviewRoleLabel names one role the live preview renders the injected
// prompt for, as the key of the language plugins.
func promptPreviewRoleLabel(role string) string {
	if role == promptPreviewLead {
		return "Lead"
	}
	return "Worker"
}

// promptPolicyBool is a policy flag of the prompt injection policy, which an
// unset flag keeps apart from an explicit false.
func promptPolicyBool(value bool) *bool {
	v := value
	return &v
}

// swarmQuotaInput is what the four fields of the Swarm concurrency section hold
// as they were typed.
type swarmQuotaInput struct {
	workBeePerSession string
	workBeeOverall    string
	peerPerSession    string
	peerOverall       string
}

// swarmQuotaPolicy reads the four quota fields as the two-pool quota they
// describe. A field that is not a whole number between 1 and the ceiling of its
// pool, and a per-session quota above the overall quota of its pool, are
// reported with the message key the section shows and the number that message
// carries. An empty key means the daemon can store the quota.
func swarmQuotaPolicy(input swarmQuotaInput, limits daemonlink.DispatchQuotaLimits) (protocol.SwarmConcurrencyPolicy, string, int) {
	const countKey = "Enter a number between 1 and %d."
	workBeePerSession, ok := quotaCount(input.workBeePerSession, limits.MaxWorkBeeConcurrency)
	if !ok {
		return protocol.SwarmConcurrencyPolicy{}, countKey, limits.MaxWorkBeeConcurrency
	}
	workBeeOverall, ok := quotaCount(input.workBeeOverall, limits.MaxWorkBeeConcurrency)
	if !ok {
		return protocol.SwarmConcurrencyPolicy{}, countKey, limits.MaxWorkBeeConcurrency
	}
	if workBeePerSession > workBeeOverall {
		return protocol.SwarmConcurrencyPolicy{}, "WorkBee per session can be at most %d.", workBeeOverall
	}
	peerPerSession, ok := quotaCount(input.peerPerSession, limits.MaxPeerConcurrency)
	if !ok {
		return protocol.SwarmConcurrencyPolicy{}, countKey, limits.MaxPeerConcurrency
	}
	peerOverall, ok := quotaCount(input.peerOverall, limits.MaxPeerConcurrency)
	if !ok {
		return protocol.SwarmConcurrencyPolicy{}, countKey, limits.MaxPeerConcurrency
	}
	if peerPerSession > peerOverall {
		return protocol.SwarmConcurrencyPolicy{}, "Peer agent per session can be at most %d.", peerOverall
	}
	return protocol.SwarmConcurrencyPolicy{
		WorkBeePerSession: workBeePerSession,
		WorkBeeOverall:    workBeeOverall,
		PeerPerSession:    peerPerSession,
		PeerOverall:       peerOverall,
	}, "", 0
}

// quotaCount reads one quota field as a whole number between 1 and ceiling.
func quotaCount(field string, ceiling int) (int, bool) {
	value, err := strconv.Atoi(strings.TrimSpace(field))
	if err != nil || value < 1 || value > ceiling {
		return 0, false
	}
	return value, true
}
