package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/stage"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestSessionRunTypingBarSitsUnderComposerAndStaysCompact(t *testing.T) {
	m, tt := conversationWindow(t)
	tt.Frame()
	m.run.session = "example"
	m.run.run = daemonlink.SessionRun{Status: daemonlink.RunRunning, AgentName: "Codex"}
	m.refresh()
	tt.Frame()

	composer, ok := tt.Find("Conversation composer")
	if !ok {
		t.Fatal("missing composer")
	}
	hint, ok := tt.Find("Session run")
	if !ok {
		t.Fatalf("missing the compact working bar: %q", tt.Texts())
	}
	if hint.H > 24 {
		t.Errorf("working bar height = %v, want a compact row", hint.H)
	}
	if hint.Y < composer.Y+composer.H-1 {
		t.Errorf("working bar at %v sits above the composer at %v", hint, composer)
	}
	if !tt.HasText("Codex is working") {
		t.Errorf("working bar misses the agent status: %q", tt.Texts())
	}
	if _, ok := tt.Find("Session notices"); ok {
		t.Error("a plain running turn drew the heavy notices panel")
	}
	stop, ok := tt.Find("Stop")
	if !ok {
		t.Fatalf("missing the stop control: %q", tt.Texts())
	}
	if stop.H > 22 {
		t.Errorf("stop control height = %v, want a light text button", stop.H)
	}
	if err := tt.Click("Stop"); err != nil {
		t.Fatalf("Click(Stop): %v", err)
	}
}

func TestSessionRunTypingBarNamesStartingAndWaitingStates(t *testing.T) {
	m, tt := conversationWindow(t)
	tt.Frame()
	m.run.session = "example"
	m.run.run = daemonlink.SessionRun{Status: daemonlink.RunStarting, AgentName: "Codex"}
	m.refresh()
	tt.Frame()
	if !tt.HasText("Starting Codex") {
		t.Errorf("starting bar misses its status: %q", tt.Texts())
	}
	if _, ok := tt.Find("Session notices"); ok {
		t.Error("a starting turn without a question drew the heavy notices panel")
	}

	m.run.run = daemonlink.SessionRun{
		Status: daemonlink.RunAwaitingPermission, AgentName: "Codex",
		Permissions: []daemonlink.PermissionPrompt{{
			ID: "p1", Title: "Run a command",
			Choices: []daemonlink.PermissionChoice{{ID: "once", Name: "Allow once"}},
		}},
	}
	m.refresh()
	tt.Frame()
	if !tt.HasText("Codex is waiting for your answer") {
		t.Errorf("waiting bar misses its status: %q", tt.Texts())
	}
	notices, ok := tt.Find("Session notices")
	if !ok {
		t.Fatal("a permission question did not draw the notices panel")
	}
	composer, ok := tt.Find("Conversation composer")
	if !ok {
		t.Fatal("missing composer")
	}
	if notices.Y+notices.H > composer.Y+1 {
		t.Errorf("permission notices at %v overlap the composer at %v", notices, composer)
	}
	hint, ok := tt.Find("Session run")
	if !ok || hint.Y < composer.Y+composer.H-1 {
		t.Errorf("waiting bar %v does not sit under composer %v", hint, composer)
	}
}

func TestSessionRunTypingBarHidesWhenIdle(t *testing.T) {
	m, tt := conversationWindow(t)
	tt.Frame()
	m.run.session = "example"
	m.run.run = daemonlink.SessionRun{Status: daemonlink.RunIdle, AgentName: "Codex"}
	m.refresh()
	tt.Frame()
	if _, ok := tt.Find("Session run"); ok {
		t.Error("an idle turn still drew the working bar")
	}
	if tt.HasText("Codex is working") {
		t.Errorf("an idle turn still names the agent as working: %q", tt.Texts())
	}
}

func TestLiveTranscriptRestoresMultiTurnWorkGroupsWithoutDuplication(t *testing.T) {
	daemon, _, _, session, _ := startSeededDaemon(t, false)
	t1Start := fixedNow().Add(-5 * time.Minute)
	t1End := t1Start.Add(3 * time.Second)
	t2Start := fixedNow().Add(-2 * time.Minute)
	t2End := t2Start.Add(4 * time.Second)

	messages := []daemonlink.SessionMessage{
		{ID: "m1", SessionID: session.ID, Role: "user", Author: "Smile", Text: "First prompt", CreatedAt: t1Start.Add(-time.Second)},
		{ID: "m2", SessionID: session.ID, Role: "agent", Author: "WorkBee", Text: "First answer", CreatedAt: t1End.Add(time.Second)},
		{ID: "m3", SessionID: session.ID, Role: "user", Author: "Smile", Text: "Second prompt", CreatedAt: t2Start.Add(-time.Second)},
		{ID: "m4", SessionID: session.ID, Role: "agent", Author: "WorkBee", Text: "Second answer", CreatedAt: t2End.Add(time.Second)},
	}
	groups := []protocol.TurnWorkGroup{
		{
			ID: "turn-1", SessionID: session.ID, TurnID: "turn-1", Title: "Turn 1",
			Status: protocol.TurnStatusCompleted, StartedAt: t1Start, EndedAt: &t1End, DurationMs: 3000,
			Steps: []protocol.TurnWorkStep{{ID: "s1", Kind: "run", Label: "Run tests", Input: "go test ./...", Output: "ok", Status: protocol.TurnStatusCompleted}},
		},
		{
			ID: "turn-2", SessionID: session.ID, TurnID: "turn-2", Title: "Turn 2",
			Status: protocol.TurnStatusCompleted, StartedAt: t2Start, EndedAt: &t2End, DurationMs: 4000,
			Steps: []protocol.TurnWorkStep{{ID: "s2", Kind: "edit", Label: "Edit main.go", FilePath: "main.go", Diff: "@@ -1 +1 @@\n-a\n+b\n", Status: protocol.TurnStatusCompleted}},
		},
	}

	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "honeycombd"})
	proxy.Transport = &http.Transport{DialContext: daemonDialContext(daemon.Socket)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rpc" {
			var req struct {
				ID     any             `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			body := readBodyAndRewind(t, r)
			if json.Unmarshal(body, &req) == nil {
				switch req.Method {
				case daemonlink.MethodSessionMessages:
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": messages})
					return
				case daemonlink.MethodSessionWorkGroups:
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": groups})
					return
				case daemonlink.MethodSessionState:
					// session.state also reports the latest turn (turn-2); Studio must
					// update it in place rather than duplicating turn-2.
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": daemonlink.SessionRun{
						SessionID: session.ID, Agent: "workbee", AgentName: "WorkBee",
						SupportsSessionSteer: true, Status: daemonlink.RunIdle, Turn: &groups[1],
					}})
					return
				}
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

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
	t.Cleanup(func() { _ = link.Close() })

	model, tt := openLiveWindow(t, Options{Link: link})
	click(t, tt, "live-session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.live.transcript == session.ID && model.run.run.SessionID == session.ID &&
			len(model.Shell().Stage().Conversation().Groups()) == 2
	}, "both persisted turn work groups to load")

	conv := model.Shell().Stage().Conversation()
	gotGroups := conv.Groups()
	if len(gotGroups) != 2 || gotGroups[0].ID != "turn-1" || gotGroups[1].ID != "turn-2" {
		t.Fatalf("restored groups = %+v, want [turn-1, turn-2] without duplicates", gotGroups)
	}
	entries := conv.Entries()
	if len(entries) != 6 {
		t.Fatalf("entries len = %d, want 6 (4 messages + 2 interleaved work groups)", len(entries))
	}
	if entries[0].Kind != stage.EntryBotMessage || entries[1].Kind != stage.EntryWorkGroup || entries[2].Kind != stage.EntryBotMessage ||
		entries[3].Kind != stage.EntryBotMessage || entries[4].Kind != stage.EntryWorkGroup || entries[5].Kind != stage.EntryBotMessage {
		t.Fatalf("unexpected interleaved order: %+v", entries)
	}

	// Simulate a live streaming turn arriving after reload.
	liveTurn := protocol.TurnWorkGroup{
		ID: "turn-3", SessionID: session.ID, TurnID: "turn-3",
		Status: protocol.TurnStatusRunning, StartedAt: fixedNow(),
		Steps: []protocol.TurnWorkStep{{ID: "s3", Kind: "run", Label: "Running live step", Status: protocol.TurnStatusRunning}},
	}
	model.applySessionRun(daemonlink.SessionRun{
		SessionID: session.ID, Agent: "workbee", AgentName: "WorkBee",
		Status: daemonlink.RunRunning, Turn: &liveTurn, Draft: "Streaming reply...",
	})
	if got := len(conv.Groups()); got != 3 {
		t.Fatalf("groups after live turn = %d, want 3", got)
	}
}

func daemonDialContext(socket string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}
}

func readBodyAndRewind(t *testing.T, r *http.Request) []byte {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read request body: %v", err)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	return body
}

func TestPermissionCardExpandsFullDetailsAndOpensDeck(t *testing.T) {
	m, tt := conversationWindow(t)
	tmp := t.TempDir()
	m.ws.root = tmp
	if err := os.WriteFile(filepath.Join(tmp, "app.go"), []byte("package app\n"), 0o600); err != nil {
		t.Fatalf("write app.go: %v", err)
	}
	tt.Frame()

	var lines []string
	lines = append(lines, "app.go")
	for i := 1; i <= 14; i++ {
		lines = append(lines, "+ added line "+strconv.Itoa(i))
	}
	lines = append(lines, "+ final tail line beyond preview")

	m.run.session = "example"
	m.run.run = daemonlink.SessionRun{
		SessionID: "example",
		Status:    daemonlink.RunAwaitingPermission,
		AgentName: "Codex",
		Permissions: []daemonlink.PermissionPrompt{{
			ID:     "perm-long-1",
			Title:  "Edit app.go",
			Detail: strings.Join(lines, "\n"),
			Choices: []daemonlink.PermissionChoice{
				{ID: "allow", Name: "Allow", Kind: "allow_once"},
				{ID: "reject", Name: "Reject", Kind: "reject_once"},
			},
		}},
	}
	m.refresh()
	tt.Frame()
	tt.Frame()

	if !tt.HasText("Show full details") {
		t.Fatalf("long permission card missing Show full details toggle: %q", tt.Texts())
	}
	if tt.HasText("+ final tail line beyond preview") {
		t.Fatal("long permission card showed full tail before expanding")
	}
	if err := tt.Click("Show full details"); err != nil {
		t.Fatalf("click Show full details: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if !tt.HasText("+ final tail line beyond preview") {
		t.Fatalf("expanded permission card missing full tail: %q", tt.Texts())
	}
	if err := tt.Click("Open in Deck"); err != nil {
		t.Fatalf("click Open in Deck: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if m.Shell().Deck().Collapsed() {
		t.Error("clicking Open in Deck on permission card left Deck collapsed")
	}
	if got := m.Shell().Deck().Editor().Path(); got != "app.go" {
		t.Errorf("Deck editor path = %q, want app.go", got)
	}
}

func TestPermissionDeckPathHandlesExtensionlessSpacesAndRejectsOutOfRoot(t *testing.T) {
	const root = "/repo/garden"
	for _, tc := range []struct {
		name   string
		prompt daemonlink.PermissionPrompt
		want   string
	}{
		{"extensionless root file", daemonlink.PermissionPrompt{Title: "Edit Dockerfile", Detail: "Dockerfile\n+ RUN make"}, "Dockerfile"},
		{"file with spaces", daemonlink.PermissionPrompt{Title: "Edit Release Notes.md", Detail: "Release Notes.md\n+ v2"}, "Release Notes.md"},
		{"prose title prefers diff header", daemonlink.PermissionPrompt{Title: "Edit the configuration", Detail: "config.toml\n- old\n+ new"}, "config.toml"},
		{"bracketed filename", daemonlink.PermissionPrompt{Title: "Edit [Content_Types].xml", Detail: "[Content_Types].xml\n+ <Types/>"}, "[Content_Types].xml"},
		{"diff header with spaces", daemonlink.PermissionPrompt{Title: "Apply patch", Detail: "docs/Release Notes.md\n- old\n+ new"}, "docs/Release Notes.md"},
		{"shell command is not a file", daemonlink.PermissionPrompt{Title: "Run a command", Detail: "make deploy"}, ""},
		{"out of root path rejected", daemonlink.PermissionPrompt{Title: "Edit /etc/hosts"}, ""},
		{"sibling prefix rejected", daemonlink.PermissionPrompt{Title: "Edit /repo/garden-other/main.go"}, ""},
	} {
		if got := permissionDeckPath(tc.prompt, root); got != tc.want {
			t.Errorf("%s: permissionDeckPath = %q, want %q", tc.name, got, tc.want)
		}
	}
}
