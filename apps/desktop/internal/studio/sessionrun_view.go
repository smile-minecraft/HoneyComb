package studio

import (
	"fmt"
	"math"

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
		if len(run.Permissions) == 0 && !(run.Status == daemonlink.RunFailed && run.Error != "") && m.run.notice == "" && m.run.readError == "" {
			return
		}
		ui.Column().Label("Session notices").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(10, conversationComposerInset), s.Gap(8),
			s.Background(m.tok("bgSurface")), s.BorderWidth(1, 0, 0, 0), s.BorderColor(m.tok("borderHairline")),
		).Children(func() {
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

// typingView owns just the small line below the field. Questions and errors
// stay above it so a long request never pushes the stop action out of reach.
func (m *Model) typingView() {
	ui.DynamicOn(func() runPanelKey {
		m.read()
		return runPanelKey{digest: m.runPanelDigest() + "|" + m.agentName(), theme: m.themeGeneration()}
	}, func(_ runPanelKey) {
		if m.run.session == "" || !m.run.run.Status.Busy() {
			ui.Box().Style(s.Height(conversationComposerInset), s.NoShrink(true))
			return
		}
		text, token := m.tf("%s is working", m.agentName()), "textSecondary"
		switch m.run.run.Status {
		case daemonlink.RunStarting:
			text, token = m.tf("Starting %s", m.agentName()), "textMuted"
		case daemonlink.RunAwaitingPermission:
			text = m.tf("%s is waiting for your answer", m.agentName())
		}
		ui.Row().Label("Session run").Style(s.Width(s.Fill), s.Height(22), s.NoShrink(true), s.Padding(0, conversationComposerInset+4), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(18), s.Height(12), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
				ink := m.pal.Get().Token(token)
				alphas := [3]float32{1, 0.65, 0.35}
				for i := range 3 {
					strength := alphas[i]
					if !p.ReduceMotion() {
						pulse := 0.85 + 0.15*float32(math.Cos(float64(p.Now().UnixMilli()%1200)*math.Pi/600-float64(i)*1.1))
						strength = min(1, strength*pulse)
					}
					p.Fill(ui.Rect{X: r.X + float32(i*7), Y: r.Y + 4, W: 4, H: 4}, ink.Alpha(strength), 2)
				}
				if !p.ReduceMotion() && !m.Dormant() {
					p.AnimationFrameRate(15)
				}
			})
			ui.Text(text).Style(m.uiText(11, s.FontWeight(s.Medium), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok(token)))).TooltipTruncated()
			stop := asButton(ui.Row()).Label(m.t("Stop")).Disabled(m.run.locked()).DimDisabled(false).Style(
				s.Height(20), s.Padding(0, 6), s.Radius(cornerControl), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
			)
			if m.run.locked() {
				stop.Style(s.Opacity(0.45))
			} else {
				stop.Style(s.Cursor(s.CursorPointer), jellyButtonMotion()).OnClick(m.stopSession)
				m.hoverFill(stop, cornerControl)
			}
			stop.Children(func() {
				ui.Text(m.t("Stop")).Style(m.uiText(11, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok("textMuted"))))
			})
		})
	})
}

// permissionCard shows one question of the agent with the answers it offers.
func (m *Model) permissionCard(prompt daemonlink.PermissionPrompt) {
	ui.Column().Label("Permission "+prompt.ID).Style(
		s.Width(s.Fill), s.Padding(14), s.Gap(10), s.Radius(cornerCard),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(func() s.Color { return m.pal.Get().Honey.Alpha(0.45) }),
		m.jellyCardShadow(), jellyPanelEnter(),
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
		s.Height(runPanelButton), s.Padding(0, 14), s.Radius(cornerPill), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color { return m.tok(token)().Alpha(0.14) }),
		s.Opacity(opacity),
	)
	if enabled {
		button.Style(s.Cursor(s.CursorPointer), jellyButtonMotion()).OnClick(onClick)
		m.hoverFill(button, cornerPill)
	}
	button.Children(func() {
		ui.Text(label).Style(m.uiText(12, s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(m.tok(token))))
	})
}
