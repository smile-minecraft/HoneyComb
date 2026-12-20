package pluginui

import (
	"errors"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Renderer turns a validated declarative UI tree into a theme-resolved node
// tree.
type Renderer struct {
	resolver TokenResolver
}

// NewRenderer builds a renderer that resolves theme tokens through resolver. A
// nil resolver rejects every token, so the zero configuration fails closed.
func NewRenderer(resolver TokenResolver) *Renderer {
	return &Renderer{resolver: resolver}
}

// Resolver returns the token resolver the renderer was built with.
func (r *Renderer) Resolver() TokenResolver {
	if r == nil {
		return nil
	}
	return r.resolver
}

// Render validates root and every descendant, resolves their theme tokens and
// returns the render tree. The root node counts as depth 1.
func (r *Renderer) Render(root protocol.DeclarativeUINode) (*Node, error) {
	// ValidateUITree is the single source of truth for what a declarative tree
	// may contain: it decides the strict text rules of prose and props and the
	// literal rules of codeView lines, diffView revisions and markdown fences,
	// so a renderer can never accept a tree the contract rejects (or reject one
	// it accepts, such as source code carrying markup).
	if err := protocol.ValidateUITree(root); err != nil {
		return nil, fmt.Errorf("pluginui: invalid declarative tree: %w", classifyTreeError(err))
	}
	seen := map[string]struct{}{}
	node, err := r.renderNode(root, 1, seen)
	if err != nil {
		return nil, err
	}
	return node, nil
}

// renderNode converts one protocol node and recurses into its children.
func (r *Renderer) renderNode(node protocol.DeclarativeUINode, depth int, seen map[string]struct{}) (*Node, error) {
	if depth > protocol.MaxDeclarativeUIDepth {
		return nil, fmt.Errorf("%w: node %q at depth %d", ErrDepthExceeded, node.ID, depth)
	}
	id := strings.TrimSpace(node.ID)
	if id == "" {
		return nil, fmt.Errorf("%w: node id is required", ErrInvalidProps)
	}
	if _, dup := seen[id]; dup {
		return nil, fmt.Errorf("%w: duplicate node id %q", ErrInvalidProps, id)
	}
	seen[id] = struct{}{}
	if err := node.Type.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidProps, err)
	}
	props, err := parseProps(node.Type, node.Props)
	if err != nil {
		return nil, fmt.Errorf("pluginui: node %q: %w", id, err)
	}
	if len(node.Children) > MaxChildren {
		return nil, fmt.Errorf("%w: node %q has %d children, the limit is %d", ErrInvalidProps, id, len(node.Children), MaxChildren)
	}
	if node.Type == protocol.UINodeBadge && strings.TrimSpace(node.Text) == "" {
		return nil, fmt.Errorf("%w: badge node %q needs a text label", ErrInvalidProps, id)
	}
	if node.Type == protocol.UINodeButton && strings.TrimSpace(node.Text) == "" {
		return nil, fmt.Errorf("%w: button node %q needs a text label", ErrInvalidProps, id)
	}
	token := props.Token
	if token == "" {
		token = defaultTokenFor(node.Type, &props)
	}
	color, err := r.Resolve(token)
	if err != nil {
		return nil, fmt.Errorf("pluginui: node %q: %w", id, err)
	}
	tiles, err := r.resolveTiles(id, props.Tiles)
	if err != nil {
		return nil, err
	}
	props.Tiles = tiles
	props.Token = token
	out := &Node{
		ID:       id,
		Type:     node.Type,
		Text:     node.Text,
		ActionID: node.ActionID,
		Depth:    depth,
		Token:    token,
		Color:    color,
		Props:    props,
	}
	if len(node.Children) > 0 {
		out.Children = make([]Node, 0, len(node.Children))
		for i, child := range node.Children {
			rendered, err := r.renderNode(child, depth+1, seen)
			if err != nil {
				return nil, fmt.Errorf("pluginui: node %q children[%d]: %w", id, i, err)
			}
			out.Children = append(out.Children, *rendered)
		}
	}
	return out, nil
}

// resolveTiles resolves the token of every hex canvas tile.
func (r *Renderer) resolveTiles(nodeID string, tiles []Tile) ([]Tile, error) {
	if len(tiles) == 0 {
		return nil, nil
	}
	out := make([]Tile, len(tiles))
	copy(out, tiles)
	for i := range out {
		token := out[i].Token
		if token == "" {
			token = TokenSurface
		}
		color, err := r.Resolve(token)
		if err != nil {
			return nil, fmt.Errorf("pluginui: node %q props.tiles[%d]: %w", nodeID, i, err)
		}
		out[i].Token = token
		out[i].Color = color
	}
	return out, nil
}

// Resolve maps a token name onto a colour through the configured resolver.
func (r *Renderer) Resolve(token string) (string, error) {
	normalized := strings.TrimSpace(token)
	if normalized == "" {
		return "", fmt.Errorf("%w: empty token name", ErrUnknownToken)
	}
	if r == nil || r.resolver == nil {
		return "", fmt.Errorf("%w: %q has no resolver", ErrUnknownToken, normalized)
	}
	color, ok := r.resolver.ResolveToken(normalized)
	if !ok || color == "" {
		return "", fmt.Errorf("%w: %q", ErrUnknownToken, normalized)
	}
	return color, nil
}

// defaultTokenFor returns the semantic token a node type paints with when the
// plugin does not name one.
func defaultTokenFor(nodeType protocol.UINodeType, props *Props) string {
	switch nodeType {
	case protocol.UINodeStack, protocol.UINodeSplit, protocol.UINodeList:
		return TokenSurface
	case protocol.UINodeTable:
		return TokenHairline
	case protocol.UINodeCodeView:
		return TokenTextPrimary
	case protocol.UINodeBadge:
		switch props.Tone {
		case "accent":
			return TokenAccentHoney
		case "info":
			return TokenStatusReview
		case "success":
			return TokenStatusOK
		case "danger":
			return TokenSignalRed
		default:
			return TokenTextMuted
		}
	case protocol.UINodeButton:
		switch props.Variant {
		case "primary":
			return TokenAccentHoney
		case "danger":
			return TokenSignalRed
		case "ghost":
			return TokenSurface
		default:
			return TokenElevated
		}
	case protocol.UINodeForm:
		return TokenElevated
	case protocol.UINodeHexCanvas:
		return TokenCanvas
	case protocol.UINodeMarkdown, protocol.UINodeDiffView:
		return TokenTextPrimary
	case protocol.UINodeCallout:
		return toneToken(props.Tone, TokenSurface)
	case protocol.UINodeMetric:
		if props.Tone == "" {
			return TokenTextPrimary
		}
		return toneToken(props.Tone, TokenTextPrimary)
	case protocol.UINodeProgress:
		if props.Tone == "" {
			return TokenTrackFill
		}
		return toneToken(props.Tone, TokenTrackFill)
	case protocol.UINodeApproval:
		switch props.Risk {
		case protocol.ApprovalRiskHigh:
			return TokenSignalRed
		case protocol.ApprovalRiskMedium:
			return TokenAccentHoney
		default:
			return TokenStatusOK
		}
	case protocol.UINodeTabs:
		return TokenSurface
	default:
		return TokenSurface
	}
}

// toneToken maps a semantic tone onto the palette token that paints it. An
// unknown tone falls back to the caller supplied default, so a malformed tone
// never leaks a colour literal into the node tree.
func toneToken(tone, fallback string) string {
	switch protocol.UITone(tone) {
	case protocol.UIToneInfo:
		return TokenStatusReview
	case protocol.UIToneAccent:
		return TokenAccentHoney
	case protocol.UIToneSuccess:
		return TokenStatusOK
	case protocol.UIToneWarning:
		return TokenAccentHoney
	case protocol.UIToneDanger:
		return TokenSignalRed
	case protocol.UIToneNeutral:
		return TokenTextMuted
	default:
		return fallback
	}
}

// classifyTreeError maps a protocol.ValidateUITree failure onto the sentinel
// errors the hosts depend on, while keeping every protocol finding in the
// returned message. The protocol stays the arbiter: this mapping only names the
// class of the first finding that decides the sentinel.
func classifyTreeError(err error) error {
	var validation *protocol.ValidationError
	if !errors.As(err, &validation) {
		return fmt.Errorf("%w: %v", ErrInvalidProps, err)
	}
	for _, finding := range validation.Fields {
		key := propKeyOf(finding.Field)
		if key != "" && isForbiddenPropKey(key) {
			return fmt.Errorf("%w: %v", ErrUnsafeProps, err)
		}
		if key != "" && isAssetPropKey(key) {
			return fmt.Errorf("%w: %v", ErrUnsafePath, err)
		}
	}
	sentinel := ErrInvalidProps
	unsafeText := false
	for _, finding := range validation.Fields {
		switch {
		case strings.Contains(finding.Message, "nesting depth"):
			if sentinel == ErrInvalidProps {
				sentinel = ErrDepthExceeded
			}
		case isTextScreenMessage(finding.Message):
			unsafeText = true
		}
	}
	if unsafeText && sentinel == ErrInvalidProps {
		sentinel = ErrUnsafeText
	}
	return fmt.Errorf("%w: %v", sentinel, err)
}

// propKeyOf returns the prop key a validation path points at, or an empty
// string when the path does not address a prop. Paths look like
// "node.children[0].props.assetPath" and "node.props.lines[2]".
func propKeyOf(path string) string {
	const marker = ".props."
	index := strings.Index(path, marker)
	if index < 0 {
		return ""
	}
	key := path[index+len(marker):]
	if cut := strings.IndexAny(key, ".["); cut >= 0 {
		key = key[:cut]
	}
	return key
}

// isForbiddenPropKey reports whether a prop key is one of the markup,
// script or raw colour keys the renderer never accepts.
func isForbiddenPropKey(key string) bool {
	lowered := strings.ToLower(strings.TrimSpace(key))
	for _, banned := range forbiddenPropsKeys {
		if lowered == banned {
			return true
		}
	}
	return false
}

// isAssetPropKey reports whether a prop key carries a plugin relative asset
// path.
func isAssetPropKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "assetpath", "webviewpreview":
		return true
	default:
		return false
	}
}

// isTextScreenMessage reports whether a protocol finding comes from the text
// screening rules, which is what ErrUnsafeText reports.
func isTextScreenMessage(message string) bool {
	for _, fragment := range []string{"must not contain", "valid UTF-8", "is longer than"} {
		if strings.Contains(message, fragment) {
			return true
		}
	}
	return false
}
