package gateway

import (
	"errors"
	"sync"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Read model event kinds accepted by ReadModelStore.Apply.
const (
	EventKindNotificationBadge = "notification_badge"
	EventKindUsageSnapshot     = "usage_snapshot"
	EventKindPlanHexMap        = "plan_hex_map"
)

// ReadModelEvent is the event-driven rebuild input for the UI projections.
// Exactly one payload field must be set, matching Kind.
type ReadModelEvent struct {
	Kind  string
	Badge *protocol.NotificationBadgeState
	Usage *protocol.UsageAndContextSnapshot
	Plan  *protocol.PlanHexMapSnapshot
}

// ReadModelStore holds the three UI-only projections used by the desktop and
// mobile shells. Updates are validated against the protocol contracts and
// deep-copied in and out, so callers can never mutate stored state by
// retaining a slice or map. Safe for concurrent use.
type ReadModelStore struct {
	mu    sync.RWMutex
	badge *protocol.NotificationBadgeState
	usage map[string]protocol.UsageAndContextSnapshot
	plans map[string]protocol.PlanHexMapSnapshot
	// projectPlans names the snapshot each project shows, together with the
	// order it was stored in, so a map can be read by project and the project
	// that changed last can be read without naming one.
	projectPlans map[string]projectPlan
	// seq counts the snapshots stored so far. A newer snapshot always carries a
	// higher number, so the last one to arrive is known without trusting the
	// clocks of two rebuilds to be ordered.
	seq uint64
}

// projectPlan is the hex map one project showed when it was stored last.
type projectPlan struct {
	planID string
	seq    uint64
}

// NewReadModelStore returns an empty store.
func NewReadModelStore() *ReadModelStore {
	return &ReadModelStore{
		usage:        make(map[string]protocol.UsageAndContextSnapshot),
		plans:        make(map[string]protocol.PlanHexMapSnapshot),
		projectPlans: make(map[string]projectPlan),
	}
}

// --- NotificationBadgeState ---

// SetNotificationBadge validates and stores the badge projection.
func (s *ReadModelStore) SetNotificationBadge(state protocol.NotificationBadgeState) error {
	if err := state.Validate(); err != nil {
		return err
	}
	cp := cloneBadge(state)
	s.mu.Lock()
	s.badge = &cp
	s.mu.Unlock()
	return nil
}

// NotificationBadge returns the current badge projection, if any.
func (s *ReadModelStore) NotificationBadge() (protocol.NotificationBadgeState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.badge == nil {
		return protocol.NotificationBadgeState{}, false
	}
	return cloneBadge(*s.badge), true
}

// --- UsageAndContextSnapshot ---

// SetUsageSnapshot validates and stores the usage projection for its session.
func (s *ReadModelStore) SetUsageSnapshot(snap protocol.UsageAndContextSnapshot) error {
	if err := snap.Validate(); err != nil {
		return err
	}
	cp := cloneUsage(snap)
	s.mu.Lock()
	s.usage[cp.SessionID] = cp
	s.mu.Unlock()
	return nil
}

// UsageSnapshot returns the usage projection for a session, if any.
func (s *ReadModelStore) UsageSnapshot(sessionID string) (protocol.UsageAndContextSnapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap, ok := s.usage[sessionID]
	if !ok {
		return protocol.UsageAndContextSnapshot{}, false
	}
	return cloneUsage(snap), true
}

// ForgetUsageSnapshot drops what one session reported about its usage. A deleted
// session keeps no quota reading behind it: the projection answers "how much of
// the window does this session use", and a session that is gone uses nothing.
func (s *ReadModelStore) ForgetUsageSnapshot(sessionID string) {
	if s == nil || sessionID == "" {
		return
	}
	s.mu.Lock()
	delete(s.usage, sessionID)
	s.mu.Unlock()
}

// --- PlanHexMapSnapshot ---

// SetPlanHexMap validates and stores the hex map projection for its plan and
// makes it the map of its project.
func (s *ReadModelStore) SetPlanHexMap(snap protocol.PlanHexMapSnapshot) error {
	if err := snap.Validate(); err != nil {
		return err
	}
	cp := clonePlan(snap)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.plans == nil {
		s.plans = make(map[string]protocol.PlanHexMapSnapshot)
	}
	if s.projectPlans == nil {
		s.projectPlans = make(map[string]projectPlan)
	}
	s.plans[cp.PlanID] = cp
	s.seq++
	s.projectPlans[cp.ProjectID] = projectPlan{planID: cp.PlanID, seq: s.seq}
	return nil
}

// PlanHexMap returns the hex map projection for a plan, if any.
func (s *ReadModelStore) PlanHexMap(planID string) (protocol.PlanHexMapSnapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap, ok := s.plans[planID]
	if !ok {
		return protocol.PlanHexMapSnapshot{}, false
	}
	return clonePlan(snap), true
}

// ActivePlanHexMap returns the hex map projection of one project: the map that
// project shows, or the map of the project that changed last when projectID is
// empty. It is how a shell reads the map it is about to follow, before the
// first update of the event stream arrives.
func (s *ReadModelStore) ActivePlanHexMap(projectID string) (protocol.PlanHexMapSnapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	planID, _ := s.activePlanLocked(projectID)
	if planID == "" {
		return protocol.PlanHexMapSnapshot{}, false
	}
	snap, ok := s.plans[planID]
	if !ok {
		return protocol.PlanHexMapSnapshot{}, false
	}
	return clonePlan(snap), true
}

// activePlanLocked names the plan a project shows and the order it was stored
// in. The caller holds the lock.
func (s *ReadModelStore) activePlanLocked(projectID string) (string, uint64) {
	if projectID != "" {
		entry := s.projectPlans[projectID]
		return entry.planID, entry.seq
	}
	var (
		planID string
		latest uint64
	)
	for _, entry := range s.projectPlans {
		if planID == "" || entry.seq > latest {
			planID, latest = entry.planID, entry.seq
		}
	}
	return planID, latest
}

// Apply rebuilds projections from a single event. Unknown kinds and events
// whose payload does not match the kind are rejected.
func (s *ReadModelStore) Apply(ev ReadModelEvent) error {
	switch ev.Kind {
	case EventKindNotificationBadge:
		if ev.Badge == nil {
			return errors.New("gateway: notification badge event requires a badge payload")
		}
		return s.SetNotificationBadge(*ev.Badge)
	case EventKindUsageSnapshot:
		if ev.Usage == nil {
			return errors.New("gateway: usage snapshot event requires a usage payload")
		}
		return s.SetUsageSnapshot(*ev.Usage)
	case EventKindPlanHexMap:
		if ev.Plan == nil {
			return errors.New("gateway: plan hex map event requires a plan payload")
		}
		return s.SetPlanHexMap(*ev.Plan)
	default:
		return errors.New("gateway: unknown read model event kind " + ev.Kind)
	}
}

func cloneCountMap(in map[string]int64) map[string]int64 {
	if in == nil {
		return nil
	}
	out := make(map[string]int64, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneBadge(in protocol.NotificationBadgeState) protocol.NotificationBadgeState {
	out := in
	out.ByDomain = cloneCountMap(in.ByDomain)
	out.ByProject = cloneCountMap(in.ByProject)
	out.ByChannel = cloneCountMap(in.ByChannel)
	return out
}

func cloneUsage(in protocol.UsageAndContextSnapshot) protocol.UsageAndContextSnapshot {
	out := in
	if in.Quotas != nil {
		out.Quotas = make([]protocol.QuotaBucket, len(in.Quotas))
		copy(out.Quotas, in.Quotas)
	}
	if in.Git != nil {
		git := *in.Git
		out.Git = &git
	}
	return out
}

func clonePlan(in protocol.PlanHexMapSnapshot) protocol.PlanHexMapSnapshot {
	out := in
	if in.Tiles != nil {
		out.Tiles = make([]protocol.HexTile, len(in.Tiles))
		copy(out.Tiles, in.Tiles)
		for i := range out.Tiles {
			if out.Tiles[i].Bee != nil {
				bee := *out.Tiles[i].Bee
				out.Tiles[i].Bee = &bee
			}
		}
	}
	if in.ActiveBees != nil {
		out.ActiveBees = make([]protocol.WorkBeeInstance, len(in.ActiveBees))
		copy(out.ActiveBees, in.ActiveBees)
	}
	return out
}
