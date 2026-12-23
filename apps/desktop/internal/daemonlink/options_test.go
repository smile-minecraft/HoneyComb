package daemonlink_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// fakeOptionGateway answers the calls a window makes for the options of its
// agent and keeps the params of each one.
func fakeOptionGateway(t *testing.T) (*daemonlink.Link, func() map[string]map[string]any) {
	t.Helper()
	var mu sync.Mutex
	asked := map[string]map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc" {
			http.NotFound(w, r)
			return
		}
		var request struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		params := map[string]any{}
		_ = json.Unmarshal(request.Params, &params)
		mu.Lock()
		asked[request.Method] = params
		mu.Unlock()
		result := any(nil)
		switch request.Method {
		case daemonlink.MethodAgentOptions:
			result = []daemonlink.AgentOption{{
				ID: "model", Name: "Model", Category: daemonlink.AgentOptionModel, Current: "sonnet",
				Choices: []daemonlink.AgentOptionChoice{{Value: "sonnet", Name: "Sonnet"}},
			}}
		case daemonlink.MethodSessionCreate:
			result = daemonlink.Session{
				ID: "sess-1", Title: "Plant roses", Agent: "claude",
				Options: map[string]string{"model": "sonnet"},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
	}))
	t.Cleanup(server.Close)
	host := strings.TrimPrefix(server.URL, "http://")
	hostname, port, _ := strings.Cut(host, ":")
	portNumber := 0
	for _, c := range port {
		portNumber = portNumber*10 + int(c-'0')
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: hostname, Port: portNumber}, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	return link, func() map[string]map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return asked
	}
}

func TestTheOptionCallsCarryWhatTheWindowPicked(t *testing.T) {
	link, asked := fakeOptionGateway(t)
	ctx := context.Background()

	options, err := link.AgentOptions(ctx, daemonlink.AgentOptionsParams{Agent: "claude", ProjectID: "proj-1"})
	if err != nil {
		t.Fatalf("AgentOptions: %v", err)
	}
	if len(options) != 1 || options[0].Current != "sonnet" || len(options[0].Choices) != 1 {
		t.Errorf("options = %+v", options)
	}
	question := asked()[daemonlink.MethodAgentOptions]
	if question["agent"] != "claude" || question["projectId"] != "proj-1" {
		t.Errorf("question = %v, want the agent and the project", question)
	}
	if _, ok := question["fresh"]; ok {
		t.Errorf("question = %v, want no fresh flag when the window asks for a remembered answer", question)
	}
	if _, ok := question["options"]; ok {
		t.Errorf("question = %v, want no options before there are picks", question)
	}

	// A retry after a failure asks the daemon to forget what it remembered.
	if _, err := link.AgentOptions(ctx, daemonlink.AgentOptionsParams{
		Agent: "claude", ProjectID: "proj-1", Options: map[string]string{"model": "opus"}, Fresh: true,
	}); err != nil {
		t.Fatalf("AgentOptions fresh: %v", err)
	}
	question = asked()[daemonlink.MethodAgentOptions]
	if question["fresh"] != true {
		t.Errorf("question = %v, want a fresh question", question)
	}
	if picked, _ := question["options"].(map[string]any); picked["model"] != "opus" {
		t.Errorf("question = %v, want the picks asked with", question)
	}

	if err := link.ConfigureSession(ctx, "sess-9", map[string]string{"thought_level": "high"}); err != nil {
		t.Fatalf("ConfigureSession: %v", err)
	}
	configure := asked()[daemonlink.MethodSessionConfigure]
	if configure["sessionId"] != "sess-9" {
		t.Errorf("configure = %v, want the session", configure)
	}
	if picked, _ := configure["options"].(map[string]any); picked["thought_level"] != "high" {
		t.Errorf("configure = %v, want the picks merged into the session", configure)
	}

	session, err := link.CreateSessionWithOptions(ctx, "proj-1", "Plant roses", "claude", map[string]string{"model": "opus"})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	if session.ID != "sess-1" || session.Options["model"] != "sonnet" {
		t.Errorf("session = %+v", session)
	}
	created := asked()[daemonlink.MethodSessionCreate]
	if created["projectId"] != "proj-1" || created["title"] != "Plant roses" || created["agent"] != "claude" {
		t.Errorf("create = %v, want the project, the title and the agent", created)
	}
	if picked, _ := created["options"].(map[string]any); picked["model"] != "opus" {
		t.Errorf("create = %v, want the picks the user made", created)
	}

	// A conversation without picks sends the same request as one made without
	// options at all.
	if _, err := link.CreateSessionWithOptions(ctx, "proj-1", "Water the roses", "claude", nil); err != nil {
		t.Fatalf("CreateSessionWithOptions without picks: %v", err)
	}
	if _, ok := asked()[daemonlink.MethodSessionCreate]["options"]; ok {
		t.Errorf("create = %v, want no options key when nothing was picked", asked()[daemonlink.MethodSessionCreate])
	}
}
