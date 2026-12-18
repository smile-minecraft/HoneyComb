package pluginui

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// testRenderer builds a renderer bound to the Midnight Plum Dark palette.
func testRenderer(t *testing.T) *Renderer {
	t.Helper()
	palette := theme.MidnightPlumDark()
	return NewRenderer(NewPaletteResolver(palette))
}

// chain builds a stack chain of the requested depth.
func chain(depth int) protocol.DeclarativeUINode {
	node := protocol.DeclarativeUINode{ID: fmt.Sprintf("n%d", depth), Type: protocol.UINodeStack}
	for d := depth - 1; d >= 1; d-- {
		node = protocol.DeclarativeUINode{
			ID:       fmt.Sprintf("n%d", d),
			Type:     protocol.UINodeStack,
			Children: []protocol.DeclarativeUINode{node},
		}
	}
	return node
}

func testProps(t *testing.T, value string) json.RawMessage {
	t.Helper()
	if !json.Valid([]byte(value)) {
		t.Fatalf("test fixture props are not valid JSON: %s", value)
	}
	return json.RawMessage(value)
}

func TestRenderSupportsEveryNodePrimitive(t *testing.T) {
	renderer := testRenderer(t)
	tests := []struct {
		name      string
		node      protocol.DeclarativeUINode
		wantToken string
		wantColor string
	}{
		{
			name: "stack",
			node: protocol.DeclarativeUINode{
				ID: "stack", Type: protocol.UINodeStack,
				Props: testProps(t, `{"direction":"horizontal","gap":12,"align":"center"}`),
				Children: []protocol.DeclarativeUINode{
					{ID: "badge", Type: protocol.UINodeBadge, Text: "3 open"},
				},
			},
			wantToken: TokenSurface,
			wantColor: theme.MidnightPlumDark().BgSurface,
		},
		{
			name: "split",
			node: protocol.DeclarativeUINode{
				ID: "split", Type: protocol.UINodeSplit,
				Props: testProps(t, `{"orientation":"vertical","ratio":0.3,"gap":4}`),
			},
			wantToken: TokenSurface,
			wantColor: theme.MidnightPlumDark().BgSurface,
		},
		{
			name: "list",
			node: protocol.DeclarativeUINode{
				ID: "list", Type: protocol.UINodeList,
				Props: testProps(t, `{"gap":6}`),
				Children: []protocol.DeclarativeUINode{
					{ID: "row", Type: protocol.UINodeBadge, Text: "row"},
				},
			},
			wantToken: TokenSurface,
			wantColor: theme.MidnightPlumDark().BgSurface,
		},
		{
			name: "table",
			node: protocol.DeclarativeUINode{
				ID: "table", Type: protocol.UINodeTable,
				Props: testProps(t, `{"columns":[{"key":"work","title":"Work"},{"key":"state","title":"State","align":"end"}],"rows":[{"cells":{"work":"assembly","state":"review"}}]}`),
			},
			wantToken: TokenHairline,
			wantColor: theme.MidnightPlumDark().BorderHairline,
		},
		{
			name: "codeView",
			node: protocol.DeclarativeUINode{
				ID: "code", Type: protocol.UINodeCodeView,
				Props: testProps(t, `{"language":"go","lines":["func main() {","}"]}`),
			},
			wantToken: TokenTextPrimary,
			wantColor: theme.MidnightPlumDark().TextPrimary,
		},
		{
			name:      "badge",
			node:      protocol.DeclarativeUINode{ID: "badge", Type: protocol.UINodeBadge, Text: "2 pending", Props: testProps(t, `{"tone":"danger"}`)},
			wantToken: TokenSignalRed,
			wantColor: theme.MidnightPlumDark().SignalRed,
		},
		{
			name:      "button",
			node:      protocol.DeclarativeUINode{ID: "button", Type: protocol.UINodeButton, Text: "Apply", ActionID: "act_apply", Props: testProps(t, `{"variant":"primary"}`)},
			wantToken: TokenAccentHoney,
			wantColor: theme.MidnightPlumDark().AccentHoney,
		},
		{
			name: "form",
			node: protocol.DeclarativeUINode{
				ID: "form", Type: protocol.UINodeForm, ActionID: "act_save",
				Props: testProps(t, `{"submitLabel":"Save","fields":[{"name":"branch","label":"Branch","required":true},{"name":"mode","kind":"select","options":[{"value":"fast","label":"Fast"}]}]}`),
			},
			wantToken: TokenElevated,
			wantColor: theme.MidnightPlumDark().BgElevated,
		},
		{
			name: "hexCanvas",
			node: protocol.DeclarativeUINode{
				ID: "hex", Type: protocol.UINodeHexCanvas,
				Props: testProps(t, `{"selectedWorkId":"task-a","tiles":[{"q":0,"r":0,"workId":"task-a","label":"Assembly","token":"accentHoney"}]}`),
			},
			wantToken: TokenCanvas,
			wantColor: theme.MidnightPlumDark().BgCanvas,
		},
	}
	seen := map[protocol.UINodeType]bool{}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			node, err := renderer.Render(test.node)
			if err != nil {
				t.Fatalf("Render(%s) failed: %v", test.name, err)
			}
			if node.Type != test.node.Type {
				t.Fatalf("type = %q, want %q", node.Type, test.node.Type)
			}
			if node.Token != test.wantToken {
				t.Fatalf("token = %q, want %q", node.Token, test.wantToken)
			}
			if node.Color != test.wantColor {
				t.Fatalf("color = %q, want %q", node.Color, test.wantColor)
			}
			if node.Depth != 1 {
				t.Fatalf("depth = %d, want 1", node.Depth)
			}
			seen[test.node.Type] = true
		})
	}
	for _, nodeType := range protocol.UINodeTypeValues() {
		if !seen[nodeType] {
			t.Fatalf("node primitive %q is not covered by the render table", nodeType)
		}
	}
}

func TestRenderResolvesExplicitTokenAndTiles(t *testing.T) {
	renderer := testRenderer(t)
	palette := theme.MidnightPlumDark()
	root := protocol.DeclarativeUINode{
		ID: "hex", Type: protocol.UINodeHexCanvas,
		Props: testProps(t, `{"tiles":[{"q":0,"r":0,"workId":"task-a","token":"accentBot"},{"q":1,"r":0}]}`),
	}
	node, err := renderer.Render(root)
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if node.Props.Tiles[0].Color != palette.AccentBot {
		t.Fatalf("tile colour = %q, want %q", node.Props.Tiles[0].Color, palette.AccentBot)
	}
	if node.Props.Tiles[1].Color != palette.BgSurface {
		t.Fatalf("default tile colour = %q, want %q", node.Props.Tiles[1].Color, palette.BgSurface)
	}
	tokens := node.Tokens()
	want := []string{TokenCanvas, "accentBot", TokenSurface}
	if len(tokens) != len(want) {
		t.Fatalf("tokens = %v, want %v", tokens, want)
	}
	for i, token := range want {
		if tokens[i] != token {
			t.Fatalf("tokens[%d] = %q, want %q", i, tokens[i], token)
		}
	}
}

func TestRenderDepthLimit(t *testing.T) {
	renderer := testRenderer(t)
	if _, err := renderer.Render(chain(protocol.MaxDeclarativeUIDepth)); err != nil {
		t.Fatalf("depth %d must be accepted: %v", protocol.MaxDeclarativeUIDepth, err)
	}
	if _, err := renderer.Render(chain(protocol.MaxDeclarativeUIDepth + 1)); err == nil {
		t.Fatalf("depth %d must be rejected", protocol.MaxDeclarativeUIDepth+1)
	}
}

func TestRenderRejectsUnknownTokens(t *testing.T) {
	renderer := testRenderer(t)
	root := protocol.DeclarativeUINode{
		ID: "badge", Type: protocol.UINodeBadge, Text: "x",
		Props: testProps(t, `{"token":"notARealToken"}`),
	}
	_, err := renderer.Render(root)
	if !errors.Is(err, ErrUnknownToken) {
		t.Fatalf("error = %v, want ErrUnknownToken", err)
	}
}

func TestRenderWithoutResolverFailsClosed(t *testing.T) {
	renderer := NewRenderer(nil)
	root := protocol.DeclarativeUINode{ID: "badge", Type: protocol.UINodeBadge, Text: "x"}
	if _, err := renderer.Render(root); !errors.Is(err, ErrUnknownToken) {
		t.Fatalf("error = %v, want ErrUnknownToken", err)
	}
}

func TestRenderRejectsUnsafeText(t *testing.T) {
	renderer := testRenderer(t)
	tests := []struct {
		name string
		text string
	}{
		{name: "script tag", text: "<script>alert(1)</script>"},
		{name: "iframe tag", text: "hello <iframe src=x>"},
		{name: "javascript url", text: "javascript:alert(1)"},
		{name: "event handler", text: "img onerror=alert(1)"},
		{name: "control character", text: "bad\x00text"},
		{name: "emoji", text: "shipped \U0001F600"},
		{name: "warning sign", text: "needs review \u26A0"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := protocol.DeclarativeUINode{ID: "badge", Type: protocol.UINodeBadge, Text: test.text}
			_, err := renderer.Render(root)
			if !errors.Is(err, ErrUnsafeText) {
				t.Fatalf("error = %v, want ErrUnsafeText", err)
			}
		})
	}
}

func TestRenderRejectsUnsafeAssetPaths(t *testing.T) {
	renderer := testRenderer(t)
	paths := []string{
		"../secret.svg",
		"assets/../../secret.svg",
		"/etc/passwd",
		"C:/Windows/system32",
		"..\\windows\\system32",
		"javascript:alert(1)",
		"data:text/html,<b>x</b>",
		"./relative.svg",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			for _, key := range []string{"assetPath", "webviewPreview"} {
				root := protocol.DeclarativeUINode{
					ID: "box", Type: protocol.UINodeStack,
					Props: testProps(t, fmt.Sprintf(`{%q:%q}`, key, path)),
				}
				_, err := renderer.Render(root)
				if !errors.Is(err, ErrUnsafePath) {
					t.Fatalf("props.%s = %q: error = %v, want ErrUnsafePath", key, path, err)
				}
			}
		})
	}
}

func TestRenderAcceptsRelativeAssetPath(t *testing.T) {
	renderer := testRenderer(t)
	root := protocol.DeclarativeUINode{
		ID: "box", Type: protocol.UINodeStack,
		Props: testProps(t, `{"assetPath":"previews/board.svg","webviewPreview":"previews/run/index.html"}`),
	}
	node, err := renderer.Render(root)
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if node.Props.AssetPath != "previews/board.svg" {
		t.Fatalf("assetPath = %q", node.Props.AssetPath)
	}
}

func TestRenderRejectsForbiddenProps(t *testing.T) {
	renderer := testRenderer(t)
	keys := []string{"html", "innerHTML", "script", "style", "onclick", "onload", "className"}
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			root := protocol.DeclarativeUINode{
				ID: "box", Type: protocol.UINodeStack,
				Props: testProps(t, fmt.Sprintf(`{%q:"x"}`, key)),
			}
			_, err := renderer.Render(root)
			if !errors.Is(err, ErrUnsafeProps) {
				t.Fatalf("key %q: error = %v, want ErrUnsafeProps", key, err)
			}
		})
	}
}

func TestRenderRejectsUnsupportedPropsAndBadValues(t *testing.T) {
	renderer := testRenderer(t)
	tests := []struct {
		name string
		node protocol.DeclarativeUINode
	}{
		{
			name: "unknown props key",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeStack, Props: testProps(t, `{"columns":[]}`)},
		},
		{
			name: "bad stack direction",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeStack, Props: testProps(t, `{"direction":"diagonal"}`)},
		},
		{
			name: "bad stack align",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeStack, Props: testProps(t, `{"align":"middle"}`)},
		},
		{
			name: "negative gap",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeStack, Props: testProps(t, `{"gap":-4}`)},
		},
		{
			name: "split ratio out of range",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeSplit, Props: testProps(t, `{"ratio":1.4}`)},
		},
		{
			name: "table without columns",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeTable, Props: testProps(t, `{"rows":[]}`)},
		},
		{
			name: "table row unknown column",
			node: protocol.DeclarativeUINode{
				ID: "box", Type: protocol.UINodeTable,
				Props: testProps(t, `{"columns":[{"key":"a","title":"A"}],"rows":[{"cells":{"b":"1"}}]}`),
			},
		},
		{
			name: "duplicate table column",
			node: protocol.DeclarativeUINode{
				ID: "box", Type: protocol.UINodeTable,
				Props: testProps(t, `{"columns":[{"key":"a","title":"A"},{"key":"a","title":"B"}]}`),
			},
		},
		{
			name: "code view without lines",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeCodeView, Props: testProps(t, `{"language":"go"}`)},
		},
		{
			name: "bad badge tone",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeBadge, Text: "x", Props: testProps(t, `{"tone":"rainbow"}`)},
		},
		{
			name: "bad button variant",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeButton, Text: "Go", ActionID: "act_go", Props: testProps(t, `{"variant":"gradient"}`)},
		},
		{
			name: "form without fields",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeForm, ActionID: "act_save", Props: testProps(t, `{"submitLabel":"Save"}`)},
		},
		{
			name: "form duplicate field",
			node: protocol.DeclarativeUINode{
				ID: "box", Type: protocol.UINodeForm, ActionID: "act_save",
				Props: testProps(t, `{"fields":[{"name":"a"},{"name":"a"}]}`),
			},
		},
		{
			name: "form select without options",
			node: protocol.DeclarativeUINode{
				ID: "box", Type: protocol.UINodeForm, ActionID: "act_save",
				Props: testProps(t, `{"fields":[{"name":"mode","kind":"select"}]}`),
			},
		},
		{
			name: "form bad field kind",
			node: protocol.DeclarativeUINode{
				ID: "box", Type: protocol.UINodeForm, ActionID: "act_save",
				Props: testProps(t, `{"fields":[{"name":"mode","kind":"slider"}]}`),
			},
		},
		{
			name: "hex canvas duplicate coordinate",
			node: protocol.DeclarativeUINode{
				ID: "box", Type: protocol.UINodeHexCanvas,
				Props: testProps(t, `{"tiles":[{"q":0,"r":0},{"q":0,"r":0}]}`),
			},
		},
		{
			name: "badge without text",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeBadge},
		},
		{
			name: "button without text",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeButton, ActionID: "act_go"},
		},
		{
			name: "button without action",
			node: protocol.DeclarativeUINode{ID: "box", Type: protocol.UINodeButton, Text: "Go"},
		},
		{
			name: "unknown node type",
			node: protocol.DeclarativeUINode{ID: "box", Type: "carousel"},
		},
		{
			name: "empty node id",
			node: protocol.DeclarativeUINode{ID: "", Type: protocol.UINodeStack},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := renderer.Render(test.node); err == nil {
				t.Fatalf("%s must be rejected", test.name)
			}
		})
	}
}

func TestRenderRejectsDuplicateNodeIDs(t *testing.T) {
	renderer := testRenderer(t)
	root := protocol.DeclarativeUINode{
		ID: "root", Type: protocol.UINodeStack,
		Children: []protocol.DeclarativeUINode{
			{ID: "dup", Type: protocol.UINodeBadge, Text: "one"},
			{ID: "dup", Type: protocol.UINodeBadge, Text: "two"},
		},
	}
	_, err := renderer.Render(root)
	if err == nil || !strings.Contains(err.Error(), "duplicate node id") {
		t.Fatalf("error = %v, want duplicate node id", err)
	}
}

func TestValidateAssetPath(t *testing.T) {
	tests := []struct {
		path string
		ok   bool
	}{
		{path: "", ok: true},
		{path: "heading.svg", ok: true},
		{path: "previews/run/index.html", ok: true},
		{path: "../escape.svg", ok: false},
		{path: "nested/../../escape.svg", ok: false},
		{path: "/absolute.svg", ok: false},
		{path: "https://example.test/x.svg", ok: false},
		{path: "bad path.svg", ok: true},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			err := ValidateAssetPath("props.assetPath", test.path)
			if test.ok && err != nil {
				t.Fatalf("path %q rejected: %v", test.path, err)
			}
			if !test.ok && !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("path %q: error = %v, want ErrUnsafePath", test.path, err)
			}
		})
	}
}
