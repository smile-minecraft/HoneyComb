package studio

import (
	"context"
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The New task form of the work board is one row under the stage header: a
// title field and the two controls that write the task or leave the form.
const (
	taskComposerWidth  = 420
	taskComposerHeight = 56
	taskComposerPad    = 12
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
	canvas := m.stageCanvasBounds()
	width := math.Min(taskComposerWidth, canvas.Width-2*overlayMargin)
	if width <= 0 {
		return stage.Rect{}, false
	}
	return stage.Rect{
		X:      canvas.X + overlayMargin,
		Y:      canvas.Y + overlayMargin + float64(stage.HeaderHeight),
		Width:  width,
		Height: taskComposerHeight,
	}, true
}

// taskComposerView draws the New task form: one title field and the two
// controls that create the task or leave the form.
func (m *Model) taskComposerView() {
	rect, placed := m.taskComposerRect()
	if !placed {
		return
	}
	ui.Row().Label("New task form").Style(
		s.Position(s.Absolute), s.Left(float32(rect.X)), s.Top(float32(rect.Y)),
		s.Width(float32(rect.Width)), s.Height(float32(rect.Height)),
		s.Padding(taskComposerPad), s.Gap(inspectorGap), s.Align(s.Center), s.Radius(cornerPanel), s.Overflow(s.Clip),
		s.Background(m.tok("bgElevated")), s.BorderWidth(1), s.BorderColor(m.tok("borderDefault")),
		m.panelShadow(),
	).Children(func() {
		ui.TextInput(m.taskDraft).Placeholder(m.tDyn("Task title")).OnSubmit(m.createTask).
			Label("Task title").Style(s.Grow(1), s.MinWidth(0))
		m.textButtonDyn(m.tDyn("Add task"), never, m.createTask).Label("Add task")
		m.textButtonDyn(m.tDyn("Cancel"), never, m.closeTaskComposer).Label("Cancel the new task")
	})
}

// createTask writes the task the New task form holds. A live window asks the
// daemon for it and reads the read models again, so the new card lands in the
// Open column of the board and on the hex map at once. A demo window has no
// daemon to write to and adds the item to its own board.
func (m *Model) createTask() {
	title := strings.TrimSpace(m.taskDraft.Peek())
	if title == "" {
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
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		if _, err := link.CreateWork(ctx, project, title, string(protocol.PriorityNormal)); err != nil {
			return func() {
				m.taskSaving = false
				m.status.Set(sentence(err))
			}
		}
		snap, err := link.Load(ctx)
		return func() {
			m.taskSaving = false
			if err != nil {
				m.status.Set(sentence(err))
				return
			}
			if err := m.applySnapshot(snap); err != nil {
				m.status.Set(err.Error())
				return
			}
			m.taskDraft.Set("")
			m.taskComposerOpen.Set(false)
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
		ctx, cancel := context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
		defer cancel()
		if err := link.UpdateWorkStatus(ctx, workID, version, string(status)); err != nil {
			return func() {
				m.taskSaving = false
				m.status.Set(sentence(err))
			}
		}
		snap, err := link.Load(ctx)
		return func() {
			m.taskSaving = false
			if err != nil {
				m.status.Set(sentence(err))
				return
			}
			if err := m.applySnapshot(snap); err != nil {
				m.status.Set(err.Error())
				return
			}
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
