package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// maxUINodes caps how many nodes one declarative tree may contain.
const maxUINodes = 4096

// maxUITextBytes caps the text of a single node.
const maxUITextBytes = 4096

// maxUIPropsBytes caps the props of a single node.
const maxUIPropsBytes = 64 << 10

// forbiddenPropKeys are prop names that would smuggle markup, scripts, or
// inline styles past the declarative renderer. Matching is case-insensitive.
var forbiddenPropKeys = map[string]string{
	"html":                    "raw markup is not part of the declarative schema",
	"innerhtml":               "raw markup is not part of the declarative schema",
	"outerhtml":               "raw markup is not part of the declarative schema",
	"dangerouslysetinnerhtml": "raw markup is not part of the declarative schema",
	"script":                  "scripts are not part of the declarative schema",
	"scripts":                 "scripts are not part of the declarative schema",
	"javascript":              "scripts are not part of the declarative schema",
	"js":                      "scripts are not part of the declarative schema",
	"jsx":                     "scripts are not part of the declarative schema",
	"eval":                    "scripts are not part of the declarative schema",
	"iframe":                  "embedded frames are not part of the declarative schema",
	"style":                   "inline styles are not part of the declarative schema",
	"css":                     "inline styles are not part of the declarative schema",
	"template":                "raw templates are not part of the declarative schema",
}

// forbiddenPropValueMarkers are substrings that would turn a prop value into
// markup or a script URL.
var forbiddenPropValueMarkers = []string{
	"<script", "</script", "<iframe", "<object", "<embed", "<style", "<link",
	"javascript:", "data:text/html", "vbscript:",
}

// inlineEventHandlerPattern matches an inline event handler such as onclick=.
var inlineEventHandlerPattern = regexp.MustCompile("(?i)on[a-z]+[[:space:]]*=")

// iconPropKeys are the prop names that carry a plugin-local asset path.
var iconPropKeys = map[string]struct{}{"icon": {}, "iconpath": {}}

// uiViolations accumulates every problem found in one declarative tree so the
// client receives a complete report instead of one error per round trip.
type uiViolations struct {
	items  []string
	causes []error
}

// add records one violation at path.
func (v *uiViolations) add(path, format string, args ...any) {
	if len(v.items) >= 32 {
		return
	}
	v.items = append(v.items, path+": "+fmt.Sprintf(format, args...))
}

// addCause records one violation together with the error behind it, so a
// caller can still tell a path escape from any other contract violation.
func (v *uiViolations) addCause(cause error, path, format string, args ...any) {
	if len(v.items) >= 32 {
		return
	}
	v.add(path, format, args...)
	if cause != nil {
		v.causes = append(v.causes, cause)
	}
}

// err returns the aggregated error, or nil when nothing was recorded. Every
// recorded cause stays reachable through errors.Is and errors.As.
func (v *uiViolations) err() error {
	if len(v.items) == 0 {
		return nil
	}
	aggregated := fmt.Errorf("%w: %s", ErrUIContract, strings.Join(v.items, "; "))
	if len(v.causes) == 0 {
		return aggregated
	}
	return errors.Join(append([]error{aggregated}, v.causes...)...)
}

// ValidateUINode validates a declarative UI tree against the protocol contract
// and the host's stricter UI rules. Beyond protocol.DeclarativeUINode.Validate
// (nine node types, depth 32, action ids on buttons) it rejects raw markup and
// script props, inline event handlers, system emoji in text or props, and any
// icon path that would escape pluginDir. pluginDir may be empty to skip asset
// containment, in which case icon paths are only checked for shape.
func ValidateUINode(node protocol.DeclarativeUINode, pluginDir string) error {
	if err := node.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrUIContract, err)
	}
	violations := &uiViolations{}
	count := 0
	validateUINode(&node, pluginDir, "node", &count, violations)
	return violations.err()
}

// validateUINode walks one node and everything below it.
func validateUINode(node *protocol.DeclarativeUINode, pluginDir, path string, count *int, violations *uiViolations) {
	*count++
	if *count > maxUINodes {
		violations.add(path, "tree exceeds the maximum of %d nodes", maxUINodes)
		return
	}
	if len(node.Text) > maxUITextBytes {
		violations.add(path+".text", "is longer than %d bytes", maxUITextBytes)
	}
	if err := validateUIText(node.Text); err != nil {
		violations.add(path+".text", "%s", err.Error())
	}
	if err := validateUIProps(node.Props, pluginDir, path+".props", violations); err != nil {
		violations.add(path+".props", "%s", err.Error())
	}
	for i := range node.Children {
		validateUINode(&node.Children[i], pluginDir, fmt.Sprintf("%s.children[%d]", path, i), count, violations)
	}
}

// validateUIText rejects control characters and system emoji in visible text.
func validateUIText(text string) error {
	for _, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("must not contain control characters")
		}
	}
	if containsSystemEmoji(text) {
		return fmt.Errorf("must not contain system emoji")
	}
	return nil
}

// validateUIProps checks the props object of one node.
func validateUIProps(raw json.RawMessage, pluginDir, path string, violations *uiViolations) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if len(trimmed) > maxUIPropsBytes {
		return fmt.Errorf("is larger than %d bytes", maxUIPropsBytes)
	}
	var props map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &props); err != nil {
		return fmt.Errorf("must be a JSON object")
	}
	keys := make([]string, 0, len(props))
	for key := range props {
		keys = append(keys, key)
	}
	sortStrings(keys)
	for _, key := range keys {
		lowered := strings.ToLower(strings.TrimSpace(key))
		if reason, forbidden := forbiddenPropKeys[lowered]; forbidden {
			violations.add(path+"."+key, "%s", reason)
			continue
		}
		if lowered != "" && strings.HasPrefix(lowered, "on") && len(lowered) > 2 && isASCIILetter(lowered[2]) {
			violations.add(path+"."+key, "inline event handlers are not part of the declarative schema")
			continue
		}
		value := props[key]
		_, isIcon := iconPropKeys[lowered]
		if err := validateUIPropValue(value, pluginDir, isIcon, path+"."+key, violations); err != nil {
			violations.addCause(err, path+"."+key, "%s", err.Error())
		}
	}
	return nil
}

// validateUIPropValue walks one prop value: strings are screened for markup,
// scripts and emoji, and icon props must resolve inside the plugin directory.
func validateUIPropValue(raw json.RawMessage, pluginDir string, isIcon bool, path string, violations *uiViolations) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	switch trimmed[0] {
	case '"':
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return fmt.Errorf("must be a valid JSON string")
		}
		if err := validateUIStringValue(value); err != nil {
			return err
		}
		if isIcon {
			if pluginDir == "" {
				return safeRelativePath(value)
			}
			if _, err := ResolveAsset(pluginDir, value); err != nil {
				return err
			}
		}
		return nil
	case '{':
		return validateUIProps(trimmed, pluginDir, path, violations)
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return fmt.Errorf("must be a valid JSON array")
		}
		for i, item := range items {
			if err := validateUIPropValue(item, pluginDir, isIcon, fmt.Sprintf("%s[%d]", path, i), violations); err != nil {
				return err
			}
		}
		return nil
	default:
		return nil
	}
}

// validateUIStringValue screens a single prop string.
func validateUIStringValue(value string) error {
	lowered := strings.ToLower(value)
	for _, marker := range forbiddenPropValueMarkers {
		if strings.Contains(lowered, marker) {
			return fmt.Errorf("must not contain %q", marker)
		}
	}
	if inlineEventHandlerPattern.MatchString(value) {
		return fmt.Errorf("must not contain an inline event handler")
	}
	if containsSystemEmoji(value) {
		return fmt.Errorf("must not contain system emoji")
	}
	return nil
}

// isASCIILetter reports whether b is an ASCII letter.
func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// sortStrings sorts a small slice in place.
func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// forbiddenEmojiRanges lists the code point ranges of system emoji the host
// refuses in declarative UI text. It matches the repository-wide zero-emoji
// guard so a plugin can never ship UI the clients would reject.
var forbiddenEmojiRanges = [][2]rune{
	{0x1F000, 0x1FAFF},
	{0x2600, 0x27BF},
	{0x231A, 0x231B},
	{0x23E9, 0x23F3},
	{0x23F8, 0x23FA},
	{0x25AA, 0x25AB},
	{0x25FB, 0x25FE},
	{0x2934, 0x2935},
	{0x2B05, 0x2B07},
	{0x2B1B, 0x2B1C},
	{0xE0020, 0xE007F},
}

// forbiddenEmojiCodePoints lists the isolated emoji code points outside those
// ranges.
var forbiddenEmojiCodePoints = map[rune]struct{}{
	0x20E3: {}, 0x2328: {}, 0x23CF: {}, 0x24C2: {}, 0x25B6: {}, 0x25C0: {},
	0x2B50: {}, 0x2B55: {}, 0x3030: {}, 0x303D: {}, 0x3297: {}, 0x3299: {},
	0xFE0F: {},
}

// containsSystemEmoji reports whether value carries any code point the
// zero-emoji rule forbids.
func containsSystemEmoji(value string) bool {
	for _, r := range value {
		if _, forbidden := forbiddenEmojiCodePoints[r]; forbidden {
			return true
		}
		for _, span := range forbiddenEmojiRanges {
			if r >= span[0] && r <= span[1] {
				return true
			}
		}
	}
	return false
}

// UIPatchOp enumerates the incremental operations applied to a rendered tree.
type UIPatchOp string

// The incremental operations a UIPatch can carry.
const (
	// UIPatchReplace swaps a node and its whole subtree.
	UIPatchReplace UIPatchOp = "replace"
	// UIPatchSetText updates the visible text of a node.
	UIPatchSetText UIPatchOp = "setText"
	// UIPatchSetProps replaces the props of a node.
	UIPatchSetProps UIPatchOp = "setProps"
	// UIPatchSetAction updates the action id of a button node.
	UIPatchSetAction UIPatchOp = "setAction"
	// UIPatchInsertChild inserts a child at Index.
	UIPatchInsertChild UIPatchOp = "insertChild"
	// UIPatchRemoveChild removes the child at Index.
	UIPatchRemoveChild UIPatchOp = "removeChild"
)

// UIPatch is one incremental change between two declarative trees. Path names
// the affected node as a chain of child indices, for example
// "children[0].children[2]"; the empty path names the root node.
type UIPatch struct {
	Op       UIPatchOp                   `json:"op"`
	Path     string                      `json:"path"`
	Node     *protocol.DeclarativeUINode `json:"node,omitempty"`
	Text     string                      `json:"text,omitempty"`
	Props    json.RawMessage             `json:"props,omitempty"`
	ActionID string                      `json:"actionId,omitempty"`
	Index    int                         `json:"index,omitempty"`
}

// DiffUINode computes the incremental patch list that turns prev into next.
// Nodes with the same id and type are diffed in place; a different id or type
// replaces the whole subtree. Children past the shared length are inserted or
// removed from the tail.
func DiffUINode(prev, next *protocol.DeclarativeUINode) []UIPatch {
	patches := make([]UIPatch, 0)
	diffUINode(prev, next, "", &patches)
	return patches
}

// diffUINode diffs one node pair and recurses into children.
func diffUINode(prev, next *protocol.DeclarativeUINode, path string, patches *[]UIPatch) {
	if next == nil {
		return
	}
	if prev == nil || prev.ID != next.ID || prev.Type != next.Type {
		replacement := cloneUINode(*next)
		*patches = append(*patches, UIPatch{Op: UIPatchReplace, Path: path, Node: &replacement})
		return
	}
	if prev.Text != next.Text {
		*patches = append(*patches, UIPatch{Op: UIPatchSetText, Path: path, Text: next.Text})
	}
	if !jsonValueEqual(prev.Props, next.Props) {
		*patches = append(*patches, UIPatch{
			Op:    UIPatchSetProps,
			Path:  path,
			Props: append(json.RawMessage(nil), next.Props...),
		})
	}
	if prev.ActionID != next.ActionID {
		*patches = append(*patches, UIPatch{Op: UIPatchSetAction, Path: path, ActionID: next.ActionID})
	}
	shared := len(prev.Children)
	if len(next.Children) < shared {
		shared = len(next.Children)
	}
	for i := 0; i < shared; i++ {
		diffUINode(&prev.Children[i], &next.Children[i], childPath(path, i), patches)
	}
	for i := shared; i < len(next.Children); i++ {
		inserted := cloneUINode(next.Children[i])
		*patches = append(*patches, UIPatch{
			Op:    UIPatchInsertChild,
			Path:  path,
			Index: i,
			Node:  &inserted,
		})
	}
	for i := len(prev.Children) - 1; i >= shared; i-- {
		*patches = append(*patches, UIPatch{Op: UIPatchRemoveChild, Path: path, Index: i})
	}
}

// childPath names the child at index below path.
func childPath(path string, index int) string {
	if path == "" {
		return fmt.Sprintf("children[%d]", index)
	}
	return fmt.Sprintf("%s.children[%d]", path, index)
}

// cloneUINode deep copies a node so later mutations cannot corrupt a patch.
func cloneUINode(node protocol.DeclarativeUINode) protocol.DeclarativeUINode {
	clone := protocol.DeclarativeUINode{
		ID:       node.ID,
		Type:     node.Type,
		Text:     node.Text,
		ActionID: node.ActionID,
	}
	if len(node.Props) > 0 {
		clone.Props = append(json.RawMessage(nil), node.Props...)
	}
	if len(node.Children) > 0 {
		clone.Children = make([]protocol.DeclarativeUINode, len(node.Children))
		for i := range node.Children {
			clone.Children[i] = cloneUINode(node.Children[i])
		}
	}
	return clone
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
	PluginID  string    `json:"pluginId"`
	SurfaceID string    `json:"surfaceId"`
	Count     int       `json:"count"`
	Patches   []UIPatch `json:"patches"`
	At        string    `json:"at"`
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

// Apply validates next, computes the patches against the previously published
// tree of the surface, publishes them, and remembers next as the new baseline.
// A nil tree forgets the surface and publishes nothing.
func (b *UIBridge) Apply(ctx context.Context, pluginID, surfaceID string, next *protocol.DeclarativeUINode, pluginDir string) ([]UIPatch, error) {
	key := surfaceKey(pluginID, surfaceID)
	if next == nil {
		b.mu.Lock()
		delete(b.trees, key)
		b.mu.Unlock()
		return nil, nil
	}
	if err := ValidateUINode(*next, pluginDir); err != nil {
		return nil, err
	}
	b.mu.Lock()
	previous := b.trees[key]
	patches := DiffUINode(previous, next)
	stored := cloneUINode(*next)
	b.trees[key] = &stored
	b.mu.Unlock()

	if len(patches) > 0 && b.auditor != nil {
		payload := uiPatchedPayload{
			PluginID:  pluginID,
			SurfaceID: surfaceID,
			Count:     len(patches),
			Patches:   patches,
			At:        time.Now().UTC().Format(time.RFC3339Nano),
		}
		if err := b.auditor.Emit(ctx, EventPluginUIPatched, payload); err != nil {
			return patches, err
		}
	}
	return patches, nil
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
