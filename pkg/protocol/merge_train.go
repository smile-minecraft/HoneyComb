package protocol

import (
	"fmt"
	"strings"
	"time"
)

// MergeTrainItemState is the life cycle of one pull request inside the merge
// train. A train rebases, tests and merges pull requests one batch at a time, so
// every item moves from queued through the working states to exactly one
// terminal state.
type MergeTrainItemState string

const (
	// MergeTrainStateQueued marks an item that waits for its batch to start.
	MergeTrainStateQueued MergeTrainItemState = "queued"
	// MergeTrainStateRebasing marks an item that is being rebased onto the base branch.
	MergeTrainStateRebasing MergeTrainItemState = "rebasing"
	// MergeTrainStateTesting marks an item whose checks run on the rebased branch.
	MergeTrainStateTesting MergeTrainItemState = "testing"
	// MergeTrainStateMerging marks an item that is landing on the base branch.
	MergeTrainStateMerging MergeTrainItemState = "merging"
	// MergeTrainStateMerged marks an item that landed on the base branch.
	MergeTrainStateMerged MergeTrainItemState = "merged"
	// MergeTrainStateConflict marks an item whose rebase conflicted with the base branch.
	MergeTrainStateConflict MergeTrainItemState = "conflict"
	// MergeTrainStateChecksFailed marks an item whose checks failed after the rebase.
	MergeTrainStateChecksFailed MergeTrainItemState = "checks_failed"
	// MergeTrainStateScopeViolation marks an item that touched files outside its
	// declared scope and was therefore rejected.
	MergeTrainStateScopeViolation MergeTrainItemState = "scope_violation"
	// MergeTrainStateCanceled marks an item that was withdrawn before it merged.
	MergeTrainStateCanceled MergeTrainItemState = "canceled"
)

var mergeTrainItemStates = newEnumSet("state",
	MergeTrainStateQueued, MergeTrainStateRebasing, MergeTrainStateTesting,
	MergeTrainStateMerging, MergeTrainStateMerged, MergeTrainStateConflict,
	MergeTrainStateChecksFailed, MergeTrainStateScopeViolation, MergeTrainStateCanceled)

// MergeTrainItemStateValues returns every defined merge train item state.
func MergeTrainItemStateValues() []MergeTrainItemState { return mergeTrainItemStates.Values() }

// IsValid reports whether s is a defined merge train item state.
func (s MergeTrainItemState) IsValid() bool { return mergeTrainItemStates.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined item state.
func (s MergeTrainItemState) Validate() error { return mergeTrainItemStates.Validate(s) }

// IsTerminal reports whether s ends the life of an item, so the item stays in
// the snapshot as history instead of occupying a place in the train.
func (s MergeTrainItemState) IsTerminal() bool {
	switch s {
	case MergeTrainStateMerged, MergeTrainStateConflict, MergeTrainStateChecksFailed,
		MergeTrainStateScopeViolation, MergeTrainStateCanceled:
		return true
	default:
		return false
	}
}

// IsFailure reports whether s is a terminal state that refuses the item, which
// therefore has to explain itself.
func (s MergeTrainItemState) IsFailure() bool {
	switch s {
	case MergeTrainStateConflict, MergeTrainStateChecksFailed, MergeTrainStateScopeViolation:
		return true
	default:
		return false
	}
}

// IsInFlight reports whether s is a state the train is working on right now:
// rebasing, testing or merging. A queued item waits for its batch to start, so
// it does not occupy the batch, and a terminal item is history.
func (s MergeTrainItemState) IsInFlight() bool {
	switch s {
	case MergeTrainStateRebasing, MergeTrainStateTesting, MergeTrainStateMerging:
		return true
	default:
		return false
	}
}

// MergeMethod is how a pull request lands on the base branch.
type MergeMethod string

const (
	// MergeMethodSquash squashes the pull request into one commit.
	MergeMethodSquash MergeMethod = "squash"
	// MergeMethodMerge keeps the pull request commits behind a merge commit.
	MergeMethodMerge MergeMethod = "merge"
	// MergeMethodRebase replays the pull request commits onto the base branch.
	MergeMethodRebase MergeMethod = "rebase"
)

var mergeMethods = newEnumSet("mergeMethod",
	MergeMethodSquash, MergeMethodMerge, MergeMethodRebase)

// MergeMethodValues returns every defined merge method.
func MergeMethodValues() []MergeMethod { return mergeMethods.Values() }

// IsValid reports whether m is a defined merge method.
func (m MergeMethod) IsValid() bool { return mergeMethods.IsValid(m) }

// Validate returns a *ValidationError when m is not a defined merge method.
func (m MergeMethod) Validate() error { return mergeMethods.Validate(m) }

// Merge train defaults and bounds.
const (
	// DefaultMergeTrainMaxBatchSize is how many pull requests a train handles at
	// the same time when nothing else is configured.
	DefaultMergeTrainMaxBatchSize = 6
	// MinMergeTrainMaxBatchSize is the smallest accepted batch size.
	MinMergeTrainMaxBatchSize = 1
	// MaxMergeTrainMaxBatchSize is the largest accepted batch size. A larger batch
	// would keep the base branch busy for too long.
	MaxMergeTrainMaxBatchSize = 32
	// DefaultMergeMethod is how a train lands each pull request.
	DefaultMergeMethod = MergeMethodSquash
	// DefaultDeleteBranchAfterMerge removes the head branch once the pull request
	// has merged.
	DefaultDeleteBranchAfterMerge = true
	// DefaultRebaseTimeoutSeconds is how long one rebase may run before the item
	// fails (10 minutes).
	DefaultRebaseTimeoutSeconds = 600
)

// MergeTrainPolicy is how a merge train batches and lands pull requests.
//
// Every numeric field treats zero as "use the default", so a value decoded from
// JSON keeps the defaults for the keys it omitted. DeleteBranchAfterMerge is an
// optional boolean so a value decoded from JSON can still be told apart from an
// explicit false: a nil pointer means "unset", which resolves to true.
// DefaultMergeTrainPolicy and Normalize fill the default, and the
// DeleteBranchAfterMergeEnabled reader resolves it without a nil check.
type MergeTrainPolicy struct {
	// MaxBatchSize is how many pull requests the train rebases, tests and merges
	// at once. Zero means DefaultMergeTrainMaxBatchSize; a size above
	// MaxMergeTrainMaxBatchSize is clamped down by Normalize.
	MaxBatchSize int `json:"maxBatchSize"`
	// MergeMethod is how each pull request lands on the base branch. Empty means
	// DefaultMergeMethod.
	MergeMethod MergeMethod `json:"mergeMethod,omitempty"`
	// DeleteBranchAfterMerge removes the head branch once the pull request has
	// merged. Nil means DefaultDeleteBranchAfterMerge.
	DeleteBranchAfterMerge *bool `json:"deleteBranchAfterMerge,omitempty"`
	// RebaseTimeoutSeconds is how long one rebase may run before the item fails.
	// Zero means DefaultRebaseTimeoutSeconds.
	RebaseTimeoutSeconds int `json:"rebaseTimeoutSeconds"`
}

// DefaultMergeTrainPolicy returns the policy used when nothing is configured:
// batches of DefaultMergeTrainMaxBatchSize, squashed merges, the head branch
// deleted after merging, and a DefaultRebaseTimeoutSeconds rebase budget.
func DefaultMergeTrainPolicy() MergeTrainPolicy {
	return MergeTrainPolicy{
		MaxBatchSize:           DefaultMergeTrainMaxBatchSize,
		MergeMethod:            DefaultMergeMethod,
		DeleteBranchAfterMerge: boolPointer(DefaultDeleteBranchAfterMerge),
		RebaseTimeoutSeconds:   DefaultRebaseTimeoutSeconds,
	}
}

// DeleteBranchAfterMergeEnabled reports whether the head branch is deleted once
// a pull request has merged. An unset flag means on.
func (p MergeTrainPolicy) DeleteBranchAfterMergeEnabled() bool {
	if p.DeleteBranchAfterMerge == nil {
		return DefaultDeleteBranchAfterMerge
	}
	return *p.DeleteBranchAfterMerge
}

// Normalize returns a copy of p with every unset option replaced by its default
// and every batch size above the ceiling clamped down to MaxMergeTrainMaxBatchSize,
// so a train never merges more pull requests at once than the ceiling allows. A
// batch size below the minimum and an unknown merge method are left untouched for
// Validate to report instead of being guessed at.
func (p MergeTrainPolicy) Normalize() MergeTrainPolicy {
	switch {
	case p.MaxBatchSize == 0:
		p.MaxBatchSize = DefaultMergeTrainMaxBatchSize
	case p.MaxBatchSize > MaxMergeTrainMaxBatchSize:
		p.MaxBatchSize = MaxMergeTrainMaxBatchSize
	}
	if p.MergeMethod == "" {
		p.MergeMethod = DefaultMergeMethod
	}
	if p.RebaseTimeoutSeconds == 0 {
		p.RebaseTimeoutSeconds = DefaultRebaseTimeoutSeconds
	}
	p.DeleteBranchAfterMerge = boolPointer(p.DeleteBranchAfterMergeEnabled())
	return p
}

// Validate returns a *ValidationError describing every invalid merge train
// policy. The policy is validated in its normalized form, so an unset option is
// accepted as its default and an oversized batch is accepted at the ceiling. A
// batch size below the minimum, an unknown merge method and a rebase timeout
// outside MinResourceSeconds..MaxResourceSeconds are rejected.
func (p MergeTrainPolicy) Validate() error {
	var v ValidationError
	n := p.Normalize()

	checkBoundedInt(&v, "maxBatchSize", n.MaxBatchSize,
		MinMergeTrainMaxBatchSize, MaxMergeTrainMaxBatchSize)
	mergeMethods.collect(&v, "mergeMethod", n.MergeMethod)
	checkResourceSeconds(&v, "rebaseTimeoutSeconds", n.RebaseTimeoutSeconds)
	return v.err()
}

// MergeTrainItem is one pull request riding the merge train.
//
// The state drives which fields are required: a merged item must record the
// commit it landed as, a failed item must say why, a scope violation must list
// the files that broke its scope, and every terminal state must record when it
// ended.
type MergeTrainItem struct {
	// PullRequestNumber is the number of the pull request in its repository.
	PullRequestNumber int `json:"pullRequestNumber"`
	// HeadSHA is the commit the pull request pointed at when it entered the train.
	HeadSHA string `json:"headSha"`
	// BranchName is the head branch of the pull request.
	BranchName string `json:"branchName"`
	// Title is the human readable pull request title, when known.
	Title string `json:"title,omitempty"`
	// Author is the pull request author, when known.
	Author string `json:"author,omitempty"`
	// WorkID links the pull request to the work item it implements, when known.
	WorkID string `json:"workId,omitempty"`
	// State is where the item sits in the train.
	State MergeTrainItemState `json:"state"`
	// EnqueuedAt is when the item entered the train.
	EnqueuedAt time.Time `json:"enqueuedAt"`
	// StartedAt is when the train started working on the item.
	StartedAt *time.Time `json:"startedAt,omitempty"`
	// FinishedAt is when the item reached its terminal state.
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	// MergeCommitSHA is the commit the pull request landed as. Required once merged.
	MergeCommitSHA string `json:"mergeCommitSha,omitempty"`
	// Attempts is how often the train retried the item.
	Attempts int `json:"attempts,omitempty"`
	// Reason explains a failure or a cancellation.
	Reason string `json:"reason,omitempty"`
	// ScopeViolations lists the paths that fell outside the declared scope.
	ScopeViolations []string `json:"scopeViolations,omitempty"`
}

// Validate returns a *ValidationError describing every invalid merge train item.
func (it MergeTrainItem) Validate() error {
	var v ValidationError

	requirePositive(&v, "pullRequestNumber", it.PullRequestNumber)
	requireField(&v, "headSha", it.HeadSHA)
	requireField(&v, "branchName", it.BranchName)
	mergeTrainItemStates.collect(&v, "state", it.State)
	requireTime(&v, "enqueuedAt", it.EnqueuedAt)
	requireNonNegative(&v, "attempts", it.Attempts)

	if it.StartedAt != nil {
		requireTime(&v, "startedAt", *it.StartedAt)
		requireNotBefore(&v, "startedAt", it.EnqueuedAt, *it.StartedAt)
	}
	switch {
	case it.State.IsTerminal() && it.FinishedAt == nil:
		v.add("finishedAt", fmt.Sprintf("is required for terminal state %q", string(it.State)))
	case it.FinishedAt != nil:
		requireTime(&v, "finishedAt", *it.FinishedAt)
		requireNotBefore(&v, "finishedAt", it.EnqueuedAt, *it.FinishedAt)
		if it.StartedAt != nil {
			requireNotBefore(&v, "finishedAt", *it.StartedAt, *it.FinishedAt)
		}
	}
	if it.State == MergeTrainStateMerged && strings.TrimSpace(it.MergeCommitSHA) == "" {
		v.add("mergeCommitSha", fmt.Sprintf("is required for state %q", string(MergeTrainStateMerged)))
	}
	if it.State.IsFailure() && strings.TrimSpace(it.Reason) == "" {
		v.add("reason", fmt.Sprintf("is required for state %q", string(it.State)))
	}
	if it.State == MergeTrainStateScopeViolation {
		requireEntries(&v, "scopeViolations", it.ScopeViolations, true)
	}
	return v.err()
}

// MergeTrainSnapshot is the merge train of one base branch as the control plane
// and the UI see it: the queue, the policy that governs it, and when it last
// changed.
//
// Items keep the order the train will process them in. An item that reached a
// terminal state stays in the snapshot as history, so the batch size only counts
// the items that are still in flight.
type MergeTrainSnapshot struct {
	// TrainID identifies the train, so an update can be applied to it.
	TrainID string `json:"trainId"`
	// BaseBranch is the branch every item lands on.
	BaseBranch string `json:"baseBranch"`
	// Policy is the batching and merge policy the train runs with.
	Policy MergeTrainPolicy `json:"policy"`
	// Items are the pull requests in the train, in processing order.
	Items []MergeTrainItem `json:"items,omitempty"`
	// UpdatedAt is when the snapshot last changed.
	UpdatedAt time.Time `json:"updatedAt"`
}

// Normalize returns a copy of s with its policy normalized and its item list
// copied, so a caller may adjust the result without touching the receiver.
func (s MergeTrainSnapshot) Normalize() MergeTrainSnapshot {
	s.Policy = s.Policy.Normalize()
	if len(s.Items) > 0 {
		items := make([]MergeTrainItem, len(s.Items))
		copy(items, s.Items)
		s.Items = items
	}
	return s
}

// Validate returns a *ValidationError describing every invalid merge train field.
// The snapshot is validated in its normalized form, so an unset policy option is
// accepted as its default.
//
// A pull request holds at most one active item at a time, while the items it
// already finished stay in the snapshot as terminal history, so a pull request
// that re-enters the train keeps its past. Only the items the train is working
// on right now (rebasing, testing or merging) count against the batch size: a
// queued item waits for its batch to start, so the queue may hold more pull
// requests than one batch merges.
func (s MergeTrainSnapshot) Validate() error {
	var v ValidationError
	n := s.Normalize()

	requireField(&v, "trainId", n.TrainID)
	requireField(&v, "baseBranch", n.BaseBranch)
	requireTime(&v, "updatedAt", n.UpdatedAt)
	v.absorb("policy", n.Policy.Validate())

	active := make(map[int]int, len(n.Items))
	inFlight := 0
	for i, item := range n.Items {
		field := fmt.Sprintf("items[%d]", i)
		v.absorb(field, item.Validate())
		if item.PullRequestNumber > 0 && !item.State.IsTerminal() {
			if first, ok := active[item.PullRequestNumber]; ok {
				v.add(field+".pullRequestNumber",
					fmt.Sprintf("duplicates the active pull request of items[%d]", first))
			} else {
				active[item.PullRequestNumber] = i
			}
		}
		if item.State.IsInFlight() {
			inFlight++
		}
	}
	if limit := n.Policy.MaxBatchSize; limit >= MinMergeTrainMaxBatchSize && inFlight > limit {
		v.add("items", fmt.Sprintf("must not hold more than %d items in flight (got %d)", limit, inFlight))
	}
	return v.err()
}
