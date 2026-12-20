package protocol

import (
	"encoding/json"
	"reflect"
	"testing"
)

// patchTree builds a small tree used by the patch engine tests.
func patchTree() DeclarativeUINode {
	return DeclarativeUINode{
		ID:    "root",
		Type:  UINodeStack,
		Props: json.RawMessage(`{"gap":8}`),
		Children: []DeclarativeUINode{
			{ID: "n_badge", Type: UINodeBadge, Text: "Swarm"},
			{ID: "n_button", Type: UINodeButton, Text: "Refresh", ActionID: "act_refresh"},
			{
				ID:   "n_list",
				Type: UINodeList,
				Children: []DeclarativeUINode{
					{ID: "n_item", Type: UINodeList, Text: "Item"},
				},
			},
		},
	}
}

// uiIndex returns a pointer to index, for use as a patch insertion position.
func uiIndex(index int) *int { return &index }

// uiText returns a pointer to text, for use as a patch text value.
func uiText(text string) *string { return &text }

// mustFindNode returns the node with id, failing the test when it is missing.
func mustFindNode(t *testing.T, root DeclarativeUINode, id string) DeclarativeUINode {
	t.Helper()
	found, ok := FindUINode(&root, id)
	if !ok {
		t.Fatalf("tree carries no node %q", id)
	}
	return *found
}

func TestApplyUIPatchOperations(t *testing.T) {
	t.Run("insert at index", func(t *testing.T) {
		next, err := ApplyUIPatch(patchTree(), UIPatch{Ops: []UIPatchOperation{{
			Op:       UIPatchOpInsert,
			ParentID: "n_list",
			Index:    uiIndex(0),
			Node:     &DeclarativeUINode{ID: "n_new", Type: UINodeBadge, Text: "New"},
		}}})
		requireValid(t, err)
		list := mustFindNode(t, next, "n_list")
		if len(list.Children) != 2 {
			t.Fatalf("n_list has %d children, want 2", len(list.Children))
		}
		if list.Children[0].ID != "n_new" || list.Children[1].ID != "n_item" {
			t.Fatalf("children = %q, %q; want n_new, n_item", list.Children[0].ID, list.Children[1].ID)
		}
	})

	t.Run("insert appends without index", func(t *testing.T) {
		next, err := ApplyUIPatch(patchTree(), UIPatch{Ops: []UIPatchOperation{{
			Op:       UIPatchOpInsert,
			ParentID: "root",
			Node:     &DeclarativeUINode{ID: "n_tail", Type: UINodeList},
		}}})
		requireValid(t, err)
		root := next
		if len(root.Children) != 4 || root.Children[3].ID != "n_tail" {
			t.Fatalf("children = %+v, want n_tail appended", root.Children)
		}
	})

	t.Run("replace swaps a subtree", func(t *testing.T) {
		next, err := ApplyUIPatch(patchTree(), UIPatch{Ops: []UIPatchOperation{{
			Op:     UIPatchOpReplace,
			NodeID: "n_badge",
			Node: &DeclarativeUINode{
				ID:    "n_badge",
				Type:  UINodeMarkdown,
				Props: json.RawMessage(`{"content":"Replaced"}`),
			},
		}}})
		requireValid(t, err)
		badge := mustFindNode(t, next, "n_badge")
		if badge.Type != UINodeMarkdown || badge.Text != "" {
			t.Fatalf("n_badge = %+v, want a markdown node without text", badge)
		}
	})

	t.Run("remove deletes a subtree", func(t *testing.T) {
		next, err := ApplyUIPatch(patchTree(), UIPatch{Ops: []UIPatchOperation{{
			Op:     UIPatchOpRemove,
			NodeID: "n_item",
		}}})
		requireValid(t, err)
		list := mustFindNode(t, next, "n_list")
		if len(list.Children) != 0 {
			t.Fatalf("n_list has %d children, want 0", len(list.Children))
		}
	})

	t.Run("setText rewrites text", func(t *testing.T) {
		next, err := ApplyUIPatch(patchTree(), UIPatch{Ops: []UIPatchOperation{{
			Op:     UIPatchOpSetText,
			NodeID: "n_badge",
			Text:   uiText("Busy"),
		}}})
		requireValid(t, err)
		if text := mustFindNode(t, next, "n_badge").Text; text != "Busy" {
			t.Fatalf("text = %q, want Busy", text)
		}
	})

	t.Run("setProps replaces props", func(t *testing.T) {
		next, err := ApplyUIPatch(patchTree(), UIPatch{Ops: []UIPatchOperation{{
			Op:     UIPatchOpSetProps,
			NodeID: "n_list",
			Props:  json.RawMessage(`{"gap":4}`),
		}}})
		requireValid(t, err)
		if got := string(mustFindNode(t, next, "n_list").Props); got != `{"gap":4}` {
			t.Fatalf("props = %s, want {\"gap\":4}", got)
		}
	})

	t.Run("setProps clears props", func(t *testing.T) {
		next, err := ApplyUIPatch(patchTree(), UIPatch{Ops: []UIPatchOperation{{
			Op:     UIPatchOpSetProps,
			NodeID: "root",
		}}})
		requireValid(t, err)
		if props := mustFindNode(t, next, "root").Props; len(props) != 0 {
			t.Fatalf("props = %s, want none", string(props))
		}
	})

	t.Run("setAction rewrites the action id", func(t *testing.T) {
		next, err := ApplyUIPatch(patchTree(), UIPatch{Ops: []UIPatchOperation{{
			Op:       UIPatchOpSetAction,
			NodeID:   "n_button",
			ActionID: uiText("act_other"),
		}}})
		requireValid(t, err)
		if got := mustFindNode(t, next, "n_button").ActionID; got != "act_other" {
			t.Fatalf("actionId = %q, want act_other", got)
		}
	})

	t.Run("batch applies in order", func(t *testing.T) {
		next, err := ApplyUIPatch(patchTree(), UIPatch{Ops: []UIPatchOperation{
			{
				Op:       UIPatchOpInsert,
				ParentID: "n_list",
				Node:     &DeclarativeUINode{ID: "n_new", Type: UINodeBadge, Text: "New"},
			},
			{Op: UIPatchOpSetText, NodeID: "n_new", Text: uiText("Renamed")},
		}})
		requireValid(t, err)
		if text := mustFindNode(t, next, "n_new").Text; text != "Renamed" {
			t.Fatalf("text = %q, want Renamed", text)
		}
	})
}

func TestApplyUIPatchIsAtomic(t *testing.T) {
	cases := []struct {
		name  string
		patch UIPatch
	}{
		{
			name: "unknown remove target",
			patch: UIPatch{Ops: []UIPatchOperation{
				{Op: UIPatchOpSetText, NodeID: "n_badge", Text: uiText("Busy")},
				{Op: UIPatchOpRemove, NodeID: "n_missing"},
			}},
		},
		{
			name: "invalid text in result",
			patch: UIPatch{Ops: []UIPatchOperation{
				{Op: UIPatchOpSetText, NodeID: "n_badge", Text: uiText("<script>alert(1)</script>")},
			}},
		},
		{
			name: "duplicate node id in result",
			patch: UIPatch{Ops: []UIPatchOperation{
				{Op: UIPatchOpRemove, NodeID: "n_item"},
				{Op: UIPatchOpInsert, ParentID: "root", Node: &DeclarativeUINode{ID: "n_badge", Type: UINodeBadge}},
			}},
		},
		{
			name: "root removal",
			patch: UIPatch{Ops: []UIPatchOperation{
				{Op: UIPatchOpSetProps, NodeID: "n_list", Props: json.RawMessage(`{"gap":4}`)},
				{Op: UIPatchOpRemove, NodeID: "root"},
			}},
		},
		{
			name: "index outside the child range",
			patch: UIPatch{Ops: []UIPatchOperation{
				{Op: UIPatchOpInsert, ParentID: "n_list", Index: uiIndex(9), Node: &DeclarativeUINode{ID: "n_new", Type: UINodeList}},
			}},
		},
		{
			name: "unknown parent",
			patch: UIPatch{Ops: []UIPatchOperation{
				{Op: UIPatchOpInsert, ParentID: "n_missing", Node: &DeclarativeUINode{ID: "n_new", Type: UINodeList}},
			}},
		},
		{
			name: "invalid operation",
			patch: UIPatch{Ops: []UIPatchOperation{
				{Op: UIPatchOpSetText, NodeID: "n_badge"},
			}},
		},
		{
			name:  "empty patch",
			patch: UIPatch{},
		},
		{
			name: "unknown operation",
			patch: UIPatch{Ops: []UIPatchOperation{
				{Op: UIPatchOp("append"), NodeID: "n_badge"},
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := patchTree()
			before := patchTree()
			next, err := ApplyUIPatch(root, tc.patch)
			if err == nil {
				t.Fatalf("expected the patch to be rejected")
			}
			if !reflect.DeepEqual(root, before) {
				t.Fatalf("the input tree changed: %+v", root)
			}
			if !reflect.DeepEqual(next, before) {
				t.Fatalf("the returned tree changed: %+v", next)
			}
		})
	}
}

func TestApplyUIPatchDoesNotAliasTheInputTree(t *testing.T) {
	root := patchTree()
	next, err := ApplyUIPatch(root, UIPatch{Ops: []UIPatchOperation{
		{Op: UIPatchOpSetText, NodeID: "n_badge", Text: uiText("Busy")},
	}})
	requireValid(t, err)
	if !reflect.DeepEqual(root, patchTree()) {
		t.Fatalf("the input tree changed: %+v", root)
	}
	target, ok := FindUINode(&next, "n_badge")
	if !ok {
		t.Fatal("the patched tree lost n_badge")
	}
	target.Text = "Mutated"
	if !reflect.DeepEqual(root, patchTree()) {
		t.Fatalf("mutating the result changed the input tree: %+v", root)
	}
}

func TestApplyUIPatchJSONRoundTrip(t *testing.T) {
	patch := UIPatch{Ops: []UIPatchOperation{
		{
			Op:       UIPatchOpInsert,
			ParentID: "root",
			Index:    uiIndex(1),
			Node:     &DeclarativeUINode{ID: "n_metric", Type: UINodeMetric, Props: json.RawMessage(`{"label":"Queued","value":"3"}`)},
		},
		{Op: UIPatchOpRemove, NodeID: "n_badge"},
	}}
	raw, err := json.Marshal(patch)
	requireValid(t, err)
	var decoded UIPatch
	requireValid(t, json.Unmarshal(raw, &decoded))

	direct, err := ApplyUIPatch(patchTree(), patch)
	requireValid(t, err)
	roundTripped, err := ApplyUIPatch(patchTree(), decoded)
	requireValid(t, err)
	if !reflect.DeepEqual(direct, roundTripped) {
		t.Fatalf("the JSON round trip changed the result: direct %+v, round %+v", direct, roundTripped)
	}
	root := direct
	// Operations apply in order: the insert lands at index 1 first and the
	// removal of n_badge then shifts n_metric down to index 0.
	if len(root.Children) != 3 || root.Children[0].ID != "n_metric" {
		t.Fatalf("children = %+v, want n_metric at index 0", root.Children)
	}
}

func TestUIPatchValidate(t *testing.T) {
	cases := []struct {
		name  string
		patch UIPatch
		field string
	}{
		{
			name:  "no operations",
			patch: UIPatch{},
			field: "ops",
		},
		{
			name:  "unknown operation",
			patch: UIPatch{Ops: []UIPatchOperation{{Op: UIPatchOp("upsert"), NodeID: "n_badge"}}},
			field: "ops[0].op",
		},
		{
			name:  "insert without parent",
			patch: UIPatch{Ops: []UIPatchOperation{{Op: UIPatchOpInsert, Node: &DeclarativeUINode{ID: "n_new", Type: UINodeList}}}},
			field: "ops[0].parentId",
		},
		{
			name:  "insert without node",
			patch: UIPatch{Ops: []UIPatchOperation{{Op: UIPatchOpInsert, ParentID: "root"}}},
			field: "ops[0].node",
		},
		{
			name:  "insert with negative index",
			patch: UIPatch{Ops: []UIPatchOperation{{Op: UIPatchOpInsert, ParentID: "root", Index: uiIndex(-1), Node: &DeclarativeUINode{ID: "n_new", Type: UINodeList}}}},
			field: "ops[0].index",
		},
		{
			name:  "replace without node id",
			patch: UIPatch{Ops: []UIPatchOperation{{Op: UIPatchOpReplace, Node: &DeclarativeUINode{ID: "n_badge", Type: UINodeBadge}}}},
			field: "ops[0].nodeId",
		},
		{
			name:  "replace without node",
			patch: UIPatch{Ops: []UIPatchOperation{{Op: UIPatchOpReplace, NodeID: "n_badge"}}},
			field: "ops[0].node",
		},
		{
			name:  "remove without node id",
			patch: UIPatch{Ops: []UIPatchOperation{{Op: UIPatchOpRemove}}},
			field: "ops[0].nodeId",
		},
		{
			name:  "set text without text",
			patch: UIPatch{Ops: []UIPatchOperation{{Op: UIPatchOpSetText, NodeID: "n_badge"}}},
			field: "ops[0].text",
		},
		{
			name:  "set props without node id",
			patch: UIPatch{Ops: []UIPatchOperation{{Op: UIPatchOpSetProps}}},
			field: "ops[0].nodeId",
		},
		{
			name:  "set action without action id",
			patch: UIPatch{Ops: []UIPatchOperation{{Op: UIPatchOpSetAction, NodeID: "n_button"}}},
			field: "ops[0].actionId",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireFieldViolation(t, tc.patch.Validate(), tc.field)
		})
	}

	t.Run("valid batch", func(t *testing.T) {
		patch := UIPatch{Ops: []UIPatchOperation{
			{Op: UIPatchOpRemove, NodeID: "n_item"},
			{Op: UIPatchOpSetAction, NodeID: "n_button", ActionID: uiText("act_other")},
		}}
		if patch.Len() != 2 {
			t.Fatalf("Len() = %d, want 2", patch.Len())
		}
		requireValid(t, patch.Validate())
	})
}

func TestUIPatchOperationJSONKeys(t *testing.T) {
	raw, err := json.Marshal(UIPatchOperation{
		Op:       UIPatchOpSetAction,
		NodeID:   "n_button",
		ActionID: uiText("act_other"),
	})
	requireValid(t, err)
	var decoded map[string]any
	requireValid(t, json.Unmarshal(raw, &decoded))
	for _, key := range []string{"op", "nodeId", "actionId"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("missing key %q in %s", key, string(raw))
		}
	}
	if string(decoded["op"].(string)) != "setAction" {
		t.Fatalf("op = %v, want setAction", decoded["op"])
	}
}

func TestDeclarativeUINodeClone(t *testing.T) {
	root := patchTree()
	clone := root.Clone()
	if !reflect.DeepEqual(clone, root) {
		t.Fatalf("the clone differs from the source")
	}
	clone.Children[0].Text = "Mutated"
	clone.Props[2] = '9'
	if !reflect.DeepEqual(root, patchTree()) {
		t.Fatalf("mutating the clone changed the source: %+v", root)
	}
}
