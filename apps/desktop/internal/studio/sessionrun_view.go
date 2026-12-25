package studio

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// Run panel metrics.
const runPanelButton = 28

// runPanelKey is what remakes the run panel.
type runPanelKey struct {
	digest string
	theme  uint64
}

// sessionRunView is the panel between the transcript and the composer. It
// stays out of the way until the agent works, asks or fails.
func (m *Model) sessionRunView() {
	ui.DynamicOn(func() runPanelKey {
		m.read()
		return runPanelKey{digest: m.runPanelDigest(), theme: m.themeGeneration()}
	}, func(key runPanelKey) {
		if key.digest == "" {
			return
		}
		run := m.run.run
		ui.Column().Label("Session run").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(10, conversationComposerInset), s.Gap(8),
			s.Background(m.tok("bgSurface")), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
			if run.Status.Busy() {
				m.runStatusRow(run)
			}
			for _, prompt := range run.Permissions {
				m.permissionCard(prompt)
			}
			if run.Status == daemonlink.RunFailed && run.Error != "" {
				m.runLine(fullSentence(run.Error)+" Send a message to try again.", "signalRed")
			}
			for _, problem := range []string{m.run.notice, m.run.readError} {
				if problem != "" {
					m.runLine(problem, "signalRed")
				}
			}
		})
	})
}

// runPanelDigest names everything the panel shows, and is empty while there is
// nothing to show. The elapsed time of steps is left out: the transcript shows
// it, and the panel must not be remade under a pointer that is about to click.
func (m *Model) runPanelDigest() string {
	r := m.run
	busy := r.run.Status.Busy()
	failed := r.run.Status == daemonlink.RunFailed && r.run.Error != ""
	if r.session == "" || (!busy && !failed && len(r.run.Permissions) == 0 && r.notice == "" && r.readError == "") {
		return ""
	}
	prompts := ""
	for _, prompt := range r.run.Permissions {
		prompts += prompt.ID + ","
	}
	return fmt.Sprintf("%s|%s|%s|%s|%t|%s|%s", r.session, r.run.Status, r.run.Error, prompts,
		r.locked(), r.notice, r.readError)
}

// runLine draws one line of panel copy that may wrap.
func (m *Model) runLine(text, token string) {
	ui.Text(text).Style(m.uiText(12, s.Width(s.Fill), s.SingleLine(false), s.TextColor(m.tok(token))))
}

// runStatusRow says what the agent is doing and offers to stop it.
func (m *Model) runStatusRow(run daemonlink.SessionRun) {
	text, token := m.agentName()+" is working", "statusSuccess"
	switch run.Status {
	case daemonlink.RunStarting:
		text = "Starting " + m.agentName()
	case daemonlink.RunAwaitingPermission:
		text, token = m.agentName()+" is waiting for your answer", "accentHoney"
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true), s.Background(m.tok(token)))
		ui.Text(text).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary"))))
		m.runButton(m.t("Stop"), "textSecondary", !m.run.locked(), m.stopSession)
	})
}

// permissionCard shows one question of the agent with the answers it offers.
func (m *Model) permissionCard(prompt daemonlink.PermissionPrompt) {
	ui.Column().Label("Permission "+prompt.ID).Style(
		s.Width(s.Fill), s.Padding(10), s.Gap(8), s.Radius(cornerControl),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("accentHoney")),
	).Children(func() {
		ui.Text(prompt.Title).Style(m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(false), s.TextColor(m.tok("textPrimary"))))
		if prompt.Detail != "" {
			// It scrolls, so a long request never hides what is asked.
			ui.ScrollView().Label("What the agent asks for").Style(s.Width(s.Fill), s.MaxHeight(160)).Children(func() {
				ui.Text(prompt.Detail).Style(m.codeText(12, s.Width(s.Fill), s.SingleLine(false), s.TextColor(m.tok("textSecondary"))))
			})
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
			for _, choice := range prompt.Choices {
				token := "accentHoney"
				if choice.Rejects() {
					token = "signalRed"
				}
				permissionID, choiceID := prompt.ID, choice.ID
				m.runButton(choice.Name, token, !m.run.locked(), func() { m.answerPermission(permissionID, choiceID) })
			}
		})
	})
}

// runButton is an outlined panel button. A disabled one keeps its place and
// takes no click.
func (m *Model) runButton(label, token string, enabled bool, onClick func()) {
	opacity := float32(1)
	if !enabled {
		opacity = 0.45
	}
	button := asButton(ui.Row()).Disabled(!enabled).DimDisabled(false).Label(label).Style(
		s.Height(runPanelButton), s.Padding(0, 12), s.Radius(cornerControl), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok(token)), s.Opacity(opacity),
	)
	if enabled {
		button.Style(s.Cursor(s.CursorPointer)).OnClick(onClick)
		m.hoverFill(button, cornerControl)
	}
	button.Children(func() {
		ui.Text(label).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok(token))))
	})
}
