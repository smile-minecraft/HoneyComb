package daemonlink

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// loadSessions loads a snapshot from a daemon that has the given sessions and
// answers session.state with state.
func loadSessions(t *testing.T, sessions []map[string]any, state func(id string) (any, map[string]any)) Snapshot {
	t.Helper()
	return loadSnapshotPages(t, sessions, state, func(int, int) []Work { return []Work{} })
}

func loadSnapshotPages(t *testing.T, sessions []map[string]any, state func(string) (any, map[string]any), work func(int, int) []Work) Snapshot {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		answer := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		switch request.Method {
		case "system.health":
			answer["result"] = map[string]any{"status": "ok", "ok": true}
		case MethodWorkList:
			offset, _ := request.Params["offset"].(float64)
			limit, _ := request.Params["limit"].(float64)
			answer["result"] = work(int(offset), int(limit))
		case MethodSessionList:
			answer["result"] = sessions
		case MethodSessionState:
			id, _ := request.Params["sessionId"].(string)
			result, refusal := state(id)
			if refusal != nil {
				answer["error"] = refusal
			} else {
				answer["result"] = result
			}
		default:
			answer["error"] = map[string]any{"code": -32601, "message": "method not found"}
		}
		_ = json.NewEncoder(w).Encode(answer)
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
	port, _ := strconv.Atoi(portText)
	link, err := Dial(app.Endpoint{Host: host, Port: port}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	snap, err := link.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestLoadSaysWhichSessionsWaitForTheUser(t *testing.T) {
	sessions := []map[string]any{
		{"id": "idle", "title": "idle"},
		{"id": "gone", "title": "gone", "running": true},
		{"id": "works", "title": "works", "running": true, "parentId": "idle"},
		{"id": "asks", "title": "asks", "running": true, "parentId": "idle"},
	}
	snap := loadSessions(t, sessions, func(id string) (any, map[string]any) {
		switch id {
		case "idle":
			t.Error("a session that does not run is asked")
		case "gone":
			return nil, map[string]any{"code": CodeNotFound, "message": "session is not found"}
		case "asks":
			return SessionRun{SessionID: id, Status: RunAwaitingPermission}, nil
		}
		return SessionRun{SessionID: id, Status: RunRunning}, nil
	})
	rows := SidebarSessions(snap.Sessions, snap.Badge)
	if len(rows) != len(sessions) {
		t.Fatalf("rows = %+v", rows)
	}
	for _, row := range rows {
		if row.Waiting != (row.ID == "asks") {
			t.Errorf("%s: waiting = %t", row.ID, row.Waiting)
		}
		if want := map[string]string{"works": "idle", "asks": "idle"}[row.ID]; row.ParentID != want {
			t.Errorf("%s: parent = %q, want %q", row.ID, row.ParentID, want)
		}
	}
}

func TestLoadAsksAnOlderDaemonOnce(t *testing.T) {
	var asked atomic.Int32
	snap := loadSessions(t, []map[string]any{
		{"id": "a", "title": "a", "running": true}, {"id": "b", "title": "b", "running": true},
	}, func(string) (any, map[string]any) {
		asked.Add(1)
		return nil, map[string]any{"code": -32601, "message": "method not found"}
	})
	if len(snap.Sessions) != 2 || snap.Sessions[0].Waiting || asked.Load() != 1 {
		t.Errorf("sessions = %+v after %d questions, want both and one question", snap.Sessions, asked.Load())
	}
}

func TestLoadIncludesNewTasksBeyondFirstPage(t *testing.T) {
	snap := loadSnapshotPages(t, []map[string]any{}, nil, func(offset, limit int) []Work {
		if limit <= 0 {
			t.Error("missing page limit")
			return nil
		}
		if offset == 0 {
			page := make([]Work, limit)
			for i := range page {
				page[i].WorkID = strconv.Itoa(i)
			}
			return page
		}
		if offset != limit {
			t.Errorf("offset %d, want %d", offset, limit)
		}
		return []Work{{WorkID: "new", ProjectID: "new-project", Kind: "task"}}
	})
	items := WorkItems(snap.Work, "new-project")
	if len(items) != 1 || items[0].ID != "new" {
		t.Fatalf("new project items = %v", items)
	}
}

func TestLoadStopsWhenOlderDaemonRepeatsFirstPage(t *testing.T) {
	var calls atomic.Int32
	snap := loadSnapshotPages(t, []map[string]any{}, nil, func(_, limit int) []Work {
		calls.Add(1)
		page := make([]Work, limit)
		for i := range page {
			page[i].WorkID = strconv.Itoa(i)
		}
		return page
	})
	if calls.Load() != 2 {
		t.Fatalf("work.list calls = %d, want 2", calls.Load())
	}
	if len(snap.Work) != 500 {
		t.Fatalf("loaded work count = %d, want 500 without duplicates", len(snap.Work))
	}
}
