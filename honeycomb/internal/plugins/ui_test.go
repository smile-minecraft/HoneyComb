package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	for i := 0; i < protocol.MaxUITreeNodes+1; i++ {
		many.Children = append(many.Children, protocol.DeclarativeUINode{
			ID:   fmt.Sprintf("child-%d", i),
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
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeCodeView, Text: strings.Repeat("x", protocol.MaxUITextBytes+1)},
			wantErr:  ErrUIContract,
			wantText: "longer than",
		},
		{
			name:     "icon that traverses out of the plugin",
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"icon":"../../etc/passwd"}`)},
			wantErr:  ErrUIContract,
			wantText: "icon",
		},
		{
			name:     "icon that is an absolute path",
			node:     protocol.DeclarativeUINode{ID: "root", Type: protocol.UINodeStack, Props: json.RawMessage(`{"iconPath":"/etc/passwd"}`)},
			wantErr:  ErrUIContract,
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
		if patches := DiffUINode(&clone, &base); patches.Len() != 0 {
			t.Fatalf("patches = %+v, want none", patches)
		}
	})

	t.Run("root text change", func(t *testing.T) {
		next := base
		next.Text = "goodbye"
		patches := DiffUINode(&base, &next)
		if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpSetText || patches.Ops[0].NodeID != "root" ||
			patches.Ops[0].Text == nil || *patches.Ops[0].Text != "goodbye" {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("child text change names the node", func(t *testing.T) {
		next := base
		next.Children = append([]protocol.DeclarativeUINode(nil), base.Children...)
		next.Children[0].Text = "two"
		patches := DiffUINode(&base, &next)
		if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpSetText || patches.Ops[0].NodeID != "badge" {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("prop change", func(t *testing.T) {
		next := base
		next.Props = json.RawMessage(`{"gap":16}`)
		patches := DiffUINode(&base, &next)
		if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpSetProps || patches.Ops[0].NodeID != "root" {
			t.Fatalf("patches = %+v", patches)
		}
		if string(patches.Ops[0].Props) != `{"gap":16}` {
			t.Fatalf("props = %s", patches.Ops[0].Props)
		}
	})

	t.Run("equal props with different formatting produce nothing", func(t *testing.T) {
		next := base
		next.Props = json.RawMessage(`{ "gap" : 8 }`)
		if patches := DiffUINode(&base, &next); patches.Len() != 0 {
			t.Fatalf("patches = %+v, want none", patches)
		}
	})

	t.Run("action change", func(t *testing.T) {
		next := base
		next.Children = append([]protocol.DeclarativeUINode(nil), base.Children...)
		next.Children[1].ActionID = "b"
		patches := DiffUINode(&base, &next)
		if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpSetAction || patches.Ops[0].NodeID != "action" ||
			patches.Ops[0].ActionID == nil || *patches.Ops[0].ActionID != "b" {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("node type change replaces the subtree", func(t *testing.T) {
		next := base
		next.Children = append([]protocol.DeclarativeUINode(nil), base.Children...)
		next.Children[0].Type = protocol.UINodeList
		patches := DiffUINode(&base, &next)
		if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpReplace || patches.Ops[0].NodeID != "badge" {
			t.Fatalf("patches = %+v", patches)
		}
		if patches.Ops[0].Node == nil || patches.Ops[0].Node.Type != protocol.UINodeList {
			t.Fatalf("replacement node = %+v", patches.Ops[0].Node)
		}
	})

	t.Run("node id change replaces the subtree", func(t *testing.T) {
		next := base
		next.Children = append([]protocol.DeclarativeUINode(nil), base.Children...)
		next.Children[1].ID = "other"
		patches := DiffUINode(&base, &next)
		if patches.Len() != 2 || patches.Ops[0].Op != protocol.UIPatchOpRemove || patches.Ops[0].NodeID != "action" ||
			patches.Ops[1].Op != protocol.UIPatchOpInsert || patches.Ops[1].ParentID != "root" ||
			patches.Ops[1].Node == nil || patches.Ops[1].Node.ID != "other" {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("appended child", func(t *testing.T) {
		next := base
		next.Children = append(append([]protocol.DeclarativeUINode(nil), base.Children...),
			protocol.DeclarativeUINode{ID: "extra", Type: protocol.UINodeBadge, Text: "three"})
		patches := DiffUINode(&base, &next)
		if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpInsert || patches.Ops[0].ParentID != "root" ||
			patches.Ops[0].Index == nil || *patches.Ops[0].Index != 2 {
			t.Fatalf("patches = %+v", patches)
		}
		if patches.Ops[0].Node == nil || patches.Ops[0].Node.ID != "extra" {
			t.Fatalf("inserted node = %+v", patches.Ops[0].Node)
		}
	})

	t.Run("removed child", func(t *testing.T) {
		next := base
		next.Children = base.Children[:1]
		patches := DiffUINode(&base, &next)
		if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpRemove || patches.Ops[0].NodeID != "action" {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("reordered children remove and re-insert", func(t *testing.T) {
		next := base
		next.Children = []protocol.DeclarativeUINode{base.Children[1], base.Children[0]}
		patches := DiffUINode(&base, &next)
		if patches.Len() != 4 {
			t.Fatalf("patches = %+v, want two removals and two inserts", patches)
		}
		for i, wantID := range []string{"badge", "action"} {
			if op := patches.Ops[i]; op.Op != protocol.UIPatchOpRemove || op.NodeID != wantID {
				t.Fatalf("patches.Ops[%d] = %+v, want a removal of %s", i, op, wantID)
			}
		}
		for i, wantID := range []string{"action", "badge"} {
			op := patches.Ops[2+i]
			if op.Op != protocol.UIPatchOpInsert || op.ParentID != "root" || op.Index == nil || *op.Index != i ||
				op.Node == nil || op.Node.ID != wantID {
				t.Fatalf("patches.Ops[%d] = %+v, want an insert of %s at %d", 2+i, op, wantID, i)
			}
		}
	})

	t.Run("first render replaces the root", func(t *testing.T) {
		patches := DiffUINode(nil, &base)
		if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpReplace || patches.Ops[0].NodeID != "root" {
			t.Fatalf("patches = %+v", patches)
		}
	})

	t.Run("patch nodes are copies", func(t *testing.T) {
		next := base
		next.Children = append([]protocol.DeclarativeUINode(nil), base.Children...)
		next.Children[0].Text = "changed"
		patches := DiffUINode(&base, &next)
		next.Children[0].Text = "mutated later"
		if patches.Ops[0].Text == nil || *patches.Ops[0].Text != "changed" {
			t.Fatalf("patch = %+v, want an immutable copy", patches.Ops[0])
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
	if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpReplace {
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
	if patches.Len() != 0 {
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
	if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpSetText || patches.Ops[0].NodeID != "badge" {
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
	patchesPayload, ok := last["patches"].(map[string]any)
	if !ok {
		t.Fatalf("patches payload = %+v, want a nodeID patch object", last["patches"])
	}
	ops, ok := patchesPayload["ops"].([]any)
	if !ok || len(ops) != 1 {
		t.Fatalf("patch ops = %+v, want one operation", patchesPayload["ops"])
	}
	op, ok := ops[0].(map[string]any)
	if !ok || op["nodeId"] != "badge" {
		t.Fatalf("patch op = %+v, want nodeId badge", ops[0])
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
	if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpReplace {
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
	if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpReplace {
		t.Fatalf("patches = %+v, want a fresh baseline after Reset", patches)
	}
	patches, err = bridge.Apply(ctx, "com.example.second", "surface", &tree, "")
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if patches.Len() != 0 {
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
	if err != nil || patches.Len() != 0 {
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
	if patches.Len() != 1 || patches.Ops[0].Op != protocol.UIPatchOpReplace {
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

// TestDiffUINodeRoundTripsThroughApplyUIPatch proves every generated patch
// turns the previous tree into the next one when a client applies it with the
// nodeID operations of the protocol.
func TestDiffUINodeRoundTripsThroughApplyUIPatch(t *testing.T) {
	base := protocol.DeclarativeUINode{
		ID:    "root",
		Type:  protocol.UINodeStack,
		Text:  "hello",
		Props: json.RawMessage(`{"gap":8}`),
		Children: []protocol.DeclarativeUINode{
			{ID: "badge", Type: protocol.UINodeBadge, Text: "one"},
			{ID: "action", Type: protocol.UINodeButton, Text: "Run", ActionID: "a"},
			{ID: "tail", Type: protocol.UINodeBadge, Text: "tail"},
		},
	}
	sibling := func(t *testing.T, mutate func(*protocol.DeclarativeUINode)) protocol.DeclarativeUINode {
		t.Helper()
		next := base.Clone()
		mutate(&next)
		return next
	}
	cases := map[string]func(*protocol.DeclarativeUINode){
		"unchanged": func(*protocol.DeclarativeUINode) {},
		"root text": func(n *protocol.DeclarativeUINode) { n.Text = "goodbye" },
		"root props": func(n *protocol.DeclarativeUINode) {
			n.Props = json.RawMessage(`{"gap":16}`)
		},
		"child text": func(n *protocol.DeclarativeUINode) { n.Children[0].Text = "two" },
		"child action": func(n *protocol.DeclarativeUINode) {
			n.Children[1].ActionID = "b"
			n.Children[1].Text = "Go"
		},
		"appended child": func(n *protocol.DeclarativeUINode) {
			n.Children = append(n.Children, protocol.DeclarativeUINode{ID: "extra", Type: protocol.UINodeBadge, Text: "three"})
		},
		"inserted child": func(n *protocol.DeclarativeUINode) {
			n.Children = append([]protocol.DeclarativeUINode{{ID: "head", Type: protocol.UINodeBadge, Text: "head"}}, n.Children...)
		},
		"removed child": func(n *protocol.DeclarativeUINode) { n.Children = n.Children[:1] },
		"reordered children": func(n *protocol.DeclarativeUINode) {
			n.Children = []protocol.DeclarativeUINode{n.Children[2], n.Children[0], n.Children[1]}
		},
		"replaced type": func(n *protocol.DeclarativeUINode) { n.Children[0].Type = protocol.UINodeList },
		"renamed child": func(n *protocol.DeclarativeUINode) { n.Children[1].ID = "renamed" },
		"renamed root":  func(n *protocol.DeclarativeUINode) { n.ID = "other-root" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			next := sibling(t, mutate)
			patch := DiffUINode(&base, &next)
			if patch.Len() == 0 {
				if name != "unchanged" {
					t.Fatalf("DiffUINode() = %+v, want at least one operation", patch)
				}
				return
			}
			if err := patch.Validate(); err != nil {
				t.Fatalf("patch.Validate() error = %v for patch %+v", err, patch)
			}
			applied, err := protocol.ApplyUIPatch(base.Clone(), patch)
			if err != nil {
				t.Fatalf("ApplyUIPatch() error = %v for patch %+v", err, patch)
			}
			if !jsonValueEqual(mustJSON(t, applied), mustJSON(t, next)) {
				t.Fatalf("applied tree = %+v, want %+v", applied, next)
			}
		})
	}

	t.Run("nil previous renders the whole tree", func(t *testing.T) {
		patch := DiffUINode(nil, &base)
		if patch.Len() != 1 || patch.Ops[0].Op != protocol.UIPatchOpReplace || patch.Ops[0].NodeID != "root" {
			t.Fatalf("patch = %+v, want one replace of the root", patch)
		}
		if patch.Ops[0].Node == nil || !jsonValueEqual(mustJSON(t, *patch.Ops[0].Node), mustJSON(t, base)) {
			t.Fatalf("replacement node = %+v, want %+v", patch.Ops[0].Node, base)
		}
	})
}

// mustJSON encodes value as JSON for structural comparison in tests.
func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encoding %+v: %v", value, err)
	}
	return encoded
}
