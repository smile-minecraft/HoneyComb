package client

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Control-plane methods of the merge train: the queue that rebases, tests and
// lands pull requests one batch at a time on a base branch.
//
// The group extends the control plane without changing any earlier method, so a
// daemon that predates one answers method-not-found. The read group reports the
// train and the policy it runs with; the write group enqueues a pull request,
// withdraws one and replaces the policy. Every write stays on the trusted local
// transport: MergeTrainPrivilegedMethods names them and no paired device may
// reach one, because landing a pull request and rewriting the policy that
// governs it are decisions of the person at this computer.
//
// Wire shape of the five methods, frozen here so the daemon, the CLI and the
// desktop studio agree on it:
//
//   - pr.train.status takes a PRTrainStatusParams and answers a
//     protocol.MergeTrainSnapshot.
//   - pr.train.enqueue takes a PRTrainEnqueueRequest and answers the snapshot
//     of the train after the pull requests joined it.
//   - pr.train.cancel takes a PRTrainCancelRequest and answers the snapshot of
//     the train after the pull request was withdrawn.
//   - pr.train.policy.get takes no parameter and answers a PRTrainPolicyView.
//   - pr.train.policy.set takes the protocol.MergeTrainPolicy itself and
//     answers the view as the daemon stores it.
const (
	// MethodPRTrainEnqueue adds one or more pull requests to the train and
	// answers the train as it stands afterwards.
	MethodPRTrainEnqueue = "pr.train.enqueue"
	// MethodPRTrainStatus returns the queue of the train, the policy it runs
	// with and when it last changed.
	MethodPRTrainStatus = "pr.train.status"
	// MethodPRTrainCancel withdraws one pull request from the train and answers
	// the train as it stands afterwards.
	MethodPRTrainCancel = "pr.train.cancel"
	// MethodPRTrainPolicyGet returns the batching and merge policy of the train
	// with the bounds every field is validated against.
	MethodPRTrainPolicyGet = "pr.train.policy.get"
	// MethodPRTrainPolicySet replaces the batching and merge policy of the train
	// and returns it as the daemon stores it. The parameter payload is the
	// policy itself.
	MethodPRTrainPolicySet = "pr.train.policy.set"
)

// Event the daemon appends whenever a train changes, so a client rebuilds the
// snapshot it caches instead of polling for it.
const (
	// EventPRTrainUpdated reports that a merge train changed: a pull request
	// joined it, moved to another state or left it.
	EventPRTrainUpdated = "pr.train.updated"
)

// MergeTrainReadOnlyMethods lists the merge train methods a paired device may
// call. A phone reads the train of the computer it paired with and reads the
// policy that governs it, and nothing else: the write group below stays on the
// trusted local transport.
func MergeTrainReadOnlyMethods() []string {
	return []string{MethodPRTrainStatus, MethodPRTrainPolicyGet}
}

// MergeTrainPrivilegedMethods lists the merge train methods that stay on the
// trusted local transport. Enqueuing lands a pull request on a shared branch,
// cancelling withdraws one somebody else may be waiting for, and setting the
// policy changes how every later pull request lands, so a paired device must
// never reach one.
func MergeTrainPrivilegedMethods() []string {
	return []string{MethodPRTrainEnqueue, MethodPRTrainCancel, MethodPRTrainPolicySet}
}

// MergeTrainPolicyLimits are the bounds honeycombd enforces on the merge train
// policy. They mirror the constants of the protocol package, so a settings
// screen or a CLI can show them without reaching into it.
type MergeTrainPolicyLimits struct {
	// MinBatchSize is the smallest accepted batch size.
	MinBatchSize int `json:"minBatchSize"`
	// MaxBatchSize is the largest accepted batch size.
	MaxBatchSize int `json:"maxBatchSize"`
	// DefaultBatchSize is the batch size a policy that names none runs with.
	DefaultBatchSize int `json:"defaultBatchSize"`
	// MergeMethods are the ways a pull request may land on the base branch.
	MergeMethods []protocol.MergeMethod `json:"mergeMethods"`
	// DefaultMergeMethod is how a train lands each pull request when nothing
	// else is configured.
	DefaultMergeMethod protocol.MergeMethod `json:"defaultMergeMethod"`
	// DefaultDeleteBranchAfterMerge reports whether the head branch is removed
	// once a pull request has merged, when the policy leaves it unset.
	DefaultDeleteBranchAfterMerge bool `json:"defaultDeleteBranchAfterMerge"`
	// MinRebaseTimeoutSeconds is the smallest accepted rebase budget.
	MinRebaseTimeoutSeconds int `json:"minRebaseTimeoutSeconds"`
	// MaxRebaseTimeoutSeconds is the largest accepted rebase budget.
	MaxRebaseTimeoutSeconds int `json:"maxRebaseTimeoutSeconds"`
	// DefaultRebaseTimeoutSeconds is how long one rebase may run when the
	// policy names no budget.
	DefaultRebaseTimeoutSeconds int `json:"defaultRebaseTimeoutSeconds"`
}

// DefaultMergeTrainPolicyLimits returns the bounds of the protocol package.
func DefaultMergeTrainPolicyLimits() MergeTrainPolicyLimits {
	return MergeTrainPolicyLimits{
		MinBatchSize:                  protocol.MinMergeTrainMaxBatchSize,
		MaxBatchSize:                  protocol.MaxMergeTrainMaxBatchSize,
		DefaultBatchSize:              protocol.DefaultMergeTrainMaxBatchSize,
		MergeMethods:                  protocol.MergeMethodValues(),
		DefaultMergeMethod:            protocol.DefaultMergeMethod,
		DefaultDeleteBranchAfterMerge: protocol.DefaultDeleteBranchAfterMerge,
		MinRebaseTimeoutSeconds:       protocol.MinResourceSeconds,
		MaxRebaseTimeoutSeconds:       protocol.MaxResourceSeconds,
		DefaultRebaseTimeoutSeconds:   protocol.DefaultRebaseTimeoutSeconds,
	}
}

// PRTrainPolicyView is the merge train policy as honeycombd stores it, together
// with the bounds every field is validated against.
//
// Policy holds the policy in its normalized form, so a screen never has to
// resolve an unset field itself. Normalized fills the bounds from the protocol
// constants when a daemon answers with a bare view.
type PRTrainPolicyView struct {
	// Policy is the merge train policy in its normalized form.
	Policy protocol.MergeTrainPolicy `json:"policy"`
	// Limits are the bounds honeycombd enforces on the policy.
	Limits MergeTrainPolicyLimits `json:"limits"`
}

// DefaultPRTrainPolicyView returns the view of a daemon that holds no merge
// train policy yet: the default policy and the protocol bounds.
func DefaultPRTrainPolicyView() PRTrainPolicyView {
	return PRTrainPolicyView{
		Policy: protocol.DefaultMergeTrainPolicy(),
		Limits: DefaultMergeTrainPolicyLimits(),
	}
}

// Normalized returns a copy of the view with the policy in its normalized form
// and every bound the daemon left unset filled from the protocol constants. A
// daemon that predates a bound still yields a complete view.
func (v PRTrainPolicyView) Normalized() PRTrainPolicyView {
	v.Policy = v.Policy.Normalize()
	defaults := DefaultMergeTrainPolicyLimits()
	if v.Limits.MinBatchSize <= 0 {
		v.Limits.MinBatchSize = defaults.MinBatchSize
	}
	if v.Limits.MaxBatchSize <= 0 {
		v.Limits.MaxBatchSize = defaults.MaxBatchSize
	}
	if v.Limits.DefaultBatchSize <= 0 {
		v.Limits.DefaultBatchSize = defaults.DefaultBatchSize
	}
	if len(v.Limits.MergeMethods) == 0 {
		v.Limits.MergeMethods = defaults.MergeMethods
	}
	if v.Limits.DefaultMergeMethod == "" {
		v.Limits.DefaultMergeMethod = defaults.DefaultMergeMethod
	}
	if v.Limits.MinRebaseTimeoutSeconds <= 0 {
		v.Limits.MinRebaseTimeoutSeconds = defaults.MinRebaseTimeoutSeconds
	}
	if v.Limits.MaxRebaseTimeoutSeconds <= 0 {
		v.Limits.MaxRebaseTimeoutSeconds = defaults.MaxRebaseTimeoutSeconds
	}
	if v.Limits.DefaultRebaseTimeoutSeconds <= 0 {
		v.Limits.DefaultRebaseTimeoutSeconds = defaults.DefaultRebaseTimeoutSeconds
	}
	return v
}

// PRTrainStatusParams names the train to read. An empty TrainID reads the train
// of BaseBranch, and an empty BaseBranch reads the train of the repository
// default branch, so a caller that knows neither still gets the train that is
// running.
type PRTrainStatusParams struct {
	// TrainID names the train, when the caller knows it.
	TrainID string `json:"trainId,omitempty"`
	// BaseBranch is the branch every item lands on.
	BaseBranch string `json:"baseBranch,omitempty"`
}

// Normalize returns a copy of p with its identifiers trimmed.
func (p PRTrainStatusParams) Normalize() PRTrainStatusParams {
	p.TrainID = strings.TrimSpace(p.TrainID)
	p.BaseBranch = strings.TrimSpace(p.BaseBranch)
	return p
}

// PRTrainEnqueueItem is one pull request a caller asks the train to land.
//
// The daemon owns everything it can look up itself: it records the head commit,
// the branch name and the author when the caller leaves them empty, and it sets
// the state of the item to queued. A caller that already knows them passes them
// along so the snapshot reads complete before the first poll.
type PRTrainEnqueueItem struct {
	// PullRequestNumber is the number of the pull request in its repository.
	PullRequestNumber int `json:"pullRequestNumber"`
	// HeadSHA is the commit the pull request pointed at when it entered the train.
	HeadSHA string `json:"headSha,omitempty"`
	// BranchName is the head branch of the pull request.
	BranchName string `json:"branchName,omitempty"`
	// Title is the human readable pull request title, when known.
	Title string `json:"title,omitempty"`
	// Author is the pull request author, when known.
	Author string `json:"author,omitempty"`
	// WorkID links the pull request to the work item it implements, when known.
	WorkID string `json:"workId,omitempty"`
	// ScopePaths are the paths of the repository the pull request may touch,
	// relative to its root. A pull request that touches a file outside them is
	// refused by the train before it is merged, so a caller that knows the scope
	// names it here; leaving it empty declares no scope and accepts any file.
	ScopePaths []string `json:"scopePaths,omitempty"`
}

// Normalize returns a copy of it with its identifiers trimmed and its scope
// paths cleaned.
func (it PRTrainEnqueueItem) Normalize() PRTrainEnqueueItem {
	it.HeadSHA = strings.TrimSpace(it.HeadSHA)
	it.BranchName = strings.TrimSpace(it.BranchName)
	it.Title = strings.TrimSpace(it.Title)
	it.Author = strings.TrimSpace(it.Author)
	it.WorkID = strings.TrimSpace(it.WorkID)
	if len(it.ScopePaths) > 0 {
		paths := make([]string, 0, len(it.ScopePaths))
		for _, path := range it.ScopePaths {
			if trimmed := strings.TrimSpace(path); trimmed != "" {
				paths = append(paths, trimmed)
			}
		}
		it.ScopePaths = paths
	}
	return it
}

// PRTrainEnqueueRequest asks the train to land one or more pull requests. Every
// pull request rides the train at most once, so a duplicate number is refused
// before the call leaves the client.
//
// Policy is optional: a caller that names one stores it together with the
// enqueue, and a caller that leaves it nil keeps the policy the train runs
// with.
type PRTrainEnqueueRequest struct {
	// TrainID names the train, when the caller knows it.
	TrainID string `json:"trainId,omitempty"`
	// BaseBranch is the branch every item lands on.
	BaseBranch string `json:"baseBranch,omitempty"`
	// PullRequests are the pull requests to land, in the order they must land.
	PullRequests []PRTrainEnqueueItem `json:"pullRequests"`
	// Policy replaces the policy of the train when it is set.
	Policy *protocol.MergeTrainPolicy `json:"policy,omitempty"`
}

// Normalize returns a copy of r with its identifiers trimmed and its items
// normalized, so a caller may adjust the result without touching the receiver.
func (r PRTrainEnqueueRequest) Normalize() PRTrainEnqueueRequest {
	r.TrainID = strings.TrimSpace(r.TrainID)
	r.BaseBranch = strings.TrimSpace(r.BaseBranch)
	if len(r.PullRequests) > 0 {
		items := make([]PRTrainEnqueueItem, len(r.PullRequests))
		for i, item := range r.PullRequests {
			items[i] = item.Normalize()
		}
		r.PullRequests = items
	}
	if r.Policy != nil {
		policy := r.Policy.Normalize()
		r.Policy = &policy
	}
	return r
}

// Validate returns an error describing every invalid enqueue request: a request
// that names no pull request, a pull request without a positive number, a
// number that appears twice and a policy the protocol would refuse.
func (r PRTrainEnqueueRequest) Validate() error {
	n := r.Normalize()
	problems := make([]string, 0, 2)
	if len(n.PullRequests) == 0 {
		problems = append(problems, "pullRequests: at least one pull request is required")
	}
	seen := make(map[int]bool, len(n.PullRequests))
	for i, item := range n.PullRequests {
		switch {
		case item.PullRequestNumber <= 0:
			problems = append(problems, fmt.Sprintf(
				"pullRequests[%d].pullRequestNumber: must be positive (got %d)", i, item.PullRequestNumber))
		case seen[item.PullRequestNumber]:
			problems = append(problems, fmt.Sprintf(
				"pullRequests[%d].pullRequestNumber: duplicates pull request %d", i, item.PullRequestNumber))
		default:
			seen[item.PullRequestNumber] = true
		}
	}
	if n.Policy != nil {
		if err := n.Policy.Validate(); err != nil {
			problems = append(problems, fmt.Sprintf("policy: %v", err))
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(problems, "; "))
}

// PRTrainCancelRequest withdraws one pull request from the train. Reason is
// shown to the person who enqueued it, so it says why the pull request left.
type PRTrainCancelRequest struct {
	// TrainID names the train, when the caller knows it.
	TrainID string `json:"trainId,omitempty"`
	// BaseBranch is the branch every item lands on.
	BaseBranch string `json:"baseBranch,omitempty"`
	// PullRequestNumber is the pull request to withdraw.
	PullRequestNumber int `json:"pullRequestNumber"`
	// Reason explains the withdrawal, when there is one.
	Reason string `json:"reason,omitempty"`
}

// Normalize returns a copy of r with its identifiers trimmed. The reason is
// user content and is left exactly as written.
func (r PRTrainCancelRequest) Normalize() PRTrainCancelRequest {
	r.TrainID = strings.TrimSpace(r.TrainID)
	r.BaseBranch = strings.TrimSpace(r.BaseBranch)
	return r
}

// Validate returns an error when the request names no pull request to withdraw.
func (r PRTrainCancelRequest) Validate() error {
	if r.PullRequestNumber <= 0 {
		return fmt.Errorf("pullRequestNumber: must be positive (got %d)", r.PullRequestNumber)
	}
	return nil
}

// PRTrainStatus returns the queue of the train, the policy it runs with and
// when it last changed. The snapshot is normalized, so an unset policy option
// already carries its default and the items keep the order the train processes
// them in.
func (b *rpcBase) PRTrainStatus(ctx context.Context, params PRTrainStatusParams) (protocol.MergeTrainSnapshot, error) {
	var out protocol.MergeTrainSnapshot
	if err := b.callInto(ctx, MethodPRTrainStatus, params.Normalize(), &out); err != nil {
		return protocol.MergeTrainSnapshot{}, err
	}
	return out.Normalize(), nil
}

// PRTrainEnqueue asks the train to land one or more pull requests and answers
// the train as it stands afterwards. The request is normalized and validated
// first, so a pull request the daemon would refuse never reaches it.
func (b *rpcBase) PRTrainEnqueue(ctx context.Context, req PRTrainEnqueueRequest) (protocol.MergeTrainSnapshot, error) {
	normalized := req.Normalize()
	if err := normalized.Validate(); err != nil {
		return protocol.MergeTrainSnapshot{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	var out protocol.MergeTrainSnapshot
	if err := b.callInto(ctx, MethodPRTrainEnqueue, normalized, &out); err != nil {
		return protocol.MergeTrainSnapshot{}, err
	}
	return out.Normalize(), nil
}

// PRTrainCancel withdraws one pull request from the train and answers the train
// as it stands afterwards. A pull request the train already merged is not
// withdrawn; the daemon answers the snapshot it holds instead.
func (b *rpcBase) PRTrainCancel(ctx context.Context, req PRTrainCancelRequest) (protocol.MergeTrainSnapshot, error) {
	normalized := req.Normalize()
	if err := normalized.Validate(); err != nil {
		return protocol.MergeTrainSnapshot{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	var out protocol.MergeTrainSnapshot
	if err := b.callInto(ctx, MethodPRTrainCancel, normalized, &out); err != nil {
		return protocol.MergeTrainSnapshot{}, err
	}
	return out.Normalize(), nil
}

// PRTrainPolicyGet returns the batching and merge policy of the train with the
// bounds every field is validated against. The view is normalized, so an unset
// option and a missing bound already carry their default.
func (b *rpcBase) PRTrainPolicyGet(ctx context.Context) (PRTrainPolicyView, error) {
	var out PRTrainPolicyView
	if err := b.callInto(ctx, MethodPRTrainPolicyGet, nil, &out); err != nil {
		return PRTrainPolicyView{}, err
	}
	return out.Normalized(), nil
}

// PRTrainPolicySet replaces the batching and merge policy of the train and
// returns it as the daemon stores it. The policy is validated against the
// protocol rules first, so a value the daemon would refuse never reaches it.
func (b *rpcBase) PRTrainPolicySet(ctx context.Context, policy protocol.MergeTrainPolicy) (PRTrainPolicyView, error) {
	if err := policy.Validate(); err != nil {
		return PRTrainPolicyView{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	var out PRTrainPolicyView
	if err := b.callInto(ctx, MethodPRTrainPolicySet, policy.Normalize(), &out); err != nil {
		return PRTrainPolicyView{}, err
	}
	return out.Normalized(), nil
}
