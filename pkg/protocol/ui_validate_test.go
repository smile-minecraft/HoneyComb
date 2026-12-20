package protocol

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// uiEmoji returns a system emoji code point without embedding one in the source.
func uiEmoji() string { return string(rune(0x1F600)) }

// uiPropNode builds one node carrying raw props.
func uiPropNode(nodeType UINodeType, props string) DeclarativeUINode {
	node := DeclarativeUINode{ID: "child", Type: nodeType}
	if props != "" {
		node.Props = json.RawMessage(props)
	}
	return node
}

// uiTreeWith wraps node under a root stack so violations report child paths.
func uiTreeWith(node DeclarativeUINode) DeclarativeUINode {
	if node.ID == "" {
		node.ID = "child"
	}
	return DeclarativeUINode{
		ID:       "root",
		Type:     UINodeStack,
		Children: []DeclarativeUINode{node},
	}
}

// validGenUITree builds one tree that carries every GenUI primitive.
func validGenUITree() DeclarativeUINode {
	return DeclarativeUINode{
		ID:    "root",
		Type:  UINodeStack,
		Props: json.RawMessage(`{"gap":8}`),
		Children: []DeclarativeUINode{
			{ID: "n_split", Type: UINodeSplit},
			{ID: "n_list", Type: UINodeList},
			{ID: "n_table", Type: UINodeTable},
			{ID: "n_badge", Type: UINodeBadge, Text: "Swarm"},
			{ID: "n_button", Type: UINodeButton, Text: "Refresh", ActionID: "act_refresh"},
			{ID: "n_form", Type: UINodeForm},
			{ID: "n_hex", Type: UINodeHexCanvas},
			{
				ID:    "n_markdown",
				Type:  UINodeMarkdown,
				Props: json.RawMessage("{\"content\":\"# Plan\\n\\nTodo.\"}"),
			},
			{
				ID:    "n_callout",
				Type:  UINodeCallout,
				Props: json.RawMessage(`{"tone":"warning","title":"Heads up"}`),
			},
			{
				ID:    "n_metric",
				Type:  UINodeMetric,
				Props: json.RawMessage(`{"label":"Queued","value":"12","delta":"+3","trend":"up","tone":"success"}`),
			},
			{
				ID:    "n_progress",
				Type:  UINodeProgress,
				Props: json.RawMessage(`{"label":"Quota","percent":62.5,"markers":[50,100],"tone":"neutral"}`),
			},
			{
				ID:    "n_diff",
				Type:  UINodeDiffView,
				Props: json.RawMessage(`{"path":"pkg/a.go","oldText":"a","newText":"b","layout":"unified","language":"go"}`),
			},
			{
				ID:   "n_approval",
				Type: UINodeApproval,
				Props: json.RawMessage(
					`{"approvalId":"apr_1","title":"Merge","risk":"high","status":"pending","summary":"Merges the PR","approveActionId":"act_approve","rejectActionId":"act_reject"}`),
			},
			{
				ID:    "n_code",
				Type:  UINodeCodeView,
				Props: json.RawMessage(`{"language":"html","lines":["<svg onload=alert(1)>","<img src=x onerror=1>"]}`),
			},
			{
				ID:    "n_tabs",
				Type:  UINodeTabs,
				Props: json.RawMessage(`{"activeIndex":1,"labels":["Plan","Diff"]}`),
				Children: []DeclarativeUINode{
					{ID: "n_tab_plan", Type: UINodeList},
					{ID: "n_tab_diff", Type: UINodeList},
				},
			},
		},
	}
}

func TestUINodeTypeCoversPhaseOnePrimitives(t *testing.T) {
	want := []UINodeType{
		UINodeStack, UINodeSplit, UINodeList, UINodeTable, UINodeCodeView,
		UINodeBadge, UINodeButton, UINodeForm, UINodeHexCanvas,
		UINodeMarkdown, UINodeCallout, UINodeMetric, UINodeProgress,
		UINodeDiffView, UINodeApproval, UINodeTabs,
	}
	got := UINodeTypeValues()
	if len(got) != len(want) {
		t.Fatalf("declared %d node types, want %d", len(got), len(want))
	}
	for i, nodeType := range want {
		if got[i] != nodeType {
			t.Fatalf("node types[%d] = %q, want %q", i, got[i], nodeType)
		}
		if !nodeType.IsValid() {
			t.Fatalf("%q should be valid", nodeType)
		}
	}
	// The nine primitives shipped before the GenUI contract keep their wire
	// values, so existing plugin trees stay byte compatible.
	legacy := map[UINodeType]string{
		UINodeStack:     "stack",
		UINodeSplit:     "split",
		UINodeList:      "list",
		UINodeTable:     "table",
		UINodeCodeView:  "codeView",
		UINodeBadge:     "badge",
		UINodeButton:    "button",
		UINodeForm:      "form",
		UINodeHexCanvas: "hexCanvas",
	}
	for nodeType, wire := range legacy {
		if string(nodeType) != wire {
			t.Fatalf("%q wire value changed to %q", wire, string(nodeType))
		}
	}
}

func TestUIToneAccessors(t *testing.T) {
	assertEnumAccessors(t, uiTones, UIToneValues, UITone.IsValid, UITone.Validate)
	assertEnumAccessors(t, uiMetricTrends, UIMetricTrendValues, UIMetricTrend.IsValid, UIMetricTrend.Validate)
	assertEnumAccessors(t, uiDiffLayouts, UIDiffLayoutValues, UIDiffLayout.IsValid, UIDiffLayout.Validate)
	assertEnumAccessors(t, approvalRisks, ApprovalRiskValues, ApprovalRisk.IsValid, ApprovalRisk.Validate)
	assertEnumAccessors(t, uiPatchOps, UIPatchOpValues, UIPatchOp.IsValid, UIPatchOp.Validate)
	assertEnumAccessors(t, uiSurfaceKinds, UISurfaceKindValues, UISurfaceKind.IsValid, UISurfaceKind.Validate)
	assertEnumAccessors(t, uiActionTargets, UIActionTargetValues, UIActionTarget.IsValid, UIActionTarget.Validate)
	assertEnumAccessors(t, uiActionAckStatuses, UIActionAckStatusValues, UIActionAckStatus.IsValid, UIActionAckStatus.Validate)
	assertEnumAccessors(t, intellectTargetAreas, IntellectTargetAreaValues, IntellectTargetArea.IsValid, IntellectTargetArea.Validate)
}

func TestValidateUITreeAcceptsEveryPrimitive(t *testing.T) {
	tree := validGenUITree()
	requireValid(t, ValidateUITree(tree))

	seen := map[UINodeType]bool{}
	var walk func(n DeclarativeUINode)
	walk = func(n DeclarativeUINode) {
		seen[n.Type] = true
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(tree)
	if len(seen) != len(UINodeTypeValues()) {
		t.Fatalf("fixture covers %d node types, want %d", len(seen), len(UINodeTypeValues()))
	}

	// A tree built before the GenUI contract still validates unchanged.
	requireValid(t, ValidateUITree(validDeclarativeUINode()))
	requireValid(t, validDeclarativeUINode().Validate())
}

func TestValidateUITreeScreensVisibleText(t *testing.T) {
	cases := []struct {
		name  string
		text  string
		field string
	}{
		{name: "script marker", text: "<script>alert(1)</script>", field: "node.children[0].text"},
		{name: "closing script marker", text: "x</script>", field: "node.children[0].text"},
		{name: "inline handler", text: "onclick=go()", field: "node.children[0].text"},
		{name: "script url", text: "javascript:alert(1)", field: "node.children[0].text"},
		{name: "control character", text: "beep\x01", field: "node.children[0].text"},
		{name: "system emoji", text: "done " + uiEmoji(), field: "node.children[0].text"},
		{name: "invalid utf8", text: "bad \xff byte", field: "node.children[0].text"},
		{name: "too long", text: strings.Repeat("a", MaxUITextBytes+1), field: "node.children[0].text"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree := uiTreeWith(DeclarativeUINode{ID: "child", Type: UINodeBadge, Text: tc.text})
			requireFieldViolation(t, ValidateUITree(tree), tc.field)
		})
	}
	t.Run("plain text", func(t *testing.T) {
		tree := uiTreeWith(DeclarativeUINode{ID: "child", Type: UINodeBadge, Text: "Swarm"})
		requireValid(t, ValidateUITree(tree))
	})
}

func TestValidateUITreeLiteralSectionsKeepMarkup(t *testing.T) {
	markup := "<svg onload=alert(1)>"
	t.Run("codeView lines", func(t *testing.T) {
		node := uiPropNode(UINodeCodeView, fmt.Sprintf(`{"language":"html","lines":["%s","<img src=x onerror=1>","onclick=go()"]}`, markup))
		requireValid(t, ValidateUITree(uiTreeWith(node)))
	})
	t.Run("diffView revisions", func(t *testing.T) {
		node := uiPropNode(UINodeDiffView, fmt.Sprintf(
			`{"path":"pkg/ui.go","oldText":"%s","newText":"<img src=x onerror=1>","layout":"split"}`, markup))
		requireValid(t, ValidateUITree(uiTreeWith(node)))
	})
	t.Run("markdown fenced block", func(t *testing.T) {
		node := uiPropNode(UINodeMarkdown,
			"{\"content\":\"# Note\\n\\nInline \\u003cb\\u003ebold\\u003c/b\\u003e\\n\\n"+
				"\\u0060\\u0060\\u0060html\\n<script>alert(1)</script>\\n\\u0060\\u0060\\u0060\"}")
		requireValid(t, ValidateUITree(uiTreeWith(node)))
	})
	t.Run("markdown unclosed fence", func(t *testing.T) {
		node := uiPropNode(UINodeMarkdown,
			"{\"content\":\"\\u0060\\u0060\\u0060html\\n<script>alert(1)</script>\"}")
		requireValid(t, ValidateUITree(uiTreeWith(node)))
	})
}

func TestValidateUITreeMarkdownProseStaysStrict(t *testing.T) {
	node := uiPropNode(UINodeMarkdown,
		"{\"content\":\"# Note\\n\\nInline <script>alert(1)</script>\"}")
	err := ValidateUITree(uiTreeWith(node))
	requireFieldViolation(t, err, "node.children[0].props.content.prose")
}

func TestValidateUITreeLiteralSectionsRejectEmojiAndControl(t *testing.T) {
	cases := []struct {
		name     string
		nodeType UINodeType
		props    string
		field    string
	}{
		{
			name:     "code line emoji",
			nodeType: UINodeCodeView,
			props:    fmt.Sprintf(`{"lines":["const x = 1","%s"]}`, uiEmoji()),
			field:    "node.children[0].props.lines[1]",
		},
		{
			name:     "code line control character",
			nodeType: UINodeCodeView,
			props:    `{"lines":["bell \u0007"]}`,
			field:    "node.children[0].props.lines[0]",
		},
		{
			name:     "diff revision emoji",
			nodeType: UINodeDiffView,
			props:    fmt.Sprintf(`{"path":"a.go","oldText":"a","newText":"%s"}`, uiEmoji()),
			field:    "node.children[0].props.newText",
		},
		{
			name:     "markdown fence emoji",
			nodeType: UINodeMarkdown,
			props:    "{\"content\":\"\\u0060\\u0060\\u0060\\n" + uiEmoji() + "\\n\\u0060\\u0060\\u0060\"}",
			field:    "node.children[0].props.content.fence",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireFieldViolation(t, ValidateUITree(uiTreeWith(uiPropNode(tc.nodeType, tc.props))), tc.field)
		})
	}
}

func TestValidateUITreeRejectsDuplicateNodeID(t *testing.T) {
	tree := DeclarativeUINode{
		ID:   "root",
		Type: UINodeStack,
		Children: []DeclarativeUINode{
			{ID: "dup", Type: UINodeList},
			{ID: "dup", Type: UINodeList},
		},
	}
	requireFieldViolation(t, ValidateUITree(tree), "node.children[1].id")
}

func TestValidateUITreeRejectsMissingNodeID(t *testing.T) {
	tree := uiTreeWith(DeclarativeUINode{Type: UINodeList})
	tree.Children[0].ID = ""
	requireFieldViolation(t, ValidateUITree(tree), "node.children[0].id")
}

func TestValidateUITreeDepthLimit(t *testing.T) {
	requireValid(t, ValidateUITree(nestedUINode(MaxUITreeDepth)))
	requireFieldViolation(t, ValidateUITree(nestedUINode(MaxUITreeDepth+1)), "node")
}

func TestValidateUITreeNodeCountLimit(t *testing.T) {
	root := DeclarativeUINode{ID: "root", Type: UINodeList}
	root.Children = make([]DeclarativeUINode, MaxUITreeNodes)
	for i := range root.Children {
		root.Children[i] = DeclarativeUINode{ID: fmt.Sprintf("n%d", i), Type: UINodeBadge, Text: "x"}
	}
	err := ValidateUITree(root)
	requireFieldViolation(t, err, "node.children")
}

func TestValidateUITreeRejectsForbiddenPropKeys(t *testing.T) {
	cases := []struct {
		name  string
		props string
		field string
	}{
		{name: "html key", props: `{"html":"<b>x</b>"}`, field: "node.children[0].props.html"},
		{name: "inner html key", props: `{"innerHTML":"<b>x</b>"}`, field: "node.children[0].props.innerHTML"},
		{name: "inline handler key", props: `{"onclick":"go()"}`, field: "node.children[0].props.onclick"},
		{name: "nested html key", props: `{"options":{"html":"<b>x</b>"}}`, field: "node.children[0].props.options.html"},
		{name: "nested handler key", props: `{"options":{"onerror":"go()"}}`, field: "node.children[0].props.options.onerror"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireFieldViolation(t, ValidateUITree(uiTreeWith(uiPropNode(UINodeList, tc.props))), tc.field)
		})
	}
}

func TestValidateUITreeScreensStrictPropStrings(t *testing.T) {
	cases := []struct {
		name  string
		props string
		field string
	}{
		{name: "script marker", props: `{"label":"<script>x</script>"}`, field: "node.children[0].props.label"},
		{name: "script url", props: `{"label":"javascript:alert(1)"}`, field: "node.children[0].props.label"},
		{name: "inline handler", props: `{"label":"onclick=go()"}`, field: "node.children[0].props.label"},
		{name: "emoji", props: fmt.Sprintf(`{"label":"%s"}`, uiEmoji()), field: "node.children[0].props.label"},
		{name: "array element", props: fmt.Sprintf(`{"rows":[["ok","<script>x</script>","%s"]]}`, uiEmoji()), field: "node.children[0].props.rows[0][1]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireFieldViolation(t, ValidateUITree(uiTreeWith(uiPropNode(UINodeList, tc.props))), tc.field)
		})
	}
}

func TestValidateUITreeAssetPathContainment(t *testing.T) {
	valid := []string{
		`{"icon":"hex"}`,
		`{"icon":"icons/hex.svg"}`,
		`{"iconPath":"assets/icon.svg"}`,
		`{"assetPath":"webview/hexmap.html"}`,
	}
	for _, props := range valid {
		t.Run("valid "+props, func(t *testing.T) {
			requireValid(t, ValidateUITree(uiTreeWith(uiPropNode(UINodeList, props))))
		})
	}
	invalid := []struct {
		name  string
		props string
	}{
		{name: "parent escape", props: `{"assetPath":"../escape.png"}`},
		{name: "nested escape", props: `{"assetPath":"icons/../../escape.png"}`},
		{name: "absolute path", props: `{"icon":"/etc/passwd"}`},
		{name: "url", props: `{"icon":"https://example.test/icon.svg"}`},
		{name: "backslash", props: `{"iconPath":"icons\\hex.svg"}`},
		{name: "windows drive", props: `{"iconPath":"c:icons/hex.svg"}`},
		{name: "empty", props: `{"iconPath":"   "}`},
		{name: "surrounding whitespace", props: `{"iconPath":" icons/hex.svg"}`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateUITree(uiTreeWith(uiPropNode(UINodeList, tc.props))); err == nil {
				t.Fatalf("expected %s to be rejected", tc.props)
			}
		})
	}
}

func TestValidateUITreePrimitiveProps(t *testing.T) {
	cases := []struct {
		name     string
		nodeType UINodeType
		props    string
		children int
		field    string
	}{
		{name: "markdown without content", nodeType: UINodeMarkdown, props: `{}`, field: "node.children[0].props.content"},
		{name: "markdown with empty content", nodeType: UINodeMarkdown, props: `{"content":"  "}`, field: "node.children[0].props.content"},
		{name: "callout without tone", nodeType: UINodeCallout, props: `{"title":"x"}`, field: "node.children[0].props.tone"},
		{name: "callout with unknown tone", nodeType: UINodeCallout, props: `{"tone":"loud"}`, field: "node.children[0].props.tone"},
		{name: "callout with neutral tone", nodeType: UINodeCallout, props: `{"tone":"neutral"}`, field: "node.children[0].props.tone"},
		{name: "metric without label", nodeType: UINodeMetric, props: `{"value":"12"}`, field: "node.children[0].props.label"},
		{name: "metric without value", nodeType: UINodeMetric, props: `{"label":"Queued"}`, field: "node.children[0].props.value"},
		{name: "metric with unknown trend", nodeType: UINodeMetric, props: `{"label":"Queued","value":"12","trend":"sideways"}`, field: "node.children[0].props.trend"},
		{name: "metric with unknown tone", nodeType: UINodeMetric, props: `{"label":"Queued","value":"12","tone":"loud"}`, field: "node.children[0].props.tone"},
		{name: "progress without percent", nodeType: UINodeProgress, props: `{"label":"Quota"}`, field: "node.children[0].props.percent"},
		{name: "progress above hundred", nodeType: UINodeProgress, props: `{"label":"Quota","percent":101}`, field: "node.children[0].props.percent"},
		{name: "progress below zero", nodeType: UINodeProgress, props: `{"label":"Quota","percent":-1}`, field: "node.children[0].props.percent"},
		{name: "progress marker out of range", nodeType: UINodeProgress, props: `{"label":"Quota","percent":10,"markers":[50,120]}`, field: "node.children[0].props.markers[1]"},
		{name: "progress without label", nodeType: UINodeProgress, props: `{"percent":10}`, field: "node.children[0].props.label"},
		{name: "diff without path", nodeType: UINodeDiffView, props: `{"oldText":"a","newText":"b"}`, field: "node.children[0].props.path"},
		{name: "diff without old text", nodeType: UINodeDiffView, props: `{"path":"a.go","newText":"b"}`, field: "node.children[0].props.oldText"},
		{name: "diff without new text", nodeType: UINodeDiffView, props: `{"path":"a.go","oldText":"a"}`, field: "node.children[0].props.newText"},
		{name: "diff with unknown layout", nodeType: UINodeDiffView, props: `{"path":"a.go","oldText":"a","newText":"b","layout":"inline"}`, field: "node.children[0].props.layout"},
		{name: "approval without id", nodeType: UINodeApproval, props: `{"title":"Merge","risk":"low","status":"approved"}`, field: "node.children[0].props.approvalId"},
		{name: "approval without title", nodeType: UINodeApproval, props: `{"approvalId":"apr_1","risk":"low","status":"approved"}`, field: "node.children[0].props.title"},
		{name: "approval without risk", nodeType: UINodeApproval, props: `{"approvalId":"apr_1","title":"Merge","status":"approved"}`, field: "node.children[0].props.risk"},
		{name: "approval with unknown risk", nodeType: UINodeApproval, props: `{"approvalId":"apr_1","title":"Merge","risk":"extreme","status":"approved"}`, field: "node.children[0].props.risk"},
		{name: "approval without status", nodeType: UINodeApproval, props: `{"approvalId":"apr_1","title":"Merge","risk":"low"}`, field: "node.children[0].props.status"},
		{name: "approval with unknown status", nodeType: UINodeApproval, props: `{"approvalId":"apr_1","title":"Merge","risk":"low","status":"maybe"}`, field: "node.children[0].props.status"},
		{name: "pending approval without approve action", nodeType: UINodeApproval, props: `{"approvalId":"apr_1","title":"Merge","risk":"low","status":"pending","rejectActionId":"act_reject"}`, field: "node.children[0].props.approveActionId"},
		{name: "pending approval without reject action", nodeType: UINodeApproval, props: `{"approvalId":"apr_1","title":"Merge","risk":"low","status":"pending","approveActionId":"act_approve"}`, field: "node.children[0].props.rejectActionId"},
		{name: "tabs without active index", nodeType: UINodeTabs, props: `{"labels":["Plan","Diff"]}`, children: 2, field: "node.children[0].props.activeIndex"},
		{name: "tabs with too few labels", nodeType: UINodeTabs, props: `{"activeIndex":0,"labels":["Plan"]}`, children: 2, field: "node.children[0].props.labels"},
		{name: "tabs with too many labels", nodeType: UINodeTabs, props: `{"activeIndex":0,"labels":["Plan","Diff","Log"]}`, children: 2, field: "node.children[0].props.labels"},
		{name: "tabs with active index out of range", nodeType: UINodeTabs, props: `{"activeIndex":2,"labels":["Plan","Diff"]}`, children: 2, field: "node.children[0].props.activeIndex"},
		{name: "tabs with negative index", nodeType: UINodeTabs, props: `{"activeIndex":-1,"labels":["Plan"]}`, children: 1, field: "node.children[0].props.activeIndex"},
		{name: "tabs without labels", nodeType: UINodeTabs, props: `{"activeIndex":0}`, field: "node.children[0].props.labels"},
		{name: "leaf markdown with children", nodeType: UINodeMarkdown, props: `{"content":"ok"}`, children: 1, field: "node.children[0].children"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := uiPropNode(tc.nodeType, tc.props)
			for i := 0; i < tc.children; i++ {
				node.Children = append(node.Children, DeclarativeUINode{
					ID:   fmt.Sprintf("tab_%d", i),
					Type: UINodeList,
				})
			}
			requireFieldViolation(t, ValidateUITree(uiTreeWith(node)), tc.field)
		})
	}
}

func TestValidateUITreeAcceptsBoundaryPrimitiveProps(t *testing.T) {
	t.Run("progress at bounds", func(t *testing.T) {
		node := uiPropNode(UINodeProgress, `{"label":"Quota","percent":0,"markers":[0,100]}`)
		requireValid(t, ValidateUITree(uiTreeWith(node)))
		node = uiPropNode(UINodeProgress, `{"label":"Quota","percent":100}`)
		requireValid(t, ValidateUITree(uiTreeWith(node)))
	})
	t.Run("diff with empty revisions", func(t *testing.T) {
		node := uiPropNode(UINodeDiffView, `{"path":"new.go","oldText":"","newText":""}`)
		requireValid(t, ValidateUITree(uiTreeWith(node)))
	})
	t.Run("resolved approval without action ids", func(t *testing.T) {
		node := uiPropNode(UINodeApproval, `{"approvalId":"apr_1","title":"Merge","risk":"medium","status":"approved"}`)
		requireValid(t, ValidateUITree(uiTreeWith(node)))
	})
	t.Run("tabs with matching labels", func(t *testing.T) {
		node := uiPropNode(UINodeTabs, `{"activeIndex":0,"labels":["Plan"]}`)
		node.Children = []DeclarativeUINode{{ID: "tab_0", Type: UINodeList}}
		requireValid(t, ValidateUITree(uiTreeWith(node)))
	})
}

func TestValidateUITreeButtonRequiresActionID(t *testing.T) {
	node := uiPropNode(UINodeButton, "")
	node.Text = "Refresh"
	requireFieldViolation(t, ValidateUITree(uiTreeWith(node)), "node.children[0].actionId")
}

func TestValidateUITreeAcceptsNullProps(t *testing.T) {
	node := DeclarativeUINode{ID: "child", Type: UINodeList, Props: json.RawMessage("null")}
	requireValid(t, ValidateUITree(uiTreeWith(node)))
}

func TestValidateUITreeRejectsNonObjectProps(t *testing.T) {
	node := DeclarativeUINode{ID: "child", Type: UINodeList, Props: json.RawMessage(`["a"]`)}
	requireFieldViolation(t, ValidateUITree(uiTreeWith(node)), "node.children[0].props")
}

func TestValidateUITreeRejectsOversizedProps(t *testing.T) {
	node := uiPropNode(UINodeMarkdown, fmt.Sprintf(`{"content":"%s"}`, strings.Repeat("a", MaxUIPropsBytes)))
	requireFieldViolation(t, ValidateUITree(uiTreeWith(node)), "node.children[0].props")
}

func TestSplitMarkdownFences(t *testing.T) {
	value := "# Title\n\n```go\nfunc main() {}\n```\n\ntail"
	segments := SplitMarkdownFences(value)
	if len(segments) != 3 {
		t.Fatalf("got %d segments, want 3: %+v", len(segments), segments)
	}
	if segments[0].Literal || !strings.Contains(segments[0].Text, "# Title") {
		t.Fatalf("segments[0] = %+v, want strict prose", segments[0])
	}
	if !segments[1].Literal || segments[1].Text != "func main() {}" {
		t.Fatalf("segments[1] = %+v, want the literal code block", segments[1])
	}
	if segments[1].Info != "go" {
		t.Fatalf("segments[1].Info = %q, want %q", segments[1].Info, "go")
	}
	if segments[1].Closing != "" {
		t.Fatalf("segments[1].Closing = %q, want empty", segments[1].Closing)
	}
	if segments[2].Literal {
		t.Fatalf("segments[2] = %+v, want strict prose", segments[2])
	}
	if segments[0].Info != "" || segments[0].Closing != "" || segments[2].Info != "" || segments[2].Closing != "" {
		t.Fatalf("prose segments must not expose fence text: %+v", segments)
	}
}

func TestSplitMarkdownFencesRendererAgreement(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		literals []string
	}{
		{
			name:     "longer fence closed by a shorter one",
			value:    "````\n```\n<script>alert(1)</script>",
			literals: []string{""},
		},
		{
			name:     "closing fence carrying an info string",
			value:    "```\n```js\n<script>alert(1)</script>",
			literals: []string{""},
		},
		{
			name:  "tilde fence stays prose",
			value: "~~~\n<script>alert(1)</script>\n~~~",
		},
		{
			name:     "indented fence stays open",
			value:    "```\n   body\n```",
			literals: []string{"   body"},
		},
		{
			name:     "unclosed fence keeps the rest literal",
			value:    "```\nfirst\n<script>alert(1)</script>",
			literals: []string{"first\n<script>alert(1)</script>"},
		},
		{
			// The renderer decides with strings.TrimSpace, so an indented fence
			// opens and closes exactly like a flush left one. The old at most
			// three spaces rule flipped parity against the renderer, which is
			// why the expectation moved here: this is parity with the renderer,
			// not a relaxation of the screen.
			name:     "indented ticks open a fence like the renderer",
			value:    "    ```\n<script>alert(1)</script>",
			literals: []string{"<script>alert(1)</script>"},
		},
		{
			name:     "space indented fence keeps renderer parity",
			value:    "    ```\n```\n<script>alert(1)</script>",
			literals: []string{""},
		},
		{
			name:     "tab indented fence keeps renderer parity",
			value:    "\t```\n```\n<script>alert(1)</script>",
			literals: []string{""},
		},
		{
			name:     "ideographic space indented fence keeps renderer parity",
			value:    "\u3000```\n```\n<script>alert(1)</script>",
			literals: []string{""},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var literals []string
			for _, segment := range SplitMarkdownFences(tc.value) {
				if segment.Literal {
					literals = append(literals, segment.Text)
				}
			}
			if !reflect.DeepEqual(literals, tc.literals) {
				t.Fatalf("literals = %q, want %q", literals, tc.literals)
			}
		})
	}
}

func TestSplitMarkdownFencesNormalizesCRLF(t *testing.T) {
	crlf := SplitMarkdownFences("```go\r\nfunc main() {}\r\n```\r\n\r\ntail")
	lf := SplitMarkdownFences("```go\nfunc main() {}\n```\n\ntail")
	if !reflect.DeepEqual(crlf, lf) {
		t.Fatalf("CRLF segments = %+v, want the LF segments %+v", crlf, lf)
	}
	lone := SplitMarkdownFences("hello\rworld")
	if len(lone) != 1 || lone[0].Literal || lone[0].Text != "hello\rworld" {
		t.Fatalf("lone CR segments = %+v, want one prose segment that keeps the CR", lone)
	}
}

// validateMarkdownContent builds a markdown node carrying content and validates
// the tree around it.
func validateMarkdownContent(t *testing.T, content string) error {
	t.Helper()
	props, err := json.Marshal(map[string]string{"content": content})
	if err != nil {
		t.Fatalf("marshal markdown content: %v", err)
	}
	node := DeclarativeUINode{ID: "child", Type: UINodeMarkdown, Props: props}
	return ValidateUITree(uiTreeWith(node))
}

func TestValidateUITreeMarkdownFenceRendererAgreement(t *testing.T) {
	cases := []struct {
		name    string
		content string
		field   string
	}{
		{
			name:    "longer fence closed by a shorter one",
			content: "````\n```\n<script>alert(1)</script>",
			field:   "node.children[0].props.content.prose",
		},
		{
			name:    "closing fence carrying an info string",
			content: "```\n```js\n<script>alert(1)</script>",
			field:   "node.children[0].props.content.prose",
		},
		{
			name:    "tilde fence stays prose",
			content: "~~~\n<script>alert(1)</script>\n~~~",
			field:   "node.children[0].props.content.prose",
		},
		{
			name:    "unclosed fence keeps its body literal",
			content: "```\n<script>alert(1)</script>",
		},
		{
			name:    "space indented fence keeps renderer parity",
			content: "    ```\n```\n<script>alert(1)</script>",
			field:   "node.children[0].props.content.prose",
		},
		{
			name:    "tab indented fence keeps renderer parity",
			content: "\t```\n```\n<script>alert(1)</script>",
			field:   "node.children[0].props.content.prose",
		},
		{
			name:    "ideographic space indented fence keeps renderer parity",
			content: "\u3000```\n```\n<script>alert(1)</script>",
			field:   "node.children[0].props.content.prose",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := validateMarkdownContent(t, tc.content)
			if tc.field == "" {
				requireValid(t, got)
				return
			}
			requireFieldViolation(t, got, tc.field)
		})
	}
}

func TestValidateUITreeMarkdownFenceLines(t *testing.T) {
	cases := []struct {
		name    string
		content string
		field   string
	}{
		{
			name:    "info string with markup",
			content: "```<script>alert(1)</script>",
			field:   "node.children[0].props.content.fence.info",
		},
		{
			name:    "info string with event handler",
			content: "```onclick=go()",
			field:   "node.children[0].props.content.fence.info",
		},
		{
			name:    "info string with emoji",
			content: "```go" + uiEmoji(),
			field:   "node.children[0].props.content.fence.info",
		},
		{
			name:    "closing fence residual with markup",
			content: "```go\nbody\n```<script>alert(1)</script>",
			field:   "node.children[0].props.content.fence.closing",
		},
		{
			name:    "info string too long",
			content: "```" + strings.Repeat("a", MaxUIFenceInfoBytes+1),
			field:   "node.children[0].props.content.fence.info",
		},
		{
			name:    "closing fence residual too long",
			content: "```go\nbody\n```" + strings.Repeat("a", MaxUIFenceInfoBytes+1),
			field:   "node.children[0].props.content.fence.closing",
		},
		{
			name:    "valid info string",
			content: "```go\nfunc main() {}\n```",
		},
		{
			name:    "longest allowed info string",
			content: "```" + strings.Repeat("a", MaxUIFenceInfoBytes) + "\nbody\n```",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := validateMarkdownContent(t, tc.content)
			if tc.field == "" {
				requireValid(t, got)
				return
			}
			requireFieldViolation(t, got, tc.field)
		})
	}
}

func TestValidateUITreeMarkdownContentLength(t *testing.T) {
	var many strings.Builder
	for many.Len() <= MaxUIMarkdownBytes {
		many.WriteString("```\nbody\n```\n")
	}
	if len(many.String()) <= MaxUIMarkdownBytes {
		t.Fatalf("fixture is %d bytes, want more than %d", len(many.String()), MaxUIMarkdownBytes)
	}
	requireFieldViolation(t, validateMarkdownContent(t, many.String()), "node.children[0].props.content")

	body := "```\n" + strings.Repeat("x", MaxUIMarkdownBytes-8) + "\n```"
	if len(body) != MaxUIMarkdownBytes {
		t.Fatalf("longest document is %d bytes, want %d", len(body), MaxUIMarkdownBytes)
	}
	requireValid(t, validateMarkdownContent(t, body))
}

func TestValidateUITreeMarkdownCRLF(t *testing.T) {
	t.Run("crlf fence is valid", func(t *testing.T) {
		requireValid(t, validateMarkdownContent(t, "```go\r\nfunc main() {}\r\n```\r\n"))
	})
	t.Run("crlf does not hide prose markup", func(t *testing.T) {
		requireFieldViolation(t,
			validateMarkdownContent(t, "```\r\ncode\r\n```\r\n<script>alert(1)</script>"),
			"node.children[0].props.content.prose")
	})
	t.Run("lone cr in fence body is rejected", func(t *testing.T) {
		requireFieldViolation(t,
			validateMarkdownContent(t, "```\r\ncode\r```"),
			"node.children[0].props.content.fence")
	})
	t.Run("lone cr in prose is rejected", func(t *testing.T) {
		requireFieldViolation(t,
			validateMarkdownContent(t, "hello\rworld"),
			"node.children[0].props.content.prose")
	})
}

func TestValidateUITreeNodeIDText(t *testing.T) {
	cases := []struct {
		name string
		id   string
	}{
		{name: "control character", id: "bad\u0001id"},
		{name: "system emoji", id: "node" + uiEmoji()},
		{name: "markup marker", id: "<script>x"},
		{name: "too long", id: strings.Repeat("n", MaxUINodeIDBytes+1)},
		{name: "leading space", id: " child"},
		{name: "trailing space", id: "child "},
		{name: "surrounding tab", id: "child\t"},
		{name: "surrounding ideographic space", id: "child\u3000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree := uiTreeWith(DeclarativeUINode{ID: "child", Type: UINodeBadge, Text: "ok"})
			tree.Children[0].ID = tc.id
			requireFieldViolation(t, ValidateUITree(tree), "node.children[0].id")
		})
	}
	t.Run("longest allowed id", func(t *testing.T) {
		tree := uiTreeWith(DeclarativeUINode{ID: "child", Type: UINodeBadge, Text: "ok"})
		tree.Children[0].ID = strings.Repeat("n", MaxUINodeIDBytes)
		requireValid(t, ValidateUITree(tree))
	})
}

func TestValidateUITreeStripsControlCharactersBeforeMarkerScan(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{name: "scheme split by newline", text: "java\nscript:alert(1)"},
		{name: "scheme split by tab", text: "java\tscript:alert(1)"},
		{name: "data url split by newline", text: "data:\ntext/html;base64,AA"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree := uiTreeWith(DeclarativeUINode{ID: "child", Type: UINodeBadge, Text: tc.text})
			requireFieldViolation(t, ValidateUITree(tree), "node.children[0].text")
		})
	}
}

func TestValidateUITreeInlineEventHandlerBoundary(t *testing.T) {
	valid := []string{"condition=1", "monkey=1", "reaction=fast"}
	for _, text := range valid {
		t.Run("valid "+text, func(t *testing.T) {
			tree := uiTreeWith(DeclarativeUINode{ID: "child", Type: UINodeBadge, Text: text})
			requireValid(t, ValidateUITree(tree))
		})
	}
	invalid := []string{"onclick=go()", "<a onclick=x>", "onerror = go()"}
	for _, text := range invalid {
		t.Run("invalid "+text, func(t *testing.T) {
			tree := uiTreeWith(DeclarativeUINode{ID: "child", Type: UINodeBadge, Text: text})
			requireFieldViolation(t, ValidateUITree(tree), "node.children[0].text")
		})
	}
}

func TestValidateUITreeAssetPathContainmentAtEveryDepth(t *testing.T) {
	invalid := []struct {
		name  string
		props string
		field string
	}{
		{
			name:  "nested object escape",
			props: `{"options":{"assetPath":"../escape.png"}}`,
			field: "node.children[0].props.options.assetPath",
		},
		{
			name:  "nested array escape",
			props: `{"icon":["icons/hex.svg","../../escape.png"]}`,
			field: "node.children[0].props.icon[1]",
		},
		{
			name:  "nested absolute path",
			props: `{"options":{"icon":"/etc/passwd"}}`,
			field: "node.children[0].props.options.icon",
		},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			requireFieldViolation(t, ValidateUITree(uiTreeWith(uiPropNode(UINodeList, tc.props))), tc.field)
		})
	}
	t.Run("nested relative asset path stays valid", func(t *testing.T) {
		node := uiPropNode(UINodeList, `{"options":{"icon":"icons/hex.svg"}}`)
		requireValid(t, ValidateUITree(uiTreeWith(node)))
	})
}

func TestValidateUITreeLiteralStaysAtSingleArrayDepth(t *testing.T) {
	t.Run("top level array element stays literal", func(t *testing.T) {
		node := uiPropNode(UINodeCodeView, `{"lines":["<script>alert(1)</script>","<svg onload=1>"]}`)
		requireValid(t, ValidateUITree(uiTreeWith(node)))
	})
	t.Run("nested array element is screened as text", func(t *testing.T) {
		node := uiPropNode(UINodeCodeView, `{"lines":[["<script>alert(1)</script>"]]}`)
		requireFieldViolation(t, ValidateUITree(uiTreeWith(node)), "node.children[0].props.lines[0][0]")
	})
	t.Run("nested object value is screened as text", func(t *testing.T) {
		node := uiPropNode(UINodeCodeView, `{"lines":{"code":"<script>alert(1)</script>"}}`)
		requireFieldViolation(t, ValidateUITree(uiTreeWith(node)), "node.children[0].props.lines.code")
	})
}

func TestValidateUITreeRejectsEscapingDiffPath(t *testing.T) {
	cases := []struct {
		name string
		path string
	}{
		{name: "parent escape", path: "../a.go"},
		{name: "nested escape", path: "pkg/../../a.go"},
		{name: "absolute path", path: "/etc/passwd"},
		{name: "url", path: "https://example.test/a.go"},
		{name: "drive prefix", path: "c:a.go"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			props, err := json.Marshal(map[string]string{
				"path":    tc.path,
				"oldText": "a",
				"newText": "b",
			})
			if err != nil {
				t.Fatalf("marshal props: %v", err)
			}
			node := DeclarativeUINode{ID: "child", Type: UINodeDiffView, Props: props}
			requireFieldViolation(t, ValidateUITree(uiTreeWith(node)), "node.children[0].props.path")
		})
	}
	t.Run("relative path stays valid", func(t *testing.T) {
		node := uiPropNode(UINodeDiffView, `{"path":"pkg/protocol/ui_validate.go","oldText":"a","newText":"b"}`)
		requireValid(t, ValidateUITree(uiTreeWith(node)))
	})
}

func TestFindUINode(t *testing.T) {
	tree := patchTree()
	t.Run("root", func(t *testing.T) {
		found, ok := FindUINode(&tree, "root")
		if !ok || found.ID != "root" {
			t.Fatalf("FindUINode(root) = %+v, %v", found, ok)
		}
	})
	t.Run("nested child", func(t *testing.T) {
		found, ok := FindUINode(&tree, "n_item")
		if !ok || found.Text != "Item" {
			t.Fatalf("FindUINode(n_item) = %+v, %v", found, ok)
		}
	})
	t.Run("absent id", func(t *testing.T) {
		if found, ok := FindUINode(&tree, "missing"); ok || found != nil {
			t.Fatalf("FindUINode(missing) = %+v, %v, want nil, false", found, ok)
		}
	})
	t.Run("nil tree", func(t *testing.T) {
		if found, ok := FindUINode(nil, "root"); ok || found != nil {
			t.Fatalf("FindUINode(nil) = %+v, %v, want nil, false", found, ok)
		}
	})
}
