package daemonlink

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
)

// fakeDaemon serves the JSON-RPC endpoint a link dials. answer receives the
// method and the params the link sent and returns the result or the error the
// daemon would answer with; a nil result and a nil error answers method not
// found.
func fakeDaemon(t *testing.T, answer func(method string, params map[string]any) (any, map[string]any)) *Link {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		reply := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		result, refusal := answer(request.Method, request.Params)
		switch {
		case refusal != nil:
			reply["error"] = refusal
		case result != nil:
			reply["result"] = result
		default:
			reply["error"] = map[string]any{"code": CodeMethodNotFound, "message": "method not found"}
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
	link, err := Dial(app.Endpoint{Host: host, Port: port}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}

// TestCreateWorkWritesThroughWorkCreate proves the board's New task control
// writes the task the daemon owns: the call names the project, the title and
// the priority, and the created item comes back with its id and version.
func TestCreateWorkWritesThroughWorkCreate(t *testing.T) {
	var got map[string]any
	link := fakeDaemon(t, func(method string, params map[string]any) (any, map[string]any) {
		if method != MethodWorkCreate {
			return nil, nil
		}
		got = params
		return map[string]any{
			"workId": "work-7", "projectId": "proj", "kind": "task", "title": "Ship the board",
			"status": "open", "priority": "high", "version": 1,
		}, nil
	})
	work, err := link.CreateWork(context.Background(), "proj", "Ship the board", "high")
	if err != nil {
		t.Fatalf("CreateWork: %v", err)
	}
	if got["projectId"] != "proj" || got["title"] != "Ship the board" || got["priority"] != "high" {
		t.Errorf("work.create params = %+v, want the project, the title and the priority", got)
	}
	if work.WorkID != "work-7" || work.Title != "Ship the board" || work.Version != 1 {
		t.Errorf("created work = %+v, want the item the daemon made", work)
	}
}

// TestCreateWorkLeavesThePriorityToTheDaemonWhenNoneIsPicked proves an empty
// priority is not sent as an empty value the daemon would refuse.
func TestCreateWorkLeavesThePriorityToTheDaemonWhenNoneIsPicked(t *testing.T) {
	var got map[string]any
	link := fakeDaemon(t, func(method string, params map[string]any) (any, map[string]any) {
		if method != MethodWorkCreate {
			return nil, nil
		}
		got = params
		return map[string]any{"workId": "work-8", "projectId": "proj", "title": "Ship the board", "status": "open", "version": 1}, nil
	})
	if _, err := link.CreateWork(context.Background(), "proj", "Ship the board", "  "); err != nil {
		t.Fatalf("CreateWork: %v", err)
	}
	if _, sent := got["priority"]; sent {
		t.Errorf("work.create params = %+v, want no priority at all", got)
	}
}

// TestUpdateWorkStatusWritesThroughWorkUpdate proves the status controls of the
// Inspector write the change back with the version the window last read, so a
// task another writer changed in the meantime is refused instead of overwritten.
func TestUpdateWorkStatusWritesThroughWorkUpdate(t *testing.T) {
	var got map[string]any
	link := fakeDaemon(t, func(method string, params map[string]any) (any, map[string]any) {
		if method != MethodWorkUpdate {
			return nil, nil
		}
		got = params
		return map[string]any{"workId": "work-7", "projectId": "proj", "title": "Ship the board", "status": "blocked", "version": 4}, nil
	})
	if err := link.UpdateWorkStatus(context.Background(), "work-7", 3, "blocked"); err != nil {
		t.Fatalf("UpdateWorkStatus: %v", err)
	}
	if got["workId"] != "work-7" || got["status"] != "blocked" {
		t.Errorf("work.update params = %+v, want the task and its new status", got)
	}
	if version, ok := got["expectedVersion"].(float64); !ok || version != 3 {
		t.Errorf("work.update expectedVersion = %v, want the version the window read", got["expectedVersion"])
	}
}

// TestUpdateWorkStatusReportsTheRefusalOfTheDaemon proves a status the daemon
// refuses reaches the window as an error it can show instead of a silent
// success.
func TestUpdateWorkStatusReportsTheRefusalOfTheDaemon(t *testing.T) {
	link := fakeDaemon(t, func(method string, params map[string]any) (any, map[string]any) {
		if method != MethodWorkUpdate {
			return nil, nil
		}
		return nil, map[string]any{"code": CodeNotFound, "message": "work work-7 is not found"}
	})
	err := link.UpdateWorkStatus(context.Background(), "work-7", 3, "blocked")
	if err == nil {
		t.Fatal("UpdateWorkStatus succeeded on a refusal")
	}
	if !IsNotFound(err) {
		t.Errorf("UpdateWorkStatus error = %v, want the refusal of the daemon", err)
	}
}
