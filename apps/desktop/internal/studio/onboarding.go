package studio

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// wizardInset is the distance of everything in the wizard to its edges.
const wizardInset = 24

// onboardingView draws the setup wizard: which agents are ready, and the folder
// they work in. It ends in the first conversation.
func (m *Model) onboardingView() {
	ui.Dialog(m.wizardOpen, func(panel ui.Element) {
		panel.Label("Setup wizard").Style(
			s.Width(600), s.MaxWidth(s.Percent(92)), s.Height(520), s.MaxHeight(s.Percent(88)),
			s.Padding(0), s.Gap(0), s.Radius(cornerPanel),
			s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
			m.panelShadow(),
		)
		// The panel itself has the focus at first: Enter must not skip the setup.
		panel.Focusable().TabStop(false).FocusRing(false).AutoFocus()
		// The inset is inside of the scroll area, so that its bar does not lie
		// over the content.
		ui.ScrollView().Label("Setup wizard body").Style(s.Grow(1), s.Basis(0), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Padding(wizardInset), s.Gap(16)).Children(func() {
				ui.Dynamic(m.wizardPage)
			})
		})
		ui.Box().Style(s.Height(1), s.NoShrink(true), s.Background(m.tok("borderHairline")))
		m.wizardFooter()
	})
}

// OpenOnboarding opens the setup wizard: the first run of a clean install, the
// menu bar item, the settings panel and the command palette all reach it here.
func (m *Model) OpenOnboarding() {
	m.act(func() error {
		m.shell.OpenOnboarding()
		return nil
	})
}

// OpenOnboardingOnFirstRun opens the wizard when this install has never
// finished it, so a clean start always offers the setup pages. The demo
// workspace is a showcase of finished work, so it opens without the wizard.
func (m *Model) OpenOnboardingOnFirstRun() {
	if m.mode == ModeDemo || m.shell.Onboarding().Completed() {
		return
	}
	m.OpenOnboarding()
}

// wizardSnapshot reads the wizard state the shell holds right now.
func (m *Model) wizardSnapshot() app.OnboardingSnapshot {
	m.rev.Get()
	return m.shell.Onboarding().Snapshot()
}

// wizardPage draws the open page of the wizard.
func (m *Model) wizardPage() {
	snapshot := m.wizardSnapshot()
	if !snapshot.Open {
		return
	}
	switch snapshot.Step {
	case app.OnboardingStepAgents:
		m.wizardHeading("Your coding agents", "HoneyComb runs the agents you already use, with their own accounts and settings. One that is ready is enough to start.")
		m.wizardAgentsStep()
	case app.OnboardingStepProject:
		if m.ServiceState() != serviceConnected {
			m.wizardHeading("Open a project", "Connect the background service before choosing a folder.")
		} else {
			m.wizardHeading("Open a project", "Choose the folder your agents should work in. You can add more projects later.")
		}
		m.wizardProjectStep()
	}
}

// wizardHeading draws one wizard page heading with its summary.
func (m *Model) wizardHeading(title, summary string) {
	ui.Column().Style(s.Gap(6)).Children(func() {
		ui.Text(m.tDyn(title)).Style(m.uiText(20, s.FontWeight(s.Bold), s.SingleLine(false)), s.TextColor(m.tok("textPrimary")))
		ui.Text(m.tDyn(summary)).Style(m.uiText(13, s.SingleLine(false)), s.TextColor(m.tok("textSecondary")))
	})
}

// wizardAgentsStep lists the agents, or says why it can not.
func (m *Model) wizardAgentsStep() {
	if m.ServiceState() != serviceConnected {
		m.serviceRow("Background service: ")
		return
	}
	ui.Column().Label("Agents").Children(func() {
		usedPrimary := false
		for i, agent := range m.setupAgents() {
			if i > 0 {
				ui.Box().Style(s.Height(1), s.Background(m.tok("borderHairline")))
			}
			allowPrimary := !usedPrimary && m.agentStage(agent) == agentNeedsConnector
			if allowPrimary {
				usedPrimary = true
			}
			m.agentRow(agent, allowPrimary)
		}
	})
	m.settingsNotice()
	m.settingsHint("More agents and custom agents are available in Settings under Agents.")
}

// wizardProjectStep opens a folder, or goes on with a project that is there.
func (m *Model) wizardProjectStep() {
	if m.ServiceState() != serviceConnected {
		m.serviceRow("Background service: ")
		return
	}
	ui.Row().Children(func() {
		m.primaryButton("Choose folder...", func() { m.act(func() error { m.addProject(); return nil }) }).Label(m.tDyn("Choose a project folder"))
	})
	projects := m.Snapshot().Projects
	if len(projects) > 0 {
		m.settingsHeading("Or go on with")
		ui.Column().Children(func() {
			for _, project := range projects {
				row := asButton(ui.Row()).Label("Go on with "+project.Name).Style(
					s.Padding(8, 10), s.Margin(0, -10), s.Gap(12), s.Radius(cornerControl), s.Align(s.Center), s.Cursor(s.CursorPointer),
				).OnClick(func() { m.act(func() error { return m.finishOnboardingIn(project.ID) }) })
				m.hoverFill(row, cornerControl)
				row.Children(func() {
					m.iconView("folder", 16, "textMuted")
					ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Text(project.Name).Style(m.uiText(13, s.SingleLine(true)), s.TextColor(m.tok("textPrimary")))
						ui.Text(project.RootPath).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
					})
				})
			}
		})
	}
	ui.Text(m.status).Hidden(func() bool { return m.status.Get() == "" }).Style(
		m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
}

// finishOnboardingIn ends the wizard in a new conversation of a project.
func (m *Model) finishOnboardingIn(projectID string) error {
	if _, err := m.shell.SelectProject(projectID); err != nil {
		return err
	}
	m.applyProjectData()
	if err := m.shell.CompleteOnboarding(); err != nil {
		return err
	}
	return m.startNewSession()
}

// serviceRow reports what the background service does, with a button that
// starts it again. The prefix goes before the state.
func (m *Model) serviceRow(prefix string) {
	ui.Row().Label("Background service").Style(s.Gap(12), s.Align(s.Center)).Children(func() {
		state := m.ServiceState()
		ui.Box().Style(s.Width(9), s.Height(9), s.Radius(5), s.NoShrink(true), s.Background(m.tok(serviceToken(state))))
		ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
			if strings.TrimSpace(prefix) != "" {
				prefix = m.t("Background service") + ": "
			}
			ui.Text(prefix+m.t(state)).Style(m.uiText(13, s.FontWeight(s.Medium)), s.TextColor(m.tok("textPrimary")))
			ui.Text(func() string { return m.t(m.ServiceDetail()) }).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textMuted")))
		})
		if m.CanStartDaemon() && state != serviceStarting {
			m.primaryButton("Start again", m.retryDaemon).Label("Start the background service again")
		}
	})
	if m.DaemonBinary() == "" && m.Mode() != ModeLive {
		m.settingsHint("The background service binary was not found next to HoneyComb Studio, in HONEYCOMBD_BIN or on the PATH. Reinstall HoneyComb or set the variable.")
	}
}

// serviceToken maps a service state onto the palette token that colours it.
func serviceToken(state string) string {
	switch state {
	case serviceConnected:
		return "statusSuccess"
	case serviceStarting:
		return "statusReview"
	default:
		return "signalRed"
	}
}

// wizardFooter says which page this is and leads to the others.
func (m *Model) wizardFooter() {
	ui.Row().Style(s.Gap(8), s.NoShrink(true), s.Align(s.Center), s.Padding(16, wizardInset), s.Wrap(true)).Children(func() {
		ui.Dynamic(func() {
			snapshot := m.wizardSnapshot()
			ui.Text(m.tf("Step %d of %d", snapshot.Index+1, snapshot.Total)).Style(m.metaText(), s.Grow(1), s.TextColor(m.tok("textMuted")))
			last := snapshot.Index >= snapshot.Total-1
			label := "Skip setup"
			if last {
				label = "Not now"
			}
			m.textButton(label, never, func() { m.act(m.shell.SkipOnboarding) }).Label("Skip the setup wizard")
			if snapshot.Index > 0 {
				m.textButton("Back", never, func() {
					m.act(func() error {
						m.shell.Onboarding().Prev()
						return nil
					})
				}).Label("Back to the previous step")
			}
			if !last {
				// Without an agent, getting one is the thing to do, not going on.
				button := m.primaryButton
				if len(m.readyAgents()) == 0 {
					button = func(label string, onClick func()) ui.Element { return m.textButton(label, never, onClick) }
				}
				button("Next", func() {
					m.act(func() error {
						m.shell.Onboarding().Next()
						return nil
					})
				})
			}
		})
	})
}

// emptyWorkspaceView takes the place of the stage while there is no project:
// nothing else in the window is of use before.
func (m *Model) emptyWorkspaceView() {
	ui.Column().Label("No project").Style(
		s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0),
		s.Padding(32), s.Gap(8), s.Align(s.Center), s.Justify(s.Center), s.Background(m.tok("bgCanvas")),
	).Children(func() {
		m.iconView("folder", 32, "accentHoney")
		ui.Text(m.tDyn("Open a project")).Style(m.uiText(20, s.FontWeight(s.Bold)), s.Margin(6, 0, 0, 0), s.TextColor(m.tok("textPrimary")))
		ui.Text(m.tDyn("Choose the folder your agents should work in.")).Style(m.uiText(13, s.SingleLine(false)), s.TextColor(m.tok("textSecondary")))
		ui.Row().Style(s.Margin(10, 0, 0, 0)).Children(func() {
			m.primaryButton("Choose folder...", func() { m.act(func() error { m.addProject(); return nil }) }).Label(m.tDyn("Choose a project folder"))
		})
		ui.Text(m.status).Hidden(func() bool { return m.status.Get() == "" }).Style(
			m.metaText(), s.SingleLine(false), s.MaxWidth(420), s.Margin(8, 0, 0, 0), s.TextColor(m.tok("signalRed")))
	})
}

// workspaceEmpty reports whether the window has a daemon but no project.
func (m *Model) workspaceEmpty() bool {
	return m.mode == ModeLive && len(m.read().Rail().Projects()) == 0
}
