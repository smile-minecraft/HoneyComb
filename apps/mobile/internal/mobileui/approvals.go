package mobileui

import (
	"context"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/mobile"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/genui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// DiffTimeout bounds one diff download.
const DiffTimeout = 20 * time.Second

// diffDoc is what the diff sheet shows. A new value replaces the old one on
// every change, so the sheet re-renders from one immutable snapshot.
type diffDoc struct {
	cardID  string
	title   string
	kind    protocol.ApprovalKind
	url     string
	loading bool
	err     string
	files   []diffFile
}

// diffFile is one file of a loaded diff.
type diffFile struct {
	name    string
	added   int
	deleted int
	state   *editor.DiffState
}

// approvalsView lists the pending approval cards and the agent generated
// decision cards that wait for a human. Each approval card resolves through
// ApprovalsState.Resolve, by its buttons or by swiping it aside; a decision
// card resolves through its own approval node, under an optimistic lock.
func (m *Model) approvalsView() {
	ui.Dynamic(func() {
		m.rev.Get()
		cards := m.ctl.Approvals().Cards()
		decisions := m.ctl.DecisionCards(genui.MaxDecisionCards)
		if len(cards) == 0 && len(decisions) == 0 {
			m.emptyState("Nothing to approve", "Plan escalations, merges and permission requests land here.")
			return
		}
		m.decisionCards(decisions)
		if len(cards) == 0 {
			return
		}
		ui.Text(fmt.Sprintf("%d pending", len(cards))).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
		for _, card := range cards {
			m.approvalCard(card)
		}
	})
}

// approvalCard draws one pending card with its decision controls.
func (m *Model) approvalCard(card protocol.ApprovalCard) {
	id := card.ID
	mobile.SwipeRow(nil, mobile.SwipeOptions{
		Leading:  []mobile.SwipeAction{{Label: "Approve", Color: m.pal.Peek().Color(app.TokenStatusSuccess), OnTap: func() { m.resolve(id, app.ApprovalApprove) }}},
		Trailing: []mobile.SwipeAction{{Label: "Reject", Destructive: true, OnTap: func() { m.resolve(id, app.ApprovalReject) }}},
		Rounded:  true,
	}, func() {
		m.card().Label("Approval " + card.Title).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(approvalKindLabel(card.Kind)).Style(
					s.FontSize(11), s.FontWeight(s.Semibold), s.Padding(2, 8), s.Radius(6),
					s.Background(m.tok(app.TokenBgActive)), s.TextColor(m.tok(app.TokenAccentHoney)),
				)
				ui.Box().Style(s.Grow(1))
				ui.Text(card.CreatedBy).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			})
			ui.Text(card.Title).Style(s.FontSize(15), s.FontWeight(s.Semibold))
			if card.Summary != "" {
				ui.Text(card.Summary).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
			}
			if card.Score != nil {
				ui.Text(fmt.Sprintf("Score %.2f", *card.Score)).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
				if strings.TrimSpace(card.DiffURL) != "" {
					ui.Button("View diff").Label("View diff " + card.Title).OnClick(func() { m.openDiff(id) })
				}
				ui.Box().Style(s.Grow(1))
				ui.Button("Reject").Label("Reject " + card.Title).
					Style(s.TextColor(m.tok(app.TokenSignalRed))).
					OnClick(func() { m.resolve(id, app.ApprovalReject) })
				ui.Button("Approve").Label("Approve "+card.Title).
					Style(s.Background(m.tok(app.TokenAccentHoney)), s.TextColor(m.tok(app.TokenBgRail))).
					OnClick(func() { m.resolve(id, app.ApprovalApprove) })
			})
		})
	})
}

// resolve records a decision in the controller and tells the host.
func (m *Model) resolve(cardID string, action app.ApprovalAction) {
	decision, err := m.ctl.Approvals().Resolve(cardID, action)
	if err != nil {
		m.notice.Set(err.Error())
		return
	}
	m.bump()
	if decision.Action != app.ApprovalCancel && m.opts.Hooks.OnDecision != nil {
		m.opts.Hooks.OnDecision(decision)
	}
}

// approvalKindLabel names an approval kind for the card chip.
func approvalKindLabel(kind protocol.ApprovalKind) string {
	switch kind {
	case protocol.ApprovalPlanEscalation:
		return "Plan escalation"
	case protocol.ApprovalPRMerge:
		return "Merge"
	case protocol.ApprovalPermissionRequest:
		return "Permission"
	case protocol.ApprovalLoopBreaker:
		return "Loop breaker"
	case protocol.ApprovalBudgetExceeded:
		return "Budget"
	}
	return string(kind)
}

// openDiff presents the diff sheet of a card through ApprovalsState.OpenDiff
// and downloads the diff text through the DiffSource.
func (m *Model) openDiff(cardID string) {
	sheet, err := m.ctl.Approvals().OpenDiff(cardID)
	if err != nil {
		m.notice.Set(err.Error())
		return
	}
	doc := &diffDoc{cardID: sheet.CardID, title: sheet.Title, kind: sheet.Kind, url: sheet.DiffURL}
	source := m.opts.Diffs
	if source == nil {
		doc.err = "No diff source is connected."
		m.diff.Set(doc)
		m.diffOpen.Set(true)
		return
	}
	doc.loading = true
	m.diff.Set(doc)
	m.diffOpen.Set(true)
	m.opts.Async(func() {
		ctx, cancel := context.WithTimeout(context.Background(), DiffTimeout)
		defer cancel()
		text, err := source.FetchDiff(ctx, sheet.DiffURL)
		m.onUI(func() { m.diffLoaded(sheet, text, err) })
	})
}

// diffLoaded shows a downloaded diff, unless the sheet moved on meanwhile.
func (m *Model) diffLoaded(sheet app.DiffSheet, text string, err error) {
	current := m.diff.Peek()
	if current == nil || current.cardID != sheet.CardID || !m.ctl.Approvals().Sheet().Open {
		return
	}
	doc := &diffDoc{cardID: sheet.CardID, title: sheet.Title, kind: sheet.Kind, url: sheet.DiffURL}
	if err != nil {
		doc.err = "Could not load the diff: " + err.Error()
		m.diff.Set(doc)
		return
	}
	files, perr := buildDiffFiles(text, m.pal.Peek())
	if perr != nil {
		doc.err = "Could not read the diff: " + perr.Error()
	}
	doc.files = files
	m.diff.Set(doc)
}

// buildDiffFiles parses a unified diff into one read-only viewer per file.
func buildDiffFiles(text string, pal *Palette) ([]diffFile, error) {
	patches, err := editor.ParsePatch(text)
	if err != nil {
		return nil, err
	}
	if len(patches) == 0 {
		return nil, fmt.Errorf("the diff changes no file")
	}
	theme := pal.EditorTheme()
	files := make([]diffFile, 0, len(patches))
	for _, patch := range patches {
		name := patch.NewName
		if name == "" {
			name = patch.OldName
		}
		file := diffFile{name: name}
		for _, hunk := range patch.Hunks {
			for _, line := range hunk.Lines {
				switch {
				case strings.HasPrefix(line, "+"):
					file.added++
				case strings.HasPrefix(line, "-"):
					file.deleted++
				}
			}
		}
		state := &editor.DiffState{Layout: editor.DiffUnified, Theme: theme}
		state.SetPatch(patch)
		file.state = state
		files = append(files, file)
	}
	return files, nil
}

// diffSheet is the bottom sheet diff viewer of the Approvals tab.
func (m *Model) diffSheet() {
	mobile.Sheet(m.diffOpen, mobile.SheetOptions{Detents: []float32{0.6, 0.92}, Label: "Diff"}, func() {
		ui.Dynamic(func() {
			doc := m.diff.Get()
			if doc == nil {
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(4, 16, 16, 16), s.Gap(10)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
						ui.Text(doc.title).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.MaxLines(2))
						ui.Text(approvalKindLabel(doc.kind)).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenTextMuted)))
					})
					ui.Button("Close").Label("Close diff").OnClick(func() { m.diffOpen.Set(false) })
				})
				ui.Text(doc.url).Style(s.FontSize(11), s.MaxLines(1), s.TextColor(m.tok(app.TokenTextMuted)))
				switch {
				case doc.loading:
					ui.Text("Loading diff").Style(s.FontSize(13), s.TextColor(m.tok(app.TokenTextSecondary)))
				case doc.err != "":
					ui.Text(doc.err).Style(s.FontSize(13), s.TextColor(m.tok(app.TokenSignalRed)))
				}
				if len(doc.files) == 0 {
					return
				}
				ui.ScrollView().Label("Diff files").Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
						for _, file := range doc.files {
							ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
								ui.Text(file.name).Style(s.Font("monospace"), s.FontSize(12), s.Grow(1), s.MaxLines(1))
								ui.Text(fmt.Sprintf("+%d", file.added)).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenStatusSuccess)))
								ui.Text(fmt.Sprintf("-%d", file.deleted)).Style(s.FontSize(12), s.TextColor(m.tok(app.TokenSignalRed)))
							})
							editor.DiffView(file.state).Label("Diff of "+file.name).Style(s.Width(s.Fill), s.Height(280), s.NoShrink(true), s.Radius(8))
						}
					})
				})
			})
		})
	})
}
