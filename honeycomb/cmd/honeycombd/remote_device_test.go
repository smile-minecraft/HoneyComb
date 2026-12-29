package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// remoteHarness is a daemon that serves the authenticated remote gateway on a
// loopback TCP listener, runs the test agent and can be restarted inside the
// same data directory.
type remoteHarness struct {
	t       *testing.T
	dir     string
	daemon  *Daemon
	local   *client.LocalClient
	address string
}

// newRemoteHarness starts one daemon in dir with the loopback remote listener
// and the test agent as its default coding agent.
func newRemoteHarness(t *testing.T, dir string) *remoteHarness {
	t.Helper()
	for name, value := range agenttest.Env("") {
		t.Setenv(name, value)
	}
	cfg := Config{
		DataDir:      dir,
		SocketPath:   filepath.Join(shortSocketDir(t), testSocketName),
		Version:      "test",
		Address:      "127.0.0.1:0",
		DefaultAgent: "tester",
	}
	daemon, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	declareTestAgent(t, daemon)
	if err := daemon.Start(testContext(t)); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if address := daemon.Address(); address == "" {
		t.Fatal("Address() is empty, want the loopback remote listener")
	}
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: daemon.SocketPath()})
	if err != nil {
		t.Fatalf("NewLocalClient() error = %v", err)
	}
	h := &remoteHarness{t: t, dir: dir, daemon: daemon, local: local, address: daemon.Address()}
	t.Cleanup(h.close)
	return h
}

// close stops the daemon and its local client. It is safe to call twice, so a
// test can restart the daemon in the same directory before the cleanup runs.
func (h *remoteHarness) close() {
	if h.local != nil {
		_ = h.local.Close()
		h.local = nil
	}
	if h.daemon != nil {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := h.daemon.Close(ctx); err != nil {
			h.t.Errorf("Close() error = %v", err)
		}
		h.daemon = nil
	}
}

// pair mints a pairing code on the trusted local socket and exchanges it for a
// device token over the unauthenticated remote transport, exactly like a phone
// that knows the code and the address.
func (h *remoteHarness) pair(name string) (client.PairingResult, *client.RemoteClient) {
	h.t.Helper()
	ctx := testContext(h.t)
	raw, err := h.local.Call(ctx, client.MethodPairingCreate, map[string]string{"name": name})
	if err != nil {
		h.t.Fatalf("pairing.create error = %v", err)
	}
	var code pairingCodeResult
	if err := callUnmarshal(raw, &code); err != nil {
		h.t.Fatalf("decode pairing code: %v", err)
	}
	anon, err := client.NewLocalClient(client.LocalConfig{Address: h.address})
	if err != nil {
		h.t.Fatalf("anonymous loopback client error = %v", err)
	}
	exchanged, err := anon.PairingExchange(ctx, code.Code, name)
	_ = anon.Close()
	if err != nil {
		h.t.Fatalf("pairing.exchange over the remote listener error = %v", err)
	}
	remote := h.remoteClient(exchanged.Token)
	if remote == nil {
		h.t.Fatal("remote client was not built")
	}
	return exchanged, remote
}

// remoteClient builds an authenticated client of the remote listener.
func (h *remoteHarness) remoteClient(token string) *client.RemoteClient {
	h.t.Helper()
	remote, err := client.NewRemoteClient(client.RemoteConfig{
		BaseURL:               "http://" + h.address,
		Token:                 token,
		AllowInsecureLoopback: true,
	})
	if err != nil {
		h.t.Fatalf("NewRemoteClient() error = %v", err)
	}
	h.t.Cleanup(func() { _ = remote.Close() })
	return remote
}

// callUnmarshal decodes one raw RPC answer.
func callUnmarshal(raw json.RawMessage, out any) error {
	return json.Unmarshal(raw, out)
}

// waitAgentState polls the remote session.state until cond accepts it.
func waitAgentState(t *testing.T, remote *client.RemoteClient, sessionID string, what string, cond func(client.SessionState) bool) client.SessionState {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var last client.SessionState
	for {
		ctx := testContext(t)
		state, err := remote.SessionState(ctx, sessionID)
		if err == nil {
			last = state
			if cond(state) {
				return state
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; last state = %+v (err %v)", what, last, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitTranscript polls the remote transcript until it contains want.
func waitTranscript(t *testing.T, remote *client.RemoteClient, sessionID, want string) []client.SessionMessage {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		ctx := testContext(t)
		messages, err := remote.SessionMessages(ctx, sessionID)
		if err == nil {
			for _, message := range messages {
				if strings.Contains(message.Text, want) {
					return messages
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q in the transcript", want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestPairedDeviceReadsAnswersAndStopsARealAgent is the main line of the
// remote protocol: a phone pairs with a code, reads the transcript and the
// state of a live coding agent through the authenticated listener, answers the
// question the agent asked, and stops the turn it runs.
func TestPairedDeviceReadsAnswersAndStopsARealAgent(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	ctx := testContext(t)

	var project struct {
		ID       string `json:"id"`
		RootPath string `json:"rootPath"`
	}
	root := projectFolder(t, "garden")
	raw, err := h.local.Call(ctx, client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": root})
	if err != nil {
		t.Fatalf("project.register error = %v", err)
	}
	if err := callUnmarshal(raw, &project); err != nil {
		t.Fatal(err)
	}
	var session client.Session
	raw, err = h.local.Call(ctx, client.MethodSessionCreate, map[string]string{
		"projectId": project.ID, "title": "Roses", "agent": "tester",
	})
	if err != nil {
		t.Fatalf("session.create error = %v", err)
	}
	if err := callUnmarshal(raw, &session); err != nil {
		t.Fatal(err)
	}

	_, remote := h.pair("phone")

	// A paired device reads the projects, the sessions and the transcript.
	projects, err := remote.Projects(ctx)
	if err != nil || len(projects) != 1 || projects[0].ID != project.ID {
		t.Fatalf("remote project.list = %+v, %v", projects, err)
	}
	sessions, err := remote.Sessions(ctx, "")
	if err != nil || len(sessions) != 1 || sessions[0].ID != session.ID {
		t.Fatalf("remote session.list = %+v, %v", sessions, err)
	}
	if state, err := remote.SessionState(ctx, session.ID); err != nil || state.Status != client.SessionStatusIdle {
		t.Fatalf("remote session.state = %+v, %v", state, err)
	}

	// The event stream carries what the agent does.
	events, err := remote.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	sawEvent := func(kind string) bool {
		deadline := time.Now().Add(20 * time.Second)
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					t.Fatalf("the event stream ended before %s arrived", kind)
				}
				if ev.Type == kind {
					return true
				}
			case <-ctx.Done():
				t.Fatalf("waiting for %s: %v", kind, ctx.Err())
			default:
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for a %s event", kind)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	// The user asks the agent a question it needs permission for, on the trusted
	// local socket: a paired device may never post a message.
	if _, err := h.local.Call(ctx, client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "ask"}); err != nil {
		t.Fatalf("local session.send error = %v", err)
	}
	if !sawEvent("session.state") {
		t.Fatal("no session.state event after the agent started")
	}
	state := waitAgentState(t, remote, session.ID, "the agent to ask for permission", func(s client.SessionState) bool {
		return s.Status == client.SessionStatusAwaitingPermission && len(s.Permissions) == 1
	})
	question := state.Permissions[0]
	if question.ID == "" || question.Title == "" || len(question.Choices) < 2 {
		t.Fatalf("question = %+v", question)
	}
	var allow, reject string
	for _, choice := range question.Choices {
		switch choice.ID {
		case "once":
			allow = choice.ID
		case "never":
			reject = choice.ID
		}
	}
	if allow == "" || reject == "" {
		t.Fatalf("choices = %+v, want the options the agent offered", question.Choices)
	}

	// A wrong question id or a choice the agent never offered is refused, and so
	// is the stale answer after the question was answered.
	if err := remote.RespondToPermission(ctx, session.ID, "ask-999", allow); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("answering an unknown question error = %v, want a refusal", err)
	}
	if err := remote.RespondToPermission(ctx, session.ID, question.ID, "invented"); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("answering with an option the agent did not offer error = %v, want a refusal", err)
	}
	if err := remote.RespondToPermission(ctx, session.ID, question.ID, allow); err != nil {
		t.Fatalf("remote session.permission.respond error = %v", err)
	}
	waitTranscript(t, remote, session.ID, "answer: once")
	if err := remote.RespondToPermission(ctx, session.ID, question.ID, allow); !errors.Is(err, client.ErrRPC) {
		t.Fatalf("answering a question that is gone error = %v, want a refusal", err)
	}
	if state := waitAgentState(t, remote, session.ID, "the agent to rest", func(s client.SessionState) bool {
		return !s.Busy()
	}); state.Status != client.SessionStatusIdle {
		t.Fatalf("state after the answer = %+v, want idle", state)
	}

	// A turn the agent hangs in is stopped by the paired device.
	if _, err := h.local.Call(ctx, client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "hang"}); err != nil {
		t.Fatalf("local session.send error = %v", err)
	}
	waitAgentState(t, remote, session.ID, "the agent to start working", func(s client.SessionState) bool {
		return s.Status == client.SessionStatusRunning && strings.Contains(s.Draft, "Thinking")
	})
	if err := remote.CancelSession(ctx, session.ID); err != nil {
		t.Fatalf("remote session.cancel error = %v", err)
	}
	if state := waitAgentState(t, remote, session.ID, "the stopped agent to rest", func(s client.SessionState) bool {
		return !s.Busy()
	}); state.Status != client.SessionStatusIdle {
		t.Fatalf("state after the stop = %+v, want idle", state)
	}
}

// TestPairedDeviceIsRefusedEverythingOutsideTheAllowList walks every write
// method a paired device must never reach and proves the remote gateway refuses
// it, while the same daemon still serves the reads.
func TestPairedDeviceIsRefusedEverythingOutsideTheAllowList(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	ctx := testContext(t)
	root := projectFolder(t, "garden")
	var project struct {
		ID string `json:"id"`
	}
	raw, err := h.local.Call(ctx, client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": root})
	if err != nil {
		t.Fatal(err)
	}
	if err := callUnmarshal(raw, &project); err != nil {
		t.Fatal(err)
	}
	var session client.Session
	raw, err = h.local.Call(ctx, client.MethodSessionCreate, map[string]string{"projectId": project.ID, "title": "Roses", "agent": "tester"})
	if err != nil {
		t.Fatal(err)
	}
	if err := callUnmarshal(raw, &session); err != nil {
		t.Fatal(err)
	}
	_, remote := h.pair("phone")

	// Opening a session and posting a plain text message are the two writes a
	// paired device has; they are proved in
	// TestPairedDeviceOpensASessionAndPostsPlainText, with the narrower rules
	// the daemon holds them to. Everything else stays on the local socket.
	forbidden := []struct {
		method string
		params any
	}{
		{client.MethodSessionRename, map[string]string{"sessionId": session.ID, "title": "x"}},
		{client.MethodSessionDelete, map[string]string{"sessionId": session.ID}},
		{client.MethodSessionWorktreeCheck, map[string]string{"projectId": project.ID}},
		{client.MethodSessionWorktreeCheck, map[string]string{"sessionId": session.ID}},
		{client.MethodSessionConfigure, map[string]any{"sessionId": session.ID, "options": map[string]string{"model": "big"}}},
		{client.MethodAgentOptions, map[string]string{"agent": "tester", "projectId": project.ID}},
		{client.MethodSystemShutdown, nil},
		{client.MethodProjectRegister, map[string]string{"name": "evil", "rootPath": root}},
		{client.MethodWorkCreate, map[string]any{"projectId": project.ID, "title": "x"}},
		{client.MethodWorkUpdate, map[string]any{"id": "work-1", "status": "done"}},
		{client.MethodPairingCreate, map[string]string{"name": "laptop"}},
		{client.MethodPairingList, nil},
		{client.MethodPairingRevoke, map[string]string{"deviceId": "dev_x"}},
		{client.MethodThemeSet, map[string]string{"id": "light"}},
		{client.MethodPluginEnable, map[string]string{"id": "x"}},
		{client.MethodPluginDisable, map[string]string{"id": "x"}},
		{client.MethodPluginRender, map[string]string{"id": "x"}},
		{client.MethodPluginCommand, map[string]string{"id": "x"}},
		{client.MethodNotificationsMarkRead, map[string]any{}},
		{client.MethodNotificationsPush, map[string]string{"title": "x"}},
		{client.MethodUsageReport, map[string]any{}},
		// A paired device reads the files of a project and never writes,
		// renames or deletes one.
		{"project.file.write", map[string]string{"projectId": project.ID, "path": "roses.txt", "content": "x"}},
		{"project.file.delete", map[string]string{"projectId": project.ID, "path": "roses.txt"}},
		{"project.file.rename", map[string]string{"projectId": project.ID, "path": "roses.txt", "to": "tulips.txt"}},
		{client.MethodAccountList, nil},
		{client.MethodAccountAdd, map[string]string{"agent": "claude", "name": "Work"}},
		{client.MethodAccountRename, map[string]string{"id": "acc-1", "name": "x"}},
		{client.MethodAccountRemove, map[string]any{"id": "acc-1"}},
		{client.MethodAccountLogin, map[string]string{"accountId": "acc-1"}},
		{client.MethodACPRegister, map[string]any{"id": "x", "command": "sh"}},
		{client.MethodACPRemove, map[string]string{"id": "x"}},
		{client.MethodACPInstall, map[string]string{"id": "claude"}},
		{client.MethodSubscriptionsUpsert, map[string]any{"id": "x", "kind": "custom"}},
		{client.MethodSubscriptionsImport, map[string]string{"rawJson": "[]"}},
		{client.MethodSubscriptionsDelete, map[string]string{"id": "x"}},
		{client.MethodSubscriptionsDiscover, map[string]string{"planId": "x"}},
		{client.MethodWorkBeeModelSet, map[string]string{"model": "x"}},
		{client.MethodGenUIDispatchAction, map[string]any{
			"requestId": "req-1", "artifactKey": "a", "nodeId": "n", "actionId": "act",
		}},
		{client.MethodGenUICloseSurface, map[string]string{"artifactKey": "a"}},
		// The listener of paired devices is read and moved from this computer
		// alone: a phone that arrived through it never gets to switch it off or
		// point it somewhere else.
		{client.MethodRemoteGatewayGet, nil},
		{client.MethodRemoteGatewaySet, map[string]any{"enabled": false, "address": "127.0.0.1:7799"}},
	}
	for _, tc := range forbidden {
		_, err := remote.Call(ctx, tc.method, tc.params)
		if err == nil {
			t.Errorf("%s was served to a paired device", tc.method)
			continue
		}
		var rpcErr *client.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != client.CodeMethodNotFound {
			t.Errorf("%s over the remote gateway error = %v, want method-not-found", tc.method, err)
		}
	}

	// The refusals changed nothing: the daemon still serves reads to the same
	// device, and the themes and pairings are untouched.
	if _, err := remote.Sessions(ctx, ""); err != nil {
		t.Fatalf("a refused call broke the paired device: %v", err)
	}
	var devices struct {
		Devices []struct {
			ID string `json:"id"`
		} `json:"devices"`
	}
	raw, err = h.local.Call(ctx, client.MethodPairingList, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := callUnmarshal(raw, &devices); err != nil {
		t.Fatal(err)
	}
	if len(devices.Devices) != 1 {
		t.Fatalf("paired devices = %+v, want the one phone", devices.Devices)
	}
}

// TestPairingSurvivesARestartAndRevocationIsImmediate is the durability half
// of the pairing boundary: a paired phone keeps working after honeycombd
// restarted, and a revoked phone loses its token and its live stream at once.
func TestPairingSurvivesARestartAndRevocationIsImmediate(t *testing.T) {
	dir := t.TempDir()
	h := newRemoteHarness(t, dir)
	ctx := testContext(t)

	var project struct {
		ID string `json:"id"`
	}
	raw, err := h.local.Call(ctx, client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": projectFolder(t, "garden")})
	if err != nil {
		t.Fatal(err)
	}
	if err := callUnmarshal(raw, &project); err != nil {
		t.Fatal(err)
	}
	var session client.Session
	raw, err = h.local.Call(ctx, client.MethodSessionCreate, map[string]string{"projectId": project.ID, "title": "Roses", "agent": "tester"})
	if err != nil {
		t.Fatal(err)
	}
	if err := callUnmarshal(raw, &session); err != nil {
		t.Fatal(err)
	}
	paired, remote := h.pair("phone")
	if paired.Token == "" || paired.DeviceID == "" {
		t.Fatalf("pairing answer = %+v", paired)
	}

	// The device streams its events before the restart.
	if _, err := h.local.Call(ctx, client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "say hello"}); err != nil {
		t.Fatalf("local session.send error = %v", err)
	}
	waitTranscript(t, remote, session.ID, "hello")
	_ = remote.Close()

	// Restart the daemon in the same data directory on a new socket.
	h.close()
	restarted := newRemoteHarness(t, dir)
	remote = restarted.remoteClient(paired.Token)
	if health, err := remote.Health(ctx); err != nil || !health.Healthy() {
		t.Fatalf("health with the token of the previous boot = %+v, %v", health, err)
	}
	sessions, err := remote.Sessions(ctx, "")
	if err != nil || len(sessions) != 1 || sessions[0].ID != session.ID {
		t.Fatalf("session.list after the restart = %+v, %v", sessions, err)
	}
	if _, err := remote.SessionMessages(ctx, session.ID); err != nil {
		t.Fatalf("session.messages after the restart error = %v", err)
	}
	if _, err := remote.SessionState(ctx, session.ID); err != nil {
		t.Fatalf("session.state after the restart error = %v", err)
	}

	// Revocation is immediate: the open event stream of the device is closed and
	// the token stops authenticating.
	wsConn := dialDeviceStream(t, restarted.address, paired.Token)
	defer wsConn.CloseNow()
	if _, err := restarted.local.Call(ctx, client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "say again"}); err != nil {
		t.Fatalf("local session.send before revoke error = %v", err)
	}
	readCtx, readCancel := context.WithTimeout(ctx, 5*time.Second)
	defer readCancel()
	if _, _, err := wsConn.Read(readCtx); err != nil {
		t.Fatalf("read on the device stream before revoke: %v", err)
	}
	if _, err := restarted.local.Call(ctx, client.MethodPairingRevoke, map[string]string{"deviceId": paired.DeviceID}); err != nil {
		t.Fatalf("pairing.revoke error = %v", err)
	}
	closedCtx, closedCancel := context.WithTimeout(ctx, 3*time.Second)
	defer closedCancel()
	for {
		if _, _, err := wsConn.Read(closedCtx); err != nil {
			if closedCtx.Err() != nil {
				t.Fatal("a revoked device kept its event stream open")
			}
			// The socket was closed by the daemon; frames already in flight may
			// still be drained before the close arrives.
			break
		}
	}
	if _, err := remote.Sessions(ctx, ""); !errors.Is(err, client.ErrUnauthorized) {
		t.Fatalf("session.list after revoke error = %v, want ErrUnauthorized", err)
	}

	// The revocation survives the next restart too.
	restarted.close()
	again := newRemoteHarness(t, dir)
	defer again.close()
	revoked := again.remoteClient(paired.Token)
	if _, err := revoked.Sessions(ctx, ""); !errors.Is(err, client.ErrUnauthorized) {
		t.Fatalf("session.list after restarting with a revoked token error = %v, want ErrUnauthorized", err)
	}
}

// dialDeviceStream opens the authenticated event stream of a paired device, so
// the test can observe the daemon closing it the moment the device is revoked.
func dialDeviceStream(t *testing.T, address, token string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	conn, _, err := websocket.Dial(ctx, "ws://"+address+"/ws", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatalf("dial the device event stream: %v", err)
	}
	return conn
}

// TestPairedDeviceCannotReachATerminal keeps a paired device away from the
// terminals of the person at the computer: the stream of a terminal takes
// input, so attaching to one would be a shell for whoever holds the phone. The
// daemon answers as if the id were unknown, and the terminal of the computer is
// untouched by the attempt.
func TestPairedDeviceCannotReachATerminal(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	requireDaemonTerminal(t, h.daemon)
	ctx := testContext(t)
	terminal, err := h.local.StartPTY(ctx, client.PTYStart{Command: "/bin/sh", Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("pty.start on the local socket error = %v", err)
	}
	paired, remote := h.pair("phone")

	header := http.Header{}
	header.Set("Authorization", "Bearer "+paired.Token)
	conn, resp, err := websocket.Dial(ctx, "ws://"+h.address+"/pty/"+terminal.ID, &websocket.DialOptions{HTTPHeader: header})
	if err == nil {
		_ = conn.CloseNow()
		t.Fatal("a paired device attached to a terminal of the computer")
	}
	if resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("attaching to a terminal answered %+v, want 404", resp)
	}
	if _, err := remote.Call(ctx, client.MethodPTYClose, map[string]string{"id": terminal.ID}); rpcCode(err) != codeNotFound {
		t.Fatalf("pty.close of a terminal of the computer error = %v, want not found", err)
	}
	if _, err := h.local.Call(ctx, client.MethodPTYClose, map[string]string{"id": terminal.ID}); err != nil {
		t.Fatalf("the terminal of the computer after a refused paired device: %v", err)
	}
}

// TestAPairedDeviceNeverSeesTheFoldersOfACopy proves the answers and the events
// a paired device receives name no folder of this computer: a phone learns that
// a session has a working copy, the branch it is on and the commit it started
// from, while the local socket still gets the folder itself.
func TestAPairedDeviceNeverSeesTheFoldersOfACopy(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	ctx := testContext(t)

	var project struct {
		ID string `json:"id"`
	}
	root := gardenRepo(t, nil)
	raw, err := h.local.Call(ctx, client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": root})
	if err != nil {
		t.Fatalf("project.register error = %v", err)
	}
	if err := callUnmarshal(raw, &project); err != nil {
		t.Fatal(err)
	}
	var created client.Session
	raw, err = h.local.Call(ctx, client.MethodSessionCreate, map[string]any{
		"projectId": project.ID, "title": "Roses", "agent": "tester", "worktree": true,
	})
	if err != nil {
		t.Fatalf("session.create error = %v", err)
	}
	if err := callUnmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if created.Worktree == nil || created.Worktree.Path == "" {
		t.Fatalf("the session of a copy = %+v", created)
	}

	_, remote := h.pair("phone")
	sessions, err := remote.Sessions(ctx, "")
	if err != nil || len(sessions) != 1 {
		t.Fatalf("remote session.list = %+v, %v", sessions, err)
	}
	seen := sessions[0]
	if seen.Worktree == nil {
		t.Fatalf("a paired device was not told that the session has a copy: %+v", seen)
	}
	if seen.Worktree.Branch != created.Worktree.Branch || seen.Worktree.BaseCommit != created.Worktree.BaseCommit {
		t.Errorf("the copy a paired device reads = %+v, want branch %q from %q",
			seen.Worktree, created.Worktree.Branch, created.Worktree.BaseCommit)
	}
	if seen.Worktree.Path != "" || seen.Worktree.Root != "" {
		t.Errorf("a paired device was told the folders of the copy: %+v", seen.Worktree)
	}
	encoded, err := json.Marshal(seen)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"path"`) || strings.Contains(string(encoded), `"root"`) {
		t.Errorf("the answer of a paired device carries a folder: %s", encoded)
	}

	// The local socket the app uses still gets the folders.
	raw, err = h.local.Call(ctx, client.MethodSessionList, map[string]string{"projectId": project.ID})
	if err != nil {
		t.Fatalf("local session.list error = %v", err)
	}
	var local []client.Session
	if err := callUnmarshal(raw, &local); err != nil {
		t.Fatal(err)
	}
	if len(local) != 1 || local[0].Worktree == nil || local[0].Worktree.Path != created.Worktree.Path || local[0].Worktree.Root != created.Worktree.Root {
		t.Fatalf("the local session.list = %+v, want the folders %q and %q", local, created.Worktree.Path, created.Worktree.Root)
	}

	// The events a paired device receives are the same log, so they name no
	// folder either: the folders of a copy are read from session.list.
	events, err := remote.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatal("the event stream ended before the event of the session arrived")
			}
			payload := string(event.Payload)
			if strings.Contains(payload, created.Worktree.Path) || strings.Contains(payload, created.Worktree.Root) ||
				strings.Contains(payload, `"path"`) || strings.Contains(payload, `"root"`) {
				t.Errorf("the event %s names a folder of the copy: %s", event.Type, payload)
			}
			if event.Type != eventSessionCreated {
				continue
			}
			if !strings.Contains(payload, created.Worktree.Branch) {
				t.Errorf("the event of a session with a copy = %s, want the branch %q in it", payload, created.Worktree.Branch)
			}
			return
		case <-ctx.Done():
			t.Fatalf("waiting for the event of the session: %v", ctx.Err())
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the event of the session")
		}
	}
}

// TestPairedDeviceOpensASessionAndPostsPlainText is the write half of the
// remote protocol: a phone opens a session of a project of this computer, posts
// a plain text message of its own user and reads the reply of the real agent,
// while the daemon refuses every wider request it makes.
func TestPairedDeviceOpensASessionAndPostsPlainText(t *testing.T) {
	h := newRemoteHarness(t, t.TempDir())
	ctx := testContext(t)

	var project struct {
		ID string `json:"id"`
	}
	raw, err := h.local.Call(ctx, client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": projectFolder(t, "garden")})
	if err != nil {
		t.Fatalf("project.register error = %v", err)
	}
	if err := callUnmarshal(raw, &project); err != nil {
		t.Fatal(err)
	}
	_, remote := h.pair("phone")

	// The session a paired device opens belongs to a project of this computer
	// and names no folder of it.
	session, err := remote.CreateSession(ctx, client.SessionCreate{ProjectID: project.ID, Title: "Roses", Agent: "tester"})
	if err != nil {
		t.Fatalf("remote session.create error = %v", err)
	}
	if session.ID == "" || session.ProjectID != project.ID || session.Worktree != nil {
		t.Fatalf("the session a paired device opened = %+v", session)
	}
	encoded, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"path"`) || strings.Contains(string(encoded), `"root"`) {
		t.Errorf("the session a paired device opened names a folder: %s", encoded)
	}

	// A parent session is not something a paired device may ask for: the field
	// never reaches the daemon from the wire, so the session stands on its own.
	var child client.Session
	raw, err = remote.Call(ctx, client.MethodSessionCreate, map[string]any{
		"projectId": project.ID, "title": "Tulips", "agent": "tester", "parentId": session.ID,
	})
	if err != nil {
		t.Fatalf("remote session.create of a second session error = %v", err)
	}
	if err := callUnmarshal(raw, &child); err != nil {
		t.Fatal(err)
	}
	if child.ParentID != "" {
		t.Errorf("the second session of a paired device hangs under %q", child.ParentID)
	}

	// The message is plain text of the user, and the agent of the session
	// answers it on the same event stream the device follows.
	events, err := remote.Subscribe(ctx, 0)
	if err != nil {
		t.Fatalf("Subscribe() error = %v", err)
	}
	message, err := remote.SendSessionMessage(ctx, session.ID, "say hello")
	if err != nil {
		t.Fatalf("remote session.send error = %v", err)
	}
	if message.Role != client.SessionRoleUser || message.Text != "say hello" {
		t.Fatalf("the message a paired device posted = %+v", message)
	}
	waitEventPayload(t, ctx, events, "the reply of the agent", func(payload string) bool {
		return strings.Contains(payload, `"role":"agent"`) && strings.Contains(payload, "hello")
	})
	reply := waitAgentReply(t, remote, session.ID, "hello")
	if reply.Role != client.SessionRoleAgent || reply.Author == "" {
		t.Fatalf("the reply of the agent = %+v", reply)
	}

	// A session in a project nobody registered is refused, and so is a request
	// that names no project at all.
	if _, err := remote.CreateSession(ctx, client.SessionCreate{ProjectID: "proj-weeds", Title: "Weeds", Agent: "tester"}); err == nil {
		t.Fatal("a paired device opened a session in an unregistered project")
	} else if code := rpcCode(err); code != client.CodeNotFound {
		t.Errorf("session.create in an unregistered project error = %v, want not-found", err)
	}
	if _, err := remote.CreateSession(ctx, client.SessionCreate{Title: "Weeds", Agent: "tester"}); err == nil {
		t.Fatal("a paired device opened a session without a project")
	} else if code := rpcCode(err); code != client.CodeInvalidParams {
		t.Errorf("session.create without a project error = %v, want invalid-params", err)
	}

	// A working copy of the project is a folder and a git of this computer, so a
	// paired device never asks for one.
	if _, err := remote.CreateSession(ctx, client.SessionCreate{
		ProjectID: project.ID, Title: "Weeds", Agent: "tester", Worktree: true,
	}); err == nil {
		t.Fatal("a paired device asked for a working copy of the project")
	} else if code := rpcCode(err); code != client.CodeInvalidParams {
		t.Errorf("session.create with a copy error = %v, want invalid-params", err)
	}

	// The roles of the daemon, of an agent and of a bot are words written on
	// this computer: a phone posts a message of its own user and nothing else.
	for _, role := range []string{client.SessionRoleAgent, client.SessionRoleSystem, client.SessionRoleBot, "operator"} {
		if _, err := remote.SendMessage(ctx, client.SessionSend{SessionID: session.ID, Text: "say hello", Role: role}); err == nil {
			t.Errorf("a paired device posted a message of role %q", role)
		} else if code := rpcCode(err); code != client.CodeInvalidParams {
			t.Errorf("session.send of role %q error = %v, want invalid-params", role, err)
		}
	}
	// A role it leaves out is the role of the user, which is the one role a
	// paired device has.
	if left, err := remote.SendMessage(ctx, client.SessionSend{SessionID: session.ID, Text: "say hello"}); err != nil || left.Role != client.SessionRoleUser {
		t.Errorf("session.send without a role = %+v, %v, want a message of the user", left, err)
	}

	// The images of a message stay on the trusted socket, and a message with no
	// text at all is no message.
	if _, err := remote.SendMessage(ctx, client.SessionSend{
		SessionID: session.ID, Text: "look", Attachments: []client.SessionAttachmentDraft{{Data: "aGk="}},
	}); err == nil {
		t.Error("a paired device posted an image")
	} else if code := rpcCode(err); code != client.CodeInvalidParams {
		t.Errorf("session.send with an image error = %v, want invalid-params", err)
	}
	if _, err := remote.SendSessionMessage(ctx, session.ID, "   "); err == nil {
		t.Error("a paired device posted a message with no text")
	} else if code := rpcCode(err); code != client.CodeInvalidParams {
		t.Errorf("session.send without text error = %v, want invalid-params", err)
	}

	// None of the refused calls reached the transcript: it holds what the user
	// wrote and what the agent answered, and no word of the daemon or a bot.
	messages, err := remote.SessionMessages(ctx, session.ID)
	if err != nil {
		t.Fatalf("remote session.messages error = %v", err)
	}
	for _, message := range messages {
		if message.Role != client.SessionRoleUser && message.Role != client.SessionRoleAgent {
			t.Errorf("the transcript of a session a paired device wrote to = %+v, want only user and agent messages", message)
		}
	}
}

// waitEventPayload waits for one event of a device stream whose payload cond
// accepts.
func waitEventPayload(t *testing.T, ctx context.Context, events <-chan client.Event, what string, cond func(string) bool) client.Event {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatalf("the event stream ended before %s arrived", what)
			}
			if cond(string(event.Payload)) {
				return event
			}
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", what, ctx.Err())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitAgentReply polls the transcript of a session over the remote listener
// until the agent of the session said want.
func waitAgentReply(t *testing.T, remote *client.RemoteClient, sessionID, want string) client.SessionMessage {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		ctx := testContext(t)
		messages, err := remote.SessionMessages(ctx, sessionID)
		if err == nil {
			for _, message := range messages {
				if message.Role == client.SessionRoleAgent && strings.Contains(message.Text, want) {
					return message
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for the agent to say %q", want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
