package main

import (
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// turnRunning waits until the agent of one conversation has a turn in its hands:
// its process is up and the prompt of the turn is on its way.
//
// A session reports itself busy from the moment a message is accepted, which is
// before the worker of the session picked that message up and opened the turn,
// so a message steered on that first report finds no turn and is only queued
// behind a turn that never started. The wait therefore looks for the status a
// turn itself reports, which the session reaches once the agent holds the turn.
func turnRunning(t *testing.T, d *agentDaemon, id string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if state, err := d.daemon.agents.State(id); err == nil && state.Status == agentsession.StatusRunning {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the agent of %s never started a turn", id)
}

// replyIs waits until the last answer of the agent of one conversation is the
// words it was asked for.
func replyIs(t *testing.T, d *agentDaemon, id, want string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	got := ""
	for time.Now().Before(deadline) {
		got = d.daemon.lastReply(id)
		if got == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the last answer of %s is %q, want %q", id, got, want)
}

// transcriptOf reads the conversation of one session.
func transcriptOf(t *testing.T, d *agentDaemon, id string) []client.SessionMessage {
	t.Helper()
	var messages []client.SessionMessage
	d.call(client.MethodSessionMessages, map[string]string{"sessionId": id}, &messages)
	return messages
}

// TestSteerCarriesTheMessageIntoTheTurnThatRuns pins session.steer on a
// conversation whose agent works: the message of the user is stored in the
// transcript like any other, the running turn is cut short in a controlled way
// because the agent takes no runtime steering message, and the conversation goes
// on with the new instruction instead of throwing it away.
func TestSteerCarriesTheMessageIntoTheTurnThatRuns(t *testing.T) {
	d := startAgentDaemon(t)
	session := d.open("Prune the roses")
	d.send(session.ID, "still")
	turnRunning(t, d, session.ID)

	// A turn that has not published a step of its work yet names no run, so the
	// caller pins the one the daemon reports back.
	runID := "the-turn-that-runs"
	var state agentsession.State
	d.call(client.MethodSessionState, map[string]string{"sessionId": session.ID}, &state)
	if state.Turn != nil && state.Turn.ID != "" {
		runID = state.Turn.ID
	}
	var result protocol.SteerResult
	d.call(client.MethodSessionSteer, protocol.SteerRequest{
		SessionID: session.ID, RunID: runID, Text: "say Steered.", Mode: protocol.SteerDeliveryInFlight,
	}, &result)
	if !result.Accepted || !result.Interrupted || result.Mode != protocol.SteerDeliveryInterruptAndResume {
		t.Fatalf("steer = %+v, want the running turn cut short in a controlled way", result)
	}
	if result.RunID == "" {
		t.Error("steer reported no run, want the turn the message reached")
	}
	replyIs(t, d, session.ID, "Steered.")

	messages := transcriptOf(t, d, session.ID)
	found := false
	for _, message := range messages {
		if message.Role == client.SessionRoleUser && message.Text == "say Steered." {
			found = true
		}
	}
	if !found {
		t.Errorf("transcript = %+v, want the steering message of the user in it", messages)
	}
}

// TestSteerOnARestingConversationQueuesTheMessage pins the other half of the
// door: a message written into a conversation where nothing runs waits its turn
// and opens the next turn like any other message of the user.
func TestSteerOnARestingConversationQueuesTheMessage(t *testing.T) {
	d := startAgentDaemon(t)
	session := d.open("Water the roses")
	var result protocol.SteerResult
	d.call(client.MethodSessionSteer, protocol.SteerRequest{
		SessionID: session.ID, Text: "say Watered.", Mode: protocol.SteerDeliveryQueued,
	}, &result)
	if !result.Accepted || result.Mode != protocol.SteerDeliveryQueued || result.Interrupted {
		t.Fatalf("steer = %+v, want an ordinary queued delivery", result)
	}
	replyIs(t, d, session.ID, "Watered.")
}

// TestSteerRefusesAConversationThisComputerDoesNotKnow proves the door is not a
// way to write into a conversation that does not exist: the daemon answers that
// there is no such session instead of starting one.
func TestSteerRefusesAConversationThisComputerDoesNotKnow(t *testing.T) {
	d := startAgentDaemon(t)
	err := d.try(client.MethodSessionSteer, protocol.SteerRequest{
		SessionID: "session-404", Text: "say Nothing.", Mode: protocol.SteerDeliveryQueued,
	}, nil)
	if err == nil || rpcCode(err) != codeNotFound || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("steer into a session that is not there = %v, want it not found", err)
	}
}

// TestTheLeadSteersARunningTaskThroughTheDispatchServer drives the whole path a
// Lead agent takes: the steer_task tool of honeycomb-dispatch carries the
// instruction into the turn that runs, the task goes on with it, and the answer
// says how the message arrived.
func TestTheLeadSteersARunningTaskThroughTheDispatchServer(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	child := parent.start("still")
	turnRunning(t, d, child.TaskID)

	tool, ok := dispatchToolsOf(d, parent)["steer_task"]
	if !ok {
		t.Fatal("the dispatch server hands out no steer_task tool")
	}
	facts := toolFacts(t, tool, map[string]any{"task_id": child.TaskID, "message": "say Steered."})
	if !strings.Contains(facts, "interrupt_and_resume") {
		t.Errorf("steer_task answered %q, want the way the message arrived in it", facts)
	}
	if done := parent.get(child.TaskID, 20); done.Status != taskDone || done.Result != "Steered." {
		t.Fatalf("task after the steering message = %+v, want it done with the new instruction", done)
	}
}

// TestATaskOfAnotherParentIsNotSteered proves the steering door of dispatch
// holds the same rule as every other door of a task: a caller reaches the tasks
// of its own conversation alone.
func TestATaskOfAnotherParentIsNotSteered(t *testing.T) {
	d := startAgentDaemon(t)
	parent := d.callerOf(d.open("Plan the garden"))
	stranger := d.callerOf(d.open("Plan the shed"))
	child := parent.start("still")
	turnRunning(t, d, child.TaskID)

	err := stranger.try(methodDispatchSteer, dispatchParams{TaskID: child.TaskID, Text: "say Mine."}, nil)
	if err == nil || rpcCode(err) != codeNotFound {
		t.Fatalf("steer of a task of another conversation = %v, want it not found", err)
	}
	parent.task(methodDispatchStop, dispatchParams{TaskID: child.TaskID})
}
