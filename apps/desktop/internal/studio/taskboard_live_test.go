package studio

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// codeConflict is the refusal a daemon answers when the version the window read
// is no longer the version of the item it wants to change.
const codeConflict = -32009

// liveBoardDaemon stands in for honeycombd: it serves the work list, writes
// work.create and work.update into it, and refuses a status whose expected
// version is not the version it holds.
type liveBoardDaemon struct {
	mu          sync.Mutex
	works       []daemonlink.Work
	created     []map[string]any
	updated     []map[string]any
	refusal     map[string]any
	listRefusal map[string]any
	createBlock chan struct{}
	listBlock   chan struct{}
}

// answer serves one JSON-RPC call of the stand-in daemon. A nil result and a
// nil error answers method not found, which the link reads as a read model the
// daemon does not serve.
func (d *liveBoardDaemon) answer(method string, params map[string]any) (any, map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch method {
	case daemonlink.MethodHealth:
		return map[string]any{"ok": true, "status": "ok", "version": "test", "protocolVersion": "1"}, nil
	case daemonlink.MethodWorkList:
		listBlock := d.listBlock
		if listBlock != nil {
			d.mu.Unlock()
			<-listBlock
			d.mu.Lock()
		}
		if d.listRefusal != nil {
			return nil, d.listRefusal
		}
		return d.works, nil
	case daemonlink.MethodWorkCreate:
		createBlock := d.createBlock
		if createBlock != nil {
			d.mu.Unlock()
			<-createBlock
			d.mu.Lock()
		}
		d.created = append(d.created, params)
		if d.refusal != nil {
			return nil, d.refusal
		}
		work := daemonlink.Work{
			WorkID: "work-created", ProjectID: text(params["projectId"]),
			Kind: string(protocol.WorkKindTask), Title: text(params["title"]),
			Status: string(protocol.WorkStatusOpen), Priority: text(params["priority"]), Version: 1,
		}
		d.works = append(d.works, work)
		return work, nil
	case daemonlink.MethodWorkUpdate:
		d.updated = append(d.updated, params)
		if d.refusal != nil {
			return nil, d.refusal
		}
		for i := range d.works {
			if d.works[i].WorkID != text(params["workId"]) {
				continue
			}
			if version, _ := params["expectedVersion"].(float64); int(version) != d.works[i].Version {
				return nil, map[string]any{"code": codeConflict, "message": "the work changed since the window read it"}
			}
			d.works[i].Status = text(params["status"])
			d.works[i].Version++
			return d.works[i], nil
		}
		return nil, map[string]any{"code": daemonlink.CodeNotFound, "message": "work not found"}
	default:
		return nil, nil
	}
}

// text reads one string parameter of a JSON-RPC call.
func text(value any) string {
	word, _ := value.(string)
	return word
}

// liveBoardLink dials a stand-in daemon that answers through d.
func liveBoardLink(t *testing.T, d *liveBoardDaemon) *daemonlink.Link {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		reply := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		result, refusal := d.answer(request.Method, request.Params)
		switch {
		case refusal != nil:
			reply["error"] = refusal
		case result != nil:
			reply["result"] = result
		default:
			reply["error"] = map[string]any{"code": daemonlink.CodeMethodNotFound, "message": "method not found"}
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(server.Close)
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, portText, err := net.SplitHostPort(address.Host)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: host, Port: port}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}

// liveBoardSnapshot is what the stand-in daemon serves: one project with a
// plan, an open task and the two sessions the agent runs in it.
func liveBoardSnapshot(now time.Time) daemonlink.Snapshot {
	return daemonlink.Snapshot{
		Health:   daemonlink.Health{OK: true, Status: "ok", Version: "test", ProtocolVersion: "1"},
		Projects: []daemonlink.Project{{ID: "proj", Name: "HoneyComb", RootPath: "/tmp/honeycomb", CreatedAt: now.Add(-time.Hour)}},
		Work: []daemonlink.Work{
			{WorkID: "plan-1", ProjectID: "proj", Kind: string(protocol.WorkKindPlan), Title: "Studio board",
				Status: string(protocol.WorkStatusInProgress), Version: 1, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)},
			{WorkID: "task-1", ProjectID: "proj", Kind: string(protocol.WorkKindTask), Title: "Wire the board",
				Status: string(protocol.WorkStatusOpen), Priority: string(protocol.PriorityNormal), Version: 3,
				ParentID: "plan-1", CreatedAt: now.Add(-30 * time.Minute), UpdatedAt: now.Add(-time.Minute)},
		},
		Sessions: []daemonlink.Session{
			{ID: "sess-lead", ProjectID: "proj", Title: "Board session", Agent: "claude", Running: true,
				Options:   map[string]string{"model": "claude-opus-4.6"},
				CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)},
			{ID: "sess-worker", ProjectID: "proj", Title: "Subagent work", Agent: "codex", ParentID: "sess-lead", Running: true,
				Options:   map[string]string{"model": "gpt-5.3-codex"},
				CreatedAt: now.Add(-45 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute)},
		},
	}
}

// liveBoardWindow opens the window on a stand-in daemon. The window is not
// mounted, so the writes the board makes run through on the spot.
func liveBoardWindow(t *testing.T, d *liveBoardDaemon, now time.Time) *Model {
	t.Helper()
	link := liveBoardLink(t, d)
	snap := liveBoardSnapshot(now)
	model, err := Open(context.Background(), Options{
		Link: link, Snapshot: &snap, Platform: app.PlatformLinux,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if model.mode != ModeLive {
		t.Fatalf("mode = %v, want the live workspace", model.mode)
	}
	return model
}

// liveBoardFixture is the stand-in daemon the window of one live test talks to.
func liveBoardFixture(t *testing.T) (*liveBoardDaemon, *Model, time.Time) {
	t.Helper()
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	snap := liveBoardSnapshot(now)
	d := &liveBoardDaemon{works: append([]daemonlink.Work(nil), snap.Work...)}
	return d, liveBoardWindow(t, d, now), now
}

// TestLiveTaskBoardCreatesTasksThroughTheDaemon proves the New task form of a
// live window writes the task through work.create and shows the board the
// daemon answers with: the card lands in the Open column without a restart.
func TestLiveTaskBoardCreatesTasksThroughTheDaemon(t *testing.T) {
	d, model, _ := liveBoardFixture(t)
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	model.taskComposerOpen.Set(true)
	model.taskDraft.Set("Ship the board")
	model.createTask()

	d.mu.Lock()
	created := append([]map[string]any(nil), d.created...)
	d.mu.Unlock()
	if len(created) != 1 {
		t.Fatalf("work.create was called %d times, want once", len(created))
	}
	if created[0]["projectId"] != "proj" || created[0]["title"] != "Ship the board" {
		t.Errorf("work.create params = %+v, want the active project and the title typed", created[0])
	}
	if created[0]["priority"] != string(protocol.PriorityNormal) {
		t.Errorf("work.create priority = %v, want the normal priority", created[0]["priority"])
	}
	if model.taskComposerOpen.Peek() {
		t.Error("the form stayed open after the daemon created the task")
	}
	if got := model.taskDraft.Peek(); got != "" {
		t.Errorf("the form still holds %q, want it dropped", got)
	}
	card, ok := model.Shell().Stage().Kanban().Card("work-created")
	if !ok {
		t.Fatalf("the board holds no card for the task the daemon made: %+v", model.Shell().Stage().Kanban().Items())
	}
	if card.Item.Title != "Ship the board" || card.Item.Status != protocol.WorkStatusOpen {
		t.Errorf("the new card = %+v, want the task in the Open column", card.Item)
	}
	if got, want := model.status.Peek(), ""; got != want {
		t.Errorf("status = %q, want no complaint about a task the daemon made", got)
	}
}

// TestLiveTaskBoardReportsARefusedCreate proves a create the daemon refuses is
// shown to the person instead of passing for a task that was written.
func TestLiveTaskBoardReportsARefusedCreate(t *testing.T) {
	d, model, _ := liveBoardFixture(t)
	d.refusal = map[string]any{"code": daemonlink.CodeNotFound, "message": "project proj is not found"}
	model.taskComposerOpen.Set(true)
	model.taskDraft.Set("Ship the board")
	model.createTask()

	if model.status.Peek() == "" {
		t.Error("a refused create said nothing")
	}
	if !model.taskComposerOpen.Peek() {
		t.Error("the form closed on a task the daemon refused")
	}
	if _, ok := model.Shell().Stage().Kanban().Card("work-created"); ok {
		t.Error("the board shows a card the daemon refused to make")
	}
}

// TestLiveInspectorStatusButtonsWriteThroughTheDaemon proves the status row of
// the Inspector is a real write in a live window: it sends work.update with the
// version the window last read, and the card stands in the column the daemon
// answered with.
func TestLiveInspectorStatusButtonsWriteThroughTheDaemon(t *testing.T) {
	d, model, _ := liveBoardFixture(t)
	model.setTaskStatus("task-1", protocol.WorkStatusBlocked)

	d.mu.Lock()
	updated := append([]map[string]any(nil), d.updated...)
	d.mu.Unlock()
	if len(updated) != 1 {
		t.Fatalf("work.update was called %d times, want once", len(updated))
	}
	if updated[0]["workId"] != "task-1" || updated[0]["status"] != string(protocol.WorkStatusBlocked) {
		t.Errorf("work.update params = %+v, want the task and the status picked", updated[0])
	}
	if version, _ := updated[0]["expectedVersion"].(float64); int(version) != 3 {
		t.Errorf("work.update expectedVersion = %v, want the version the snapshot carried", updated[0]["expectedVersion"])
	}
	card, ok := model.Shell().Stage().Kanban().Card("task-1")
	if !ok {
		t.Fatal("the board lost the card the Inspector moved")
	}
	if card.Item.Status != protocol.WorkStatusBlocked {
		t.Errorf("the card stands in %q, want the Blocked column", card.Item.Status)
	}
	if got, want := model.status.Peek(), ""; got != want {
		t.Errorf("status = %q, want no complaint about a status the daemon took", got)
	}
}

// TestLiveInspectorStatusButtonsReportAConflict proves a status the daemon
// refuses because the task moved on is shown to the person, and the board keeps
// the status the daemon still holds.
func TestLiveInspectorStatusButtonsReportAConflict(t *testing.T) {
	d, model, _ := liveBoardFixture(t)
	d.refusal = map[string]any{"code": codeConflict, "message": "the work changed since the window read it"}
	model.setTaskStatus("task-1", protocol.WorkStatusDone)

	if got, want := model.status.Peek(), "The work changed since the window read it"; got != want {
		t.Errorf("status = %q, want the refusal of the daemon", got)
	}
	card, ok := model.Shell().Stage().Kanban().Card("task-1")
	if !ok {
		t.Fatal("the board lost the card the daemon refused to move")
	}
	if card.Item.Status != protocol.WorkStatusOpen {
		t.Errorf("the card stands in %q, want the status the daemon still holds", card.Item.Status)
	}
}

// TestLiveHexMapShowsTheSessionsOfTheProject proves the map of a live window
// carries the conversation beside the plan: the main session leads from the
// middle with the model it runs, the session its agent dispatched rings it as a
// worker, and the tasks of the plan fill the tiles around them.
func TestLiveHexMapShowsTheSessionsOfTheProject(t *testing.T) {
	_, model, _ := liveBoardFixture(t)
	hex := model.Shell().Stage().HexMap().Snapshot()
	if len(hex.Tiles) != 3 {
		t.Fatalf("tiles = %d, want the two sessions and the task of the plan: %+v", len(hex.Tiles), hex.Tiles)
	}
	if hex.PlanID != "plan-1" || hex.PlanTitle != "Studio board" {
		t.Errorf("plan = %q %q, want the active plan of the project", hex.PlanID, hex.PlanTitle)
	}
	tiles := map[string]protocol.HexTile{}
	for _, tile := range hex.Tiles {
		tiles[tile.WorkID] = tile
	}
	lead, ok := tiles["session:sess-lead"]
	if !ok {
		t.Fatalf("the main session has no tile: %+v", hex.Tiles)
	}
	if lead.Coord != (protocol.AxialCoord{}) {
		t.Errorf("the main session coord = %+v, want the middle of the map", lead.Coord)
	}
	if lead.Bee == nil || lead.Bee.Role != protocol.RunRoleLead || lead.Bee.Model != "claude-opus-4.6" {
		t.Errorf("the main session bee = %+v, want the lead on the model it runs", lead.Bee)
	}
	worker, ok := tiles["session:sess-worker"]
	if !ok {
		t.Fatalf("the dispatched session has no tile: %+v", hex.Tiles)
	}
	if worker.Coord == (protocol.AxialCoord{}) {
		t.Error("the dispatched session took the middle of the map")
	}
	if worker.Bee == nil || worker.Bee.Role != protocol.RunRoleWorker || worker.Bee.Model != "gpt-5.3-codex" {
		t.Errorf("the dispatched session bee = %+v, want a worker on the model it runs", worker.Bee)
	}
	if task, ok := tiles["task-1"]; !ok || task.Coord == (protocol.AxialCoord{}) {
		t.Errorf("the task tile = %+v, want the open task beside the sessions", task)
	}
}

// TestLiveTaskBoardConfirmsCreateEvenWhenRefreshFails proves that once
// work.create returns a persisted card, Studio commits it locally, clears the
// draft, and closes the composer immediately even if the follow-up work.list
// refresh fails or times out, preventing duplicate card creation on retry.
func TestLiveTaskBoardConfirmsCreateEvenWhenRefreshFails(t *testing.T) {
	d, model, _ := liveBoardFixture(t)
	d.listRefusal = map[string]any{"code": -32000, "message": "refresh timed out"}
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	model.taskComposerOpen.Set(true)
	model.taskDraft.Set("No duplicate card")
	model.createTask()

	if model.taskComposerOpen.Peek() {
		t.Error("the composer stayed open after work.create succeeded")
	}
	if got := model.taskDraft.Peek(); got != "" {
		t.Errorf("taskDraft = %q, want empty after work.create succeeded", got)
	}
	if model.taskSaving {
		t.Error("taskSaving remained true after work.create completed")
	}
	card, ok := model.Shell().Stage().Kanban().Card("work-created")
	if !ok {
		t.Fatalf("the board is missing the confirmed card: %+v", model.Shell().Stage().Kanban().Items())
	}
	if card.Item.Title != "No duplicate card" || card.Item.Status != protocol.WorkStatusOpen {
		t.Errorf("card = %+v, want No duplicate card in Open", card.Item)
	}

	// A follow-up submit attempt must not send a second work.create RPC.
	model.createTask()
	d.mu.Lock()
	createdCount := len(d.created)
	d.mu.Unlock()
	if createdCount != 1 {
		t.Fatalf("work.create was called %d times, want 1", createdCount)
	}
}

// TestLiveTaskBoardPreventsDuplicateSubmitWhileInFlight proves that a second
// submit while work.create is in flight is ignored, and that the composer
// closes as soon as work.create returns even if the follow-up refresh is slow.
func TestLiveTaskBoardPreventsDuplicateSubmitWhileInFlight(t *testing.T) {
	d, model, _ := liveBoardFixture(t)
	d.createBlock = make(chan struct{})
	d.listBlock = make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-d.listBlock:
		default:
			close(d.listBlock)
		}
	})

	posted := make(chan func(), 8)
	model.post = func(fn func()) { posted <- fn }
	if err := model.ShowView(stage.ViewKanban); err != nil {
		t.Fatalf("ShowView(kanban): %v", err)
	}
	model.taskComposerOpen.Set(true)
	model.taskDraft.Set("Async single create")

	model.createTask()
	// Second click while work.create is still in flight must be ignored.
	model.createTask()

	close(d.createBlock)
	select {
	case apply := <-posted:
		apply()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for work.create UI callback")
	}

	if model.taskComposerOpen.Peek() {
		t.Error("composer stayed open while slow follow-up work.list was still blocked")
	}
	if got := model.taskDraft.Peek(); got != "" {
		t.Errorf("taskDraft = %q, want empty immediately after work.create", got)
	}
	if _, ok := model.Shell().Stage().Kanban().Card("work-created"); !ok {
		t.Fatal("confirmed card missing from board before slow work.list returned")
	}

	d.mu.Lock()
	createdCount := len(d.created)
	d.mu.Unlock()
	if createdCount != 1 {
		t.Fatalf("work.create was called %d times, want 1", createdCount)
	}

	close(d.listBlock)
	select {
	case apply := <-posted:
		apply()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for follow-up work.list callback")
	}
}
