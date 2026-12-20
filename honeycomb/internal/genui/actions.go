package genui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Why the Host validates action ids itself: protocol.UIArtifact.Validate
// deliberately does not cross-check the action ids used in a tree against
// ResolvedActions, because that binding belongs to the Host. pkg/protocol also
// leaves ApprovalProps.Status to the host: a tree may carry any valid status,
// but only the HandleAction decision path may move an approval out of pending.
// This file is that Host half of the contract.

// treeActionKind names how a node exposes an action id.
type treeActionKind string

const (
	treeActionButton          treeActionKind = "button"
	treeActionForm            treeActionKind = "form"
	treeActionApprovalApprove treeActionKind = "approvalApprove"
	treeActionApprovalReject  treeActionKind = "approvalReject"
)

// treeActionRef is one action id a node exposes and the Host must find in
// ResolvedActions.
type treeActionRef struct {
	NodeID   string
	ActionID string
	Kind     treeActionKind
}

// uiNodeIDs returns every node id carried by the tree.
func uiNodeIDs(root protocol.DeclarativeUINode) map[string]bool {
	ids := make(map[string]bool)
	var walk func(node *protocol.DeclarativeUINode)
	walk = func(node *protocol.DeclarativeUINode) {
		ids[node.ID] = true
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	walk(&root)
	return ids
}

// decodeApprovalProps reads the typed approval props of a node. Absent props
// decode to the zero value.
func decodeApprovalProps(node *protocol.DeclarativeUINode) (protocol.ApprovalProps, error) {
	var props protocol.ApprovalProps
	trimmed := bytes.TrimSpace(node.Props)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return props, nil
	}
	if err := json.Unmarshal(trimmed, &props); err != nil {
		return props, fmt.Errorf("%w: approval node %q props do not match the approval contract: %w", ErrInvalidArtifact, node.ID, err)
	}
	return props, nil
}

// collectTreeActionRefs walks the tree in document order and lists every action
// id a node exposes: the actionId of a button or a form, and the
// approveActionId plus rejectActionId of an approval node.
func collectTreeActionRefs(root protocol.DeclarativeUINode) ([]treeActionRef, error) {
	var refs []treeActionRef
	var walk func(node *protocol.DeclarativeUINode) error
	walk = func(node *protocol.DeclarativeUINode) error {
		switch node.Type {
		case protocol.UINodeButton, protocol.UINodeForm:
			if id := strings.TrimSpace(node.ActionID); id != "" {
				kind := treeActionButton
				if node.Type == protocol.UINodeForm {
					kind = treeActionForm
				}
				refs = append(refs, treeActionRef{NodeID: node.ID, ActionID: id, Kind: kind})
			}
		case protocol.UINodeApproval:
			props, err := decodeApprovalProps(node)
			if err != nil {
				return err
			}
			approve := strings.TrimSpace(props.ApproveActionID)
			reject := strings.TrimSpace(props.RejectActionID)
			if approve != "" && approve == reject {
				return fmt.Errorf("%w: approval node %q uses action id %q for both approve and reject",
					ErrInvalidArtifact, node.ID, approve)
			}
			if approve != "" {
				refs = append(refs, treeActionRef{NodeID: node.ID, ActionID: approve, Kind: treeActionApprovalApprove})
			}
			if reject != "" {
				refs = append(refs, treeActionRef{NodeID: node.ID, ActionID: reject, Kind: treeActionApprovalReject})
			}
		}
		for i := range node.Children {
			if err := walk(&node.Children[i]); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(&root); err != nil {
		return nil, err
	}
	return refs, nil
}

// validateActionBindings enforces the Host half of the artifact contract: every
// action id a tree node exposes must be listed in ResolvedActions, and the two
// actions of an approval node must target approval_decision.
func validateActionBindings(artifact protocol.UIArtifact) error {
	resolved := make(map[string]protocol.UIResolvedAction, len(artifact.ResolvedActions))
	for _, action := range artifact.ResolvedActions {
		resolved[action.ActionID] = action
	}
	refs, err := collectTreeActionRefs(artifact.Tree)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		action, ok := resolved[ref.ActionID]
		if !ok {
			return fmt.Errorf("%w: node %q (%s) exposes actionId %q",
				ErrActionUnbound, ref.NodeID, ref.Kind, ref.ActionID)
		}
		isApprovalAction := ref.Kind == treeActionApprovalApprove || ref.Kind == treeActionApprovalReject
		if isApprovalAction && action.Target != protocol.UIActionTargetApprovalDecision {
			return fmt.Errorf("%w: approval node %q action %q targets %q, want %q",
				ErrActionTargetMismatch, ref.NodeID, ref.ActionID, action.Target, protocol.UIActionTargetApprovalDecision)
		}
		// An approval_decision action may only be exposed by an approval node:
		// a button or a form binding that target would let any piece of UI
		// answer an approval on the human's behalf.
		if !isApprovalAction && action.Target == protocol.UIActionTargetApprovalDecision {
			return fmt.Errorf("%w: node %q (%s) exposes actionId %q targeting %q; only an approval node may do that",
				ErrActionTargetMismatch, ref.NodeID, ref.Kind, ref.ActionID, protocol.UIActionTargetApprovalDecision)
		}
	}
	return nil
}

// validateApprovalStatuses rejects an agent-authored tree that changes an
// approval status. A node that already exists in the stored tree (same node id
// and approvalId) must keep its stored status, and any new approval node must
// be pending. Only HandleAction moves an approval out of pending.
//
// decided carries the approvalId of every approval the session already
// decided: a pending node that reuses one of them is refused even when its
// node id is new, so re-rendering a card can never reopen a settled approval.
func validateApprovalStatuses(next protocol.DeclarativeUINode, prev *protocol.DeclarativeUINode, decided map[string]bool) error {
	var walk func(node *protocol.DeclarativeUINode) error
	walk = func(node *protocol.DeclarativeUINode) error {
		if node.Type == protocol.UINodeApproval {
			props, err := decodeApprovalProps(node)
			if err != nil {
				return err
			}
			statusUnchanged := false
			if prev != nil {
				if prevNode, ok := protocol.FindUINode(prev, node.ID); ok && prevNode.Type == protocol.UINodeApproval {
					prevProps, prevErr := decodeApprovalProps(prevNode)
					if prevErr == nil && prevProps.ApprovalID == props.ApprovalID {
						statusUnchanged = props.Status == prevProps.Status
						if !statusUnchanged {
							return fmt.Errorf("%w: approval node %q would change status from %q to %q",
								ErrForgedApproval, node.ID, prevProps.Status, props.Status)
						}
					}
				}
			}
			if !statusUnchanged {
				if decided[props.ApprovalID] {
					return fmt.Errorf("%w: approval %q was already decided in this session, node %q cannot reopen it",
						ErrForgedApproval, props.ApprovalID, node.ID)
				}
				if props.Status != protocol.ApprovalStatusPending {
					return fmt.Errorf("%w: approval node %q must be rendered pending (got %q)",
						ErrForgedApproval, node.ID, props.Status)
				}
			}
		}
		for i := range node.Children {
			if err := walk(&node.Children[i]); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(&next)
}

// formIsSingleUse reports whether a form node is marked as a one-time control
// by its props. The convention is {"singleUse": true}; a single-use form may be
// submitted once and every later submission is answered with already_resolved.
func formIsSingleUse(node *protocol.DeclarativeUINode) bool {
	trimmed := bytes.TrimSpace(node.Props)
	if len(trimmed) == 0 {
		return false
	}
	var bag map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &bag); err != nil {
		return false
	}
	raw, ok := bag["singleUse"]
	if !ok {
		return false
	}
	var singleUse bool
	if err := json.Unmarshal(raw, &singleUse); err != nil {
		return false
	}
	return singleUse
}

// nodeActionClass describes what one action of one node means.
type nodeActionClass struct {
	// exposed reports whether the node carries the action id at all.
	exposed bool
	// decision reports that resolving the action decides the control, so a
	// second attempt at the same node is answered with already_resolved.
	decision bool
	// outcome is the approval status a delivered decision writes, empty for
	// controls that are not approvals.
	outcome protocol.ApprovalStatus
}

// classifyNodeAction decides whether node exposes actionID and what resolving
// it means. An action of a sibling node, of the ResolvedActions list only, or
// an empty action id on the node is reported as not exposed.
func classifyNodeAction(node *protocol.DeclarativeUINode, actionID string) (nodeActionClass, error) {
	switch node.Type {
	case protocol.UINodeButton:
		return nodeActionClass{exposed: node.ActionID != "" && node.ActionID == actionID}, nil
	case protocol.UINodeForm:
		if node.ActionID == "" || node.ActionID != actionID {
			return nodeActionClass{}, nil
		}
		return nodeActionClass{exposed: true, decision: formIsSingleUse(node)}, nil
	case protocol.UINodeApproval:
		props, err := decodeApprovalProps(node)
		if err != nil {
			return nodeActionClass{}, err
		}
		approve := strings.TrimSpace(props.ApproveActionID)
		reject := strings.TrimSpace(props.RejectActionID)
		if approve != "" && approve == reject && approve == actionID {
			return nodeActionClass{}, fmt.Errorf("%w: approval node %q uses action id %q for both approve and reject",
				ErrInvalidArtifact, node.ID, approve)
		}
		if approve != "" && approve == actionID {
			return nodeActionClass{exposed: true, decision: true, outcome: protocol.ApprovalStatusApproved}, nil
		}
		if reject != "" && reject == actionID {
			return nodeActionClass{exposed: true, decision: true, outcome: protocol.ApprovalStatusRejected}, nil
		}
		return nodeActionClass{}, nil
	default:
		return nodeActionClass{}, nil
	}
}

// writeApprovalStatus returns a copy of root whose approval node nodeID carries
// status. Every other prop of the node is preserved.
func writeApprovalStatus(root protocol.DeclarativeUINode, nodeID string, status protocol.ApprovalStatus) (protocol.DeclarativeUINode, error) {
	tree := root.Clone()
	node, ok := protocol.FindUINode(&tree, nodeID)
	if !ok {
		return tree, fmt.Errorf("%w: node %q is missing from the tree", ErrActionNodeMismatch, nodeID)
	}
	bag := make(map[string]json.RawMessage)
	if trimmed := bytes.TrimSpace(node.Props); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &bag); err != nil {
			return tree, fmt.Errorf("%w: approval node %q props do not match the approval contract: %w", ErrInvalidArtifact, nodeID, err)
		}
	}
	encoded, err := json.Marshal(string(status))
	if err != nil {
		return tree, fmt.Errorf("genui: encoding approval status: %w", err)
	}
	bag["status"] = encoded
	props, err := json.Marshal(bag)
	if err != nil {
		return tree, fmt.Errorf("genui: encoding approval props: %w", err)
	}
	node.Props = props
	return tree, nil
}

// routedEvent is one event queued for publication after a state change.
type routedEvent struct {
	kind    protocol.GenUIEventType
	payload any
}

// findResolvedAction returns the ResolvedAction named by actionID.
func findResolvedAction(artifact protocol.UIArtifact, actionID string) (protocol.UIResolvedAction, bool) {
	for _, action := range artifact.ResolvedActions {
		if action.ActionID == actionID {
			return action, true
		}
	}
	return protocol.UIResolvedAction{}, false
}

// HandleAction applies one user interaction to a stored artifact.
//
// actor is the identity the trusted transport layer authenticated. It is never
// taken from the event: the gateway must pass the actor of the verified
// connection or session, and whatever the event claims is overwritten with it
// before the event is validated, delivered or recorded. An empty actor is a
// caller bug and returns ErrActorRequired.
//
// Outcomes:
//
//   - An event that fails protocol.UIActionEvent.Validate, a values map larger
//     than MaxActionValuesBytes and an empty actor are caller bugs and return
//     an error.
//   - A requestId already recorded for the artifact's session replays the
//     recorded ack and routes nothing. The idempotency key is the pair
//     (sessionId, requestId): records live in the session document, so a
//     lookup never touches another session.
//   - An artifact that is no longer open answers status "error". A requestId
//     that was handled before the artifact closed still replays its ack.
//   - A node that vanished, an action id the node no longer exposes or a target
//     that disagrees with the ResolvedAction answers "denied": the client acted
//     on a stale or forged view and the host refuses it.
//   - A stale artifactVersion is tolerated only while the addressed node still
//     exposes the same action with the same target; otherwise it is denied. A
//     version ahead of the stored revision answers "error".
//   - A single-decision control (an approval node or a form carrying
//     {"singleUse": true}) answers "already_resolved" once its decision went
//     through, for every later action on that node. An approval is also
//     answered "already_resolved" when its approvalId was already decided in
//     the session, whatever node id the card is rendered under.
//   - Otherwise the action is handed to the ActionRouter. Before the router is
//     called the host persists an in-flight placeholder under the requestId; a
//     retry that meets the placeholder - in this process or after a restart -
//     replays its ack (status "queued") and never delivers the action twice. A
//     router error is settled as the final "error" ack of that requestId, so
//     the same requestId is never routed again and the client retries with a
//     new one.
//   - A delivered or queued decision of a single-decision control is recorded
//     as resolved, an approval additionally moves its props.status to approved
//     or rejected, bumps the revision and joins the session's decided
//     approvalIds, and genui.action.resolved is published.
//
// Every ack computed after the artifact was found is persisted with its
// requestId, so a retry - also across a restart - replays the first outcome.
func (r *Runtime) HandleAction(ctx context.Context, actor string, event protocol.UIActionEvent) (protocol.UIActionAck, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return protocol.UIActionAck{}, ErrActorRequired
	}
	if err := checkActionValues(event.Values); err != nil {
		return protocol.UIActionAck{}, err
	}
	// The trusted layer owns the actor; a client-claimed one never survives.
	event.Actor = actor
	if err := event.Validate(); err != nil {
		return protocol.UIActionAck{}, fmt.Errorf("genui: invalid action event: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.nowTime()
	if err := r.sweepLoadedLocked(ctx, now); err != nil {
		return protocol.UIActionAck{}, err
	}

	entry, st, err := r.locateArtifactLocked(ctx, event.ArtifactID)
	if err != nil {
		if !errors.Is(err, ErrArtifactNotFound) {
			return protocol.UIActionAck{}, err
		}
		// The artifact was closed (or never existed). A requestId that was
		// already handled still replays its ack, so a late duplicate never
		// looks like a fresh failure.
		if ack, ok, replayErr := r.replayClosedRequestLocked(ctx, event.RequestID, now); replayErr != nil {
			return protocol.UIActionAck{}, replayErr
		} else if ok {
			return ack, nil
		}
		return protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckError,
			Message:   fmt.Sprintf("artifact %q is not open", event.ArtifactID),
		}, nil
	}
	if ack, ok := r.lookupProcessedLocked(st, event.RequestID, now); ok {
		return ack, nil
	}
	artifact := entry.artifact

	if event.ArtifactVersion > artifact.Revision {
		return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckError,
			Message: fmt.Sprintf("artifactVersion %d is ahead of the current revision %d",
				event.ArtifactVersion, artifact.Revision),
		})
	}

	node, ok := protocol.FindUINode(&artifact.Tree, event.NodeID)
	if !ok {
		return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckDenied,
			Message:   fmt.Sprintf("node %q is not part of artifact %q at revision %d", event.NodeID, artifact.ID, artifact.Revision),
		})
	}
	resolvedAction, ok := findResolvedAction(artifact, event.ActionID)
	if !ok {
		return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckDenied,
			Message:   fmt.Sprintf("actionId %q is not listed in resolvedActions", event.ActionID),
		})
	}
	if resolvedAction.Target != event.Target {
		return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckDenied,
			Message: fmt.Sprintf("actionId %q targets %q, the event claims %q",
				event.ActionID, resolvedAction.Target, event.Target),
		})
	}
	class, err := classifyNodeAction(node, event.ActionID)
	if err != nil {
		return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckError,
			Message:   err.Error(),
		})
	}
	if !class.exposed {
		return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckDenied,
			Message:   fmt.Sprintf("node %q does not expose actionId %q at revision %d", event.NodeID, event.ActionID, artifact.Revision),
		})
	}
	if entry.resolved[event.NodeID] {
		return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckAlreadyResolved,
			Message:   fmt.Sprintf("node %q was already decided", event.NodeID),
		})
	}
	if class.outcome != "" {
		// An approval whose status already left pending was decided before the
		// resolved record existed; answer like a second decision.
		props, propsErr := decodeApprovalProps(node)
		if propsErr != nil {
			return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
				RequestID: event.RequestID,
				Status:    protocol.UIActionAckError,
				Message:   propsErr.Error(),
			})
		}
		if props.Status != protocol.ApprovalStatusPending {
			return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
				RequestID: event.RequestID,
				Status:    protocol.UIActionAckAlreadyResolved,
				Message:   fmt.Sprintf("approval node %q is already %s", event.NodeID, props.Status),
			})
		}
		// An approvalId the session already decided is settled for good, even
		// when the card came back under another node id.
		if st.decidedApprovals[props.ApprovalID] {
			return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
				RequestID: event.RequestID,
				Status:    protocol.UIActionAckAlreadyResolved,
				Message:   fmt.Sprintf("approval %q was already decided in this session", props.ApprovalID),
			})
		}
	}

	// Persist the in-flight placeholder before the router runs: a retry that
	// arrives after a crash between delivery and the final save replays this
	// ack instead of delivering the action a second time.
	placeholder := &processedEntry{
		ack: protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckQueued,
			Message:   "the action is in flight",
		},
		recordedAt: now,
		seq:        r.nextProcessedSeqLocked(),
		pending:    true,
		artifactID: artifact.ID,
		nodeID:     event.NodeID,
		actionID:   event.ActionID,
	}
	if err := r.beginRouteLocked(ctx, st, event.RequestID, placeholder); err != nil {
		return protocol.UIActionAck{}, err
	}

	routerAck := protocol.UIActionAck{Status: protocol.UIActionAckError, Message: "no action router is configured"}
	if r.router != nil {
		var routeErr error
		routerAck, routeErr = r.router.RouteAction(ctx, event, cloneArtifact(artifact))
		if routeErr != nil {
			routerAck = protocol.UIActionAck{Status: protocol.UIActionAckError, Message: routeErr.Error()}
		}
	}
	ack := protocol.UIActionAck{
		RequestID: event.RequestID,
		Status:    routerAck.Status,
		Message:   strings.TrimSpace(routerAck.Message),
	}
	switch ack.Status {
	case protocol.UIActionAckDelivered, protocol.UIActionAckQueued, protocol.UIActionAckDenied,
		protocol.UIActionAckSessionInactive, protocol.UIActionAckError:
	default:
		ack.Status = protocol.UIActionAckError
		ack.Message = fmt.Sprintf("the action router returned the unsupported status %q", routerAck.Status)
	}
	if (ack.Status == protocol.UIActionAckDenied || ack.Status == protocol.UIActionAckError) && ack.Message == "" {
		ack.Message = "the action router refused the action"
	}
	if validateErr := ack.Validate(); validateErr != nil {
		ack.Status = protocol.UIActionAckError
		ack.Message = fmt.Sprintf("the action router returned an invalid ack: %v", validateErr)
	}
	if ack.Status != protocol.UIActionAckDelivered && ack.Status != protocol.UIActionAckQueued {
		if ack.Message == "" {
			ack.Message = fmt.Sprintf("the action was %s", ack.Status)
		}
		// The router refused the action (or failed): the settled ack replaces
		// the placeholder, so the same requestId is never routed again and the
		// client retries under a new one.
		return r.settleAckLocked(ctx, st, event, ack)
	}

	// The action went through. Record the decision and, for an approval, write
	// the status into the tree before publishing.
	if class.decision {
		return r.applyDecisionLocked(ctx, st, entry, event, class, ack, now)
	}
	touched := *entry
	touched.useSeq = r.nextUseSeqLocked()
	st.entries[artifact.ID] = &touched
	settled, settleErr := r.settleAckLocked(ctx, st, event, ack)
	resolvedPayload := protocol.UIActionResolved{
		RequestID:  event.RequestID,
		ArtifactID: artifact.ID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		Status:     settled.Status,
	}
	if err := resolvedPayload.Validate(); err != nil {
		if settleErr != nil {
			return settled, settleErr
		}
		return settled, fmt.Errorf("%w: genui.action.resolved payload: %w", ErrInvalidArtifact, err)
	}
	if err := r.publishLocked(ctx, protocol.GenUIEventActionResolved, resolvedPayload); err != nil {
		return settled, err
	}
	// The action was delivered but the record could not be persisted: the
	// in-memory outcome stands, while the on-disk placeholder keeps a retry
	// from delivering the action again.
	return settled, settleErr
}

// applyDecisionLocked records a delivered or queued decision of a
// single-decision control: the node id joins the resolved set, an approval also
// writes its props.status and bumps the revision, and the resulting events are
// published after the session is saved.
func (r *Runtime) applyDecisionLocked(
	ctx context.Context,
	st *sessionState,
	entry *artifactEntry,
	event protocol.UIActionEvent,
	class nodeActionClass,
	ack protocol.UIActionAck,
	now time.Time,
) (protocol.UIActionAck, error) {
	artifact := entry.artifact
	nextArtifact := cloneArtifact(artifact)
	nextEntry := *entry
	nextEntry.resolved = make(map[string]bool, len(entry.resolved)+1)
	for nodeID := range entry.resolved {
		nextEntry.resolved[nodeID] = true
	}
	nextEntry.resolved[event.NodeID] = true
	nextEntry.useSeq = r.nextUseSeqLocked()

	var events []routedEvent
	updatedRevision := 0
	decidedApprovalID := ""
	if class.outcome != "" {
		tree, writeErr := writeApprovalStatus(nextArtifact.Tree, event.NodeID, class.outcome)
		if writeErr != nil {
			return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
				RequestID: event.RequestID,
				Status:    protocol.UIActionAckError,
				Message:   writeErr.Error(),
			})
		}
		if node, ok := protocol.FindUINode(&tree, event.NodeID); ok {
			if props, propsErr := decodeApprovalProps(node); propsErr == nil {
				decidedApprovalID = props.ApprovalID
			}
		}
		nextArtifact.Tree = tree
		nextArtifact.Revision = artifact.Revision + 1
		nextArtifact.UpdatedAt = now
		if nextArtifact.UpdatedAt.Before(nextArtifact.CreatedAt) {
			nextArtifact.UpdatedAt = nextArtifact.CreatedAt
		}
		if err := nextArtifact.Validate(); err != nil {
			return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
				RequestID: event.RequestID,
				Status:    protocol.UIActionAckError,
				Message:   fmt.Sprintf("the resolved approval would be invalid: %v", err),
			})
		}
		updatedRevision = nextArtifact.Revision
		if nextArtifact.SurfaceKind == protocol.UISurfaceEphemeralSurface && nextArtifact.TTLSeconds > 0 {
			nextEntry.expiresAt = nextArtifact.UpdatedAt.Add(time.Duration(nextArtifact.TTLSeconds) * time.Second)
		}
		upserted := cloneArtifact(nextArtifact)
		if err := upserted.Validate(); err != nil {
			return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
				RequestID: event.RequestID,
				Status:    protocol.UIActionAckError,
				Message:   fmt.Sprintf("genui.artifact.upserted payload would be invalid: %v", err),
			})
		}
		events = append(events, routedEvent{kind: protocol.GenUIEventArtifactUpserted, payload: upserted})
	}
	nextEntry.artifact = nextArtifact
	resolvedPayload := protocol.UIActionResolved{
		RequestID:  event.RequestID,
		ArtifactID: nextArtifact.ID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		Status:     ack.Status,
		Revision:   updatedRevision,
	}
	if err := resolvedPayload.Validate(); err != nil {
		return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckError,
			Message:   fmt.Sprintf("genui.action.resolved payload would be invalid: %v", err),
		})
	}
	events = append(events, routedEvent{kind: protocol.GenUIEventActionResolved, payload: resolvedPayload})
	ack.UpdatedRevision = updatedRevision

	st.entries[artifact.ID] = &nextEntry
	if decidedApprovalID != "" {
		// The approvalId is settled for good: no later render or patch may
		// reopen it, not even under a new node id.
		st.decidedApprovals[decidedApprovalID] = true
	}
	st.processed[event.RequestID] = &processedEntry{
		ack:        ack,
		recordedAt: now,
		seq:        r.nextProcessedSeqLocked(),
		artifactID: nextArtifact.ID,
		nodeID:     event.NodeID,
		actionID:   event.ActionID,
	}
	r.pruneProcessedLocked(st, now)
	saveErr := r.saveSessionLocked(ctx, st)
	if saveErr != nil {
		// The decision was already delivered. Memory keeps it so the process
		// answers consistently, and the on-disk placeholder keeps a retry from
		// delivering the same action twice.
		saveErr = fmt.Errorf("genui: persisting the outcome of %s: %w", event.RequestID, saveErr)
	}
	var firstErr error
	for _, ev := range events {
		if err := r.publishLocked(ctx, ev.kind, ev.payload); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if saveErr != nil {
		return ack, saveErr
	}
	if firstErr != nil {
		return ack, firstErr
	}
	return ack, nil
}

// restoreProcessedLocked undoes one processed record after a failed save.
func restoreProcessedLocked(st *sessionState, requestID string, prev *processedEntry, had bool) {
	if had {
		st.processed[requestID] = prev
		return
	}
	delete(st.processed, requestID)
}

// normalizeAck makes an ack safe to persist and to return: an ack that fails
// UIActionAck.Validate is replaced by a minimal error ack.
func normalizeAck(requestID string, ack protocol.UIActionAck) protocol.UIActionAck {
	if err := ack.Validate(); err != nil {
		ack = protocol.UIActionAck{
			RequestID: requestID,
			Status:    protocol.UIActionAckError,
			Message:   fmt.Sprintf("the host produced an invalid acknowledgement: %v", err),
		}
		if retryErr := ack.Validate(); retryErr != nil {
			ack = protocol.UIActionAck{
				RequestID: requestID,
				Status:    protocol.UIActionAckError,
				Message:   "the host produced an invalid acknowledgement",
			}
		}
	}
	return ack
}

// recordAckLocked persists an ack computed before the ActionRouter ran, so the
// requestId is settled without any artifact state having changed. A failed
// save restores the previous record: nothing was delivered yet.
func (r *Runtime) recordAckLocked(ctx context.Context, st *sessionState, event protocol.UIActionEvent, ack protocol.UIActionAck) (protocol.UIActionAck, error) {
	ack = normalizeAck(event.RequestID, ack)
	prevProcessed, hadProcessed := st.processed[event.RequestID]
	st.processed[event.RequestID] = &processedEntry{
		ack:        ack,
		recordedAt: r.nowTime(),
		seq:        r.nextProcessedSeqLocked(),
		artifactID: event.ArtifactID,
		nodeID:     event.NodeID,
		actionID:   event.ActionID,
	}
	r.pruneProcessedLocked(st, r.nowTime())
	if err := r.saveSessionLocked(ctx, st); err != nil {
		restoreProcessedLocked(st, event.RequestID, prevProcessed, hadProcessed)
		return protocol.UIActionAck{}, err
	}
	return ack, nil
}

// beginRouteLocked persists the in-flight placeholder of a requestId before
// the ActionRouter is called. If the save fails the placeholder is rolled back
// and the action is not routed at all.
func (r *Runtime) beginRouteLocked(ctx context.Context, st *sessionState, requestID string, placeholder *processedEntry) error {
	prevProcessed, hadProcessed := st.processed[requestID]
	st.processed[requestID] = placeholder
	r.pruneProcessedLocked(st, placeholder.recordedAt)
	if err := r.saveSessionLocked(ctx, st); err != nil {
		restoreProcessedLocked(st, requestID, prevProcessed, hadProcessed)
		return err
	}
	return nil
}

// settleAckLocked replaces the in-flight placeholder with the final ack of a
// delivered request and saves the session. The ack is validated first. A save
// failure keeps the final ack in memory - the action was already delivered -
// and returns it together with the error, so the caller sees both the outcome
// and the persistence failure.
func (r *Runtime) settleAckLocked(ctx context.Context, st *sessionState, event protocol.UIActionEvent, ack protocol.UIActionAck) (protocol.UIActionAck, error) {
	ack = normalizeAck(event.RequestID, ack)
	now := r.nowTime()
	st.processed[event.RequestID] = &processedEntry{
		ack:        ack,
		recordedAt: now,
		seq:        r.nextProcessedSeqLocked(),
		artifactID: event.ArtifactID,
		nodeID:     event.NodeID,
		actionID:   event.ActionID,
	}
	r.pruneProcessedLocked(st, now)
	if err := r.saveSessionLocked(ctx, st); err != nil {
		return ack, fmt.Errorf("genui: persisting the outcome of %s: %w", event.RequestID, err)
	}
	return ack, nil
}

// nextProcessedSeqLocked hands out the next idempotency record stamp, used to
// retire the oldest records when a session reaches its cap.
func (r *Runtime) nextProcessedSeqLocked() int64 {
	r.processedSeq++
	return r.processedSeq
}

// pruneProcessedLocked enforces the per-session cap and TTL of the requestId
// records. An in-flight placeholder is never dropped: it has to outlive the
// delivery it guards.
func (r *Runtime) pruneProcessedLocked(st *sessionState, now time.Time) {
	for id, entry := range st.processed {
		if entry == nil {
			delete(st.processed, id)
			continue
		}
		if entry.pending || entry.recordedAt.IsZero() || r.processedTTL <= 0 {
			continue
		}
		if now.Sub(entry.recordedAt) >= r.processedTTL {
			delete(st.processed, id)
		}
	}
	if r.maxProcessed <= 0 || len(st.processed) <= r.maxProcessed {
		return
	}
	type candidate struct {
		id  string
		seq int64
	}
	candidates := make([]candidate, 0, len(st.processed))
	for id, entry := range st.processed {
		if entry == nil || entry.pending {
			continue
		}
		candidates = append(candidates, candidate{id: id, seq: entry.seq})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].seq != candidates[j].seq {
			return candidates[i].seq < candidates[j].seq
		}
		return candidates[i].id < candidates[j].id
	})
	for _, c := range candidates {
		if len(st.processed) <= r.maxProcessed {
			break
		}
		delete(st.processed, c.id)
	}
}

// lookupProcessedLocked returns the recorded ack of requestID in this session.
// The idempotency key is the pair (sessionId, requestId): records live in the
// session document, so a lookup never leaves the session it was asked about. A
// pending placeholder replays its "queued" ack and never routes again.
func (r *Runtime) lookupProcessedLocked(st *sessionState, requestID string, now time.Time) (protocol.UIActionAck, bool) {
	entry, ok := st.processed[requestID]
	if !ok || entry == nil {
		return protocol.UIActionAck{}, false
	}
	if !entry.pending && r.processedTTL > 0 && !entry.recordedAt.IsZero() && now.Sub(entry.recordedAt) >= r.processedTTL {
		delete(st.processed, requestID)
		return protocol.UIActionAck{}, false
	}
	return entry.ack, true
}

// replayClosedRequestLocked answers a request whose artifact is gone. The
// request index is per session, so this cold path - reached only when the
// artifact lookup failed - checks the sessions this process already holds and
// then the stored session documents once, instead of scanning every session on
// every unknown requestId.
func (r *Runtime) replayClosedRequestLocked(ctx context.Context, requestID string, now time.Time) (protocol.UIActionAck, bool, error) {
	ids := make([]string, 0, len(r.sessions))
	for id := range r.sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if ack, ok := r.lookupProcessedLocked(r.sessions[id], requestID, now); ok {
			return ack, true, nil
		}
	}
	stored, err := r.store.ListSessions(ctx)
	if err != nil {
		return protocol.UIActionAck{}, false, err
	}
	for _, sessionID := range stored {
		if _, loaded := r.sessions[sessionID]; loaded {
			continue
		}
		st, err := r.loadSessionLocked(ctx, sessionID)
		if err != nil {
			return protocol.UIActionAck{}, false, err
		}
		if ack, ok := r.lookupProcessedLocked(st, requestID, now); ok {
			return ack, true, nil
		}
	}
	return protocol.UIActionAck{}, false, nil
}

// checkActionValues enforces the size limit on the form payload of an action
// event: the keys and values together may not exceed MaxActionValuesBytes.
func checkActionValues(values map[string]string) error {
	total := 0
	for name, value := range values {
		total += len(name) + len(value)
	}
	if total > MaxActionValuesBytes {
		return fmt.Errorf("%w: values carry %d bytes, the limit is %d",
			ErrValuesTooLarge, total, MaxActionValuesBytes)
	}
	return nil
}
