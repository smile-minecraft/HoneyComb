package studio

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/pluginui"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// genuiFakeHost is the minimal honeycombd stand-in the plugin surface tests
// drive: it answers plugin.command and plugin.render, and can hold a command
// answer open or fail it so a test can watch the in-flight lock from outside.
type genuiFakeHost struct {
	server *httptest.Server

	mu         sync.Mutex
	commands   int
	renders    int
	commandErr string
	started    chan struct{}
	release    chan struct{}
}

func newGenuiFakeHost(t *testing.T) *genuiFakeHost {
	t.Helper()
	host := &genuiFakeHost{}
	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", host.handleRPC)
	host.server = httptest.NewServer(mux)
	t.Cleanup(host.server.Close)
	return host
}

// hold makes every plugin.command answer wait for release and report on
// started, which is how a test keeps one action in flight.
func (h *genuiFakeHost) hold(started chan struct{}, release chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.started = started
	h.release = release
}

// failWith makes plugin.command answer an RPC error.
func (h *genuiFakeHost) failWith(message string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.commandErr = message
}

func (h *genuiFakeHost) counts() (commands int, renders int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.commands, h.renders
}

func (h *genuiFakeHost) handleRPC(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	switch request.Method {
	case daemonlink.MethodPluginCommand:
		h.commands++
		started, release, message := h.started, h.release, h.commandErr
		h.mu.Unlock()
		if started != nil {
			select {
			case started <- struct{}{}:
			default:
			}
		}
		if release != nil {
			<-release
		}
		if message != "" {
			genuiWriteRPCError(w, request.ID, message)
			return
		}
		genuiWriteRPCResult(w, request.ID, nil)
	case daemonlink.MethodPluginRender:
		h.renders++
		h.mu.Unlock()
		genuiWriteRPCResult(w, request.ID, map[string]any{
			"id": "root", "type": "stack",
			"props": map[string]any{"direction": "vertical"},
			"children": []any{
				map[string]any{
					"id": "refresh-btn", "type": "button", "text": "Refresh", "actionId": "scorecard.open",
					"props": map[string]any{"variant": "primary", "enabled": true},
				},
			},
		})
	default:
		h.mu.Unlock()
		genuiWriteRPCError(w, request.ID, "method not found")
	}
}

func genuiWriteRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func genuiWriteRPCError(w http.ResponseWriter, id json.RawMessage, message string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": -32000, "message": message},
	})
}

// genuiLivePluginSurface builds a Studio model in live mode over the fake host
// and mounts one plugin surface on it. Every async apply is captured instead of
// run, so a test decides when a host answer lands.
func genuiLivePluginSurface(t *testing.T, host *genuiFakeHost) (*Model, *pluginSurface, chan func()) {
	t.Helper()
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	address := strings.TrimPrefix(host.server.URL, "http://")
	hostName, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatalf("split fake host address: %v", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("parse fake host port %q: %v", portText, err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: hostName, Port: port}, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })

	model.mode = ModeLive
	model.live = &liveState{link: link}
	applied := make(chan func(), 8)
	model.post = func(apply func()) { applied <- apply }
	sf := model.getPluginSurface("scorecard-surface")
	model.applyPluginTree(sf, genuiSurfaceTree(t, `{
		"id": "root", "type": "stack",
		"props": {"direction": "vertical"},
		"children": [
			{"id": "refresh-btn", "type": "button", "text": "Refresh", "actionId": "scorecard.open",
			 "props": {"variant": "primary", "enabled": true}}
		]
	}`))
	if sf.view == nil {
		t.Fatalf("the plugin surface tree did not render: %s", sf.err)
	}
	return model, sf, applied
}

// genuiSurfaceTree decodes one declarative tree fixture.
func genuiSurfaceTree(t *testing.T, data string) protocol.DeclarativeUINode {
	t.Helper()
	var node protocol.DeclarativeUINode
	if err := json.Unmarshal([]byte(data), &node); err != nil {
		t.Fatalf("decode surface tree: %v", err)
	}
	return node
}

// genuiWaitApply blocks until the async work posts its apply function.
func genuiWaitApply(t *testing.T, applied chan func()) func() {
	t.Helper()
	select {
	case apply := <-applied:
		return apply
	case <-time.After(5 * time.Second):
		t.Fatalf("the async work never posted an apply")
		return nil
	}
}

// TestPluginSurfaceDispatchHoldsOptimisticLockUntilHostAnswers is the core
// rule of the optimistic lock: it is held across the host round trip, so a
// second click while the first RPC is unanswered never reaches the host, and it
// is released when the answer is applied so the user can act again.
func TestPluginSurfaceDispatchHoldsOptimisticLockUntilHostAnswers(t *testing.T) {
	host := newGenuiFakeHost(t)
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	host.hold(started, release)
	model, sf, applied := genuiLivePluginSurface(t, host)
	state := sf.genui.Artifact("scorecard-surface")
	dispatch := model.pluginSurfaceDispatch("scorecard-surface", sf)
	action := genuiAction{Kind: genuiActionClick, NodeID: "refresh-btn", ActionID: "scorecard.open"}

	dispatch(action)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("the click never reached the host")
	}
	scope := genuiClickScope("refresh-btn")
	if !state.Pending(scope) {
		t.Fatalf("the optimistic lock must be held while the host has not answered")
	}

	// A second click while the first RPC is still in flight is dropped.
	dispatch(action)
	if commands, _ := host.counts(); commands != 1 {
		t.Fatalf("plugin.command calls while in flight = %d, want 1 (the second click must be dropped)", commands)
	}

	close(release)
	apply := genuiWaitApply(t, applied)
	if !state.Pending(scope) {
		t.Fatalf("the optimistic lock must stay held until the apply runs on the main thread")
	}
	apply()
	if state.Pending(scope) {
		t.Fatalf("the optimistic lock must be released once the host answered")
	}
	if commands, renders := host.counts(); commands != 1 || renders != 1 {
		t.Fatalf("host calls = %d commands, %d renders, want 1 and 1", commands, renders)
	}

	// With the lock released the button works again.
	dispatch(action)
	genuiWaitApply(t, applied)()
	if commands, _ := host.counts(); commands != 2 {
		t.Fatalf("plugin.command calls after the lock was released = %d, want 2", commands)
	}
	if state.Pending(scope) {
		t.Fatalf("the optimistic lock must be free after the second answer was applied")
	}
}

// TestPluginSurfaceDispatchFailureUnlocksApprovalForRetry checks the failure
// path: a refused approval rolls the optimistic decision back and frees the
// lock, so the card returns to the host's status and the user can retry.
func TestPluginSurfaceDispatchFailureUnlocksApprovalForRetry(t *testing.T) {
	host := newGenuiFakeHost(t)
	host.failWith("plugin command refused")
	model, sf, applied := genuiLivePluginSurface(t, host)
	state := sf.genui.Artifact("scorecard-surface")
	scope := genuiApprovalScope("ap_1")
	// The renderer marks the decision before it dispatches.
	state.MarkDecided("ap_1", protocol.ApprovalStatusApproved)
	dispatch := model.pluginSurfaceDispatch("scorecard-surface", sf)
	action := genuiAction{
		Kind: genuiActionClick, NodeID: "refresh-btn", ActionID: "act_approve",
		Values: map[string]string{"approvalId": "ap_1", "decision": string(protocol.ApprovalStatusApproved)},
	}

	dispatch(action)
	genuiWaitApply(t, applied)()
	if state.Pending(scope) {
		t.Fatalf("a failed dispatch must release the approval lock")
	}
	if decided, ok := state.Decision("ap_1"); ok {
		t.Fatalf("a failed dispatch must roll the decision back, kept %q", decided)
	}
	if !strings.Contains(sf.err, "plugin command refused") {
		t.Fatalf("surface error = %q, want the refused command", sf.err)
	}

	// The user can decide again: the retry reaches the host.
	dispatch(action)
	genuiWaitApply(t, applied)()
	if commands, _ := host.counts(); commands != 2 {
		t.Fatalf("plugin.command calls after the failure = %d, want 2 (the retry must reach the host)", commands)
	}
}

// TestPluginSurfaceTreeApplyPrunesStateOfReplacedNode checks a patch that
// replaces a node with a different id clears the old node's component state
// instead of leaving the draft, tab selection and decision behind, while a node
// that survived the patch keeps its draft.
func TestPluginSurfaceTreeApplyPrunesStateOfReplacedNode(t *testing.T) {
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	sf := model.getPluginSurface("scorecard-surface")
	tree := genuiSurfaceTree(t, `{
		"id": "root", "type": "stack",
		"props": {"direction": "vertical"},
		"children": [
			{"id": "note-form", "type": "form", "text": "Record Review Note",
			 "props": {"submitLabel": "Add note", "fields": [{"name": "item", "label": "Item", "kind": "text"}]}},
			{"id": "keep-form", "type": "form", "text": "Keep",
			 "props": {"submitLabel": "Save", "fields": [{"name": "item", "label": "Item", "kind": "text"}]}},
			{"id": "approval", "type": "approval",
			 "props": {"approvalId": "ap_1", "title": "Deploy release", "risk": "high", "status": "pending",
			           "approveActionId": "act_yes", "rejectActionId": "act_no"}}
		]
	}`)
	model.applyPluginTree(sf, tree)
	if sf.view == nil {
		t.Fatalf("the first revision did not render: %s", sf.err)
	}
	state := sf.genui.Artifact("scorecard-surface")
	state.Form(&pluginui.Node{ID: "note-form"}).Text("item", "").Set("Surface review verified")
	state.Form(&pluginui.Node{ID: "keep-form"}).Text("item", "").Set("still live")
	state.MarkDecided("ap_1", protocol.ApprovalStatusApproved)
	state.Tabs("detail-tabs", 0).Set(1)

	// The patch replaces the form and the approval with nodes that carry new
	// ids, which is what a host redeploy of a component looks like.
	replacement := genuiSurfaceTree(t, `{
		"id": "note-form-v2", "type": "form", "text": "Record Review Note",
		"props": {"submitLabel": "Add note", "fields": [{"name": "item", "label": "Item", "kind": "text"}]}
	}`)
	patched, err := protocol.ApplyUIPatch(tree, protocol.UIPatch{Ops: []protocol.UIPatchOperation{
		{Op: protocol.UIPatchOpReplace, NodeID: "note-form", Node: &replacement},
		{Op: protocol.UIPatchOpRemove, NodeID: "approval"},
	}})
	if err != nil {
		t.Fatalf("ApplyUIPatch: %v", err)
	}
	model.applyPluginTree(sf, patched)
	if sf.view == nil {
		t.Fatalf("the patched revision did not render: %s", sf.err)
	}

	if got := state.Form(&pluginui.Node{ID: "note-form"}).Text("item", "").Peek(); got != "" {
		t.Fatalf("form draft of the replaced node = %q, want it pruned", got)
	}
	if got := state.Form(&pluginui.Node{ID: "note-form-v2"}).Text("item", "").Peek(); got != "" {
		t.Fatalf("form draft of the new node = %q, want a fresh field", got)
	}
	if decided, ok := state.Decision("ap_1"); ok {
		t.Fatalf("decision of the removed approval = %q, want it pruned", decided)
	}
	if got := state.Tabs("detail-tabs", 0).Peek(); got != 0 {
		t.Fatalf("tab selection of the vanished tabs node = %d, want it pruned", got)
	}
	if got := state.Form(&pluginui.Node{ID: "keep-form"}).Text("item", "").Peek(); got != "still live" {
		t.Fatalf("draft of the surviving node = %q, want it kept", got)
	}
}
