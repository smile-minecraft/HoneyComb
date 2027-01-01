package studio

import (
	"strconv"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/automation"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// hexTileBox is the box of one tile around its center: a hexagon of radius r
// stands sqrt(3)*r wide and 2*r tall.
func hexTileBox(center stage.Point, radius float64) automation.Rect {
	width := radius * 1.7320508075688772
	return automation.Rect{X: center.X - width/2, Y: center.Y - radius, W: width, H: 2 * radius}
}

// CanvasNodes returns the read-only node dump of the canvas the stage shows: the
// tiles of the Hex Map, or the columns, cards and actions of the Task Board.
//
// A canvas paints, so no element of the window stands for what it shows and the
// accessibility tree of the window is empty over it. This is what a driver that
// cannot look at the window reads instead: what the canvas puts down, what it
// says and where. Nothing here is an element and nothing here acts on the window:
// a driver reads the dump to know what the window shows, and drives the window by
// the elements around the canvas.
func (m *Model) CanvasNodes() automation.Dump {
	controller := m.shell.Stage()
	dump := automation.Dump{}
	switch controller.View() {
	case stage.ViewHexMap:
		dump[automation.CanvasHexMap] = hexMapNodes(controller.HexMap())
	case stage.ViewKanban:
		dump[automation.CanvasTaskBoard] = taskBoardNodes(controller.Kanban())
	}
	return dump
}

// hexMapNodes is the dump of the hex map: one tile per work item of the plan,
// with the state the lens paints and the WorkBee that stands on it, if any.
func hexMapNodes(hexMap *stage.HexMapView) []automation.ReadOnlyNode {
	if hexMap == nil {
		return nil
	}
	selection := hexMap.Selection()
	radius := hexMap.Layout().Radius
	nodes := make([]automation.ReadOnlyNode, 0)
	hexMap.Rooms(func(center stage.Point, tile protocol.HexTile) bool {
		node := automation.ReadOnlyNode{
			Canvas:   automation.CanvasHexMap,
			ID:       tile.WorkID,
			Kind:     automation.KindTile,
			Label:    tile.ShortTitle,
			Value:    string(tile.State),
			Selected: selection.WorkID != "" && selection.WorkID == tile.WorkID,
			Bounds:   hexTileBox(center, radius),
		}
		if tile.Bee != nil && tile.Bee.Name != "" {
			node.Label = tile.ShortTitle + " - " + tile.Bee.Name
		}
		nodes = append(nodes, node)
		return true
	})
	return nodes
}

// taskBoardNodes is the dump of the task board: the columns in the order they
// stand on the canvas, the cards of each, and the actions a card offers while it
// is open.
func taskBoardNodes(kanban *stage.KanbanView) []automation.ReadOnlyNode {
	if kanban == nil {
		return nil
	}
	nodes := make([]automation.ReadOnlyNode, 0)
	for _, column := range kanban.Columns() {
		id := string(column.Status)
		nodes = append(nodes, automation.ReadOnlyNode{
			Canvas: automation.CanvasTaskBoard,
			ID:     id,
			Kind:   automation.KindColumn,
			Label:  column.Title,
			Value:  strconv.Itoa(column.Count),
			Bounds: stageBox(column.Rect),
		})
		for _, card := range column.Cards {
			nodes = append(nodes, automation.ReadOnlyNode{
				Canvas:   automation.CanvasTaskBoard,
				ID:       card.Item.ID,
				Parent:   id,
				Kind:     automation.KindCard,
				Label:    card.Item.Title,
				Value:    string(card.Item.Status),
				Selected: card.Expanded,
				Bounds:   stageBox(card.Rect),
			})
			for _, action := range card.Actions {
				nodes = append(nodes, automation.ReadOnlyNode{
					Canvas: automation.CanvasTaskBoard,
					ID:     card.Item.ID + "." + string(action.Action),
					Parent: card.Item.ID,
					Kind:   automation.KindAction,
					Label:  action.Label,
					Bounds: stageBox(action.Rect),
				})
			}
		}
	}
	return nodes
}

// stageBox is a box the stage controller resolved, as the dump writes it.
func stageBox(r stage.Rect) automation.Rect {
	return automation.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}
}
