package automation

import (
	"encoding/json"
	"strings"
	"testing"
)

func sampleDump() Dump {
	return Dump{
		CanvasTaskBoard: {
			{Canvas: CanvasTaskBoard, ID: string("in_progress"), Kind: KindColumn, Label: "In progress", Value: "2", Bounds: Rect{X: 400, Y: 0, W: 300, H: 600}},
			{Canvas: CanvasTaskBoard, ID: "work-1", Parent: "in_progress", Kind: KindCard, Label: "Fix the layout", Bounds: Rect{X: 408, Y: 40, W: 284, H: 72}},
		},
		CanvasHexMap: {
			{Canvas: CanvasHexMap, ID: "work-2", Kind: KindTile, Label: "Add the lens", Value: "in_progress", Selected: true, Bounds: Rect{X: 10, Y: 20, W: 64, H: 56}},
		},
	}
}

func TestDumpCountsAndFindsReadOnlyNodes(t *testing.T) {
	dump := sampleDump()
	if got := dump.Len(); got != 3 {
		t.Errorf("Dump.Len() = %d, want 3", got)
	}
	if got := len(dump.Nodes(CanvasHexMap)); got != 1 {
		t.Errorf("Nodes(hex-map) = %d, want 1", got)
	}
	if got := dump.Nodes("no-such-canvas"); got != nil {
		t.Errorf("Nodes of a canvas nothing painted = %v, want none", got)
	}
	tile, ok := dump.Find(CanvasHexMap, "work-2")
	if !ok {
		t.Fatal("the tile of the hex map is missing")
	}
	if tile.Kind != KindTile || !tile.Selected || tile.Value != "in_progress" {
		t.Errorf("tile = %+v, want a selected tile in progress", tile)
	}
	if _, ok := dump.Find(CanvasHexMap, "work-1"); ok {
		t.Error("Find read a task board card out of the hex map")
	}
	card, ok := dump.Find(CanvasTaskBoard, "work-1")
	if !ok {
		t.Fatal("the open card of the task board is missing")
	}
	if card.Parent != "in_progress" {
		t.Errorf("card parent = %q, want the column it sits in", card.Parent)
	}
}

// TestDumpJSONIsStable proves a driver can compare the dump of two frames: the
// same canvases always encode to the same bytes, whatever order they were
// painted in, and every node carries no id of an element and no action.
func TestDumpJSONIsStable(t *testing.T) {
	first, err := sampleDump().JSON()
	if err != nil {
		t.Fatalf("Dump.JSON(): %v", err)
	}
	reversed := Dump{}
	for canvas, nodes := range sampleDump() {
		reversed[canvas] = append([]ReadOnlyNode(nil), nodes...)
	}
	second, err := reversed.JSON()
	if err != nil {
		t.Fatalf("Dump.JSON(): %v", err)
	}
	if string(first) != string(second) {
		t.Errorf("the dump of two frames of one window differs:\n%s\n%s", first, second)
	}
	var list []struct {
		Canvas string         `json:"canvas"`
		Nodes  []ReadOnlyNode `json:"nodes"`
	}
	if err := json.Unmarshal(first, &list); err != nil {
		t.Fatalf("the dump is not the JSON a driver reads: %v (%s)", err, first)
	}
	if len(list) != 2 || list[0].Canvas != CanvasHexMap || list[1].Canvas != CanvasTaskBoard {
		t.Fatalf("canvases = %+v, want the hex map then the task board", list)
	}
	if len(list[1].Nodes) != 2 {
		t.Fatalf("task board nodes = %d, want 2", len(list[1].Nodes))
	}
	if got := list[0].Nodes[0]; got.Bounds.W != 64 || got.Bounds.H != 56 {
		t.Errorf("tile bounds = %+v, want the box the canvas painted", got.Bounds)
	}
	// A node of a canvas is read-only: it has no id of an element of the window
	// and nothing a driver could act on.
	if strings.Contains(string(first), "action") || strings.Contains(string(first), "\"id\":\"work-2\"") == false {
		t.Errorf("the dump does not describe the nodes by their own ids: %s", first)
	}
	if strings.Contains(string(first), "element") {
		t.Errorf("a canvas node names an element of the window: %s", first)
	}
}

func TestDumpJSONOfACanvasWithNoNodes(t *testing.T) {
	got, err := Dump{CanvasHexMap: nil}.JSON()
	if err != nil {
		t.Fatalf("Dump.JSON(): %v", err)
	}
	if !strings.Contains(string(got), "\"nodes\":[]") {
		t.Errorf("an empty canvas = %s, want an empty node list rather than null", got)
	}
}
