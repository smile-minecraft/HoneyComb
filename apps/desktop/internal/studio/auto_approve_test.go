package studio

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// autoApproveQuestion is a permission request that offers refusals, a lasting
// allow and a single allow, which is the one Auto-approve is to choose.
func autoApproveQuestion() daemonlink.PermissionPrompt {
	return daemonlink.PermissionPrompt{
		ID: "p1", Title: "Run a command", Detail: "go test ./...",
		Choices: []daemonlink.PermissionChoice{
			{ID: "no", Name: "Reject", Kind: "reject_once"},
			{ID: "always", Name: "Allow always", Kind: "allow_always"},
			{ID: "once", Name: "Allow once", Kind: "allow_once"},
		},
	}
}

// answeredPermissions is every permission request the agent was answered.
func answeredPermissions(stub *agentStub) []string {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	var out []string
	for _, call := range stub.calls {
		if strings.HasPrefix(call, "permission ") {
			out = append(out, call)
		}
	}
	return out
}

// TestAutoApproveSwitchStartsOffAndSwitches pins that the switch of a
// conversation is off until the person turns it on, that it reads which way it
// is set, and that it says what turning it on does.
func TestAutoApproveSwitchStartsOffAndSwitches(t *testing.T) {
	stub := &agentStub{}
	stub.set(daemonlink.SessionRun{AgentName: "OpenCode", Status: daemonlink.RunIdle})
	model, tt, session := openAgentWindow(t, stub)

	before := theSwitch(t, tt, "Auto-approve")
	if before.Checked {
		t.Fatal("Auto-approve reads on before anyone turned it on")
	}
	if before.Description != "Auto-approve permissions" {
		t.Errorf("the switch explains itself as %q, want the tooltip of Auto-approve", before.Description)
	}
	if model.autoApproveOn(session) {
		t.Error("the conversation has Auto-approve on by default")
	}

	press(t, tt, "Auto-approve")
	if after := theSwitch(t, tt, "Auto-approve"); !after.Checked {
		t.Error("the switch still reads off after it was turned on")
	}
	if !model.autoApproveOn(session) {
		t.Error("the conversation was not switched on")
	}

	press(t, tt, "Auto-approve")
	if after := theSwitch(t, tt, "Auto-approve"); after.Checked {
		t.Error("the switch still reads on after it was turned off")
	}
	if model.autoApproveOn(session) {
		t.Error("the conversation was not switched off")
	}
}

// TestAutoApproveAnswersARequestThatArrives pins that a request an agent asks
// while the switch is on is answered for the person, with the allow option.
func TestAutoApproveAnswersARequestThatArrives(t *testing.T) {
	stub := &agentStub{}
	stub.set(daemonlink.SessionRun{AgentName: "OpenCode", Status: daemonlink.RunIdle})
	model, tt, session := openAgentWindow(t, stub)

	press(t, tt, "Auto-approve")
	if !model.autoApproveOn(session) {
		t.Fatal("the conversation was not switched on")
	}

	// The agent stops and asks.
	stub.set(daemonlink.SessionRun{
		AgentName: "OpenCode", Status: daemonlink.RunAwaitingPermission,
		Permissions: []daemonlink.PermissionPrompt{autoApproveQuestion()},
	})
	model.loadSessionRun()
	waitUntil(t, tt, 5*time.Second, func() bool {
		return slices.Contains(answeredPermissions(stub), "permission p1 once")
	}, "the request is answered with the allow option")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.run.run.Permissions) == 0 }, "the question is gone")
	if answers := answeredPermissions(stub); len(answers) != 1 {
		t.Errorf("the request was answered %d times, want once: %v", len(answers), answers)
	}
	if notice := model.autoApproveNotice(session); notice != "" {
		t.Errorf("Auto-approve answered the request and still says %q", notice)
	}
}

// TestAutoApproveAnswersARequestAlreadyWaiting pins that a request that holds
// the turn up is answered the moment the switch is turned on, which is what
// unblocks the conversation.
func TestAutoApproveAnswersARequestAlreadyWaiting(t *testing.T) {
	stub := &agentStub{}
	stub.set(daemonlink.SessionRun{
		AgentName: "OpenCode", Status: daemonlink.RunAwaitingPermission,
		Permissions: []daemonlink.PermissionPrompt{autoApproveQuestion()},
	})
	model, tt, session := openAgentWindow(t, stub)

	// Off: the question waits for the person, with its own answers.
	if got := answeredPermissions(stub); len(got) != 0 {
		t.Fatalf("the request was answered with the switch off: %v", got)
	}
	for _, want := range []string{"Run a command", "go test ./...", "Allow once", "Reject"} {
		if !tt.HasText(want) {
			t.Errorf("the waiting question misses %q: %q", want, tt.Texts())
		}
	}

	press(t, tt, "Auto-approve")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return slices.Contains(answeredPermissions(stub), "permission p1 once")
	}, "switching Auto-approve on answers the waiting request")
	waitUntil(t, tt, 5*time.Second, func() bool { return len(model.run.run.Permissions) == 0 }, "the question is gone")
	if answers := answeredPermissions(stub); len(answers) != 1 {
		t.Errorf("the waiting request was answered %d times, want once: %v", len(answers), answers)
	}
	if model.autoApproveOn(session) != true {
		t.Error("the conversation is not switched on")
	}
}

// TestAutoApproveLeavesARequestWithNoAllowOptionToThePerson pins that a request
// that offers nothing but a refusal is not answered with a refusal of the
// window's own, and that the window says why it answered nothing.
func TestAutoApproveLeavesARequestWithNoAllowOptionToThePerson(t *testing.T) {
	stub := &agentStub{}
	stub.set(daemonlink.SessionRun{
		AgentName: "OpenCode", Status: daemonlink.RunAwaitingPermission,
		Permissions: []daemonlink.PermissionPrompt{{
			ID: "p1", Title: "Run a command",
			Choices: []daemonlink.PermissionChoice{{ID: "no", Name: "Reject", Kind: "reject_once"}},
		}},
	})
	model, tt, session := openAgentWindow(t, stub)

	press(t, tt, "Auto-approve")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.autoApproveNotice(session), "no allow option")
	}, "the switch says why nothing was answered")
	if got := answeredPermissions(stub); len(got) != 0 {
		t.Errorf("a request with no allow option was answered: %v", got)
	}
	if !tt.HasText("Reject") {
		t.Errorf("the question left to the person is gone: %q", tt.Texts())
	}
}

// TestAutoApproveSaysWhyItCouldNotAnswer pins that an answer that did not go
// through says so, and that the question keeps its buttons for the person.
func TestAutoApproveSaysWhyItCouldNotAnswer(t *testing.T) {
	stub := &agentStub{refuse: "the agent is not waiting for this answer"}
	stub.set(daemonlink.SessionRun{
		AgentName: "OpenCode", Status: daemonlink.RunAwaitingPermission,
		Permissions: []daemonlink.PermissionPrompt{autoApproveQuestion()},
	})
	model, tt, session := openAgentWindow(t, stub)

	press(t, tt, "Auto-approve")
	waitUntil(t, tt, 5*time.Second, func() bool {
		return strings.Contains(model.autoApproveNotice(session), "not waiting for this answer")
	}, "the refusal is on screen")
	if got := model.autoApproveNotice(session); !strings.Contains(got, "Auto-approve could not answer") {
		t.Errorf("the notice reads %q, want what Auto-approve could not do", got)
	}
	if !tt.HasText("Allow once") || !tt.HasText("Reject") {
		t.Errorf("the question took its buttons away: %q", tt.Texts())
	}
}

// TestAutoApproveNeedsTheDaemon pins that a window whose background service is
// not running leaves the switch off and says why, instead of moving and
// answering nothing.
func TestAutoApproveNeedsTheDaemon(t *testing.T) {
	model, _ := newTestWindow(t)
	// A live window whose daemon is gone: no link, but the conversation it
	// writes into is still on screen.
	model.mode = ModeLive
	session, ok := model.autoApproveConversation()
	if !ok {
		t.Fatal("the window shows no conversation to switch for")
	}
	model.toggleAutoApprove()
	if model.autoApproveOn(session) {
		t.Error("Auto-approve turned on with no background service to answer the requests")
	}
	if got := model.autoApproveNotice(session); !strings.Contains(got, "background service is not running") {
		t.Errorf("the window says %q, want why the switch stayed off", got)
	}
}

// TestAutoApproveIsInheritedByTheSessionOfANewConversation pins that the switch
// a person sets for a conversation that has no session yet is handed to the
// session made from it, and to that session alone.
func TestAutoApproveIsInheritedByTheSessionOfANewConversation(t *testing.T) {
	stub := &agentStub{}
	stub.set(daemonlink.SessionRun{AgentName: "OpenCode", Status: daemonlink.RunIdle})
	model, _, session := openAgentWindow(t, stub)

	// The switch of a new conversation, which has no session yet.
	model.setAutoApprove("", true)
	if !model.autoApproveOn("") {
		t.Fatal("the new conversation was not switched on")
	}

	// The session the daemon already had keeps what it had.
	model.inheritAutoApprove(session)
	if model.autoApproveOn(session) {
		t.Error("a session the daemon already had took the switch of a new conversation")
	}
	if !model.autoApproveOn("") {
		t.Error("the new conversation lost its switch")
	}

	// The session made from that conversation takes the switch, and the next
	// new conversation starts off again.
	model.inheritAutoApprove("made-from-it")
	if !model.autoApproveOn("made-from-it") {
		t.Error("the session made from the conversation did not inherit the switch")
	}
	if model.autoApproveOn("") {
		t.Error("the next new conversation inherited the switch too")
	}
	model.inheritAutoApprove("made-later")
	if model.autoApproveOn("made-later") {
		t.Error("a later conversation inherited a switch that was handed over already")
	}
}

// TestAutoApproveChoosesTheAllowOption pins which choice of a request
// Auto-approve answers with: a lasting allow when that is all there is, a
// single allow before it, anything that refuses nothing, and nothing at all
// when every choice refuses.
func TestAutoApproveChoosesTheAllowOption(t *testing.T) {
	no := daemonlink.PermissionChoice{ID: "no", Name: "Reject", Kind: "reject_once"}
	always := daemonlink.PermissionChoice{ID: "always", Name: "Allow always", Kind: "allow_always"}
	once := daemonlink.PermissionChoice{ID: "once", Name: "Allow once", Kind: "allow_once"}
	other := daemonlink.PermissionChoice{ID: "note", Name: "Answer with a note", Kind: "custom"}
	for _, tc := range []struct {
		name    string
		choices []daemonlink.PermissionChoice
		want    string
		ok      bool
	}{
		{"a single allow before a lasting one", []daemonlink.PermissionChoice{no, always, once}, "once", true},
		{"a lasting allow alone", []daemonlink.PermissionChoice{no, always}, "always", true},
		{"what refuses nothing", []daemonlink.PermissionChoice{no, other}, "note", true},
		{"nothing but refusals", []daemonlink.PermissionChoice{no}, "", false},
		{"no choices at all", nil, "", false},
	} {
		got, ok := autoApproveChoice(tc.choices)
		if ok != tc.ok || got.ID != tc.want {
			t.Errorf("%s: autoApproveChoice = %q, %v, want %q, %v", tc.name, got.ID, ok, tc.want, tc.ok)
		}
	}
}
