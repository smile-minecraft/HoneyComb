package work

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Lease bounds. A claim carries a lease that defaults to five minutes; the
// holder renews it by claiming again, and other workers may only take the work
// over once the lease has expired.
const (
	defaultLeaseTTL = 300 * time.Second
	minLeaseTTL     = time.Second
	maxLeaseTTL     = 86400 * time.Second
)

// transitionTable lists every legal status change. Terminal states have no
// outgoing edges, and done is only reachable through CompleteWork.
var transitionTable = map[Status][]Status{
	StatusOpen:       {StatusInProgress, StatusBlocked, StatusCancelled},
	StatusInProgress: {StatusOpen, StatusBlocked, StatusReview, StatusCancelled},
	StatusBlocked:    {StatusOpen, StatusInProgress, StatusCancelled},
	StatusReview:     {StatusInProgress, StatusBlocked, StatusCancelled},
	StatusDone:       {},
	StatusCancelled:  {},
}

// allowedTransition reports whether the state machine accepts from -> to.
func allowedTransition(from, to Status) bool {
	for _, candidate := range transitionTable[from] {
		if candidate == to {
			return true
		}
	}
	return false
}

// claimOutcome describes how a claim gate resolved.
type claimOutcome struct {
	owner     string
	renewal   bool
	takeover  bool
	previous  Status
	leaseTill time.Time
}

// applyTransition validates and performs the requested status change, running
// the gate that guards it. When the request carries no status, a plain
// work.updated event is emitted so subscribers still observe the change.
func (s *Service) applyTransition(ctx context.Context, tx *sql.Tx, w *Work, in UpdateInput, actor string, now time.Time, evidence []Evidence) error {
	if in.Status == nil {
		return s.appendEvent(ctx, tx, w, EventWorkUpdated, actor, "", nil, now)
	}

	current := w.Status
	target := *in.Status
	if target == current {
		return s.refreshTransition(ctx, tx, w, in, actor, now, evidence)
	}
	if !allowedTransition(current, target) {
		return newError(CodeInvalidTransition, "status transition is not allowed", map[string]any{
			"work_id": w.WorkID,
			"from":    string(current),
			"to":      string(target),
		})
	}

	switch target {
	case StatusInProgress:
		outcome, err := s.claimGate(ctx, tx, w, in, actor, now, evidence)
		if err != nil {
			return err
		}
		if current == StatusReview {
			// Rework clears the previous verdict: the next review must be an
			// independent review of the new revision.
			w.ReviewVerdict = ""
			w.ReviewedBy = ""
			w.ReviewedVersion = 0
		}
		w.Status = StatusInProgress
		eventKind := EventWorkClaimed
		if outcome.renewal {
			eventKind = EventWorkLeaseRenewed
		}
		return s.appendEvent(ctx, tx, w, eventKind, actor, w.WorkerSessionID, map[string]any{
			"previous_status":   string(current),
			"owner":             outcome.owner,
			"lease_expires_at":  formatStamp(outcome.leaseTill),
			"takeover":          outcome.takeover,
			"worktree_path":     w.WorktreePath,
			"branch_name":       w.BranchName,
			"acceptance_frozen": w.AcceptanceFrozen,
		}, now)

	case StatusReview:
		if err := s.reviewGate(ctx, w, actor, now, evidence); err != nil {
			return err
		}
		w.Status = StatusReview
		return s.appendEvent(ctx, tx, w, EventWorkStatusChanged, actor, w.WorkerSessionID, map[string]any{
			"previous_status": string(current),
		}, now)

	case StatusBlocked:
		w.Status = StatusBlocked
		return s.appendEvent(ctx, tx, w, EventWorkStatusChanged, actor, w.WorkerSessionID, map[string]any{
			"previous_status": string(current),
		}, now)

	case StatusOpen:
		previousOwner := w.Owner
		w.Status = StatusOpen
		w.Owner = ""
		w.WorkerSessionID = ""
		w.LeaseExpiresAt = nil
		return s.appendEvent(ctx, tx, w, EventWorkReleased, actor, "", map[string]any{
			"previous_status": string(current),
			"previous_owner":  previousOwner,
		}, now)

	case StatusCancelled:
		if strings.TrimSpace(w.Resolution) == "" {
			w.Resolution = "cancelled"
		}
		w.Status = StatusCancelled
		w.LeaseExpiresAt = nil
		return s.appendEvent(ctx, tx, w, EventWorkStatusChanged, actor, "", map[string]any{
			"previous_status": string(current),
			"resolution":      w.Resolution,
		}, now)

	case StatusDone:
		return newError(CodeInvalidTransition, "status done is only set by CompleteWork", map[string]any{
			"work_id": w.WorkID,
		})
	}

	return newError(CodeInvalidTransition, "status transition is not allowed", map[string]any{
		"work_id": w.WorkID,
		"from":    string(current),
		"to":      string(target),
	})
}

// refreshTransition handles a request whose target status equals the current
// status. Only an in_progress work has lease semantics to refresh; every other
// state treats the request as a plain field update.
func (s *Service) refreshTransition(ctx context.Context, tx *sql.Tx, w *Work, in UpdateInput, actor string, now time.Time, evidence []Evidence) error {
	if w.Status != StatusInProgress {
		return s.appendEvent(ctx, tx, w, EventWorkUpdated, actor, "", map[string]any{
			"status": string(w.Status),
		}, now)
	}
	outcome, err := s.claimGate(ctx, tx, w, in, actor, now, evidence)
	if err != nil {
		return err
	}
	eventKind := EventWorkLeaseRenewed
	if outcome.takeover {
		eventKind = EventWorkClaimed
	}
	return s.appendEvent(ctx, tx, w, eventKind, actor, w.WorkerSessionID, map[string]any{
		"previous_status":  string(w.Status),
		"owner":            outcome.owner,
		"lease_expires_at": formatStamp(outcome.leaseTill),
		"takeover":         outcome.takeover,
	}, now)
}

// claimGate enforces exclusive claims and lease renewal.
//
// The rules are:
//   - the first claim binds owner, worktree, branch, session and lease, and
//     freezes the acceptance criteria;
//   - a first claim is refused with DEPENDENCIES_UNSATISFIED while any
//     dependency is not done, so the dependency graph is enforced by the claim
//     itself and not only by the work_ready listing;
//   - the same owner claiming again renews the lease;
//   - another owner facing an unexpired lease is rejected with
//     WORK_ALREADY_CLAIMED;
//   - another owner facing an expired lease must pass takeover or attach
//     handoff evidence, otherwise WORK_ALREADY_CLAIMED is returned with
//     takeover_required set.
func (s *Service) claimGate(ctx context.Context, tx *sql.Tx, w *Work, in UpdateInput, actor string, now time.Time, evidence []Evidence) (claimOutcome, error) {
	owner := strings.TrimSpace(w.Owner)
	if in.Owner != nil {
		if provided := strings.TrimSpace(*in.Owner); provided != "" {
			owner = provided
		}
	}
	if owner == "" {
		owner = actor
	}
	if owner == "" {
		return claimOutcome{}, newError(CodeInvalidArgument, "owner is required to claim a work item", map[string]any{"work_id": w.WorkID})
	}

	if w.Status != StatusInProgress {
		if err := s.ensureDependenciesComplete(ctx, tx, w); err != nil {
			return claimOutcome{}, err
		}
	}

	ttl := defaultLeaseTTL
	if in.LeaseTTL != nil {
		ttl = *in.LeaseTTL
	}
	if ttl < minLeaseTTL || ttl > maxLeaseTTL {
		return claimOutcome{}, newError(CodeInvalidArgument, "lease ttl must be between 1s and 86400s", map[string]any{
			"lease_ttl_seconds": int(ttl.Seconds()),
		})
	}

	outcome := claimOutcome{
		owner:    owner,
		previous: w.Status,
		renewal:  w.Status == StatusInProgress && w.Owner == owner,
	}

	heldByOther := w.Status == StatusInProgress && strings.TrimSpace(w.Owner) != "" && w.Owner != owner
	if heldByOther {
		leaseActive := w.LeaseExpiresAt != nil && w.LeaseExpiresAt.After(now)
		if leaseActive {
			return claimOutcome{}, newError(CodeWorkAlreadyClaimed, "work item is claimed by another owner", map[string]any{
				"work_id":          w.WorkID,
				"owner":            w.Owner,
				"lease_expires_at": formatStamp(*w.LeaseExpiresAt),
			})
		}
		if !in.Takeover && !hasEvidenceKind(evidence, EvidenceHandoff) {
			return claimOutcome{}, newError(CodeWorkAlreadyClaimed, "the lease expired; takeover or handoff evidence is required", map[string]any{
				"work_id":           w.WorkID,
				"owner":             w.Owner,
				"takeover_required": true,
			})
		}
		outcome.takeover = true
	}

	leaseTill := now.Add(ttl)
	w.Owner = owner
	w.LeaseExpiresAt = &leaseTill
	w.AcceptanceFrozen = true
	outcome.leaseTill = leaseTill
	return outcome, nil
}

// ensureDependenciesComplete refuses a claim while any dependency is not done.
// A dependency whose row cannot be loaded counts as unfinished: its state
// cannot be verified, so the claim waits instead of guessing.
func (s *Service) ensureDependenciesComplete(ctx context.Context, tx dbtx, w *Work) error {
	pending := make([]string, 0, len(w.DependsOn))
	for _, dependencyID := range w.DependsOn {
		dependency, err := loadWork(ctx, tx, dependencyID)
		if err != nil {
			if !HasCode(err, CodeNotFound) {
				return err
			}
			pending = append(pending, dependencyID)
			continue
		}
		if dependency.Status != StatusDone {
			pending = append(pending, dependencyID)
		}
	}
	if len(pending) > 0 {
		return newError(CodeDependenciesUnsatisfied, "every dependency must be done before the work is claimed", map[string]any{
			"work_id":     w.WorkID,
			"unsatisfied": pending,
		})
	}
	return nil
}

// hasEvidenceKind reports whether any evidence row carries the given kind.
func hasEvidenceKind(evidence []Evidence, kind string) bool {
	for _, item := range evidence {
		if item.Kind == kind {
			return true
		}
	}
	return false
}

// rulingTopic normalises a ruling topic so that "scope_override" and
// "scope-override" are the same gate.
func rulingTopic(raw string) string {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	normalized = strings.ReplaceAll(normalized, "_", "-")
	normalized = strings.ReplaceAll(normalized, " ", "-")
	return normalized
}

// hasRuling reports whether the evidence list contains a ruling that waives
// the named topic. Callers name the topic in the details object under topic,
// scope, ruling or tag; the ruling summary is also scanned so that a short
// hand written ruling still resolves to its gate.
func hasRuling(evidence []Evidence, topic string) bool {
	wanted := rulingTopic(topic)
	for _, item := range evidence {
		if item.Kind != EvidenceRuling {
			continue
		}
		if rulingMatches(item, wanted) {
			return true
		}
	}
	return false
}

// rulingMatches reports whether one ruling evidence row waives the topic.
func rulingMatches(item Evidence, wanted string) bool {
	for _, key := range []string{"topic", "scope", "ruling", "ruling_type", "gate", "tag"} {
		if value, ok := item.Details[key]; ok {
			if rulingTopic(stringify(value)) == wanted {
				return true
			}
		}
	}
	if tags, ok := item.Details["tags"]; ok {
		for _, tag := range stringifyList(tags) {
			if rulingTopic(tag) == wanted {
				return true
			}
		}
	}
	return strings.Contains(rulingTopic(item.Summary), wanted)
}

// stringify renders a details value as text, so ruling topics and other
// free-form details fields compare equal regardless of their JSON type.
func stringify(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case []any:
		return strings.Join(stringifyList(typed), ",")
	case []string:
		return strings.Join(typed, ",")
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", typed))
	}
}

// stringifyList renders a details list value as text.
func stringifyList(value any) []string {
	switch typed := value.(type) {
	case []any:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			items = append(items, stringify(item))
		}
		return items
	case []string:
		return typed
	case string:
		return []string{typed}
	default:
		return nil
	}
}
