package studio

import (
	"context"
	"reflect"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// workBeeID is the agent HoneyComb brings along. It has no account of its own:
// it runs on a model the user picked in Settings.
const workBeeID = "workbee"

// preferredAgents is the order a new conversation looks for an agent in when
// the user has not worked with one yet. The others follow by name.
var preferredAgents = []string{"claude", "codex", "opencode"}

// agentStage says how far an agent is from being of use.
type agentStage int

const (
	// agentReady can start a conversation.
	agentReady agentStage = iota
	// agentNeedsModel is WorkBee without a model.
	agentNeedsModel
	// agentInstalling has its connector on the way.
	agentInstalling
	// agentNeedsConnector is installed, but HoneyComb can not talk to it yet.
	agentNeedsConnector
	// agentMissing is not on this computer.
	agentMissing
)

// agentStage reads the stage of an agent.
func (m *Model) agentStage(agent daemonlink.ACPAgent) agentStage {
	switch {
	case agent.ID == workBeeID && m.registry.workbee.Get() == "":
		return agentNeedsModel
	case agent.Installed:
		return agentReady
	case agent.Installing:
		return agentInstalling
	case agent.NeedsConnector && agent.AgentFound:
		return agentNeedsConnector
	default:
		return agentMissing
	}
}

// applyAgents takes over the agents of a snapshot. An unchanged list is left
// alone: replacing it would rebuild the rows under the pointer.
func (m *Model) applyAgents(snap daemonlink.Snapshot) {
	if !reflect.DeepEqual(m.registry.agents.Peek(), snap.Agents) {
		m.registry.agents.Set(snap.Agents)
	}
	m.registry.workbee.Set(snap.WorkBeeModel)
}

// refreshAgents looks for the agents again. The user installs them in a
// terminal, and comes back to the window when that is done.
func (m *Model) refreshAgents() {
	link := m.registryLink()
	if link == nil {
		return
	}
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		agents, err := link.ACPList(ctx)
		if err != nil {
			return nil
		}
		return func() {
			m.live.mu.Lock()
			m.live.snapshot.Agents = slices.Clone(agents)
			m.live.mu.Unlock()
			if !reflect.DeepEqual(m.registry.agents.Peek(), agents) {
				m.registry.agents.Set(agents)
				m.refresh()
			}
		}
	})
}

// readyAgents lists the agents a conversation can start with, best first: the
// preferred ones, then the others by name, then WorkBee.
func (m *Model) readyAgents() []daemonlink.ACPAgent {
	var ready []daemonlink.ACPAgent
	for _, agent := range m.registry.agents.Get() {
		if m.agentStage(agent) == agentReady {
			ready = append(ready, agent)
		}
	}
	slices.SortStableFunc(ready, m.compareAgents)
	return ready
}

// compareAgents orders agents by how likely the user wants them.
func (m *Model) compareAgents(a, b daemonlink.ACPAgent) int {
	rank := func(agent daemonlink.ACPAgent) int {
		if agent.ID == workBeeID {
			return len(preferredAgents) + 1
		}
		if at := slices.Index(preferredAgents, agent.ID); at >= 0 {
			return at
		}
		return len(preferredAgents)
	}
	if d := rank(a) - rank(b); d != 0 {
		return d
	}
	return strings.Compare(strings.ToLower(a.Title()), strings.ToLower(b.Title()))
}

// nextAgent is the agent of the next new conversation: the one the user picked,
// else the one they worked with last, else the best one there is. It is the
// zero value when none is ready.
func (m *Model) nextAgent() daemonlink.ACPAgent {
	ready := m.readyAgents()
	find := func(id string) (daemonlink.ACPAgent, bool) {
		for _, agent := range ready {
			if agent.ID == id {
				return agent, true
			}
		}
		return daemonlink.ACPAgent{}, false
	}
	if agent, ok := find(m.registry.chosen.Get()); ok {
		return agent
	}
	var last daemonlink.Session
	for _, session := range m.Snapshot().Sessions {
		if session.ParentID != "" {
			// An agent picked the agent of this one, not the user.
			continue
		}
		if _, ok := find(session.Agent); ok && session.CreatedAt.After(last.CreatedAt) {
			last = session
		}
	}
	if agent, ok := find(last.Agent); ok {
		return agent
	}
	if len(ready) > 0 {
		return ready[0]
	}
	return daemonlink.ACPAgent{}
}

// agentTitle is the name of an agent by its id.
func (m *Model) agentTitle(id string) string {
	for _, agent := range m.registry.agents.Get() {
		if agent.ID == id {
			return agent.Title()
		}
	}
	return id
}

// openAgentSetup shows what is missing for an agent to be ready.
func (m *Model) openAgentSetup() {
	m.shell.OpenOnboarding()
	m.refreshAgents()
	m.refresh()
}

// installConnector asks the daemon for the connector of an agent.
func (m *Model) installConnector(id string) {
	link := m.registryAvailable()
	if link == nil {
		return
	}
	m.registry.notice.Set("")
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		err := link.InstallConnector(ctx, id)
		return func() {
			if err != nil {
				m.registry.notice.Set(m.tf("Could not set up %s: %s", m.agentTitle(id), reason(err)))
			}
			m.refreshAgents()
		}
	})
}

// copyInstallCommand puts the command that installs an agent on the clipboard.
func (m *Model) copyInstallCommand(agent daemonlink.ACPAgent) {
	if m.ctx == nil {
		return
	}
	m.ctx.WriteClipboard(installCommand(agent))
	m.registry.notice.Set(m.tf("Copied. Run it in a terminal, sign in to %s there once, and come back.", agent.Title()))
}

// installCommand is the command that installs the agent itself, or an empty
// string when its hint is a sentence to read.
func installCommand(agent daemonlink.ACPAgent) string {
	hint := agent.InstallHint
	if agent.NeedsConnector {
		hint = agent.AgentHint
	}
	for _, tool := range []string{"npm ", "curl ", "brew ", "pip ", "pipx ", "uv "} {
		if strings.HasPrefix(hint, tool) {
			return hint
		}
	}
	return ""
}

// setupAgents are the agents the wizard shows: all that are here in some form,
// and the preferred ones to begin with.
func (m *Model) setupAgents() []daemonlink.ACPAgent {
	var out []daemonlink.ACPAgent
	for _, agent := range m.registry.agents.Get() {
		if agent.ID == workBeeID {
			continue
		}
		if m.agentStage(agent) != agentMissing || slices.Contains(preferredAgents, agent.ID) {
			out = append(out, agent)
		}
	}
	m.sortAgents(out)
	return out
}

// sortAgents puts the agents that are here in some form first. Nothing else
// about their state counts: a row must not move while its agent is set up, or
// the next click lands on another one.
func (m *Model) sortAgents(agents []daemonlink.ACPAgent) {
	missing := func(agent daemonlink.ACPAgent) int {
		if m.agentStage(agent) == agentMissing {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(agents, func(a, b daemonlink.ACPAgent) int {
		if d := missing(a) - missing(b); d != 0 {
			return d
		}
		return m.compareAgents(a, b)
	})
}

// agentRow draws one agent, what is missing, and the one thing to do about it.
// allowPrimary lets only the first setup action in a view use a filled primary
// button, keeping at most one primary button per view.
func (m *Model) agentRow(agent daemonlink.ACPAgent, allowPrimary bool) {
	stage := m.agentStage(agent)
	name := agent.Title()
	ui.Row().Label(name+" agent").Style(s.Width(s.Fill), s.Padding(8, 0), s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Row().Style(
			s.Width(32), s.Height(32), s.NoShrink(true), s.Radius(cornerControl),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(m.tok("bgSurface")),
		).Children(func() {
			m.agentLogoView(agent.ID, 20, "textPrimary")
		})
		ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(name).Style(m.uiText(13, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
			ui.Text(m.agentStageText(agent, stage)).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
			if agent.InstallError != "" && stage == agentNeedsConnector {
				ui.Text(func() string { return m.tf("The last try failed: %s", agent.InstallError) }).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
			}
		})
		switch {
		case stage == agentReady:
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(m.tok("statusSuccess")))
				ui.Text(m.tDyn("Ready")).Style(m.uiText(12), s.TextColor(m.tok("textPrimary")))
			})
		case stage == agentInstalling:
			ui.Text(m.tDyn("Setting up...")).Style(m.uiText(12, s.NoWrap(true)), s.TextColor(m.tok("textSecondary")))
		case stage == agentNeedsConnector:
			setUp := func() { m.installConnector(agent.ID) }
			if allowPrimary && len(m.readyAgents()) == 0 {
				m.primaryButton("Set up", setUp).Label(func() string { return m.t("Set up") + " " + name })
			} else {
				m.textButtonDyn(m.tDyn("Set up"), never, setUp).Label(func() string { return m.t("Set up") + " " + name })
			}
		case stage == agentNeedsModel:
			m.textButtonDyn(m.tDyn("Choose a model"), never, func() { m.openSettingsPage(settingsTabModels) }).Label("Choose a model for " + name)
		case installCommand(agent) != "":
			m.textButtonDyn(m.tDyn("Copy install command"), never, func() { m.copyInstallCommand(agent) }).Label("Copy the install command of " + name)
		}
		if agent.Source == "custom" {
			m.textButtonDyn(m.tDyn("Remove"), never, func() { m.removeCustomAgent(agent.ID) }).Label("Remove the " + agent.ID + " agent")
		}
	})
}

// agentStageText says in a sentence where an agent stands.
func (m *Model) agentStageText(agent daemonlink.ACPAgent, stage agentStage) string {
	switch stage {
	case agentReady:
		if agent.ID == workBeeID {
			return m.tf("Runs on %s", m.registry.workbee.Get())
		}
		return m.t("Uses its own account and settings")
	case agentNeedsModel:
		return m.t("Comes with HoneyComb and runs on a model of your choice")
	case agentInstalling:
		return m.t("Downloading the connector. This can take a few minutes.")
	case agentNeedsConnector:
		return m.t("Installed. HoneyComb needs a connector to talk to it, a download of a few hundred megabytes.")
	default:
		if installCommand(agent) == "" && agent.InstallHint != "" {
			// A hint the catalog knows is read in the language in use, so an
			// install sentence is never left in English; a command stays the
			// command it is.
			return m.tf("Not installed. %s", m.t(agent.InstallHint))
		}
		return m.t("Not installed")
	}
}

// openSettingsPage opens one page of the settings panel.
func (m *Model) openSettingsPage(page string) {
	target := normalizeSettingsTab(page)
	m.act(func() error {
		if m.shell.Onboarding().IsOpen() {
			m.shell.Onboarding().Close()
		}
		m.shell.OpenSettings()
		section := ""
		switch page {
		case settingsTabFonts:
			section = "Typography"
		case settingsTabModels:
			section = "WorkBee model"
		case settingsTabSubscriptions, settingsTabAPIKeys:
			m.settingsNav.linking.Set(true)
			m.registry.useAPIKey.Set(page == settingsTabAPIKeys)
		}
		m.settingsNav.section.Set(section)
		m.settingsTab.Set(target)
		if target == settingsTabModels || target == settingsTabAgents || target == settingsTabIntegrations || target == settingsTabGeneral {
			m.refreshRegistry()
		}
		return nil
	})
}

// agentPicker names the agent of a conversation below the composer. A new
// conversation can still change it; a running one belongs to its agent.
func (m *Model) agentPicker() {
	if m.mode != ModeLive || m.shell.Rail().ActiveProjectID() == "" {
		return
	}
	if session, ok := m.selectedSession(); ok {
		for _, record := range m.Snapshot().Sessions {
			if record.ID == session.ID && record.Agent != "" {
				ui.Row().Label("Agent of this session: "+m.agentTitle(record.Agent)).Style(
					s.Gap(5), s.Align(s.Center), s.NoShrink(true),
				).Children(func() {
					m.agentLogoView(record.Agent, 14, "textMuted")
					ui.Text(m.agentTitle(record.Agent)).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
				})
			}
		}
		return
	}
	next := m.nextAgent()
	label, color := next.Title(), "textSecondary"
	if next.ID == "" {
		label, color = "Set up an agent", "accentHoney"
	}
	open := m.agentPickerOpen
	button := asButton(ui.Row()).Label("Agent: "+label).Style(
		s.Height(24), s.Padding(0, 6), s.Margin(0, 0, 0, -6), s.Gap(5), s.Radius(cornerControl), s.NoShrink(true), s.Align(s.Center), s.Cursor(s.CursorPointer),
	).OnClick(func() {
		if next.ID == "" {
			m.openAgentSetup()
			return
		}
		open.Set(!open.Peek())
	})
	m.hoverFill(button, cornerControl)
	button.Children(func() {
		if next.ID != "" {
			m.agentLogoView(next.ID, 14, color)
		}
		ui.Text(label).Style(m.uiText(12, s.NoWrap(true)), s.TextColor(m.tok(color)))
		m.minimalChevronDown(11, "textMuted")
	})
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Label("Agents").Style(
			s.Width(240), s.Padding(6), s.Gap(0), s.Radius(cornerControl), s.Background(m.tok("bgElevated")),
			s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")), m.panelShadow(),
		)
		for _, agent := range m.readyAgents() {
			m.agentPickerRow(agent.ID, agent.Title(), agent.ID == next.ID, func() {
				open.Set(false)
				m.registry.chosen.Set(agent.ID)
				m.refresh()
				m.composerFocus.Set(true)
			})
		}
		ui.Box().Style(s.Height(1), s.Margin(5, 8), s.Background(m.tok("borderHairline")))
		m.pickerRow("Set up more agents", false, func() {
			open.Set(false)
			m.openAgentSetup()
		})
	}, ui.Placement{Side: ui.SideTop, Offset: 6})
}

// pickerRow is one line of a popover picker.
func (m *Model) pickerRow(label string, chosen bool, pick func()) ui.Element {
	return m.agentPickerRow("", label, chosen, pick)
}

// agentPickerRow is one line of the agent picker, with an optional leading
// agent logo when agentID is non-empty.
func (m *Model) agentPickerRow(agentID, label string, chosen bool, pick func()) ui.Element {
	row := asButton(ui.Row()).Label(label).Style(
		s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Gap(8), s.Radius(cornerControl), s.Align(s.Center), s.Cursor(s.CursorPointer),
	).OnClick(pick)
	m.hoverFill(row, cornerControl)
	row.Children(func() {
		if agentID != "" {
			m.agentLogoView(agentID, 16, "textPrimary")
		}
		ui.Text(label).Style(m.uiText(13, s.SingleLine(true)), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary")))
		if chosen {
			m.iconView("check", 14, "accentHoney")
		}
	})
	return row
}
