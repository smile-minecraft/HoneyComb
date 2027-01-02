package studio

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	studioboard "github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio/board"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The New task form of the work board sits under the stage header: title,
// optional description, priority selector, and submit/cancel controls.
const (
	taskComposerWidth  = studioboard.ComposerWidth
	taskComposerHeight = studioboard.ComposerHeight
	taskComposerPad    = studioboard.ComposerPad
)

// taskBoardState keeps per-Model task creation, editing, and cancellation UI
// state without altering struct Model.
type taskBoardState struct {
	description     *ui.Signal[string]
	priority        *ui.Signal[string]
	editingWorkID   *ui.Signal[string]
	editTitle       *ui.Signal[string]
	editDescription *ui.Signal[string]
	editPriority    *ui.Signal[string]
	editVersion     int
	cancelAsking    *ui.Signal[bool]
	cancelWorkID    *ui.Signal[string]
	cancelWorkTitle *ui.Signal[string]
}

var (
	taskBoardStateMu    sync.Mutex
	taskBoardStateStore = map[*Model]*taskBoardState{}
)

func (m *Model) taskBoardExtras() *taskBoardState {
	taskBoardStateMu.Lock()
	defer taskBoardStateMu.Unlock()
	st, ok := taskBoardStateStore[m]
	if !ok {
		st = &taskBoardState{
			description:     ui.NewSignal(""),
			priority:        ui.NewSignal(string(protocol.PriorityNormal)),
			editingWorkID:   ui.NewSignal(""),
			editTitle:       ui.NewSignal(""),
			editDescription: ui.NewSignal(""),
			editPriority:    ui.NewSignal(string(protocol.PriorityNormal)),
			cancelAsking:    ui.NewSignal(false),
			cancelWorkID:    ui.NewSignal(""),
			cancelWorkTitle: ui.NewSignal(""),
		}
		taskBoardStateStore[m] = st
	}
	return st
}

// newTaskButton is the board's New task control in the stage header. It opens
// the form that creates one task through work.create, so the board writes the
// work items of the daemon and is not a read-only view of them.
func (m *Model) newTaskButton() {
	ui.Show(func() bool {
		return m.read().Stage().View() == stage.ViewKanban
	}, func() {
		m.textButtonDyn(m.tDyn("New task"), func() bool { return m.taskComposerOpen.Get() }, m.toggleTaskComposer).
			Label("New task")
	})
}

// toggleTaskComposer opens the New task form of the board, or closes the one
// that is already open. An empty form is what it opens with, so a title typed
// for a task that was never created does not leak into the next one.
func (m *Model) toggleTaskComposer() {
	if m.taskComposerOpen.Peek() {
		m.closeTaskComposer()
		return
	}
	extras := m.taskBoardExtras()
	m.taskDraft.Set("")
	extras.description.Set("")
	extras.priority.Set(string(protocol.PriorityNormal))
	m.taskComposerOpen.Set(true)
	m.refresh()
}

// closeTaskComposer closes the New task form and drops the fields it held.
func (m *Model) closeTaskComposer() {
	extras := m.taskBoardExtras()
	if !m.taskComposerOpen.Peek() && m.taskDraft.Peek() == "" && extras.description.Peek() == "" {
		return
	}
	m.taskDraft.Set("")
	extras.description.Set("")
	extras.priority.Set(string(protocol.PriorityNormal))
	m.taskComposerOpen.Set(false)
	m.refresh()
}

// taskComposerRect places the New task form under the stage header, inside the
// stage canvas, so the field and the controls of the form stay clickable on any
// font metric. Like the Inspector, the form belongs to the work board: another
// stage view has none and keeps its presses and its Escape key.
func (m *Model) taskComposerRect() (stage.Rect, bool) {
	if !m.taskComposerOpen.Peek() || m.shell.Stage().View() != stage.ViewKanban {
		return stage.Rect{}, false
	}
	return studioboard.ComposerRect(m.stageCanvasBounds(), overlayMargin)
}

// taskComposerView draws the New task form: title, optional description,
// priority selector, and the controls that create the task or leave the form.
func (m *Model) taskComposerView() {
	rect, placed := m.taskComposerRect()
	if !placed {
		return
	}
	extras := m.taskBoardExtras()
	studioboard.ComposerView(m.uiTheme(), studioboard.ComposerProps{
		Rect:                   rect,
		Draft:                  m.taskDraft,
		Description:            extras.description,
		Priority:               extras.priority,
		Placeholder:            m.tDyn("Task title"),
		DescriptionPlaceholder: m.tDyn("Description (optional)"),
		PriorityLabel:          func(p protocol.Priority) string { return m.t(studioboard.PriorityTitle(p)) },
		AddLabel:               m.tDyn("Add task"),
		CancelLabel:            m.tDyn("Cancel"),
		OnSubmit:               m.createTask,
		OnCancel:               m.closeTaskComposer,
	})
}

// createTask writes the task the New task form holds. A live window asks the
// daemon for it and reads the read models again, so the new card lands in the
// Open column of the board and on the hex map at once. A demo window has no
// daemon to write to and adds the item to its own board.
func (m *Model) createTask() {
	title, ok := studioboard.ValidateTitle(m.taskDraft.Peek())
	if !ok {
		m.status.Set(m.t("Enter a task title."))
		return
	}
	extras := m.taskBoardExtras()
	description := strings.TrimSpace(extras.description.Peek())
	priority := studioboard.NormalizePriority(extras.priority.Peek())
	if m.mode == ModeStandalone {
		m.status.Set(errNoDaemon.Error())
		return
	}
	if m.mode != ModeLive {
		m.createDemoTask(title, description, priority)
		return
	}
	link := m.live.link
	project := m.shell.Rail().ActiveProjectID()
	if link == nil || project == "" || m.taskSaving {
		return
	}
	m.taskSaving = true
	m.async(func() func() {
		createCtx, cancelCreate := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancelCreate()
		created, err := link.CreateWorkWithDetails(createCtx, daemonlink.WorkCreateInput{
			ProjectID: project,
			Title:     title,
			Objective: description,
			Priority:  string(priority),
		})
		if err != nil {
			return func() {
				m.taskSaving = false
				m.status.Set(sentence(err))
			}
		}
		return func() {
			// work.create has already persisted the card on the daemon: confirm
			// the write locally, clear the draft, and close the composer right
			// away so a slow or timed-out follow-up refresh never lets the user
			// resubmit and create duplicate cards.
			m.taskSaving = false
			m.commitCreatedWork(created, project, title, description, string(priority))
			m.taskDraft.Set("")
			extras.description.Set("")
			extras.priority.Set(string(protocol.PriorityNormal))
			m.taskComposerOpen.Set(false)
			m.status.Set("")
			m.refresh()
			m.refreshWorkSectionAsync(link)
		}
	})
}

// commitCreatedWork upserts a newly created daemon work item into the local
// snapshot and immediately updates the board and hex map.
func (m *Model) commitCreatedWork(created daemonlink.Work, project, title, description, priority string) {
	if strings.TrimSpace(created.ProjectID) == "" {
		created.ProjectID = project
	}
	if strings.TrimSpace(created.Title) == "" {
		created.Title = title
	}
	if strings.TrimSpace(created.Objective) == "" && description != "" {
		created.Objective = description
	}
	if strings.TrimSpace(created.Kind) == "" {
		created.Kind = string(protocol.WorkKindTask)
	}
	if strings.TrimSpace(created.Status) == "" {
		created.Status = string(protocol.WorkStatusOpen)
	}
	if strings.TrimSpace(created.Priority) == "" {
		if priority != "" {
			created.Priority = priority
		} else {
			created.Priority = string(protocol.PriorityNormal)
		}
	}
	m.live.mu.Lock()
	work := slices.Clone(m.live.snapshot.Work)
	replaced := false
	if created.WorkID != "" {
		for i := range work {
			if work[i].WorkID == created.WorkID {
				work[i] = created
				replaced = true
				break
			}
		}
	}
	if !replaced {
		work = append(work, created)
	}
	m.live.snapshot.Work = work
	m.live.mu.Unlock()
	m.applyProjectData()
}

// refreshWorkSectionAsync reconciles only the work section from the daemon
// using its own timeout budget. A timeout or failure leaves any locally
// confirmed writes intact.
func (m *Model) refreshWorkSectionAsync(link *daemonlink.Link) {
	if link == nil {
		return
	}
	m.async(func() func() {
		refreshCtx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		snap, err := link.Refresh(refreshCtx, m.Snapshot(), daemonlink.SectionWork)
		if err != nil {
			return nil
		}
		return func() {
			m.live.mu.Lock()
			m.live.snapshot.Work = slices.Clone(snap.Work)
			m.live.mu.Unlock()
			m.applyProjectData()
			m.refresh()
		}
	})
}

// createDemoTask adds one task to the board of the demo workspace, which has no
// daemon to write to.
func (m *Model) createDemoTask(title, description string, priority protocol.Priority) {
	extras := m.taskBoardExtras()
	items := m.shell.Stage().Kanban().Items()
	now := m.now()
	item := protocol.WorkItem{
		ID: demoTaskID(items), ProjectID: demoProjectID, Kind: protocol.WorkKindTask,
		WorkType: protocol.WorkTypeFeature, Title: title, Objective: description,
		Status: protocol.WorkStatusOpen, Priority: studioboard.NormalizePriority(string(priority)),
		Risk: protocol.RiskMedium, CreatedAt: now, UpdatedAt: now,
	}
	m.shell.ApplyWorkItems(append(items, item))
	m.taskDraft.Set("")
	extras.description.Set("")
	extras.priority.Set(string(protocol.PriorityNormal))
	m.taskComposerOpen.Set(false)
	m.refresh()
}

// demoTaskID names a new task of the demo board so it never takes the id of a
// task the board already carries.
func demoTaskID(items []protocol.WorkItem) string {
	for n := len(items) + 1; ; n++ {
		id := "demo-task-" + strconv.Itoa(n)
		taken := false
		for _, item := range items {
			if item.ID == id {
				taken = true
				break
			}
		}
		if !taken {
			return id
		}
	}
}

// beginEditTask opens the inline edit form for one inspected work item.
func (m *Model) beginEditTask(item protocol.WorkItem) {
	extras := m.taskBoardExtras()
	extras.editTitle.Set(item.Title)
	extras.editDescription.Set(item.Objective)
	extras.editPriority.Set(string(studioboard.NormalizePriority(string(item.Priority))))
	extras.editVersion = 0
	for _, work := range m.Snapshot().Work {
		if work.WorkID == item.ID {
			extras.editVersion = work.Version
			break
		}
	}
	extras.editingWorkID.Set(item.ID)
	m.refresh()
}

// cancelEditTask closes the inline edit form without saving.
func (m *Model) cancelEditTask() {
	extras := m.taskBoardExtras()
	if extras.editingWorkID.Peek() == "" {
		return
	}
	extras.editVersion = 0
	extras.editingWorkID.Set("")
	m.refresh()
}

// saveTaskEdit persists edited title, description, and priority via work.update.
func (m *Model) saveTaskEdit(workID string) {
	workID = strings.TrimSpace(workID)
	if workID == "" {
		return
	}
	extras := m.taskBoardExtras()
	title, ok := studioboard.ValidateTitle(extras.editTitle.Peek())
	if !ok {
		m.status.Set(m.t("Enter a task title."))
		return
	}
	description := strings.TrimSpace(extras.editDescription.Peek())
	priority := studioboard.NormalizePriority(extras.editPriority.Peek())
	if m.mode == ModeStandalone {
		m.status.Set(errNoDaemon.Error())
		return
	}
	if m.mode != ModeLive {
		m.saveDemoTaskEdit(workID, title, description, priority)
		return
	}
	link := m.live.link
	if link == nil || m.taskSaving {
		return
	}
	version, known := extras.editVersion, false
	for _, work := range m.Snapshot().Work {
		if work.WorkID == workID {
			if version == 0 {
				version = work.Version
			}
			known = true
			break
		}
	}
	if !known {
		m.status.Set(m.t("That task is no longer on the board."))
		return
	}
	m.taskSaving = true
	priorityStr := string(priority)
	m.async(func() func() {
		updateCtx, cancelUpdate := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancelUpdate()
		updated, err := link.UpdateWork(updateCtx, daemonlink.WorkUpdateInput{
			WorkID:          workID,
			ExpectedVersion: version,
			Title:           &title,
			Objective:       &description,
			Priority:        &priorityStr,
		})
		if err != nil {
			return func() {
				m.taskSaving = false
				m.status.Set(sentence(err))
			}
		}
		return func() {
			m.taskSaving = false
			m.live.mu.Lock()
			works := slices.Clone(m.live.snapshot.Work)
			for i := range works {
				if works[i].WorkID == workID {
					if updated.WorkID != "" {
						works[i] = updated
					} else {
						works[i].Title = title
						works[i].Objective = description
						works[i].Priority = priorityStr
						works[i].Version++
					}
					break
				}
			}
			m.live.snapshot.Work = works
			m.live.mu.Unlock()
			extras.editingWorkID.Set("")
			m.status.Set("")
			m.applyProjectData()
			m.refresh()
			m.refreshWorkSectionAsync(link)
		}
	})
}

func (m *Model) saveDemoTaskEdit(workID, title, description string, priority protocol.Priority) {
	items := m.shell.Stage().Kanban().Items()
	changed := false
	for i := range items {
		if items[i].ID == workID {
			items[i].Title = title
			items[i].Objective = description
			items[i].Priority = priority
			items[i].UpdatedAt = m.now()
			changed = true
			break
		}
	}
	if changed {
		m.shell.ApplyWorkItems(items)
	}
	m.taskBoardExtras().editingWorkID.Set("")
	m.refresh()
}

// askCancelTask opens the confirmation dialog for cancelling a task.
func (m *Model) askCancelTask(item protocol.WorkItem) {
	extras := m.taskBoardExtras()
	extras.cancelWorkID.Set(item.ID)
	extras.cancelWorkTitle.Set(item.Title)
	extras.cancelAsking.Set(true)
}

// taskCancelDialogView renders the confirmation dialog for cancelling a task.
func (m *Model) taskCancelDialogView() {
	extras := m.taskBoardExtras()
	ui.AlertDialog(extras.cancelAsking, func() string {
		return m.tf("Cancel \"%s\"?", extras.cancelWorkTitle.Get())
	}, func() string {
		return m.t("This marks the task as cancelled on the board.")
	},
		ui.AlertButton{Label: "Keep task"},
		ui.AlertButton{Label: "Cancel task", Destructive: true, OnClick: func() {
			workID := extras.cancelWorkID.Peek()
			extras.editingWorkID.Set("")
			m.setTaskStatus(workID, protocol.WorkStatusCancelled)
		}})
}

// startSessionForTask opens a new conversation thread seeded with the task's
// title and description.
func (m *Model) startSessionForTask(item protocol.WorkItem) {
	if m.mode == ModeStandalone {
		m.status.Set(errNoDaemon.Error())
		return
	}
	prompt := formatTaskSessionPrompt(item)
	m.clearInspector()
	if m.mode != ModeLive {
		m.act(func() error {
			if err := m.startNewSession(); err != nil {
				return err
			}
			m.setComposerDraft(prompt)
			return nil
		})
		return
	}
	if m.live.link == nil {
		m.status.Set(m.t(errNoDaemon.Error()))
		return
	}
	m.act(func() error {
		return m.startNewSession()
	})
	m.createSessionWith(prompt, nil)
}

// formatTaskSessionPrompt builds the first message for a session started from
// a Kanban task card.
func formatTaskSessionPrompt(item protocol.WorkItem) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(item.Title))
	if obj := strings.TrimSpace(item.Objective); obj != "" {
		b.WriteString("\n\n")
		b.WriteString(obj)
	}
	if len(item.Acceptance) > 0 {
		b.WriteString("\n\nAcceptance criteria:\n")
		for _, c := range item.Acceptance {
			if trimmed := strings.TrimSpace(c); trimmed != "" {
				b.WriteString("- ")
				b.WriteString(trimmed)
				b.WriteString("\n")
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// setTaskStatus moves one task to another status. A live window writes the
// change back through work.update with the version it last read, so a task
// another writer changed in the meantime is refused instead of overwritten, and
// shows the board the daemon answers with. A demo window moves the card of its
// own board.
func (m *Model) setTaskStatus(workID string, status protocol.WorkStatus) {
	workID = strings.TrimSpace(workID)
	if workID == "" {
		return
	}
	if m.mode == ModeStandalone {
		m.status.Set(errNoDaemon.Error())
		return
	}
	if m.mode != ModeLive {
		m.setDemoTaskStatus(workID, status)
		return
	}
	link := m.live.link
	if link == nil || m.taskSaving {
		return
	}
	version, known := 0, false
	for _, work := range m.Snapshot().Work {
		if work.WorkID == workID {
			version, known = work.Version, true
			break
		}
	}
	if !known {
		m.status.Set(m.t("That task is no longer on the board."))
		return
	}
	m.taskSaving = true
	m.async(func() func() {
		updateCtx, cancelUpdate := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancelUpdate()
		if err := link.UpdateWorkStatus(updateCtx, workID, version, string(status)); err != nil {
			return func() {
				m.taskSaving = false
				m.status.Set(sentence(err))
			}
		}
		refreshCtx, cancelRefresh := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancelRefresh()
		snap, err := link.Refresh(refreshCtx, m.Snapshot(), daemonlink.SectionWork)
		return func() {
			m.taskSaving = false
			if err != nil {
				m.status.Set(sentence(err))
				return
			}
			m.live.mu.Lock()
			m.live.snapshot.Work = slices.Clone(snap.Work)
			m.live.mu.Unlock()
			if extras := m.taskBoardExtras(); extras.editingWorkID.Peek() == workID {
				for _, work := range snap.Work {
					if work.WorkID == workID {
						extras.editVersion = work.Version
						break
					}
				}
			}
			m.applyProjectData()
			m.refresh()
		}
	})
}

// setDemoTaskStatus moves one card of the demo board to another status.
func (m *Model) setDemoTaskStatus(workID string, status protocol.WorkStatus) {
	items := m.shell.Stage().Kanban().Items()
	moved := false
	for i := range items {
		if items[i].ID == workID && items[i].Status != status {
			items[i].Status = status
			moved = true
		}
	}
	if !moved {
		return
	}
	m.shell.ApplyWorkItems(items)
	m.refresh()
}
