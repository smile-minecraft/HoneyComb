package pluginui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// EventKind identifies one host visible interaction raised by a plugin UI tree.
type EventKind string

const (
	// EventClick reports a click on a button and carries its action id.
	EventClick EventKind = "click"
	// EventSubmit reports a validated form submission.
	EventSubmit EventKind = "submit"
)

// Event is the deterministic payload the host dispatches to the plugin runtime.
type Event struct {
	Kind     EventKind         `json:"kind"`
	NodeID   string            `json:"nodeId"`
	ActionID string            `json:"actionId,omitempty"`
	Values   map[string]string `json:"values,omitempty"`
}

// PatchOp names one incremental tree mutation.
type PatchOp string

const (
	// OpInsert appends or inserts a child node under ParentID.
	OpInsert PatchOp = "insert"
	// OpRemove deletes the node with NodeID, together with its subtree.
	OpRemove PatchOp = "remove"
	// OpReplace swaps the type, props, text, action and children of NodeID.
	OpReplace PatchOp = "replace"
	// OpSetText rewrites the text of NodeID.
	OpSetText PatchOp = "set_text"
)

// Operation is one incremental UI update shipped by a plugin after the initial
// tree. Patches are applied atomically: a single invalid operation leaves the
// previously rendered tree in place.
type Operation struct {
	Op       PatchOp                     `json:"op"`
	ParentID string                      `json:"parentId,omitempty"`
	NodeID   string                      `json:"nodeId,omitempty"`
	Index    int                         `json:"index,omitempty"`
	Node     *protocol.DeclarativeUINode `json:"node,omitempty"`
	Text     *string                     `json:"text,omitempty"`
}

// Patch is an ordered list of incremental operations.
type Patch struct {
	Ops []Operation `json:"ops"`
}

// Len returns the number of operations in the patch.
func (p Patch) Len() int { return len(p.Ops) }

// View owns one live declarative tree: its rendered form, the revision counter
// and the event surface exposed to the host.
type View struct {
	renderer *Renderer
	tree     protocol.DeclarativeUINode
	node     *Node
	revision int
}

// NewView renders root and returns a live view over it.
func NewView(renderer *Renderer, root protocol.DeclarativeUINode) (*View, error) {
	if renderer == nil {
		return nil, fmt.Errorf("pluginui: a view needs a renderer")
	}
	node, err := renderer.Render(root)
	if err != nil {
		return nil, err
	}
	return &View{renderer: renderer, tree: cloneNode(root), node: node, revision: 1}, nil
}

// Renderer returns the renderer the view re-renders through.
func (v *View) Renderer() *Renderer { return v.renderer }

// Root returns the rendered tree.
func (v *View) Root() *Node { return v.node }

// Revision counts rendered versions, starting at 1 for the initial tree.
func (v *View) Revision() int { return v.revision }

// Tree returns a deep copy of the declarative tree the view currently renders.
func (v *View) Tree() protocol.DeclarativeUINode { return cloneNode(v.tree) }

// Find looks a rendered node up by id.
func (v *View) Find(id string) (*Node, bool) { return v.node.Find(id) }

// Click raises the click event of a button node.
func (v *View) Click(nodeID string) (Event, error) {
	node, ok := v.node.Find(nodeID)
	if !ok {
		return Event{}, fmt.Errorf("%w: %q", ErrUnknownNode, nodeID)
	}
	if node.Type != protocol.UINodeButton {
		return Event{}, fmt.Errorf("%w: node %q is a %s", ErrNotClickable, nodeID, node.Type)
	}
	if !node.Props.Enabled {
		return Event{}, fmt.Errorf("%w: button %q is disabled", ErrNotClickable, nodeID)
	}
	return Event{Kind: EventClick, NodeID: node.ID, ActionID: node.ActionID}, nil
}

// Submit validates the values of a form node and raises its submit event.
// Unknown fields, missing required fields, non-numeric numbers and select
// values outside their option list are rejected.
func (v *View) Submit(formID string, values map[string]string) (Event, error) {
	node, ok := v.node.Find(formID)
	if !ok {
		return Event{}, fmt.Errorf("%w: %q", ErrUnknownNode, formID)
	}
	if node.Type != protocol.UINodeForm {
		return Event{}, fmt.Errorf("%w: node %q is a %s, not a form", ErrNotClickable, formID, node.Type)
	}
	fields := make(map[string]Field, len(node.Props.Fields))
	for _, field := range node.Props.Fields {
		fields[field.Name] = field
	}
	for name := range values {
		if _, known := fields[name]; !known {
			return Event{}, fmt.Errorf("%w: form %q has no field %q", ErrInvalidEvent, formID, name)
		}
	}
	accepted := make(map[string]string, len(values))
	for _, field := range node.Props.Fields {
		value, provided := values[field.Name]
		switch field.Kind {
		case FieldCheckbox:
			if !provided {
				value = "false"
			}
			switch value {
			case "true", "false":
			default:
				return Event{}, fmt.Errorf("%w: checkbox %q must be true or false (got %q)", ErrInvalidEvent, field.Name, value)
			}
			if field.Required && value != "true" {
				return Event{}, fmt.Errorf("%w: checkbox %q must be checked", ErrInvalidEvent, field.Name)
			}
		case FieldNumber:
			if strings.TrimSpace(value) != "" {
				if _, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err != nil {
					return Event{}, fmt.Errorf("%w: field %q must be a number (got %q)", ErrInvalidEvent, field.Name, value)
				}
			}
		case FieldSelect:
			if value != "" && !selectHasOption(field, value) {
				return Event{}, fmt.Errorf("%w: field %q has no option %q", ErrInvalidEvent, field.Name, value)
			}
		}
		if field.Required && strings.TrimSpace(value) == "" {
			return Event{}, fmt.Errorf("%w: field %q is required", ErrInvalidEvent, field.Name)
		}
		if err := safeText("field."+field.Name, value); err != nil {
			return Event{}, err
		}
		accepted[field.Name] = value
	}
	return Event{
		Kind:     EventSubmit,
		NodeID:   node.ID,
		ActionID: node.ActionID,
		Values:   accepted,
	}, nil
}

// selectHasOption reports whether value is one of the field's options.
func selectHasOption(field Field, value string) bool {
	for _, option := range field.Options {
		if option.Value == value {
			return true
		}
	}
	return false
}

// Replace swaps the whole tree, re-rendering it atomically.
func (v *View) Replace(root protocol.DeclarativeUINode) error {
	node, err := v.renderer.Render(root)
	if err != nil {
		return err
	}
	v.tree = cloneNode(root)
	v.node = node
	v.revision++
	return nil
}

// ApplyPatch applies an incremental patch and re-renders the result. Any
// invalid operation aborts the whole patch and leaves the current tree intact.
func (v *View) ApplyPatch(patch Patch) error {
	if len(patch.Ops) == 0 {
		return fmt.Errorf("%w: patch carries no operations", ErrInvalidPatch)
	}
	candidate := cloneNode(v.tree)
	for i, op := range patch.Ops {
		if err := applyOperation(&candidate, op); err != nil {
			return fmt.Errorf("pluginui: patch op[%d]: %w", i, err)
		}
	}
	node, err := v.renderer.Render(candidate)
	if err != nil {
		return err
	}
	v.tree = candidate
	v.node = node
	v.revision++
	return nil
}

// applyOperation mutates the tree in place for one patch operation.
func applyOperation(root *protocol.DeclarativeUINode, op Operation) error {
	switch op.Op {
	case OpInsert:
		return applyInsert(root, op)
	case OpRemove:
		return applyRemove(root, op)
	case OpReplace:
		return applyReplace(root, op)
	case OpSetText:
		return applySetText(root, op)
	default:
		return fmt.Errorf("%w: unknown operation %q", ErrInvalidPatch, op.Op)
	}
}

// applyInsert attaches a new child node under the parent named by the op.
func applyInsert(root *protocol.DeclarativeUINode, op Operation) error {
	if strings.TrimSpace(op.ParentID) == "" || op.Node == nil {
		return fmt.Errorf("%w: insert needs a parentId and a node", ErrInvalidPatch)
	}
	if op.Index < 0 {
		return fmt.Errorf("%w: insert index must not be negative (got %d)", ErrInvalidPatch, op.Index)
	}
	parent := findTree(root, op.ParentID)
	if parent == nil {
		return fmt.Errorf("%w: %q", ErrUnknownNode, op.ParentID)
	}
	child := cloneNode(*op.Node)
	if parent.ID == child.ID {
		return fmt.Errorf("%w: cannot insert %q inside itself", ErrInvalidPatch, child.ID)
	}
	switch {
	case op.Index >= len(parent.Children):
		parent.Children = append(parent.Children, child)
	default:
		children := make([]protocol.DeclarativeUINode, 0, len(parent.Children)+1)
		children = append(children, parent.Children[:op.Index]...)
		children = append(children, child)
		children = append(children, parent.Children[op.Index:]...)
		parent.Children = children
	}
	return nil
}

// applyRemove deletes the node named by the op and its subtree.
func applyRemove(root *protocol.DeclarativeUINode, op Operation) error {
	if strings.TrimSpace(op.NodeID) == "" {
		return fmt.Errorf("%w: remove needs a nodeId", ErrInvalidPatch)
	}
	if root.ID == op.NodeID {
		return fmt.Errorf("%w: the root node %q cannot be removed", ErrInvalidPatch, op.NodeID)
	}
	if !removeChild(root, op.NodeID) {
		return fmt.Errorf("%w: %q", ErrUnknownNode, op.NodeID)
	}
	return nil
}

// removeChild deletes the first descendant with the given id.
func removeChild(node *protocol.DeclarativeUINode, id string) bool {
	for i := range node.Children {
		if node.Children[i].ID == id {
			node.Children = append(node.Children[:i], node.Children[i+1:]...)
			return true
		}
		if removeChild(&node.Children[i], id) {
			return true
		}
	}
	return false
}

// applyReplace swaps the payload of a node while keeping its id.
func applyReplace(root *protocol.DeclarativeUINode, op Operation) error {
	if strings.TrimSpace(op.NodeID) == "" || op.Node == nil {
		return fmt.Errorf("%w: replace needs a nodeId and a node", ErrInvalidPatch)
	}
	target := findTree(root, op.NodeID)
	if target == nil {
		return fmt.Errorf("%w: %q", ErrUnknownNode, op.NodeID)
	}
	replacement := cloneNode(*op.Node)
	if replacement.ID != "" && replacement.ID != op.NodeID {
		return fmt.Errorf("%w: replacement id %q does not match %q", ErrInvalidPatch, replacement.ID, op.NodeID)
	}
	replacement.ID = op.NodeID
	if root.ID == op.NodeID {
		*root = replacement
		return nil
	}
	return replaceInParent(root, op.NodeID, replacement)
}

// replaceInParent swaps the descendant with id for replacement.
func replaceInParent(node *protocol.DeclarativeUINode, id string, replacement protocol.DeclarativeUINode) error {
	for i := range node.Children {
		if node.Children[i].ID == id {
			node.Children[i] = replacement
			return nil
		}
		if err := replaceInParent(&node.Children[i], id, replacement); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%w: %q", ErrUnknownNode, id)
}

// applySetText rewrites the text of one node.
func applySetText(root *protocol.DeclarativeUINode, op Operation) error {
	if strings.TrimSpace(op.NodeID) == "" || op.Text == nil {
		return fmt.Errorf("%w: set_text needs a nodeId and text", ErrInvalidPatch)
	}
	target := findTree(root, op.NodeID)
	if target == nil {
		return fmt.Errorf("%w: %q", ErrUnknownNode, op.NodeID)
	}
	target.Text = *op.Text
	return nil
}

// findTree returns the node with the given id inside the tree.
func findTree(node *protocol.DeclarativeUINode, id string) *protocol.DeclarativeUINode {
	if node == nil {
		return nil
	}
	if node.ID == id {
		return node
	}
	for i := range node.Children {
		if found := findTree(&node.Children[i], id); found != nil {
			return found
		}
	}
	return nil
}

// cloneNode deep copies one declarative node.
func cloneNode(node protocol.DeclarativeUINode) protocol.DeclarativeUINode {
	out := node
	if len(node.Props) > 0 {
		out.Props = append([]byte(nil), node.Props...)
	} else {
		out.Props = nil
	}
	if len(node.Children) > 0 {
		out.Children = make([]protocol.DeclarativeUINode, len(node.Children))
		for i, child := range node.Children {
			out.Children[i] = cloneNode(child)
		}
	} else {
		out.Children = nil
	}
	return out
}
