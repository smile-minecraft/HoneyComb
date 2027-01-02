package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession/agenttest"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/zalando/go-keyring"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == dispatchCommand || os.Args[1] == capCommand) {
		// The daemon of a test tells its agents to start this binary, which has
		// to do then what honeycombd does.
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	}
	keyring.MockInit()
	agenttest.RunIfAgent()
	sprung, err := agenttest.TrapRealAgents()
	if err != nil {
		fmt.Fprintln(os.Stderr, "keep the tests away from real agents:", err)
		os.Exit(1)
	}
	agentLookPath = onlyByPath
	code := m.Run()
	if err := sprung(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

// onlyByPath finds a program that is named by its whole path, as the test agent
// is, and nothing that merely lies on PATH.
func onlyByPath(command string) (string, error) {
	if !filepath.IsAbs(command) {
		return "", fmt.Errorf("%s: %w", command, exec.ErrNotFound)
	}
	return exec.LookPath(command)
}

// agentDaemon is a daemon whose sessions are answered by the test agent.
type agentDaemon struct {
	*testDaemon
	t       *testing.T
	project engine.Project
	root    string
}

// useTestAgent makes the test binary the default agent of a config.
func useTestAgent(t *testing.T) func(*Config) {
	t.Helper()
	for name, value := range agenttest.Env("") {
		t.Setenv(name, value)
	}
	return func(cfg *Config) { cfg.DefaultAgent = "tester" }
}

// declareTestAgent adds the test agent to a daemon that is about to start.
func declareTestAgent(t *testing.T, d *Daemon) {
	t.Helper()
	caps, err := agenttest.Capabilities("tester")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.acp.matrix.Register(caps); err != nil {
		t.Fatal(err)
	}
}

func projectFolder(t *testing.T, name string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "roses.txt"), []byte("red\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func startAgentDaemon(t *testing.T) *agentDaemon {
	t.Helper()
	d := &agentDaemon{t: t, testDaemon: startTestDaemon(t, useTestAgent(t))}
	declareTestAgent(t, d.daemon)
	d.root = projectFolder(t, "garden")
	d.call(client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": d.root}, &d.project)
	return d
}

func (d *agentDaemon) call(method string, params, out any) {
	d.t.Helper()
	if err := d.try(method, params, out); err != nil {
		d.t.Fatalf("%s: %v", method, err)
	}
}

func (d *agentDaemon) try(method string, params, out any) error {
	return d.callWithin(testContext(d.t), method, params, out)
}

// callWithin speaks to the daemon with a context of its own, for a call the
// daemon answers only after it waited for something to settle.
func (d *agentDaemon) callWithin(ctx context.Context, method string, params, out any) error {
	raw, err := d.client.Call(ctx, method, params)
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (d *agentDaemon) rest(id string) agentsession.State {
	d.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var state agentsession.State
		d.call(client.MethodSessionState, map[string]string{"sessionId": id}, &state)
		if !state.Status.Busy() {
			return state
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("the agent never rested: %+v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestAMessageBecomesAChange is the main line of the product: a user writes to a
// session, and a real agent process answers and edits the project.
func TestAMessageBecomesAChange(t *testing.T) {
	d := startAgentDaemon(t)
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": "Roses"}, &session)
	var sent client.SessionMessage
	d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "write roses.txt white"}, &sent)
	if state := d.rest(session.ID); state.Status != agentsession.StatusIdle || state.AgentName != "Test Agent" {
		t.Fatalf("state = %+v", state)
	}

	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": session.ID}, &messages)
	if len(messages) != 2 || messages[1].Role != client.SessionRoleAgent || messages[1].Author != "Test Agent" ||
		!strings.HasSuffix(messages[1].Text, "Done.") {
		t.Fatalf("transcript = %+v", messages)
	}
	roses := filepath.Join(d.root, "roses.txt")
	if raw, _ := os.ReadFile(roses); string(raw) != "white\n" {
		t.Errorf("project after the turn = %q", raw)
	}

	topics := map[string]int{}
	events, err := d.daemon.events.ListAfter(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		topics[event.Type]++
	}
	for _, topic := range []string{"session.updated", "session.message"} {
		if topics[topic] == 0 {
			t.Errorf("no %s event: %v", topic, topics)
		}
	}
}

func TestSessionsRememberTheirAgentAcrossARestart(t *testing.T) {
	d := startAgentDaemon(t)
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]any{"projectId": d.project.ID, "title": "Roses", "agent": "tester"}, &session)
	d.call(client.MethodSessionSend, map[string]string{"sessionId": session.ID, "text": "hang"}, nil)
	deadline := time.Now().Add(20 * time.Second)
	for {
		var state agentsession.State
		d.call(client.MethodSessionState, map[string]string{"sessionId": session.ID}, &state)
		if state.Draft != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the agent never started: %+v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
	var sessions []client.Session
	d.call(client.MethodSessionList, nil, &sessions)
	if len(sessions) != 1 || !sessions[0].Running || sessions[0].Agent != "tester" {
		t.Errorf("sessions while the agent works = %+v", sessions)
	}
	if err := d.daemon.Close(testContext(t)); err != nil {
		t.Fatalf("Close with a working agent: %v", err)
	}
	reopened, err := loadSessions(filepath.Join(d.dir, sessionsFileName), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	record, ok := reopened.Find(session.ID)
	if !ok || record.Session.Running || record.Session.Agent != "tester" || record.ResumeID == "" {
		t.Errorf("stored session = %+v", record)
	}
}

func TestAgentCallsThatCannotWork(t *testing.T) {
	d := startAgentDaemon(t)
	if err := d.try(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": "x", "agent": "nobody"}, nil); err == nil {
		t.Error("a session was created for an unknown agent")
	}
	if err := d.try(client.MethodSessionState, map[string]string{"sessionId": "nobody"}, nil); err == nil {
		t.Error("an unknown session has a state")
	}
	var session client.Session
	d.call(client.MethodSessionCreate, map[string]string{"projectId": d.project.ID, "title": "x"}, &session)
	if err := d.try(client.MethodSessionCancel, map[string]string{"sessionId": session.ID}, nil); err == nil {
		t.Error("a resting agent was stopped")
	}
	plain := startTestDaemon(t, nil)
	if _, err := plain.client.Call(testContext(t), client.MethodSessionState, map[string]string{"sessionId": "x"}); err == nil {
		t.Error("a daemon without agents answers session.state")
	}
}

func TestSteeringAnAgentStaysInsideTheRemoteAllowList(t *testing.T) {
	d := startAgentDaemon(t)
	// A paired device reads the agent, opens a session, posts a plain text
	// message of its own user, answers the question the agent asked and stops
	// the turn it runs, so those five are served on the remote gateway. The two
	// writes are held to the narrower rules of remoteSessionCreate and
	// remoteSessionSend inside the handlers.
	for _, method := range []string{
		client.MethodSessionState, client.MethodSessionCancel, client.MethodSessionPermissionRespond,
		client.MethodSessionCreate, client.MethodSessionSend,
	} {
		if err := d.daemon.remote.RegisterMethod(method, d.daemon.handleHealth); err == nil {
			t.Errorf("%s is missing on the remote gateway", method)
		}
		if err := d.daemon.local.RegisterMethod(method, d.daemon.handleHealth); err == nil {
			t.Errorf("%s is missing on the local socket", method)
		}
	}
	// Steering an agent any further stays local only: renaming a session,
	// picking the options of its agent, reading those options and deleting it
	// are never registered on the remote gateway.
	for _, method := range []string{
		client.MethodSessionRename, client.MethodSessionConfigure, client.MethodAgentOptions, client.MethodSessionDelete,
	} {
		if err := d.daemon.local.RegisterMethod(method, d.daemon.handleHealth); err == nil {
			t.Errorf("%s is missing on the local socket", method)
		}
		if err := d.daemon.remote.RegisterMethod(method, d.daemon.handleHealth); err != nil {
			t.Errorf("%s is served to paired devices: %v", method, err)
		}
	}
}

func TestDefaultAgentIsTheFirstInstalledOne(t *testing.T) {
	d := startTestDaemon(t, func(cfg *Config) { cfg.DefaultAgent = AgentAuto })
	installed := map[string]bool{}
	d.daemon.lookPath = func(command string) (string, error) {
		if installed[command] {
			return "/bin/" + command, nil
		}
		return "", errors.New("not found")
	}
	if _, err := d.daemon.agentFor(""); err == nil || !strings.Contains(err.Error(), "no coding agent is installed") {
		t.Errorf("without any agent: %v", err)
	}
	codex, err := d.daemon.acp.matrix.Lookup("codex")
	if err != nil {
		t.Fatal(err)
	}
	installed[codex.Command] = true
	if caps, err := d.daemon.agentFor(""); err != nil || caps.ID != "codex" {
		t.Errorf("agentFor = %q, %v", caps.ID, err)
	}
	installed["opencode"] = true
	if caps, err := d.daemon.agentFor(""); err != nil || caps.ID != "opencode" {
		t.Errorf("agentFor = %q, %v", caps.ID, err)
	}
	if _, err := d.daemon.agentFor("claude"); err == nil || !strings.Contains(err.Error(), "is not installed") {
		t.Errorf("a chosen agent that is missing: %v", err)
	}
}

func TestSessionCreateRequiresAnInstalledAgent(t *testing.T) {
	started := startTestDaemon(t, nil)
	started.daemon.lookPath = acpLookPath()

	_, err := started.client.Call(testContext(t), client.MethodSessionCreate, map[string]string{
		"projectId": "proj-x", "title": "Missing", "agent": "claude",
	})
	if rpcCode(err) != codeInvalidParams {
		t.Fatalf("session.create with an uninstalled agent error = %v, want invalid params", err)
	}
	for _, want := range []string{"Claude Code is not installed", "claude-agent-acp", "claude-code-acp", "npm install -g @agentclientprotocol/claude-agent-acp"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("session.create missing-agent error = %v, want it to mention %q", err, want)
		}
	}
	if _, err := started.client.Call(testContext(t), client.MethodSessionCreate, map[string]string{
		"projectId": "proj-x", "title": "Unknown", "agent": "nobody",
	}); rpcCode(err) != codeInvalidParams {
		t.Fatalf("session.create with an unknown agent error = %v, want invalid params", err)
	}

	for _, command := range []string{"claude-agent-acp", "claude-code-acp"} {
		t.Run(command, func(t *testing.T) {
			installed := startTestDaemon(t, nil)
			installed.daemon.lookPath = acpLookPath(command)
			var session client.Session
			call(t, installed, client.MethodSessionCreate, map[string]string{
				"projectId": "proj-x", "title": "Installed", "agent": "claude",
			}, &session)
			if session.Agent != "claude" {
				t.Fatalf("session.Agent = %q, want claude", session.Agent)
			}
			caps, err := installed.daemon.agentFor("claude")
			if err != nil {
				t.Fatalf("agentFor(claude) error = %v", err)
			}
			if caps.Command != command {
				t.Fatalf("agentFor(claude).Command = %q, want the installed command %q", caps.Command, command)
			}
		})
	}
}

func TestAutoAgentAcceptsLegacyCommands(t *testing.T) {
	d := startTestDaemon(t, func(cfg *Config) { cfg.DefaultAgent = AgentAuto })
	d.daemon.lookPath = acpLookPath("claude-code-acp")
	caps, err := d.daemon.agentFor("")
	if err != nil {
		t.Fatalf("agentFor(default) error = %v", err)
	}
	if caps.ID != "claude" || caps.Command != "claude-code-acp" {
		t.Fatalf("agentFor(default) = %+v, want legacy claude-code-acp", caps)
	}
	chosen, err := d.daemon.firstInstalledAgent()
	if err != nil || chosen != "claude" {
		t.Fatalf("firstInstalledAgent() = %q, %v, want claude", chosen, err)
	}
}

func TestTwoFoldersOfTheSameNameAreTwoProjects(t *testing.T) {
	d := startAgentDaemon(t)
	other := projectFolder(t, "garden")
	var second, again engine.Project
	d.call(client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": other}, &second)
	if second.ID == d.project.ID || second.RootPath != other {
		t.Errorf("second project = %+v, first = %+v", second, d.project)
	}
	d.call(client.MethodProjectRegister, map[string]string{"name": "garden", "rootPath": d.root}, &again)
	if again.ID != d.project.ID {
		t.Errorf("registering a folder again made project %s, want %s", again.ID, d.project.ID)
	}
	var projects []engine.Project
	d.call(client.MethodProjectList, nil, &projects)
	if len(projects) != 2 {
		t.Errorf("projects = %+v", projects)
	}
}
