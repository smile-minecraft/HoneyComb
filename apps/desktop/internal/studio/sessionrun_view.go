package studio

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// Run panel metrics.
const (
	runPanelButton     = 28
	runPanelDiffHeight = 280
	runPanelFileList   = 220
)

// runPanelKey is what remakes the run panel.
type runPanelKey struct {
	digest string
	theme  uint64
}

// sessionRunView is the panel between the transcript and the composer. It
// stays out of the way until the agent works, asks, fails or leaves changes to
// review.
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
				m.runLine(run.Error+" Send a message to try again.", "signalRed")
			}
			if !run.Status.Busy() && len(m.run.changes.Files) > 0 {
				m.changesBar()
				if m.run.reviewing {
					m.changesReview()
				}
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
	review := !busy && len(r.changes.Files) > 0
	if r.session == "" || (!busy && !failed && !review && len(r.run.Permissions) == 0 && r.notice == "" && r.readError == "") {
		return ""
	}
	prompts := ""
	for _, prompt := range r.run.Permissions {
		prompts += prompt.ID + ","
	}
	return fmt.Sprintf("%s|%s|%s|%s|%s|%t|%t|%d|%t|%s|%s", r.session, r.run.Status, r.run.Error, prompts,
		r.changes.Digest, r.deciding, r.reviewing, r.file, r.confirmDiscard, r.notice, r.readError)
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
		m.runButton("Stop", "textSecondary", !m.run.deciding, m.stopSession)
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
			ui.Text(prompt.Detail).Style(m.codeText(12, s.Width(s.Fill), s.SingleLine(false), s.MaxHeight(120), s.TextColor(m.tok("textSecondary"))))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
			for _, choice := range prompt.Choices {
				token := "accentHoney"
				if choice.Rejects() {
					token = "signalRed"
				}
				permissionID, choiceID := prompt.ID, choice.ID
				m.runButton(choice.Name, token, !m.run.deciding, func() { m.answerPermission(permissionID, choiceID) })
			}
		})
	})
}

// changesBar sums up the changes that wait and offers the decision.
func (m *Model) changesBar() {
	changes := m.run.changes
	additions, deletions := changes.Totals()
	nested := changes.Nested()
	noun := "files"
	if len(changes.Files) == 1 {
		noun = "file"
	}
	ui.Row().Label("Pending changes").Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(fmt.Sprintf("%d %s changed", len(changes.Files), noun)).Style(
			m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true), s.TextColor(m.tok("textPrimary"))))
		ui.Text(fmt.Sprintf("+%d", additions)).Style(m.uiText(12, s.SingleLine(true), s.NoShrink(true), s.TextColor(m.tok("statusSuccess"))))
		ui.Text(fmt.Sprintf("-%d", deletions)).Style(m.uiText(12, s.SingleLine(true), s.NoShrink(true), s.TextColor(m.tok("signalRed"))))
		ui.Text("Your project is unchanged until you approve.").Style(
			m.uiText(12, s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textMuted"))))
		enabled := !m.run.deciding
		label := "Review"
		if m.run.reviewing {
			label = "Hide"
		}
		m.runButton(label, "textSecondary", true, func() {
			m.run.reviewing = !m.run.reviewing
			m.refresh()
		})
		discard := "Discard"
		if m.run.confirmDiscard {
			discard = "Discard for good?"
		}
		m.runButton(discard, "signalRed", enabled, m.discardChanges)
		m.runButton("Approve", "accentHoney", enabled && len(nested) == 0, m.approveChanges)
	})
	if len(nested) > 0 {
		m.runLine("These are Git repositories of their own and cannot be approved here: "+strings.Join(nested, ", ")+
			". Commit inside them yourself, or discard the changes.", "signalRed")
	}
}

// changesReview lists the changed files beside the diff of the open one.
func (m *Model) changesReview() {
	changes := m.run.changes
	open := min(m.run.file, len(changes.Files)-1)
	ui.Row().Label("Change review").Style(s.Width(s.Fill), s.Height(runPanelDiffHeight), s.Gap(8), s.Align(s.Stretch)).Children(func() {
		ui.ScrollView().Style(s.Width(runPanelFileList), s.NoShrink(true), s.Height(s.Fill)).Children(func() {
			for i, file := range changes.Files {
				m.changedFileRow(i, file, i == open)
			}
		})
		ui.Box().Style(
			s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Radius(cornerControl), s.Overflow(s.Clip),
			s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")), s.Background(m.tok("bgElevated")),
		).Children(func() {
			m.changedFileDiff(open)
		})
	})
	if changes.Truncated {
		m.runLine("The diff is too long to show in full. Every file in the list is part of the decision.", "textMuted")
	}
}

// changedFileRow is one file of the review list.
func (m *Model) changedFileRow(index int, file daemonlink.SessionFileChange, open bool) {
	token := "statusReview"
	switch file.Status {
	case "added":
		token = "statusSuccess"
	case "deleted", "nested":
		token = "signalRed"
	}
	row := ui.Row().Label("Changed file "+file.Path).Style(
		s.Width(s.Fill), s.Height(26), s.Padding(0, 8), s.Gap(8), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if open {
				return m.pal.Get().Active
			}
			return s.Transparent
		}),
	).OnClick(func() {
		m.run.file = index
		m.refresh()
	})
	m.hoverFill(row, 0)
	row.Children(func() {
		ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(m.tok(token)))
		ui.Text(file.Path).Style(m.uiText(12, s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textPrimary"))))
	})
}

// changedFileDiff shows the hunks of one file, or says why there are none.
func (m *Model) changedFileDiff(index int) {
	file := m.run.changes.Files[index]
	if index >= len(m.run.diffs) || (m.run.diffs[index].Old == "" && m.run.diffs[index].New == "") {
		text := "No text to compare: only the file itself or its mode changed."
		switch {
		case file.Nested():
			text = "A Git repository of its own. Its files are not part of this project."
		case file.Binary:
			text = "Binary file. There is no text diff to show."
		case m.run.changes.Truncated:
			text = "This file is past the part of the diff that fits here."
		}
		ui.Box().Style(s.Padding(12)).Children(func() { m.runLine(file.Path+": "+text, "textMuted") })
		return
	}
	language := editor.LanguageFor(file.Path)
	before, after := editor.NewBuffer(m.run.diffs[index].Old), editor.NewBuffer(m.run.diffs[index].New)
	before.SetLanguage(language)
	after.SetLanguage(language)
	pal := m.pal.Peek()
	theme := pal.EditorTheme(pal.UITheme(), m.shell.TokenRules())
	theme.Background = pal.Elevated
	editor.DiffView(&editor.DiffState{Old: before, New: after, Theme: theme, Layout: editor.DiffUnified}).
		Label("Diff of "+file.Path).Style(s.Width(s.Fill), s.Height(s.Fill))
}

// runButton is an outlined panel button. A disabled one keeps its place and
// takes no click.
func (m *Model) runButton(label, token string, enabled bool, onClick func()) {
	opacity := float32(1)
	if !enabled {
		opacity = 0.45
	}
	button := ui.Row().Label(label).Style(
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
