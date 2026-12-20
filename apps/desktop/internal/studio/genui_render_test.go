package studio

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiTestTree returns one valid node of every GenUI primitive, so a single
// render covers the whole component set.
func genuiTestTree() *pluginui.Node {
	badge := func(id string, text string) pluginui.Node {
		return pluginui.Node{ID: id, Type: protocol.UINodeBadge, Text: text, Token: pluginui.TokenStatusOK}
	}
	return &pluginui.Node{
		ID: "root", Type: protocol.UINodeStack, Props: pluginui.Props{Direction: "vertical", Gap: 10},
		Children: []pluginui.Node{
			{
				ID: "summary", Type: protocol.UINodeStack, Props: pluginui.Props{Direction: "horizontal", Align: "center"},
				Children: []pluginui.Node{badge("summary-badge", "release ready")},
			},
			{
				ID: "columns", Type: protocol.UINodeSplit, Props: pluginui.Props{Orientation: "horizontal", Ratio: 0.4},
				Children: []pluginui.Node{*genuiTestFormNode("note-form", "Add note", false), badge("split-badge", "split pane")},
			},
			{
				ID: "checklist", Type: protocol.UINodeList, Text: "Checks",
				Children: []pluginui.Node{badge("check-one", "checks green")},
			},
			{
				ID: "notes-table", Type: protocol.UINodeTable,
				Props: pluginui.Props{
					Columns: []pluginui.Column{{Key: "item", Title: "Check", Align: "start"}, {Key: "state", Title: "State", Align: "center"}},
					Rows:    []pluginui.TableRow{{Cells: map[string]string{"item": "Theme hot switch", "state": "Approved"}}},
				},
			},
			{ID: "code", Type: protocol.UINodeCodeView, Props: pluginui.Props{Lines: []string{"<svg viewBox=\"0 0 24 24\">", "</svg>"}, Language: "xml"}},
			{ID: "refresh", Type: protocol.UINodeButton, Text: "Refresh", ActionID: "scorecard.open", Props: pluginui.Props{Variant: "primary", Enabled: true}},
			{
				ID: "hex", Type: protocol.UINodeHexCanvas,
				Props: pluginui.Props{
					SelectedWorkID: "wk_1",
					Tiles:          []pluginui.Tile{{Q: 0, R: 0, WorkID: "wk_1", Label: "wk", Token: "accentHoney"}},
				},
			},
			{ID: "prose", Type: protocol.UINodeMarkdown, Props: pluginui.Props{Content: "# Release notes\n\nRendered natively."}},
			{
				ID: "callout", Type: protocol.UINodeCallout, Props: pluginui.Props{Tone: "info", Title: "Heads up"},
				Children: []pluginui.Node{badge("callout-badge", "callout body")},
			},
			{ID: "metric", Type: protocol.UINodeMetric, Props: pluginui.Props{
				Label: "Coverage", Value: "87", Unit: "%", Delta: "+4", Trend: protocol.UIMetricTrendUp, Tone: "success",
			}},
			{ID: "progress", Type: protocol.UINodeProgress, Props: pluginui.Props{
				Label: "Build", Percent: 42, Markers: []float64{25, 50, 75}, Tone: "info",
			}},
			{ID: "diff", Type: protocol.UINodeDiffView, Props: pluginui.Props{
				Path: "src/main.go", OldText: "package main\n", NewText: "package main\n\nfunc main() {}\n",
				Layout: protocol.UIDiffLayoutSplit, Language: "go",
			}},
			{ID: "approval", Type: protocol.UINodeApproval, Props: pluginui.Props{
				ApprovalID: "ap_1", Title: "Deploy release", Risk: protocol.ApprovalRiskHigh,
				Status: protocol.ApprovalStatusPending, Summary: "Ships the release to production",
				ApproveActionID: "act_yes", RejectActionID: "act_no",
			}},
			{ID: "cancelled", Type: protocol.UINodeApproval, Props: pluginui.Props{
				ApprovalID: "ap_2", Title: "Rollback release", Risk: protocol.ApprovalRiskLow,
				Status: protocol.ApprovalStatusCancelled, Summary: "Withdrawn by the requester",
				ApproveActionID: "act_yes_2", RejectActionID: "act_no_2",
			}},
			{
				ID: "detail-tabs", Type: protocol.UINodeTabs, Props: pluginui.Props{ActiveIndex: 0, Labels: []string{"Overview", "Diff"}},
				Children: []pluginui.Node{badge("tab-overview", "overview tab"), badge("tab-diff", "diff tab")},
			},
		},
	}
}

// TestGenUIRendersEveryPrimitiveNatively mounts the shared renderer over one
// node of every primitive and checks the native text it paints.
func TestGenUIRendersEveryPrimitiveNatively(t *testing.T) {
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	tree := genuiTestTree()
	store := NewGenUIStateStore()
	render := model.newGenUIRender("art_1", genuiDensitySurface, store.Artifact("art_1"), nil)
	tt := ui.NewTesterWith(func() { render.node(tree) }, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)

	for _, want := range []string{
		"release ready",
		"Record Review Note",
		"Add note",
		"checks green",
		"Theme hot switch",
		"Refresh",
		"Release notes",
		"Rendered natively.",
		"Heads up",
		"callout body",
		"Coverage",
		"87",
		"Build",
		"src/main.go",
		"Deploy release",
		"Approve",
		"Reject",
		"Rollback release",
		"Decision recorded: CANCELLED",
		"Overview",
		"Diff",
		"overview tab",
	} {
		if !tt.HasText(want) {
			t.Fatalf("rendered tree is missing %q (texts %q)", want, tt.Texts())
		}
	}
	if tt.HasText("PENDING") == false {
		t.Fatalf("a pending approval must show its status badge (texts %q)", tt.Texts())
	}
}

// TestGenUIBrokenNodeDegradesAlone pins the fail-closed rule: a node whose own
// props are broken is replaced by a compact error summary while its siblings
// keep rendering.
func TestGenUIBrokenNodeDegradesAlone(t *testing.T) {
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	broken := pluginui.Node{ID: "broken-metric", Type: protocol.UINodeMetric, Props: pluginui.Props{Label: "Coverage"}}
	healthy := pluginui.Node{ID: "ok-badge", Type: protocol.UINodeBadge, Text: "all systems ready", Token: pluginui.TokenStatusOK}
	tree := &pluginui.Node{
		ID: "root", Type: protocol.UINodeStack, Props: pluginui.Props{Direction: "vertical"},
		Children: []pluginui.Node{broken, healthy},
	}
	store := NewGenUIStateStore()
	render := model.newGenUIRender("art_1", genuiDensityCompact, store.Artifact("art_1"), nil)
	tt := ui.NewTesterWith(func() { render.node(tree) }, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)

	if !tt.HasText("all systems ready") {
		t.Fatalf("the healthy sibling must still render (texts %q)", tt.Texts())
	}
	if !tt.HasText("Node broken-metric (metric) is unavailable") {
		t.Fatalf("the broken node must be replaced by an error summary (texts %q)", tt.Texts())
	}
	if !tt.HasText("invalid props") {
		t.Fatalf("the error summary must name the problem category (texts %q)", tt.Texts())
	}
}

// TestGenUIDegradedNodeHidesPropValues pins what the degraded summary may show:
// only the node id, its type and the problem category. The detailed message can
// quote the offending prop, so it must never reach the window.
func TestGenUIDegradedNodeHidesPropValues(t *testing.T) {
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	const leaked = "secret-release-notes-marker"
	broken := pluginui.Node{
		ID: "broken-diff", Type: protocol.UINodeDiffView,
		Props: pluginui.Props{Path: "../" + leaked + "/main.go"},
	}
	healthy := pluginui.Node{ID: "ok-badge", Type: protocol.UINodeBadge, Text: "all systems ready", Token: pluginui.TokenStatusOK}
	tree := &pluginui.Node{
		ID: "root", Type: protocol.UINodeStack, Props: pluginui.Props{Direction: "vertical"},
		Children: []pluginui.Node{broken, healthy},
	}
	store := NewGenUIStateStore()
	render := model.newGenUIRender("art_1", genuiDensityCompact, store.Artifact("art_1"), nil)
	tt := ui.NewTesterWith(func() { render.node(tree) }, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)

	if !tt.HasText("all systems ready") {
		t.Fatalf("the healthy sibling must still render (texts %q)", tt.Texts())
	}
	if !tt.HasText("Node broken-diff (diffView) is unavailable") || !tt.HasText("invalid props") {
		t.Fatalf("the broken node must be replaced by an error summary (texts %q)", tt.Texts())
	}
	for _, text := range tt.Texts() {
		if strings.Contains(text, leaked) || strings.Contains(text, "../") {
			t.Fatalf("the degraded summary leaked the offending prop value: %q", text)
		}
	}
}

// TestGenUIApprovalLocalDecisionPreviewsWhileHostPending checks a local
// decision is only an optimistic preview while the host still reports pending.
func TestGenUIApprovalLocalDecisionPreviewsWhileHostPending(t *testing.T) {
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	state.MarkDecided("ap_1", protocol.ApprovalStatusApproved)
	render := model.newGenUIRender("art_1", genuiDensitySurface, state, nil)
	node := &pluginui.Node{
		ID: "approval", Type: protocol.UINodeApproval,
		Props: pluginui.Props{
			ApprovalID: "ap_1", Title: "Deploy release", Risk: protocol.ApprovalRiskHigh,
			Status:          protocol.ApprovalStatusPending,
			ApproveActionID: "act_yes", RejectActionID: "act_no",
		},
	}
	tt := ui.NewTesterWith(func() { render.node(node) }, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)

	if !tt.HasText("Decision recorded: APPROVED") {
		t.Fatalf("a pending host must preview the local decision (texts %q)", tt.Texts())
	}
	if tt.HasText("PENDING") {
		t.Fatalf("the card must show the local decision, not the host's pending badge (texts %q)", tt.Texts())
	}
}

// TestGenUIApprovalHostCancelledOverridesLocalDecision checks the host is the
// authority: a decided host status wins over a local decision, and the stale
// local decision is dropped so later revisions cannot resurrect it.
func TestGenUIApprovalHostCancelledOverridesLocalDecision(t *testing.T) {
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	state.MarkDecided("ap_1", protocol.ApprovalStatusApproved)
	render := model.newGenUIRender("art_1", genuiDensitySurface, state, nil)
	node := &pluginui.Node{
		ID: "approval", Type: protocol.UINodeApproval,
		Props: pluginui.Props{
			ApprovalID: "ap_1", Title: "Deploy release", Risk: protocol.ApprovalRiskHigh,
			Status:          protocol.ApprovalStatusCancelled,
			ApproveActionID: "act_yes", RejectActionID: "act_no",
		},
	}
	tt := ui.NewTesterWith(func() { render.node(node) }, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)

	if !tt.HasText("Decision recorded: CANCELLED") {
		t.Fatalf("the host's cancelled status must win (texts %q)", tt.Texts())
	}
	if tt.HasText("Decision recorded: APPROVED") {
		t.Fatalf("a local decision must not override a host decision (texts %q)", tt.Texts())
	}
	if decided, ok := state.Decision("ap_1"); ok {
		t.Fatalf("the stale local decision = %q, want it cleared", decided)
	}
}

// TestGenUIApprovalCardWithoutDispatcherStaysDecidable pins that a renderer
// with no dispatcher never records a decision: nothing would carry it to the
// host, so the card has to stay decidable instead of freezing on a decision
// nobody received.
func TestGenUIApprovalCardWithoutDispatcherStaysDecidable(t *testing.T) {
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	render := model.newGenUIRender("art_1", genuiDensitySurface, state, nil)
	node := &pluginui.Node{
		ID: "approval", Type: protocol.UINodeApproval,
		Props: pluginui.Props{
			ApprovalID: "ap_1", Title: "Deploy release", Risk: protocol.ApprovalRiskHigh,
			Status:          protocol.ApprovalStatusPending,
			ApproveActionID: "act_yes", RejectActionID: "act_no",
		},
	}
	// The lock lives outside the reactive graph, so each step renders the card
	// afresh: this is what a refresh after the state changed does.
	cardTester := func() *ui.Tester {
		tt := ui.NewTesterWith(func() { render.node(node) }, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
		t.Cleanup(tt.Close)
		return tt
	}

	click(t, cardTester(), "Approve")
	if decided, ok := state.Decision("ap_1"); ok {
		t.Fatalf("a renderer without a dispatcher recorded the decision %q, want none", decided)
	}
	if state.Pending(genuiApprovalScope("ap_1")) {
		t.Fatalf("a renderer without a dispatcher must not leave the approval lock held")
	}

	// With nothing recorded the card still reads from the host and accepts a
	// decision once a dispatcher is attached.
	tt := cardTester()
	if tt.HasText("Decision recorded: APPROVED") {
		t.Fatalf("the card must not read as decided (texts %q)", tt.Texts())
	}
	if !tt.HasText("PENDING") {
		t.Fatalf("the card must still show the host's pending status (texts %q)", tt.Texts())
	}
	var actions []genuiAction
	attached := model.newGenUIRender("art_1", genuiDensitySurface, state, func(action genuiAction) {
		actions = append(actions, action)
	})
	tt = ui.NewTesterWith(func() { attached.node(node) }, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	click(t, tt, "Approve")
	if len(actions) != 1 {
		t.Fatalf("dispatched actions = %d, want the decision to reach the dispatcher once it exists", len(actions))
	}
}

// TestGenUIButtonDisabledWhileClickIsInFlight checks a button whose click is
// still travelling to the host is disabled and drops a second click, then
// accepts clicks again once the lock is released.
func TestGenUIButtonDisabledWhileClickIsInFlight(t *testing.T) {
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	var actions []genuiAction
	render := model.newGenUIRender("art_1", genuiDensityCompact, state, func(action genuiAction) {
		actions = append(actions, action)
	})
	node := &pluginui.Node{
		ID: "refresh", Type: protocol.UINodeButton, Text: "Refresh", ActionID: "scorecard.open",
		Props: pluginui.Props{Variant: "primary", Enabled: true},
	}
	// The lock lives outside the reactive graph, so each step renders the
	// button afresh: this is what a refresh after the state changed does.
	buttonTester := func() *ui.Tester {
		tt := ui.NewTesterWith(func() { render.node(node) }, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
		t.Cleanup(tt.Close)
		return tt
	}

	click(t, buttonTester(), "Refresh")
	if len(actions) != 1 {
		t.Fatalf("dispatched actions = %d, want 1", len(actions))
	}
	scope := genuiClickScope("refresh")
	if !state.Begin(scope) {
		t.Fatalf("the click scope must be free before the dispatch")
	}
	click(t, buttonTester(), "Refresh")
	if len(actions) != 1 {
		t.Fatalf("dispatched actions while in flight = %d, want the second click dropped", len(actions))
	}
	state.End(scope)
	click(t, buttonTester(), "Refresh")
	if len(actions) != 2 {
		t.Fatalf("dispatched actions after the lock was released = %d, want 2", len(actions))
	}
}

// TestGenUIApprovalCardDecidesOnce checks the approval card records one
// decision, dispatches the matching action id and ignores a second click.
func TestGenUIApprovalCardDecidesOnce(t *testing.T) {
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	var actions []genuiAction
	render := &genuiRender{
		metrics: genuiMetricsFor(genuiDensitySurface),
		state:   state,
		dispatch: func(action genuiAction) {
			actions = append(actions, action)
		},
	}
	node := &pluginui.Node{
		ID: "approval", Type: protocol.UINodeApproval,
		Props: pluginui.Props{
			ApprovalID: "ap_1", Title: "Deploy release", Risk: protocol.ApprovalRiskHigh,
			Status:          protocol.ApprovalStatusPending,
			ApproveActionID: "act_yes", RejectActionID: "act_no",
		},
	}
	scope := genuiApprovalScope("ap_1")
	render.decide(node, protocol.ApprovalStatusApproved, "act_yes", scope)
	render.decide(node, protocol.ApprovalStatusRejected, "act_no", scope)

	if len(actions) != 1 {
		t.Fatalf("dispatched %d actions, want exactly one decision", len(actions))
	}
	if actions[0].ActionID != "act_yes" || actions[0].NodeID != "approval" {
		t.Fatalf("action = %+v, want the approve action of the approval node", actions[0])
	}
	if actions[0].Values["approvalId"] != "ap_1" || actions[0].Values["decision"] != "approved" {
		t.Fatalf("action values = %v, want the approval id and decision", actions[0].Values)
	}
	status, ok := state.Decision("ap_1")
	if !ok || status != protocol.ApprovalStatusApproved {
		t.Fatalf("recorded decision = %q (%v), want approved", status, ok)
	}
}

// TestGenUIApprovalCardIgnoresDecidedApprovals checks a card the host already
// decided never dispatches again.
func TestGenUIApprovalCardIgnoresDecidedApprovals(t *testing.T) {
	store := NewGenUIStateStore()
	var actions []genuiAction
	render := &genuiRender{
		metrics:  genuiMetricsFor(genuiDensitySurface),
		state:    store.Artifact("art_1"),
		dispatch: func(action genuiAction) { actions = append(actions, action) },
	}
	node := &pluginui.Node{
		ID: "approval", Type: protocol.UINodeApproval,
		Props: pluginui.Props{
			ApprovalID: "ap_3", Title: "Deploy release", Risk: protocol.ApprovalRiskHigh,
			Status:          protocol.ApprovalStatusCancelled,
			ApproveActionID: "act_yes", RejectActionID: "act_no",
		},
	}
	render.decide(node, protocol.ApprovalStatusApproved, "act_yes", genuiApprovalScope("ap_3"))
	if len(actions) != 0 {
		t.Fatalf("a cancelled approval dispatched %d actions, want none", len(actions))
	}
}

// TestGenUINodeProblemCoversEveryPrimitive checks every valid primitive passes
// the per-node guard and every broken one is reported instead of rendered.
func TestGenUINodeProblemCoversEveryPrimitive(t *testing.T) {
	seen := map[string]bool{}
	var walk func(node *pluginui.Node)
	walk = func(node *pluginui.Node) {
		seen[string(node.Type)] = true
		if problem := genuiNodeProblem(node); problem != nil {
			t.Fatalf("valid node %s (%s) reported a problem: %v", node.ID, node.Type, problem)
		}
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	walk(genuiTestTree())
	for _, nodeType := range protocol.UINodeTypeValues() {
		if !seen[string(nodeType)] {
			t.Fatalf("the fixture is missing primitive %q", nodeType)
		}
	}

	broken := []struct {
		name string
		node *pluginui.Node
		want string
	}{
		{name: "unknown type", node: &pluginui.Node{ID: "x", Type: "carousel"}, want: "no renderer"},
		{name: "bad stack direction", node: &pluginui.Node{ID: "x", Type: protocol.UINodeStack, Props: pluginui.Props{Direction: "diagonal"}}, want: "stack direction"},
		{name: "table without columns", node: &pluginui.Node{ID: "x", Type: protocol.UINodeTable}, want: "at least one column"},
		{name: "codeView without lines", node: &pluginui.Node{ID: "x", Type: protocol.UINodeCodeView}, want: "at least one line"},
		{name: "badge without text", node: &pluginui.Node{ID: "x", Type: protocol.UINodeBadge}, want: "badge needs text"},
		{name: "button without action", node: &pluginui.Node{ID: "x", Type: protocol.UINodeButton, Text: "Go"}, want: "action id"},
		{name: "form without fields", node: &pluginui.Node{ID: "x", Type: protocol.UINodeForm}, want: "at least one field"},
		{name: "markdown without content", node: &pluginui.Node{ID: "x", Type: protocol.UINodeMarkdown}, want: "markdown content is empty"},
		{name: "callout with unknown tone", node: &pluginui.Node{ID: "x", Type: protocol.UINodeCallout, Props: pluginui.Props{Tone: "sunset"}}, want: "semantic tone"},
		{name: "metric without value", node: &pluginui.Node{ID: "x", Type: protocol.UINodeMetric, Props: pluginui.Props{Label: "Coverage"}}, want: "label and a value"},
		{name: "progress beyond hundred", node: &pluginui.Node{ID: "x", Type: protocol.UINodeProgress, Props: pluginui.Props{Percent: 120}}, want: "outside 0..100"},
		{name: "diffView escaping path", node: &pluginui.Node{ID: "x", Type: protocol.UINodeDiffView, Props: pluginui.Props{Path: "../secret.go"}}, want: "safe relative path"},
		{name: "approval without id", node: &pluginui.Node{ID: "x", Type: protocol.UINodeApproval, Props: pluginui.Props{Title: "Deploy", Risk: protocol.ApprovalRiskLow, Status: protocol.ApprovalStatusPending}}, want: "approval id"},
		{
			name: "tabs label per child mismatch",
			node: &pluginui.Node{
				ID: "x", Type: protocol.UINodeTabs,
				Props:    pluginui.Props{Labels: []string{"Overview", "Diff"}},
				Children: []pluginui.Node{{ID: "only", Type: protocol.UINodeBadge, Text: "overview"}},
			},
			want: "children",
		},
	}
	for _, test := range broken {
		t.Run(test.name, func(t *testing.T) {
			problem := genuiNodeProblem(test.node)
			if problem == nil {
				t.Fatalf("genuiNodeProblem(%s) = nil, want a problem", test.name)
			}
			if !strings.Contains(problem.Error(), test.want) {
				t.Fatalf("problem = %q, want it to mention %q", problem, test.want)
			}
		})
	}
}

// TestGenUIDensityMetrics checks the three densities are distinct and that a
// denser surface never asks for tighter spacing or smaller type.
func TestGenUIDensityMetrics(t *testing.T) {
	inline := genuiMetricsFor(genuiDensityInline)
	compact := genuiMetricsFor(genuiDensityCompact)
	surface := genuiMetricsFor(genuiDensitySurface)
	if !(inline.gap <= compact.gap && compact.gap <= surface.gap) {
		t.Fatalf("gaps = %v,%v,%v, want inline <= compact <= surface", inline.gap, compact.gap, surface.gap)
	}
	if !(inline.padding <= compact.padding && compact.padding <= surface.padding) {
		t.Fatalf("paddings = %v,%v,%v, want inline <= compact <= surface", inline.padding, compact.padding, surface.padding)
	}
	if !(inline.bodySize <= compact.bodySize && compact.bodySize <= surface.bodySize) {
		t.Fatalf("body sizes = %v,%v,%v, want inline <= compact <= surface", inline.bodySize, compact.bodySize, surface.bodySize)
	}
	if inline.diffMax >= surface.diffMax {
		t.Fatalf("an inline diff must be capped tighter than a surface diff (%v vs %v)", inline.diffMax, surface.diffMax)
	}
	inlineRender := &genuiRender{metrics: inline, density: genuiDensityInline}
	compactRender := &genuiRender{metrics: compact, density: genuiDensityCompact}
	if inlineRender.gapFor(0, inline.gap) != inline.gap {
		t.Fatalf("an unset gap must resolve to the density default")
	}
	if inlineRender.gapFor(10, inline.gap) >= compactRender.gapFor(10, compact.gap) {
		t.Fatalf("a requested gap must scale down with density")
	}
}

// TestGenUITokenMappings checks tones, risks and approval statuses map onto the
// semantic palette tokens, including the cancelled outcome.
func TestGenUITokenMappings(t *testing.T) {
	if got := genuiToneToken("danger", pluginui.TokenStatusReview); got != pluginui.TokenSignalRed {
		t.Fatalf("danger tone token = %q", got)
	}
	if got := genuiToneToken("warning", pluginui.TokenStatusReview); got != pluginui.TokenAccentHoney {
		t.Fatalf("warning tone token = %q", got)
	}
	if got := genuiToneToken("nonsense", pluginui.TokenTextPrimary); got != pluginui.TokenTextPrimary {
		t.Fatalf("unknown tone must fall back to the default token, got %q", got)
	}
	riskToken, riskLabel := genuiApprovalRisk(protocol.ApprovalRiskHigh)
	if riskToken != pluginui.TokenSignalRed || riskLabel != "HIGH RISK" {
		t.Fatalf("high risk = %q %q", riskToken, riskLabel)
	}
	statusToken, statusLabel := genuiApprovalStatusToken(protocol.ApprovalStatusCancelled)
	if statusToken != pluginui.TokenAccentHoney || statusLabel != "CANCELLED" {
		t.Fatalf("cancelled status = %q %q", statusToken, statusLabel)
	}
	if _, label := genuiApprovalStatusToken(protocol.ApprovalStatusPending); label != "PENDING" {
		t.Fatalf("pending label = %q", label)
	}
}
