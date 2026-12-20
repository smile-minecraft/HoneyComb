package studio

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiTestFormNode builds the form node a plugin surface renders, at whatever
// revision the caller asks for.
func genuiTestFormNode(id string, submitLabel string, extraField bool) *pluginui.Node {
	fields := []pluginui.Field{
		{Name: "item", Label: "Item", Kind: pluginui.FieldText, Placeholder: "Surface or task name", Required: true},
		{
			Name: "status", Label: "Status", Kind: pluginui.FieldSelect, Value: "Open",
			Options: []pluginui.FieldOption{{Value: "Open", Label: "Open"}, {Value: "Approved", Label: "Approved"}},
		},
		{Name: "archived", Label: "Archived", Kind: pluginui.FieldCheckbox, Value: "false"},
	}
	if extraField {
		fields = append(fields, pluginui.Field{Name: "owner", Label: "Owner", Kind: pluginui.FieldText})
	}
	return &pluginui.Node{
		ID:    id,
		Type:  protocol.UINodeForm,
		Text:  "Record Review Note",
		Props: pluginui.Props{SubmitLabel: submitLabel, Fields: fields},
	}
}

// TestGenUIStateStoreKeepsFormDraftAcrossPatch is the core requirement: a
// stream re-render or an applied patch replaces the artifact's nodes, and the
// form the user is typing into keeps every value it already holds.
func TestGenUIStateStoreKeepsFormDraftAcrossPatch(t *testing.T) {
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")

	before := genuiTestFormNode("note-form", "Add note", false)
	form := state.Form(before)
	item := form.Text("item", "")
	item.Set("Surface review verified")
	form.Text("status", "Open").Set("Approved")
	form.Check("archived", false).Set(true)

	// A patch arrives: the node id is the same, the props change and a field is
	// added.
	after := genuiTestFormNode("note-form", "Save note", true)
	reused := state.Form(after)

	if reused.Text("item", "reset") != item {
		t.Fatalf("the item signal was recreated by the patch")
	}
	if got := reused.Text("item", "").Peek(); got != "Surface review verified" {
		t.Fatalf("item after patch = %q, want the typed draft", got)
	}
	values := reused.Values(after)
	if values["item"] != "Surface review verified" {
		t.Fatalf("values[item] = %q, want the typed draft", values["item"])
	}
	if values["status"] != "Approved" {
		t.Fatalf("values[status] = %q, want Approved", values["status"])
	}
	if values["archived"] != "true" {
		t.Fatalf("values[archived] = %q, want true", values["archived"])
	}
	if _, existed := values["owner"]; !existed {
		t.Fatalf("values = %v, want the field the patch added", values)
	}
	if values["owner"] != "" {
		t.Fatalf("values[owner] = %q, want the empty default of a new field", values["owner"])
	}
}

// TestGenUIStateStoreFormValuesFallBackToDeclaredDefaults checks an untouched
// form still reports the declared defaults of its fields.
func TestGenUIStateStoreFormValuesFallBackToDeclaredDefaults(t *testing.T) {
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	node := genuiTestFormNode("note-form", "Add note", false)
	values := state.Form(node).Values(node)
	if values["item"] != "" {
		t.Fatalf("values[item] = %q, want empty", values["item"])
	}
	if values["status"] != "Open" {
		t.Fatalf("values[status] = %q, want the first select option", values["status"])
	}
	if values["archived"] != "false" {
		t.Fatalf("values[archived] = %q, want false", values["archived"])
	}
}

// TestGenUIStateStoreSeparatesArtifacts keeps one artifact's drafts out of
// another's form.
func TestGenUIStateStoreSeparatesArtifacts(t *testing.T) {
	store := NewGenUIStateStore()
	first := store.Artifact("art_1")
	second := store.Artifact("art_2")
	if first == second {
		t.Fatalf("two artifacts must not share one state")
	}
	node := genuiTestFormNode("note-form", "Add note", false)
	first.Form(node).Text("item", "").Set("first artifact")
	if got := second.Form(node).Text("item", "").Peek(); got != "" {
		t.Fatalf("second artifact item = %q, want an empty draft", got)
	}
	if store.Len() != 2 {
		t.Fatalf("store length = %d, want 2", store.Len())
	}
	store.Forget("art_1")
	if store.Len() != 1 {
		t.Fatalf("store length after Forget = %d, want 1", store.Len())
	}
	if got := store.Artifact("art_1").Form(node).Text("item", "").Peek(); got != "" {
		t.Fatalf("artifact state after Forget = %q, want a fresh state", got)
	}
}

// TestGenUIStateStoreKeepsTabsSelectionAcrossPatch checks a tabs node owns one
// ui.Signal[int] and keeps the tab the user picked when the node is rebuilt.
func TestGenUIStateStoreKeepsTabsSelectionAcrossPatch(t *testing.T) {
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	signal := state.Tabs("detail-tabs", 0)
	signal.Set(1)
	reused := state.Tabs("detail-tabs", 0)
	if reused != signal {
		t.Fatalf("the tabs signal was recreated by the patch")
	}
	if reused.Peek() != 1 {
		t.Fatalf("tabs index after patch = %d, want 1", reused.Peek())
	}
	if other := state.Tabs("other-tabs", 2); other == signal {
		t.Fatalf("two tabs nodes must not share one signal")
	}
}

// TestGenUIStateStoreOptimisticLockDropsDoubleSubmit checks the in-flight lock
// only lets one action through and frees the scope afterwards.
func TestGenUIStateStoreOptimisticLockDropsDoubleSubmit(t *testing.T) {
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	scope := "form:note-form"
	if !state.Begin(scope) {
		t.Fatalf("the first submit must take the lock")
	}
	if state.Begin(scope) {
		t.Fatalf("a second submit while in flight must be dropped")
	}
	if !state.Pending(scope) {
		t.Fatalf("the scope must report pending while locked")
	}
	state.End(scope)
	if state.Pending(scope) {
		t.Fatalf("the scope must be free after End")
	}
	if !state.Begin(scope) {
		t.Fatalf("the scope must be usable again after End")
	}
	state.End(scope)
}

// TestGenUIStateStoreOptimisticLockIsConcurrencySafe drives Begin from several
// goroutines, the shape a live dispatch takes, and expects one winner.
func TestGenUIStateStoreOptimisticLockIsConcurrencySafe(t *testing.T) {
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	var winners int32
	var wait sync.WaitGroup
	for i := 0; i < 16; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if state.Begin("form:note-form") {
				atomic.AddInt32(&winners, 1)
			}
		}()
	}
	wait.Wait()
	if winners != 1 {
		t.Fatalf("winners = %d, want exactly one submit to take the lock", winners)
	}
}

// TestGenUIStateStoreApprovalDecision checks a decision is remembered and its
// in-flight lock is released.
func TestGenUIStateStoreApprovalDecision(t *testing.T) {
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	scope := genuiApprovalScope("ap_1")
	if !state.Begin(scope) {
		t.Fatalf("the approval scope must take the lock")
	}
	if _, ok := state.Decision("ap_1"); ok {
		t.Fatalf("an undecided approval must not report a decision")
	}
	state.MarkDecided("ap_1", protocol.ApprovalStatusApproved)
	status, ok := state.Decision("ap_1")
	if !ok || status != protocol.ApprovalStatusApproved {
		t.Fatalf("decision = %q (%v), want approved", status, ok)
	}
	if state.Pending(scope) {
		t.Fatalf("recording a decision must release the in-flight lock")
	}
}

// TestGenUIStateStorePruneDropsVanishedNodes checks a revision that no longer
// contains a node (a replace that changes its id) loses that node's draft, tab
// selection, decision and lock, while what a surviving node holds is kept.
func TestGenUIStateStorePruneDropsVanishedNodes(t *testing.T) {
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	state.Form(&pluginui.Node{ID: "note-form"}).Text("item", "").Set("draft")
	state.Tabs("detail-tabs", 0).Set(2)
	state.MarkDecided("ap_1", protocol.ApprovalStatusApproved)
	clickScope := genuiClickScope("refresh")
	if !state.Begin(clickScope) {
		t.Fatalf("the click scope must take the lock")
	}
	state.Form(&pluginui.Node{ID: "keep-form"}).Text("item", "").Set("kept")
	keepScope := genuiClickScope("keep-btn")
	if !state.Begin(keepScope) {
		t.Fatalf("the surviving click scope must take the lock")
	}

	store.Prune("art_1", map[string]bool{"keep-form": true, "note-form-v2": true, "keep-btn": true})

	if got := state.Form(&pluginui.Node{ID: "note-form"}).Text("item", "").Peek(); got != "" {
		t.Fatalf("draft of the replaced node = %q, want it pruned", got)
	}
	if got := state.Tabs("detail-tabs", 0).Peek(); got != 0 {
		t.Fatalf("tab selection of the vanished node = %d, want it pruned", got)
	}
	if decided, ok := state.Decision("ap_1"); ok {
		t.Fatalf("decision of the removed approval = %q, want it pruned", decided)
	}
	if state.Pending(clickScope) {
		t.Fatalf("the lock of the vanished node must be pruned")
	}
	if got := state.Form(&pluginui.Node{ID: "keep-form"}).Text("item", "").Peek(); got != "kept" {
		t.Fatalf("draft of the surviving node = %q, want it kept", got)
	}
	if !state.Pending(keepScope) {
		t.Fatalf("the lock of the surviving node must be kept")
	}
	if store.Len() != 1 {
		t.Fatalf("artifacts = %d, want the store itself untouched", store.Len())
	}
	// Pruning an artifact the store never saw is a no-op.
	store.Prune("art_unknown", map[string]bool{})
}

// TestGenUIStateStoreClearDecisionFreesApprovalForRetry checks the rollback
// path: a refused decision is forgotten and its lock released, so the card
// reads from the host again and accepts a retry.
func TestGenUIStateStoreClearDecisionFreesApprovalForRetry(t *testing.T) {
	store := NewGenUIStateStore()
	state := store.Artifact("art_1")
	scope := genuiApprovalScope("ap_1")
	if !state.Begin(scope) {
		t.Fatalf("the approval scope must take the lock")
	}
	state.MarkDecided("ap_1", protocol.ApprovalStatusApproved)
	state.Begin(scope)
	state.ClearDecision("ap_1")
	if decided, ok := state.Decision("ap_1"); ok {
		t.Fatalf("decision after the rollback = %q, want none", decided)
	}
	if state.Pending(scope) {
		t.Fatalf("the approval lock must be free after the rollback")
	}
	if !state.Begin(scope) {
		t.Fatalf("a retry must be able to take the approval lock again")
	}
}
