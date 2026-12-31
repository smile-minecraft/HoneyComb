package studio

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The sentences the Resource efficiency section says while it waits for the
// daemon or faces one that predates the resource control plane. The rest of its
// words are the messages of the language plugins, which the section looks up by
// their English text.
const (
	resourceSectionUnavailable = "This setting shows here once the background service runs."
	resourceBudgetUnsupported  = "In this background service the resource limits cannot be set yet. Update the background service to use it."
	resourceSectionHint        = "How the background service shares one computer between agents, and what it observes right now."
	resourceReading            = "Reading the resource limits..."
	resourceReadFailed         = "Could not read the resource limits."
	resourceSaveFailed         = "Could not save the resource limits."
	resourceSaved              = "Resource limits saved."
	resourceReset              = "Resource limits reset to defaults."
	resourceIdleRefused        = "The idle seconds must be a number between %d and %d."
	resourceSlotsRefused       = "The heavy compile slots must be a number between %d and %d."
	resourceJobsRefused        = "The compile threads must be a number between %d and %d."
	resourceRangeTip           = "Enter a number between %d and %d."
)

// resourceDraft are the three shared-resource switches of the Resource
// efficiency section, as a person set them and before the daemon stores them.
type resourceDraft struct {
	inProcessWorkBee    bool
	preferHTTPMCP       bool
	shareToolchainCache bool
}

// resourceFields are the three numeric limits of the Resource efficiency
// section, as they were typed.
type resourceFields struct {
	subagentIdle *ui.Signal[string]
	heavySlots   *ui.Signal[string]
	jobsPerAgent *ui.Signal[string]
}

// seed fills the three fields with one budget.
func (f resourceFields) seed(policy protocol.ResourceBudgetPolicy) {
	f.subagentIdle.Set(strconv.Itoa(policy.SubagentIdleSeconds))
	f.heavySlots.Set(strconv.Itoa(policy.GlobalHeavyExecSlots))
	f.jobsPerAgent.Set(strconv.Itoa(policy.ToolchainJobsPerAgent))
}

// resourceSettingsState is the machine-wide resource budget honeycombd enforces
// and what it observes of this computer right now: the agent processes, the
// embedded WorkBee sessions, the pooled MCP servers, the heavy-exec gate and the
// memory it has left. It also holds what the section keeps while a person edits
// the limits.
type resourceSettingsState struct {
	// rev numbers the changes of the state, so the bindings that show the
	// section build again when it moves.
	rev *ui.Signal[uint64]
	// budget is the budget and the bounds as honeycombd last reported them.
	budget daemonlink.ResourceBudgetView
	// status is what honeycombd observed the last time it answered.
	status daemonlink.ResourceStatus
	// known is whether budget is what the daemon said, telemetryKnown whether
	// status is, and unsupported whether the daemon predates the resource
	// control plane.
	known, telemetryKnown, unsupported bool
	// saving is whether a change is on its way.
	saving bool
	// err says why the last read or change failed and notice what the last
	// change answered.
	err, notice string
	// asked numbers the reads and changes. An answer that a later one overtook
	// is dropped.
	asked uint64
	// readAt is the number of daemon event batches the window had applied when
	// the page last read the budget.
	readAt int
	// fields hold the three numeric limits as they were typed, draft the three
	// shared-resource switches, and dirty whether a person changed either since
	// the daemon last said what it holds.
	fields resourceFields
	draft  resourceDraft
	dirty  bool
}

// newResourceSettingsState seeds the Resource efficiency section with the budget
// a daemon that stores none applies, so the section has limits to show before
// the first answer lands.
func newResourceSettingsState() *resourceSettingsState {
	state := &resourceSettingsState{
		rev:    ui.NewSignal(uint64(0)),
		budget: daemonlink.DefaultResourceBudgetView(),
		status: daemonlink.DefaultResourceStatus(),
		fields: resourceFields{
			subagentIdle: ui.NewSignal(""),
			heavySlots:   ui.NewSignal(""),
			jobsPerAgent: ui.NewSignal(""),
		},
	}
	state.seed(state.budget.Policy)
	return state
}

// seed fills the fields and the switches with one budget.
func (s *resourceSettingsState) seed(policy protocol.ResourceBudgetPolicy) {
	s.fields.seed(policy)
	s.draft = resourceDraft{
		inProcessWorkBee:    policy.InProcessWorkBeeEnabled(),
		preferHTTPMCP:       policy.PreferHTTPVirtualMCPEnabled(),
		shareToolchainCache: policy.ShareToolchainCacheEnabled(),
	}
}

// resourceSettingsPanels keeps the Resource efficiency section of each window,
// keyed by the window so two windows of one process never share a form draft or
// a pending save. It is the single seam the section reads its state through.
var resourceSettingsPanels sync.Map // map[*Model]*resourceSettingsState

// resourcePanel is the Resource efficiency state of this window.
func (m *Model) resourcePanel() *resourceSettingsState {
	if state, ok := resourceSettingsPanels.Load(m); ok {
		return state.(*resourceSettingsState)
	}
	state, _ := resourceSettingsPanels.LoadOrStore(m, newResourceSettingsState())
	return state.(*resourceSettingsState)
}

// bumpResource tells the bindings of the Resource efficiency section that its
// state moved.
func (m *Model) bumpResource() {
	state := m.resourcePanel()
	state.rev.Set(state.rev.Peek() + 1)
}

// resourceAnswer is what one read of the resource control plane answered: the
// budget the daemon applies and what it observes of this computer.
type resourceAnswer struct {
	budget    daemonlink.ResourceBudgetReport
	telemetry daemonlink.ResourceTelemetryReport
}

// showResourceSettings reads the resource budget and the telemetry the Resources
// page shows: once when the page opens, and again after daemon events landed
// since the last read, so a page that is on screen shows what the daemon holds
// now.
func (m *Model) showResourceSettings() {
	state := m.resourcePanel()
	if state.unsupported {
		return
	}
	reloads := m.LiveReloads()
	if state.asked == 0 || state.readAt < reloads {
		state.readAt = reloads
		m.readResourceSettings()
	}
}

// readResourceSettings asks the daemon for the resource budget and what it
// observes right now. What is known already stays on screen until the answer
// lands.
func (m *Model) readResourceSettings() {
	link := m.registryLink()
	if link == nil || m.resourcePanel().saving {
		return
	}
	m.askResourceSettings(m.t(resourceReadFailed), false, "", func() (resourceAnswer, error) {
		ctx, cancel := linkContext()
		defer cancel()
		budget, err := link.ResourceBudget(ctx)
		if err != nil {
			return resourceAnswer{}, err
		}
		telemetry, err := link.ResourceTelemetry(ctx)
		if err != nil {
			return resourceAnswer{}, err
		}
		return resourceAnswer{budget: budget, telemetry: telemetry}, nil
	})
}

// setResourceBudget stores one budget and says what the daemon answered.
func (m *Model) setResourceBudget(policy protocol.ResourceBudgetPolicy, notice string) {
	state := m.resourcePanel()
	if state.saving {
		return
	}
	link := m.registryLink()
	if link == nil {
		state.err = m.t(errNoDaemon.Error())
		m.bumpResource()
		m.refresh()
		return
	}
	state.saving, state.notice = true, ""
	m.bumpResource()
	m.refresh()
	m.askResourceSettings(m.t(resourceSaveFailed), true, notice, func() (resourceAnswer, error) {
		ctx, cancel := linkContext()
		defer cancel()
		view, err := link.ResourceBudgetSet(ctx, policy)
		if err != nil {
			return resourceAnswer{}, err
		}
		telemetry, telErr := link.ResourceTelemetry(ctx)
		if telErr != nil {
			// The limits have already been saved on honeycombd; keep the save
			// result even if the follow-up telemetry refresh hits a transient error.
			telemetry = daemonlink.ResourceTelemetryReport{}
		}
		return resourceAnswer{
			budget:    daemonlink.ResourceBudgetReport{View: view, Supported: true},
			telemetry: telemetry,
		}, nil
	})
}

// askResourceSettings runs one read or change of the resource budget. store says
// whether the answer is the budget a person just stored, which decides whether
// the fields are filled in again, and notice is what that change says.
func (m *Model) askResourceSettings(failed string, store bool, notice string, ask func() (resourceAnswer, error)) {
	asked := m.resourcePanel().asked + 1
	m.resourcePanel().asked = asked
	m.async(func() func() {
		answer, err := ask()
		return func() {
			state := m.resourcePanel()
			if state.asked != asked {
				return
			}
			state.saving = false
			switch {
			case daemonlink.IsMethodNotFound(err):
				state.unsupported, state.err, state.notice = true, "", ""
			case err != nil:
				state.err, state.notice = failed+" "+reason(err), ""
			default:
				state.unsupported = !answer.budget.Supported
				state.known, state.err = answer.budget.Supported, ""
				state.budget = answer.budget.View
				if answer.telemetry.Supported {
					state.telemetryKnown = true
					state.status = answer.telemetry.Status
				} else if !store {
					state.telemetryKnown = false
				}
				if store || !state.dirty {
					state.dirty = false
					state.seed(state.budget.Policy)
				}
				if store {
					state.notice = notice
				}
			}
			m.bumpResource()
			m.refresh()
		}
	})
}

// markResourceDirty records that a person typed into one of the three numeric
// limits, so an answer that lands while they type never overwrites the field.
func (m *Model) markResourceDirty() {
	state := m.resourcePanel()
	state.dirty, state.notice = true, ""
	m.bumpResource()
	m.refresh()
}

// toggleResourceSwitch flips one of the three shared-resource switches of the
// draft and draws the section again.
func (m *Model) toggleResourceSwitch(which func(*resourceDraft)) {
	state := m.resourcePanel()
	if state.saving || state.unsupported {
		return
	}
	which(&state.draft)
	state.dirty, state.notice = true, ""
	m.bumpResource()
	m.refresh()
}

// resourcePolicyInput is what the six controls of the Resource efficiency
// section hold as a person left them.
type resourcePolicyInput struct {
	subagentIdle        string
	heavySlots          string
	jobsPerAgent        string
	inProcessWorkBee    bool
	preferHTTPMCP       bool
	shareToolchainCache bool
}

// resourceRefusal names the field a person typed wrong and the bounds it broke.
// An empty key says every field holds a number the daemon accepts.
type resourceRefusal struct {
	key  string
	low  int
	high int
}

// resourceBounded reads one limit as a whole number between low and high.
func resourceBounded(field string, low, high int) (int, bool) {
	value, err := strconv.Atoi(strings.TrimSpace(field))
	if err != nil || value < low || value > high {
		return 0, false
	}
	return value, true
}

// resourcePolicyFromInput builds the budget the six controls describe on top of
// the budget the daemon applies for the limits this section does not show, so a
// save never lowers a limit a person did not touch. The refusal names the field
// that holds no number the daemon accepts.
func resourcePolicyFromInput(in resourcePolicyInput, base protocol.ResourceBudgetPolicy, limits daemonlink.ResourceBudgetLimits) (protocol.ResourceBudgetPolicy, resourceRefusal) {
	idle, ok := resourceBounded(in.subagentIdle, limits.MinSeconds, limits.MaxSeconds)
	if !ok {
		return protocol.ResourceBudgetPolicy{}, resourceRefusal{
			key: resourceIdleRefused, low: limits.MinSeconds, high: limits.MaxSeconds,
		}
	}
	slots, ok := resourceBounded(in.heavySlots, limits.MinGlobalHeavyExecSlots, limits.MaxGlobalHeavyExecSlots)
	if !ok {
		return protocol.ResourceBudgetPolicy{}, resourceRefusal{
			key: resourceSlotsRefused, low: limits.MinGlobalHeavyExecSlots, high: limits.MaxGlobalHeavyExecSlots,
		}
	}
	jobs, ok := resourceBounded(in.jobsPerAgent, limits.MinToolchainJobsPerAgent, limits.MaxToolchainJobsPerAgent)
	if !ok {
		return protocol.ResourceBudgetPolicy{}, resourceRefusal{
			key: resourceJobsRefused, low: limits.MinToolchainJobsPerAgent, high: limits.MaxToolchainJobsPerAgent,
		}
	}
	policy := base.Normalize()
	policy.SubagentIdleSeconds = idle
	policy.GlobalHeavyExecSlots = slots
	policy.ToolchainJobsPerAgent = jobs
	inProcess, preferHTTP, sharedCache := in.inProcessWorkBee, in.preferHTTPMCP, in.shareToolchainCache
	policy.InProcessWorkBee = &inProcess
	policy.PreferHTTPVirtualMCP = &preferHTTP
	policy.ShareToolchainCache = &sharedCache
	return policy, resourceRefusal{}
}

// resourceInput reads the six controls as a person left them.
func (s *resourceSettingsState) input() resourcePolicyInput {
	return resourcePolicyInput{
		subagentIdle:        s.fields.subagentIdle.Peek(),
		heavySlots:          s.fields.heavySlots.Peek(),
		jobsPerAgent:        s.fields.jobsPerAgent.Peek(),
		inProcessWorkBee:    s.draft.inProcessWorkBee,
		preferHTTPMCP:       s.draft.preferHTTPMCP,
		shareToolchainCache: s.draft.shareToolchainCache,
	}
}

// saveResourceSettings stores the budget the six controls describe, when every
// field holds a number the daemon accepts.
func (m *Model) saveResourceSettings() {
	state := m.resourcePanel()
	policy, refusal := resourcePolicyFromInput(state.input(), state.budget.Policy, state.budget.Limits)
	if refusal.key != "" {
		state.err, state.notice = m.tf(refusal.key, refusal.low, refusal.high), ""
		m.bumpResource()
		m.refresh()
		return
	}
	m.setResourceBudget(policy, m.t(resourceSaved))
}

// resetResourceSettings stores the budget a daemon that stores none applies and
// updates the controls once the daemon accepts the reset.
func (m *Model) resetResourceSettings() {
	policy := protocol.DefaultResourceBudgetPolicy()
	m.setResourceBudget(policy, m.t(resourceReset))
}

// resourceEfficiencySection draws the Resource efficiency panel: what honeycombd
// observes of this computer right now and the limits it throttles agents and MCP
// servers under.
func (m *Model) resourceEfficiencySection() {
	m.rev.Get()
	m.resourcePanel().rev.Get()
	m.showResourceSettings()
	state := *m.resourcePanel()
	switch {
	case m.registryLink() == nil:
		m.settingsHint(resourceSectionUnavailable)
		return
	case state.unsupported:
		m.settingsHint(resourceBudgetUnsupported)
	case state.known:
		m.settingsHint(resourceSectionHint)
	default:
		if state.err == "" {
			m.settingsHint(resourceReading)
		}
	}
	if state.known {
		if m.sectionIs("Resource limits") {
			m.resourceControlCard(state)
		} else if state.telemetryKnown {
			m.resourceTelemetryCard(state)
		} else {
			m.settingsHint("Telemetry unavailable")
		}
	}
	m.resourceErrorRow(state)
}

// resourceTelemetryCard draws what honeycombd observes of this computer right
// now: the agent processes and embedded WorkBee sessions it runs, the MCP
// servers it pools, the heavy-exec gate it gates builds with and the memory it
// has left.
func (m *Model) resourceTelemetryCard(state resourceSettingsState) {
	status := state.status
	ui.Column().Label("Live resource telemetry").Style(s.Gap(6)).Children(func() {
		m.resourceStatRow(m.t("Agent processes running"), strconv.Itoa(status.LiveAgentProcesses))
		m.resourceStatRow(m.t("Embedded WorkBee sessions"), strconv.Itoa(status.EmbeddedWorkBeeSessions))
		m.resourceStatRow(m.t("Shared MCP servers"),
			m.tf("%d of %d answering", status.HealthyMCPServers, status.PooledMCPServers))
		m.resourceStatRow(m.t("Heavy compile slots"),
			m.tf("%d of %d in use, %d waiting", status.ExecGateInUse, status.ExecGateCapacity, status.ExecGateQueued))
		m.resourceStatRow(m.t("Free memory on this computer"), resourceBytesLabel(status.FreeMemoryBytes))
	})
	ui.Text(m.t("Memory is low: heavy work waits until memory is free again.")).
		Hidden(func() bool { return !status.MemoryLowWatermark }).
		Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
}

// resourceStatRow draws one observation of the telemetry card: what it counts
// beside what honeycombd counted.
func (m *Model) resourceStatRow(label, value string) {
	ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(m.uiText(12), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
		ui.Text(value).Style(m.metaText(), s.NoWrap(true), s.TextColor(m.tok("textPrimary")))
	})
}

// resourceControlCard draws the six limits a person sets and the buttons that
// store them or put the defaults back.
func (m *Model) resourceControlCard(state resourceSettingsState) {
	limits := state.budget.Limits
	ui.Column().Style(s.Gap(8)).Children(func() {
		m.resourceSwitchRow("Run WorkBee inside the background service",
			"A WorkBee worker runs in the same process instead of one child process per worker.",
			state.draft.inProcessWorkBee, state.saving, func() {
				m.toggleResourceSwitch(func(d *resourceDraft) { d.inProcessWorkBee = !d.inProcessWorkBee })
			})
		m.resourceSwitchRow("Share one HTTP MCP server between agents",
			"Agents reach their MCP servers through one shared HTTP server instead of one process per agent.",
			state.draft.preferHTTPMCP, state.saving, func() {
				m.toggleResourceSwitch(func(d *resourceDraft) { d.preferHTTPMCP = !d.preferHTTPMCP })
			})
		m.resourceSwitchRow("Share one build cache between agents",
			"Agents share one build and package cache instead of downloading and compiling their own.",
			state.draft.shareToolchainCache, state.saving, func() {
				m.toggleResourceSwitch(func(d *resourceDraft) { d.shareToolchainCache = !d.shareToolchainCache })
			})
		m.resourceNumberField("Idle seconds before a subagent sleeps",
			"A subagent that stays idle this long is put to sleep.", state.fields.subagentIdle,
			limits.MinSeconds, limits.MaxSeconds)
		m.resourceNumberField("Heavy compile slots for the whole computer",
			"How many builds and tests run at the same time across every agent on this computer.",
			state.fields.heavySlots, limits.MinGlobalHeavyExecSlots, limits.MaxGlobalHeavyExecSlots)
		m.resourceNumberField("Compile threads per agent",
			"How many parallel compiler jobs one agent may start.", state.fields.jobsPerAgent,
			limits.MinToolchainJobsPerAgent, limits.MaxToolchainJobsPerAgent)
	})
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		m.textButton(m.t("Save"), never, m.saveResourceSettings).
			Label(m.t("Save the resource limits")).Disabled(state.saving)
		m.textButton(m.t("Reset to defaults"), never, m.resetResourceSettings).
			Label(m.t("Reset the resource limits to defaults")).Disabled(state.saving)
	})
	ui.Text(state.notice).Hidden(func() bool { return state.notice == "" }).Style(
		m.metaText(), s.SingleLine(false), s.TextColor(m.tok("statusSuccess")),
	)
}

// resourceSwitchRow draws one shared-resource switch beside the setting it turns
// on and off. The switch is named after the setting, and its tooltip explains
// what the setting does.
func (m *Model) resourceSwitchRow(name, tooltip string, on, saving bool, flip func()) {
	ui.Row().Tooltip(m.t(tooltip)).Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text(m.t(name)).Style(m.uiText(12, s.FontWeight(s.Medium)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
		label := m.t("Off")
		if on {
			label = m.t("On")
		}
		settled := on
		asSwitch(m.textButton(label, func() bool { return settled }, flip), func() bool { return settled }).
			Label(m.t(name)).Tooltip(m.t(tooltip)).Disabled(saving)
	})
}

// resourceNumberField draws one numeric limit of the Resource efficiency
// section. The tooltip names the numbers it takes, and it is what an entry
// outside them is reported with.
func (m *Model) resourceNumberField(name, tooltip string, field *ui.Signal[string], low, high int) {
	if high <= 0 {
		high = low
	}
	tip := m.tf(resourceRangeTip, low, high) + " " + m.t(tooltip)
	ui.Row().Tooltip(tip).Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Text(m.t(name)).Style(
			m.uiText(12, s.FontWeight(s.Medium)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")),
		)
		ui.TextInput(field).Label(m.t(name)).Tooltip(tip).OnChange(m.markResourceDirty).Style(
			m.uiText(12), s.Width(92), s.MinWidth(0), s.Radius(cornerControl),
		)
	})
}

// resourceErrorRow says why the last read or change failed, and offers to read
// the limits again while nothing is known.
func (m *Model) resourceErrorRow(state resourceSettingsState) {
	if state.err == "" {
		return
	}
	ui.Text(state.err).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
	if state.known {
		return
	}
	ui.Row().Children(func() {
		m.textButton(m.t("Try again"), never, m.readResourceSettings).
			Label(m.t("Read the resource limits again")).Disabled(state.saving)
	})
}

// resourceBytesLabel draws a byte count as the size a person reads: gibibytes
// with one decimal, mebibytes under a gibibyte and kibibytes under a mebibyte.
func resourceBytesLabel(bytes uint64) string {
	const (
		gibibyte = uint64(1) << 30
		mebibyte = uint64(1) << 20
		kibibyte = uint64(1) << 10
	)
	switch {
	case bytes >= gibibyte:
		return fmt.Sprintf("%.1f GiB", float64(bytes)/float64(gibibyte))
	case bytes >= mebibyte:
		return fmt.Sprintf("%.0f MiB", float64(bytes)/float64(mebibyte))
	case bytes >= kibibyte:
		return fmt.Sprintf("%.0f KiB", float64(bytes)/float64(kibibyte))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
