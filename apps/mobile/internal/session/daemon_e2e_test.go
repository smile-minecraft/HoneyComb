package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/daemontest"
	"github.com/smile-minecraft/HoneyComb/apps/mobile/internal/remote"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// The tests in this file run the mobile session against a real honeycombd
// binary built from this repository. The honeycomb module covers the daemon
// side of pairing and the paired-device allow-list itself; what is checked here
// is the phone's own path through them: minting a code on the trusted socket,
// pairing with it over the loopback listener, reading what the daemon holds,
// following its event stream, surviving a restart and losing its credential on
// revocation.

// e2eTimeout bounds one wait of the end-to-end tests, which run a real daemon.
const e2eTimeout = 30 * time.Second

// localSocket connects the trusted local client the tests use to set the broker
// up, the way the operator at the machine would.
func localSocket(t *testing.T, path string) *client.LocalClient {
	t.Helper()
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: path})
	if err != nil {
		t.Fatalf("NewLocalClient(%s) error = %v", path, err)
	}
	t.Cleanup(func() { _ = local.Close() })
	return local
}

// callJSON sends one RPC over the local socket and decodes its result.
func callJSON(t *testing.T, local *client.LocalClient, method string, params any, out any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	raw, err := local.Call(ctx, method, params)
	if err != nil {
		t.Fatalf("%s over the local socket error = %v", method, err)
	}
	if out == nil {
		return
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("decode the answer of %s: %v", method, err)
	}
}

// mintCode asks the daemon for a one-time pairing code, the way the operator
// reads it from the machine the daemon runs on.
func mintCode(t *testing.T, local *client.LocalClient, deviceName string) string {
	t.Helper()
	var minted struct {
		Code       string `json:"code"`
		DeviceName string `json:"deviceName"`
	}
	callJSON(t, local, client.MethodPairingCreate, map[string]string{"name": deviceName}, &minted)
	if minted.Code == "" {
		t.Fatal("pairing.create answered no code")
	}
	return minted.Code
}

// seedProject registers a project in a fresh folder, which is what the Studio
// does on the machine the daemon runs on.
func seedProject(t *testing.T, local *client.LocalClient) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "garden")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "roses.txt"), []byte("red\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var project struct {
		ID string `json:"id"`
	}
	callJSON(t, local, client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": root}, &project)
	if project.ID == "" {
		t.Fatal("project.register answered no project id")
	}
	return project.ID
}

// createSession opens one session in a project of the daemon.
func createSession(t *testing.T, local *client.LocalClient, projectID, title string) client.Session {
	t.Helper()
	var created client.Session
	callJSON(t, local, client.MethodSessionCreate, map[string]string{
		"projectId": projectID,
		"title":     title,
	}, &created)
	if created.ID == "" {
		t.Fatal("session.create answered no session id")
	}
	return created
}

// phoneEndpoint validates the loopback listener of a test daemon as a phone
// endpoint with the insecure loopback opt-in.
func phoneEndpoint(t *testing.T, daemon *daemontest.Daemon) remote.Endpoint {
	t.Helper()
	endpoint, err := remote.ValidateEndpoint("http://"+daemon.Addr, remote.Policy{AllowInsecureLoopback: true})
	if err != nil {
		t.Fatalf("ValidateEndpoint(%s) error = %v", daemon.Addr, err)
	}
	return endpoint
}

// TestAPairedPhoneOpensASessionAndMessagesTheAgent is the chat of the mobile
// app against the real broker: the phone reads the projects the operator
// registered, opens a session of one of them, writes to the agent and receives
// the answer of the agent on the event stream of the same session.
func TestAPairedPhoneOpensASessionAndMessagesTheAgent(t *testing.T) {
	daemon := daemontest.Start(t, daemontest.Config{Addr: "127.0.0.1:0"})
	local := localSocket(t, daemon.Socket)
	projectID := seedProject(t, local)
	code := mintCode(t, local, "Smile's phone")

	controller := app.NewController(testTheme(t), nil)
	recorder := newRecorder()
	endpoint := phoneEndpoint(t, daemon)
	sess, err := New(controller, Config{
		Endpoint:   endpoint.String(),
		Policy:     remote.Policy{AllowInsecureLoopback: true},
		Code:       code,
		DeviceName: "Smile's phone",
		Tokens:     remote.NewMemoryTokenStorage(),
		Reconnect:  client.ReconnectPolicy{MinDelay: 5 * time.Millisecond, MaxDelay: 50 * time.Millisecond},
	}, recorder.hooks())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- sess.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-runDone:
			if err != nil && !errors.Is(err, ErrNeedsPairing) {
				t.Errorf("Run() error = %v", err)
			}
		case <-time.After(e2eTimeout):
			t.Error("Run() did not return after the context was cancelled")
		}
	})

	// The phone reads the projects registered on the computer, by name: the
	// folder of the project on the machine never reaches it.
	waitFor(t, "the registered project of the daemon", func() bool {
		projects := controller.Agent().Projects()
		return len(projects) == 1 && projects[0].ID == projectID && projects[0].Name == "garden"
	})
	// The coding agents are read the same way. The daemon of this test runs
	// without an installed agent, so the sheet offers the default agent alone.
	if got := controller.Agent().InstalledAgents(); len(got) != 0 {
		t.Fatalf("InstalledAgents = %+v, want none on a daemon without agents", got)
	}

	// The operator opens a session from the sheet: a registered project, an
	// agent and a title.
	created, err := sess.CreateSession(ctx, app.CreateRequest{ProjectID: projectID, Title: "Dahlias"})
	if err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}
	if created.ID == "" || created.Title != "Dahlias" || created.ProjectID != projectID {
		t.Fatalf("CreateSession() = %+v, want the session the daemon stored", created)
	}
	var stored []client.Session
	callJSON(t, local, client.MethodSessionList, nil, &stored)
	if len(stored) != 1 || stored[0].ID != created.ID || stored[0].Title != "Dahlias" {
		t.Fatalf("the sessions of the daemon = %+v, want the one the phone opened", stored)
	}
	// The daemon announces the session it stored, and the phone holds one row
	// for it, not two.
	waitFor(t, "the announced session to be applied", func() bool {
		return sess.cursor.Load() >= 1
	})
	listed := controller.Agent().Sessions()
	if len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("Sessions = %+v, want the created session once", listed)
	}

	// The operator opens the conversation and writes to the agent.
	if err := sess.Select(ctx, created.ID); err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if err := sess.SendMessage(ctx, app.SendRequest{SessionID: created.ID, Text: "how do the dahlias look"}); err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}
	var messages []client.SessionMessage
	callJSON(t, local, client.MethodSessionMessages, map[string]string{"sessionId": created.ID}, &messages)
	if len(messages) != 1 || messages[0].Text != "how do the dahlias look" || messages[0].Role != client.SessionRoleUser {
		t.Fatalf("the transcript of the daemon = %+v, want the message the phone sent", messages)
	}
	// The daemon announces the message the phone posted. The phone shows it
	// once: the answer of the send and the event are the same message.
	waitFor(t, "the announced message to be applied", func() bool {
		return sess.cursor.Load() >= 2
	})
	if got := controller.Agent().Messages(); len(got) != 1 || got[0].Text != "how do the dahlias look" {
		t.Fatalf("transcript of the phone = %+v, want the message once", got)
	}

	// The agent of the session answers. The daemon runs without a coding agent,
	// so the machine the daemon runs on writes the reply of the agent into the
	// session, the way the agent itself does.
	callJSON(t, local, client.MethodSessionSend, map[string]string{
		"sessionId": created.ID,
		"role":      client.SessionRoleAgent,
		"author":    "opencode",
		"text":      "They are blooming.",
	}, nil)
	waitFor(t, "the reply of the agent", func() bool {
		lines := controller.Agent().Messages()
		return len(lines) == 2 && lines[1].Text == "They are blooming."
	})
	lines := controller.Agent().Messages()
	if len(lines) != 2 || lines[0].Text != "how do the dahlias look" || lines[1].Role != client.SessionRoleAgent {
		t.Fatalf("transcript = %+v, want the message of the operator and the reply of the agent", lines)
	}
}

// TestAPairedPhoneFollowsARealDaemon is the mainline of the mobile app against
// the real broker: pair with a one-time code, list the sessions of the daemon,
// open one and read its transcript, receive what happens next on the event
// stream, keep following after the daemon restarts, and lose the credential the
// moment the device is revoked.
func TestAPairedPhoneFollowsARealDaemon(t *testing.T) {
	daemon := daemontest.Start(t, daemontest.Config{Addr: "127.0.0.1:0"})
	local := localSocket(t, daemon.Socket)
	projectID := seedProject(t, local)
	first := createSession(t, local, projectID, "Roses")
	code := mintCode(t, local, "Smile's phone")

	controller := app.NewController(testTheme(t), nil)
	recorder := newRecorder()
	tokens := remote.NewMemoryTokenStorage()
	endpoint := phoneEndpoint(t, daemon)
	sess, err := New(controller, Config{
		Endpoint:   endpoint.String(),
		Policy:     remote.Policy{AllowInsecureLoopback: true},
		Code:       code,
		DeviceName: "Smile's phone",
		Tokens:     tokens,
		Reconnect:  client.ReconnectPolicy{MinDelay: 5 * time.Millisecond, MaxDelay: 50 * time.Millisecond},
	}, recorder.hooks())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- sess.Run(ctx) }()
	var (
		runOnce sync.Once
		runErr  error
	)
	// awaitRun waits for Run to return and reports why it ended.
	awaitRun := func() error {
		runOnce.Do(func() {
			select {
			case runErr = <-runDone:
			case <-time.After(e2eTimeout):
				runErr = errors.New("Run() did not return")
			}
		})
		return runErr
	}
	t.Cleanup(func() {
		cancel()
		if err := awaitRun(); err != nil && !errors.Is(err, ErrNeedsPairing) {
			t.Errorf("Run() error = %v", err)
		}
	})

	// The phone paired with the code and the broker issued a credential; the
	// session list of the daemon reaches it over the authenticated listener.
	waitFor(t, "the connection to the daemon", func() bool {
		return recorder.connectedCount() == 1
	})
	waitFor(t, "the session list of the daemon", func() bool {
		sessions := controller.Agent().Sessions()
		return len(sessions) == 1 && sessions[0].ID == first.ID && sessions[0].Title == "Roses"
	})
	if _, err := tokens.Load(); err != nil {
		t.Fatalf("the issued credential is not stored: %v", err)
	}

	// A message the user wrote on the machine the daemon runs on is in the
	// stored transcript before the phone opens the conversation.
	callJSON(t, local, client.MethodSessionSend, map[string]string{
		"sessionId": first.ID,
		"text":      "how are the roses",
	}, nil)

	// Opening the conversation reads that transcript. The daemon runs without
	// coding agents, so it refuses to report a live state: the conversation is
	// still shown, and no state is invented for it.
	if err := sess.Select(ctx, first.ID); err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if got := controller.Agent().SelectedSessionID(); got != first.ID {
		t.Fatalf("SelectedSessionID = %q, want %q", got, first.ID)
	}
	if got := controller.Agent().Messages(); len(got) != 1 || got[0].Text != "how are the roses" {
		t.Fatalf("the transcript of the opened session = %+v, want the stored message", got)
	}
	if state, ok := controller.Agent().State(); ok {
		t.Fatalf("the phone holds a live state %+v for a daemon without agents", state)
	}

	// What happens on the broker from there reaches the phone: another
	// conversation appears in the list, and a message lands in the open
	// transcript as it is written.
	second := createSession(t, local, projectID, "Tulips")
	waitFor(t, "the conversation created on the broker", func() bool {
		return len(controller.Agent().Sessions()) == 2
	})
	callJSON(t, local, client.MethodSessionSend, map[string]string{
		"sessionId": first.ID,
		"text":      "are they red",
	}, nil)
	waitFor(t, "the message written while the phone watched", func() bool {
		messages := controller.Agent().Messages()
		return len(messages) == 2 && messages[1].Text == "are they red"
	})

	// The daemon restarts in the same data directory: the event sequence
	// numbers start over under a new boot, the phone notices, reconnects and
	// keeps following the stream of the new boot.
	address := daemon.Addr
	daemon.Stop()
	restarted := daemontest.StartIn(t, daemontest.Binary(t), daemontest.Config{
		DataDir: daemon.DataDir,
		Socket:  daemon.Socket,
		Addr:    address,
	})
	localAfter := localSocket(t, restarted.Socket)
	third := createSession(t, localAfter, projectID, "Violets")
	waitFor(t, "the conversation created after the restart", func() bool {
		sessions := controller.Agent().Sessions()
		if len(sessions) != 3 {
			return false
		}
		for _, session := range sessions {
			if session.ID == third.ID {
				return true
			}
		}
		return false
	})
	if second.ID == third.ID {
		t.Fatalf("the sessions of the restarted daemon = %+v, want the conversations of both boots", controller.Agent().Sessions())
	}

	// The operator revokes the device on the machine: the credential stops
	// authenticating at once, the store is cleared and the session asks for a
	// new pairing instead of retrying with a credential that will never work.
	var listed struct {
		Devices []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"devices"`
	}
	callJSON(t, localAfter, client.MethodPairingList, nil, &listed)
	deviceID := ""
	for _, device := range listed.Devices {
		if device.Name == "Smile's phone" {
			deviceID = device.ID
		}
	}
	if deviceID == "" {
		t.Fatalf("pairing.list = %+v, want the paired phone", listed.Devices)
	}
	callJSON(t, localAfter, client.MethodPairingRevoke, map[string]string{"deviceId": deviceID}, nil)

	if err := awaitRun(); !errors.Is(err, ErrNeedsPairing) {
		t.Fatalf("Run() after the revocation = %v, want %v", err, ErrNeedsPairing)
	}
	if got := recorder.unauthorizedCount(); got != 1 {
		t.Fatalf("the refused credential was reported %d times, want once", got)
	}
	if _, err := tokens.Load(); !errors.Is(err, remote.ErrMissingToken) {
		t.Fatalf("the revoked credential is still stored: %v", err)
	}
}

// TestAPairedPhoneLoadsAndFollowsTheLiveHexMap is the end-to-end version of the
// Hive tab against a real honeycombd: the phone reads the seeded map of a
// project on connect and follows the tiles and worker bee as work is created
// and started on the machine.
func TestAPairedPhoneLoadsAndFollowsTheLiveHexMap(t *testing.T) {
	daemon := daemontest.Start(t, daemontest.Config{Addr: "127.0.0.1:0"})
	local := localSocket(t, daemon.Socket)
	projectID := seedProject(t, local)
	lead := createSession(t, local, projectID, "Lead conversation")
	code := mintCode(t, local, "Smile's phone")

	controller := app.NewController(testTheme(t), nil)
	sess, err := New(controller, Config{
		Endpoint:   phoneEndpoint(t, daemon).String(),
		Policy:     remote.Policy{AllowInsecureLoopback: true},
		Code:       code,
		DeviceName: "Smile's phone",
		Tokens:     remote.NewMemoryTokenStorage(),
		Reconnect:  client.ReconnectPolicy{MinDelay: 5 * time.Millisecond, MaxDelay: 50 * time.Millisecond},
	}, newRecorder().hooks())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- sess.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-runDone:
			if err != nil && !errors.Is(err, ErrNeedsPairing) {
				t.Errorf("Run() error = %v", err)
			}
		case <-time.After(e2eTimeout):
			t.Error("Run() did not return after the context was cancelled")
		}
	})

	// The map seeded by the daemon is on the phone before any live event.
	waitFor(t, "the initial hex map of the daemon", func() bool {
		snap := controller.Hive().Snapshot()
		return snap.ProjectID == projectID && len(snap.Tiles) == 1 && snap.Tiles[0].Bee != nil
	})
	initial := controller.Hive().Snapshot()
	if initial.Tiles[0].Bee.Role != protocol.RunRoleLead || initial.Tiles[0].Bee.IsLead != true {
		t.Fatalf("the lead marker of %s = %+v, want the lead bee of %s", lead.ID, initial.Tiles[0].Bee, lead.ID)
	}

	// A work item created on the machine moves the map on the event stream.
	var task struct {
		WorkID  string `json:"workId"`
		Version int    `json:"version"`
	}
	callJSON(t, local, client.MethodWorkCreate, map[string]string{
		"projectId": projectID, "title": "Ship the mobile hex map",
	}, &task)
	if task.WorkID == "" {
		t.Fatal("work.create answered no work id")
	}
	waitFor(t, "the new task tile", func() bool {
		snap := controller.Hive().Snapshot()
		return len(snap.Tiles) == 2 && snap.Tiles[1].WorkID == task.WorkID &&
			snap.Tiles[1].State == protocol.HexTileOpen
	})

	// Assigning the task to a worker puts a running subagent bee on the map.
	callJSON(t, local, client.MethodWorkUpdate, map[string]any{
		"workId": task.WorkID, "expectedVersion": task.Version,
		"status": string(protocol.WorkStatusInProgress), "owner": "codex",
	}, &task)
	waitFor(t, "the worker bee on the live map", func() bool {
		snap := controller.Hive().Snapshot()
		return len(snap.ActiveBees) == 1 &&
			snap.ActiveBees[0].Role == protocol.RunRoleWorker &&
			snap.ActiveBees[0].Status == protocol.WorkBeeStatusRunning &&
			snap.ActiveBees[0].TaskID == task.WorkID
	})
	live := controller.Hive().Snapshot()
	if err := live.Validate(); err != nil {
		t.Fatalf("the live hex map of the phone is invalid: %v (%+v)", err, live)
	}
}

// TestARealDaemonRefusesAReplayedCodeAndALockedOutOne covers the pairing rules
// the phone depends on: a one-time code is spent on first use, and after too
// many wrong codes the daemon refuses every exchange inside its window, even
// the one with the right code.
func TestARealDaemonRefusesAReplayedCodeAndALockedOutOne(t *testing.T) {
	daemon := daemontest.Start(t, daemontest.Config{Addr: "127.0.0.1:0"})
	local := localSocket(t, daemon.Socket)
	endpoint := phoneEndpoint(t, daemon)
	ctx, cancel := context.WithTimeout(context.Background(), e2eTimeout)
	defer cancel()

	code := mintCode(t, local, "Smile's phone")
	if _, _, err := remote.Pair(ctx, remote.PairOptions{
		Endpoint:   endpoint,
		Code:       code,
		DeviceName: "Smile's phone",
	}); err != nil {
		t.Fatalf("the first exchange of a fresh code error = %v", err)
	}
	if _, _, err := remote.Pair(ctx, remote.PairOptions{
		Endpoint:   endpoint,
		Code:       code,
		DeviceName: "Smile's phone",
	}); !errors.Is(err, client.ErrUnauthorized) {
		t.Fatalf("the replay of a spent code = %v, want %v", err, client.ErrUnauthorized)
	}

	// Eight wrong codes use up the attempts of the window, so the code minted
	// before them is refused as well.
	fresh := mintCode(t, local, "Smile's second phone")
	for i := 0; i < 8; i++ {
		_, _, err := remote.Pair(ctx, remote.PairOptions{
			Endpoint:   endpoint,
			Code:       "00000000",
			DeviceName: "Smile's phone",
		})
		if !errors.Is(err, client.ErrUnauthorized) {
			t.Fatalf("wrong code %d = %v, want %v", i+1, err, client.ErrUnauthorized)
		}
	}
	if _, _, err := remote.Pair(ctx, remote.PairOptions{
		Endpoint:   endpoint,
		Code:       fresh,
		DeviceName: "Smile's second phone",
	}); !errors.Is(err, client.ErrUnauthorized) {
		t.Fatalf("the right code after too many wrong ones = %v, want %v", err, client.ErrUnauthorized)
	}
}

// TestAPairedPhoneCannotCallALocalOnlyMethod covers the boundary of the paired
// device: the phone holds a device token and may read, answer and stop, and
// every write that belongs to the machine and its operator is refused by the
// daemon, not by the phone's own restraint.
func TestAPairedPhoneCannotCallALocalOnlyMethod(t *testing.T) {
	daemon := daemontest.Start(t, daemontest.Config{Addr: "127.0.0.1:0"})
	local := localSocket(t, daemon.Socket)
	projectID := seedProject(t, local)
	seeded := createSession(t, local, projectID, "Roses")
	endpoint := phoneEndpoint(t, daemon)
	ctx, cancel := context.WithTimeout(context.Background(), e2eTimeout)
	defer cancel()

	token, _, err := remote.Pair(ctx, remote.PairOptions{
		Endpoint:   endpoint,
		Code:       mintCode(t, local, "Smile's phone"),
		DeviceName: "Smile's phone",
	})
	if err != nil {
		t.Fatalf("Pair() error = %v", err)
	}
	phone, err := remote.NewClient(remote.DialOptions{Endpoint: endpoint, Token: token})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	t.Cleanup(func() { _ = phone.Close() })

	sessions, err := phone.Sessions(ctx, "")
	if err != nil || len(sessions) != 1 || sessions[0].ID != seeded.ID {
		t.Fatalf("the paired phone read the sessions = %+v, %v", sessions, err)
	}

	refused := []struct {
		method string
		params any
	}{
		{client.MethodRemoteGatewayGet, nil},
		{client.MethodRemoteGatewaySet, map[string]any{"enabled": false}},
		{client.MethodPairingCreate, map[string]string{"name": "another device"}},
		{client.MethodSessionRename, map[string]string{"sessionId": seeded.ID, "title": "Not from a phone"}},
		{client.MethodSessionDelete, map[string]string{"sessionId": seeded.ID}},
	}
	for _, call := range refused {
		_, err := phone.Call(ctx, call.method, call.params)
		if err == nil {
			t.Errorf("%s from a paired phone = nil, want a refusal", call.method)
			continue
		}
		var rpcErr *client.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != client.CodeMethodNotFound {
			t.Errorf("%s from a paired phone = %v, want a method not found refusal", call.method, err)
		}
	}

	// The refused calls changed nothing: the daemon still holds the one session
	// the operator created.
	var stillThere []client.Session
	raw, err := local.Call(ctx, client.MethodSessionList, map[string]string{"projectId": seeded.ProjectID})
	if err != nil {
		t.Fatalf("session.list over the local socket error = %v", err)
	}
	if err := json.Unmarshal(raw, &stillThere); err != nil {
		t.Fatalf("decode the session list: %v", err)
	}
	if len(stillThere) != 1 || stillThere[0].ID != seeded.ID {
		t.Fatalf("the daemon holds %+v after the refused calls, want the seeded session alone", stillThere)
	}
}

// TestPairedWorkspaceAgainstDaemon follows the Companion's own file and
// terminal calls through a real paired Gateway and project directory.
func TestPairedWorkspaceAgainstDaemon(t *testing.T) {
	// Build before isolating the child's home directory so the normal Go
	// module and build caches are still available to the test harness.
	daemontest.Binary(t)
	if runtime.GOOS != "windows" {
		isolatedHome := t.TempDir()
		t.Setenv("HOME", isolatedHome)
		t.Setenv("XDG_CONFIG_HOME", isolatedHome)
		t.Setenv("SHELL", "/bin/sh")
		t.Setenv("ENV", "")
	}
	daemon := daemontest.Start(t, daemontest.Config{Addr: "127.0.0.1:0"})
	local := localSocket(t, daemon.Socket)
	projectID := seedProject(t, local)
	controller := app.NewController(testTheme(t), nil)
	sess, err := New(controller, Config{
		Endpoint:   phoneEndpoint(t, daemon).String(),
		Policy:     remote.Policy{AllowInsecureLoopback: true},
		Code:       mintCode(t, local, "Workspace phone"),
		DeviceName: "Workspace phone",
	}, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		if err := sess.Run(ctx); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-runDone:
		case <-time.After(e2eTimeout):
			t.Error("Run did not stop")
		}
	})
	workspace := controller.Workspace()
	waitFor(t, "registered project is selected", func() bool { return workspace.SelectedProjectID() == projectID })

	listed, err := sess.ListProjectFiles(ctx, projectID)
	if err != nil || len(listed.Entries) != 1 || listed.Entries[0].Path != "roses.txt" {
		t.Fatalf("ListProjectFiles = %+v, %v", listed, err)
	}
	read, err := sess.ReadProjectFile(ctx, projectID, "roses.txt")
	if err != nil || read.Content != "red\n" {
		t.Fatalf("ReadProjectFile = %+v, %v", read, err)
	}
	if state := workspace.Files(); state.FileContent != read || len(state.Entries) != 1 || state.FileLoading {
		t.Fatalf("workspace did not apply the file reads: %+v", state)
	}
	_, err = sess.ReadProjectFile(ctx, projectID, "../roses.txt")
	var rpcErr *client.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32602 || workspace.Files().FileError == "" {
		t.Fatalf("file outside the project was not refused: %v", err)
	}

	if runtime.GOOS == "windows" {
		// This part uses a POSIX shell and stty. Windows still exercises the
		// same pairing, listing, preview, and path validation above.
		return
	}
	start := func() string {
		t.Helper()
		if err := sess.StartTerminal(ctx, projectID, 80, 24); err != nil {
			t.Fatal(err)
		}
		state := workspace.Terminal()
		if state.Status != app.TerminalRunning || state.PTYID == "" || state.ProjectID != projectID {
			t.Fatalf("started terminal = %+v", state)
		}
		return state.PTYID
	}
	hasTerminalLine := func(output, want string) bool {
		for line := range strings.SplitSeq(output, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == want || strings.HasSuffix(trimmed, "$ "+want) || strings.HasSuffix(trimmed, "# "+want) {
				return true
			}
		}
		return false
	}
	terminalID := start()
	if err := sess.ResizeTerminal(ctx, 91, 30); err != nil {
		t.Fatal(err)
	}
	// Under heavy CI load (go test -race across all modules), an interactive
	// shell may still be initializing or propagating TIOCSWINSZ when the first
	// command lands. Probe until both the echo marker and resized dimensions
	// appear as output lines.
	probeDeadline := time.Now().Add(e2eTimeout)
	var lastProbe time.Time
	for {
		output := workspace.TerminalOutput()
		if hasTerminalLine(output, "companion-pty-ok") && hasTerminalLine(output, "30 91") {
			break
		}
		if time.Now().After(probeDeadline) {
			t.Fatalf("timed out waiting for the shell output and resized viewport; output = %q", output)
		}
		if lastProbe.IsZero() || time.Since(lastProbe) >= 2*time.Second {
			if err := sess.ResizeTerminal(ctx, 91, 30); err != nil {
				t.Fatal(err)
			}
			if err := sess.WriteTerminal(ctx, []byte("echo companion-pty-ok; stty size\n")); err != nil {
				t.Fatal(err)
			}
			lastProbe = time.Now()
		}
		time.Sleep(25 * time.Millisecond)
	}
	assertClosed := func(id string) {
		t.Helper()
		rctx, stop := context.WithTimeout(context.Background(), e2eTimeout)
		defer stop()
		err := local.ClosePTY(rctx, id)
		var replied *client.RPCError
		if !errors.As(err, &replied) || replied.Code != terminalNotFound {
			t.Fatalf("terminal %s was not removed by Companion: %v", id, err)
		}
	}
	if err := sess.CloseTerminal(ctx); err != nil {
		t.Fatal(err)
	}
	if got := workspace.Terminal(); got.Status != app.TerminalIdle || got.PTYID != "" {
		t.Fatalf("closed terminal = %+v", got)
	}
	assertClosed(terminalID)

	exitingID := start()
	if err := sess.WriteTerminal(ctx, []byte("echo before-exit; exit 7\n")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the shell exit event", func() bool { return workspace.Terminal().Status == app.TerminalExited })
	if got := workspace.Terminal(); got.ExitCode != 7 || !hasTerminalLine(workspace.TerminalOutput(), "before-exit") {
		t.Fatalf("terminal exit = %+v, output = %q", got, workspace.TerminalOutput())
	}
	assertClosed(exitingID)

	replacedID := start()
	cleanupID := start()
	assertClosed(replacedID)
	cancel()
	select {
	case <-runDone:
	case <-time.After(e2eTimeout):
		t.Fatal("Run did not close the terminal on cancellation")
	}
	assertClosed(cleanupID)
}
