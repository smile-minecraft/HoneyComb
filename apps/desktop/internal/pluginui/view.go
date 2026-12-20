package pluginui

import (
	"errors"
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
	return &View{renderer: renderer, tree: root.Clone(), node: node, revision: 1}, nil
}

// Renderer returns the renderer the view re-renders through.
func (v *View) Renderer() *Renderer { return v.renderer }

// Root returns the rendered tree.
func (v *View) Root() *Node { return v.node }

// Revision counts rendered versions, starting at 1 for the initial tree.
func (v *View) Revision() int { return v.revision }

// Tree returns a deep copy of the declarative tree the view currently renders.
func (v *View) Tree() protocol.DeclarativeUINode { return v.tree.Clone() }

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
	v.tree = root.Clone()
	v.node = node
	v.revision++
	return nil
}

// ApplyPatch applies a protocol nodeID-addressed patch and re-renders the
// result. protocol.ApplyUIPatch is the single implementation of the patch
// semantics, and it is atomic: an invalid operation, or a resulting tree that
// fails protocol.ValidateUITree, leaves the current tree and revision intact.
func (v *View) ApplyPatch(patch protocol.UIPatch) error {
	candidate, err := protocol.ApplyUIPatch(v.tree, patch)
	if err != nil {
		return fmt.Errorf("pluginui: %w", mapPatchError(err))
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

// mapPatchError maps a protocol.ApplyUIPatch failure onto the sentinel errors a
// view reports: patch shape and address errors are ErrInvalidPatch, a missing
// node id is ErrUnknownNode and a tree that fails validation is ErrInvalidProps.
func mapPatchError(err error) error {
	var validation *protocol.ValidationError
	if errors.As(err, &validation) {
		for _, finding := range validation.Fields {
			if finding.Field == "ops" || strings.HasPrefix(finding.Field, "ops[") || strings.HasPrefix(finding.Field, "ops.") {
				return fmt.Errorf("%w: %v", ErrInvalidPatch, err)
			}
		}
		// The remaining findings come from validating the resulting tree, so
		// they keep the same classification the renderer applies to a tree.
		return classifyTreeError(validation)
	}
	if strings.Contains(err.Error(), "no node with id") {
		return fmt.Errorf("%w: %v", ErrUnknownNode, err)
	}
	return fmt.Errorf("%w: %v", ErrInvalidPatch, err)
}
