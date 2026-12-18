package pluginui

import (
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
	if err := root.Validate(); err != nil {
		return nil, fmt.Errorf("pluginui: invalid declarative tree: %w", err)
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
	if err := safeText("node."+id+".text", node.Text); err != nil {
		return nil, err
	}
	if err := safeText("node."+id+".actionId", node.ActionID); err != nil {
		return nil, err
	}
	if err := safeText("node."+id+".language", props.Language); err != nil {
		return nil, err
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
	default:
		return TokenSurface
	}
}
