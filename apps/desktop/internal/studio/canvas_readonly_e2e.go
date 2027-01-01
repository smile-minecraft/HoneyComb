//go:build e2e

package studio

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/automation"
)

// canvasReadOnlyNodes puts the read-only dump of the canvas on screen in the
// window's element tree, inside the canvas and laid out as nothing at all: a
// canvas paints, so a window whose element tree is read stops at the canvas and
// sees neither the tiles of the Hex Map nor the columns and cards of the Task
// Board.
//
// Every node is read-only. It has the role and the label of what the canvas
// paints and nothing to act on, so a driver that reads the window finds what the
// window shows and still drives it through the elements around the canvas.
//
// Only a build carrying the e2e tag puts these nodes in the tree; the app anyone
// runs carries none of them (canvas_readonly_dev.go).
func (m *Model) canvasReadOnlyNodes(canvas ui.Element) {
	canvases := []string{automation.CanvasHexMap, automation.CanvasTaskBoard}
	ui.DynamicOn(func() uint64 { return m.rev.Get() }, func(uint64) {
		dump := m.CanvasNodes()
		for _, name := range canvases {
			for _, node := range dump.Nodes(name) {
				ui.Row().Role(ui.RoleListItem).Label(canvasNodeLabel(node)).Style(
					s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(0), s.Height(0), s.Overflow(s.Clip),
				)
			}
		}
	})
}

// canvasNodeLabel is what a driver reads of one node of a canvas: what it is,
// what it says, and the state it shows.
func canvasNodeLabel(node automation.ReadOnlyNode) string {
	switch node.Kind {
	case automation.KindTile:
		label := "Hex Map tile: " + node.Label
		if node.Value != "" {
			label += ", " + node.Value
		}
		return label
	case automation.KindColumn:
		label := "Task Board column: " + node.Label
		if node.Value != "" {
			label += ", " + node.Value
		}
		return label
	case automation.KindCard:
		label := "Task Board card: " + node.Label
		if node.Value != "" {
			label += ", " + node.Value
		}
		return label
	default:
		return "Task Board action: " + node.Label
	}
}
