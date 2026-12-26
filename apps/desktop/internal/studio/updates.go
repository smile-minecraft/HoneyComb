package studio

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// UpdateHost is the part of the app that replaces it with a newer version.
type UpdateHost struct {
	// Version is the version that runs.
	Version string
	// Enabled reports whether this build can update itself.
	Enabled func() bool
	// Check looks for a newer version and shows what it found.
	Check func()
	// AutomaticChecks reports whether the app looks for updates by itself.
	AutomaticChecks    func() bool
	SetAutomaticChecks func(bool)
	// AutomaticInstalls reports whether updates install without asking.
	AutomaticInstalls    func() bool
	SetAutomaticInstalls func(bool)
}

// OnUpdates sets the host the settings page works with.
func (m *Model) OnUpdates(host UpdateHost) { m.updates = &host }

// updatesSection is the settings card about the version of the app.
func (m *Model) updatesSection() {
	host := m.updates
	if host == nil {
		return
	}
	m.settingsHeading("Updates")
	m.settingsCard("Updates", func() {
		ui.Dynamic(func() {
			m.read()
			if !host.Enabled() {
				ui.Text(m.tf("HoneyComb Studio %s", host.Version)).Style(m.uiText(12, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
				m.settingsHint("This copy does not update itself. Get a new version where you got this one.")
				return
			}
			m.updateRow(m.tf("HoneyComb Studio %s", host.Version), "Updates are signed. One that was tampered with is not installed.", func() {
				m.textButtonDyn(m.tDyn("Check now"), func() bool { return false }, func() { host.Check() }).Label("Check for updates")
			})
			toggle := func(title, hint, label string, on func() bool, set func(bool)) {
				m.updateRow(title, hint, func() {
					text := "Off"
					if on() {
						text = "On"
					}
					asSwitch(m.textButtonDyn(m.tDyn(text), on, func() {
						m.act(func() error {
							set(!on())
							return nil
						})
					}), on).Label(label)
				})
			}
			toggle("Look for updates every day", "The app asks GitHub for the newest version and sends nothing about you.",
				"Toggle automatic update checks", host.AutomaticChecks, host.SetAutomaticChecks)
			toggle("Install updates without asking", "A new version is used the next time the app starts.",
				"Toggle automatic update installs", host.AutomaticInstalls, host.SetAutomaticInstalls)
		})
	})
}

// updateRow draws a title with its explanation in a tooltip and a control at the end.
func (m *Model) updateRow(title, hint string, control func()) {
	row := ui.Row().Style(s.Gap(10), s.Align(s.Center))
	if hint != "" {
		row.Tooltip(m.tDyn(hint))
	}
	row.Children(func() {
		ui.Text(m.tDyn(title)).Style(m.uiText(12, s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0)), s.TextColor(m.tok("textPrimary")))
		control()
	})
}

// OpenSettings opens the settings panel.
func (m *Model) OpenSettings() {
	m.act(func() error {
		m.shell.OpenSettings()
		return nil
	})
}
