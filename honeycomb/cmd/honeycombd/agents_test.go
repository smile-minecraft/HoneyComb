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
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworkspace"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

func TestMain(m *testing.M) {
	agenttest.RunIfAgent()
	os.Exit(m.Run())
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

func gitProject(t *testing.T, name string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "roses.txt"), []byte("red\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "--quiet"}, {"add", "-A"},
		{"-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "first"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return root
}

func startAgentDaemon(t *testing.T) *agentDaemon {
	t.Helper()
	d := &agentDaemon{t: t, testDaemon: startTestDaemon(t, useTestAgent(t))}
	declareTestAgent(t, d.daemon)
	d.root = gitProject(t, "garden")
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
	raw, err := d.client.Call(testContext(d.t), method, params)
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

// TestAMessageBecomesAnApprovedChange is the main line of the product: a user
// writes to a session, a real agent process edits, and the project changes when
// the user approves and not before.
func TestAMessageBecomesAnApprovedChange(t *testing.T) {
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
	if raw, _ := os.ReadFile(roses); string(raw) != "red\n" {
		t.Fatalf("the project changed without an approval: %q", raw)
	}
	var changes client.SessionChanges
	d.call(client.MethodSessionChanges, map[string]string{"sessionId": session.ID}, &changes)
	if len(changes.Files) != 1 || changes.Files[0] != (client.SessionFileChange{Path: "roses.txt", Status: "modified", Additions: 1, Deletions: 1}) ||
		!strings.Contains(changes.Diff, "+white") {
		t.Fatalf("changes = %+v", changes)
	}

	err := d.try(client.MethodSessionChangesApply, map[string]string{"sessionId": session.ID, "digest": "old"}, nil)
	if err == nil || !strings.Contains(err.Error(), "different from the ones that were reviewed") {
		t.Errorf("approving something else = %v", err)
	}
	d.call(client.MethodSessionChangesApply, map[string]string{"sessionId": session.ID, "digest": changes.Digest}, nil)
	if raw, _ := os.ReadFile(roses); string(raw) != "white\n" {
		t.Errorf("project after the approval = %q", raw)
	}

	topics := map[string]int{}
	events, err := d.daemon.events.ListAfter(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		topics[event.Type]++
	}
	for _, topic := range []string{"session.updated", "session.changes", "session.message"} {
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

func TestSteeringAnAgentStaysOnTheLocalSocket(t *testing.T) {
	d := startAgentDaemon(t)
	for _, method := range []string{
		client.MethodSessionCancel, client.MethodSessionPermissionRespond,
		client.MethodSessionChangesApply, client.MethodSessionChangesDiscard,
	} {
		if err := d.daemon.local.RegisterMethod(method, d.daemon.handleHealth); err == nil {
			t.Errorf("%s is missing on the local socket", method)
		}
		if err := d.daemon.remote.RegisterMethod(method, d.daemon.handleHealth); err != nil {
			t.Errorf("%s is served to paired devices", method)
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

func TestTwoFoldersOfTheSameNameAreTwoProjects(t *testing.T) {
	d := startAgentDaemon(t)
	other := gitProject(t, "garden")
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

// TestRefusalsKeepTheirReason pins that a refusal the user can act on reaches
// them as one, not as an internal error.
func TestRefusalsKeepTheirReason(t *testing.T) {
	for _, reason := range []error{
		sessionworkspace.ErrStale,
		sessionworkspace.ErrConflict,
		sessionworkspace.ErrNoChanges,
		sessionworkspace.ErrNotFound,
		sessionworkspace.ErrNestedRepository,
		sessionworkspace.ErrOutsideCheckout,
		sessionworkspace.ErrGitMissing,
		sessionworkspace.ErrNotRepository,
		sessionworkspace.ErrNoCommits,
	} {
		err := fmt.Errorf("%w: docs/guide.md", reason)
		var answer *gateway.RPCError
		if !errors.As(agentError(err), &answer) || answer.Code != codeRefused || answer.Message != err.Error() {
			t.Errorf("agentError(%v) = %v, want a refusal with its reason", err, agentError(err))
		}
	}
}
