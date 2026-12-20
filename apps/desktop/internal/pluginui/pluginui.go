// Package pluginui renders plugin-provided declarative UI trees natively.
//
// A plugin ships protocol.DeclarativeUINode trees. The renderer validates the
// tree, resolves every semantic theme token against the active palette, rejects
// system emoji character by character and refuses unsafe markup, so the output
// is a typed node tree a native renderer can draw directly. No HTML parser, no
// script engine and no web view is involved, which removes the entire class of
// HTML and JavaScript injection by construction rather than by sanitising.
package pluginui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/assets"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Node type specific style tokens used when a plugin does not name one.
// Every value is a palette token name, never a colour literal.
const (
	TokenSurface      = "bgSurface"
	TokenElevated     = "bgElevated"
	TokenCanvas       = "bgCanvas"
	TokenHairline     = "borderHairline"
	TokenTextPrimary  = "textPrimary"
	TokenTextMuted    = "textSecondary"
	TokenAccentHoney  = "accentHoney"
	TokenAccentBot    = "accentBot"
	TokenSignalRed    = "signalRed"
	TokenStatusOK     = "statusSuccess"
	TokenStatusReview = "statusReview"
	TokenTrackBg      = "trackBg"
	TokenTrackFill    = "trackFill"
)

// MaxTextLength bounds every plugin supplied string so a tree cannot exhaust
// renderer memory through a single oversized label.
const MaxTextLength = 8192

// MaxChildren bounds the fan-out of one node.
const MaxChildren = 512

// Sentinel errors returned by the renderer and the view controller.
var (
	// ErrDepthExceeded reports a tree deeper than protocol.MaxDeclarativeUIDepth.
	ErrDepthExceeded = fmt.Errorf("pluginui: tree exceeds the maximum depth of %d", protocol.MaxDeclarativeUIDepth)
	// ErrUnknownNode reports a patch or event that names a missing node id.
	ErrUnknownNode = fmt.Errorf("pluginui: unknown node id")
	// ErrUnknownToken reports a theme token that is not part of the palette.
	ErrUnknownToken = fmt.Errorf("pluginui: unknown theme token")
	// ErrUnsafeText reports markup or emoji in plugin supplied text.
	ErrUnsafeText = fmt.Errorf("pluginui: unsafe text")
	// ErrUnsafePath reports an asset path that escapes its root.
	ErrUnsafePath = fmt.Errorf("pluginui: unsafe asset path")
	// ErrUnsafeProps reports a props key that could inject markup or colour.
	ErrUnsafeProps = fmt.Errorf("pluginui: unsafe props")
	// ErrNotClickable reports a click on a node that carries no action.
	ErrNotClickable = fmt.Errorf("pluginui: node is not clickable")
	// ErrInvalidPatch reports a patch operation that cannot be applied.
	ErrInvalidPatch = fmt.Errorf("pluginui: invalid patch")
	// ErrInvalidProps reports props that do not match the node type.
	ErrInvalidProps = fmt.Errorf("pluginui: invalid props")
	// ErrInvalidEvent reports a form submission that fails field validation.
	ErrInvalidEvent = fmt.Errorf("pluginui: invalid event")
)

// TokenResolver resolves a semantic theme token name to a colour string.
type TokenResolver interface {
	// ResolveToken returns the colour bound to key and whether key is known.
	ResolveToken(key string) (string, bool)
}

// PaletteResolver resolves tokens against one theme palette.
//
// The palette is projected to its JSON form once, so the resolver needs no
// knowledge of the individual fields and can never drift from the palette
// definition as tokens are added.
type PaletteResolver struct {
	tokens map[string]string
}

// NewPaletteResolver builds a resolver for palette. A nil palette resolves
// nothing, which makes every token reference fail closed.
func NewPaletteResolver(palette *theme.Palette) *PaletteResolver {
	resolver := &PaletteResolver{tokens: map[string]string{}}
	if palette == nil {
		return resolver
	}
	raw, err := json.Marshal(palette)
	if err != nil {
		return resolver
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return resolver
	}
	for key, value := range decoded {
		var color string
		if err := json.Unmarshal(value, &color); err != nil || color == "" {
			continue
		}
		resolver.tokens[normalizeTokenKey(key)] = color
	}
	return resolver
}

// ResolveToken looks a token up by name, ignoring case and separator style.
func (r *PaletteResolver) ResolveToken(key string) (string, bool) {
	if r == nil {
		return "", false
	}
	color, ok := r.tokens[normalizeTokenKey(key)]
	return color, ok
}

// normalizeTokenKey folds a token name so "bgRail", "bg-rail" and "BGRAIL"
// resolve to the same palette value.
func normalizeTokenKey(key string) string {
	key = strings.TrimSpace(key)
	var b strings.Builder
	b.Grow(len(key))
	for _, r := range key {
		switch r {
		case '-', '_', '.', ' ':
			continue
		default:
			b.WriteRune(r)
		}
	}
	return strings.ToLower(b.String())
}

// Column is one table column.
type Column struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Align string `json:"align,omitempty"`
}

// TableRow is one table row keyed by column key.
type TableRow struct {
	Cells map[string]string `json:"cells"`
}

// FieldOption is one select option of a form field.
type FieldOption struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
}

// Field is one form input.
type Field struct {
	Name        string        `json:"name"`
	Label       string        `json:"label,omitempty"`
	Kind        string        `json:"kind,omitempty"`
	Placeholder string        `json:"placeholder,omitempty"`
	Options     []FieldOption `json:"options,omitempty"`
	Required    bool          `json:"required,omitempty"`
	Value       string        `json:"value,omitempty"`
}

// Field kinds accepted inside a form.
const (
	FieldText     = "text"
	FieldNumber   = "number"
	FieldSelect   = "select"
	FieldCheckbox = "checkbox"
)

// Tile is one cell of a hex canvas node.
type Tile struct {
	Q      int    `json:"q"`
	R      int    `json:"r"`
	WorkID string `json:"workId,omitempty"`
	Label  string `json:"label,omitempty"`
	Token  string `json:"token,omitempty"`
	Color  string `json:"color,omitempty"`
}

// Props is the typed, validated prop bag of one rendered node. Only the fields
// meaningful for the node type are populated.
type Props struct {
	Direction      string     `json:"direction,omitempty"`
	Align          string     `json:"align,omitempty"`
	Orientation    string     `json:"orientation,omitempty"`
	Gap            int        `json:"gap,omitempty"`
	Ratio          float64    `json:"ratio,omitempty"`
	Wrap           bool       `json:"wrap,omitempty"`
	Language       string     `json:"language,omitempty"`
	Lines          []string   `json:"lines,omitempty"`
	Columns        []Column   `json:"columns,omitempty"`
	Rows           []TableRow `json:"rows,omitempty"`
	Fields         []Field    `json:"fields,omitempty"`
	SubmitLabel    string     `json:"submitLabel,omitempty"`
	Variant        string     `json:"variant,omitempty"`
	Enabled        bool       `json:"enabled,omitempty"`
	Tone           string     `json:"tone,omitempty"`
	Tiles          []Tile     `json:"tiles,omitempty"`
	SelectedWorkID string     `json:"selectedWorkId,omitempty"`
	AssetPath      string     `json:"assetPath,omitempty"`
	WebviewPreview string     `json:"webviewPreview,omitempty"`
	Token          string     `json:"token,omitempty"`

	// The GenUI primitives share their prop contract with pkg/protocol, so the
	// typed fields below mirror MarkdownProps, CalloutProps, MetricProps,
	// ProgressProps, DiffViewProps, ApprovalProps and TabsProps.
	Content         string                  `json:"content,omitempty"`
	Title           string                  `json:"title,omitempty"`
	Label           string                  `json:"label,omitempty"`
	Value           string                  `json:"value,omitempty"`
	Unit            string                  `json:"unit,omitempty"`
	Delta           string                  `json:"delta,omitempty"`
	Trend           protocol.UIMetricTrend  `json:"trend,omitempty"`
	Percent         float64                 `json:"percent,omitempty"`
	Markers         []float64               `json:"markers,omitempty"`
	Path            string                  `json:"path,omitempty"`
	OldText         string                  `json:"oldText,omitempty"`
	NewText         string                  `json:"newText,omitempty"`
	Layout          protocol.UIDiffLayout   `json:"layout,omitempty"`
	ApprovalID      string                  `json:"approvalId,omitempty"`
	Risk            protocol.ApprovalRisk   `json:"risk,omitempty"`
	Status          protocol.ApprovalStatus `json:"status,omitempty"`
	Summary         string                  `json:"summary,omitempty"`
	ApproveActionID string                  `json:"approveActionId,omitempty"`
	RejectActionID  string                  `json:"rejectActionId,omitempty"`
	ActiveIndex     int                     `json:"activeIndex,omitempty"`
	Labels          []string                `json:"labels,omitempty"`
}

// Node is one rendered, theme-resolved node.
type Node struct {
	ID       string              `json:"id"`
	Type     protocol.UINodeType `json:"type"`
	Text     string              `json:"text,omitempty"`
	ActionID string              `json:"actionId,omitempty"`
	Depth    int                 `json:"depth"`
	Token    string              `json:"token,omitempty"`
	Color    string              `json:"color,omitempty"`
	Props    Props               `json:"props"`
	Children []Node              `json:"children,omitempty"`
}

// Tokens returns every theme token key the subtree references, in render
// order, without duplicates. The shell resolves them against the active theme
// so a hot theme switch repaints the whole tree.
func (n *Node) Tokens() []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, 8)
	var walk func(node *Node)
	walk = func(node *Node) {
		add := func(token string) {
			if token == "" {
				return
			}
			if _, dup := seen[token]; dup {
				return
			}
			seen[token] = struct{}{}
			out = append(out, token)
		}
		add(node.Token)
		for _, tile := range node.Props.Tiles {
			add(tile.Token)
		}
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	walk(n)
	return out
}

// Find returns the node with the given id.
func (n *Node) Find(id string) (*Node, bool) {
	if n == nil {
		return nil, false
	}
	if n.ID == id {
		return n, true
	}
	for i := range n.Children {
		if found, ok := n.Children[i].Find(id); ok {
			return found, true
		}
	}
	return nil, false
}

// forbiddenMarkup lists the markup and script fragments that must never reach a
// renderer, checked case-insensitively.
var forbiddenMarkup = []string{
	"<script",
	"</script",
	"<iframe",
	"<object",
	"<embed",
	"<img",
	"<svg",
	"<style",
	"javascript:",
	"vbscript:",
	"data:text/html",
	"onerror=",
	"onload=",
	"onclick=",
}

// forbiddenPropsKeys lists prop keys that would smuggle markup, script or raw
// colours past the theme token system.
var forbiddenPropsKeys = []string{
	"html",
	"innerhtml",
	"outerhtml",
	"script",
	"javascript",
	"style",
	"onclick",
	"onload",
	"onerror",
	"class",
	"classname",
	"dangerouslysetinnerhtml",
}

// safeText validates one plugin supplied string. It rejects markup fragments,
// control characters other than newline and tab, and every system emoji code
// point.
func safeText(label, value string) error {
	if len(value) > MaxTextLength {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrUnsafeText, label, MaxTextLength)
	}
	lowered := strings.ToLower(value)
	for _, fragment := range forbiddenMarkup {
		if strings.Contains(lowered, fragment) {
			return fmt.Errorf("%w: %s contains forbidden markup %q", ErrUnsafeText, label, fragment)
		}
	}
	for _, r := range value {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: %s contains control character U+%04X", ErrUnsafeText, label, r)
		}
	}
	if err := assets.ValidateZeroEmojiIn(label, []byte(value)); err != nil {
		return fmt.Errorf("%w: %v", ErrUnsafeText, err)
	}
	return nil
}

// ValidateAssetPath rejects any plugin supplied asset path that could escape
// the plugin asset root: absolute paths, drive letters, backslashes, parent
// traversal, URL schemes and control characters.
func ValidateAssetPath(label, path string) error {
	if path == "" {
		return nil
	}
	if len(path) > 1024 {
		return fmt.Errorf("%w: %s exceeds 1024 bytes", ErrUnsafePath, label)
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: %s contains control character U+%04X", ErrUnsafePath, label, r)
		}
	}
	if strings.ContainsRune(path, '\\') {
		return fmt.Errorf("%w: %s must use forward slashes", ErrUnsafePath, label)
	}
	lowered := strings.ToLower(path)
	for _, prefix := range []string{"http://", "https://", "file:", "javascript:", "data:", "vbscript:"} {
		if strings.HasPrefix(lowered, prefix) {
			return fmt.Errorf("%w: %s uses forbidden scheme %q", ErrUnsafePath, label, prefix)
		}
	}
	if strings.HasPrefix(path, "/") {
		return fmt.Errorf("%w: %s must be relative", ErrUnsafePath, label)
	}
	if len(path) >= 2 && path[1] == ':' {
		return fmt.Errorf("%w: %s must not carry a drive letter", ErrUnsafePath, label)
	}
	for _, segment := range strings.Split(path, "/") {
		switch segment {
		case "..":
			return fmt.Errorf("%w: %s must not traverse upward", ErrUnsafePath, label)
		case ".":
			return fmt.Errorf("%w: %s must not contain a current-directory segment", ErrUnsafePath, label)
		}
	}
	if lowered == ".." || strings.HasPrefix(lowered, "../") {
		return fmt.Errorf("%w: %s must not traverse upward", ErrUnsafePath, label)
	}
	return nil
}
