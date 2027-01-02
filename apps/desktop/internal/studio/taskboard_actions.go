package studio

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	studioboard "github.com/smile-minecraft/HoneyComb/apps/desktop/internal/studio/board"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The New task form of the work board is one row under the stage header: a
// title field and the two controls that write the task or leave the form.
const (
	taskComposerWidth  = studioboard.ComposerWidth
	taskComposerHeight = studioboard.ComposerHeight
	taskComposerPad    = studioboard.ComposerPad
)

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
	m.taskDraft.Set("")
	m.taskComposerOpen.Set(true)
	m.refresh()
}

// closeTaskComposer closes the New task form and drops the title it held.
func (m *Model) closeTaskComposer() {
	if !m.taskComposerOpen.Peek() && m.taskDraft.Peek() == "" {
		return
	}
	m.taskDraft.Set("")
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

// taskComposerView draws the New task form: one title field and the two
// controls that create the task or leave the form.
func (m *Model) taskComposerView() {
	rect, placed := m.taskComposerRect()
	if !placed {
		return
	}
	studioboard.ComposerView(m.uiTheme(), studioboard.ComposerProps{
		Rect:        rect,
		Draft:       m.taskDraft,
		Placeholder: m.tDyn("Task title"),
		AddLabel:    m.tDyn("Add task"),
		CancelLabel: m.tDyn("Cancel"),
		OnSubmit:    m.createTask,
		OnCancel:    m.closeTaskComposer,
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
	if m.mode == ModeStandalone {
		m.status.Set(errNoDaemon.Error())
		return
	}
	if m.mode != ModeLive {
		m.createDemoTask(title)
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
		created, err := link.CreateWork(createCtx, project, title, string(protocol.PriorityNormal))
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
			m.commitCreatedWork(created, project, title)
			m.taskDraft.Set("")
			m.taskComposerOpen.Set(false)
			m.status.Set("")
			m.refresh()
			m.refreshWorkSectionAsync(link)
		}
	})
}

// commitCreatedWork upserts a newly created daemon work item into the local
// snapshot and immediately updates the board and hex map.
func (m *Model) commitCreatedWork(created daemonlink.Work, project, title string) {
	if strings.TrimSpace(created.ProjectID) == "" {
		created.ProjectID = project
	}
	if strings.TrimSpace(created.Title) == "" {
		created.Title = title
	}
	if strings.TrimSpace(created.Kind) == "" {
		created.Kind = string(protocol.WorkKindTask)
	}
	if strings.TrimSpace(created.Status) == "" {
		created.Status = string(protocol.WorkStatusOpen)
	}
	if strings.TrimSpace(created.Priority) == "" {
		created.Priority = string(protocol.PriorityNormal)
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
func (m *Model) createDemoTask(title string) {
	items := m.shell.Stage().Kanban().Items()
	now := m.now()
	item := protocol.WorkItem{
		ID: demoTaskID(items), ProjectID: demoProjectID, Kind: protocol.WorkKindTask,
		WorkType: protocol.WorkTypeFeature, Title: title, Status: protocol.WorkStatusOpen,
		Priority: protocol.PriorityNormal, Risk: protocol.RiskMedium, CreatedAt: now, UpdatedAt: now,
	}
	m.shell.ApplyWorkItems(append(items, item))
	m.taskDraft.Set("")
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
