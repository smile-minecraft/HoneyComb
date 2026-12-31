package studio

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// dispatchSwitch is the setting that lets agents hand work to each other, as
// the daemon last told it.
type dispatchSwitch struct {
	// known is whether enabled is what the daemon said.
	known, enabled bool
	unsupported    bool
	// saving is whether a change is on its way.
	saving bool
	// err says why the last read or change failed.
	err string
	// asked numbers the reads and changes. An answer that a later one overtook
	// is dropped.
	asked uint64
}

// readDispatchSwitch asks the daemon for the setting. What is known already
// stays on screen until the answer lands.
func (m *Model) readDispatchSwitch() {
	link := m.registryLink()
	if link == nil || m.dispatch.saving {
		return
	}
	m.askDispatchSwitch("Could not read this setting: ", func() (daemonlink.AgentDispatch, error) {
		ctx, cancel := linkContext()
		defer cancel()
		return link.AgentDispatch(ctx)
	})
}

// followDispatchSwitch reads the setting again after it may have changed, when
// it was shown before. A change that is on its way brings its own answer.
func (m *Model) followDispatchSwitch() {
	if m.dispatch.asked > 0 {
		m.readDispatchSwitch()
	}
}

// setDispatchSwitch turns handing work between agents on or off. The switch
// moves once the daemon has stored the change.
func (m *Model) setDispatchSwitch(enabled bool) {
	if m.dispatch.saving {
		return
	}
	link := m.registryLink()
	if link == nil {
		m.dispatch.err = m.t(errNoDaemon.Error())
		m.refresh()
		return
	}
	m.dispatch.saving = true
	m.refresh()
	m.askDispatchSwitch("Could not save this setting: ", func() (daemonlink.AgentDispatch, error) {
		ctx, cancel := linkContext()
		defer cancel()
		return link.SetAgentDispatch(ctx, enabled)
	})
}

func (m *Model) askDispatchSwitch(failed string, ask func() (daemonlink.AgentDispatch, error)) {
	m.dispatch.asked++
	asked := m.dispatch.asked
	m.async(func() func() {
		state, err := ask()
		return func() {
			if m.dispatch.asked != asked {
				return
			}
			next := dispatchSwitch{asked: asked}
			switch {
			case daemonlink.IsMethodNotFound(err):
				next.unsupported = true
			case err != nil:
				next.known, next.enabled = m.dispatch.known, m.dispatch.enabled
				next.err = m.t(failed) + reason(err)
			default:
				next.known, next.enabled = true, state.Enabled
			}
			m.dispatch = next
			m.refresh()
		}
	})
}

// dispatchSetting draws the setting: what it lets the agents do, the button
// that turns it on or off, and when a change counts.
func (m *Model) dispatchSetting() {
	m.rev.Get()
	state := m.dispatch
	switch {
	case m.registryLink() == nil:
		m.settingsHint("This setting shows here once the background service runs.")
		return
	case state.unsupported:
		m.settingsHint("In this background service agents cannot hand work to each other yet. Update the background service to use it.")
		return
	}
	const dispatchTooltip = "An agent can open a new session and hand part of its work to another agent, which counts toward that agent's usage limits. Turning this off takes effect at once; turning it on applies to new sessions."
	ui.Row().Tooltip(m.tDyn(dispatchTooltip)).Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text(m.tDyn("Let agents hand work to other agents")).Style(m.uiText(12, s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0)), s.TextColor(m.tok("textPrimary")))
		if !state.known {
			return
		}
		label := "Off"
		if state.enabled {
			label = "On"
		}
		on := func() bool { return state.enabled }
		asSwitch(m.textButton(label, on, func() { m.setDispatchSwitch(!state.enabled) }), on).
			Label("Let agents hand work to other agents").Tooltip(m.tDyn(dispatchTooltip)).Disabled(state.saving)
	})
	switch {
	case state.err != "":
		ui.Text(state.err).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
		if !state.known {
			ui.Row().Children(func() {
				m.textButton("Try again", never, m.readDispatchSwitch).Label("Read the handing work setting again")
			})
		}
	case !state.known:
		m.settingsHint("Reading this setting...")
	}
}

// The sentences a read or a change of the prompt settings and of the two-pool
// quota is reported with when the daemon does not answer it.
const (
	promptReadFailed     = "Could not read the agent instructions: "
	promptSaveFailed     = "Could not save the agent instructions: "
	promptPreviewFailed  = "Could not build the preview: "
	swarmQuotaReadFailed = "Could not read the swarm limits: "
)

// promptSettingsState is the injected instructions honeycombd applies to agent
// sessions: whether they are injected and shared with subagents, the language
// the agent answers in and the additional rules, together with the presets and
// the caps the daemon serves. It also holds what the Agent instructions section
// keeps while a person edits it and the live preview of the prompt a session
// would receive.
type promptSettingsState struct {
	// rev numbers the changes of the state, so the bindings that show the
	// section build again when it moves.
	rev *ui.Signal[uint64]
	// view is the policy as honeycombd last reported it, with its metadata.
	view daemonlink.PromptSettingsView
	// known is whether view is what the daemon said.
	known, unsupported bool
	// saving is whether a change is on its way.
	saving bool
	// err says why the last read or change failed.
	err string
	// asked numbers the reads and changes. An answer that a later one overtook
	// is dropped.
	asked uint64
	// readAt is the number of daemon event batches the window had applied when
	// the page last read the policy.
	readAt int
	// customLanguage is the language a person types when none of the presets is
	// the one they want, and customOpen whether that field shows.
	customLanguage *ui.Signal[string]
	customOpen     bool
	// rules is the additional rules field and rulesDirty whether a person
	// changed it since the daemon last said what it holds.
	rules      *ui.Signal[string]
	rulesDirty bool
	// previewOpen is whether the live preview shows and previewRole the role it
	// renders the injected prompt for. preview is what the daemon rendered, and
	// previewAsked numbers the requests, so an answer a later one overtook is
	// dropped.
	previewOpen  bool
	previewRole  string
	preview      daemonlink.PromptPreviewResult
	previewKnown bool
	previewErr   string
	previewAsked uint64
}

// newPromptSettingsState seeds the Agent instructions section with the policy a
// daemon that stores none applies, so the section has a policy to show before
// the first answer lands.
func newPromptSettingsState() promptSettingsState {
	return promptSettingsState{
		rev:            ui.NewSignal(uint64(0)),
		view:           daemonlink.DefaultPromptSettingsView(),
		customLanguage: ui.NewSignal(""),
		rules:          ui.NewSignal(""),
		previewRole:    promptPreviewWorker,
	}
}

// showPromptSettings reads the prompt settings the Agents page shows: once when
// the page opens, and again after daemon events landed since the last read, so a
// page that is on screen shows what the daemon holds now. The window reads
// nothing while the page is away: honeycombd publishes a change to the policy as
// an event, and the page reads on the event that lands after it.
func (m *Model) showPromptSettings() {
	if m.prompt.unsupported {
		return
	}
	reloads := m.LiveReloads()
	if m.prompt.asked == 0 || m.prompt.readAt < reloads {
		m.prompt.readAt = reloads
		m.readPromptSettings()
	}
}

// readPromptSettings asks the daemon for the prompt injection policy. What is
// known already stays on screen until the answer lands.
func (m *Model) readPromptSettings() {
	link := m.registryLink()
	if link == nil || m.prompt.saving {
		return
	}
	m.askPromptSettings(promptReadFailed, false, func() (daemonlink.PromptSettingsView, error) {
		ctx, cancel := linkContext()
		defer cancel()
		return link.PromptSettings(ctx)
	})
}

// setPromptSettings stores one policy and shows what the daemon says it holds
// from then on.
func (m *Model) setPromptSettings(policy protocol.PromptInjectionPolicy) {
	if m.prompt.saving {
		return
	}
	link := m.registryLink()
	if link == nil {
		m.prompt.err = m.t(errNoDaemon.Error())
		m.bumpPrompt()
		m.refresh()
		return
	}
	m.prompt.saving = true
	m.bumpPrompt()
	m.refresh()
	m.askPromptSettings(promptSaveFailed, true, func() (daemonlink.PromptSettingsView, error) {
		ctx, cancel := linkContext()
		defer cancel()
		return link.SetPromptSettings(ctx, policy)
	})
}

// askPromptSettings runs one read or change of the prompt settings. store says
// whether the answer is the policy a person just stored, which decides whether
// the additional rules field is filled in again.
func (m *Model) askPromptSettings(failed string, store bool, ask func() (daemonlink.PromptSettingsView, error)) {
	m.prompt.asked++
	asked := m.prompt.asked
	m.async(func() func() {
		view, err := ask()
		return func() {
			if m.prompt.asked != asked {
				return
			}
			next := m.prompt
			next.asked, next.saving = asked, false
			switch {
			case daemonlink.IsMethodNotFound(err):
				next.unsupported, next.err = true, ""
			case err != nil:
				next.err = m.t(failed) + reason(err)
			default:
				next.known, next.err = true, ""
				next.view = view
				if store || !next.rulesDirty {
					next.rulesDirty = false
					next.rules.Set(view.Policy.CustomInstructions)
				}
				if promptIsCustomLanguage(view.Policy.ResponseLanguage, view.ResponseLanguages) {
					next.customOpen = true
					if next.customLanguage.Peek() != view.Policy.ResponseLanguage {
						next.customLanguage.Set(view.Policy.ResponseLanguage)
					}
				}
			}
			m.prompt = next
			m.bumpPrompt()
			if m.prompt.previewOpen {
				m.refreshPromptPreview()
			}
			m.refresh()
		}
	})
}

// bumpPrompt tells the bindings of the Agent instructions section that its
// state moved.
func (m *Model) bumpPrompt() {
	if m.prompt.rev != nil {
		m.prompt.rev.Set(m.prompt.rev.Peek() + 1)
	}
}

// setPromptInjection turns the injected agent instructions on or off.
func (m *Model) setPromptInjection(enabled bool) {
	policy := m.prompt.view.Policy
	policy.Enabled = promptPolicyBool(enabled)
	m.setPromptSettings(policy)
}

// setPromptSubagents decides whether subagents receive the injected instructions
// too.
func (m *Model) setPromptSubagents(inherit bool) {
	policy := m.prompt.view.Policy
	policy.InjectSubagents = promptPolicyBool(inherit)
	m.setPromptSettings(policy)
}

// setResponseLanguage pins the language the agent answers in. A preset closes
// the custom field; any other language is the one a person typed there.
func (m *Model) setResponseLanguage(language string) {
	policy := m.prompt.view.Policy
	policy.ResponseLanguage = language
	if !promptIsCustomLanguage(language, m.prompt.view.ResponseLanguages) {
		m.prompt.customOpen = false
	}
	m.setPromptSettings(policy)
}

// openCustomLanguage shows the custom language field without storing a language
// yet: the field stores what a person types.
func (m *Model) openCustomLanguage() {
	m.prompt.customOpen = true
	m.bumpPrompt()
	m.refresh()
}

// saveCustomLanguage stores the language a person typed in the custom field.
func (m *Model) saveCustomLanguage() {
	language := strings.TrimSpace(m.prompt.customLanguage.Peek())
	if language == "" {
		m.prompt.err = m.t("Enter the language the agent should reply in.")
		m.bumpPrompt()
		m.refresh()
		return
	}
	m.setResponseLanguage(language)
}

// promptRulesCap is the largest number of bytes of additional rules the daemon
// accepts.
func (m *Model) promptRulesCap() int {
	if limit := m.prompt.view.Limits.MaxCustomInstructionsBytes; limit > 0 {
		return limit
	}
	return protocol.MaxCustomInstructionsBytes
}

// setAdditionalRules stores the additional rules a person typed. Rules over the
// cap of the daemon are refused here, with the message of the row, so they
// never leave the window.
func (m *Model) setAdditionalRules() {
	rules := strings.TrimSpace(m.prompt.rules.Peek())
	if len(rules) > m.promptRulesCap() {
		m.prompt.err = m.t("The additional rules are larger than 8 KiB. Shorten them and save again.")
		m.bumpPrompt()
		m.refresh()
		return
	}
	policy := m.prompt.view.Policy
	policy.CustomInstructions = rules
	m.setPromptSettings(policy)
}

// resetAdditionalRules clears the additional rules and stores the empty block.
func (m *Model) resetAdditionalRules() {
	m.prompt.rules.Set("")
	policy := m.prompt.view.Policy
	policy.CustomInstructions = ""
	m.setPromptSettings(policy)
}

// togglePromptPreview shows or hides the live preview. Opening it renders the
// prompt again, so it shows what a session of that role would receive now.
func (m *Model) togglePromptPreview() {
	m.prompt.previewOpen = !m.prompt.previewOpen
	m.bumpPrompt()
	m.refresh()
	if m.prompt.previewOpen {
		m.refreshPromptPreview()
	}
}

// setPromptPreviewRole renders the preview for the lead or the worker prompt.
func (m *Model) setPromptPreviewRole(role string) {
	if m.prompt.previewRole == role {
		return
	}
	m.prompt.previewRole, m.prompt.previewKnown = role, false
	m.prompt.preview, m.prompt.previewErr = daemonlink.PromptPreviewResult{}, ""
	m.bumpPrompt()
	m.refresh()
	m.refreshPromptPreview()
}

// refreshPromptPreview renders the prompt a session of the role the preview
// shows would receive, with the policy the daemon applies. honeycombd renders it
// without starting an agent, so a preview costs nothing of a session.
func (m *Model) refreshPromptPreview() {
	link := m.registryLink()
	if link == nil {
		return
	}
	role, policy := m.prompt.previewRole, m.prompt.view.Policy
	m.prompt.previewAsked++
	asked := m.prompt.previewAsked
	m.async(func() func() {
		ctx, cancel := linkContext()
		defer cancel()
		result, err := link.PreviewPrompt(ctx, daemonlink.PromptPreviewRequest{Role: role, Policy: &policy})
		return func() {
			if m.prompt.previewAsked != asked {
				return
			}
			next := m.prompt
			next.previewErr = ""
			switch {
			case err != nil:
				next.previewErr = m.t(promptPreviewFailed) + reason(err)
			default:
				next.preview, next.previewKnown = result, true
			}
			m.prompt = next
			m.bumpPrompt()
			m.refresh()
		}
	})
}

// swarmQuotaState is the two-pool swarm concurrency quota honeycombd enforces,
// with the ceilings of both pools and what the Swarm concurrency section holds
// while a person edits it.
type swarmQuotaState struct {
	// rev numbers the changes of the state, so the bindings that show the
	// section build again when it moves.
	rev *ui.Signal[uint64]
	// view is the quota as honeycombd last reported it, with its ceilings.
	view daemonlink.DispatchQuotaView
	// known is whether view is what the daemon said.
	known, unsupported bool
	// saving is whether a change is on its way.
	saving bool
	// err says why the last read or change failed and notice what the last
	// change answered.
	err, notice string
	// asked numbers the reads and changes. An answer that a later one overtook
	// is dropped.
	asked uint64
	// readAt is the number of daemon event batches the window had applied when
	// the page last read the quota.
	readAt int
	// fields hold the quota as it was typed, and dirty whether a person changed
	// them since they were filled in.
	fields swarmQuotaFields
	dirty  bool
}

// swarmQuotaFields are the four fields of the Swarm concurrency section.
type swarmQuotaFields struct {
	workBeePerSession *ui.Signal[string]
	workBeeOverall    *ui.Signal[string]
	peerPerSession    *ui.Signal[string]
	peerOverall       *ui.Signal[string]
}

// seed fills the four fields with one quota.
func (f swarmQuotaFields) seed(policy protocol.SwarmConcurrencyPolicy) {
	f.workBeePerSession.Set(strconv.Itoa(policy.WorkBeePerSession))
	f.workBeeOverall.Set(strconv.Itoa(policy.WorkBeeOverall))
	f.peerPerSession.Set(strconv.Itoa(policy.PeerPerSession))
	f.peerOverall.Set(strconv.Itoa(policy.PeerOverall))
}

// newSwarmQuotaState seeds the Swarm concurrency section with the quota a daemon
// that stores none applies, so the fields hold the defaults before the first
// answer lands.
func newSwarmQuotaState() swarmQuotaState {
	state := swarmQuotaState{
		rev:  ui.NewSignal(uint64(0)),
		view: daemonlink.DefaultDispatchQuotaView(),
		fields: swarmQuotaFields{
			workBeePerSession: ui.NewSignal(""),
			workBeeOverall:    ui.NewSignal(""),
			peerPerSession:    ui.NewSignal(""),
			peerOverall:       ui.NewSignal(""),
		},
	}
	state.fields.seed(state.view.Policy)
	return state
}

// showSwarmQuota reads the swarm concurrency quota the Agents page shows, the
// way showPromptSettings reads the prompt settings.
func (m *Model) showSwarmQuota() {
	if m.swarm.unsupported {
		return
	}
	reloads := m.LiveReloads()
	if m.swarm.asked == 0 || m.swarm.readAt < reloads {
		m.swarm.readAt = reloads
		m.readSwarmQuota()
	}
}

// readSwarmQuota asks the daemon for the two-pool swarm concurrency quota. What
// is known already stays on screen until the answer lands.
func (m *Model) readSwarmQuota() {
	link := m.registryLink()
	if link == nil || m.swarm.saving {
		return
	}
	m.askSwarmQuota(swarmQuotaReadFailed, false, "", func() (daemonlink.DispatchQuotaView, error) {
		ctx, cancel := linkContext()
		defer cancel()
		return link.DispatchQuota(ctx)
	})
}

// setSwarmQuota stores one quota and says what the daemon answered.
func (m *Model) setSwarmQuota(policy protocol.SwarmConcurrencyPolicy, notice string) {
	if m.swarm.saving {
		return
	}
	link := m.registryLink()
	if link == nil {
		m.swarm.err = m.t(errNoDaemon.Error())
		m.bumpSwarm()
		m.refresh()
		return
	}
	m.swarm.saving, m.swarm.notice = true, ""
	m.bumpSwarm()
	m.refresh()
	m.askSwarmQuota(m.t("Could not save the swarm limits."), true, notice, func() (daemonlink.DispatchQuotaView, error) {
		ctx, cancel := linkContext()
		defer cancel()
		return link.SetDispatchQuota(ctx, policy)
	})
}

// askSwarmQuota runs one read or change of the two-pool quota. store says
// whether the answer is the quota a person just stored, and notice is what that
// change says.
func (m *Model) askSwarmQuota(failed string, store bool, notice string, ask func() (daemonlink.DispatchQuotaView, error)) {
	m.swarm.asked++
	asked := m.swarm.asked
	m.async(func() func() {
		view, err := ask()
		return func() {
			if m.swarm.asked != asked {
				return
			}
			next := m.swarm
			next.asked, next.saving = asked, false
			switch {
			case daemonlink.IsMethodNotFound(err):
				next.unsupported, next.err, next.notice = true, "", ""
			case err != nil:
				next.err, next.notice = m.t(failed)+" "+reason(err), ""
			default:
				next.known, next.err = true, ""
				next.view = view
				if store || !next.dirty {
					next.dirty = false
					next.fields.seed(view.Policy)
				}
				if store {
					next.notice = notice
				}
			}
			m.swarm = next
			m.bumpSwarm()
			m.refresh()
		}
	})
}

// bumpSwarm tells the bindings of the Swarm concurrency section that its state
// moved.
func (m *Model) bumpSwarm() {
	if m.swarm.rev != nil {
		m.swarm.rev.Set(m.swarm.rev.Peek() + 1)
	}
}

// saveSwarmQuota stores the quota the four fields describe, when it is one the
// daemon accepts.
func (m *Model) saveSwarmQuota() {
	fields := m.swarm.fields
	policy, key, limit := swarmQuotaPolicy(swarmQuotaInput{
		workBeePerSession: fields.workBeePerSession.Peek(),
		workBeeOverall:    fields.workBeeOverall.Peek(),
		peerPerSession:    fields.peerPerSession.Peek(),
		peerOverall:       fields.peerOverall.Peek(),
	}, m.swarm.view.Limits)
	if key != "" {
		m.swarm.err, m.swarm.notice = m.tf(key, limit), ""
		m.bumpSwarm()
		m.refresh()
		return
	}
	m.setSwarmQuota(policy, m.t("Swarm limits saved."))
}

// resetSwarmQuota fills the four fields with the quota a daemon that stores none
// applies and stores it.
func (m *Model) resetSwarmQuota() {
	policy := daemonlink.DefaultDispatchQuotaView().Policy
	m.swarm.fields.seed(policy)
	m.setSwarmQuota(policy, m.t("Swarm limits reset to defaults."))
}
