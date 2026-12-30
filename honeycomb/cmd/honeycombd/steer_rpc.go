package main

// The control plane of runtime steering. A person who writes into a
// conversation while it works reaches the agent through session.steer, and a
// parent agent that adds to a task it handed out reaches it through
// dispatch.steer, which is the door behind steer_task in honeycomb-dispatch.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// methodDispatchSteer is the dispatch method a parent agent adds to a task it
// handed out with. It is the door behind the steer_task tool of the dispatch
// server, so a Lead agent corrects a running WorkBee without stopping the turn
// that is on its way.
const methodDispatchSteer = "dispatch.steer"

// registerSteerMethods installs session.steer on the trusted local socket and on
// the listener of paired devices. A person who is away from the computer writes
// into a conversation that works exactly as at the desk: the message is the
// plain text of that user, and the remote gateway holds the call to the same
// rules it holds session.send to.
func (d *Daemon) registerSteerMethods() error {
	for _, register := range []func(string, gateway.RPCHandlerFunc) error{
		d.local.RegisterMethod, d.remote.RegisterMethod,
	} {
		if err := register(client.MethodSessionSteer, d.handleSessionSteer); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	return nil
}

// handleSessionSteer answers session.steer: one message the user wrote into a
// conversation while it works.
//
// The message is stored in the transcript like every other message of the user,
// so the shell that sent it, the desktop and the phone all read the same
// conversation, and it is handed to the agent through the steering door of the
// session. That door decides how the message arrives and the answer says which
// of the three it was: into the turn that runs now when the agent takes a
// runtime steering message and the turn is not touched, at the front of what
// waits after the running turn was cut short in a controlled way when it does
// not, or queued like any other message when nothing runs. Nothing that was
// already waiting is lost in any of them.
func (d *Daemon) handleSessionSteer(ctx context.Context, params json.RawMessage) (any, error) {
	var req protocol.SteerRequest
	if err := decodeParams(params, &req); err != nil {
		return nil, err
	}
	req = req.Normalize()
	if err := req.Validate(); err != nil {
		return nil, invalidParams("%v", err)
	}
	if d.agents == nil {
		return nil, refused(errors.New("this daemon runs without coding agents"))
	}
	if _, ok := d.sessions.Find(req.SessionID); !ok {
		return nil, notFound("session %q does not exist", req.SessionID)
	}
	if err := d.checkAccountOfSession(req.SessionID); err != nil {
		return nil, err
	}
	if err := d.steerRunIsLive(req); err != nil {
		return nil, err
	}
	// The message is stored before it is steered, so the turn the agent goes on
	// with finds the words of the user in the transcript it hands over, and the
	// id of the stored message is the prompt id of the delivery.
	message, err := d.storeMessage(client.SessionSend{
		SessionID: req.SessionID, Role: client.SessionRoleUser, Text: req.Text,
	})
	if err != nil {
		if errors.Is(err, errSessionNotFound) {
			return nil, notFound("session %q does not exist", req.SessionID)
		}
		return nil, invalidParams("%v", err)
	}
	d.publish(eventSessionMessage, message)
	d.askHexMap(d.sessionProject(message.SessionID))

	actor, ok := gateway.ActorFromContext(ctx)
	if !ok {
		actor = orchestrator.DefaultRouterActor
	}
	result, err := d.agents.Steer(agentsession.WithPromptID(ctx, message.ID), req.SessionID, orchestrator.SessionMessage{
		SessionID: req.SessionID,
		ProjectID: d.sessionProject(req.SessionID),
		Actor:     actor,
		Text:      message.Text,
	})
	if err != nil {
		return nil, steerError(err)
	}
	if err := result.Validate(); err != nil {
		return nil, internalError(err)
	}
	return result, nil
}

// steerRunIsLive refuses a steering call that pins a run which is not the turn
// that runs now. The daemon mints the id of a run itself, so a caller that names
// one means that run and nothing else: delivering its words to a later turn
// would be worse than an answer that nothing was steered. A run that is not
// observable yet is left to the session, which steers whatever runs and reports
// the run it reached in its answer.
func (d *Daemon) steerRunIsLive(req protocol.SteerRequest) error {
	if req.RunID == "" {
		return nil
	}
	state, err := d.agents.State(req.SessionID)
	if err != nil || state.Turn == nil || state.Turn.ID == "" {
		return nil
	}
	if state.Turn.ID == req.RunID {
		return nil
	}
	return refused(fmt.Errorf("run %q is not the turn that runs now in session %s", req.RunID, req.SessionID))
}

// steerError words why a steering message did not reach the agent of a session.
func steerError(err error) error {
	switch {
	case errors.Is(err, agentsession.ErrClosed):
		return refused(errors.New("this conversation has ended, so it takes no message"))
	case errors.Is(err, agentsession.ErrUnknownSession):
		return refused(errors.New("the agent of this conversation is being stopped; try again in a moment"))
	}
	return agentError(err)
}

// handleDispatchSteer answers dispatch.steer: one more word of a parent agent to
// a task it handed out, without waiting for the turn that runs to finish and
// without throwing it away. The answer is the task as it stands, with the way
// the message arrived written into it: the turn took it (in_flight), the turn
// was cut short in a controlled way and goes on with it
// (interrupt_and_resume), or the agent was resting and the message waits its
// turn (queued).
func (d *Daemon) handleDispatchSteer(ctx context.Context, params json.RawMessage) (any, error) {
	p, parent, err := d.dispatchCall(params)
	if err != nil {
		return nil, err
	}
	session, err := d.ownTask(parent, p.TaskID)
	if err != nil {
		return nil, err
	}
	if err := checkTaskText(p.Text); err != nil {
		return nil, err
	}
	d.dispatch.mu.Lock()
	if d.stopping(parent.Session.ID) {
		d.dispatch.mu.Unlock()
		return nil, refused(errParentStopped)
	}
	state, err := d.agents.State(session.ID)
	if err != nil {
		d.dispatch.mu.Unlock()
		return nil, d.taskError(session.ID, err)
	}
	if state.UsersTurn {
		// The user has the word in this conversation: a parent agent does not
		// overwrite what the user asked for while they work in it.
		d.dispatch.mu.Unlock()
		return nil, refused(errors.New("the user works with this agent now; wait until it rests"))
	}
	if !state.Status.Busy() {
		// A task that rests takes the message the way dispatch.send hands it
		// over, so a task that works already keeps its place in the wave.
		if err := d.swarmRoom(parent.Session.ID, session.Agent); err != nil {
			d.dispatch.mu.Unlock()
			return nil, err
		}
	}
	d.dispatch.mu.Unlock()
	result, err := d.steerTask(ctx, parent, session.ID, p.Text)
	if err != nil {
		return nil, err
	}
	task, err := d.taskNow(session.ID)
	if err != nil {
		return nil, err
	}
	task.SteerMode = string(result.Mode)
	task.Note = steerNote(result)
	return task, nil
}

// steerTask carries the message of a parent agent into one of its tasks through
// the steering door of a dispatched conversation, which leaves a turn the user
// took for themselves alone.
func (d *Daemon) steerTask(ctx context.Context, parent sessionRecord, taskID, text string) (protocol.SteerResult, error) {
	message, err := d.storeMessage(client.SessionSend{
		SessionID: taskID, Role: client.SessionRoleUser, Author: d.authorOf(parent.Session.ID), Text: text,
	})
	if err != nil {
		return protocol.SteerResult{}, d.taskError(taskID, err)
	}
	d.publish(eventSessionMessage, message)
	actor, ok := gateway.ActorFromContext(ctx)
	if !ok {
		actor = orchestrator.DefaultRouterActor
	}
	result, err := d.agents.SteerDispatched(agentsession.WithPromptID(ctx, message.ID), taskID, orchestrator.SessionMessage{
		SessionID: taskID,
		ProjectID: d.sessionProject(taskID),
		Actor:     actor,
		Text:      message.Text,
	})
	if err != nil {
		if errors.Is(err, agentsession.ErrUsersTurn) {
			return protocol.SteerResult{}, refused(errors.New("the user works with this agent now, so only the user steers it"))
		}
		return protocol.SteerResult{}, d.taskError(taskID, err)
	}
	if err := result.Validate(); err != nil {
		return protocol.SteerResult{}, internalError(err)
	}
	return result, nil
}

// steerNote words how a steering message arrived, for the agent that sent it.
func steerNote(result protocol.SteerResult) string {
	switch result.Mode {
	case protocol.SteerDeliveryInFlight:
		return "The agent took the message into the turn that runs now; the turn was not interrupted."
	case protocol.SteerDeliveryInterruptAndResume:
		return "The turn that ran was cut short in a controlled way and the agent goes on with this message in the same conversation."
	default:
		return "The agent was not in a turn, so the message waits its turn like any other message."
	}
}
