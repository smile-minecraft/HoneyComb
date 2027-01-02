package studio

import (
	"fmt"
	"math"
	pathpkg "path"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// Run panel metrics.
const (
	runPanelButton           = 28
	permissionPreviewChars   = 600
	permissionPreviewLines   = 8
	permissionCompactHeight  = 160
	permissionExpandedHeight = 420
)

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
		prompts += prompt.ID + ":" + strconv.FormatBool(m.stream.isStepExpanded("perm:"+prompt.ID)) + ","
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

// permissionCard shows one question of the agent with the answers it offers,
// full expandable command/diff details, and a Deck link when a file is named.
func (m *Model) permissionCard(prompt daemonlink.PermissionPrompt) {
	expandKey := "perm:" + prompt.ID
	longDetail := permissionDetailIsLong(prompt.Detail)
	expanded := longDetail && m.stream.isStepExpanded(expandKey)
	deckPath := permissionDeckPath(prompt, m.Root())

	ui.Column().Label("Permission "+prompt.ID).Style(
		s.Width(s.Fill), s.Padding(14), s.Gap(10), s.Radius(cornerCard),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(func() s.Color { return m.pal.Get().Honey.Alpha(0.45) }),
		m.jellyCardShadow(), jellyPanelEnter(),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(prompt.Title).Style(
				m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(false), s.TextColor(m.tok("textPrimary"))),
				s.Grow(1), s.MinWidth(0),
			)
			if deckPath != "" {
				openBtn := asButton(ui.Row()).Label(m.t("Open in Deck")).Tooltip(deckPath).Style(
					s.Align(s.Center), s.Gap(4), s.Padding(3, 8), s.Radius(cornerControl),
					s.NoShrink(true), s.Cursor(s.CursorPointer), s.Background(m.tok("bgSurface")),
					s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
				).OnClick(func() {
					m.openProjectFileInDeck(deckPath)
				})
				m.hoverFill(openBtn, cornerControl)
				openBtn.Children(func() {
					m.iconView("files", 12, "accentBot")
					ui.Text(m.t("Open in Deck")).Style(m.metaText(), s.TextColor(m.tok("accentBot")))
				})
			}
		})
		if prompt.Detail != "" {
			if longDetail {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					chevron := "chevron-right"
					toggleLabel := m.t("Show full details")
					if expanded {
						chevron = "chevron-down"
						toggleLabel = m.t("Show less")
					}
					toggleBtn := asButton(ui.Row()).Expanded(expanded).Label(toggleLabel).Style(
						s.Align(s.Center), s.Gap(4), s.Padding(2, 8), s.Radius(cornerControl),
						s.Cursor(s.CursorPointer), s.Background(m.tok("bgSurface")),
						s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
					).OnClick(func() {
						m.stream.toggleStepExpanded(expandKey)
						m.refresh()
					})
					m.hoverFill(toggleBtn, cornerControl)
					toggleBtn.Children(func() {
						m.iconView(chevron, 12, "textSecondary")
						ui.Text(toggleLabel).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
					})
					ui.Box().Style(s.Grow(1))
					copyBtn := asButton(ui.Row()).Label(m.t("Copy")).Style(
						s.Align(s.Center), s.Gap(4), s.Padding(2, 8), s.Radius(cornerControl),
						s.Cursor(s.CursorPointer), s.Background(m.tok("bgSurface")),
						s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
					).OnClick(func() {
						m.copyStepDiff(expandKey+":copy", prompt.Detail)
					})
					m.hoverFill(copyBtn, cornerControl)
					copyBtn.Children(func() {
						m.iconView("copy", 11, "textSecondary")
						ui.Text(m.t("Copy")).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
					})
				})
			}
			shown := prompt.Detail
			maxHeight := float32(permissionCompactHeight)
			if longDetail && !expanded {
				shown = permissionDetailPreview(prompt.Detail)
			} else if expanded {
				maxHeight = permissionExpandedHeight
			}
			// It scrolls, so a long request never hides what is asked.
			ui.ScrollView().Label("What the agent asks for").Style(
				s.Width(s.Fill), s.MaxHeight(maxHeight), s.Radius(6),
				s.Background(m.tok("bgCanvas")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")), s.Padding(6, 8),
			).Children(func() {
				if permissionDetailHasDiff(shown) {
					lines := strings.Split(strings.ReplaceAll(shown, "\r\n", "\n"), "\n")
					ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
						limit := len(lines)
						if limit > workgroupDiffMaxLines {
							limit = workgroupDiffMaxLines
						}
						for _, line := range lines[:limit] {
							m.diffCodeLine(line)
						}
						if len(lines) > limit {
							rest := strings.Join(lines[limit:], "\n")
							ui.Text(rest).Style(m.codeText(12, s.Width(s.Fill), s.SingleLine(false), s.TextColor(m.tok("textSecondary"))))
						}
					})
					return
				}
				ui.Text(shown).Style(m.codeText(12, s.Width(s.Fill), s.SingleLine(false), s.TextColor(m.tok("textSecondary"))))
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

func permissionDetailIsLong(detail string) bool {
	if len(detail) > permissionPreviewChars {
		return true
	}
	return strings.Count(detail, "\n") >= permissionPreviewLines
}

func permissionDetailPreview(detail string) string {
	lines := strings.Split(strings.ReplaceAll(detail, "\r\n", "\n"), "\n")
	if len(lines) > permissionPreviewLines {
		lines = lines[:permissionPreviewLines]
	}
	preview := strings.Join(lines, "\n")
	if len(preview) > permissionPreviewChars {
		preview = strings.ToValidUTF8(preview[:permissionPreviewChars], "")
	}
	return strings.TrimRight(preview, "\n ") + "\n..."
}

func permissionDetailHasDiff(detail string) bool {
	hasAdd, hasDel := false, false
	for line := range strings.Lines(detail) {
		switch {
		case strings.HasPrefix(line, "@@ "):
			return true
		case strings.HasPrefix(line, "+ "):
			hasAdd = true
		case strings.HasPrefix(line, "- "):
			hasDel = true
		}
	}
	return hasAdd || hasDel
}

// permissionDeckPath extracts a project-relative file path from a permission
// prompt's diff detail header or title when one is present, including
// extensionless root files (e.g. Dockerfile), bracketed filenames (e.g.
// [Content_Types].xml), and paths containing spaces (e.g. Release Notes.md).
func permissionDeckPath(prompt daemonlink.PermissionPrompt, root string) string {
	detailPath, fromDiff := permissionPathFromDetail(prompt.Detail)
	titlePath, fromVerb := permissionPathFromTitle(prompt.Title)
	candidates := []struct {
		candidate string
		explicit  bool
	}{
		// Prefer an explicit diff header path over a prose title such as
		// "Edit the configuration".
		{detailPath, fromDiff},
		{titlePath, fromVerb},
	}
	if !fromDiff {
		candidates[0], candidates[1] = candidates[1], candidates[0]
	}
	for _, item := range candidates {
		if item.candidate == "" {
			continue
		}
		cleaned := stepDeckPath(item.candidate, root)
		if isRelativeProjectFile(cleaned, item.explicit) {
			return cleaned
		}
	}
	return ""
}

func permissionPathFromTitle(title string) (string, bool) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", false
	}
	for _, verb := range []string{"Edit ", "Read ", "Delete ", "Move ", "Write ", "edit ", "read ", "delete ", "move ", "write "} {
		if rest, ok := strings.CutPrefix(title, verb); ok {
			return strings.TrimSpace(rest), true
		}
	}
	if !strings.ContainsAny(title, " \t") {
		return title, false
	}
	return "", false
}

func permissionPathFromDetail(detail string) (string, bool) {
	normalized := strings.ReplaceAll(strings.TrimSpace(detail), "\r\n", "\n")
	first, rest, hasRest := strings.Cut(normalized, "\n")
	first = strings.TrimSpace(first)
	if first == "" {
		return "", false
	}
	if strings.HasPrefix(first, "-") || strings.HasPrefix(first, "+") || isJSONStart(first) {
		return "", false
	}
	if hasRest {
		second, _, _ := strings.Cut(rest, "\n")
		if strings.HasPrefix(second, "- ") || strings.HasPrefix(second, "+ ") || strings.HasPrefix(second, "@@ ") {
			return first, true
		}
	}
	if strings.ContainsAny(first, " \t") {
		return "", false
	}
	return first, false
}

func isJSONStart(value string) bool {
	return strings.HasPrefix(value, "{") || value == "[" || value == "[]" ||
		strings.HasPrefix(value, "[{") || strings.HasPrefix(value, `["`)
}

func isRelativeProjectFile(value string, explicitFile bool) bool {
	if value == "" || strings.ContainsAny(value, "\t\n\r") {
		return false
	}
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, "..") ||
		strings.HasPrefix(value, "-") || strings.HasPrefix(value, "+") || isJSONStart(value) {
		return false
	}
	if len(value) >= 2 && value[1] == ':' {
		return false
	}
	if explicitFile {
		return true
	}
	return !strings.Contains(value, " ") && (strings.Contains(value, "/") || pathpkg.Ext(value) != "")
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
