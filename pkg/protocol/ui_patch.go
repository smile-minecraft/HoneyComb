package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// UIPatchOp names one incremental mutation of a declarative UI tree. Every
// operation addresses a node by id, so a patch never depends on a positional
// path that a concurrent change could invalidate.
type UIPatchOp string

const (
	// UIPatchOpInsert inserts Node, with its whole subtree, under ParentID.
	UIPatchOpInsert UIPatchOp = "insert"
	// UIPatchOpReplace swaps the type, props, text, action and children of
	// NodeID for Node.
	UIPatchOpReplace UIPatchOp = "replace"
	// UIPatchOpRemove deletes NodeID together with its subtree. The root node
	// can never be removed.
	UIPatchOpRemove UIPatchOp = "remove"
	// UIPatchOpSetText rewrites the visible text of NodeID.
	UIPatchOpSetText UIPatchOp = "setText"
	// UIPatchOpSetProps replaces the props of NodeID. Empty props clear them.
	UIPatchOpSetProps UIPatchOp = "setProps"
	// UIPatchOpSetAction rewrites the action id of NodeID.
	UIPatchOpSetAction UIPatchOp = "setAction"
)

var uiPatchOps = newEnumSet("op",
	UIPatchOpInsert, UIPatchOpReplace, UIPatchOpRemove,
	UIPatchOpSetText, UIPatchOpSetProps, UIPatchOpSetAction)

// UIPatchOpValues returns every defined patch operation.
func UIPatchOpValues() []UIPatchOp { return uiPatchOps.Values() }

// IsValid reports whether op is a defined patch operation.
func (op UIPatchOp) IsValid() bool { return uiPatchOps.IsValid(op) }

// Validate returns a *ValidationError when op is not a defined patch operation.
func (op UIPatchOp) Validate() error { return uiPatchOps.Validate(op) }

// UIPatchOperation is one nodeID-addressed change. Which fields an operation
// needs depends on Op:
//
//	insert    ParentID names the node that receives Node. Index places Node
//	          among the parent children and defaults to appending at the end.
//	replace   NodeID names the node to swap and Node carries the replacement.
//	remove    NodeID names the node to delete together with its subtree.
//	setText   NodeID and Text carry the new visible text.
//	setProps  NodeID and Props carry the new props; empty Props clear them.
//	setAction NodeID and ActionID carry the new action id.
type UIPatchOperation struct {
	Op       UIPatchOp          `json:"op"`
	NodeID   string             `json:"nodeId,omitempty"`
	ParentID string             `json:"parentId,omitempty"`
	Index    *int               `json:"index,omitempty"`
	Node     *DeclarativeUINode `json:"node,omitempty"`
	Text     *string            `json:"text,omitempty"`
	Props    json.RawMessage    `json:"props,omitempty"`
	ActionID *string            `json:"actionId,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field.
func (o UIPatchOperation) Validate() error {
	var v ValidationError
	uiPatchOps.collect(&v, "op", o.Op)
	switch o.Op {
	case UIPatchOpInsert:
		requireField(&v, "parentId", o.ParentID)
		if o.Node == nil {
			v.add("node", "is required for insert operations")
		}
		if o.Index != nil && *o.Index < 0 {
			v.add("index", fmt.Sprintf("must be greater than or equal to 0 (got %d)", *o.Index))
		}
	case UIPatchOpReplace:
		requireField(&v, "nodeId", o.NodeID)
		if o.Node == nil {
			v.add("node", "is required for replace operations")
		}
	case UIPatchOpRemove:
		requireField(&v, "nodeId", o.NodeID)
	case UIPatchOpSetText:
		requireField(&v, "nodeId", o.NodeID)
		if o.Text == nil {
			v.add("text", "is required for setText operations")
		}
	case UIPatchOpSetProps:
		requireField(&v, "nodeId", o.NodeID)
	case UIPatchOpSetAction:
		requireField(&v, "nodeId", o.NodeID)
		if o.ActionID == nil {
			v.add("actionId", "is required for setAction operations")
		}
	}
	return v.err()
}

// UIPatch is an ordered, atomic batch of nodeID-addressed operations.
type UIPatch struct {
	Ops []UIPatchOperation `json:"ops"`
}

// Len returns the number of operations in the patch.
func (p UIPatch) Len() int { return len(p.Ops) }

// Validate returns a *ValidationError describing every invalid operation.
func (p UIPatch) Validate() error {
	var v ValidationError
	if len(p.Ops) == 0 {
		v.add("ops", "must contain at least one operation")
		return v.err()
	}
	for i, op := range p.Ops {
		v.absorb(fmt.Sprintf("ops[%d]", i), op.Validate())
	}
	return v.err()
}

// Clone returns a deep copy of the node, its props and its whole subtree.
func (n DeclarativeUINode) Clone() DeclarativeUINode {
	clone := DeclarativeUINode{
		ID:       n.ID,
		Type:     n.Type,
		Text:     n.Text,
		ActionID: n.ActionID,
	}
	if len(n.Props) > 0 {
		clone.Props = append(json.RawMessage(nil), n.Props...)
	}
	if len(n.Children) > 0 {
		clone.Children = make([]DeclarativeUINode, len(n.Children))
		for i, child := range n.Children {
			clone.Children[i] = child.Clone()
		}
	}
	return clone
}

// ApplyUIPatch applies patch to a deep copy of root and returns the new tree.
// root itself is never modified.
//
// The patch is atomic: when an operation fails, or when the resulting tree
// fails ValidateUITree, ApplyUIPatch returns root unchanged together with the
// error. Callers therefore either receive a fully validated tree or the tree
// they passed in.
func ApplyUIPatch(root DeclarativeUINode, patch UIPatch) (DeclarativeUINode, error) {
	if err := patch.Validate(); err != nil {
		return root, fmt.Errorf("protocol: ui patch: %w", err)
	}
	tree := root.Clone()
	for i, op := range patch.Ops {
		if err := applyUIPatchOperation(&tree, op); err != nil {
			return root, fmt.Errorf("protocol: ui patch ops[%d] (%s): %w", i, op.Op, err)
		}
	}
	if err := ValidateUITree(tree); err != nil {
		return root, fmt.Errorf("protocol: ui patch: resulting tree is invalid: %w", err)
	}
	return tree, nil
}

// applyUIPatchOperation applies one operation to tree in place. tree is always a
// private copy owned by ApplyUIPatch.
func applyUIPatchOperation(tree *DeclarativeUINode, op UIPatchOperation) error {
	switch op.Op {
	case UIPatchOpInsert:
		parent, ok := FindUINode(tree, op.ParentID)
		if !ok {
			return fmt.Errorf("no node with id %q", op.ParentID)
		}
		index := len(parent.Children)
		if op.Index != nil {
			index = *op.Index
		}
		if index < 0 || index > len(parent.Children) {
			return fmt.Errorf("index %d is outside the %d children of %q",
				index, len(parent.Children), op.ParentID)
		}
		parent.Children = append(parent.Children, DeclarativeUINode{})
		copy(parent.Children[index+1:], parent.Children[index:])
		parent.Children[index] = op.Node.Clone()
	case UIPatchOpReplace:
		target, ok := FindUINode(tree, op.NodeID)
		if !ok {
			return fmt.Errorf("no node with id %q", op.NodeID)
		}
		*target = op.Node.Clone()
	case UIPatchOpRemove:
		if op.NodeID == tree.ID {
			return fmt.Errorf("the root node %q can not be removed", op.NodeID)
		}
		parent, index, ok := findUIParent(tree, op.NodeID)
		if !ok {
			return fmt.Errorf("no node with id %q", op.NodeID)
		}
		parent.Children = append(parent.Children[:index], parent.Children[index+1:]...)
	case UIPatchOpSetText:
		target, ok := FindUINode(tree, op.NodeID)
		if !ok {
			return fmt.Errorf("no node with id %q", op.NodeID)
		}
		target.Text = *op.Text
	case UIPatchOpSetProps:
		target, ok := FindUINode(tree, op.NodeID)
		if !ok {
			return fmt.Errorf("no node with id %q", op.NodeID)
		}
		if len(bytes.TrimSpace(op.Props)) == 0 {
			target.Props = nil
			return nil
		}
		target.Props = append(json.RawMessage(nil), op.Props...)
	case UIPatchOpSetAction:
		target, ok := FindUINode(tree, op.NodeID)
		if !ok {
			return fmt.Errorf("no node with id %q", op.NodeID)
		}
		target.ActionID = *op.ActionID
	default:
		return fmt.Errorf("unknown operation %q", op.Op)
	}
	return nil
}

// FindUINode returns the node with the given id and whether the tree carries
// it. A nil root carries no node. The lookup is a depth first scan of the tree,
// so callers must treat the result as a view into the tree they passed in.
func FindUINode(root *DeclarativeUINode, id string) (*DeclarativeUINode, bool) {
	if root == nil {
		return nil, false
	}
	if root.ID == id {
		return root, true
	}
	for i := range root.Children {
		if found, ok := FindUINode(&root.Children[i], id); ok {
			return found, true
		}
	}
	return nil, false
}

// findUIParent returns the node holding the child with the given id, together
// with the index of that child.
func findUIParent(root *DeclarativeUINode, id string) (*DeclarativeUINode, int, bool) {
	for i := range root.Children {
		if root.Children[i].ID == id {
			return root, i, true
		}
		if parent, index, ok := findUIParent(&root.Children[i], id); ok {
			return parent, index, true
		}
	}
	return nil, -1, false
}
