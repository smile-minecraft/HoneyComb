package studio

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/rail"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// planPreviewLimit caps the number of subtasks shown inline before "Show more".
const planPreviewLimit = 6

// planDispatchState tracks UI state for inline conversation plan cards: which
// plans are currently being dispatched, which have expanded subtask lists, and
// which subtask row is expanded to reveal acceptance criteria.
type planDispatchState struct {
	dispatching  map[string]bool
	orchestrated map[string]bool
	expanded     map[string]bool
	openTask     map[string]string
	notice       string
}

func newPlanDispatchState() planDispatchState {
	return planDispatchState{
		dispatching:  map[string]bool{},
		orchestrated: map[string]bool{},
		expanded:     map[string]bool{},
		openTask:     map[string]string{},
	}
}

// conversationSubtask is one child task displayed inside an inline plan card.
type conversationSubtask struct {
	ID              string
	Title           string
	Status          protocol.WorkStatus
	Owner           string
	WorkerSessionID string
	BranchName      string
	Acceptance      []string
	Version         int
}

// conversationPlan is a plan and its ordered child tasks shown inline inside
// the active conversation stream.
type conversationPlan struct {
	ID           string
	Title        string
	Objective    string
	Status       protocol.WorkStatus
	Owner        string
	Version      int
	Subtasks     []conversationSubtask
	DoneCount    int
	RunningCount int
	ReviewCount  int
	BlockedCount int
	OpenCount    int
}

// activeConversationPlans collects the plans of the active project so they can
// be displayed directly inside the conversation stream as soon as an agent
// creates them.
func (m *Model) activeConversationPlans() []conversationPlan {
	if m.shell.Rail().Mode() == rail.ModeBotDM {
		return nil
	}
	if m.mode == ModeLive {
		return m.liveConversationPlans()
	}
	return m.demoConversationPlans()
}

// liveConversationPlans projects the plans of the active project into the
// conversation stream. Only the work that is still moving shows there: a plan
// that is closed, cancelled, or one whose every task is already done is
// history, and the transcript of the next turn is no place to keep reprinting
// it. A project with no open plan shows the tasks nobody planned, which is the
// same one active plan it always showed.
func (m *Model) liveConversationPlans() []conversationPlan {
	snap := m.Snapshot()
	project := m.shell.Rail().ActiveProjectID()
	var planWorks []daemonlink.Work
	tasksByPlan := map[string][]daemonlink.Work{}
	var ungrouped []daemonlink.Work
	for _, w := range snap.Work {
		if project != "" && w.ProjectID != project {
			continue
		}
		if w.Status == string(protocol.WorkStatusCancelled) {
			continue
		}
		if w.Kind == string(protocol.WorkKindPlan) {
			// A plan that is closed is history: the transcript keeps the
			// conversation of the turns behind it, not their plan cards.
			if w.Status == string(protocol.WorkStatusDone) {
				continue
			}
			planWorks = append(planWorks, w)
			continue
		}
		if strings.TrimSpace(w.ParentID) != "" {
			tasksByPlan[w.ParentID] = append(tasksByPlan[w.ParentID], w)
		} else if w.Status != string(protocol.WorkStatusDone) {
			// A task nobody planned that is already done is history too, so
			// the one active plan of a project without plans shows the work
			// that is still moving.
			ungrouped = append(ungrouped, w)
		}
	}
	sort.SliceStable(planWorks, func(i, j int) bool {
		return planWorks[i].UpdatedAt.After(planWorks[j].UpdatedAt)
	})
	plans := make([]conversationPlan, 0, len(planWorks)+1)
	for _, pw := range planWorks {
		children := tasksByPlan[pw.WorkID]
		if conversationPlanFinished(children) {
			// Every task of the plan is closed: the plan is history and its
			// card leaves the stream with the turn that made it.
			continue
		}
		sort.SliceStable(children, func(i, j int) bool {
			return children[i].CreatedAt.Before(children[j].CreatedAt)
		})
		cp := conversationPlan{
			ID:        pw.WorkID,
			Title:     strings.TrimSpace(pw.Title),
			Objective: strings.TrimSpace(pw.Objective),
			Status:    protocol.WorkStatus(pw.Status),
			Owner:     strings.TrimSpace(pw.Owner),
			Version:   pw.Version,
		}
		for _, child := range children {
			cp.addSubtask(conversationSubtask{
				ID:     child.WorkID,
				Title:  strings.TrimSpace(child.Title),
				Status: protocol.WorkStatus(child.Status),
				Owner:  strings.TrimSpace(child.Owner), WorkerSessionID: child.WorkerSessionID,
				BranchName: strings.TrimSpace(child.BranchName),
				Acceptance: append([]string(nil), child.Acceptance...),
				Version:    child.Version,
			})
		}
		plans = append(plans, cp)
	}
	if len(plans) == 0 && len(ungrouped) > 0 {
		sort.SliceStable(ungrouped, func(i, j int) bool {
			return ungrouped[i].CreatedAt.Before(ungrouped[j].CreatedAt)
		})
		cp := conversationPlan{
			ID:     project + "-plan",
			Title:  m.t("Active plan"),
			Status: protocol.WorkStatusInProgress,
		}
		for _, child := range ungrouped {
			cp.addSubtask(conversationSubtask{
				ID:     child.WorkID,
				Title:  strings.TrimSpace(child.Title),
				Status: protocol.WorkStatus(child.Status),
				Owner:  strings.TrimSpace(child.Owner), WorkerSessionID: child.WorkerSessionID,
				BranchName: strings.TrimSpace(child.BranchName),
				Acceptance: append([]string(nil), child.Acceptance...),
				Version:    child.Version,
			})
		}
		plans = append(plans, cp)
	}
	return plans
}

// conversationPlanFinished reports whether a plan is history: every one of
// its tasks is already done or cancelled, so the plan has nothing left to show
// in a transcript that carries the work still moving. A plan without tasks is
// never finished, because its card is the plan itself.
func conversationPlanFinished(children []daemonlink.Work) bool {
	if len(children) == 0 {
		return false
	}
	for _, child := range children {
		switch protocol.WorkStatus(child.Status) {
		case protocol.WorkStatusDone, protocol.WorkStatusCancelled:
		default:
			return false
		}
	}
	return true
}

func (m *Model) demoConversationPlans() []conversationPlan {
	items := m.shell.Stage().Kanban().Items()
	if len(items) == 0 {
		return nil
	}
	hexSnap := m.shell.Stage().HexMap().Snapshot()
	byPlan := map[string]*conversationPlan{}
	var order []string
	for _, item := range items {
		if item.Status == protocol.WorkStatusCancelled {
			continue
		}
		pid := strings.TrimSpace(item.PlanID)
		if pid == "" {
			pid = "active-plan"
		}
		cp, ok := byPlan[pid]
		if !ok {
			title := m.t("Active plan")
			if pid == hexSnap.PlanID && strings.TrimSpace(hexSnap.PlanTitle) != "" {
				title = hexSnap.PlanTitle
			}
			cp = &conversationPlan{
				ID:     pid,
				Title:  title,
				Status: protocol.WorkStatusInProgress,
			}
			byPlan[pid] = cp
			order = append(order, pid)
		}
		cp.addSubtask(conversationSubtask{
			ID:     item.ID,
			Title:  strings.TrimSpace(item.Title),
			Status: item.Status,
			Owner:  strings.TrimSpace(item.Owner), WorkerSessionID: item.WorkerSessionID,
			BranchName: strings.TrimSpace(item.BranchName),
			Acceptance: append([]string(nil), item.Acceptance...),
		})
	}
	plans := make([]conversationPlan, 0, len(order))
	for _, pid := range order {
		cp := *byPlan[pid]
		if len(cp.Subtasks) > 0 && cp.DoneCount == len(cp.Subtasks) {
			cp.Status = protocol.WorkStatusDone
		}
		plans = append(plans, cp)
	}
	return plans
}

func (p *conversationPlan) addSubtask(st conversationSubtask) {
	p.Subtasks = append(p.Subtasks, st)
	switch st.Status {
	case protocol.WorkStatusDone:
		p.DoneCount++
	case protocol.WorkStatusInProgress:
		p.RunningCount++
	case protocol.WorkStatusReview:
		p.ReviewCount++
	case protocol.WorkStatusBlocked:
		p.BlockedCount++
	default:
		p.OpenCount++
	}
}

// conversationPlansDigest hashes the active project's plans and dispatch state
// so the conversation stream updates immediately whenever an agent creates a
// plan, dispatches subtasks, or advances task progress.
func (m *Model) conversationPlansDigest() uint64 {
	plans := m.activeConversationPlans()
	hash := fnv.New64a()
	_, _ = fmt.Fprintf(hash, "plans|%d|%s|%s", len(plans), m.locale(), m.planDispatch.notice)
	for _, p := range plans {
		_, _ = fmt.Fprintf(hash, "|p:%s:%s:%s:%t:%t:%t:%s",
			p.ID, p.Title, p.Status,
			m.planDispatch.dispatching[p.ID],
			m.planDispatch.orchestrated[p.ID],
			m.planDispatch.expanded[p.ID],
			m.planDispatch.openTask[p.ID],
		)
		for _, st := range p.Subtasks {
			_, _ = fmt.Fprintf(hash, "|t:%s:%s:%s:%s", st.ID, st.Title, st.Status, st.Owner+"|"+st.WorkerSessionID)
		}
	}
	return hash.Sum64()
}

// conversationPlanCardsView renders inline plan cards inside the conversation
// stream whenever the active project has plans created by agents.
func (m *Model) conversationPlanCardsView() {
	plans := m.activeConversationPlans()
	if len(plans) == 0 {
		return
	}
	ui.Column().Label("Conversation plans").Style(
		s.Width(s.Fill), s.Padding(0, 0, 0, conversationGutter), s.Gap(10),
	).Children(func() {
		for _, plan := range plans {
			m.conversationPlanCard(plan)
		}
		if m.planDispatch.notice != "" {
			ui.Text(m.planDispatch.notice).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("signalRed")))
		}
	})
}

// conversationPlanCard renders one clean inline plan card: title, completion
// ratio, clickable subtask rows, and the one-click
// lead takeover & auto-dispatch button.
func (m *Model) conversationPlanCard(plan conversationPlan) {
	total := len(plan.Subtasks)
	planID := plan.ID
	expanded := m.planDispatch.expanded[planID]
	dispatching := m.planDispatch.dispatching[planID]
	orchestrated := m.planDispatch.orchestrated[planID]
	allDone := total > 0 && plan.DoneCount == total
	canDispatch := !allDone && !dispatching && (plan.OpenCount > 0 || plan.Status == protocol.WorkStatusOpen)

	ui.Column().Label("Plan card "+plan.ID).Style(
		s.Width(s.Fill), s.Padding(16, 18, 14, 18), s.Gap(10), s.Radius(cornerPanel),
		s.Background(func() s.Color {
			pal := m.pal.Get()
			return pal.Surface.Alpha(0.45).Over(pal.Canvas)
		}),
		s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		// Header row: plan icon + title + concise done ratio.
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			m.iconView("hex-map", 22, "accentHoney")
			ui.Text(func() string {
				return middleTruncatePath(plan.Title, max(10, (int(m.read().Layout().StageWidth)-180)/10))
			}).Tooltip(plan.Title).Style(
				m.uiText(16, s.FontWeight(s.Semibold), s.SingleLine(true), s.Grow(1), s.MinWidth(0)),
				s.TextColor(m.tok("textPrimary")),
			)
			if total > 0 {
				ui.Box().Label("Completion ring "+planID).Tooltip(strings.Join(m.planCountLabels(plan), " · ")).Style(s.Width(22), s.Height(22), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
					pal := m.pal.Peek()
					cx, cy, rad := r.X+r.W/2, r.Y+r.H/2, float32(8)
					var ring ui.Path
					ring.Circle(cx, cy, rad)
					p.StrokePath(&ring, 2.5, pal.TrackBg)
					if plan.DoneCount > 0 {
						var arc ui.Path
						for i := 0; i <= 48; i++ {
							angle := 2*math.Pi*float64(planProgressRatio(plan.DoneCount, total))*float64(i)/48 - math.Pi/2
							x, y := cx+rad*float32(math.Cos(angle)), cy+rad*float32(math.Sin(angle))
							if i == 0 {
								arc.MoveTo(x, y)
							} else {
								arc.LineTo(x, y)
							}
						}
						p.StrokePath(&arc, 2.5, pal.Success)
					}
				})
				ui.Text(fmt.Sprintf("%d/%d", plan.DoneCount, total)).Tooltip(strings.Join(m.planCountLabels(plan), " · ")).Style(m.uiText(14, s.FontWeight(s.Semibold)), s.FontFeatures("tnum"), s.NoShrink(true), s.TextColor(m.tok("textSecondary")))
			}
		})
		if total > 0 {
			if expanded {
				ui.Row().Label("Plan counts "+planID).Style(
					s.Width(s.Fill), s.Gap(12), s.Align(s.Center), s.Wrap(true),
				).Children(func() {
					for i, label := range m.planCountLabels(plan) {
						token := "textSecondary"
						if i == 2 && plan.BlockedCount > 0 {
							token = "signalRed"
						}
						ui.Text(label).Style(m.metaText(), s.FontFeatures("tnum"), s.NoShrink(true), s.TextColor(m.tok(token)))
					}
				})
			}
		}

		// Subtask list (summary-first, capped at planPreviewLimit with Show more).
		if total > 0 {
			visible := plan.Subtasks
			if !expanded && len(visible) > planPreviewLimit {
				visible = visible[:planPreviewLimit]
			}
			ui.Column().Label("Plan subtasks").Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
				for i, st := range visible {
					m.planSubtaskRow(planID, st, i == 0, i == len(visible)-1)
				}
			})
			if len(plan.Subtasks) > planPreviewLimit {
				label := m.tf("Show more tasks (%d)", len(plan.Subtasks)-len(visible))
				if expanded {
					label = m.t("Show fewer tasks")
				}
				ui.Row().Children(func() {
					m.planExpandToggle(label, expanded, func() {
						m.planDispatch.expanded[planID] = !expanded
						m.refresh()
					}).Label("Toggle subtasks " + planID)
				})
			}
		}

		// Footer action bar: live orchestration status + secondary Hex Map link + primary Run plan button.
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Padding(4, 0, 0, 0)).Children(func() {
			switch {
			case allDone:
				ui.Text(m.t("All tasks completed")).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("statusSuccess")))
			case dispatching:
				ui.Text(m.t("Dispatching...")).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("accentHoney")))
			case orchestrated:
				statusText := m.t("Lead orchestrating")
				ui.Text(statusText).Style(m.metaText(), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
			default:
				ui.Spacer()
			}
			m.textButton("View in Hex Map", never, func() {
				m.act(func() error {
					_, err := m.shell.SelectChannel(sidebar.ChannelHexMapID)
					return err
				})
			}).Label("View plan in Hex Map " + planID)
			if plan.RunningCount > 0 && !allDone && !orchestrated && !dispatching {
				m.statusDot("accentHoney")
				ui.Text(m.t("In progress")).Style(m.bodyText(), s.TextColor(m.tok("textSecondary")))
			}
			if canDispatch && (plan.RunningCount == 0 || expanded || total <= planPreviewLimit) {
				m.primaryButton("Run plan", func() {
					m.dispatchPlan(plan)
				}).Label("Run plan " + planID)
			}
		})
	})
}

// planSubtaskRow renders one full-width clickable subtask row inside a plan card.
func (m *Model) planSubtaskRow(planID string, st conversationSubtask, first, last bool) {
	taskID := st.ID
	isOpen := m.planDispatch.openTask[planID] == taskID
	row := asButton(ui.Row()).Label("Subtask "+st.Title).Style(
		s.Width(s.Fill), s.Height(40), s.Padding(0, 10), s.Gap(8), s.Radius(cornerControl),
		s.Align(s.Center), s.Cursor(s.CursorPointer), jellyRowMotion(),
		s.Background(func() s.Color {
			if isOpen {
				return m.pal.Get().Active
			}
			return s.Transparent
		}),
	).OnClick(func() {
		if m.planDispatch.openTask[planID] == taskID {
			delete(m.planDispatch.openTask, planID)
		} else {
			m.planDispatch.openTask[planID] = taskID
		}
		m.refresh()
	})
	m.hoverFill(row, cornerControl)
	row.Children(func() {
		ui.Box().Style(s.Width(16), s.Height(40), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
			pal := m.pal.Peek()
			// Pre-blend against the card fill so joined segments never double-alpha darken.
			cardBg := pal.Surface.Alpha(0.45).Over(pal.Canvas)
			lineColor := pal.Muted.Alpha(0.42).Over(cardBg)
			stemX := r.X + 1
			midY := r.Y + r.H/2
			bend := float32(8)
			topY := r.Y
			if first {
				topY = r.Y - 5
			}
			var stem ui.Path
			stem.MoveTo(stemX, topY)
			if last {
				stem.LineTo(stemX, midY-bend)
			} else {
				stem.LineTo(stemX, r.Y+r.H)
			}
			p.StrokePath(&stem, 1.5, lineColor)

			var branch ui.Path
			branch.Cap(ui.RoundCap).Join(ui.RoundJoin)
			branch.MoveTo(stemX, midY-bend)
			branch.QuadTo(stemX, midY, stemX+bend, midY)
			branch.LineTo(r.X+r.W, midY)
			p.StrokePath(&branch, 1.5, lineColor)
		})
		ui.Row().Label(m.t(planStatusLabel(st.Status))).Tooltip(m.t(planStatusLabel(st.Status))).Children(func() { m.planStatusMark(st.Status) })
		titleColor := "textPrimary"
		if st.Status == protocol.WorkStatusDone {
			titleColor = "textSecondary"
		}
		ui.Text(st.Title).Style(
			m.uiText(14, s.FontWeight(s.Medium), s.SingleLine(true), s.Grow(1), s.MinWidth(0)),
			s.TextColor(m.tok(titleColor)),
		).TooltipTruncated()
		if st.Owner != "" || st.WorkerSessionID != "" {
			_, kind := m.taskAgent(taskID, st.Owner, st.WorkerSessionID)
			ui.Box().Label(firstToken(st.Owner, st.WorkerSessionID)).Tooltip(firstToken(st.Owner, st.WorkerSessionID)).Style(s.Width(26), s.Height(26), s.NoShrink(true)).Children(func() { m.agentLogoElement(chatPortraits()[kind], 26, 26, "textPrimary") })
		}
		m.iconView(planChevron(isOpen), 12, "textMuted")
	})

	if isOpen {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 12, 8, 28), s.Gap(8)).Children(func() {
			if len(st.Acceptance) > 0 {
				ui.Text(m.t("Acceptance criteria")).Style(m.metaText(), s.FontWeight(s.Semibold), s.TextColor(m.tok("textPrimary")))
				ui.Column().Label("Acceptance criteria of "+taskID).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					for _, criterion := range st.Acceptance {
						ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
							ui.Box().Style(s.Width(4), s.Height(4), s.Radius(2), s.Margin(6, 0, 0, 0), s.NoShrink(true), s.Background(m.tok("textMuted")))
							ui.Text(criterion).Style(m.metaText(), s.SingleLine(false), s.Grow(1), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
						})
					}
				})
			}
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Padding(4, 0, 0, 0)).Children(func() {
				if st.BranchName != "" {
					ui.Text(st.BranchName).Style(m.monoText(), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.SingleLine(true), s.TextColor(m.tok("textMuted"))).TooltipTruncated()
				}
				ui.Spacer()
				m.textButton("Locate task", never, func() {
					m.act(func() error {
						_, err := m.shell.LocateInHexMap(taskID)
						return err
					})
				}).Label("Locate subtask " + taskID)
			})
		})
	}
}

// planStatusMark paints a unified 16x16 circular semantic glyph for one subtask.
func (m *Model) planStatusMark(status protocol.WorkStatus) {
	ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		cx, cy, rad := r.X+r.W/2, r.Y+r.H/2, float32(6.25)
		var ring ui.Path
		ring.Circle(cx, cy, rad)
		switch status {
		case protocol.WorkStatusDone:
			p.FillPath(&ring, pal.Success)
			var check ui.Path
			check.Cap(ui.RoundCap).Join(ui.RoundJoin)
			check.MoveTo(cx-2.7, cy+0.1)
			check.LineTo(cx-0.8, cy+2.1)
			check.LineTo(cx+2.9, cy-1.9)
			p.StrokePath(&check, 1.6, readableOn(pal.Success))
		case protocol.WorkStatusInProgress:
			p.FillPath(&ring, pal.Honey.Alpha(0.14))
			p.StrokePath(&ring, 1.4, pal.Honey.Alpha(0.55))
			var arc ui.Path
			arc.Cap(ui.RoundCap)
			for i := 0; i <= 24; i++ {
				angle := -math.Pi/2 + 2*math.Pi*0.58*float64(i)/24
				x, y := cx+rad*float32(math.Cos(angle)), cy+rad*float32(math.Sin(angle))
				if i == 0 {
					arc.MoveTo(x, y)
				} else {
					arc.LineTo(x, y)
				}
			}
			p.StrokePath(&arc, 1.8, pal.Honey)
			var dot ui.Path
			dot.Circle(cx, cy, 2.2)
			p.FillPath(&dot, pal.Honey)
		case protocol.WorkStatusReview:
			p.FillPath(&ring, pal.Review.Alpha(0.16))
			p.StrokePath(&ring, 1.5, pal.Review)
			var inner ui.Path
			inner.Circle(cx, cy, 2.6)
			p.FillPath(&inner, pal.Review)
		case protocol.WorkStatusBlocked:
			p.FillPath(&ring, pal.Danger.Alpha(0.16))
			p.StrokePath(&ring, 1.5, pal.Danger)
			var bar ui.Path
			bar.Cap(ui.RoundCap)
			bar.MoveTo(cx, cy-2.9)
			bar.LineTo(cx, cy+0.5)
			p.StrokePath(&bar, 1.5, pal.Danger)
			var dot ui.Path
			dot.Circle(cx, cy+2.8, 0.95)
			p.FillPath(&dot, pal.Danger)
		default:
			p.StrokePath(&ring, 1.4, pal.Muted.Alpha(0.85))
		}
	})
}

func planStatusLabel(status protocol.WorkStatus) string {
	switch status {
	case protocol.WorkStatusDone:
		return "Done"
	case protocol.WorkStatusInProgress:
		return "In progress"
	case protocol.WorkStatusReview:
		return "In review"
	case protocol.WorkStatusBlocked:
		return "Blocked"
	default:
		return "Open"
	}
}

// planChevron names the arrow that says whether a list is open or closed.
func planChevron(open bool) string {
	if open {
		return "chevron-down"
	}
	return "chevron-right"
}

// planStatusToken is the palette token of one subtask status, so its mark and
// its label read the same colour.
func planStatusToken(status protocol.WorkStatus) string {
	switch status {
	case protocol.WorkStatusDone:
		return "statusSuccess"
	case protocol.WorkStatusInProgress:
		return "accentHoney"
	case protocol.WorkStatusReview:
		return "statusReview"
	case protocol.WorkStatusBlocked:
		return "signalRed"
	default:
		return "textMuted"
	}
}

// planProgressRatio is the completed share of a plan. It reads the done count
// alone, so the filled length of the progress track is the same before and
// after subtasks are dispatched, and a plan without subtasks reports zero
// instead of dividing by zero.
func planProgressRatio(done, total int) float32 {
	if total <= 0 || done <= 0 {
		return 0
	}
	if done >= total {
		return 1
	}
	return float32(done) / float32(total)
}

// planProgressWidth is the filled width of a track of width w.
func planProgressWidth(w float32, done, total int) float32 {
	return max(0, w) * planProgressRatio(done, total)
}

// planCountLabels is the count row of a plan card: how many subtasks run, wait
// for review, are blocked and can still be dispatched. Each count is a text of
// its own so it never reads as the status of the plan.
func (m *Model) planCountLabels(plan conversationPlan) []string {
	return []string{
		m.tf("%d running", plan.RunningCount),
		fmt.Sprintf("%s %d", m.t("In review"), plan.ReviewCount),
		fmt.Sprintf("%s %d", m.t("Blocked"), plan.BlockedCount),
		m.tf("%d ready", plan.OpenCount),
	}
}

// planExpandToggle draws the arrow that opens and closes the full subtask list
// of a plan card: the word says how many are hidden, the arrow turns with the
// list.
func (m *Model) planExpandToggle(label string, open bool, onClick func()) ui.Element {
	el := asButton(ui.Row()).Label(label).Style(
		s.MinHeight(30), s.Padding(2, 8), s.Radius(cornerControl), s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Cursor(s.CursorPointer),
		s.Background(s.Transparent), jellyButtonMotion(),
	).OnClick(onClick)
	m.hoverFill(el, cornerControl)
	el.Children(func() {
		m.iconView(planChevron(open), 12, "textMuted")
		ui.Text(label).Style(m.uiText(13), s.SingleLine(true), s.MinWidth(0), s.TextColor(m.tok("textSecondary")))
	})
	return el
}

// dispatchPlan hands the plan to the active lead agent so it claims the plan
// and automatically dispatches every open subtask to subagents.
func (m *Model) dispatchPlan(plan conversationPlan) {
	if m.planDispatch.dispatching[plan.ID] {
		return
	}
	m.planDispatch.notice = ""
	if m.mode != ModeLive || m.live.link == nil {
		m.dispatchPlanDemo(plan)
		return
	}
	m.dispatchPlanLive(plan)
}

// dispatchPlanLive claims the plan for the lead session and instructs the lead
// agent to immediately dispatch all open subtasks to subagents.
func (m *Model) dispatchPlanLive(plan conversationPlan) {
	link := m.live.link
	projectID := m.shell.Rail().ActiveProjectID()
	sessionID := ""
	leadAgent := ""
	if sess, ok := m.selectedSession(); ok {
		sessionID = sess.ID
		leadAgent = sess.Agent
	}
	if leadAgent == "" {
		leadAgent = strings.TrimSpace(m.nextAgent().ID)
	}
	if leadAgent == "" {
		leadAgent = "lead"
	}
	m.planDispatch.dispatching[plan.ID] = true
	m.refresh()

	prompt := buildLeadDispatchPrompt(plan)
	m.async(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()

		// Ensure we have a live lead session to orchestrate the plan.
		targetSession := sessionID
		if targetSession == "" && projectID != "" {
			created, err := link.CreateSession(ctx, projectID, plan.Title, leadAgent)
			if err != nil {
				return func() {
					m.planDispatch.dispatching[plan.ID] = false
					m.finishPlanDispatch(plan.ID, err)
					m.refresh()
				}
			}
			targetSession = created.ID
		}
		// Mark the plan in_progress if it is currently open.
		var claimErr error
		if plan.Status == protocol.WorkStatusOpen && plan.Version > 0 {
			claimErr = link.Call(ctx, daemonlink.MethodWorkUpdate, map[string]any{
				"workId":          plan.ID,
				"expectedVersion": plan.Version,
				"status":          string(protocol.WorkStatusInProgress),
				"owner":           leadAgent,
			}, nil)
		}
		var sendErr error
		if targetSession != "" {
			_, sendErr = link.Send(ctx, targetSession, prompt)
		}
		snap, snapErr := link.Load(ctx)
		return func() {
			m.planDispatch.dispatching[plan.ID] = false
			// The snapshot is applied even when the claim or the message
			// failed, so the window still shows the plan as the daemon has it.
			var applyErr error
			if snapErr == nil {
				applyErr = m.applySnapshot(snap)
			}
			m.finishPlanDispatch(plan.ID, firstFailure(claimErr, sendErr, snapErr, applyErr))
			m.refresh()
		}
	})
}

// finishPlanDispatch settles one plan dispatch. A dispatch that claimed the
// plan, told the lead and refreshed the map is orchestrated; any failure on
// the way is said out loud in the plan card and in the status line instead of
// being dropped.
func (m *Model) finishPlanDispatch(planID string, failure error) {
	if failure == nil {
		m.planDispatch.orchestrated[planID] = true
		// A dispatch that went through takes the words of an earlier failure
		// off the status line with it.
		m.status.Set("")
		return
	}
	m.planDispatch.notice = sentence(failure)
	m.status.Set(sentence(failure))
}

// firstFailure returns the first error of a plan dispatch, in the order the
// user meets them: the claim of the plan, the message to the lead, the read
// back of the daemon, and the refresh of the window.
func firstFailure(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// buildLeadDispatchPrompt formats a crisp orchestration brief telling the lead
// agent to claim the plan and auto-dispatch every ready subtask to subagents.
func buildLeadDispatchPrompt(plan conversationPlan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Take over plan %q and automatically dispatch all open subtasks to subagents in parallel where scopes do not overlap.\n", plan.Title)
	if plan.Objective != "" {
		fmt.Fprintf(&b, "Objective: %s\n", plan.Objective)
	}
	b.WriteString("Open subtasks to dispatch:\n")
	for _, st := range plan.Subtasks {
		if st.Status == protocol.WorkStatusOpen {
			fmt.Fprintf(&b, "- %s\n", st.Title)
		}
	}
	b.WriteString("Monitor subagent progress, review completed work, and report status updates as subtasks advance.")
	return b.String()
}

// dispatchPlanDemo transitions every open subtask in the demo plan to active
// subagent workers so the user immediately sees the inline Plan Card and the
// animated AI-girl Honeycomb update together.
func (m *Model) dispatchPlanDemo(plan conversationPlan) {
	items := m.shell.Stage().Kanban().Items()
	subagentPool := []struct {
		owner string
		model string
		name  string
	}{
		{owner: "claude", model: "claude-opus-4-6", name: "Claude Subagent"},
		{owner: "gemini", model: "gemini-2.5-pro", name: "Gemini Subagent"},
		{owner: "codex", model: "gpt-5.3-codex", name: "Codex Subagent"},
		{owner: "workbee", model: "group/workbee", name: "WorkBee Worker"},
	}
	dispatched := 0
	assignedByID := map[string]struct {
		owner string
		model string
		name  string
	}{}
	for i := range items {
		if items[i].PlanID != plan.ID && plan.ID != "active-plan" {
			continue
		}
		if items[i].Status == protocol.WorkStatusOpen {
			pick := subagentPool[dispatched%len(subagentPool)]
			items[i].Status = protocol.WorkStatusInProgress
			items[i].Owner = pick.owner
			assignedByID[items[i].ID] = pick
			dispatched++
		}
	}
	m.shell.ApplyWorkItems(items)

	// Reflect newly dispatched subagents onto the live Honeycomb map immediately.
	hexSnap := m.shell.Stage().HexMap().Snapshot()
	for i := range hexSnap.Tiles {
		tile := &hexSnap.Tiles[i]
		if pick, ok := assignedByID[tile.WorkID]; ok {
			tile.State = protocol.HexTileInProgress
			tile.Bee = &protocol.WorkBeeInstance{
				RunID:          "run-" + tile.WorkID,
				Name:           pick.name,
				Role:           protocol.RunRoleWorker,
				Variant:        protocol.BeeVisualWorkerAmber,
				Model:          pick.model,
				TaskID:         tile.WorkID,
				CurrentStep:    "Implementing " + tile.ShortTitle,
				Status:         protocol.WorkBeeStatusRunning,
				ElapsedMs:      int64((15 * time.Second).Milliseconds()),
				BranchName:     "feat/" + tile.WorkID,
				ContextPercent: 18,
				Steps:          2,
				MaxSteps:       30,
				Action:         "coding",
			}
		}
	}
	hexSnap.UpdatedAt = m.now()
	m.shell.ApplyHexMapSnapshot(hexSnap)

	m.planDispatch.orchestrated[plan.ID] = true
	if dispatched > 0 {
		m.shell.Stage().Conversation().AppendMessage(stage.BotMessage{
			ID:        fmt.Sprintf("plan-dispatch-%s-%d", plan.ID, m.now().UnixNano()),
			SessionID: m.shell.Sidebar().SelectedID(),
			Author:    "HoneyComb",
			Badge:     stage.BadgeApp,
			Timestamp: m.now(),
			Text:      fmt.Sprintf("Lead agent took over **%s** and dispatched %d open subtasks to subagents.", plan.Title, dispatched),
		})
	}
	m.refresh()
}
