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
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// agentStub answers the session run methods in front of a real honeycombd, so
// a test decides what the agent is doing while projects, sessions, messages
// and events stay the daemon's own.
type agentStub struct {
	mu      sync.Mutex
	run     daemonlink.SessionRun
	changes daemonlink.SessionChanges
	calls   []string
	refuse  string
}

func (a *agentStub) set(run daemonlink.SessionRun, changes daemonlink.SessionChanges) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.run, a.changes = run, changes
}

func (a *agentStub) called(want string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, call := range a.calls {
		if call == want {
			return true
		}
	}
	return false
}

// answer handles one run method. It reports false for every other method.
func (a *agentStub) answer(method string, params map[string]string) (result any, refusal string, handled bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := params["sessionId"]
	switch method {
	case daemonlink.MethodSessionState:
		run := a.run
		run.SessionID = id
		if run.Status == "" {
			run.Status = daemonlink.RunIdle
		}
		return run, "", true
	case daemonlink.MethodSessionChanges:
		changes := a.changes
		changes.SessionID = id
		return changes, "", true
	case daemonlink.MethodSessionCancel:
		a.calls = append(a.calls, "cancel")
		a.run.Status = daemonlink.RunIdle
	case daemonlink.MethodSessionPermissionRespond:
		a.calls = append(a.calls, "permission "+params["permissionId"]+" "+params["choiceId"])
		a.run.Status, a.run.Permissions = daemonlink.RunRunning, nil
	case daemonlink.MethodSessionChangesApply:
		if a.refuse != "" {
			return nil, a.refuse, true
		}
		a.calls = append(a.calls, "apply "+params["digest"])
		a.changes = daemonlink.SessionChanges{}
	case daemonlink.MethodSessionChangesDiscard:
		a.calls = append(a.calls, "discard "+params["digest"])
		a.changes = daemonlink.SessionChanges{}
	default:
		return nil, "", false
	}
	return map[string]bool{"ok": true}, "", true
}

// front serves the stub and passes everything else on to the daemon.
func (a *agentStub) front(t *testing.T, socket string) *daemonlink.Link {
	t.Helper()
	target := &url.URL{Scheme: "http", Host: "honeycombd"}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rpc" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			var request struct {
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			_ = json.Unmarshal(body, &request)
			var params map[string]string
			_ = json.Unmarshal(request.Params, &params)
			if result, refusal, handled := a.answer(request.Method, params); handled {
				answer := map[string]any{"jsonrpc": "2.0", "id": 1, "result": result}
				if refusal != "" {
					answer = map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32000, "message": refusal}}
				}
				_ = json.NewEncoder(w).Encode(answer)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	address, ok := server.Listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("stub listens on %v", server.Listener.Addr())
	}
	link, err := daemonlink.Dial(app.Endpoint{Host: address.IP.String(), Port: address.Port}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	return link
}

// openLiveWindow mounts a live window of the default size.
func openLiveWindow(t *testing.T, opts Options) (*Model, *ui.Tester) {
	t.Helper()
	opts.Platform = app.PlatformMacOS
	model, err := Open(daemontest.Context(t), opts)
	if err != nil {
		t.Fatalf("Open live: %v", err)
	}
	t.Cleanup(model.Close)
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, DefaultWindowHeight, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	return model, tt
}

// openAgentWindow opens the seeded session of a live window whose agent the
// test controls.
func openAgentWindow(t *testing.T, stub *agentStub) (*Model, *ui.Tester, string) {
	t.Helper()
	daemon, _, _, session, _ := startSeededDaemon(t, false)
	model, tt := openLiveWindow(t, Options{Link: stub.front(t, daemon.Socket)})
	click(t, tt, "live-session")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return model.run.session == session.ID && model.run.run.SessionID == session.ID
	}, "the run of the session is read")
	return model, tt, session.ID
}

func reviewChanges() daemonlink.SessionChanges {
	return daemonlink.SessionChanges{
		Digest: "digest-1",
		Files: []daemonlink.SessionFileChange{
			{Path: "main.go", Status: "modified", Additions: 1, Deletions: 1},
			{Path: "notes.txt", Status: "added", Additions: 2},
		},
		Diff: "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1,1 +1,1 @@\n-old line\n+new line\n" +
			"diff --git a/notes.txt b/notes.txt\n--- /dev/null\n+++ b/notes.txt\n@@ -0,0 +1,2 @@\n+first note\n+second note\n",
	}
}

func TestAddProjectOpensItWithAnEmptyConversation(t *testing.T) {
	_, link, _, _, _ := startSeededDaemon(t, false)
	root := filepath.Join(t.TempDir(), "garden")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "init").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	model, tt := openLiveWindow(t, Options{Link: link, PickFolder: func() (string, error) { return root, nil }})

	click(t, tt, "Add project")
	waitUntil(t, tt, 5*time.Second, func() bool {
		active := model.Shell().Rail().ActiveProjectID()
		for _, project := range model.Shell().Rail().Projects() {
			if project.ID == active {
				return project.Name == "garden"
			}
		}
		return false
	}, "the new project is active")
	if model.Root() != root {
		t.Errorf("Root = %q, want %q", model.Root(), root)
	}
	if tt.HasText("live-session") {
		t.Error("the new project shows the session of another project")
	}
	if !tt.HasText("Describe what you want changed.") {
		t.Errorf("no invitation to write the first message: %q", tt.Texts())
	}

	if err := tt.Focus("Message composer"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Plant three roses")
	click(t, tt, "Send message")
	waitUntil(t, tt, 5*time.Second, func() bool {
		messages := model.Shell().Stage().Conversation().Messages()
		return len(messages) == 1 && messages[0].Text == "Plant three roses"
	}, "the first message is stored in a session of its own")
	if session, ok := model.selectedSession(); !ok || session.Title != "Plant three roses" {
		t.Errorf("selected session = %+v, want it named after the first message", session)
	}
}

func TestCancelledFolderDialogChangesNothing(t *testing.T) {
	_, link, project, _, _ := startSeededDaemon(t, false)
	model, tt := openLiveWindow(t, Options{Link: link, PickFolder: func() (string, error) { return "", nil }})
	click(t, tt, "Add project")
	waitUntil(t, tt, 5*time.Second, func() bool { return !model.pickingFolder }, "the dialog closed")
	if got := model.Shell().Rail().ActiveProjectID(); got != project.ID {
		t.Errorf("active project = %q, want %q", got, project.ID)
	}
	if status := model.status.Peek(); status != "" {
		t.Errorf("status = %q, want none", status)
	}
}

func TestRunningAgentShowsItsReplyAndStops(t *testing.T) {
	stub := &agentStub{}
	stub.set(daemonlink.SessionRun{
		AgentName: "OpenCode", Status: daemonlink.RunRunning, Draft: "Reading the greeting",
		Turn: &protocol.TurnWorkGroup{ID: "turn-1", Status: protocol.TurnStatusRunning, StartedAt: fixedNow()},
	}, daemonlink.SessionChanges{})
	model, tt, _ := openAgentWindow(t, stub)
	for _, want := range []string{"OpenCode is working", "Reading the greeting"} {
		if !tt.HasText(want) {
			t.Errorf("window misses %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("Approve") {
		t.Error("a working agent must not offer its changes for approval")
	}
	click(t, tt, "Stop")
	waitUntil(t, tt, 5*time.Second, func() bool { return !model.run.run.Status.Busy() }, "the turn stopped")
	if !stub.called("cancel") {
		t.Error("the stop never reached the daemon")
	}
}

func TestPermissionQuestionIsAnsweredOnce(t *testing.T) {
	stub := &agentStub{}
	stub.set(daemonlink.SessionRun{
		AgentName: "OpenCode", Status: daemonlink.RunAwaitingPermission,
		Permissions: []daemonlink.PermissionPrompt{{
			ID: "p1", Title: "Run a command", Detail: "go test ./...",
			Choices: []daemonlink.PermissionChoice{
				{ID: "once", Name: "Allow once", Kind: "allow_once"},
				{ID: "no", Name: "Reject", Kind: "reject_once"},
			},
		}},
	}, daemonlink.SessionChanges{})
	model, tt, _ := openAgentWindow(t, stub)
	for _, want := range []string{"Run a command", "go test ./...", "Reject", "OpenCode is waiting for your answer"} {
		if !tt.HasText(want) {
			t.Errorf("window misses %q: %q", want, tt.Texts())
		}
	}
	click(t, tt, "Allow once")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.run.run.Permissions) == 0 }, "the question is gone")
	if !stub.called("permission p1 once") {
		t.Errorf("calls = %v", stub.calls)
	}
	if tt.HasText("Run a command") {
		t.Error("the answered question is still on screen")
	}
}

func TestChangesAreReviewedThenApproved(t *testing.T) {
	stub := &agentStub{}
	stub.set(daemonlink.SessionRun{}, reviewChanges())
	model, tt, _ := openAgentWindow(t, stub)
	if !tt.HasText("2 files changed") || !tt.HasText("Your project is unchanged until you approve.") {
		t.Fatalf("no pending changes on screen: %q", tt.Texts())
	}
	click(t, tt, "Review")
	tt.Frame()
	if _, ok := tt.Find("Diff of main.go"); !ok {
		t.Error("the first file is not open")
	}
	click(t, tt, "Changed file notes.txt")
	tt.Frame()
	if _, ok := tt.Find("Diff of notes.txt"); !ok {
		t.Error("the second file did not open")
	}
	click(t, tt, "Approve")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.run.changes.Files) == 0 }, "the changes were taken")
	if !stub.called("apply digest-1") {
		t.Errorf("calls = %v, want the digest on screen approved", stub.calls)
	}
	if tt.HasText("files changed") {
		t.Error("the approved changes are still offered")
	}
}

func TestDiscardAsksTwice(t *testing.T) {
	stub := &agentStub{}
	stub.set(daemonlink.SessionRun{}, reviewChanges())
	model, tt, _ := openAgentWindow(t, stub)
	click(t, tt, "Discard")
	tt.Frame()
	if stub.called("discard digest-1") {
		t.Fatal("one click dropped the agent's work")
	}
	click(t, tt, "Discard for good?")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.run.changes.Files) == 0 }, "the changes were dropped")
	if !stub.called("discard digest-1") {
		t.Errorf("calls = %v", stub.calls)
	}
}

func TestRefusedApprovalSaysWhyAndShowsTheNewChanges(t *testing.T) {
	stub := &agentStub{refuse: "the changes moved on since you looked"}
	stub.set(daemonlink.SessionRun{}, reviewChanges())
	model, tt, _ := openAgentWindow(t, stub)
	next := reviewChanges()
	next.Digest, next.Files = "digest-2", next.Files[:1]
	stub.set(daemonlink.SessionRun{}, next)
	click(t, tt, "Approve")
	waitUntil(t, tt, 5*time.Second, func() bool { return model.run.changes.Digest == "digest-2" }, "the new changes are read")
	if !tt.HasText("1 file changed") || !tt.HasText("The changes moved on since you looked") {
		t.Errorf("window hides the refusal or the new changes: %q", tt.Texts())
	}
}

func TestNestedRepositoriesCanOnlyBeDiscarded(t *testing.T) {
	stub := &agentStub{}
	changes := reviewChanges()
	changes.Files = append(changes.Files, daemonlink.SessionFileChange{Path: "vendor/lib", Status: "nested"})
	stub.set(daemonlink.SessionRun{}, changes)
	model, tt, _ := openAgentWindow(t, stub)
	if !tt.HasText("These are Git repositories of their own and cannot be approved here: vendor/lib. Commit inside them yourself, or discard the changes.") {
		t.Fatalf("the window does not say why approving is off: %q", tt.Texts())
	}
	click(t, tt, "Approve")
	tt.Frame()
	if model.run.deciding || stub.called("apply digest-1") {
		t.Error("a change the daemon refuses was sent for approval")
	}
	click(t, tt, "Discard")
	tt.Frame()
	click(t, tt, "Discard for good?")
	waitUntil(t, tt, 5*time.Second, func() bool { return stub.called("discard digest-1") }, "the changes were dropped")
}

func TestStateEventsNeverReloadTheWholeWindow(t *testing.T) {
	state := daemonlink.Event{Type: daemonlink.EventSessionState}
	if needsSnapshot([]daemonlink.Event{state, {Type: daemonlink.EventSessionChanges}}) {
		t.Error("streaming events ask for a full snapshot")
	}
	if !needsSnapshot([]daemonlink.Event{state, {Type: "session.message"}}) {
		t.Error("a new message must reload the read models")
	}
}

func TestSessionTitle(t *testing.T) {
	for text, want := range map[string]string{
		"  Fix the login\nmore detail": "Fix the login",
		"把登入流程改好":                      "把登入流程改好",
		strings.Repeat("字", 60):        strings.Repeat("字", 45) + "...",
	} {
		if got := sessionTitle(text); got != want {
			t.Errorf("sessionTitle(%q) = %q, want %q", text, got, want)
		}
	}
}
