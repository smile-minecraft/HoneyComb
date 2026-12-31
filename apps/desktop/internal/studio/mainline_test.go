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
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink/daemontest"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/i18n"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// agentStub answers the session run methods in front of a real honeycombd, so
// a test decides what the agent is doing while projects, sessions, messages
// and events stay the daemon's own.
type agentStub struct {
	mu     sync.Mutex
	run    daemonlink.SessionRun
	calls  []string
	refuse string
	// agents are the ones the window can choose from.
	agents []daemonlink.ACPAgent
	// messages, when set, holds back transcripts until it is closed.
	messages chan struct{}
	// parents says which session dispatched another one, by session id.
	parents map[string]string
}

// dispatched writes the parents into an answer of session.list.
func (a *agentStub) dispatched(response *http.Response) error {
	if response.Request.Header.Get("X-Stub-Method") != daemonlink.MethodSessionList {
		return nil
	}
	var answer map[string]any
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		return err
	}
	_ = response.Body.Close()
	sessions, _ := answer["result"].([]any)
	a.mu.Lock()
	for _, item := range sessions {
		session, _ := item.(map[string]any)
		if id, _ := session["id"].(string); a.parents[id] != "" {
			session["parentId"] = a.parents[id]
		}
	}
	a.mu.Unlock()
	body, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	response.ContentLength = int64(len(body))
	response.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return nil
}

func (a *agentStub) set(run daemonlink.SessionRun) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.run = run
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
	case daemonlink.MethodACPList:
		return slices.Clone(a.agents), "", true
	case daemonlink.MethodACPInstall:
		a.calls = append(a.calls, "install "+params["id"])
		for i := range a.agents {
			if a.agents[i].ID == params["id"] {
				a.agents[i].Installing = true
			}
		}
	case daemonlink.MethodSessionCreate:
		// The daemon has no agent, so the choice is noted and goes no further.
		a.calls = append(a.calls, "create with "+params["agent"])
		delete(params, "agent")
		return nil, "", false
	case daemonlink.MethodSessionState:
		run := a.run
		run.SessionID = id
		if run.Status == "" {
			run.Status = daemonlink.RunIdle
		}
		return run, "", true
	case daemonlink.MethodSessionCancel:
		a.calls = append(a.calls, "cancel")
		a.run.Status = daemonlink.RunIdle
	case daemonlink.MethodSessionPermissionRespond:
		if a.refuse != "" {
			return nil, a.refuse, true
		}
		a.calls = append(a.calls, "permission "+params["permissionId"]+" "+params["choiceId"])
		a.run.Status, a.run.Permissions = daemonlink.RunRunning, nil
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
	proxy.ModifyResponse = a.dispatched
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
			if request.Method == daemonlink.MethodSessionMessages && a.messages != nil {
				select {
				case <-a.messages:
				case <-r.Context().Done():
					return
				}
			}
			if request.Method == daemonlink.MethodSessionCreate {
				body, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": request.Method, "params": params})
			}
			r.Header.Set("X-Stub-Method", request.Method)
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

func TestAddProjectOpensItWithAnEmptyConversation(t *testing.T) {
	daemon, _, _, _, _ := startSeededDaemon(t, false)
	stub := &agentStub{agents: []daemonlink.ACPAgent{{ID: "claude", DisplayName: "Claude Code", Installed: true}}}
	link := stub.front(t, daemon.Socket)
	root := filepath.Join(t.TempDir(), "garden")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "init").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	model, tt := openLiveWindow(t, Options{Link: link, PickFolder: func(i18n.Locale) (string, error) { return root, nil }})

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
	if !stub.called("create with claude") {
		t.Errorf("calls = %v, want the session with the agent that is ready", stub.calls)
	}
}

func TestCancelledFolderDialogChangesNothing(t *testing.T) {
	_, link, project, _, _ := startSeededDaemon(t, false)
	model, tt := openLiveWindow(t, Options{Link: link, PickFolder: func(i18n.Locale) (string, error) { return "", nil }})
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
	})
	model, tt, _ := openAgentWindow(t, stub)
	for _, want := range []string{"OpenCode is working", "Reading the greeting"} {
		if !tt.HasText(want) {
			t.Errorf("window misses %q: %q", want, tt.Texts())
		}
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
	})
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

func TestARefusedAnswerSaysWhy(t *testing.T) {
	stub := &agentStub{refuse: "the agent is not waiting for this answer"}
	stub.set(daemonlink.SessionRun{
		AgentName: "OpenCode", Status: daemonlink.RunAwaitingPermission,
		Permissions: []daemonlink.PermissionPrompt{{
			ID: "p1", Title: "Run a command", Choices: []daemonlink.PermissionChoice{{ID: "once", Name: "Allow once", Kind: "allow_once"}},
		}},
	})
	_, tt, _ := openAgentWindow(t, stub)
	click(t, tt, "Allow once")
	waitUntil(t, tt, 5*time.Second, func() bool { return tt.HasText("The agent is not waiting for this answer") }, "the refusal is on screen")
}

// TestFilesFollowTheAgent pins that what an agent changed in the project is on
// screen once its turn is over.
func TestFilesFollowTheAgent(t *testing.T) {
	root := filepath.Join(t.TempDir(), "garden")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(notes, []byte("before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stub := &agentStub{}
	model, _, session := openAgentWindow(t, stub)
	model.setRoot(root)
	if got := model.files.text("notes.txt"); got != "before\n" {
		t.Fatalf("notes.txt = %q", got)
	}
	generation := model.files.gen
	model.applySessionRun(daemonlink.SessionRun{SessionID: session, Status: daemonlink.RunRunning})
	if err := os.WriteFile(notes, []byte("after\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "roses.txt"), []byte("red\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	model.post = nil
	model.applySessionRun(daemonlink.SessionRun{SessionID: session, Status: daemonlink.RunIdle})
	if got := model.files.text("notes.txt"); got != "after\n" {
		t.Errorf("notes.txt = %q, want what the agent wrote", got)
	}
	if model.files.gen == generation {
		t.Error("the open viewer is not remade for the new text")
	}
	if len(model.ws.tree.Entries) != 2 {
		t.Errorf("files = %+v, want the new one too", model.ws.tree.Entries)
	}
}

// TestFilesFollowAnAgentOutOfSight covers a turn that ends while the window
// shows something else.
func TestFilesFollowAnAgentOutOfSight(t *testing.T) {
	stub := &agentStub{}
	stub.set(daemonlink.SessionRun{Status: daemonlink.RunRunning})
	model, tt, session := openAgentWindow(t, stub)
	// The window works in the folder the seeded project is registered at, the
	// same one a real project has: files belong next to its copy, not in a
	// folder nobody registered.
	root := model.Snapshot().ProjectRoot(model.shell.Rail().ActiveProjectID())
	if root == "" {
		t.Fatal("the seeded project has no root")
	}
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte("red\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lists := func(name string) func() bool {
		return func() bool {
			for _, entry := range model.ws.tree.Entries {
				if entry.Path == name {
					return true
				}
			}
			return false
		}
	}

	click(t, tt, "Task Board")
	write("roses.txt")
	about, err := json.Marshal(map[string]string{"sessionId": session})
	if err != nil {
		t.Fatal(err)
	}
	model.noteRunEvents([]daemonlink.Event{{Type: daemonlink.EventSessionUpdated, Payload: about}})
	waitUntil(t, tt, 5*time.Second, lists("roses.txt"), "the file shows while the board is open")

	write("tulips.txt")
	stub.set(daemonlink.SessionRun{Status: daemonlink.RunIdle})
	click(t, tt, "live-session")
	waitUntil(t, tt, 5*time.Second, lists("tulips.txt"), "the file shows once the session is open again")
}

// TestAnAnswerLocksThePanelUntilTheRunIsReadAgain pins that the old question,
// which stays on screen until then, takes no second click.
func TestAnAnswerLocksThePanelUntilTheRunIsReadAgain(t *testing.T) {
	stub := &agentStub{}
	stub.set(daemonlink.SessionRun{Status: daemonlink.RunAwaitingPermission, Permissions: []daemonlink.PermissionPrompt{{
		ID: "p1", Title: "Run a command", Choices: []daemonlink.PermissionChoice{{ID: "once", Name: "Allow once", Kind: "allow_once"}},
	}}})
	model, _, _ := openAgentWindow(t, stub)
	// The test applies the answers of the daemon one by one.
	applies := make(chan func(), 4)
	model.post = func(apply func()) { applies <- apply }
	next := func() func() {
		t.Helper()
		select {
		case apply := <-applies:
			return apply
		case <-time.After(5 * time.Second):
			t.Fatal("the daemon does not answer")
			return nil
		}
	}
	model.answerPermission("p1", "once")
	next()()
	model.answerPermission("p1", "once")
	reread := next()
	if len(model.run.run.Permissions) != 1 || !model.run.locked() {
		t.Error("the question on screen is not locked while the run is read again")
	}
	reread()
	if model.run.locked() {
		t.Error("the panel stays locked")
	}
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.calls) != 1 {
		t.Errorf("calls = %v, want one answer", stub.calls)
	}
}

func TestStateEventsNeverReloadTheWholeWindow(t *testing.T) {
	state := daemonlink.Event{Type: daemonlink.EventSessionState}
	if needsSnapshot([]daemonlink.Event{state, state}) {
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
