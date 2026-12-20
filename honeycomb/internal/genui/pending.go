package genui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ActionOutcome is the terminal outcome of one action the ActionRouter answered
// queued. The router collects it on its own worker - never inside RouteAction,
// which runs under the runtime lock - and hands it to Runtime.SettleAction.
type ActionOutcome struct {
	// SessionID is the session the queued action was recorded in. The runtime
	// idempotency key is the pair (sessionId, requestId), so a settle names
	// both: two sessions may use the same requestId, and the outcome of one
	// queued decision must never reach the queued decision of the other.
	SessionID string
	// RequestID is the request the queued ack was recorded under.
	RequestID string
	// Status is delivered when the queued work took effect, and denied or error
	// when it did not. A queued approval decision is written as decided only on
	// delivered; every other outcome withdraws it.
	Status protocol.UIActionAckStatus
	// Message is the human readable explanation carried into the settled ack
	// and into the resolution the runtime publishes.
	Message string
}

// AbandonedDecision is one queued approval decision a daemon boot found still
// pending in a session document. The worker that queued it died with the boot
// that started it, so the decision can never settle: the runtime withdraws it,
// leaves the card pending and reports it here, which is what lets the host
// leave an audit trail for a decision lost across a restart.
type AbandonedDecision struct {
	SessionID  string
	ArtifactID string
	NodeID     string
	ActionID   string
	RequestID  string
	ApprovalID string
	Outcome    protocol.ApprovalStatus
	Actor      string
	Reason     string
	At         time.Time
}

// SettleAction applies the terminal outcome of an action the ActionRouter
// answered queued. It is the withdrawal API of a queued approval decision.
//
// While a decision is queued the approval card stays pending, its approvalId is
// locked against a second decision and the runtime records no decided status.
// Only a delivered outcome writes the decided status into the tree, advances the
// revision and marks the approvalId decided for good. A denied or error outcome
// withdraws the queued decision: the card stays pending, the approvalId is free
// again and a client may decide it under a new requestId. Either way the
// requestId keeps the terminal ack, so a retry replays the outcome instead of
// routing the action a second time.
//
// It reports whether this runtime held a queued decision for the pair
// (sessionId, requestId). A queued action that leaves no decision behind - an
// agent reply, a navigation - reports false, and the caller keeps owning its
// terminal event. It must be called outside the runtime lock: the runtime takes
// its own.
func (r *Runtime) SettleAction(ctx context.Context, outcome ActionOutcome) (bool, error) {
	sessionID := strings.TrimSpace(outcome.SessionID)
	if sessionID == "" {
		return false, fmt.Errorf("%w: settling a queued action needs the session it was queued in", ErrSessionIDInvalid)
	}
	requestID := strings.TrimSpace(outcome.RequestID)
	if requestID == "" {
		return false, fmt.Errorf("%w: settling a queued action needs a requestId", ErrRequestIDInvalid)
	}
	switch outcome.Status {
	case protocol.UIActionAckDelivered, protocol.UIActionAckDenied, protocol.UIActionAckError:
	default:
		return false, fmt.Errorf("genui: a queued action can settle only as delivered, denied or error (got %q)", outcome.Status)
	}
	if err := validateSessionID(sessionID); err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := pendingDecisionKey{sessionID: sessionID, requestID: requestID}
	if _, ok := r.pendingDecisions[key]; !ok {
		return false, nil
	}
	st, err := r.loadSessionLocked(ctx, sessionID)
	if err != nil {
		return false, err
	}
	decision, ok := st.pending[requestID]
	if !ok {
		delete(r.pendingDecisions, key)
		return false, nil
	}
	now := r.nowTime()
	if outcome.Status == protocol.UIActionAckDelivered {
		return true, r.applyQueuedDecisionLocked(ctx, st, decision, outcome, now)
	}
	return true, r.withdrawQueuedDecisionLocked(ctx, st, decision, outcome, now)
}

// approvalNodeStillQueued reports whether the artifact still carries the approval
// node the queued decision was made on: the node id must still be in the tree
// and its props must still name the same approvalId. A patch that runs while the
// decision is queued may delete the node or replace it with a card of another
// approval, and a delivered outcome must never write its status into that
// replacement.
func approvalNodeStillQueued(artifact protocol.UIArtifact, nodeID, approvalID string) bool {
	node, ok := protocol.FindUINode(&artifact.Tree, nodeID)
	if !ok {
		return false
	}
	props, err := decodeApprovalProps(node)
	if err != nil {
		return false
	}
	return props.ApprovalID == approvalID
}

// pendingApproval reports the queued decision of approvalID, whichever requestId
// queued it.
func (st *sessionState) pendingApproval(approvalID string) (PendingDecision, bool) {
	for _, decision := range st.pending {
		if decision != nil && decision.ApprovalID == approvalID {
			return *decision, true
		}
	}
	return PendingDecision{}, false
}

// queueDecisionLocked records a queued approval decision without deciding the
// card. The card keeps its pending status and its revision; the pending decision
// locks the approvalId and remembers the outcome the worker is applying, and the
// queued ack is persisted so a retry of the same requestId replays it instead of
// queueing the decision twice. It runs under the runtime lock.
func (r *Runtime) queueDecisionLocked(ctx context.Context, st *sessionState, event protocol.UIActionEvent, node *protocol.DeclarativeUINode, class nodeActionClass, ack protocol.UIActionAck, now time.Time) (protocol.UIActionAck, error) {
	props, err := decodeApprovalProps(node)
	if err != nil {
		return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckError,
			Message:   err.Error(),
		})
	}
	ack = normalizeAck(event.RequestID, ack)
	resolvedPayload := protocol.UIActionResolved{
		RequestID:  event.RequestID,
		ArtifactID: event.ArtifactID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		Status:     ack.Status,
	}
	if err := resolvedPayload.Validate(); err != nil {
		return r.recordAckLocked(ctx, st, event, protocol.UIActionAck{
			RequestID: event.RequestID,
			Status:    protocol.UIActionAckError,
			Message:   fmt.Sprintf("the queued decision would publish an invalid resolution: %v", err),
		})
	}

	decision := &PendingDecision{
		RequestID:  event.RequestID,
		ArtifactID: event.ArtifactID,
		NodeID:     event.NodeID,
		ActionID:   event.ActionID,
		ApprovalID: props.ApprovalID,
		Outcome:    class.outcome,
		Actor:      event.Actor,
		RecordedAt: now,
	}
	st.pending[event.RequestID] = decision
	r.pendingDecisions[pendingDecisionKey{sessionID: st.sessionID, requestID: event.RequestID}] = struct{}{}
	st.processed[event.RequestID] = &processedEntry{
		ack:        ack,
		recordedAt: now,
		seq:        r.nextProcessedSeqLocked(),
		artifactID: event.ArtifactID,
		nodeID:     event.NodeID,
		actionID:   event.ActionID,
	}
	r.pruneProcessedLocked(st, now)

	var failure error
	if err := r.saveSessionLocked(ctx, st); err != nil {
		// The decision is still in flight and the worker can still withdraw it,
		// so the in-memory record stands and the caller reports the failure.
		failure = fmt.Errorf("genui: persisting the queued decision of %s: %w", event.RequestID, err)
	}
	if err := r.publishLocked(ctx, protocol.GenUIEventActionResolved, resolvedPayload); err != nil && failure == nil {
		failure = err
	}
	return ack, failure
}

// applyQueuedDecisionLocked applies one queued approval decision the router
// reported delivered: the approval node takes the decided status, the revision
// advances, the approvalId joins the decided set, and the events the change
// produces are published. It runs under the runtime lock.
func (r *Runtime) applyQueuedDecisionLocked(ctx context.Context, st *sessionState, decision *PendingDecision, outcome ActionOutcome, now time.Time) error {
	requestID := decision.RequestID

	// Everything that can fail is computed before the session changes, so an
	// invalid outcome leaves the queued decision in place instead of losing it.
	updatedRevision := 0
	var nextArtifact *protocol.UIArtifact
	if entry, ok := st.entries[decision.ArtifactID]; ok && approvalNodeStillQueued(entry.artifact, decision.NodeID, decision.ApprovalID) {
		if tree, err := writeApprovalStatus(entry.artifact.Tree, decision.NodeID, decision.Outcome); err == nil {
			candidate := cloneArtifact(entry.artifact)
			candidate.Tree = tree
			candidate.Revision = entry.artifact.Revision + 1
			candidate.UpdatedAt = now
			if candidate.UpdatedAt.Before(candidate.CreatedAt) {
				candidate.UpdatedAt = candidate.CreatedAt
			}
			if err := candidate.Validate(); err != nil {
				return fmt.Errorf("%w: the decided approval %q of %s would be invalid: %w", ErrInvalidArtifact, decision.ApprovalID, requestID, err)
			}
			updatedRevision = candidate.Revision
			nextArtifact = &candidate
		}
		// A card the tree no longer carries the queued decision's approval on -
		// a patch removed the approval node, or replaced it with one of another
		// approval while the decision was queued - still settles the approvalId
		// of the escalation the worker actually decided: only the artifact is
		// left untouched, because the tree now describes something else. Writing
		// the status into the node by id alone would mark the replacement card
		// decided, which no escalation ever applied.
	}
	ack := protocol.UIActionAck{
		RequestID:       requestID,
		Status:          protocol.UIActionAckDelivered,
		Message:         strings.TrimSpace(outcome.Message),
		UpdatedRevision: updatedRevision,
	}
	resolvedPayload := protocol.UIActionResolved{
		RequestID:  requestID,
		ArtifactID: decision.ArtifactID,
		NodeID:     decision.NodeID,
		ActionID:   decision.ActionID,
		Status:     ack.Status,
		Revision:   updatedRevision,
	}
	if err := resolvedPayload.Validate(); err != nil {
		return fmt.Errorf("%w: genui.action.resolved payload of %s would be invalid: %w", ErrInvalidArtifact, requestID, err)
	}

	delete(st.pending, requestID)
	delete(r.pendingDecisions, pendingDecisionKey{sessionID: st.sessionID, requestID: requestID})
	var events []routedEvent
	if nextArtifact != nil {
		if entry, ok := st.entries[decision.ArtifactID]; ok {
			nextEntry := *entry
			nextEntry.artifact = *nextArtifact
			nextEntry.useSeq = r.nextUseSeqLocked()
			if nextArtifact.SurfaceKind == protocol.UISurfaceEphemeralSurface && nextArtifact.TTLSeconds > 0 {
				nextEntry.expiresAt = nextArtifact.UpdatedAt.Add(time.Duration(nextArtifact.TTLSeconds) * time.Second)
			}
			st.entries[decision.ArtifactID] = &nextEntry
		}
		// The resolved event carries the revision, so the artifact update is
		// published first: a client that follows the resolution already has the
		// tree it names.
		events = append(events, routedEvent{kind: protocol.GenUIEventArtifactUpserted, payload: cloneArtifact(*nextArtifact)})
	}
	st.decidedApprovals[decision.ApprovalID] = true
	events = append(events, routedEvent{kind: protocol.GenUIEventActionResolved, payload: resolvedPayload})
	r.recordSettledDecisionLocked(st, decision, ack, now)

	var failure error
	if err := r.saveSessionLocked(ctx, st); err != nil {
		failure = fmt.Errorf("genui: persisting the outcome of %s: %w", requestID, err)
	}
	for _, ev := range events {
		if err := r.publishLocked(ctx, ev.kind, ev.payload); err != nil && failure == nil {
			failure = err
		}
	}
	return failure
}

// withdrawQueuedDecisionLocked withdraws a queued approval decision the router
// reported denied or error. The card keeps its pending status and its revision,
// the approvalId is free again, and the terminal ack and resolution name the
// failure. It runs under the runtime lock.
func (r *Runtime) withdrawQueuedDecisionLocked(ctx context.Context, st *sessionState, decision *PendingDecision, outcome ActionOutcome, now time.Time) error {
	requestID := decision.RequestID
	ack := normalizeAck(requestID, protocol.UIActionAck{
		RequestID: requestID,
		Status:    outcome.Status,
		Message:   strings.TrimSpace(outcome.Message),
	})
	resolvedPayload := protocol.UIActionResolved{
		RequestID:  requestID,
		ArtifactID: decision.ArtifactID,
		NodeID:     decision.NodeID,
		ActionID:   decision.ActionID,
		Status:     ack.Status,
	}
	if err := resolvedPayload.Validate(); err != nil {
		return fmt.Errorf("%w: genui.action.resolved payload of %s would be invalid: %w", ErrInvalidArtifact, requestID, err)
	}

	delete(st.pending, requestID)
	delete(r.pendingDecisions, pendingDecisionKey{sessionID: st.sessionID, requestID: requestID})
	r.recordSettledDecisionLocked(st, decision, ack, now)

	var failure error
	if err := r.saveSessionLocked(ctx, st); err != nil {
		failure = fmt.Errorf("genui: persisting the withdrawal of %s: %w", requestID, err)
	}
	if err := r.publishLocked(ctx, protocol.GenUIEventActionResolved, resolvedPayload); err != nil && failure == nil {
		failure = err
	}
	return failure
}

// recordSettledDecisionLocked replaces the queued ack of a settled decision with
// its terminal ack, so a retry of the requestId replays the outcome.
func (r *Runtime) recordSettledDecisionLocked(st *sessionState, decision *PendingDecision, ack protocol.UIActionAck, now time.Time) {
	requestID := decision.RequestID
	entry := st.processed[requestID]
	if entry == nil {
		entry = &processedEntry{
			seq:        r.nextProcessedSeqLocked(),
			artifactID: decision.ArtifactID,
			nodeID:     decision.NodeID,
			actionID:   decision.ActionID,
		}
		st.processed[requestID] = entry
	}
	entry.ack = ack
	entry.recordedAt = now
	entry.pending = false
	r.pruneProcessedLocked(st, now)
}

// withdrawAbandonedLocked retires every queued decision a session document
// carried in from an earlier boot. A queued decision is owned by the router
// worker that queued it, and that worker died with its boot: keeping the record
// would lock the approvalId against every later decision, so the decision is
// withdrawn, the card keeps its pending status, the requestId records the error
// and the abandonment is published and reported.
func (r *Runtime) withdrawAbandonedLocked(ctx context.Context, st *sessionState) error {
	if len(st.pending) == 0 {
		return nil
	}
	requestIDs := make([]string, 0, len(st.pending))
	for requestID := range st.pending {
		requestIDs = append(requestIDs, requestID)
	}
	sort.Strings(requestIDs)

	now := r.nowTime()
	abandoned := make([]AbandonedDecision, 0, len(requestIDs))
	resolved := make([]protocol.UIActionResolved, 0, len(requestIDs))
	for _, requestID := range requestIDs {
		decision := st.pending[requestID]
		delete(st.pending, requestID)
		delete(r.pendingDecisions, pendingDecisionKey{sessionID: st.sessionID, requestID: requestID})
		if decision == nil {
			continue
		}
		// The worker died with the previous boot, so whether the escalation
		// chain applied the decision before it went is unknown. The record says
		// so: an operator reading the audit trail must not assume the approval
		// was dropped, because the supervisor may well have applied it.
		reason := fmt.Sprintf("the daemon restarted while the decision on approval %q was still in flight: its outcome is unknown and the supervisor may already have applied it", decision.ApprovalID)
		ack := normalizeAck(requestID, protocol.UIActionAck{
			RequestID: requestID,
			Status:    protocol.UIActionAckError,
			Message:   reason,
		})
		payload := protocol.UIActionResolved{
			RequestID:  requestID,
			ArtifactID: decision.ArtifactID,
			NodeID:     decision.NodeID,
			ActionID:   decision.ActionID,
			Status:     ack.Status,
		}
		if err := payload.Validate(); err != nil {
			return fmt.Errorf("%w: genui.action.resolved payload of %s would be invalid: %w", ErrInvalidArtifact, requestID, err)
		}
		r.recordSettledDecisionLocked(st, decision, ack, now)
		resolved = append(resolved, payload)
		abandoned = append(abandoned, AbandonedDecision{
			SessionID:  st.sessionID,
			ArtifactID: decision.ArtifactID,
			NodeID:     decision.NodeID,
			ActionID:   decision.ActionID,
			RequestID:  requestID,
			ApprovalID: decision.ApprovalID,
			Outcome:    decision.Outcome,
			Actor:      decision.Actor,
			Reason:     reason,
			At:         now,
		})
	}
	if len(abandoned) == 0 {
		return nil
	}
	if err := r.saveSessionLocked(ctx, st); err != nil {
		return fmt.Errorf("genui: persisting the withdrawal of %d queued decisions: %w", len(abandoned), err)
	}
	var failure error
	for _, payload := range resolved {
		if err := r.publishLocked(ctx, protocol.GenUIEventActionResolved, payload); err != nil && failure == nil {
			failure = err
		}
	}
	if r.abandonedDecisionObserver != nil {
		for _, decision := range abandoned {
			r.abandonedDecisionObserver(decision)
		}
	}
	return failure
}
