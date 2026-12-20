package protocol

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// MaxUIActionValues caps how many form values one UIActionEvent may carry.
const MaxUIActionValues = 64

// UISurfaceKind identifies the surface a GenUI artifact is rendered into.
type UISurfaceKind string

const (
	// UISurfaceInline renders inside the transcript of a conversation turn.
	UISurfaceInline UISurfaceKind = "inline"
	// UISurfaceEphemeralSurface renders into a transient side surface.
	UISurfaceEphemeralSurface UISurfaceKind = "ephemeral_surface"
	// UISurfaceHexPopover renders into the popover anchored on a plan hex tile.
	UISurfaceHexPopover UISurfaceKind = "hex_popover"
	// UISurfaceKanbanInspector renders into the kanban card inspector panel.
	UISurfaceKanbanInspector UISurfaceKind = "kanban_inspector"
	// UISurfaceSpotWidget renders into a compact dashboard widget.
	UISurfaceSpotWidget UISurfaceKind = "spot_widget"
	// UISurfaceNotificationAction renders into an actionable notification.
	UISurfaceNotificationAction UISurfaceKind = "notification_action"
)

var uiSurfaceKinds = newEnumSet("surfaceKind",
	UISurfaceInline, UISurfaceEphemeralSurface, UISurfaceHexPopover,
	UISurfaceKanbanInspector, UISurfaceSpotWidget, UISurfaceNotificationAction)

// UISurfaceKindValues returns every defined surface kind.
func UISurfaceKindValues() []UISurfaceKind { return uiSurfaceKinds.Values() }

// IsValid reports whether k is a defined surface kind.
func (k UISurfaceKind) IsValid() bool { return uiSurfaceKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined surface kind.
func (k UISurfaceKind) Validate() error { return uiSurfaceKinds.Validate(k) }

// UIActionTarget classifies how the host resolves a dispatched UI action. The
// domain is a closed whitelist: an action either replies to the agent, records
// an approval decision, or navigates the client.
type UIActionTarget string

const (
	// UIActionTargetAgentReply feeds the action back to the owning agent turn.
	UIActionTargetAgentReply UIActionTarget = "agent_reply"
	// UIActionTargetApprovalDecision records a human approval or rejection.
	UIActionTargetApprovalDecision UIActionTarget = "approval_decision"
	// UIActionTargetUINavigate asks the client to navigate to a surface.
	UIActionTargetUINavigate UIActionTarget = "ui_navigate"
)

var uiActionTargets = newEnumSet("target",
	UIActionTargetAgentReply, UIActionTargetApprovalDecision, UIActionTargetUINavigate)

// UIActionTargetValues returns every defined action target.
func UIActionTargetValues() []UIActionTarget { return uiActionTargets.Values() }

// IsValid reports whether t is a defined action target.
func (t UIActionTarget) IsValid() bool { return uiActionTargets.IsValid(t) }

// Validate returns a *ValidationError when t is not a defined action target.
func (t UIActionTarget) Validate() error { return uiActionTargets.Validate(t) }

// UIResolvedAction binds an action id used inside an artifact tree to the target
// that handles it. ResolvedActions of an artifact is the closed set of actions
// the artifact exposes, and every action id a node of the tree dispatches must
// belong to it. The Host enforces that binding when it serves the artifact and
// when it accepts a UIActionEvent; the protocol validates the two lists
// structurally and does not cross-check the tree against them.
type UIResolvedAction struct {
	ActionID             string         `json:"actionId"`
	Target               UIActionTarget `json:"target"`
	Label                string         `json:"label,omitempty"`
	RequiresConfirmation bool           `json:"requiresConfirmation,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field.
func (a UIResolvedAction) Validate() error {
	var v ValidationError
	requireField(&v, "actionId", a.ActionID)
	uiActionTargets.collect(&v, "target", a.Target)
	if err := strictTextError(a.Label); err != nil {
		v.add("label", err.Error())
	}
	return v.err()
}

// UIArtifact is one revision of a GenUI surface: the declarative tree plus the
// ownership, routing and lifetime metadata the host needs to serve it. Revision
// increases by one whenever the tree or ResolvedActions change.
type UIArtifact struct {
	ID              string             `json:"id"`
	SurfaceKind     UISurfaceKind      `json:"surfaceKind"`
	ProjectID       string             `json:"projectId"`
	SessionID       string             `json:"sessionId"`
	TurnID          string             `json:"turnId,omitempty"`
	WorkID          string             `json:"workId,omitempty"`
	OwnerActor      string             `json:"ownerActor"`
	OwnerTier       AgentTier          `json:"ownerTier"`
	Title           string             `json:"title"`
	Revision        int                `json:"revision"`
	Tree            DeclarativeUINode  `json:"tree"`
	ResolvedActions []UIResolvedAction `json:"resolvedActions,omitempty"`
	TTLSeconds      int                `json:"ttlSeconds,omitempty"`
	CreatedAt       time.Time          `json:"createdAt"`
	UpdatedAt       time.Time          `json:"updatedAt"`
}

// Validate returns a *ValidationError describing every invalid field. The tree
// is validated with ValidateUITree and resolved action ids must be unique. It
// does not cross-check the action ids used in the tree against ResolvedActions:
// that binding belongs to the Host, so a producer can validate a partially
// resolved tree on its own.
func (a UIArtifact) Validate() error {
	var v ValidationError
	requireField(&v, "id", a.ID)
	uiSurfaceKinds.collect(&v, "surfaceKind", a.SurfaceKind)
	requireField(&v, "projectId", a.ProjectID)
	requireField(&v, "sessionId", a.SessionID)
	requireField(&v, "ownerActor", a.OwnerActor)
	agentTiers.collect(&v, "ownerTier", a.OwnerTier)
	requireField(&v, "title", a.Title)
	if err := strictTextError(a.Title); err != nil {
		v.add("title", err.Error())
	}
	requirePositive(&v, "revision", a.Revision)
	v.absorb("tree", ValidateUITree(a.Tree))
	seen := make(map[string]int, len(a.ResolvedActions))
	for i, action := range a.ResolvedActions {
		v.absorb(fmt.Sprintf("resolvedActions[%d]", i), action.Validate())
		id := strings.TrimSpace(action.ActionID)
		if id == "" {
			continue
		}
		if first, taken := seen[id]; taken {
			v.add(fmt.Sprintf("resolvedActions[%d].actionId", i),
				fmt.Sprintf("duplicates the action id of resolvedActions[%d] (got %q)", first, id))
			continue
		}
		seen[id] = i
	}
	requireNonNegative(&v, "ttlSeconds", a.TTLSeconds)
	requireTime(&v, "createdAt", a.CreatedAt)
	requireTime(&v, "updatedAt", a.UpdatedAt)
	requireNotBefore(&v, "updatedAt", a.CreatedAt, a.UpdatedAt)
	return v.err()
}

// UIActionEvent is one user interaction raised on a rendered artifact.
// RequestID is the idempotency key: a host that receives the same RequestID
// twice resolves the action once and acknowledges both deliveries.
type UIActionEvent struct {
	RequestID       string            `json:"requestId"`
	ArtifactID      string            `json:"artifactId"`
	ArtifactVersion int               `json:"artifactVersion"`
	NodeID          string            `json:"nodeId"`
	ActionID        string            `json:"actionId"`
	Target          UIActionTarget    `json:"target"`
	Values          map[string]string `json:"values,omitempty"`
	Actor           string            `json:"actor"`
	Timestamp       time.Time         `json:"timestamp"`
}

// Validate returns a *ValidationError describing every invalid field. Artifact
// version is the artifact revision the action was raised against, target must be
// one of the three whitelisted targets, and every form value must be plain text.
func (e UIActionEvent) Validate() error {
	var v ValidationError
	requireField(&v, "requestId", e.RequestID)
	requireField(&v, "artifactId", e.ArtifactID)
	requirePositive(&v, "artifactVersion", e.ArtifactVersion)
	requireField(&v, "nodeId", e.NodeID)
	if strings.TrimSpace(e.NodeID) != e.NodeID {
		v.add("nodeId", "must not have surrounding whitespace")
	} else if len(e.NodeID) > MaxUINodeIDBytes {
		v.add("nodeId", fmt.Sprintf("is longer than %d bytes", MaxUINodeIDBytes))
	} else if err := strictTextError(e.NodeID); err != nil {
		v.add("nodeId", err.Error())
	}
	requireField(&v, "actionId", e.ActionID)
	uiActionTargets.collect(&v, "target", e.Target)
	requireField(&v, "actor", e.Actor)
	requireTime(&v, "timestamp", e.Timestamp)
	if len(e.Values) > MaxUIActionValues {
		v.add("values", fmt.Sprintf("must carry at most %d entries (got %d)", MaxUIActionValues, len(e.Values)))
	}
	for _, name := range sortedUIValueKeys(e.Values) {
		field := fmt.Sprintf("values[%q]", name)
		if err := strictTextError(name); err != nil {
			v.add(field, err.Error())
		}
		if err := strictTextError(e.Values[name]); err != nil {
			v.add(field, err.Error())
		}
	}
	return v.err()
}

// sortedUIValueKeys returns the keys of values in a deterministic order.
func sortedUIValueKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// UIActionAckStatus reports how the host resolved one UIActionEvent.
type UIActionAckStatus string

const (
	// UIActionAckDelivered marks an action the host applied immediately.
	UIActionAckDelivered UIActionAckStatus = "delivered"
	// UIActionAckQueued marks an action the host accepted for later delivery.
	UIActionAckQueued UIActionAckStatus = "queued"
	// UIActionAckAlreadyResolved marks a retry of an already applied request id.
	UIActionAckAlreadyResolved UIActionAckStatus = "already_resolved"
	// UIActionAckDenied marks an action the host refused to apply.
	UIActionAckDenied UIActionAckStatus = "denied"
	// UIActionAckSessionInactive marks an action whose session is gone.
	UIActionAckSessionInactive UIActionAckStatus = "session_inactive"
	// UIActionAckError marks an action the host failed to apply.
	UIActionAckError UIActionAckStatus = "error"
)

var uiActionAckStatuses = newEnumSet("status",
	UIActionAckDelivered, UIActionAckQueued, UIActionAckAlreadyResolved,
	UIActionAckDenied, UIActionAckSessionInactive, UIActionAckError)

// UIActionAckStatusValues returns every defined acknowledgement status.
func UIActionAckStatusValues() []UIActionAckStatus { return uiActionAckStatuses.Values() }

// IsValid reports whether s is a defined acknowledgement status.
func (s UIActionAckStatus) IsValid() bool { return uiActionAckStatuses.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined acknowledgement
// status.
func (s UIActionAckStatus) Validate() error { return uiActionAckStatuses.Validate(s) }

// UIActionAck acknowledges one UIActionEvent by the request id it carried.
// UpdatedRevision is set when applying the action produced a new artifact
// revision, and stays zero otherwise.
type UIActionAck struct {
	RequestID       string            `json:"requestId"`
	Status          UIActionAckStatus `json:"status"`
	Message         string            `json:"message,omitempty"`
	UpdatedRevision int               `json:"updatedRevision,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field. A denied
// or failed action must explain itself, so those statuses require a message.
func (a UIActionAck) Validate() error {
	var v ValidationError
	requireField(&v, "requestId", a.RequestID)
	uiActionAckStatuses.collect(&v, "status", a.Status)
	if err := strictTextError(a.Message); err != nil {
		v.add("message", err.Error())
	}
	if a.Status == UIActionAckDenied || a.Status == UIActionAckError {
		requireField(&v, "message", a.Message)
	}
	requireNonNegative(&v, "updatedRevision", a.UpdatedRevision)
	return v.err()
}

// IntellectTier grades how strongly an IntellectDirective pushes a surface.
type IntellectTier int

const (
	// IntellectTierHint is tier 0: an ambient hint a client may surface quietly.
	IntellectTierHint IntellectTier = 0
	// IntellectTierSuggestion is tier 1: a visible suggestion a client renders.
	IntellectTierSuggestion IntellectTier = 1
	// IntellectTierInterrupt is tier 2: an actionable interruption a client
	// promotes above the ordinary deck.
	IntellectTierInterrupt IntellectTier = 2
)

// IntellectTierValues returns every defined intellect tier.
func IntellectTierValues() []IntellectTier {
	return []IntellectTier{IntellectTierHint, IntellectTierSuggestion, IntellectTierInterrupt}
}

// IsValid reports whether t is a defined intellect tier.
func (t IntellectTier) IsValid() bool {
	switch t {
	case IntellectTierHint, IntellectTierSuggestion, IntellectTierInterrupt:
		return true
	default:
		return false
	}
}

// Validate returns a *ValidationError when t is not a defined intellect tier.
func (t IntellectTier) Validate() error {
	var v ValidationError
	if !t.IsValid() {
		v.add("tier", fmt.Sprintf("must be one of [0, 1, 2] (got %d)", int(t)))
	}
	return v.err()
}

// IntellectTargetArea names the surface area a directive addresses.
type IntellectTargetArea string

const (
	// IntellectAreaDeck addresses the agent deck.
	IntellectAreaDeck IntellectTargetArea = "deck"
	// IntellectAreaHexMap addresses the plan hex map.
	IntellectAreaHexMap IntellectTargetArea = "hexmap"
	// IntellectAreaKanban addresses the kanban board.
	IntellectAreaKanban IntellectTargetArea = "kanban"
	// IntellectAreaUsage addresses the usage panel.
	IntellectAreaUsage IntellectTargetArea = "usage"
	// IntellectAreaNotifications addresses the notification surface.
	IntellectAreaNotifications IntellectTargetArea = "notifications"
)

var intellectTargetAreas = newEnumSet("targetArea",
	IntellectAreaDeck, IntellectAreaHexMap, IntellectAreaKanban,
	IntellectAreaUsage, IntellectAreaNotifications)

// IntellectTargetAreaValues returns every defined target area.
func IntellectTargetAreaValues() []IntellectTargetArea { return intellectTargetAreas.Values() }

// IsValid reports whether a is a defined target area.
func (a IntellectTargetArea) IsValid() bool { return intellectTargetAreas.IsValid(a) }

// Validate returns a *ValidationError when a is not a defined target area.
func (a IntellectTargetArea) Validate() error { return intellectTargetAreas.Validate(a) }

// IntellectDirective is one Intellect UI nudge produced by a rule. DedupeKey
// identifies the underlying observation so repeated evaluations of one rule
// collapse into a single directive, and ExpiresAt bounds how long it applies.
type IntellectDirective struct {
	ID         string              `json:"id"`
	ProjectID  string              `json:"projectId"`
	Tier       IntellectTier       `json:"tier"`
	RuleID     string              `json:"ruleId"`
	Priority   Priority            `json:"priority"`
	TargetArea IntellectTargetArea `json:"targetArea"`
	Action     string              `json:"action"`
	Reason     string              `json:"reason"`
	DedupeKey  string              `json:"dedupeKey"`
	ExpiresAt  time.Time           `json:"expiresAt"`
}

// Validate returns a *ValidationError describing every invalid field.
func (d IntellectDirective) Validate() error {
	var v ValidationError
	requireField(&v, "id", d.ID)
	requireField(&v, "projectId", d.ProjectID)
	if !d.Tier.IsValid() {
		v.add("tier", fmt.Sprintf("must be one of [0, 1, 2] (got %d)", int(d.Tier)))
	}
	requireField(&v, "ruleId", d.RuleID)
	priorities.collect(&v, "priority", d.Priority)
	intellectTargetAreas.collect(&v, "targetArea", d.TargetArea)
	requireField(&v, "action", d.Action)
	if err := strictTextError(d.Action); err != nil {
		v.add("action", err.Error())
	}
	requireField(&v, "reason", d.Reason)
	if err := strictTextError(d.Reason); err != nil {
		v.add("reason", err.Error())
	}
	requireField(&v, "dedupeKey", d.DedupeKey)
	requireTime(&v, "expiresAt", d.ExpiresAt)
	return v.err()
}
