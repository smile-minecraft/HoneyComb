package daemonlink_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestSessionWorkGroupsRoundTrip(t *testing.T) {
	var gotMethod string
	var gotParams struct {
		SessionID string `json:"sessionId"`
		Limit     int    `json:"limit"`
	}
	want := []protocol.TurnWorkGroup{
		{
			ID:        "turn-1",
			SessionID: "ses-1",
			Title:     "Turn 1",
			Status:    protocol.TurnStatusCompleted,
			StartedAt: time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC),
			Steps: []protocol.TurnWorkStep{{
				ID:     "s1",
				Label:  "Run checks",
				Input:  "go test ./...",
				Output: "PASS",
				Status: protocol.TurnStatusCompleted,
			}},
		},
		{
			ID:        "turn-2",
			SessionID: "ses-1",
			Title:     "Turn 2",
			Status:    protocol.TurnStatusCompleted,
			StartedAt: time.Date(2027, 1, 2, 10, 1, 0, 0, time.UTC),
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotMethod = req.Method
		_ = json.Unmarshal(req.Params, &gotParams)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  want,
		})
	}))
	defer server.Close()

	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: parsed.Hostname(), Port: port}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = link.Close() }()

	groups, err := link.SessionWorkGroups(context.Background(), "ses-1", 10)
	if err != nil {
		t.Fatalf("SessionWorkGroups() error = %v", err)
	}
	if gotMethod != daemonlink.MethodSessionWorkGroups {
		t.Errorf("method = %q, want %q", gotMethod, daemonlink.MethodSessionWorkGroups)
	}
	if gotParams.SessionID != "ses-1" || gotParams.Limit != 10 {
		t.Errorf("params = %+v, want sessionId=ses-1 limit=10", gotParams)
	}
	if len(groups) != 2 || groups[0].ID != "turn-1" || groups[1].ID != "turn-2" {
		t.Fatalf("groups = %+v, want 2 work groups", groups)
	}
}
