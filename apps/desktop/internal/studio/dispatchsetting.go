package studio

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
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
		m.dispatch.err = errNoDaemon.Error()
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
				next.err = failed + reason(err)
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
		m.settingsHint("In this background service agents cannot hand work to each other yet. Update honeycombd to use it.")
		return
	}
	ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text("Let agents hand work to other agents").Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
			m.settingsHint("An agent can open a new session and give part of its work to another agent. That session shows below the one it came from, and counts toward the usage limits of the agent that does the work.")
		})
		if !state.known {
			return
		}
		label := "Off"
		if state.enabled {
			label = "On"
		}
		m.textButton(label, func() bool { return state.enabled }, func() { m.setDispatchSwitch(!state.enabled) }).
			Label("Let agents hand work to other agents").Checked(func() bool { return state.enabled }).
			Disabled(state.saving)
	})
	switch {
	case state.err != "":
		ui.Text(state.err).Label("Handing work setting error").Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
		if !state.known {
			ui.Row().Children(func() {
				m.textButton("Try again", func() bool { return false }, m.readDispatchSwitch).Label("Read the handing work setting again")
			})
		}
	case !state.known:
		m.settingsHint("Reading this setting...")
	default:
		m.settingsHint("Turning this off takes effect at once, and work already handed out goes on. Turning it on reaches an agent when it starts, so open a new session to use it.")
	}
}
