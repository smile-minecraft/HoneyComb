package studio

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// wtCall is one JSON-RPC call the fake daemon received.
type wtCall struct {
	method string
	params map[string]any
}

// wtFake is a honeycombd stand-in that speaks the real wire over loopback TCP,
// so tests of the working copy UI need no unix socket.
type wtFake struct {
	mu       sync.Mutex
	server   *httptest.Server
	link     *daemonlink.Link
	project  daemonlink.Project
	extra    []daemonlink.Project
	sessions []daemonlink.Session
	agents   []daemonlink.ACPAgent
	// runs is what the agent of a session does, by session id. Without any the
	// fake is an older daemon that has no session.state.
	runs map[string]daemonlink.SessionRun
	// badge is what badge.state answers, when set.
	badge *protocol.NotificationBadgeState
	// dispatch is what agent.dispatch.get answers, and dispatchErr fails it and
	// agent.dispatch.set. Without either the fake is a daemon without them.
	dispatch    *daemonlink.AgentDispatch
	dispatchErr string

	canCreate bool
	whyNot    string
	checkInfo map[string]daemonlink.SessionWorktreeCheckSession
	checkErr  string
	createErr string
	// createErrOnce fails the next session.create alone.
	createErrOnce  string
	createWorktree *daemonlink.SessionWorktree
	createHook     func(params map[string]any) (daemonlink.Session, error)
	createDelay    time.Duration
	deleteHook     func(id, choice string) (daemonlink.SessionDeleteResult, error)

	calls     []wtCall
	ptyStart  []map[string]any
	ptyClosed []string
	// ptyDropped holds the terminals whose connection ended, told or not.
	ptyDropped []string
	// ptySizes holds the sizes each terminal was told, by the id of the
	// terminal, in the order they arrived.
	ptySizes map[string][]termSize
	// ptyInput holds what each terminal was typed, by the id of the terminal.
	ptyInput map[string]string
	// copies and the two errors answer the worktree list, merge and discard.
	copies     daemonlink.SessionWorktreeList
	mergeErr   string
	discardErr string
	block      chan struct{}
	blocked    chan struct{}

	rev int
}

func newWTFake(t *testing.T, projectRoot string) *wtFake {
	t.Helper()
	f := &wtFake{
		project: daemonlink.Project{
			ID: "proj-1", DomainID: "dom-1", RootPath: projectRoot, Name: "project",
			CreatedAt: fixedNow(), UpdatedAt: fixedNow(),
		},
		agents:    []daemonlink.ACPAgent{{ID: "codex", DisplayName: "Codex", Installed: true}},
		checkInfo: map[string]daemonlink.SessionWorktreeCheckSession{},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(f.server.Close)
	parsed, err := url.Parse(f.server.URL)
	if err != nil {
		t.Fatalf("parse %s: %v", f.server.URL, err)
	}
	port, _ := strconv.Atoi(parsed.Port())
	link, err := daemonlink.Dial(app.Endpoint{Host: net.ParseIP("127.0.0.1").String(), Port: port}, 5*time.Second)
	if err != nil {
		t.Fatalf("Dial fake: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })
	f.link = link
	return f
}

func (f *wtFake) snapshot() daemonlink.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapshotLocked()
}

func (f *wtFake) addSession(session daemonlink.Session) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if session.ProjectID == "" {
		session.ProjectID = f.project.ID
	}
	if session.CreatedAt.IsZero() {
		session.CreatedAt = fixedNow()
		session.UpdatedAt = fixedNow()
	}
	f.sessions = append(f.sessions, session)
}

// addProject registers another project whose folder is root.
func (f *wtFake) addProject(root, name string) daemonlink.Project {
	f.mu.Lock()
	defer f.mu.Unlock()
	project := daemonlink.Project{
		ID: "proj-" + strconv.Itoa(len(f.extra)+2), DomainID: "dom-1", RootPath: root, Name: name,
		CreatedAt: fixedNow(), UpdatedAt: fixedNow(),
	}
	f.extra = append(f.extra, project)
	return project
}

func (f *wtFake) projectByIDLocked(id string) (daemonlink.Project, bool) {
	if id == f.project.ID {
		return f.project, true
	}
	for _, project := range f.extra {
		if project.ID == id {
			return project, true
		}
	}
	return daemonlink.Project{}, false
}

// endedPTYs is every terminal that was closed or only disconnected.
func (f *wtFake) endedPTYs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append(append([]string{}, f.ptyClosed...), f.ptyDropped...)
}

func (f *wtFake) closedPTYs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.ptyClosed...)
}

func (f *wtFake) setSession(id string, change func(*daemonlink.Session)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.sessions {
		if f.sessions[i].ID == id {
			change(&f.sessions[i])
			return
		}
	}
}

func (f *wtFake) session(id string) (daemonlink.Session, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessionLocked(id)
}

func (f *wtFake) removeSession(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removeSessionLocked(id)
}

func (f *wtFake) recorded(method string) []wtCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []wtCall
	for _, call := range f.calls {
		if call.method == method {
			out = append(out, call)
		}
	}
	return out
}

func (f *wtFake) hold() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.block = make(chan struct{})
	f.blocked = make(chan struct{})
}

func (f *wtFake) release() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.block != nil {
		close(f.block)
		f.block = nil
	}
}

func (f *wtFake) waitHeld(t *testing.T) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		f.mu.Lock()
		blocked := f.blocked
		f.mu.Unlock()
		if blocked != nil {
			select {
			case <-blocked:
				return
			case <-time.After(20 * time.Millisecond):
			}
			continue
		}
		select {
		case <-deadline:
			t.Fatal("the fake daemon was never held")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (f *wtFake) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if len(r.URL.Path) > 5 && r.URL.Path[:5] == "/pty/" {
		f.servePTY(w, r)
		return
	}
	if r.URL.Path == "/ws" {
		f.serveEvents(w, r)
		return
	}
	if r.URL.Path != "/rpc" {
		http.NotFound(w, r)
		return
	}
	var request struct {
		ID     json.RawMessage
		Method string
		Params map[string]any
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.calls = append(f.calls, wtCall{method: request.Method, params: request.Params})
	block := f.block
	if block != nil && f.blocked != nil {
		select {
		case <-f.blocked:
		default:
			close(f.blocked)
		}
	}
	f.mu.Unlock()
	if block != nil {
		switch request.Method {
		case "system.health", "project.list", "work.list", "session.list", "acp.list", "gateway.listEvents":
		default:
			<-block
		}
	}
	result, rpcErr := f.answer(request.Method, request.Params)
	w.Header().Set("Content-Type", "application/json")
	if rpcErr != nil {
		code, message := -32601, rpcErr.Error()
		var rpc *daemonlink.RPCError
		if errors.As(rpcErr, &rpc) {
			code, message = rpc.Code, rpc.Message
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": request.ID,
			"error": map[string]any{"code": code, "message": message},
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
}

// serveEvents is the event stream of a daemon that runs and has nothing to say.
// Without it the window takes the fake for one that stopped, and ends its shells.
func (f *wtFake) serveEvents(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()
	_, _, _ = conn.Read(r.Context())
}

func (f *wtFake) servePTY(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	ctx := r.Context()
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			f.mu.Lock()
			f.ptyDropped = append(f.ptyDropped, r.URL.Path)
			f.mu.Unlock()
			return
		}
		var control struct {
			Type       string
			Cols, Rows int
		}
		if kind != websocket.MessageText || json.Unmarshal(data, &control) != nil || control.Type != "resize" {
			f.mu.Lock()
			if f.ptyInput == nil {
				f.ptyInput = map[string]string{}
			}
			f.ptyInput[strings.TrimPrefix(r.URL.Path, "/pty/")] += string(data)
			f.mu.Unlock()
			continue
		}
		f.mu.Lock()
		if f.ptySizes == nil {
			f.ptySizes = map[string][]termSize{}
		}
		id := strings.TrimPrefix(r.URL.Path, "/pty/")
		f.ptySizes[id] = append(f.ptySizes[id], termSize{control.Cols, control.Rows})
		f.mu.Unlock()
	}
}

// typed is what one terminal was typed.
func (f *wtFake) typed(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ptyInput[id]
}

// toldSizes lists the sizes one terminal was told, in the order they arrived.
func (f *wtFake) toldSizes(id string) []termSize {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ptySizes[id])
}

// lastSize is the size the process of one terminal has now: the last one it was
// told, or the one it was started with.
func (f *wtFake) lastSize(id string) termSize {
	f.mu.Lock()
	defer f.mu.Unlock()
	if told := f.ptySizes[id]; len(told) > 0 {
		return told[len(told)-1]
	}
	number, _ := strconv.Atoi(strings.TrimPrefix(id, "pty-"))
	if number < 1 || number > len(f.ptyStart) {
		return termSize{}
	}
	start := f.ptyStart[number-1]
	cols, _ := start["cols"].(float64)
	rows, _ := start["rows"].(float64)
	return termSize{int(cols), int(rows)}
}

type wtErr string

func (e wtErr) Error() string { return string(e) }

func (f *wtFake) answer(method string, params map[string]any) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "gateway.listEvents":
		return []any{}, nil
	case "system.health":
		return f.snapshotLocked().Health, nil
	case "project.list":
		return f.projectsLocked(), nil
	case "work.list":
		return []any{}, nil
	case "session.list":
		return append([]daemonlink.Session{}, f.sessions...), nil
	case "acp.list":
		return map[string]any{"agents": f.agents}, nil
	case "agent.options":
		return []any{}, nil
	case "session.messages":
		return []any{}, nil
	case "usage.get":
		return nil, wtErr("method not found")
	case "session.worktree.check":
		if f.checkErr != "" {
			return nil, wtErr(f.checkErr)
		}
		out := daemonlink.SessionWorktreeCheck{}
		if _, ok := f.projectByIDLocked(stringParam(params, "projectId")); ok {
			out.Project = &daemonlink.SessionWorktreeCheckProject{CanCreate: f.canCreate, Reason: f.whyNot}
		}
		if id, _ := params["sessionId"].(string); id != "" {
			info := f.checkInfo[id]
			out.Session = &info
		}
		return out, nil
	case daemonlink.MethodSessionWorktreeList:
		return f.copies, nil
	case daemonlink.MethodSessionWorktreeMerge:
		if f.mergeErr != "" {
			return nil, &daemonlink.RPCError{Code: -32009, Message: f.mergeErr}
		}
		for i, entry := range f.copies.Worktrees {
			if entry.SessionID == stringParam(params, "sessionId") {
				f.copies.Worktrees[i].Ahead = 0
				return daemonlink.SessionWorktreeMerge{SessionID: entry.SessionID, Branch: entry.Branch, Target: f.copies.Target, Commits: entry.Ahead}, nil
			}
		}
		return nil, wtErr("no such copy")
	case daemonlink.MethodSessionWorktreeDiscard:
		if f.discardErr != "" {
			return nil, &daemonlink.RPCError{Code: -32009, Message: f.discardErr}
		}
		f.copies.Worktrees = slices.DeleteFunc(slices.Clone(f.copies.Worktrees), func(entry daemonlink.SessionWorktreeEntry) bool {
			return entry.SessionID == stringParam(params, "sessionId")
		})
		return daemonlink.SessionWorktreeDiscarded{SessionID: stringParam(params, "sessionId")}, nil
	case "session.create":
		time.Sleep(f.createDelay)
		if f.createHook != nil {
			session, err := f.createHook(params)
			if err != nil {
				return nil, err
			}
			return session, nil
		}
		if why := f.createErrOnce; why != "" {
			f.createErrOnce = ""
			return nil, wtErr(why)
		}
		if f.createErr != "" {
			return nil, wtErr(f.createErr)
		}
		f.rev++
		project := f.project
		if byID, ok := f.projectByIDLocked(stringParam(params, "projectId")); ok {
			project = byID
		}
		session := daemonlink.Session{
			ID: "sess-new-" + strconv.Itoa(f.rev), ProjectID: project.ID,
			Title: stringParam(params, "title"), Agent: stringParam(params, "agent"),
			CreatedAt: fixedNow(), UpdatedAt: fixedNow(),
		}
		if worktree, _ := params["worktree"].(bool); worktree {
			if f.createWorktree != nil {
				session.Worktree = f.createWorktree
			} else {
				session.Worktree = &daemonlink.SessionWorktree{Path: f.project.RootPath + "-copy", Branch: "workbee/own-copy"}
			}
		}
		f.sessions = append(f.sessions, session)
		return session, nil
	case "session.rename":
		for i := range f.sessions {
			if f.sessions[i].ID == stringParam(params, "sessionId") {
				f.sessions[i].Title = stringParam(params, "title")
			}
		}
		return map[string]bool{"ok": true}, nil
	case "session.state":
		if f.runs == nil {
			return nil, wtErr("method not found")
		}
		run := f.runs[stringParam(params, "sessionId")]
		run.SessionID = stringParam(params, "sessionId")
		if run.Status == "" {
			run.Status = daemonlink.RunIdle
		}
		return run, nil
	case "session.cancel":
		id := stringParam(params, "sessionId")
		delete(f.runs, id)
		for i := range f.sessions {
			if f.sessions[i].ID == id {
				f.sessions[i].Running = false
			}
		}
		return map[string]bool{"ok": true}, nil
	case daemonlink.MethodBadgeState:
		if f.badge == nil {
			return nil, wtErr("method not found")
		}
		return *f.badge, nil
	case daemonlink.MethodAgentDispatchGet, daemonlink.MethodAgentDispatchSet:
		switch {
		case f.dispatchErr != "":
			return nil, &daemonlink.RPCError{Code: -32603, Message: f.dispatchErr}
		case f.dispatch == nil:
			return nil, wtErr("method not found")
		}
		if enabled, ok := params["enabled"].(bool); ok {
			f.dispatch.Enabled = enabled
		}
		return *f.dispatch, nil
	case "session.send":
		return map[string]any{"id": "msg-1", "sessionId": stringParam(params, "sessionId"), "role": "user", "text": stringParam(params, "text"), "createdAt": fixedNow()}, nil
	case "session.delete":
		id := stringParam(params, "sessionId")
		choice := stringParam(params, "worktree")
		if f.deleteHook != nil {
			result, err := f.deleteHook(id, choice)
			return result, err
		}
		session, ok := f.sessionLocked(id)
		if !ok {
			return nil, &daemonlink.RPCError{Code: daemonlink.CodeNotFound, Message: "session \"" + id + "\" is not found"}
		}
		var path, branch string
		if session.Worktree != nil {
			path, branch = session.Worktree.Path, session.Worktree.Branch
		}
		if choice == "" {
			if info, dirty := f.checkInfo[id]; dirty && info.NeedsConfirmation {
				return daemonlink.SessionDeleteResult{
					ID: id, Confirmation: daemonlink.SessionWorktreeConfirmNeeded,
					Worktree: &daemonlink.SessionWorktreeOutcome{Path: path, Branch: branch, Reason: info.Reason},
				}, nil
			}
			f.removeSessionLocked(id)
			if path == "" {
				return daemonlink.SessionDeleteResult{ID: id, Deleted: true}, nil
			}
			return daemonlink.SessionDeleteResult{ID: id, Deleted: true, Worktree: &daemonlink.SessionWorktreeOutcome{Action: daemonlink.SessionWorktreeRemoved, Path: path, Branch: branch}}, nil
		}
		f.removeSessionLocked(id)
		action := daemonlink.SessionWorktreeKept
		if choice == daemonlink.SessionWorktreeDiscard {
			action = daemonlink.SessionWorktreeRemoved
		}
		return daemonlink.SessionDeleteResult{ID: id, Deleted: true, Worktree: &daemonlink.SessionWorktreeOutcome{Action: action, Path: path, Branch: branch}}, nil
	case "pty.start":
		f.ptyStart = append(f.ptyStart, params)
		return daemonlink.PTYSession{ID: "pty-" + strconv.Itoa(len(f.ptyStart)), Path: "/pty/" + strconv.Itoa(len(f.ptyStart)), Cols: 80, Rows: 24}, nil
	case "pty.close":
		if id, _ := params["id"].(string); id != "" {
			f.ptyClosed = append(f.ptyClosed, id)
		}
		return nil, nil
	default:
		return nil, wtErr("method not found")
	}
}

func (f *wtFake) projectsLocked() []daemonlink.Project {
	return append([]daemonlink.Project{f.project}, f.extra...)
}

func (f *wtFake) snapshotLocked() daemonlink.Snapshot {
	return daemonlink.Snapshot{
		Health:   daemonlink.Health{Status: "ok", OK: true, Version: "test"},
		Projects: f.projectsLocked(),
		Sessions: append([]daemonlink.Session{}, f.sessions...),
		Agents:   append([]daemonlink.ACPAgent{}, f.agents...),
	}
}

func (f *wtFake) sessionLocked(id string) (daemonlink.Session, bool) {
	for _, session := range f.sessions {
		if session.ID == id {
			return session, true
		}
	}
	return daemonlink.Session{}, false
}

func (f *wtFake) removeSessionLocked(id string) {
	out := f.sessions[:0]
	for _, session := range f.sessions {
		if session.ID != id {
			out = append(out, session)
		}
	}
	f.sessions = out
}

func stringParam(params map[string]any, name string) string {
	value, _ := params[name].(string)
	return value
}

func (f *wtFake) openWindow(t *testing.T) (*Model, *ui.Tester) {
	t.Helper()
	snap := f.snapshot()
	return openLiveWindow(t, Options{Link: f.link, Snapshot: &snap})
}

var _ = context.Background
