package sidebar

import "slices"

// Dispatched says what a session row stands for besides itself: the sessions
// that were dispatched from it, wherever in the chain below it.
type Dispatched struct {
	// Count is how many there are, shown or not.
	Count int
	// Running and Waiting are how many of them work, and how many of those
	// wait for an answer of the user.
	Running int
	Waiting int
	// Folded is whether the user hid them.
	Folded bool
}

// DotToken is the colour of the dot that stands for all of them: the one that
// waits for the user first, then the one that works.
func (d Dispatched) DotToken() string { return dotToken(d.Running > 0, d.Waiting > 0) }

// dotToken is the colour of the dot of a session, empty when it has none.
func dotToken(running, waiting bool) string {
	switch {
	case waiting:
		return TokenAccentHoney
	case running:
		return TokenStatusSuccess
	default:
		return ""
	}
}

// topRows returns, for every session, the index of the row it belongs under:
// itself for a session that stands on its own, and the topmost session of its
// chain for a dispatched one, so the list never nests deeper than one level.
//
// A parent that is not in the list, as one that was deleted or is in another
// project, leaves the session on its own. So does a circle: every session of
// one stands on its own, and what hangs from it goes under the one it reaches.
func topRows(sessions []Row) []int {
	index := make(map[string]int, len(sessions))
	for i, row := range sessions {
		index[row.ID] = i
	}
	tops := make([]int, len(sessions))
	for i := range sessions {
		at := i
		seen := map[int]bool{i: true}
		for {
			parent, ok := index[sessions[at].ParentID]
			if !ok {
				break
			}
			at = parent
			if seen[at] {
				break
			}
			seen[at] = true
		}
		tops[i] = at
	}
	return tops
}

// arrangedSessions returns the session rows as the list shows them: every
// dispatched session right below the one it belongs under, both in the order
// the sessions came in. A folded session hides the ones below it, except the
// selected one: what is on screen always has its row.
func (c *Controller) arrangedSessions() []Row {
	below := make(map[int][]int)
	for i, top := range c.tops {
		if top != i {
			below[top] = append(below[top], i)
		}
	}
	selected := c.selection[c.mode]
	out := make([]Row, 0, len(c.sessions))
	for i, row := range c.sessions {
		if c.tops[i] != i {
			continue
		}
		children := below[i]
		row.Dispatched = Dispatched{Count: len(children), Folded: len(children) > 0 && c.folded[row.ID]}
		var shown []Row
		for _, at := range children {
			child := c.sessions[at]
			if child.Running {
				row.Dispatched.Running++
			}
			if child.Waiting {
				row.Dispatched.Waiting++
			}
			if row.Dispatched.Folded && child.ID != selected {
				// Nobody sees the badge of a hidden row, so its count goes to
				// the row that hides it.
				row.Unread += child.Unread
				continue
			}
			child.Nested = true
			shown = append(shown, child)
		}
		if len(shown) > 0 {
			shown[len(shown)-1].LastNested = true
		}
		out = append(append(out, row), shown...)
	}
	return out
}

// SetFolded hides or shows the sessions dispatched from a session. The choice
// stays when the sessions are loaded again.
func (c *Controller) SetFolded(id string, folded bool) {
	if folded {
		c.folded[id] = true
		return
	}
	delete(c.folded, id)
}

// DispatchedFrom returns the session another one was dispatched from. It
// reports false for a session the list shows on its own.
func (c *Controller) DispatchedFrom(id string) (Row, bool) {
	at := slices.IndexFunc(c.sessions, func(row Row) bool { return row.ID == id })
	if at < 0 || c.tops[at] == at {
		return Row{}, false
	}
	from := slices.IndexFunc(c.sessions, func(row Row) bool { return row.ID == c.sessions[at].ParentID })
	return c.sessions[from], true
}
