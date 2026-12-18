package app

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// SwipeCommitThreshold is how far a drag has to travel sideways, in points,
// before releasing it resolves the approval card.
const SwipeCommitThreshold = 96.0

// ApprovalAction is the outcome of one swipe or button gesture on a card.
type ApprovalAction string

// Approval outcomes.
const (
	// ApprovalApprove accepts the request.
	ApprovalApprove ApprovalAction = "approve"
	// ApprovalReject declines the request.
	ApprovalReject ApprovalAction = "reject"
	// ApprovalCancel dismisses the gesture without a decision, which leaves the
	// card in the pending queue.
	ApprovalCancel ApprovalAction = "cancel"
)

// Errors of the Approvals tab.
var (
	ErrInvalidApproval = errors.New("app: invalid approval card")
	ErrUnknownApproval = errors.New("app: unknown approval card")
	ErrNoDiffAvailable = errors.New("app: approval card has no diff")
)

// ApprovalDecision records one resolution made on the phone.
type ApprovalDecision struct {
	// CardID is the resolved card.
	CardID string
	// Action is the decision that was made.
	Action ApprovalAction
}

// DiffSheet is the bottom sheet state of the diff viewer.
type DiffSheet struct {
	// Open reports whether the sheet is presented.
	Open bool
	// CardID is the card the diff belongs to.
	CardID string
	// Title is the sheet header taken from the card title.
	Title string
	// Kind is the approval kind of the card.
	Kind protocol.ApprovalKind
	// DiffURL is the diff the sheet loads.
	DiffURL string
}

// ApprovalsState is the state of the Approvals tab: the pending card queue, the
// swipe gesture maths, and the bottom sheet diff viewer.
type ApprovalsState struct {
	mu        sync.RWMutex
	cards     []protocol.ApprovalCard
	decisions []ApprovalDecision
	sheet     DiffSheet
	threshold float64
}

// NewApprovalsState returns an empty Approvals tab state.
func NewApprovalsState() *ApprovalsState {
	return &ApprovalsState{threshold: SwipeCommitThreshold}
}

// ApplyCards replaces the pending queue with every card whose status is still
// pending. Cards that are already resolved are dropped from the queue.
func (s *ApprovalsState) ApplyCards(cards []protocol.ApprovalCard) error {
	pending := make([]protocol.ApprovalCard, 0, len(cards))
	for i, card := range cards {
		if err := validateApprovalCard(card); err != nil {
			return fmt.Errorf("app: cards[%d]: %w", i, err)
		}
		if card.Status == protocol.ApprovalStatusPending {
			pending = append(pending, card)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards = pending
	if s.sheet.Open && !containsCard(s.cards, s.sheet.CardID) {
		s.sheet = DiffSheet{}
	}
	return nil
}

// Upsert applies one card update from the broker. A pending card is inserted or
// replaced in the queue, and a resolved card leaves the queue.
func (s *ApprovalsState) Upsert(card protocol.ApprovalCard) error {
	if err := validateApprovalCard(card); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := indexOfCard(s.cards, card.ID)
	if card.Status != protocol.ApprovalStatusPending {
		if index >= 0 {
			s.cards = removeCard(s.cards, index)
		}
		if s.sheet.Open && s.sheet.CardID == card.ID {
			s.sheet = DiffSheet{}
		}
		return nil
	}
	if index >= 0 {
		s.cards[index] = card
		return nil
	}
	s.cards = append(s.cards, card)
	return nil
}

// validateApprovalCard wraps protocol validation with the tab error.
func validateApprovalCard(card protocol.ApprovalCard) error {
	if err := card.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidApproval, err)
	}
	return nil
}

// Cards returns the pending queue in broker order.
func (s *ApprovalsState) Cards() []protocol.ApprovalCard {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]protocol.ApprovalCard(nil), s.cards...)
}

// Card returns one pending card by id.
func (s *ApprovalsState) Card(cardID string) (protocol.ApprovalCard, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	index := indexOfCard(s.cards, cardID)
	if index < 0 {
		return protocol.ApprovalCard{}, false
	}
	return s.cards[index], true
}

// Pending returns the number of cards waiting for a decision.
func (s *ApprovalsState) Pending() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.cards)
}

// Decisions returns every decision made on the phone in order.
func (s *ApprovalsState) Decisions() []ApprovalDecision {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]ApprovalDecision(nil), s.decisions...)
}

// SwipePreview reports what releasing a drag at offset resolves to. It is the
// live affordance the swipe gesture renders while the finger moves.
func (s *ApprovalsState) SwipePreview(offset float64) ApprovalAction {
	s.mu.RLock()
	threshold := s.threshold
	s.mu.RUnlock()
	return swipeAction(offset, threshold)
}

// Swipe commits a released drag gesture on a card. A drag that stops short of
// the commit threshold reports ApprovalCancel and leaves the card in place.
func (s *ApprovalsState) Swipe(cardID string, offset float64) (ApprovalDecision, error) {
	return s.Resolve(cardID, s.SwipePreview(offset))
}

// Resolve applies one approval action to a card.
func (s *ApprovalsState) Resolve(cardID string, action ApprovalAction) (ApprovalDecision, error) {
	switch action {
	case ApprovalApprove, ApprovalReject, ApprovalCancel:
	default:
		return ApprovalDecision{}, fmt.Errorf("app: unknown approval action %q", action)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := indexOfCard(s.cards, cardID)
	if index < 0 {
		return ApprovalDecision{}, fmt.Errorf("%w: %s", ErrUnknownApproval, cardID)
	}
	if action == ApprovalCancel {
		return ApprovalDecision{CardID: cardID, Action: ApprovalCancel}, nil
	}
	s.cards = removeCard(s.cards, index)
	decision := ApprovalDecision{CardID: cardID, Action: action}
	s.decisions = append(s.decisions, decision)
	if s.sheet.Open && s.sheet.CardID == cardID {
		s.sheet = DiffSheet{}
	}
	return decision, nil
}

// OpenDiff presents the bottom sheet diff of one pending card.
func (s *ApprovalsState) OpenDiff(cardID string) (DiffSheet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := indexOfCard(s.cards, cardID)
	if index < 0 {
		return DiffSheet{}, fmt.Errorf("%w: %s", ErrUnknownApproval, cardID)
	}
	card := s.cards[index]
	diffURL := strings.TrimSpace(card.DiffURL)
	if diffURL == "" {
		return DiffSheet{}, fmt.Errorf("%w: %s", ErrNoDiffAvailable, cardID)
	}
	s.sheet = DiffSheet{
		Open:    true,
		CardID:  card.ID,
		Title:   card.Title,
		Kind:    card.Kind,
		DiffURL: diffURL,
	}
	return s.sheet, nil
}

// Sheet returns the bottom sheet diff state.
func (s *ApprovalsState) Sheet() DiffSheet {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sheet
}

// CloseDiff dismisses the bottom sheet diff viewer.
func (s *ApprovalsState) CloseDiff() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sheet = DiffSheet{}
}

// swipeAction maps a drag offset to an approval outcome.
func swipeAction(offset, threshold float64) ApprovalAction {
	if threshold <= 0 {
		threshold = SwipeCommitThreshold
	}
	switch {
	case offset >= threshold:
		return ApprovalApprove
	case offset <= -threshold:
		return ApprovalReject
	default:
		return ApprovalCancel
	}
}

// indexOfCard returns the queue index of a card id, or -1.
func indexOfCard(cards []protocol.ApprovalCard, cardID string) int {
	for i, card := range cards {
		if card.ID == cardID {
			return i
		}
	}
	return -1
}

// containsCard reports whether a card id is in the queue.
func containsCard(cards []protocol.ApprovalCard, cardID string) bool {
	return indexOfCard(cards, cardID) >= 0
}

// removeCard returns the queue without the card at index.
func removeCard(cards []protocol.ApprovalCard, index int) []protocol.ApprovalCard {
	remaining := make([]protocol.ApprovalCard, 0, len(cards)-1)
	remaining = append(remaining, cards[:index]...)
	remaining = append(remaining, cards[index+1:]...)
	return remaining
}
