package studio

import (
	"context"
	"fmt"
	"hash/fnv"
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
	ID         string
	Title      string
	Status     protocol.WorkStatus
	Owner      string
	BranchName string
	Acceptance []string
	Version    int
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
			planWorks = append(planWorks, w)
			continue
		}
		if strings.TrimSpace(w.ParentID) != "" {
			tasksByPlan[w.ParentID] = append(tasksByPlan[w.ParentID], w)
		} else {
			ungrouped = append(ungrouped, w)
		}
	}
	sort.SliceStable(planWorks, func(i, j int) bool {
		doneI := planWorks[i].Status == string(protocol.WorkStatusDone)
		doneJ := planWorks[j].Status == string(protocol.WorkStatusDone)
		if doneI != doneJ {
			return !doneI
		}
		return planWorks[i].UpdatedAt.After(planWorks[j].UpdatedAt)
	})
	plans := make([]conversationPlan, 0, len(planWorks)+1)
	for _, pw := range planWorks {
		children := tasksByPlan[pw.WorkID]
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
				ID:         child.WorkID,
				Title:      strings.TrimSpace(child.Title),
				Status:     protocol.WorkStatus(child.Status),
				Owner:      strings.TrimSpace(child.Owner),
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
				ID:         child.WorkID,
				Title:      strings.TrimSpace(child.Title),
				Status:     protocol.WorkStatus(child.Status),
				Owner:      strings.TrimSpace(child.Owner),
				BranchName: strings.TrimSpace(child.BranchName),
				Acceptance: append([]string(nil), child.Acceptance...),
				Version:    child.Version,
			})
		}
		plans = append(plans, cp)
	}
	return plans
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
			ID:         item.ID,
			Title:      strings.TrimSpace(item.Title),
			Status:     item.Status,
			Owner:      strings.TrimSpace(item.Owner),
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
			_, _ = fmt.Fprintf(hash, "|t:%s:%s:%s:%s", st.ID, st.Title, st.Status, st.Owner)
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

// conversationPlanCard renders one minimal tree-diagram inline plan card:
// root plan header with completion count and one-click lead dispatch button,
// connected by crisp hairline tree branches to each clickable child subtask.
func (m *Model) conversationPlanCard(plan conversationPlan) {
	total := len(plan.Subtasks)
	planID := plan.ID
	expanded := m.planDispatch.expanded[planID]
	dispatching := m.planDispatch.dispatching[planID]
	orchestrated := m.planDispatch.orchestrated[planID]
	allDone := total > 0 && plan.DoneCount == total
	canDispatch := !allDone && !dispatching && (plan.OpenCount > 0 || plan.Status == protocol.WorkStatusOpen)

	ui.Column().Label("Plan card "+plan.ID).Style(
		s.Width(s.Fill), s.Padding(10, 14, 10, 14), s.Gap(0), s.Radius(cornerPanel),
		s.Background(m.tok("bgSurface")), s.BorderWidth(1), s.BorderColor(m.tok("borderHairline")),
	).Children(func() {
		// Root tree node: status indicator + plan title + fraction + primary action.
		ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Gap(8), s.Align(s.Center)).Children(func() {
			m.planRootDot(allDone, orchestrated || plan.RunningCount > 0, plan.BlockedCount > 0, total > 0)
			ui.Text(plan.Title).Style(
				m.uiText(13, s.FontWeight(s.Semibold), s.SingleLine(true), s.Grow(1), s.MinWidth(0)),
				s.TextColor(m.tok("textPrimary")),
			).TooltipTruncated()
			if total > 0 {
				ui.Text(fmt.Sprintf("%d/%d", plan.DoneCount, total)).Style(
					m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")),
				)
			}
			switch {
			case allDone:
				ui.Text(m.t("All tasks completed")).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("statusSuccess")))
			case dispatching:
				ui.Text(m.t("Dispatching...")).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("accentHoney")))
			case orchestrated || plan.RunningCount > 0:
				ui.Text(m.t("Lead orchestrating")).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textSecondary")))
			}
			m.textButton(m.t("Hex Map"), never, func() {
				m.act(func() error {
					_, err := m.shell.SelectChannel(sidebar.ChannelHexMapID)
					return err
				})
			}).Label("View plan in Hex Map " + planID)
			if canDispatch {
				m.primaryButton(m.t("Run plan"), func() {
					m.dispatchPlan(plan)
				}).Label("Run plan " + planID)
			}
		})

		// Hairline tree branches descending seamlessly from the root plan node.
		if total > 0 {
			visible := plan.Subtasks
			hasMoreLeaf := len(plan.Subtasks) > planPreviewLimit
			if !expanded && hasMoreLeaf {
				visible = visible[:planPreviewLimit]
			}
			ui.Column().Label("Plan subtasks").Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
				for idx, st := range visible {
					isLast := idx == len(visible)-1 && !hasMoreLeaf
					m.planSubtaskTreeRow(planID, st, isLast)
				}
				if hasMoreLeaf {
					label := m.tf("Show more (%d)", len(plan.Subtasks)-len(visible))
					if expanded {
						label = m.t("Show less")
					}
					moreRow := asButton(ui.Row()).Label("Toggle subtasks "+planID).Style(
						s.Width(s.Fill), s.Height(26), s.Padding(0, 6, 0, 0), s.Gap(0), s.Radius(cornerControl),
						s.Align(s.Center), s.Cursor(s.CursorPointer),
					).OnClick(func() {
						m.planDispatch.expanded[planID] = !expanded
						m.refresh()
					})
					m.hoverFill(moreRow, cornerControl)
					moreRow.Children(func() {
						m.planTreeConnector(true)
						ui.Text(label).Style(m.metaText(), s.TextColor(m.tok("textMuted")))
					})
				}
			})
		}
	})
}

// planRootDot renders the compact root node indicator with a downward stem stub
// so the hairline tree trunk flows seamlessly from the plan header into child rows.
func (m *Model) planRootDot(allDone, running, blocked, hasChildren bool) {
	ui.Box().Style(s.Width(10), s.Height(s.Fill), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		cx := r.X + 4.5
		cy := r.Y + r.H/2
		if hasChildren {
			p.Line(cx, cy+4.5, cx, r.Y+r.H, 1, pal.Border.Alpha(0.75))
		}
		dotRect := ui.Rect{X: cx - 4, Y: cy - 4, W: 8, H: 8}
		switch {
		case allDone:
			p.Fill(dotRect, pal.Success, 4)
		case blocked:
			p.Fill(dotRect, pal.Danger, 4)
		case running:
			p.Fill(dotRect, pal.Honey, 4)
		default:
			p.Border(dotRect, pal.Muted, 1.5, 4)
		}
	})
}

// planTreeConnector paints the crisp 1px vertical trunk and horizontal branch
// elbow (├ or └) connecting one child subtask row to the plan root.
func (m *Model) planTreeConnector(isLast bool) {
	ui.Box().Style(s.Width(22), s.Height(s.Fill), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		pal := m.pal.Peek()
		lineCol := pal.Border.Alpha(0.75)
		stemX := r.X + 4.5
		midY := r.Y + r.H/2
		if isLast {
			p.Line(stemX, r.Y, stemX, midY, 1, lineCol)
		} else {
			p.Line(stemX, r.Y, stemX, r.Y+r.H, 1, lineCol)
		}
		p.Line(stemX, midY, r.X+18, midY, 1, lineCol)
	})
}

// planTreeContinuation paints a vertical continuation stem beside an expanded
// subtask detail block whenever further sibling rows follow below it.
func (m *Model) planTreeContinuation(hasNext bool) {
	ui.Box().Style(s.Width(22), s.Height(s.Fill), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		if !hasNext {
			return
		}
		pal := m.pal.Peek()
		stemX := r.X + 4.5
		p.Line(stemX, r.Y, stemX, r.Y+r.H, 1, pal.Border.Alpha(0.75))
	})
}

// planSubtaskTreeRow renders one minimal clickable tree branch row inside a
// conversation plan card.
func (m *Model) planSubtaskTreeRow(planID string, st conversationSubtask, isLast bool) {
	taskID := st.ID
	isOpen := m.planDispatch.openTask[planID] == taskID
	row := asButton(ui.Row()).Label("Subtask "+st.Title).Style(
		s.Width(s.Fill), s.Height(28), s.Padding(0, 6, 0, 0), s.Gap(0), s.Radius(cornerControl),
		s.Align(s.Center), s.Cursor(s.CursorPointer),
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
		m.planTreeConnector(isLast && !isOpen)
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(7), s.Align(s.Center)).Children(func() {
			m.planStatusMark(st.Status)
			titleColor := "textPrimary"
			if st.Status == protocol.WorkStatusDone {
				titleColor = "textSecondary"
			}
			ui.Text(st.Title).Style(
				m.uiText(12.5, s.FontWeight(s.Regular), s.SingleLine(true), s.Grow(1), s.MinWidth(0)),
				s.TextColor(m.tok(titleColor)),
			).TooltipTruncated()
			if st.Status == protocol.WorkStatusBlocked {
				ui.Text(m.t("Blocked")).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("signalRed")))
			}
			if st.Owner != "" {
				if logoID := inferAgentLogoID(st.Owner); logoID != "" {
					m.agentLogoView(logoID, 12, "textMuted")
				}
				ui.Text(st.Owner).Style(m.metaText(), s.NoShrink(true), s.TextColor(m.tok("textMuted")))
			}
		})
	})

	if isOpen {
		ui.Row().Style(s.Width(s.Fill)).Children(func() {
			m.planTreeContinuation(!isLast)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(2, 8, 6, 18), s.Gap(4)).Children(func() {
				for _, criterion := range st.Acceptance {
					ui.Text(criterion).Style(m.metaText(), s.SingleLine(false), s.TextColor(m.tok("textSecondary")))
				}
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(2, 0, 0, 0)).Children(func() {
					if st.BranchName != "" {
						ui.Text(st.BranchName).Style(m.monoText(), s.TextColor(m.tok("textMuted")))
					}
					ui.Spacer()
					m.textButton(m.t("View in Hex Map"), never, func() {
						m.act(func() error {
							_, err := m.shell.LocateInHexMap(taskID)
							return err
						})
					}).Label("Locate subtask " + taskID)
				})
			})
		})
	}
}

// planStatusMark paints a minimal semantic status dot or checkmark for one subtask.
func (m *Model) planStatusMark(status protocol.WorkStatus) {
	switch status {
	case protocol.WorkStatusDone:
		m.iconView("check", 12, "statusSuccess")
	case protocol.WorkStatusInProgress:
		ui.Row().Style(s.Width(12), s.Height(12), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(m.tok("accentHoney")))
		})
	case protocol.WorkStatusReview:
		ui.Row().Style(s.Width(12), s.Height(12), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(m.tok("statusReview")))
		})
	case protocol.WorkStatusBlocked:
		ui.Row().Style(s.Width(12), s.Height(12), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(m.tok("signalRed")))
		})
	default:
		ui.Row().Style(s.Width(12), s.Height(12), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.BorderWidth(1.4), s.BorderColor(m.tok("textMuted")))
		})
	}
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
					m.planDispatch.notice = sentence(err)
					m.refresh()
				}
			}
			targetSession = created.ID
		}
		// Mark the plan in_progress if it is currently open.
		if plan.Status == protocol.WorkStatusOpen && plan.Version > 0 {
			_ = link.Call(ctx, daemonlink.MethodWorkUpdate, map[string]any{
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
			if sendErr != nil {
				m.planDispatch.notice = sentence(sendErr)
			} else {
				m.planDispatch.orchestrated[plan.ID] = true
				if snapErr == nil {
					_ = m.applySnapshot(snap)
				}
			}
			m.refresh()
		}
	})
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
	occupied := make(map[protocol.AxialCoord]bool, len(hexSnap.Tiles))
	existingByWork := make(map[string]int, len(hexSnap.Tiles))
	for i := range hexSnap.Tiles {
		occupied[hexSnap.Tiles[i].Coord] = true
		existingByWork[hexSnap.Tiles[i].WorkID] = i
	}
	candidateSlots := []protocol.AxialCoord{
		{Q: 0, R: 1}, {Q: 1, R: 1}, {Q: -1, R: 0}, {Q: -1, R: 1},
		{Q: 3, R: -1}, {Q: 2, R: -2}, {Q: 1, R: -2}, {Q: -1, R: -1},
	}
	nextFreeSlot := func() protocol.AxialCoord {
		for _, c := range candidateSlots {
			if !occupied[c] {
				occupied[c] = true
				return c
			}
		}
		coord := protocol.AxialCoord{Q: len(hexSnap.Tiles), R: 1}
		occupied[coord] = true
		return coord
	}
	for _, item := range items {
		pick, ok := assignedByID[item.ID]
		if !ok {
			continue
		}
		bee := &protocol.WorkBeeInstance{
			RunID:          "run-" + item.ID,
			Name:           pick.name,
			Role:           protocol.RunRoleWorker,
			Variant:        protocol.BeeVisualWorkerAmber,
			Model:          pick.model,
			TaskID:         item.ID,
			CurrentStep:    "Implementing " + item.Title,
			Status:         protocol.WorkBeeStatusRunning,
			ElapsedMs:      int64((15 * time.Second).Milliseconds()),
			BranchName:     "feat/" + item.ID,
			ContextPercent: 18,
			Steps:          2,
			MaxSteps:       30,
			Action:         "coding",
		}
		if idx, exists := existingByWork[item.ID]; exists {
			hexSnap.Tiles[idx].State = protocol.HexTileInProgress
			hexSnap.Tiles[idx].Bee = bee
		} else {
			hexSnap.Tiles = append(hexSnap.Tiles, protocol.HexTile{
				Coord:      nextFreeSlot(),
				WorkID:     item.ID,
				ShortTitle: item.Title,
				State:      protocol.HexTileInProgress,
				Bee:        bee,
			})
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
