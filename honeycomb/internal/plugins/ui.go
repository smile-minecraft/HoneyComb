package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// iconPropKeys are the prop names that carry a plugin-local asset path.
var iconPropKeys = map[string]struct{}{"icon": {}, "iconpath": {}}

// ValidateUINode validates a declarative UI tree against the shared protocol
// contract (node types, limits, forbidden markup props, action wiring and
// system emoji) and then checks every asset prop it contains stays inside
// pluginDir. pluginDir may be empty to skip asset containment, in which case
// only the protocol's lexical path shape check applies.
func ValidateUINode(node protocol.DeclarativeUINode, pluginDir string) error {
	dir := strings.TrimSpace(pluginDir)
	if dir != "" {
		// Asset containment runs first so an icon that escapes the plugin
		// directory keeps reporting ErrUnsafePath or ErrPathEscape instead of a
		// generic contract error.
		problems := make([]string, 0)
		causes := make([]error, 0)
		checkUINodeAssets(&node, dir, "node", &problems, &causes)
		if len(problems) > 0 {
			aggregated := fmt.Errorf("%w: %s", ErrUIContract, strings.Join(problems, "; "))
			return errors.Join(append([]error{aggregated}, causes...)...)
		}
	}
	if err := protocol.ValidateUITree(node); err != nil {
		return fmt.Errorf("%w: %w", ErrUIContract, err)
	}
	return nil
}

// checkUINodeAssets walks one node and everything below it, resolving every
// asset prop against pluginDir.
func checkUINodeAssets(node *protocol.DeclarativeUINode, dir, path string, problems *[]string, causes *[]error) {
	checkUIPropsAssets(node.Props, dir, path+".props", problems, causes)
	for i := range node.Children {
		checkUINodeAssets(&node.Children[i], dir, fmt.Sprintf("%s.children[%d]", path, i), problems, causes)
	}
}

// checkUIPropsAssets inspects the props object of one node in key order.
func checkUIPropsAssets(raw json.RawMessage, dir, path string, problems *[]string, causes *[]error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return
	}
	var props map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &props); err != nil {
		// A non-object props value is already reported by the protocol contract.
		return
	}
	keys := make([]string, 0, len(props))
	for key := range props {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		_, isAsset := iconPropKeys[strings.ToLower(strings.TrimSpace(key))]
		checkUIPropValueAssets(props[key], dir, isAsset, path+"."+key, problems, causes)
	}
}

// checkUIPropValueAssets resolves string asset props and descends into nested
// objects and arrays so a nested icon path cannot escape pluginDir either.
func checkUIPropValueAssets(raw json.RawMessage, dir string, isAsset bool, path string, problems *[]string, causes *[]error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return
	}
	switch trimmed[0] {
	case '"':
		if !isAsset {
			return
		}
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return
		}
		if strings.TrimSpace(value) == "" {
			return
		}
		if _, err := ResolveAsset(dir, value); err != nil {
			*problems = append(*problems, path+": "+err.Error())
			*causes = append(*causes, err)
		}
	case '{':
		checkUIPropsAssets(trimmed, dir, path, problems, causes)
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return
		}
		for i, item := range items {
			checkUIPropValueAssets(item, dir, isAsset, fmt.Sprintf("%s[%d]", path, i), problems, causes)
		}
	}
}

// DiffUINode computes the nodeID-addressed patch that turns prev into next.
// A nil prev renders the whole tree as one replace of the next root. Nodes
// with the same id and type are diffed in place, a different type replaces the
// whole subtree, and children that vanished are removed before new ones are
// inserted so every operation addresses an existing parent.
func DiffUINode(prev, next *protocol.DeclarativeUINode) protocol.UIPatch {
	if next == nil {
		return protocol.UIPatch{}
	}
	if prev == nil {
		replacement := next.Clone()
		return protocol.UIPatch{Ops: []protocol.UIPatchOperation{{
			Op:     protocol.UIPatchOpReplace,
			NodeID: replacement.ID,
			Node:   &replacement,
		}}}
	}
	ops := make([]protocol.UIPatchOperation, 0)
	diffUINode(prev, next, &ops)
	return protocol.UIPatch{Ops: ops}
}

// diffUINode compares two nodes that may address the same spot in the tree.
func diffUINode(prev, next *protocol.DeclarativeUINode, ops *[]protocol.UIPatchOperation) {
	if prev.ID != next.ID || prev.Type != next.Type {
		replacement := next.Clone()
		*ops = append(*ops, protocol.UIPatchOperation{
			Op:     protocol.UIPatchOpReplace,
			NodeID: prev.ID,
			Node:   &replacement,
		})
		return
	}
	if prev.Text != next.Text {
		text := next.Text
		*ops = append(*ops, protocol.UIPatchOperation{Op: protocol.UIPatchOpSetText, NodeID: prev.ID, Text: &text})
	}
	if !jsonValueEqual(prev.Props, next.Props) {
		props := append(json.RawMessage(nil), bytes.TrimSpace(next.Props)...)
		*ops = append(*ops, protocol.UIPatchOperation{Op: protocol.UIPatchOpSetProps, NodeID: prev.ID, Props: props})
	}
	if prev.ActionID != next.ActionID {
		actionID := next.ActionID
		*ops = append(*ops, protocol.UIPatchOperation{Op: protocol.UIPatchOpSetAction, NodeID: prev.ID, ActionID: &actionID})
	}
	diffUIChildren(prev, next, ops)
}

// diffUIChildren reconciles the child lists of two nodes with the same id.
func diffUIChildren(prev, next *protocol.DeclarativeUINode, ops *[]protocol.UIPatchOperation) {
	prevIndex := make(map[string]int, len(prev.Children))
	for i := range prev.Children {
		prevIndex[prev.Children[i].ID] = i
	}
	nextIndex := make(map[string]int, len(next.Children))
	for i := range next.Children {
		nextIndex[next.Children[i].ID] = i
	}

	// Remove children that vanished.
	for i := range prev.Children {
		child := &prev.Children[i]
		if _, keep := nextIndex[child.ID]; !keep {
			*ops = append(*ops, protocol.UIPatchOperation{Op: protocol.UIPatchOpRemove, NodeID: child.ID})
		}
	}

	// Decide whether the surviving children keep their relative order.
	shared := make([]string, 0, len(prev.Children))
	for i := range prev.Children {
		if _, keep := nextIndex[prev.Children[i].ID]; keep {
			shared = append(shared, prev.Children[i].ID)
		}
	}
	ordered := true
	previousPosition := -1
	for _, id := range shared {
		position := nextIndex[id]
		if position < previousPosition {
			ordered = false
			break
		}
		previousPosition = position
	}
	if !ordered {
		// A reorder is expressed by removing every surviving child and
		// re-inserting the next children in their new order, because the patch
		// contract has no move operation.
		for _, id := range shared {
			*ops = append(*ops, protocol.UIPatchOperation{Op: protocol.UIPatchOpRemove, NodeID: id})
		}
		insertUIChildren(next, ops)
		return
	}

	// Insert new children at their target index, in list order, so the indexes
	// line up with the already present survivors.
	for i := range next.Children {
		child := &next.Children[i]
		if _, existed := prevIndex[child.ID]; existed {
			continue
		}
		index := i
		inserted := child.Clone()
		*ops = append(*ops, protocol.UIPatchOperation{
			Op:       protocol.UIPatchOpInsert,
			ParentID: next.ID,
			Index:    &index,
			Node:     &inserted,
		})
	}

	// Recurse into children that stayed.
	for i := range next.Children {
		child := &next.Children[i]
		previousAt, existed := prevIndex[child.ID]
		if !existed {
			continue
		}
		diffUINode(&prev.Children[previousAt], child, ops)
	}
}

// insertUIChildren appends insert operations for every child of node.
func insertUIChildren(node *protocol.DeclarativeUINode, ops *[]protocol.UIPatchOperation) {
	for i := range node.Children {
		index := i
		inserted := node.Children[i].Clone()
		*ops = append(*ops, protocol.UIPatchOperation{
			Op:       protocol.UIPatchOpInsert,
			ParentID: node.ID,
			Index:    &index,
			Node:     &inserted,
		})
	}
}

// jsonValueEqual compares two raw JSON values by decoded structure so that
// insignificant formatting differences never produce a patch.
func jsonValueEqual(left, right json.RawMessage) bool {
	a := bytes.TrimSpace(left)
	b := bytes.TrimSpace(right)
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	var decodedLeft, decodedRight any
	if err := json.Unmarshal(a, &decodedLeft); err != nil {
		return bytes.Equal(a, b)
	}
	if err := json.Unmarshal(b, &decodedRight); err != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(decodedLeft, decodedRight)
}

// uiPatchedPayload is the audit payload of a declarative UI patch batch.
type uiPatchedPayload struct {
	PluginID  string           `json:"pluginId"`
	SurfaceID string           `json:"surfaceId"`
	Count     int              `json:"count"`
	Patches   protocol.UIPatch `json:"patches"`
	At        string           `json:"at"`
}

// UIBridge validates declarative UI trees and publishes the incremental patches
// between consecutive renders of the same surface on the event stream.
type UIBridge struct {
	auditor *Auditor
	mu      sync.Mutex
	trees   map[string]*protocol.DeclarativeUINode
}

// NewUIBridge returns a bridge that publishes on the auditor's event sink.
func NewUIBridge(auditor *Auditor) *UIBridge {
	return &UIBridge{auditor: auditor, trees: make(map[string]*protocol.DeclarativeUINode)}
}

// surfaceKey identifies one rendered surface of one plugin.
func surfaceKey(pluginID, surfaceID string) string {
	return pluginID + "\x00" + surfaceID
}

// Apply validates next, computes the nodeID patch against the previously
// published tree of the surface, publishes it, and remembers next as the new
// baseline. A nil tree forgets the surface and publishes nothing.
func (b *UIBridge) Apply(ctx context.Context, pluginID, surfaceID string, next *protocol.DeclarativeUINode, pluginDir string) (protocol.UIPatch, error) {
	key := surfaceKey(pluginID, surfaceID)
	if next == nil {
		b.mu.Lock()
		delete(b.trees, key)
		b.mu.Unlock()
		return protocol.UIPatch{}, nil
	}
	if err := ValidateUINode(*next, pluginDir); err != nil {
		return protocol.UIPatch{}, err
	}
	b.mu.Lock()
	previous := b.trees[key]
	patch := DiffUINode(previous, next)
	stored := next.Clone()
	b.trees[key] = &stored
	b.mu.Unlock()

	if patch.Len() > 0 && b.auditor != nil {
		payload := uiPatchedPayload{
			PluginID:  pluginID,
			SurfaceID: surfaceID,
			Count:     patch.Len(),
			Patches:   patch,
			At:        time.Now().UTC().Format(time.RFC3339Nano),
		}
		if err := b.auditor.Emit(ctx, EventPluginUIPatched, payload); err != nil {
			return patch, err
		}
	}
	return patch, nil
}

// Reset forgets every tree published by one plugin, so a reload starts from a
// clean baseline.
func (b *UIBridge) Reset(pluginID string) {
	prefix := pluginID + "\x00"
	b.mu.Lock()
	defer b.mu.Unlock()
	for key := range b.trees {
		if strings.HasPrefix(key, prefix) {
			delete(b.trees, key)
		}
	}
}
