package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// uiFixtureDir writes a plugin directory carrying one icon asset.
func uiFixtureDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "assets", "icon.svg"), iconAssetSVG)
	return dir
}

// validUITree exercises every declarative primitive the host accepts.
func validUITree() protocol.DeclarativeUINode {
	return protocol.DeclarativeUINode{
		ID:    "root",
		Type:  protocol.UINodeSplit,
		Props: json.RawMessage(`{"ratio":[1,2]}`),
		Children: []protocol.DeclarativeUINode{
			{ID: "stack", Type: protocol.UINodeStack, Props: json.RawMessage(`{"gap":8}`)},
			{ID: "list", Type: protocol.UINodeList, Props: json.RawMessage(`{"icon":"assets/icon.svg"}`)},
			{ID: "table", Type: protocol.UINodeTable},
			{ID: "code", Type: protocol.UINodeCodeView, Text: "func main() {}"},
			{ID: "badge", Type: protocol.UINodeBadge, Text: "All good"},
			{ID: "button", Type: protocol.UINodeButton, Text: "Run", ActionID: "hello.greet"},
			{ID: "form", Type: protocol.UINodeForm, Props: json.RawMessage(`{"fields":[{"name":"title"}]}`)},
			{ID: "hex", Type: protocol.UINodeHexCanvas, Props: json.RawMessage(`{"rows":3}`)},
		},
	}
}

// TestValidateUINodeAcceptsTheDeclarativeSchema proves a well formed tree over
// every primitive passes.
func TestValidateUINodeAcceptsTheDeclarativeSchema(t *testing.T) {
	if err := ValidateUINode(validUITree(), uiFixtureDir(t)); err != nil {
		t.Fatalf("ValidateUINode() error = %v", err)
	}
	if err := ValidateUINode(validUITree(), ""); err != nil {
		t.Fatalf("ValidateUINode() without a plugin directory error = %v", err)
	}
	empty := protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeStack, Text: "line\nbreak"}
	if err := ValidateUINode(empty, ""); err != nil {
		t.Fatalf("ValidateUINode() rejected legitimate whitespace: %v", err)
	}
}

// TestValidateUINodeRejectsSchemaViolations is the table of trees the host
// refuses.
func TestValidateUINodeRejectsSchemaViolations(t *testing.T) {
	dir := uiFixtureDir(t)
	depth := func(levels int) protocol.DeclarativeUINode {
		node := protocol.DeclarativeUINode{ID: "leaf", Type: protocol.UINodeBadge, Text: "deep"}
		for i := 0; i < levels-1; i++ {
			node = protocol.DeclarativeUINode{ID: "stack", Type: protocol.UINodeStack, Children: []protocol.DeclarativeUINode{node}}
		}
		return node
	}
	many := protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeStack, Text: "wide"}
	for i := 0; i < maxUINodes+1; i++ {
		many.Children = append(many.Children, protocol.DeclarativeUINode{
			ID:   "child",
			Type: protocol.UINodeBadge,
		})
	}

	emojiProps, err := json.Marshal(map[string]string{"label": "ship \U0001F680"})
	if err != nil {
		t.Fatalf("encoding the emoji prop: %v", err)
	}

	cases := []struct {
		name     string
		node     protocol.DeclarativeUINode
		wantErr  error
		wantText string
	}{
		{
			name:    "unknown primitive",
			node:    protocol.DeclarativeUINode{ID: "root", Type: "html", Text: "hi"},
			wantErr: ErrUIContract,
		},
		{
			name:    "button without an action",
			node:    protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeButton, Text: "Run"},
			wantErr: ErrUIContract,
		},
		{
			name:    "missing id",
			node:    protocol.DeclarativeUINode{Type: protocol.UINodeStack},
			wantErr: ErrUIContract,
		},
		{
			name:     "depth beyond the limit",
			node:     depth(protocol.MaxDeclarativeUIDepth + 1),
			wantErr:  ErrUIContract,
			wantText: "nesting depth",
		},
		{
			name:     "node count beyond the limit",
			node:     many,
			wantErr:  ErrUIContract,
			wantText: "maximum",
		},
		{
			name: "raw markup prop",
			node: protocol.DeclarativeUINode{
				ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"html":"<b>hi</b>"}`),
			},
			wantErr:  ErrUIContract,
			wantText: "raw markup",
		},
		{
			name: "script prop",
			node: protocol.DeclarativeUINode{
				ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"script":"alert(1)"}`),
			},
			wantErr:  ErrUIContract,
			wantText: "scripts",
		},
		{
			name: "inline event handler prop",
			node: protocol.DeclarativeUINode{
				ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"onClick":"doThing()"}`),
			},
			wantErr:  ErrUIContract,
			wantText: "inline event handlers",
		},
		{
			name: "inline style prop",
			node: protocol.DeclarativeUINode{
				ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"style":"color:red"}`),
			},
			wantErr:  ErrUIContract,
			wantText: "inline styles",
		},
		{
			name: "markup in a prop value",
			node: protocol.DeclarativeUINode{
				ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"tooltip":"<script>x</script>"}`),
			},
			wantErr:  ErrUIContract,
			wantText: "<script",
		},
		{
			name: "javascript url in a prop value",
			node: protocol.DeclarativeUINode{
				ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"href":"javascript:alert(1)"}`),
			},
			wantErr:  ErrUIContract,
			wantText: "javascript:",
		},
		{
			name: "inline handler inside a prop value",
			node: protocol.DeclarativeUINode{
				ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"hint":"onclick=doThing()"}`),
			},
			wantErr:  ErrUIContract,
			wantText: "inline event handler",
		},
		{
			name:     "props that are not an object",
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`"text"`)},
			wantErr:  ErrUIContract,
			wantText: "props",
		},
		{
			name:     "emoji in text",
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeBadge, Text: "Launch \U0001F680"},
			wantErr:  ErrUIContract,
			wantText: "emoji",
		},
		{
			name:     "pictograph in text",
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeBadge, Text: "Done \u2605"},
			wantErr:  ErrUIContract,
			wantText: "emoji",
		},
		{
			name:     "emoji in a prop value",
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeStack, Props: emojiProps},
			wantErr:  ErrUIContract,
			wantText: "emoji",
		},
		{
			name:     "control character in text",
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeBadge, Text: "bell \u0007"},
			wantErr:  ErrUIContract,
			wantText: "control",
		},
		{
			name:     "text beyond the size limit",
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeCodeView, Text: strings.Repeat("x", maxUITextBytes+1)},
			wantErr:  ErrUIContract,
			wantText: "longer than",
		},
		{
			name:     "icon that traverses out of the plugin",
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"icon":"../../etc/passwd"}`)},
			wantErr:  ErrUnsafePath,
			wantText: "icon",
		},
		{
			name:     "icon that is an absolute path",
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"iconPath":"/etc/passwd"}`)},
			wantErr:  ErrUnsafePath,
			wantText: "iconPath",
		},
		{
			name:     "icon that does not exist",
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"icon":"assets/absent.svg"}`)},
			wantErr:  ErrUIContract,
			wantText: "icon",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateUINode(tc.node, dir)
			if err == nil {
				t.Fatal("ValidateUINode() = nil error, want a rejection")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantText != "" && !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("error = %v, want it to mention %q", err, tc.wantText)
			}
		})
	}
}

// TestValidateUINodeRefusesArtworkOutsideThePlugin proves an icon that is a
// symlink pointing out of the plugin directory is refused.
func TestValidateUINodeRefusesArtworkOutsideThePlugin(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "plugin")
	writeTestFile(t, filepath.Join(dir, "assets", "icon.svg"), iconAssetSVG)
	outside := filepath.Join(root, "outside.svg")
	writeTestFile(t, outside, iconAssetSVG)
	if err := os.Symlink(outside, filepath.Join(dir, "assets", "escape.svg")); err != nil {
		t.Fatalf("creating the asset symlink: %v", err)
	}
	node := protocol.DeclarativeUINode{
		ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"icon":"assets/escape.svg"}`),
	}
	err := ValidateUINode(node, dir)
	if !errors.Is(err, ErrPathEscape) {
		t.Fatalf("ValidateUINode() error = %v, want ErrPathEscape", err)
	}
}

// TestValidateUINodeAcceptsReferencedIcons proves an icon inside the plugin is
// resolved and accepted.
func TestValidateUINodeAcceptsReferencedIcons(t *testing.T) {
	dir := uiFixtureDir(t)
	node := protocol.DeclarativeUINode{
		ID:    "root",
		Type:  protocol.UINodeStack,
		Props: json.RawMessage(`{"icon":"assets/icon.svg","children":[{"iconPath":"assets/icon.svg"}]}`),
	}
	if err := ValidateUINode(node, dir); err != nil {
		t.Fatalf("ValidateUINode() error = %v", err)
	}
}

// TestDiffUINodeReportsIncrementalChanges is the table of patch operations the
// clients apply.
func TestDiffUINodeReportsIncrementalChanges(t *testing.T) {
	base := protocol.DeclarativeUINode{
		ID:    "root",
		Type:  protocol.UINodeStack,
		Text:  "hello",
		Props: json.RawMessage(`{"gap":8}`),
		Children: []protocol.DeclarativeUINode{
			{ID: "badge", Type: protocol.UINodeBadge, Text: "one"},
			{ID: "action", Type: protocol.UINodeButton, Text: "Run", ActionID: "a"},
		},
	}

	t.Run("identical trees produce nothing", func(t *testing.T) {
		clone := base
		if patches := DiffUINode(&clone, &base); len(patches) != 0 {
			t.Fatalf("patches = %+v, want none", patches)
		}
	})

	t.Run("root text change", func(t *testing.T) {
		next := base
		next.Text = "goodbye"
		patches := DiffUINode(&base, &next)
		if len(patches) != 1 || patches[0].Op != UIPatchSetText || patches[0].Path != "" || patches[0].Text != "goodbye" {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("child text change names the node", func(t *testing.T) {
		next := base
		next.Children = append([]protocol.DeclarativeUINode(nil), base.Children...)
		next.Children[0].Text = "two"
		patches := DiffUINode(&base, &next)
		if len(patches) != 1 || patches[0].Op != UIPatchSetText || patches[0].Path != "children[0]" {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("prop change", func(t *testing.T) {
		next := base
		next.Props = json.RawMessage(`{"gap":16}`)
		patches := DiffUINode(&base, &next)
		if len(patches) != 1 || patches[0].Op != UIPatchSetProps || patches[0].Path != "" {
			t.Fatalf("patches = %+v", patches)
		}
		if string(patches[0].Props) != `{"gap":16}` {
			t.Fatalf("props = %s", patches[0].Props)
		}
	})

	t.Run("equal props with different formatting produce nothing", func(t *testing.T) {
		next := base
		next.Props = json.RawMessage(`{ "gap" : 8 }`)
		if patches := DiffUINode(&base, &next); len(patches) != 0 {
			t.Fatalf("patches = %+v, want none", patches)
		}
	})

	t.Run("action change", func(t *testing.T) {
		next := base
		next.Children = append([]protocol.DeclarativeUINode(nil), base.Children...)
		next.Children[1].ActionID = "b"
		patches := DiffUINode(&base, &next)
		if len(patches) != 1 || patches[0].Op != UIPatchSetAction || patches[0].Path != "children[1]" ||
			patches[0].ActionID != "b" {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("node type change replaces the subtree", func(t *testing.T) {
		next := base
		next.Children = append([]protocol.DeclarativeUINode(nil), base.Children...)
		next.Children[0].Type = protocol.UINodeList
		patches := DiffUINode(&base, &next)
		if len(patches) != 1 || patches[0].Op != UIPatchReplace || patches[0].Path != "children[0]" {
			t.Fatalf("patches = %+v", patches)
		}
		if patches[0].Node == nil || patches[0].Node.Type != protocol.UINodeList {
			t.Fatalf("replacement node = %+v", patches[0].Node)
		}
	})

	t.Run("node id change replaces the subtree", func(t *testing.T) {
		next := base
		next.Children = append([]protocol.DeclarativeUINode(nil), base.Children...)
		next.Children[1].ID = "other"
		patches := DiffUINode(&base, &next)
		if len(patches) != 1 || patches[0].Op != UIPatchReplace || patches[0].Path != "children[1]" {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("appended child", func(t *testing.T) {
		next := base
		next.Children = append(append([]protocol.DeclarativeUINode(nil), base.Children...),
			protocol.DeclarativeUINode{ID: "extra", Type: protocol.UINodeBadge, Text: "three"})
		patches := DiffUINode(&base, &next)
		if len(patches) != 1 || patches[0].Op != UIPatchInsertChild || patches[0].Index != 2 || patches[0].Path != "" {
			t.Fatalf("patches = %+v", patches)
		}
		if patches[0].Node == nil || patches[0].Node.ID != "extra" {
			t.Fatalf("inserted node = %+v", patches[0].Node)
		}
	})

	t.Run("removed child", func(t *testing.T) {
		next := base
		next.Children = base.Children[:1]
		patches := DiffUINode(&base, &next)
		if len(patches) != 1 || patches[0].Op != UIPatchRemoveChild || patches[0].Index != 1 {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("first render replaces the root", func(t *testing.T) {
		patches := DiffUINode(nil, &base)
		if len(patches) != 1 || patches[0].Op != UIPatchReplace || patches[0].Path != "" {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("patch nodes are copies", func(t *testing.T) {
		next := base
		next.Children = append([]protocol.DeclarativeUINode(nil), base.Children...)
		next.Children[0].Text = "changed"
		patches := DiffUINode(&base, &next)
		next.Children[0].Text = "mutated later"
		if patches[0].Text != "changed" {
			t.Fatalf("patch = %+v, want an immutable copy", patches[0])
		}
	})
}

// TestUIBridgePublishesPatchesOnTheEventStream proves the bridge publishes the
// diff of each render and stays quiet when nothing changed.
func TestUIBridgePublishesPatchesOnTheEventStream(t *testing.T) {
	sink := &recordingSink{}
	bridge := NewUIBridge(NewAuditor(sink))
	ctx := context.Background()
	first := validUITree()
	patches, err := bridge.Apply(ctx, "com.example.hello", "hello-surface", &first, "")
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(patches) != 1 || patches[0].Op != UIPatchReplace {
		t.Fatalf("first patches = %+v, want one replace", patches)
	}
	if sink.Count(EventPluginUIPatched) != 1 {
		t.Fatalf("audit events = %v, want one patch report", sink.Kinds())
	}

	unchanged := validUITree()
	patches, err = bridge.Apply(ctx, "com.example.hello", "hello-surface", &unchanged, "")
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(patches) != 0 {
		t.Fatalf("patches = %+v, want none for an unchanged tree", patches)
	}
	if sink.Count(EventPluginUIPatched) != 1 {
		t.Fatalf("audit events = %v, want no extra patch report", sink.Kinds())
	}

	changed := validUITree()
	changed.Children[4].Text = "Changed"
	patches, err = bridge.Apply(ctx, "com.example.hello", "hello-surface", &changed, "")
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(patches) != 1 || patches[0].Op != UIPatchSetText || patches[0].Path != "children[4]" {
		t.Fatalf("patches = %+v", patches)
	}
	payloads := sink.Payloads(t, EventPluginUIPatched)
	last := payloads[len(payloads)-1]
	if last["pluginId"] != "com.example.hello" || last["surfaceId"] != "hello-surface" {
		t.Fatalf("patch payload = %+v", last)
	}
	if count, ok := last["count"].(float64); !ok || count != 1 {
		t.Fatalf("patch count = %v, want 1", last["count"])
	}
}

// TestUIBridgeRefusesAnInvalidTree proves a rejected tree never becomes the
// baseline and never reaches the clients.
func TestUIBridgeRefusesAnInvalidTree(t *testing.T) {
	sink := &recordingSink{}
	bridge := NewUIBridge(NewAuditor(sink))
	invalid := protocol.DeclarativeUINode{ID: "root", Type: "html", Text: "nope"}
	if _, err := bridge.Apply(context.Background(), "com.example.hello", "hello-surface", &invalid, ""); !errors.Is(err, ErrUIContract) {
		t.Fatalf("Apply() error = %v, want ErrUIContract", err)
	}
	if sink.Count(EventPluginUIPatched) != 0 {
		t.Fatalf("audit events = %v, want none", sink.Kinds())
	}
	valid := validUITree()
	patches, err := bridge.Apply(context.Background(), "com.example.hello", "hello-surface", &valid, "")
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(patches) != 1 || patches[0].Op != UIPatchReplace {
		t.Fatalf("patches = %+v, want a full replace after a refused tree", patches)
	}
}

// TestUIBridgeResetForgetsOnePlugin proves unloading one plugin clears its
// baseline without touching another plugin's surfaces.
func TestUIBridgeResetForgetsOnePlugin(t *testing.T) {
	sink := &recordingSink{}
	bridge := NewUIBridge(NewAuditor(sink))
	ctx := context.Background()
	tree := validUITree()
	if _, err := bridge.Apply(ctx, "com.example.first", "surface", &tree, ""); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if _, err := bridge.Apply(ctx, "com.example.second", "surface", &tree, ""); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	bridge.Reset("com.example.first")

	reloaded := validUITree()
	patches, err := bridge.Apply(ctx, "com.example.first", "surface", &reloaded, "")
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(patches) != 1 || patches[0].Op != UIPatchReplace {
		t.Fatalf("patches = %+v, want a fresh baseline after Reset", patches)
	}
	patches, err = bridge.Apply(ctx, "com.example.second", "surface", &tree, "")
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(patches) != 0 {
		t.Fatalf("patches = %+v, want the second plugin's baseline to survive", patches)
	}
}

// TestUIBridgeApplyNilForgetsTheSurface proves a nil tree drops the baseline
// without publishing anything.
func TestUIBridgeApplyNilForgetsTheSurface(t *testing.T) {
	sink := &recordingSink{}
	bridge := NewUIBridge(NewAuditor(sink))
	ctx := context.Background()
	tree := validUITree()
	if _, err := bridge.Apply(ctx, "com.example.first", "surface", &tree, ""); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	patches, err := bridge.Apply(ctx, "com.example.first", "surface", nil, "")
	if err != nil || len(patches) != 0 {
		t.Fatalf("Apply(nil) = %+v, %v", patches, err)
	}
	if sink.Count(EventPluginUIPatched) != 1 {
		t.Fatalf("audit events = %v, want only the first render", sink.Kinds())
	}
	again := validUITree()
	patches, err = bridge.Apply(ctx, "com.example.first", "surface", &again, "")
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(patches) != 1 || patches[0].Op != UIPatchReplace {
		t.Fatalf("patches = %+v, want a fresh baseline", patches)
	}
}

// TestDefaultSandboxLimitsAreNotEmpty proves every bound has a usable default
// so an unconfigured host never lifts a limit.
func TestDefaultSandboxLimitsAreNotEmpty(t *testing.T) {
	limits := DefaultSandboxLimits().WithDefaults()
	if limits.Timeout <= 0 || limits.MaxHostCalls <= 0 || limits.MaxOutputBytes <= 0 ||
		limits.MaxSourceBytes <= 0 || limits.MaxCallStack <= 0 || limits.MaxLogEntries <= 0 {
		t.Fatalf("defaults = %+v, want every bound set", limits)
	}
	if filled := (SandboxLimits{}).WithDefaults(); filled != limits {
		t.Fatalf("WithDefaults() = %+v, want %+v", filled, limits)
	}
	partial := SandboxLimits{Timeout: time.Second}.WithDefaults()
	if partial.Timeout != time.Second || partial.MaxHostCalls != limits.MaxHostCalls {
		t.Fatalf("partial = %+v, want the set field kept and the rest defaulted", partial)
	}
}
