package pluginui

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// formTree builds a form with one text, one number, one select and one
// checkbox field, plus a sibling button.
func formTree() protocol.DeclarativeUINode {
	return protocol.DeclarativeUINode{
		ID: "root", Type: protocol.UINodeStack,
		Props: json.RawMessage(`{"direction":"vertical","gap":8}`),
		Children: []protocol.DeclarativeUINode{
			{
				ID: "form", Type: protocol.UINodeForm, ActionID: "act_save",
				Props: json.RawMessage(`{"submitLabel":"Save","fields":[` +
					`{"name":"branch","label":"Branch","required":true},` +
					`{"name":"retries","label":"Retries","kind":"number"},` +
					`{"name":"mode","label":"Mode","kind":"select","options":[{"value":"fast"},{"value":"safe"}]},` +
					`{"name":"confirm","label":"Confirm","kind":"checkbox","required":true}]}`),
			},
			{ID: "apply", Type: protocol.UINodeButton, Text: "Apply", ActionID: "act_apply", Props: json.RawMessage(`{"variant":"primary"}`)},
			{ID: "disabled", Type: protocol.UINodeButton, Text: "Disabled", ActionID: "act_off", Props: json.RawMessage(`{"enabled":false}`)},
			{ID: "label", Type: protocol.UINodeBadge, Text: "status"},
		},
	}
}

func TestViewClickDispatchesButtonAction(t *testing.T) {
	view, err := NewView(testRenderer(t), formTree())
	if err != nil {
		t.Fatalf("NewView failed: %v", err)
	}
	event, err := view.Click("apply")
	if err != nil {
		t.Fatalf("Click failed: %v", err)
	}
	if event.Kind != EventClick || event.NodeID != "apply" || event.ActionID != "act_apply" {
		t.Fatalf("event = %+v", event)
	}
	if _, err := view.Click("disabled"); !errors.Is(err, ErrNotClickable) {
		t.Fatalf("disabled button error = %v, want ErrNotClickable", err)
	}
	if _, err := view.Click("label"); !errors.Is(err, ErrNotClickable) {
		t.Fatalf("badge click error = %v, want ErrNotClickable", err)
	}
	if _, err := view.Click("missing"); !errors.Is(err, ErrUnknownNode) {
		t.Fatalf("unknown node error = %v, want ErrUnknownNode", err)
	}
}

func TestViewSubmitFormValidation(t *testing.T) {
	view, err := NewView(testRenderer(t), formTree())
	if err != nil {
		t.Fatalf("NewView failed: %v", err)
	}
	event, err := view.Submit("form", map[string]string{
		"branch":  "feat/desktop",
		"retries": "3",
		"mode":    "safe",
		"confirm": "true",
	})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if event.Kind != EventSubmit || event.NodeID != "form" || event.ActionID != "act_save" {
		t.Fatalf("event = %+v", event)
	}
	if event.Values["branch"] != "feat/desktop" || event.Values["confirm"] != "true" {
		t.Fatalf("values = %v", event.Values)
	}

	tests := []struct {
		name   string
		values map[string]string
		want   error
	}{
		{name: "missing required text", values: map[string]string{"confirm": "true"}, want: ErrInvalidEvent},
		{name: "missing required checkbox", values: map[string]string{"branch": "main"}, want: ErrInvalidEvent},
		{name: "unknown field", values: map[string]string{"branch": "main", "confirm": "true", "bonus": "x"}, want: ErrInvalidEvent},
		{name: "bad number", values: map[string]string{"branch": "main", "confirm": "true", "retries": "many"}, want: ErrInvalidEvent},
		{name: "bad select", values: map[string]string{"branch": "main", "confirm": "true", "mode": "turbo"}, want: ErrInvalidEvent},
		{name: "bad checkbox", values: map[string]string{"branch": "main", "confirm": "yes"}, want: ErrInvalidEvent},
		{name: "unsafe value", values: map[string]string{"branch": "<script>x</script>", "confirm": "true"}, want: ErrUnsafeText},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := view.Submit("form", test.values)
			if !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
		})
	}
	if _, err := view.Submit("apply", map[string]string{}); !errors.Is(err, ErrNotClickable) {
		t.Fatalf("submit on a button = %v, want ErrNotClickable", err)
	}
}

func TestViewApplyPatchIsIncrementalAndAtomic(t *testing.T) {
	view, err := NewView(testRenderer(t), formTree())
	if err != nil {
		t.Fatalf("NewView failed: %v", err)
	}
	badge := "4 open"
	insertAt := 1
	inserted := protocol.DeclarativeUINode{ID: "counter", Type: protocol.UINodeBadge, Text: "0", Props: json.RawMessage(`{"tone":"accent"}`)}
	patch := protocol.UIPatch{Ops: []protocol.UIPatchOperation{
		{Op: protocol.UIPatchOpInsert, ParentID: "root", Node: &inserted, Index: &insertAt},
		{Op: protocol.UIPatchOpSetText, NodeID: "counter", Text: &badge},
		{Op: protocol.UIPatchOpReplace, NodeID: "label", Node: &protocol.DeclarativeUINode{ID: "label", Type: protocol.UINodeBadge, Text: "ready", Props: json.RawMessage(`{"tone":"success"}`)}},
		{Op: protocol.UIPatchOpRemove, NodeID: "disabled"},
	}}
	if err := view.ApplyPatch(patch); err != nil {
		t.Fatalf("ApplyPatch failed: %v", err)
	}
	if view.Revision() != 2 {
		t.Fatalf("revision = %d, want 2", view.Revision())
	}
	counter, ok := view.Find("counter")
	if !ok || counter.Text != "4 open" {
		t.Fatalf("counter = %+v, ok=%v", counter, ok)
	}
	if counter.Token != TokenAccentHoney {
		t.Fatalf("counter token = %q, want %q", counter.Token, TokenAccentHoney)
	}
	label, ok := view.Find("label")
	if !ok || label.Text != "ready" || label.Token != TokenStatusOK {
		t.Fatalf("label = %+v, ok=%v", label, ok)
	}
	if _, ok := view.Find("disabled"); ok {
		t.Fatalf("removed node is still reachable")
	}
	children := view.Root().Children
	if len(children) != 4 || children[1].ID != "counter" {
		t.Fatalf("children = %v, want the counter inserted at index 1", children)
	}

	negative := -1
	failing := []struct {
		name  string
		patch protocol.UIPatch
		want  error
	}{
		{name: "empty patch", patch: protocol.UIPatch{}, want: ErrInvalidPatch},
		{name: "remove root", patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{Op: protocol.UIPatchOpRemove, NodeID: "root"}}}, want: ErrInvalidPatch},
		{name: "unknown op", patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{Op: "explode", NodeID: "label"}}}, want: ErrInvalidPatch},
		{name: "insert into missing parent", patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{Op: protocol.UIPatchOpInsert, ParentID: "ghost", Node: &inserted}}}, want: ErrUnknownNode},
		{name: "negative index", patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{Op: protocol.UIPatchOpInsert, ParentID: "root", Node: &inserted, Index: &negative}}}, want: ErrInvalidPatch},
		{name: "set text without text", patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{Op: protocol.UIPatchOpSetText, NodeID: "label"}}}, want: ErrInvalidPatch},
		{name: "invalid replacement tree", patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{Op: protocol.UIPatchOpReplace, NodeID: "label", Node: &protocol.DeclarativeUINode{Type: protocol.UINodeBadge, Text: "ready"}}}}, want: ErrInvalidProps},
		{name: "duplicate id", patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{Op: protocol.UIPatchOpInsert, ParentID: "root", Node: &protocol.DeclarativeUINode{ID: "label", Type: protocol.UINodeBadge, Text: "dup"}}}}, want: ErrInvalidProps},
		{name: "unsafe text", patch: protocol.UIPatch{Ops: []protocol.UIPatchOperation{{Op: protocol.UIPatchOpReplace, NodeID: "label", Node: &protocol.DeclarativeUINode{ID: "label", Type: protocol.UINodeBadge, Text: "<script>alert(1)</script>"}}}}, want: ErrUnsafeText},
	}
	for _, test := range failing {
		t.Run(test.name, func(t *testing.T) {
			beforeIDs := strings.Join(nodeIDs(view), ",")
			err := view.ApplyPatch(test.patch)
			if !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
			if view.Revision() != 2 {
				t.Fatalf("a failed patch must not bump the revision (got %d)", view.Revision())
			}
			if got := strings.Join(nodeIDs(view), ","); got != beforeIDs {
				t.Fatalf("a failed patch must not mutate the tree: %q -> %q", beforeIDs, got)
			}
		})
	}
}

// nodeIDs collects the ids of a view's rendered tree in render order.
func nodeIDs(view *View) []string {
	var out []string
	var walk func(node *Node)
	walk = func(node *Node) {
		out = append(out, node.ID)
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	if view.node != nil {
		walk(view.node)
	}
	return out
}

func TestViewReplaceAndRevision(t *testing.T) {
	view, err := NewView(testRenderer(t), formTree())
	if err != nil {
		t.Fatalf("NewView failed: %v", err)
	}
	replacement := protocol.DeclarativeUINode{
		ID: "root", Type: protocol.UINodeList,
		Children: []protocol.DeclarativeUINode{{ID: "only", Type: protocol.UINodeBadge, Text: "one"}},
	}
	if err := view.Replace(replacement); err != nil {
		t.Fatalf("Replace failed: %v", err)
	}
	if view.Revision() != 2 {
		t.Fatalf("revision = %d, want 2", view.Revision())
	}
	if _, ok := view.Find("form"); ok {
		t.Fatalf("the replaced tree must not keep old nodes")
	}
	if _, ok := view.Find("only"); !ok {
		t.Fatalf("the replaced tree is missing the new node")
	}
	if err := view.Replace(protocol.DeclarativeUINode{ID: "root", Type: "carousel"}); err == nil {
		t.Fatalf("an invalid replacement must be rejected")
	}
	if view.Revision() != 2 {
		t.Fatalf("a rejected replacement must not bump the revision (got %d)", view.Revision())
	}
}

// TestViewApplyPatchRenamesThroughProtocolReplace pins the unified patch
// contract: replace swaps the whole node, so the replacement node carries the
// id that is addressable afterwards.
func TestViewApplyPatchRenamesThroughProtocolReplace(t *testing.T) {
	view, err := NewView(testRenderer(t), formTree())
	if err != nil {
		t.Fatalf("NewView failed: %v", err)
	}
	patch := protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
		Op:     protocol.UIPatchOpReplace,
		NodeID: "label",
		Node:   &protocol.DeclarativeUINode{ID: "renamed", Type: protocol.UINodeBadge, Text: "ready"},
	}}}
	if err := view.ApplyPatch(patch); err != nil {
		t.Fatalf("ApplyPatch failed: %v", err)
	}
	if view.Revision() != 2 {
		t.Fatalf("revision = %d, want 2", view.Revision())
	}
	if _, ok := view.Find("renamed"); !ok {
		t.Fatalf("the replacement node id must be addressable")
	}
	if _, ok := view.Find("label"); ok {
		t.Fatalf("the replaced node id must be gone")
	}
}

func TestNewViewRequiresRenderer(t *testing.T) {
	if _, err := NewView(nil, formTree()); err == nil {
		t.Fatalf("NewView without a renderer must fail")
	}
}
