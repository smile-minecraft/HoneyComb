package automation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// The canvases Studio paints, as the dump names them: the hex map of a plan
// and the five-column task board.
const (
	// CanvasHexMap is the WorkBee hexagonal work map.
	CanvasHexMap = "hex-map"
	// CanvasTaskBoard is the task board of the open project.
	CanvasTaskBoard = "task-board"
)

// The kinds of node a canvas dump has. A canvas paints, so nothing in it takes
// input: every node is read-only, and a driver reads it rather than acts on it.
const (
	// KindTile is one tile of the hex map.
	KindTile = "tile"
	// KindColumn is one column of the task board.
	KindColumn = "column"
	// KindCard is one card of a column.
	KindCard = "card"
	// KindAction is an action a card offers while it is open.
	KindAction = "action"
)

// Rect is a node's box, in the coordinates of the canvas that painted it.
type Rect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// ReadOnlyNode is one node of a painted canvas: what it is, what it says, and
// where the canvas put it. It carries no id of an element and no action a
// driver could take on it, because a canvas has neither: it is a description
// of paint, for a driver that reads the window instead of looking at it.
type ReadOnlyNode struct {
	// Canvas is the canvas the node belongs to.
	Canvas string `json:"canvas"`
	// ID identifies the node inside its canvas: a work id for a tile or a
	// card, the column's status for a column, and a work id and an action
	// name for an action.
	ID string `json:"id,omitempty"`
	// Parent is the ID of the node this one sits in, or "" at the top.
	Parent string `json:"parent,omitempty"`
	// Kind is what the node is: KindTile, KindColumn, KindCard or KindAction.
	Kind string `json:"kind"`
	// Label is what the node says, as the canvas paints it.
	Label string `json:"label,omitempty"`
	// Value is the state the node shows, such as a tile's state or the count
	// of a column.
	Value string `json:"value,omitempty"`
	// Selected is set on the node the window has selected.
	Selected bool `json:"selected,omitempty"`
	// Bounds is the node's box in the canvas.
	Bounds Rect `json:"bounds"`
}

// Dump is what the canvases show, by canvas name: the read-only nodes of the
// hex map and of the task board, in the order the canvas lays them out.
type Dump map[string][]ReadOnlyNode

// Nodes returns the nodes of one canvas, or none while the canvas is not on
// screen.
func (d Dump) Nodes(canvas string) []ReadOnlyNode { return d[canvas] }

// Len counts every node of every canvas.
func (d Dump) Len() int {
	total := 0
	for _, nodes := range d {
		total += len(nodes)
	}
	return total
}

// Find returns the node of a canvas by its ID.
func (d Dump) Find(canvas, id string) (ReadOnlyNode, bool) {
	for _, node := range d[canvas] {
		if node.ID == id {
			return node, true
		}
	}
	return ReadOnlyNode{}, false
}

// MarshalJSON writes the dump with the canvases in a stable order, so the same
// window always yields the same bytes and a driver can compare two of them.
func (d Dump) MarshalJSON() ([]byte, error) {
	canvases := make([]string, 0, len(d))
	for canvas := range d {
		canvases = append(canvases, canvas)
	}
	sort.Strings(canvases)
	type ordered struct {
		Canvas string         `json:"canvas"`
		Nodes  []ReadOnlyNode `json:"nodes"`
	}
	list := make([]ordered, 0, len(canvases))
	for _, canvas := range canvases {
		nodes := d[canvas]
		if nodes == nil {
			nodes = []ReadOnlyNode{}
		}
		list = append(list, ordered{Canvas: canvas, Nodes: nodes})
	}
	return json.Marshal(list)
}

// JSON is the dump as the JSON a driver reads.
func (d Dump) JSON() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(d); err != nil {
		return nil, fmt.Errorf("automation: encode canvas dump: %w", err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
