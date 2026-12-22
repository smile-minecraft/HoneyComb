package studio

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// inspectorWidth is the width of the Inspector drawer. It is fixed rather than
// font driven, so the checklist lines stay on one line on a wide font and the
// drawer still fits the stage when the stage is narrower.
const inspectorWidth = 340

// stageInspectPill draws the board's Inspect control beside the stage pills.
// The board itself keeps its canvas expand and its scroll; the pill appears
// once a card is expanded and opens the single native Inspector for that card.
func (m *Model) stageInspectPill() {
	ui.Show(func() bool {
		if m.read().Stage().View() != stage.ViewKanban || m.chromeDensity() == stage.ChromeMinimal {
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
		m.pill("Inspect", func() bool { return m.inspectorWorkID.Get() == workID }, func() {
			m.openInspector(workID)
		})
	})
}

// inspectorOpenWorkID returns the work item the Inspector is showing, or the
// empty string while no Inspector is up. The Inspector belongs to the work
// board, so a stage view that is not the board has none: the drawer neither
// paints, nor swallows a press, nor takes the Escape key of the view the user
// switched to. That is the same rule hexPopoverRect applies to the view of the
// map, and it is the one place the "is the Inspector open" question is answered.
func (m *Model) inspectorOpenWorkID() string {
	if m.shell.Stage().View() != stage.ViewKanban {
		return ""
	}
	return m.inspectorWorkID.Peek()
}

// inspectorRect returns the placement of the Inspector drawer in canvas
// coordinates: a right hand drawer of the stage below the view switcher, and
// whether the Inspector is open on a card the board still holds.
func (m *Model) inspectorRect() (stage.Rect, bool) {
	workID := m.inspectorOpenWorkID()
	if workID == "" {
		return stage.Rect{}, false
	}
	if _, ok := m.shell.Stage().Kanban().Card(workID); !ok {
		return stage.Rect{}, false
	}
	canvas := m.stageCanvasBounds()
	width := math.Min(inspectorWidth, canvas.Width-2*overlayMargin)
	top := canvas.Y + overlayMargin + float64(stage.SwitcherHeight)
	height := canvas.Y + canvas.Height - overlayMargin - top
	if width <= 0 || height <= 0 {
		return stage.Rect{}, false
	}
	return stage.Rect{
		X:      canvas.X + canvas.Width - overlayMargin - width,
		Y:      top,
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
	m.inspectorWorkID.Set(workID)
	// The drawer takes the keyboard focus with it, so Escape closes it on the
	// frame it was opened.
	m.focusStageCanvas()
	m.refresh()
}

// clearInspector closes the Inspector overlay.
func (m *Model) clearInspector() {
	if m.inspectorWorkID.Peek() == "" {
		return
	}
	m.inspectorWorkID.Set("")
	m.refresh()
}

// stageInspectorView draws the Inspector: the one native overlay the work board
// opens, so the board never stacks a floating widget on every card. It shows the
// checklist the card's work type asks for and the GenUI block the work item
// owns, and it reads the card the board laid out on the same frame instead of a
// copy of the board state.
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
	ui.Column().Label("Work inspector").Style(
		s.Position(s.Absolute), s.Left(float32(rect.X)), s.Top(float32(rect.Y)),
		s.Width(float32(rect.Width)), s.Height(float32(rect.Height)),
		s.Padding(12), s.Gap(8), s.Radius(12), s.Overflow(s.Clip),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		s.Shadow(s.BoxShadow{Y: 10, Blur: 30, Color: s.RGBA(0, 0, 0, 0.35)}),
	).Children(func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.Text(item.Title).Style(m.uiText(13, s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.TextColor(m.tok("textPrimary"))))
			m.pill("Close", func() bool { return false }, m.clearInspector).Label("Close inspector")
		})
		ui.Text(inspectorMetaLine(item)).Style(m.metaText(), s.NoWrap(true), s.TextColor(m.tok("textMuted")))
		ui.ScrollView().Label("Inspector body").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Text("Checklist").Style(m.metaText(), s.FontWeight(s.Semibold), s.TextColor(m.tok("textSecondary")))
			for _, check := range workTypeChecklist(item) {
				m.inspectorCheckRow(check)
			}
			ui.Text("GenUI").Style(m.metaText(), s.FontWeight(s.Semibold), s.Padding(6, 0, 0, 0), s.TextColor(m.tok("textSecondary")))
			m.workBeeGenuiBlock(item.ID, protocol.UISurfaceKanbanInspector, "No GenUI block for this work item")
		})
	})
}

// inspectorMetaLine names the work type, the lifecycle status and the risk of
// the inspected item on one line, skipping a field the item leaves empty.
func inspectorMetaLine(item protocol.WorkItem) string {
	parts := make([]string, 0, 3)
	for _, part := range []string{string(item.WorkType), string(item.Status), string(item.Risk)} {
		if part = strings.ToUpper(strings.TrimSpace(part)); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "  ")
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
// record proves it, and the demand itself.
func (m *Model) inspectorCheckRow(check inspectorCheck) {
	mark := "[ ]"
	token := "textMuted"
	if check.Met {
		mark = "[x]"
		token = "statusSuccess"
	}
	ui.Row().Style(s.Gap(8), s.Align(s.Start)).Children(func() {
		ui.Text(mark).Style(m.monoText(), s.FontSize(10), s.NoShrink(true), s.TextColor(m.tok(token)))
		ui.Text(check.Label).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
	})
}
