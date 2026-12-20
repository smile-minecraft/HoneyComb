package bot

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Authorizer is the allowlist of human actor ids allowed to press the approval
// buttons of a card. It is fail-closed: an adapter with no allowlisted actor
// refuses every press, which is what keeps an unknown guild member or a random
// Telegram account from approving work.
type Authorizer struct {
	mu    sync.RWMutex
	allow map[string]map[string]struct{}
}

// NewAuthorizer returns an allowlist that permits nobody until actors are added.
func NewAuthorizer() *Authorizer {
	return &Authorizer{allow: make(map[string]map[string]struct{})}
}

// Allow adds actor ids to the allowlist of one adapter. Empty ids are rejected.
func (a *Authorizer) Allow(adapter string, actorIDs ...string) error {
	if a == nil {
		return fmt.Errorf("%w: authorizer is nil", ErrNoAuthorizer)
	}
	name := strings.TrimSpace(adapter)
	if name == "" {
		return fmt.Errorf("%w: adapter is required", ErrNoAuthorizer)
	}
	cleaned := make([]string, 0, len(actorIDs))
	for _, id := range actorIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			return fmt.Errorf("%w: actor id is empty", ErrUnauthorized)
		}
		cleaned = append(cleaned, trimmed)
	}
	if len(cleaned) == 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	set, ok := a.allow[name]
	if !ok {
		set = make(map[string]struct{}, len(cleaned))
		a.allow[name] = set
	}
	for _, id := range cleaned {
		set[id] = struct{}{}
	}
	return nil
}

// Allowed reports whether the actor may press buttons on the adapter. An empty
// or unknown actor is never allowed.
func (a *Authorizer) Allowed(adapter, actorID string) bool {
	if a == nil {
		return false
	}
	name := strings.TrimSpace(adapter)
	actor := strings.TrimSpace(actorID)
	if name == "" || actor == "" {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	set, ok := a.allow[name]
	if !ok {
		return false
	}
	_, allowed := set[actor]
	return allowed
}

// Actors lists the allowlisted actor ids of one adapter in sorted order.
func (a *Authorizer) Actors(adapter string) []string {
	if a == nil {
		return nil
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	set, ok := a.allow[strings.TrimSpace(adapter)]
	if !ok {
		return nil
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// AuditEvent is one authorization decision of the gateway.
type AuditEvent struct {
	// At is the time the decision was taken.
	At time.Time `json:"at"`
	// Adapter is the adapter that received the press.
	Adapter string `json:"adapter"`
	// ActorID is the human that pressed the button.
	ActorID string `json:"actorId"`
	// Kind, CardID and Action name the button that was pressed.
	Kind   CardKind `json:"cardKind,omitempty"`
	CardID string   `json:"cardId,omitempty"`
	Action Action   `json:"action,omitempty"`
	// Source names the envelope the press arrived on: AuditSourceCard for the
	// four fixed cards, AuditSourceGenUI for a declarative GenUI card. An empty
	// source is a card press.
	Source string `json:"source,omitempty"`
	// ArtifactID and ActionID name the GenUI artifact and action of a GenUI
	// press.
	ArtifactID string `json:"artifactId,omitempty"`
	ActionID   string `json:"actionId,omitempty"`
	// Authorized reports the decision.
	Authorized bool `json:"authorized"`
	// Reason explains a refusal.
	Reason string `json:"reason,omitempty"`
}

// The press sources an AuditEvent names.
const (
	// AuditSourceCard is a press on one of the four fixed cards.
	AuditSourceCard = "card"
	// AuditSourceGenUI is a press on a declarative GenUI card.
	AuditSourceGenUI = "genui"
)

// AuditLog keeps the authorization decisions of a gateway in memory, bounded to
// the newest entries so a long running daemon cannot grow without limit.
type AuditLog struct {
	mu     sync.Mutex
	limit  int
	events []AuditEvent
}

// NewAuditLog returns an audit log that keeps at most limit decisions. A limit
// below one selects defaultAuditLimit.
func NewAuditLog(limit int) *AuditLog {
	if limit <= 0 {
		limit = defaultAuditLimit
	}
	return &AuditLog{limit: limit}
}

// defaultAuditLimit is the number of decisions an unbounded log keeps.
const defaultAuditLimit = 512

// Record appends one decision, dropping the oldest when the log is full.
func (l *AuditLog) Record(ev AuditEvent) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, ev)
	if len(l.events) > l.limit {
		l.events = append([]AuditEvent(nil), l.events[len(l.events)-l.limit:]...)
	}
}

// Events returns a copy of the recorded decisions, oldest first.
func (l *AuditLog) Events() []AuditEvent {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]AuditEvent(nil), l.events...)
}

// Len reports how many decisions the log holds.
func (l *AuditLog) Len() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.events)
}
