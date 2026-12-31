package studio

import (
	"fmt"
	"slices"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/sidebar"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
)

// Geometry of the sessions shown below the one they were dispatched from.
const (
	// threadLineX is where the line runs: the middle of the icon above it.
	threadLineX = sidebarInset + 8
	// threadLineWidth ends the line one gap before the icon of the row, which
	// puts that icon under the title above.
	threadLineWidth = 32
	// threadLineBend rounds the corner of the line.
	threadLineBend = 6
)

// sidebarStop is one row the arrow keys of the sidebar go through.
type sidebarStop struct {
	row sidebar.Row
	el  ui.Element
	// fold is the button that folds the sessions below the row, if it has any.
	fold *ui.Element
}

// focused reports whether the keyboard is on the row.
func (r sidebarStop) focused() bool {
	return r.el.Focused() || r.fold != nil && r.fold.Focused()
}

// dispatcherRow draws the row of a session that dispatched others: the row
// itself, and beside it the button that folds them.
func (m *Model) dispatcherRow(row sidebar.Row) {
	line := ui.Row().Style(
		s.Margin(1, 8), s.Align(s.Center), s.Padding(0, 8, 0, 0), s.Radius(cornerControl),
		s.Background(m.rowFill(row)), jellyRowMotion(),
	)
	m.hoverFill(line, cornerControl)
	m.sessionRowMenu(line, row)
	line.Children(func() {
		el := m.sidebarRowButton(row).Style(s.Grow(1), s.MinWidth(0), s.Padding(0, 4, 0, 10))
		insetRing(el)
		fold := m.foldButton(row)
		m.sidebarStops = append(m.sidebarStops, sidebarStop{row: row, el: el, fold: &fold})
	})
}

// foldButton shows or hides the sessions dispatched from a row. While they are
// hidden it says how many there are, and whether one works or waits.
func (m *Model) foldButton(row sidebar.Row) ui.Element {
	id, group := row.ID, row.Dispatched
	label := "Hide " + dispatchedSummary(group)
	icon := "chevron-down"
	if group.Folded {
		label, icon = "Show "+dispatchedSummary(group), "chevron-right"
	}
	button := asButton(ui.Row()).Label(label+" from "+row.Title).Tooltip(label).Expanded(!group.Folded).Style(
		s.MinWidth(24), s.Height(24), s.Padding(0, 5), s.Gap(5), s.Radius(cornerControl), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
	).OnClick(func() { m.foldDispatched(id, !group.Folded) })
	m.hoverFill(button, cornerControl)
	button.Children(func() {
		if group.Folded {
			if token := group.DotToken(); token != "" {
				m.statusDot(token)
			}
			ui.Text(strconv.Itoa(group.Count)).Style(m.metaText(), s.TextColor(m.tok("textSecondary")))
		}
		m.iconView(icon, 14, "textMuted")
	})
	return button
}

// dispatchedSummary words what a row stands for besides itself.
func dispatchedSummary(group sidebar.Dispatched) string {
	text := fmt.Sprintf("%d dispatched sessions", group.Count)
	if group.Count == 1 {
		text = "1 dispatched session"
	}
	if group.Waiting > 0 {
		text += fmt.Sprintf(", %d waiting for your answer", group.Waiting)
	}
	if working := group.Running - group.Waiting; working > 0 {
		text += fmt.Sprintf(", %d working", working)
	}
	return text
}

// sessionStateLabel words the dot of a session that runs.
func sessionStateLabel(row sidebar.Row) string {
	if row.Waiting {
		return row.Title + " is waiting for your answer"
	}
	return row.Title + " is working"
}

// statusDot is the small dot of something that runs.
func (m *Model) statusDot(token string) ui.Element {
	return ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true), s.Background(m.tok(token)))
}

// threadLine draws the line that ties a dispatched session to the row it came
// from. It goes on to the next one, or ends at the last.
func (m *Model) threadLine(row sidebar.Row) {
	var line ui.Element
	ui.Box().Ref(&line).Style(s.Width(threadLineWidth), s.Height(s.Fill), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		x, middle := r.X+threadLineX, r.Y+r.H/2
		var path ui.Path
		path.MoveTo(x, middle-threadLineBend).QuadTo(x, middle, x+threadLineBend, middle).LineTo(r.X+r.W, middle)
		// The parts of the line overlap where they meet, so its colour is mixed
		// with the ground first: a clear one would show darker there.
		pal := m.pal.Peek()
		ground := pal.Sidebar
		if row.Selected {
			ground = pal.Token(row.Background).Over(ground)
		}
		color := pal.Border.Over(ground)
		trunk := r.H
		if row.LastNested {
			trunk = r.H/2 - threadLineBend
		}
		p.Fill(ui.Rect{X: x - 0.5, Y: r.Y, W: 1, H: trunk}, color, 0)
		p.StrokePath(&path, 1, color)
	})
	ui.Effect(func() {
		m.pal.Get()
		line.Repaint()
	})
}

// dispatcher finds the row of a session that dispatched others.
func (m *Model) dispatcher(id string) (sidebar.Row, bool) {
	for _, section := range m.shell.Sidebar().Sections() {
		for _, row := range section.Rows {
			if row.ID == id && row.Dispatched.Count > 0 {
				return row, true
			}
		}
	}
	return sidebar.Row{}, false
}

// foldDispatched hides or shows the sessions dispatched from a session.
func (m *Model) foldDispatched(id string, folded bool) {
	m.shell.Sidebar().SetFolded(id, folded)
	m.refresh()
}

// sidebarKey moves the keyboard through the rows of the sidebar. Up and Down
// go from row to row and pass by the fold buttons, which Left and Right work:
// Left folds the sessions below a row, or goes up to the row they came from,
// and Right shows them, or goes down to the first.
func (m *Model) sidebarKey(k ui.KeyEvent) bool {
	stops := m.sidebarStops
	at := slices.IndexFunc(stops, sidebarStop.focused)
	if k.Mods != 0 || at < 0 {
		return false
	}
	row := stops[at].row
	group := row.Dispatched
	to := at
	switch k.Key {
	case ui.KeyDown:
		to = (at + 1) % len(stops)
	case ui.KeyUp:
		to = (at - 1 + len(stops)) % len(stops)
	case ui.KeyHome:
		to = 0
	case ui.KeyEnd:
		to = len(stops) - 1
	case ui.KeyLeft:
		switch {
		case row.Nested:
			for stops[to].row.Nested {
				to--
			}
		case group.Count > 0 && !group.Folded:
			m.foldDispatched(row.ID, true)
			return true
		default:
			return false
		}
	case ui.KeyRight:
		switch {
		case group.Folded:
			m.foldDispatched(row.ID, false)
			return true
		case group.Count > 0:
			to++
		default:
			return false
		}
	default:
		return false
	}
	stops[to].el.Focus(ui.FocusOptions{FocusVisible: true})
	return true
}

// dispatchedFromView names, before the title of a conversation, the one it was
// dispatched from. A click goes back to it.
func (m *Model) dispatchedFromView() {
	shell := m.read()
	if shell.Stage().View() != stage.ViewConversation {
		return
	}
	from, ok := shell.Sidebar().DispatchedFrom(shell.Sidebar().SelectedID())
	if !ok {
		return
	}
	button := asButton(ui.Row()).Label("Dispatched from "+from.Title).Tooltip(m.tf("Dispatched from %s", from.Title)).Style(
		s.Height(26), s.Padding(0, 6), s.Margin(0, -4, 0, -6), s.MinWidth(56), s.MaxWidth(220), s.Shrink(1),
		s.Radius(cornerControl), s.Align(s.Center), s.Cursor(s.CursorPointer),
	).OnClick(func() {
		m.act(func() error {
			_, err := m.shell.SelectChannel(from.ID)
			return err
		})
	})
	m.hoverFill(button, cornerControl)
	button.Children(func() {
		ui.Text(from.Title).Style(m.titleText(), s.FontWeight(s.Regular), s.MinWidth(0), s.Shrink(1), s.TextColor(m.tok("textSecondary")))
	})
	m.iconView("chevron-right", 14, "textMuted")
}

// dispatchedStay says that deleting a session leaves the ones it dispatched
// alone, or is empty when it dispatched none.
func (m *Model) dispatchedStay(id string) string {
	count := 0
	for _, session := range m.shell.Sessions() {
		if id != "" && session.ParentID == id && session.ID != id {
			count++
		}
	}
	switch count {
	case 0:
		return ""
	case 1:
		return "The session it dispatched stays."
	default:
		return fmt.Sprintf("The %d sessions it dispatched stay.", count)
	}
}
