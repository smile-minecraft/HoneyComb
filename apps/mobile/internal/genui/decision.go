package genui

import (
	"errors"
	"sort"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// MaxDecisionCards is the number of decision cards the phone aggregates. The
// Approvals and Bots screens show the most urgent cards a human has to settle,
// never more than this.
const MaxDecisionCards = 3

// DecisionCard is one agent-generated card that waits for a human decision.
type DecisionCard struct {
	// ArtifactID names the card.
	ArtifactID string
	// Title is the headline of the card.
	Title string
	// ApprovalID and NodeID name the approval of the card.
	ApprovalID string
	NodeID     string
	// Risk grades how dangerous the guarded action is.
	Risk protocol.ApprovalRisk
	// Status is the status the artifact itself carries.
	Status protocol.ApprovalStatus
	// Summary explains the approval in one line.
	Summary string
	// Decision is the decision the phone previewed while its action is in
	// flight; it is empty when no decision is in flight.
	Decision protocol.ApprovalStatus
	// Pending reports whether a decision on the approval is in flight.
	Pending bool
}

// score ranks how urgent the card is: a high risk approval outranks a low risk
// one, and a card the broker raised as a notification outranks a quiet widget.
func (c DecisionCard) score(artifact protocol.UIArtifact) int {
	score := riskScore(c.Risk) * 10
	score += surfaceScore(artifact.SurfaceKind)
	return score
}

// riskScore ranks an approval risk.
func riskScore(risk protocol.ApprovalRisk) int {
	switch risk {
	case protocol.ApprovalRiskHigh:
		return 3
	case protocol.ApprovalRiskMedium:
		return 2
	default:
		return 1
	}
}

// surfaceScore ranks the surface the broker chose, most urgent first.
func surfaceScore(kind protocol.UISurfaceKind) int {
	switch kind {
	case protocol.UISurfaceNotificationAction:
		return 5
	case protocol.UISurfaceEphemeralSurface:
		return 4
	case protocol.UISurfaceHexPopover:
		return 3
	case protocol.UISurfaceKanbanInspector:
		return 2
	case protocol.UISurfaceInline:
		return 1
	default:
		return 0
	}
}

// decisionCache memoises the aggregated cards between two mutations of the
// store, so repainting the bottom tab bar does not re-walk every artifact tree
// on every frame. Every mutation of the artifacts or of the previewed decisions
// invalidates it.
type decisionCache struct {
	valid bool
	limit int
	cards []DecisionCard
}

// invalidate drops the memoised cards.
func (c *decisionCache) invalidate() {
	c.valid = false
	c.cards = nil
}

// DecisionCards returns up to limit cards that need a human decision, the most
// urgent first. The limit is clamped to 1..MaxDecisionCards, so the screens
// never drop the whole section nor show an endless list.
func (s *Store) DecisionCards(limit int) []DecisionCard {
	if limit < 1 {
		limit = 1
	}
	if limit > MaxDecisionCards {
		limit = MaxDecisionCards
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.decisions.valid && s.decisions.limit == limit {
		return append([]DecisionCard(nil), s.decisions.cards...)
	}
	type candidate struct {
		card  DecisionCard
		score int
		order int
	}
	candidates := make([]candidate, 0, len(s.order))
	for index, id := range s.order {
		state, ok := s.artifacts[id]
		if !ok {
			continue
		}
		for _, node := range approvalNodes(state.artifact.Tree) {
			props, err := DecodeApproval(node)
			if err != nil || props.Status != protocol.ApprovalStatusPending {
				continue
			}
			decision, previewed := state.decisions[props.ApprovalID]
			card := DecisionCard{
				ArtifactID: state.artifact.ID,
				Title:      state.artifact.Title,
				ApprovalID: props.ApprovalID,
				NodeID:     node.ID,
				Risk:       props.Risk,
				Status:     props.Status,
				Summary:    props.Summary,
			}
			if previewed {
				card.Decision = decision
				card.Pending = true
			}
			candidates = append(candidates, candidate{
				card:  card,
				score: card.score(state.artifact),
				order: index,
			})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].order < candidates[j].order
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	cards := make([]DecisionCard, 0, len(candidates))
	for _, item := range candidates {
		cards = append(cards, item.card)
	}
	s.decisions.valid = true
	s.decisions.limit = limit
	s.decisions.cards = append([]DecisionCard(nil), cards...)
	return cards
}

// approvalIDOfNode returns the approval id the node carries, or the empty
// string when the artifact holds no approval with that id.
func approvalIDOfNode(root protocol.DeclarativeUINode, nodeID string) string {
	node, ok := protocol.FindUINode(&root, nodeID)
	if !ok || node.Type != protocol.UINodeApproval {
		return ""
	}
	props, err := DecodeApproval(*node)
	if err != nil {
		return ""
	}
	return props.ApprovalID
}

// approvalNodes lists the approval nodes of a tree in document order.
func approvalNodes(root protocol.DeclarativeUINode) []protocol.DeclarativeUINode {
	var out []protocol.DeclarativeUINode
	var walk func(node protocol.DeclarativeUINode)
	walk = func(node protocol.DeclarativeUINode) {
		if node.Type == protocol.UINodeApproval {
			out = append(out, node)
		}
		for _, child := range node.Children {
			walk(child)
		}
	}
	walk(root)
	return out
}

// settleDecisions drops the optimistic preview of an approval that the
// artifact no longer shows as pending: the broker's own revision is the
// authority, and a preview must never outlive it.
func (s *Store) settleDecisions(state *artifactState) {
	if len(state.decisions) == 0 {
		return
	}
	pending := map[string]protocol.ApprovalStatus{}
	for _, node := range approvalNodes(state.artifact.Tree) {
		props, err := DecodeApproval(node)
		if err != nil {
			continue
		}
		pending[props.ApprovalID] = props.Status
	}
	for approvalID := range state.decisions {
		if status, ok := pending[approvalID]; !ok || status != protocol.ApprovalStatusPending {
			delete(state.decisions, approvalID)
		}
	}
}

// IsResync reports whether an error asks the caller for a fresh snapshot.
func IsResync(err error) bool {
	return errors.Is(err, ErrResyncRequired)
}
