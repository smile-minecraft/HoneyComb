package genui

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ErrActionDenied reports an approval decision the host refused. The message of
// the acknowledgement travels with the error, so the view can show why.
var ErrActionDenied = errors.New("genui: the host refused the action")

// DefaultActor is the actor the phone reports when the caller names none.
const DefaultActor = "mobile-companion"

// scopeOf returns the optimistic lock scope of a gesture.
func scopeOf(kind ActionKind, nodeID, approvalID string) string {
	switch kind {
	case ActionDecide:
		return approvalScope + approvalID
	case ActionSubmit:
		return formScope + nodeID
	default:
		return clickScope + nodeID
	}
}

// newRequestID returns a fresh idempotency key. The key stays the same while an
// action is resent, so the host resolves it at most once.
func newRequestID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("genui: request id: %w", err)
	}
	return "mob_" + hex.EncodeToString(buf[:]), nil
}

// Prepare raises one action on an artifact. It checks the gesture against the
// node, takes the optimistic lock of the control so a second tap can not send a
// duplicate, builds the protocol action event the host accepts, and keeps it in
// flight until the view settles it with Complete or Fail.
func (s *Store) Prepare(req ActionRequest, now time.Time) (protocol.UIActionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.decisions.invalidate()
	state, ok := s.artifacts[req.ArtifactID]
	if !ok {
		return protocol.UIActionEvent{}, fmt.Errorf("%w: %s", ErrUnknownArtifact, req.ArtifactID)
	}
	node, ok := protocol.FindUINode(&state.artifact.Tree, req.NodeID)
	if !ok {
		return protocol.UIActionEvent{}, fmt.Errorf("%w: %s", ErrUnknownNode, req.NodeID)
	}
	gesture, err := gestureOf(state, node, req)
	if err != nil {
		return protocol.UIActionEvent{}, err
	}
	if _, busy := state.pending[gesture.scope]; busy {
		return protocol.UIActionEvent{}, fmt.Errorf("%w: %s", ErrActionLocked, gesture.label())
	}
	if retry, ok := state.retries[gesture.scope]; ok && sameGesture(retry, gesture) {
		// The previous attempt never reached the host: resend it under the
		// same request id instead of asking the host to apply a second one.
		delete(state.retries, gesture.scope)
		state.pending[gesture.scope] = retry
		state.decide(retry)
		return retry.event, nil
	}
	requestID, err := newRequestID()
	if err != nil {
		return protocol.UIActionEvent{}, err
	}
	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = DefaultActor
	}
	event := protocol.UIActionEvent{
		RequestID:       requestID,
		ArtifactID:      state.artifact.ID,
		ArtifactVersion: state.artifact.Revision,
		NodeID:          node.ID,
		ActionID:        gesture.actionID,
		Target:          gesture.target,
		Values:          gesture.values,
		Actor:           actor,
		Timestamp:       now.UTC(),
	}
	if err := event.Validate(); err != nil {
		return protocol.UIActionEvent{}, fmt.Errorf("genui: action rejected: %w", err)
	}
	pending := &pendingAction{
		scope:      gesture.scope,
		artifactID: state.artifact.ID,
		event:      event,
		approvalID: gesture.approvalID,
		decision:   gesture.status,
	}
	state.pending[gesture.scope] = pending
	state.decide(pending)
	return event, nil
}

// gesture is one checked interaction: everything a protocol action event needs
// but the request id, the actor and the clock.
type gesture struct {
	scope      string
	actionID   string
	target     protocol.UIActionTarget
	values     map[string]string
	approvalID string
	status     protocol.ApprovalStatus
	kind       ActionKind
	nodeID     string
}

// label names the gesture in errors.
func (g gesture) label() string {
	return string(g.kind) + " on " + g.nodeID
}

// gestureOf checks a request against the node it addressed.
func gestureOf(state *artifactState, node *protocol.DeclarativeUINode, req ActionRequest) (gesture, error) {
	switch req.Kind {
	case ActionDecide:
		props, err := DecodeApproval(*node)
		if err != nil {
			return gesture{}, err
		}
		if node.Type != protocol.UINodeApproval {
			return gesture{}, fmt.Errorf("%w: node %q is a %s node, not an approval", ErrActionUnavailable, node.ID, node.Type)
		}
		status := req.Status
		switch status {
		case protocol.ApprovalStatusApproved, protocol.ApprovalStatusRejected:
		default:
			return gesture{}, fmt.Errorf("%w: %q is not a decision", ErrActionUnavailable, status)
		}
		approvalID := strings.TrimSpace(req.ApprovalID)
		if approvalID == "" {
			approvalID = props.ApprovalID
		}
		if approvalID != props.ApprovalID {
			return gesture{}, fmt.Errorf("%w: node %q carries approval %q", ErrActionUnavailable, node.ID, props.ApprovalID)
		}
		if props.Status != protocol.ApprovalStatusPending {
			return gesture{}, fmt.Errorf("%w: approval %q is %s", ErrActionUnavailable, approvalID, props.Status)
		}
		if _, busy := state.pending[approvalScope+approvalID]; busy {
			return gesture{}, fmt.Errorf("%w: approval %q", ErrActionLocked, approvalID)
		}
		if decided, ok := state.decisions[approvalID]; ok && decided == status {
			return gesture{}, fmt.Errorf("%w: approval %q is already %s", ErrActionUnavailable, approvalID, decided)
		}
		actionID := props.ApproveActionID
		decision := "approved"
		if status == protocol.ApprovalStatusRejected {
			actionID = props.RejectActionID
			decision = "rejected"
		}
		target, err := resolveAction(state.artifact, actionID)
		if err != nil {
			return gesture{}, err
		}
		return gesture{
			scope:      scopeOf(ActionDecide, node.ID, approvalID),
			actionID:   actionID,
			target:     target,
			values:     map[string]string{"approvalId": approvalID, "decision": decision},
			approvalID: approvalID,
			status:     status,
			kind:       ActionDecide,
			nodeID:     node.ID,
		}, nil
	case ActionSubmit:
		if node.Type != protocol.UINodeForm {
			return gesture{}, fmt.Errorf("%w: node %q is a %s node, not a form", ErrActionUnavailable, node.ID, node.Type)
		}
		props, err := DecodeForm(*node)
		if err != nil {
			return gesture{}, err
		}
		values, err := submitValues(*node, props, req.Values)
		if err != nil {
			return gesture{}, err
		}
		target, err := resolveAction(state.artifact, node.ActionID)
		if err != nil {
			return gesture{}, err
		}
		return gesture{
			scope:    scopeOf(ActionSubmit, node.ID, ""),
			actionID: node.ActionID,
			target:   target,
			values:   values,
			kind:     ActionSubmit,
			nodeID:   node.ID,
		}, nil
	default:
		if node.Type != protocol.UINodeButton {
			return gesture{}, fmt.Errorf("%w: node %q is a %s node, not a button", ErrActionUnavailable, node.ID, node.Type)
		}
		props, err := DecodeButton(*node)
		if err != nil {
			return gesture{}, err
		}
		if !props.Enabled {
			return gesture{}, fmt.Errorf("%w: button %q is disabled", ErrActionUnavailable, node.ID)
		}
		target, err := resolveAction(state.artifact, node.ActionID)
		if err != nil {
			return gesture{}, err
		}
		return gesture{
			scope:    scopeOf(ActionClick, node.ID, ""),
			actionID: node.ActionID,
			target:   target,
			kind:     ActionClick,
			nodeID:   node.ID,
		}, nil
	}
}

// resolveAction returns the target the host resolved for an action id. An id
// the host did not resolve can never be dispatched, so it is refused here
// rather than after the round trip.
func resolveAction(artifact protocol.UIArtifact, actionID string) (protocol.UIActionTarget, error) {
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return "", fmt.Errorf("%w: the node carries no action id", ErrActionUnavailable)
	}
	for _, resolved := range artifact.ResolvedActions {
		if resolved.ActionID == actionID {
			return resolved.Target, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrUnknownAction, actionID)
}

// submitValues checks the submitted values against the form fields: every
// required field must be answered, a number must parse, a select must pick one
// of its options, a checkbox must be true or false, and no unknown field may
// be sent.
func submitValues(node protocol.DeclarativeUINode, props FormProps, raw map[string]string) (map[string]string, error) {
	values := make(map[string]string, len(props.Fields))
	fields := make(map[string]Field, len(props.Fields))
	for _, field := range props.Fields {
		fields[field.Name] = field
	}
	for name := range raw {
		if _, ok := fields[name]; !ok {
			return nil, fmt.Errorf("%w: form %q has no field %q", ErrInvalidValues, node.ID, name)
		}
	}
	for _, field := range props.Fields {
		value, given := raw[field.Name]
		if !given {
			value = field.Value
		}
		value = strings.TrimSpace(value)
		if err := checkField(field, value); err != nil {
			return nil, err
		}
		if value == "" && !given {
			continue
		}
		values[field.Name] = value
	}
	if len(values) == 0 {
		return nil, nil
	}
	return values, nil
}

// checkField validates one submitted value against its field.
func checkField(field Field, value string) error {
	switch field.Kind {
	case FieldNumber:
		if value == "" {
			if field.Required {
				return fmt.Errorf("%w: %s must be filled in", ErrInvalidValues, field.Name)
			}
			return nil
		}
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return fmt.Errorf("%w: %s must be a number (got %q)", ErrInvalidValues, field.Name, value)
		}
	case FieldSelect:
		if value == "" {
			if field.Required {
				return fmt.Errorf("%w: %s must be chosen", ErrInvalidValues, field.Name)
			}
			return nil
		}
		for _, option := range field.Options {
			if option.Value == value {
				return nil
			}
		}
		return fmt.Errorf("%w: %s has no option %q", ErrInvalidValues, field.Name, value)
	case FieldCheckbox:
		switch value {
		case "", "false":
			if field.Required {
				return fmt.Errorf("%w: %s must be checked", ErrInvalidValues, field.Name)
			}
		case "true":
		default:
			return fmt.Errorf("%w: %s must be true or false (got %q)", ErrInvalidValues, field.Name, value)
		}
	default:
		if field.Required && value == "" {
			return fmt.Errorf("%w: %s must be filled in", ErrInvalidValues, field.Name)
		}
	}
	return nil
}

// sameGesture reports whether a resent request still asks for the same thing.
func sameGesture(pending *pendingAction, next gesture) bool {
	if pending.event.ActionID != next.actionID || pending.event.NodeID != next.nodeID {
		return false
	}
	if len(pending.event.Values) != len(next.values) {
		return false
	}
	for name, value := range next.values {
		if pending.event.Values[name] != value {
			return false
		}
	}
	return true
}

// Complete settles the in-flight action an acknowledgement answers. A refused
// or failed action rolls the optimistic decision back, so the card is decidable
// again, and returns an error the view shows.
func (s *Store) Complete(ack protocol.UIActionAck) error {
	if err := ack.Validate(); err != nil {
		return fmt.Errorf("genui: acknowledgement rejected: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.decisions.invalidate()
	state, pending, ok := s.findPending(ack.RequestID)
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownRequest, ack.RequestID)
	}
	delete(state.pending, pending.scope)
	delete(state.retries, pending.scope)
	switch ack.Status {
	case protocol.UIActionAckDelivered, protocol.UIActionAckQueued, protocol.UIActionAckAlreadyResolved:
		// The host applied the action; the decision the phone previewed stays
		// until the artifact revision confirms it.
		return nil
	default:
		state.rollback(pending)
		message := strings.TrimSpace(ack.Message)
		if message == "" {
			message = string(ack.Status)
		}
		return fmt.Errorf("%w: %s", ErrActionDenied, message)
	}
}

// Fail releases the optimistic lock of an action that never reached the host.
// A retryable failure keeps the request as a resend candidate, so the next tap
// reuses its request id and the host still applies the action at most once.
func (s *Store) Fail(requestID string, err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.decisions.invalidate()
	state, pending, ok := s.findPending(requestID)
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownRequest, requestID)
	}
	delete(state.pending, pending.scope)
	state.rollback(pending)
	if errors.Is(err, ErrRetryable) {
		state.retries[pending.scope] = pending
	}
	return nil
}

// findPending locates the artifact that holds one in-flight request.
func (s *Store) findPending(requestID string) (*artifactState, *pendingAction, bool) {
	for _, id := range s.order {
		state, ok := s.artifacts[id]
		if !ok {
			continue
		}
		for _, pending := range state.pending {
			if pending.event.RequestID == requestID {
				return state, pending, true
			}
		}
	}
	return nil, nil, false
}

// decide previews an approval decision on the card, optimistically, while the
// action is in flight.
func (a *artifactState) decide(pending *pendingAction) {
	if pending.approvalID == "" || pending.decision == "" {
		return
	}
	if a.decisions == nil {
		a.decisions = map[string]protocol.ApprovalStatus{}
	}
	a.decisions[pending.approvalID] = pending.decision
}

// rollback drops the optimistic preview of one action.
func (a *artifactState) rollback(pending *pendingAction) {
	if pending.approvalID == "" {
		return
	}
	delete(a.decisions, pending.approvalID)
}

// Pending counts the actions of one artifact that are still in flight.
func (s *Store) Pending(artifactID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.artifacts[artifactID]
	if !ok {
		return 0
	}
	return len(state.pending)
}

// PendingButton reports whether a tap on the button is already in flight.
func (s *Store) PendingButton(artifactID, nodeID string) bool {
	return s.locked(artifactID, scopeOf(ActionClick, nodeID, ""))
}

// PendingForm reports whether the form was already submitted.
func (s *Store) PendingForm(artifactID, nodeID string) bool {
	return s.locked(artifactID, scopeOf(ActionSubmit, nodeID, ""))
}

// PendingApproval reports whether a decision on the approval is in flight.
func (s *Store) PendingApproval(artifactID, approvalID string) bool {
	return s.locked(artifactID, scopeOf(ActionDecide, "", approvalID))
}

// locked reports whether one optimistic lock scope is held.
func (s *Store) locked(artifactID, scope string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.artifacts[artifactID]
	if !ok {
		return false
	}
	_, busy := state.pending[scope]
	return busy
}

// Decision returns the decision the phone previewed for an approval while its
// action is in flight.
func (s *Store) Decision(artifactID, approvalID string) (protocol.ApprovalStatus, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.artifacts[artifactID]
	if !ok {
		return "", false
	}
	status, ok := state.decisions[approvalID]
	return status, ok
}
