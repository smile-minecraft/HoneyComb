package studio

import (
	"strings"

	"github.com/egoist/mygo/ui"

	s "github.com/egoist/mygo/style"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// credentialProblem explains how the stored credentials are kept when that is
// not the usual way, or returns "" when there is nothing to tell.
func credentialProblem(status daemonlink.CredentialsStatus) string {
	switch {
	case status.NeedsReentry && status.State == daemonlink.CredentialsCorrupt:
		return "The file with your saved keys is damaged. Enter the key of each plan again. HoneyComb keeps the damaged file next to the new one."
	case status.NeedsReentry:
		return "HoneyComb can not read your saved keys, because the system keychain does not give out the key that opens them. Unlock the keychain and open this page again, or enter the key of each plan again."
	case status.Fallback:
		return "This system has no keychain HoneyComb can use. Your saved keys are encrypted, and what opens them is in a file only your account can read."
	}
	return ""
}

// credentialNotice shows the problem with the stored credentials above the
// forms that enter them.
func (m *Model) credentialNotice() {
	ui.Dynamic(func() {
		status := m.registry.credentials.Get()
		text := credentialProblem(status)
		if text == "" {
			return
		}
		mark := m.tok("textMuted")
		if status.NeedsReentry {
			mark = m.tok("signalRed")
		}
		ui.Row().Role(ui.RoleStatus).Label(text).Style(
			s.Padding(10, 12), s.Gap(10), s.Radius(cornerPanel), s.Background(m.tok("bgSurface")), s.Align(s.Start),
		).Children(func() {
			ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Margin(5, 0, 0, 0), s.Background(mark))
			ui.Text(text).Style(m.bodyText(), s.Grow(1), s.MinWidth(0), s.SingleLine(false), s.TextColor(m.tok("textPrimary")))
		})
	})
}

// reentryForm lets the user enter the credential of one plan again without
// setting the plan up a second time.
func (m *Model) reentryForm(plan daemonlink.SubscriptionPlan) {
	id := plan.ID
	ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Padding(0, 0, 6, 0)).Children(func() {
		if m.registry.reentryPlan.Get() != id {
			ui.Text(m.tDyn("The saved key can not be read")).Style(m.metaText(), s.Grow(1), s.TextColor(m.tok("signalRed")))
			m.textButton("Enter the key again", func() bool { return false }, func() {
				m.registry.reentry.Set("")
				m.registry.reentryPlan.Set(id)
			}).Label("Enter the key of " + id + " again")
			return
		}
		save := func() {
			m.act(func() error {
				m.reenterCredential(plan)
				return nil
			})
		}
		ui.TextInput(m.registry.reentry).Placeholder(m.tDyn("Key or token")).Password(true).OnSubmit(save).
			Label("Key of "+id).Style(s.MinWidth(0), s.Grow(1))
		m.textButton("Save", func() bool { return false }, save).Label("Save the key of " + id)
		m.textButton("Cancel", func() bool { return false }, func() {
			m.registry.reentry.Set("")
			m.registry.reentryPlan.Set("")
		}).Label("Keep the key of " + id + " as it is")
	})
}

// reenterCredential stores the credential the user entered again.
func (m *Model) reenterCredential(plan daemonlink.SubscriptionPlan) {
	value := strings.TrimSpace(m.registry.reentry.Peek())
	if value == "" {
		m.registry.notice.Set(m.tf("Enter the key of %s first.", planTitle(plan)))
		return
	}
	if !m.updatePlan(plan, func(updated *daemonlink.SubscriptionPlan) {
		if strings.EqualFold(strings.TrimSpace(plan.Kind), "copilot") {
			updated.AccessToken = value
		} else {
			updated.APIKey = value
		}
	}) {
		return
	}
	m.registry.reentry.Set("")
	m.registry.reentryPlan.Set("")
	m.registry.notice.Set(m.tf("Saved the key of %s.", planTitle(plan)))
}
