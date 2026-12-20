package genui

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Errors reported by the store and by the action round trip.
var (
	// ErrUnknownArtifact reports an artifact the phone does not hold.
	ErrUnknownArtifact = errors.New("genui: unknown artifact")
	// ErrResyncRequired reports a patch the phone cannot apply because it
	// sits on a revision it never saw: the caller refetches genui.snapshot.
	ErrResyncRequired = errors.New("genui: artifact needs a fresh snapshot")
	// ErrUnknownNode reports a node id that is not part of the artifact.
	ErrUnknownNode = errors.New("genui: unknown node")
	// ErrUnknownAction reports an action id the host did not resolve for the
	// artifact, so it can never be dispatched.
	ErrUnknownAction = errors.New("genui: action is not resolved for this artifact")
	// ErrActionUnavailable reports a gesture on a control that is disabled,
	// already decided or no longer an action.
	ErrActionUnavailable = errors.New("genui: action is not available")
	// ErrActionLocked reports a second gesture on a control whose first
	// action is still in flight.
	ErrActionLocked = errors.New("genui: an action is already in flight")
	// ErrInvalidValues reports form values that do not satisfy the form.
	ErrInvalidValues = errors.New("genui: invalid form values")
	// ErrUnknownRequest reports a completion for a request id the store does
	// not hold, as when an earlier action was already settled.
	ErrUnknownRequest = errors.New("genui: unknown action request")
	// ErrNotAuthorised reports a broker that refuses GenUI actions from this
	// device. The remote gateway of honeycombd serves genui.snapshot only, so
	// the dispatch is refused before it reaches the GenUI runtime.
	ErrNotAuthorised = errors.New("genui: this device is not authorised to decide approvals")
	// ErrActionRejected reports an action the broker answered with an
	// explicit error, for example an invalid parameter. The request reached
	// the broker and was refused, so sending the same request id again can
	// not succeed and the operator must not be asked to tap again.
	ErrActionRejected = errors.New("genui: the broker rejected the action")
	// ErrRetryable wraps a dispatch failure after which the same request id
	// may be sent again: the host applies the action at most once.
	ErrRetryable = errors.New("genui: action dispatch failed and may be retried")
)

// ActionKind names the gesture that raised an action on a rendered artifact.
type ActionKind string

// Gestures of the mobile subset.
const (
	// ActionClick is a tap on a button node.
	ActionClick ActionKind = "click"
	// ActionSubmit is the submit of a form node.
	ActionSubmit ActionKind = "submit"
	// ActionDecide is an approve or reject on an approval node.
	ActionDecide ActionKind = "decide"
)

// Scope prefixes keep the optimistic locks of the three gestures apart.
const (
	clickScope    = "click:"
	formScope     = "form:"
	approvalScope = "approval:"
)

// ActionRequest describes one gesture the operator made on an artifact.
type ActionRequest struct {
	// Kind is the gesture.
	Kind ActionKind
	// ArtifactID names the artifact the gesture was made on.
	ArtifactID string
	// NodeID names the button, form or approval node of the gesture.
	NodeID string
	// Values carries the submitted form values. It is only read for
	// ActionSubmit.
	Values map[string]string
	// ApprovalID and Status are set by ActionDecide: the approval the gesture
	// decided and the status it picked.
	ApprovalID string
	Status     protocol.ApprovalStatus
	// Actor names the operator the broker should record.
	Actor string
}

// pendingAction is one action the phone raised and has not settled yet.
type pendingAction struct {
	scope      string
	artifactID string
	event      protocol.UIActionEvent
	approvalID string
	decision   protocol.ApprovalStatus
}

// artifactState is one artifact plus the interaction state the phone holds for
// it: the actions in flight, the ones it may resend, and the optimistic
// approval decisions it previewed.
type artifactState struct {
	artifact  protocol.UIArtifact
	pending   map[string]*pendingAction
	retries   map[string]*pendingAction
	decisions map[string]protocol.ApprovalStatus
}

// newArtifactState wraps one artifact with empty interaction state.
func newArtifactState(artifact protocol.UIArtifact) *artifactState {
	return &artifactState{
		artifact:  artifact,
		pending:   map[string]*pendingAction{},
		retries:   map[string]*pendingAction{},
		decisions: map[string]protocol.ApprovalStatus{},
	}
}

// Store is the phone's copy of the GenUI surfaces of one broker boot. Every
// method is safe for concurrent use: the event stream writes from its own
// goroutine while the views read.
type Store struct {
	mu        sync.RWMutex
	artifacts map[string]*artifactState
	order     []string
	bootID    string
	lastSeq   int64
	decisions decisionCache
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{artifacts: map[string]*artifactState{}}
}

// BootID returns the broker boot the held artifacts belong to.
func (s *Store) BootID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.bootID
}

// LastSeq returns the event sequence number the last snapshot was taken at.
func (s *Store) LastSeq() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastSeq
}

// Len returns the number of held artifacts.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.artifacts)
}

// Artifacts returns the held artifacts in a stable order.
func (s *Store) Artifacts() []protocol.UIArtifact {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]protocol.UIArtifact, 0, len(s.order))
	for _, id := range s.order {
		if state, ok := s.artifacts[id]; ok {
			out = append(out, state.artifact)
		}
	}
	return out
}

// Artifact returns one held artifact.
func (s *Store) Artifact(id string) (protocol.UIArtifact, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.artifacts[id]
	if !ok {
		return protocol.UIArtifact{}, false
	}
	return state.artifact, true
}

// ApplySnapshot replaces the held artifacts with one GenUISnapshot. The boot
// id and the sequence number the snapshot was taken at are remembered.
//
// A snapshot of another boot starts from nothing: the artifacts the store held
// belong to a boot that is gone, and the next boot reuses artifact ids and
// revisions, so neither their revisions nor their in-flight gestures may
// outlive it.
func (s *Store) ApplySnapshot(snapshot protocol.GenUISnapshot) error {
	if err := snapshot.Validate(); err != nil {
		return fmt.Errorf("genui: snapshot rejected: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.artifacts
	if s.bootID != "" && snapshot.BootID != s.bootID {
		previous = nil
	}
	next := make(map[string]*artifactState, len(snapshot.Artifacts))
	order := make([]string, 0, len(snapshot.Artifacts))
	for _, artifact := range snapshot.Artifacts {
		next[artifact.ID] = carryOver(previous[artifact.ID], artifact)
		order = append(order, artifact.ID)
	}
	s.artifacts = next
	s.order = order
	s.bootID = snapshot.BootID
	s.lastSeq = snapshot.LastSeq
	s.decisions.invalidate()
	return nil
}

// ResetBoot drops every artifact the store holds for the broker boot that is
// gone and adopts the boot that replaced it. Sequence numbers and artifact
// revisions restart with the boot, so a revision guard of the previous boot
// must never refuse the fresh revision 1 of the next one: the companion starts
// the new boot empty instead of keeping surfaces nobody can place anymore. It
// returns how many artifacts were dropped.
func (s *Store) ResetBoot(bootID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	dropped := len(s.artifacts)
	s.artifacts = map[string]*artifactState{}
	s.order = nil
	s.bootID = bootID
	s.lastSeq = 0
	s.decisions.invalidate()
	return dropped
}

// carryOver keeps the interaction state of an artifact across a snapshot, so a
// resync never drops a form draft or forgets an action that is still in
// flight.
func carryOver(previous *artifactState, artifact protocol.UIArtifact) *artifactState {
	next := newArtifactState(artifact)
	if previous != nil {
		next.pending = previous.pending
		next.retries = previous.retries
		next.decisions = previous.decisions
	}
	return next
}

// ApplyEvent applies one GenUI event of the companion stream. Events of any
// other kind leave the store untouched and report no error.
func (s *Store) ApplyEvent(event protocol.Event) error {
	switch protocol.GenUIEventType(event.Kind) {
	case protocol.GenUIEventArtifactUpserted:
		var artifact protocol.UIArtifact
		if err := json.Unmarshal(event.Payload, &artifact); err != nil {
			return fmt.Errorf("genui: decode upserted artifact: %w", err)
		}
		return s.ApplyUpserted(artifact)
	case protocol.GenUIEventArtifactPatched:
		var patched protocol.UIArtifactPatched
		if err := json.Unmarshal(event.Payload, &patched); err != nil {
			return fmt.Errorf("genui: decode artifact patch: %w", err)
		}
		return s.ApplyPatched(patched)
	case protocol.GenUIEventArtifactClosed:
		var closed protocol.UIArtifactClosed
		if err := json.Unmarshal(event.Payload, &closed); err != nil {
			return fmt.Errorf("genui: decode closed artifact: %w", err)
		}
		return s.ApplyClosed(closed)
	case protocol.GenUIEventActionResolved:
		var resolved protocol.UIActionResolved
		if err := json.Unmarshal(event.Payload, &resolved); err != nil {
			return fmt.Errorf("genui: decode resolved action: %w", err)
		}
		return s.ApplyResolved(resolved)
	default:
		return nil
	}
}

// ApplyUpserted stores a new revision of one artifact.
func (s *Store) ApplyUpserted(artifact protocol.UIArtifact) error {
	if err := artifact.Validate(); err != nil {
		return fmt.Errorf("genui: artifact rejected: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, known := s.artifacts[artifact.ID]
	if !known {
		s.order = append(s.order, artifact.ID)
	} else if artifact.Revision < state.artifact.Revision {
		// A replayed older revision must never roll the phone back.
		return nil
	}
	next := carryOver(state, artifact)
	s.artifacts[artifact.ID] = next
	s.settleDecisions(next)
	s.decisions.invalidate()
	return nil
}

// ApplyPatched turns BaseRevision of one artifact into Revision with the
// protocol patch state machine. A patch the phone cannot place on the revision
// it holds is refused with ErrResyncRequired; the caller refetches the
// snapshot instead of guessing.
func (s *Store) ApplyPatched(patched protocol.UIArtifactPatched) error {
	if err := patched.Validate(); err != nil {
		return fmt.Errorf("genui: artifact patch rejected: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.artifacts[patched.ArtifactID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrResyncRequired, patched.ArtifactID)
	}
	if patched.Revision <= state.artifact.Revision {
		// The revision was already applied or superseded by an upsert.
		return nil
	}
	if patched.BaseRevision != state.artifact.Revision {
		return fmt.Errorf("%w: %s holds revision %d, patch expects %d",
			ErrResyncRequired, patched.ArtifactID, state.artifact.Revision, patched.BaseRevision)
	}
	tree, err := protocol.ApplyUIPatch(state.artifact.Tree, patched.Patch)
	if err != nil {
		// The protocol patch state machine refused the patch against the tree
		// the phone holds: only a snapshot can tell which side drifted.
		return fmt.Errorf("%w: %s: %v", ErrResyncRequired, patched.ArtifactID, err)
	}
	next := state.artifact
	next.Tree = tree
	next.Revision = patched.Revision
	if err := next.Validate(); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrResyncRequired, patched.ArtifactID, err)
	}
	updated := carryOver(state, next)
	s.artifacts[patched.ArtifactID] = updated
	s.settleDecisions(updated)
	s.decisions.invalidate()
	return nil
}

// ApplyClosed drops one artifact, together with the gestures it still had in
// flight.
func (s *Store) ApplyClosed(closed protocol.UIArtifactClosed) error {
	if err := closed.Validate(); err != nil {
		return fmt.Errorf("genui: closed artifact rejected: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.artifacts[closed.ArtifactID]; !ok {
		return nil
	}
	delete(s.artifacts, closed.ArtifactID)
	kept := s.order[:0]
	for _, id := range s.order {
		if id != closed.ArtifactID {
			kept = append(kept, id)
		}
	}
	s.order = kept
	s.decisions.invalidate()
	return nil
}

// ApplyResolved settles an action the host resolved, whichever device raised
// it. The matching in-flight action is released and only the decision it
// carried is forgotten, because the artifact now carries the authoritative
// status: another approval of the same artifact keeps its preview.
func (s *Store) ApplyResolved(resolved protocol.UIActionResolved) error {
	if err := resolved.Validate(); err != nil {
		return fmt.Errorf("genui: resolved action rejected: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.artifacts[resolved.ArtifactID]
	if !ok {
		return nil
	}
	approvalID := ""
	for scope, pending := range state.pending {
		if pending.event.RequestID == resolved.RequestID {
			approvalID = pending.approvalID
			delete(state.pending, scope)
		}
	}
	for scope, pending := range state.retries {
		if pending.event.RequestID == resolved.RequestID {
			if approvalID == "" {
				approvalID = pending.approvalID
			}
			delete(state.retries, scope)
		}
	}
	if approvalID == "" {
		// The acknowledgement of this device already released the request, so
		// the previewed decision is only known by the node the host resolved.
		approvalID = approvalIDOfNode(state.artifact.Tree, resolved.NodeID)
	}
	if approvalID != "" {
		delete(state.decisions, approvalID)
	}
	s.decisions.invalidate()
	return nil
}
