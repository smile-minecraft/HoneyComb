package studio

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	studioboard "github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio/board"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// inspectorCardWidth is the width of the work details card that floats over
// the board. It is fixed rather than font driven, so the checklist lines stay
// on one line on a wide font and the card still fits a narrow board.
const inspectorCardWidth = 480

// inspectorCardHeight is the tallest the details card grows. A record that asks
// for more lines than that keeps them in the scrolling body of the card instead
// of pushing its close control off the board.
const inspectorCardHeight = 460

// The Inspector reads on one type scale and one spacing grid: a panel title,
// body sized checklist demands, 8px between the blocks of the card and 4px
// between the rows of one block, and a fixed box for the check state so every
// demand starts on the same column.
const (
	inspectorPadding   = 16
	inspectorGap       = 8
	inspectorCheckGap  = 4
	inspectorTitlePx   = 15
	inspectorBodyPx    = 12
	inspectorMarkSize  = 16
	inspectorCheckRowH = 24
)

// stageInspectPill draws the board's Inspect control beside the stage pills.
// The board itself keeps its canvas expand and its scroll; the pill appears
// once a card is expanded and opens the single native Inspector for that card.
func (m *Model) stageInspectPill() {
	ui.Show(func() bool {
		if m.read().Stage().View() != stage.ViewKanban {
			return false
		}
		_, ok := m.shell.Stage().Kanban().ExpandedCard()
		return ok
	}, func() {
		card, ok := m.shell.Stage().Kanban().ExpandedCard()
		if !ok {
			return
		}
		workID := card.Item.ID
		m.iconButton("inspect", "Inspect", func() bool { return m.inspectorWorkID.Get() == workID }, func() {
			m.openInspector(workID)
		})
	})
}

// inspectorOpenWorkID returns the work item the Inspector is showing, or the
// empty string while no Inspector is up. The Inspector belongs to the work
// board, so a stage view that is not the board has none: the card neither
// paints, nor swallows a press, nor takes the Escape key of the view the user
// switched to. That is the same rule hexPopoverRect applies to the view of the
// map, and it is the one place the "is the Inspector open" question is answered.
func (m *Model) inspectorOpenWorkID() string {
	if m.shell.Stage().View() != stage.ViewKanban {
		return ""
	}
	return m.inspectorWorkID.Peek()
}

// inspectorRect returns the placement of the work details card in canvas
// coordinates and whether the Inspector is open on a card the board still
// holds. The card centers in the body of the board, below the stage header, so
// the header keeps its controls and the card floats over the board instead of
// taking a pane beside it: the columns keep every pixel they had, on a wide
// window and on a narrow one alike.
func (m *Model) inspectorRect() (stage.Rect, bool) {
	workID := m.inspectorOpenWorkID()
	if workID == "" {
		return stage.Rect{}, false
	}
	if _, ok := m.shell.Stage().Kanban().Card(workID); !ok {
		return stage.Rect{}, false
	}
	canvas := m.stageCanvasBounds()
	body := stage.Rect{
		X:      canvas.X + overlayMargin,
		Y:      canvas.Y + overlayMargin + float64(stage.HeaderHeight),
		Width:  canvas.Width - 2*overlayMargin,
		Height: canvas.Height - 2*overlayMargin - float64(stage.HeaderHeight),
	}
	width := math.Min(inspectorCardWidth, body.Width)
	height := math.Min(inspectorCardHeight, body.Height)
	if width <= 0 || height <= 0 {
		return stage.Rect{}, false
	}
	return stage.Rect{
		X:      body.X + (body.Width-width)/2,
		Y:      body.Y + (body.Height-height)/2,
		Width:  width,
		Height: height,
	}, true
}

// openInspector opens the single native Inspector for one work item.
func (m *Model) openInspector(workID string) {
	workID = strings.TrimSpace(workID)
	if workID == "" {
		return
	}
	m.taskBoardExtras().editingWorkID.Set("")
	m.inspectorWorkID.Set(workID)
	// The card takes the keyboard focus with it, so Escape closes it on the
	// frame it was opened.
	m.focusStageCanvas()
	m.refresh()
}

// clearInspector closes the Inspector overlay.
func (m *Model) clearInspector() {
	m.taskBoardExtras().editingWorkID.Set("")
	if m.inspectorWorkID.Peek() == "" {
		return
	}
	m.inspectorWorkID.Set("")
	m.refresh()
}

// stageInspectorView draws the Inspector: the one native overlay the work board
// opens, so the board never stacks a floating widget on every card. It floats
// as one card centered over the board, which keeps the columns, the global
// navigation and the header actions where they were. It shows the checklist the
// card's work type asks for and the GenUI block the work item owns, and it reads
// the card the board laid out on the same frame instead of a copy of the board
// state.
func (m *Model) stageInspectorView(controller *stage.Controller) {
	workID := m.inspectorWorkID.Get()
	if workID == "" {
		return
	}
	card, ok := controller.Kanban().Card(workID)
	if !ok {
		return
	}
	rect, placed := m.inspectorRect()
	if !placed {
		return
	}
	item := card.Item
	chrome := s.Of(
		s.Position(s.Absolute), s.Left(float32(rect.X)), s.Top(float32(rect.Y)),
		s.Width(float32(rect.Width)), s.Height(float32(rect.Height)),
		s.Padding(inspectorPadding), s.Gap(inspectorGap), s.Radius(cornerPanel), s.Overflow(s.Clip),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		m.panelShadow(),
	)
	ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(stage.HeaderHeight), s.Bottom(0), s.Background(func() s.Color { return m.pal.Get().Sidebar.Alpha(0.42) })).OnClick(m.clearInspector)
	ui.Column().Label("Work inspector").Style(chrome).Children(func() {
		// The title leads the card at the panel title size and wraps onto a
		// second line, so a long demand stays whole beside the close control
		// instead of being cut off at the width of the card.
		ui.Row().Style(s.Width(s.Fill), s.Gap(inspectorGap), s.Align(s.Start)).Children(func() {
			ui.Text(item.Title).Style(
				m.uiText(inspectorTitlePx, s.FontWeight(s.Semibold)),
				s.Grow(1), s.MinWidth(0), s.SingleLine(false), s.MaxLines(2),
				s.TextColor(m.tok("textPrimary")),
			).TooltipTruncated()
			m.textButton("Close", func() bool { return false }, m.clearInspector).Label("Close inspector")
		})
		m.inspectorStatusRow(item)
		m.inspectorActionRow(item)
		m.inspectorEditForm(item)
		m.inspectorStatusButtons(item)
		ui.ScrollView().Label("Inspector body").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(inspectorGap)).Children(func() {
				if item.Objective != "" {
					ui.Text(item.Objective).Style(m.bodyText(), s.SingleLine(false), s.Width(s.Fill), s.TextColor(m.tok("textPrimary")))
				}
				for _, criterion := range item.Acceptance {
					ui.Text(criterion).Style(m.bodyText(), s.SingleLine(false), s.Width(s.Fill), s.TextColor(m.tok("textSecondary")))
				}
				ui.Text(m.t("Checklist")).Style(m.sectionLabel(), s.TextColor(m.tok("textMuted")))
				ui.Column().Style(s.Width(s.Fill), s.Gap(inspectorCheckGap)).Children(func() {
					for _, check := range workTypeChecklist(item) {
						m.inspectorCheckRow(check)
					}
				})
				m.workBeeGenuiBlock(item.ID, protocol.UISurfaceKanbanInspector, "")
			})
		})
	})
	m.taskCancelDialogView()
}

// inspectorActionRow draws the primary task actions in the Inspector: editing
// title/description/priority, launching a conversation session seeded from the
// task, and cancelling the task with confirmation.
func (m *Model) inspectorActionRow(item protocol.WorkItem) {
	extras := m.taskBoardExtras()
	editing := extras.editingWorkID.Get() == item.ID
	ui.Row().Style(s.Width(s.Fill), s.Gap(inspectorCheckGap), s.Wrap(true)).Children(func() {
		m.textButtonDyn(m.tDyn("Edit"), func() bool { return editing }, func() {
			if editing {
				m.cancelEditTask()
				return
			}
			m.beginEditTask(item)
		}).Label("Edit task")
		m.textButtonDyn(m.tDyn("Start session for task"), never, func() {
			m.startSessionForTask(item)
		}).Label("Start session for task")
		if item.Status != protocol.WorkStatusCancelled && item.Status != protocol.WorkStatusDone {
			m.textButtonDyn(m.tDyn("Cancel task"), never, func() {
				m.askCancelTask(item)
			}).Label("Cancel task")
		}
	})
}

// inspectorEditForm renders the inline edit fields when the user clicks Edit
// inside the Inspector.
func (m *Model) inspectorEditForm(item protocol.WorkItem) {
	extras := m.taskBoardExtras()
	if extras.editingWorkID.Get() != item.ID {
		return
	}
	ui.Column().Label("Edit task form").Style(
		s.Width(s.Fill), s.Padding(10), s.Gap(inspectorGap), s.Radius(cornerControl),
		s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		ui.TextInput(extras.editTitle).Placeholder(m.tDyn("Task title")).
			OnSubmit(func() { m.saveTaskEdit(item.ID) }).
			Label("Edit task title").Style(s.Width(s.Fill), s.MinWidth(0))
		ui.TextInput(extras.editDescription).Placeholder(m.tDyn("Description (optional)")).
			Label("Edit task description").Style(s.Width(s.Fill), s.MinWidth(0))
		ui.Row().Style(s.Width(s.Fill), s.Gap(inspectorCheckGap), s.Wrap(true)).Children(func() {
			for _, opt := range studioboard.PriorityOptions() {
				p := opt
				m.textButtonDyn(
					m.tDyn(studioboard.PriorityTitle(p)),
					func() bool { return studioboard.NormalizePriority(extras.editPriority.Get()) == p },
					func() { extras.editPriority.Set(string(p)) },
				).Label("Edit priority " + studioboard.PriorityTitle(p))
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(inspectorCheckGap), s.Justify(s.End)).Children(func() {
			m.textButton("Cancel", never, m.cancelEditTask).Label("Cancel task edit")
			m.primaryButton("Save", func() { m.saveTaskEdit(item.ID) }).Label("Save task changes")
		})
	})
}

// inspectorStatusRow draws what the inspected card is, where it stands and how
// risky it is, as one chip per field the item records. A field the item leaves
// empty paints no chip at all: the card never spells out a placeholder for
// data the record does not hold.
func (m *Model) inspectorStatusRow(item protocol.WorkItem) {
	type chip struct{ label, token string }
	chips := make([]chip, 0, 3)
	if word := inspectorWordLabel(string(item.WorkType)); word != "" {
		chips = append(chips, chip{m.t(word), "textMuted"})
	}
	if word := inspectorWordLabel(string(item.Status)); word != "" {
		if item.Status == protocol.WorkStatusReview {
			word = "In review"
		}
		chips = append(chips, chip{m.t(word), inspectorStatusToken(item.Status)})
	}
	if word := inspectorWordLabel(string(item.Priority)); word != "" {
		chips = append(chips, chip{m.t(word), inspectorPriorityToken(item.Priority)})
	}
	if word := inspectorWordLabel(string(item.Risk)); word != "" {
		chips = append(chips, chip{m.t(word + " risk"), inspectorRiskToken(item.Risk)})
	}
	if len(chips) == 0 {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(inspectorGap), s.Wrap(true)).Children(func() {
		for _, entry := range chips {
			m.conversationChip(entry.label, entry.token)
		}
	})
}

// inspectorStatusButtons lets the inspected card move to another status from
// the card: one control per lifecycle column, with the column the card stands
// in marked as active. The change is written back through work.update and the
// board reads the work items again, so the card lands in its new column.
func (m *Model) inspectorStatusButtons(item protocol.WorkItem) {
	ui.Text(m.t("Task status")).Style(m.sectionLabel(), s.TextColor(m.tok("textMuted")))
	ui.Row().Style(s.Width(s.Fill), s.Gap(inspectorCheckGap), s.Wrap(true)).Children(func() {
		for _, status := range stage.KanbanColumns() {
			current := status
			m.textButtonDyn(m.tDyn(inspectorStatusLabel(current)), func() bool { return item.Status == current }, func() {
				m.setTaskStatus(item.ID, current)
			}).Label("Set the task status to " + inspectorStatusLabel(current))
		}
	})
}

// inspectorStatusLabel names one lifecycle status in the words the card and
// the board use for it.
func inspectorStatusLabel(status protocol.WorkStatus) string {
	if status == protocol.WorkStatusReview {
		return "In review"
	}
	return inspectorWordLabel(string(status))
}

// inspectorWordLabel turns a wire value such as in_progress into the words the
// card shows for it, and is empty for a field the item leaves blank.
func inspectorWordLabel(value string) string {
	words := strings.ReplaceAll(strings.TrimSpace(value), "_", " ")
	if words == "" {
		return ""
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

// inspectorStatusToken is the palette token the chip of one lifecycle status is
// tinted with, matching the accent the board gives the same column.
func inspectorStatusToken(status protocol.WorkStatus) string {
	switch status {
	case protocol.WorkStatusDone:
		return "statusSuccess"
	case protocol.WorkStatusReview:
		return "statusReview"
	case protocol.WorkStatusBlocked:
		return "signalRed"
	case protocol.WorkStatusInProgress:
		return string(stage.TokenHoney)
	default:
		return "textMuted"
	}
}

// inspectorPriorityToken is the palette token for a task priority chip.
func inspectorPriorityToken(priority protocol.Priority) string {
	switch priority {
	case protocol.PriorityUrgent:
		return "signalRed"
	case protocol.PriorityHigh:
		return string(stage.TokenHoney)
	default:
		return "textMuted"
	}
}

// inspectorRiskToken is the palette token the chip of one risk level is tinted
// with: the higher the risk, the louder the tint.
func inspectorRiskToken(risk protocol.RiskLevel) string {
	switch risk {
	case protocol.RiskHigh:
		return "signalRed"
	case protocol.RiskMedium:
		return "accentBot"
	default:
		return "textMuted"
	}
}

// inspectorCheck is one line of the Inspector checklist: what a work type asks
// for and whether the item's own record proves it.
type inspectorCheck struct {
	Label string
	Met   bool
}

// workTypeChecklist returns the checklist the Inspector shows for one work
// item, keyed on its work type. Every row is something the item's own record
// can prove; a step the record can not prove is left to the GenUI block under
// the checklist.
func workTypeChecklist(item protocol.WorkItem) []inspectorCheck {
	acceptance := item.AcceptanceFrozen && len(item.Acceptance) > 0
	results := acceptanceResultsMet(item)
	review := item.Review != nil && item.Review.Validate() == nil
	budget := verifyInBudget(item)
	scoped := len(item.ScopePaths) > 0
	switch item.WorkType {
	case protocol.WorkTypeBugfix:
		return []inspectorCheck{
			{"Reproduction evidence recorded", !item.RequireRepro || strings.TrimSpace(item.LastErrorSig) != ""},
			{"Verify attempts inside budget", budget},
			{"Acceptance criteria frozen", acceptance},
			{"Acceptance results met", results},
			{"Review recorded", review},
		}
	case protocol.WorkTypeRefactor:
		return []inspectorCheck{
			{"Scope paths declared", scoped},
			{"Acceptance criteria frozen", acceptance},
			{"Acceptance results met", results},
			{"Review recorded", review},
		}
	case protocol.WorkTypeDocs:
		return []inspectorCheck{
			{"Objective written", strings.TrimSpace(item.Objective) != ""},
			{"Context refs listed", len(item.ContextRefs) > 0},
			{"Acceptance results met", results},
			{"Review recorded", review},
		}
	case protocol.WorkTypeFeature:
		return []inspectorCheck{
			{"Scope paths declared", scoped},
			{"Acceptance criteria frozen", acceptance},
			{"Acceptance results met", results},
			{"Verify attempts inside budget", budget},
			{"Review recorded", review},
		}
	default:
		return []inspectorCheck{
			{"Scope paths declared", scoped},
			{"Verify attempts inside budget", budget},
			{"Review recorded", review},
		}
	}
}

// acceptanceResultsMet reports whether every recorded acceptance result was met.
func acceptanceResultsMet(item protocol.WorkItem) bool {
	results := item.AcceptanceResults
	if results == nil || len(results.Items) == 0 {
		return false
	}
	for _, entry := range results.Items {
		if !entry.Met {
			return false
		}
	}
	return true
}

// verifyInBudget reports whether the item still has verify attempts left. A card
// with no configured budget proves nothing, so the line stays unmet rather than
// claiming a budget it never had.
func verifyInBudget(item protocol.WorkItem) bool {
	return item.MaxVerifyAttempts > 0 && item.VerifyAttempts < item.MaxVerifyAttempts
}

// inspectorCheckRow draws one checklist line: the box that says whether the
// record proves it, and the demand itself. The demand is body sized and keeps a
// row of its own, so a long criterion wraps under itself and every line of the
// list is told apart from the next one.
func (m *Model) inspectorCheckRow(check inspectorCheck) {
	token := "textSecondary"
	if check.Met {
		token = "textPrimary"
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(inspectorGap), s.MinHeight(inspectorCheckRowH), s.Align(s.Start)).Children(func() {
		m.inspectorCheckMark(check.Met)
		ui.Text(m.t(check.Label)).Style(
			m.uiText(inspectorBodyPx, s.FontWeight(s.Regular)),
			s.Grow(1), s.MinWidth(0), s.SingleLine(false), s.MaxLines(3),
			s.TextColor(m.tok(token)),
		).TooltipTruncated()
	})
}

// inspectorCheckMark draws the state of one checklist line as a box: ticked
// when the record proves the demand, empty when it does not. The state is drawn
// rather than spelled with brackets, and it is read aloud in words, so the state
// is never carried by the glyph alone.
func (m *Model) inspectorCheckMark(met bool) {
	label, token := "Not met", "borderDefault"
	if met {
		label, token = "Met", "statusSuccess"
	}
	mark := ui.Row().Role(ui.RoleStatus).Label(m.t(label)).Style(
		s.Width(inspectorMarkSize), s.Height(inspectorMarkSize), s.NoShrink(true), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1), s.BorderColor(m.tok(token)))
	if met {
		mark.Style(s.Background(m.chipFill("statusSuccess")))
	}
	mark.Children(func() {
		if met {
			m.iconView("check", 11, "statusSuccess")
		}
	})
}
