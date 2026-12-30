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
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// planCardFakeHost is the minimal honeycombd stand-in the plan card dispatch
// tests drive. It answers the health, work and session methods one dispatch
// calls, and can fail the claim, the message or the snapshot, so a test can
// watch what the window says about it.
type planCardFakeHost struct {
	server *httptest.Server

	mu         sync.Mutex
	claimCalls []map[string]any
	sends      int
	updateErr  string
	sendErr    string
	projects   []map[string]any
}

func newPlanCardFakeHost(t *testing.T) *planCardFakeHost {
	t.Helper()
	host := &planCardFakeHost{}
	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", host.handleRPC)
	host.server = httptest.NewServer(mux)
	t.Cleanup(host.server.Close)
	return host
}

// failWorkUpdate makes work.update answer an RPC error.
func (h *planCardFakeHost) failWorkUpdate(message string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.updateErr = message
}

// failSend makes session.send answer an RPC error.
func (h *planCardFakeHost) failSend(message string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sendErr = message
}

// duplicateProjects makes the daemon report one project twice, which the
// window refuses when it applies the snapshot it read.
func (h *planCardFakeHost) duplicateProjects() {
	h.mu.Lock()
	defer h.mu.Unlock()
	project := map[string]any{"id": "proj-1", "name": "HoneyComb", "rootPath": "/tmp/honeycomb"}
	h.projects = []map[string]any{project, project}
}

// claim returns the parameters of the work.update calls the dispatch sent.
func (h *planCardFakeHost) claim() []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]map[string]any(nil), h.claimCalls...)
}

// sendCount returns how many session.send calls reached the host.
func (h *planCardFakeHost) sendCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sends
}

func (h *planCardFakeHost) handleRPC(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params map[string]any  `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	switch request.Method {
	case daemonlink.MethodHealth:
		h.mu.Unlock()
		planCardRPCResult(w, request.ID, map[string]any{"status": "ok", "ok": true})
	case daemonlink.MethodWorkList:
		h.mu.Unlock()
		planCardRPCResult(w, request.ID, []any{})
	case daemonlink.MethodWorkUpdate:
		h.claimCalls = append(h.claimCalls, request.Params)
		message := h.updateErr
		h.mu.Unlock()
		if message != "" {
			planCardRPCError(w, request.ID, message)
			return
		}
		planCardRPCResult(w, request.ID, nil)
	case daemonlink.MethodSessionCreate:
		h.mu.Unlock()
		planCardRPCResult(w, request.ID, map[string]any{
			"id": "sess-created", "projectId": request.Params["projectId"],
			"title": request.Params["title"], "tier": "lead",
		})
	case daemonlink.MethodSessionSend:
		h.sends++
		message := h.sendErr
		h.mu.Unlock()
		if message != "" {
			planCardRPCError(w, request.ID, message)
			return
		}
		planCardRPCResult(w, request.ID, map[string]any{
			"id": "msg-1", "sessionId": request.Params["sessionId"],
			"role": "user", "text": request.Params["text"],
		})
	case daemonlink.MethodProjectList:
		projects := h.projects
		h.mu.Unlock()
		if projects == nil {
			projects = []map[string]any{}
		}
		planCardRPCResult(w, request.ID, projects)
	default:
		h.mu.Unlock()
		planCardRPCErrorCode(w, request.ID, daemonlink.CodeMethodNotFound, "method not found")
	}
}

func planCardRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func planCardRPCError(w http.ResponseWriter, id json.RawMessage, message string) {
	planCardRPCErrorCode(w, id, -32000, message)
}

func planCardRPCErrorCode(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
}

// planCardLiveModel builds a Studio model in live mode over the fake host. The
// model posts nothing, so every dispatch runs through to its apply on the test
// goroutine and the test reads the result straight away.
func planCardLiveModel(t *testing.T, host *planCardFakeHost) *Model {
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
	return model
}

// planCardDispatchFixture is one open plan with subtasks to dispatch.
func planCardDispatchFixture() conversationPlan {
	return conversationPlan{
		ID:        "plan-1",
		Title:     "Stage views",
		Objective: "Ship the work map",
		Status:    protocol.WorkStatusOpen,
		Version:   4,
		Subtasks: []conversationSubtask{
			{ID: "task-a", Title: "Hex map", Status: protocol.WorkStatusOpen},
			{ID: "task-b", Title: "Kanban board", Status: protocol.WorkStatusOpen},
		},
	}
}

// TestPlanCardDispatchClaimsThePlanForTheLead proves a dispatch still claims
// the plan for the lead agent before it hands over the brief.
func TestPlanCardDispatchClaimsThePlanForTheLead(t *testing.T) {
	host := newPlanCardFakeHost(t)
	model := planCardLiveModel(t, host)
	model.dispatchPlan(planCardDispatchFixture())

	claims := host.claim()
	if len(claims) != 1 {
		t.Fatalf("work.update calls = %d, want 1", len(claims))
	}
	claim := claims[0]
	if claim["workId"] != "plan-1" || claim["status"] != string(protocol.WorkStatusInProgress) {
		t.Fatalf("claim = %v, want the plan claimed in progress", claim)
	}
	if claim["expectedVersion"] != float64(4) {
		t.Fatalf("claim expectedVersion = %v, want the version the card read", claim["expectedVersion"])
	}
	if owner, _ := claim["owner"].(string); owner == "" {
		t.Fatalf("claim carries no owner")
	}
	if host.sendCount() != 1 {
		t.Fatalf("session.send calls = %d, want the brief sent to the lead", host.sendCount())
	}
	if notice := model.planDispatch.notice; notice != "" {
		t.Fatalf("notice = %q, want none on a dispatch that went through", notice)
	}
	if status := model.status.Peek(); status != "" {
		t.Fatalf("status = %q, want none on a dispatch that went through", status)
	}
	if !model.planDispatch.orchestrated["plan-1"] {
		t.Fatalf("the plan must read as orchestrated")
	}
	if model.planDispatch.dispatching["plan-1"] {
		t.Fatalf("the dispatch must be released when it settles")
	}
}

// TestPlanCardDispatchSaysWhenTheClaimFails proves a refused claim is reported
// in the plan card and in the status line instead of being dropped.
func TestPlanCardDispatchSaysWhenTheClaimFails(t *testing.T) {
	host := newPlanCardFakeHost(t)
	host.failWorkUpdate("work.update: the plan changed under you")
	model := planCardLiveModel(t, host)
	model.dispatchPlan(planCardDispatchFixture())

	notice := model.planDispatch.notice
	if !strings.Contains(notice, "the plan changed under you") {
		t.Fatalf("notice = %q, want the claim failure", notice)
	}
	if status := model.status.Peek(); status != notice {
		t.Fatalf("status = %q, want the same words as the notice %q", status, notice)
	}
	if model.planDispatch.orchestrated["plan-1"] {
		t.Fatalf("a refused claim must not read as orchestrated")
	}
	if model.planDispatch.dispatching["plan-1"] {
		t.Fatalf("the dispatch must be released when it settles")
	}
}

// TestPlanCardDispatchSaysWhenTheBriefFails proves a refused message to the
// lead is reported in the plan card and in the status line.
func TestPlanCardDispatchSaysWhenTheBriefFails(t *testing.T) {
	host := newPlanCardFakeHost(t)
	host.failSend("session.send: the session is gone")
	model := planCardLiveModel(t, host)
	model.dispatchPlan(planCardDispatchFixture())

	notice := model.planDispatch.notice
	if !strings.Contains(notice, "the session is gone") {
		t.Fatalf("notice = %q, want the send failure", notice)
	}
	if status := model.status.Peek(); status != notice {
		t.Fatalf("status = %q, want the same words as the notice %q", status, notice)
	}
	if model.planDispatch.orchestrated["plan-1"] {
		t.Fatalf("a brief that never landed must not read as orchestrated")
	}
}

// TestPlanCardDispatchSaysWhenTheSnapshotFails proves a snapshot the window
// refuses to apply is reported instead of leaving the plan card silent.
func TestPlanCardDispatchSaysWhenTheSnapshotFails(t *testing.T) {
	host := newPlanCardFakeHost(t)
	host.duplicateProjects()
	model := planCardLiveModel(t, host)
	model.dispatchPlan(planCardDispatchFixture())

	notice := model.planDispatch.notice
	if !strings.Contains(notice, "duplicate project id") {
		t.Fatalf("notice = %q, want the snapshot failure", notice)
	}
	if status := model.status.Peek(); status != notice {
		t.Fatalf("status = %q, want the same words as the notice %q", status, notice)
	}
	if model.planDispatch.orchestrated["plan-1"] {
		t.Fatalf("a snapshot that never applied must not read as orchestrated")
	}
}

// TestPlanCardDispatchClearsTheNoticeOfAnEarlierFailure proves the notice of a
// failed dispatch does not stay on a card whose next dispatch goes through.
func TestPlanCardDispatchClearsTheNoticeOfAnEarlierFailure(t *testing.T) {
	host := newPlanCardFakeHost(t)
	host.failWorkUpdate("work.update: the plan changed under you")
	model := planCardLiveModel(t, host)
	model.dispatchPlan(planCardDispatchFixture())
	if model.planDispatch.notice == "" {
		t.Fatalf("the failed dispatch must leave a notice")
	}

	host.failWorkUpdate("")
	model.dispatchPlan(planCardDispatchFixture())
	if notice := model.planDispatch.notice; notice != "" {
		t.Fatalf("notice = %q, want none after the dispatch went through", notice)
	}
	if status := model.status.Peek(); status != "" {
		t.Fatalf("status = %q, want none after the dispatch went through", status)
	}
	if !model.planDispatch.orchestrated["plan-1"] {
		t.Fatalf("the plan must read as orchestrated")
	}
}

// TestPlanCardDispatchHoldsTheCardWhileItIsInFlight proves a second press on
// the card of a plan that is already dispatching never reaches the daemon.
func TestPlanCardDispatchHoldsTheCardWhileItIsInFlight(t *testing.T) {
	host := newPlanCardFakeHost(t)
	model := planCardLiveModel(t, host)
	plan := planCardDispatchFixture()
	model.planDispatch.dispatching[plan.ID] = true
	model.dispatchPlan(plan)
	if claims := host.claim(); len(claims) != 0 {
		t.Fatalf("work.update calls = %d, want none while the card is held", len(claims))
	}
	if host.sendCount() != 0 {
		t.Fatalf("session.send calls = %d, want none while the card is held", host.sendCount())
	}
}
