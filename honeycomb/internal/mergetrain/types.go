// Package mergetrain runs one merge train per daemon for the pull requests
// that several lead agents and their workers produce at the same time.
//
// The problem it solves is the rebase avalanche: when every merged pull request
// moves the base branch, every other open pull request goes stale, and each of
// them has to be rebased and have its checks re-run. Merging N pull requests one
// at a time therefore costs O(N^2) rebases and check runs. The train collapses
// that cost into three stages:
//
//  1. Fast path. The pull request at the head of the queue lands directly on the
//     forge when its expected head is green and merges cleanly. Nothing is
//     re-run.
//  2. Disjoint batch pre-integration. When the fast path does not apply, the
//     train picks up to MaxBatchSize pull requests that touch disjoint files and
//     merges all of them into one isolated worktree created from the freshest
//     origin/main. The whole batch lands with a single push, so the base branch
//     moves once instead of once per pull request.
//  3. Single point eviction. A pull request that conflicts, goes red, or touches
//     a file outside the scope it declared is dropped from the batch on its own;
//     the other members of the batch still land in the same round.
//
// The train never guesses its way through a real conflict and never lands a pull
// request whose head it could not verify against the expectedHeadSha the caller
// supplied when enqueueing it.
package mergetrain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DefaultRebaseTimeout is how long one head may take to be rebased and merged
// onto the base branch when the configuration does not say. It matches the
// default the protocol gives a person to change.
const DefaultRebaseTimeout = 10 * time.Minute

// State is where a queued pull request stands in the train.
type State string

const (
	// StateQueued is an entry that is still waiting for its turn.
	StateQueued State = "queued"
	// StateMerged is an entry whose commits reached the base branch.
	StateMerged State = "merged"
	// StateRejected is an entry the train refused to land. Reason says why.
	StateRejected State = "rejected"
	// StateCancelled is an entry a caller took back before it landed.
	StateCancelled State = "cancelled"
)

// Rejection reasons. They travel to the daemon and to the agent that enqueued
// the pull request, so their spelling is part of the contract.
const (
	// ReasonScopeViolation marks a pull request that touched a file outside the
	// scope it declared when it was enqueued.
	ReasonScopeViolation = "scope_violation"
	// ReasonMergeConflict marks a pull request that did not merge cleanly.
	ReasonMergeConflict = "merge_conflict"
	// ReasonChecksFailed marks a pull request whose required checks went red.
	ReasonChecksFailed = "checks_failed"
	// ReasonHeadMoved marks a pull request whose head no longer matches the
	// expectedHeadSha it was enqueued with. The caller has to enqueue the new
	// head before the train looks at it again.
	ReasonHeadMoved = "head_moved"
	// ReasonPullRequestClosed marks a pull request that was closed unmerged.
	ReasonPullRequestClosed = "pull_request_closed"
	// ReasonBaseBranchMismatch marks a pull request aimed at a branch this train
	// does not land.
	ReasonBaseBranchMismatch = "base_branch_mismatch"
	// ReasonCancelled marks a pull request a caller took back out of the queue.
	ReasonCancelled = "cancelled"
	// ReasonAttemptsExhausted marks a pull request whose every round failed on a
	// transient error. The train stops retrying it so a broken head cannot spin
	// the queue forever.
	ReasonAttemptsExhausted = "attempts_exhausted"
)

// How a landed entry reached the base branch.
const (
	// ViaFastPath is a pull request merged straight on the forge.
	ViaFastPath = "fast_path"
	// ViaBatch is a pull request that landed as a member of a disjoint batch.
	ViaBatch = "batch"
	// ViaReconcile is a pull request the forge reported as already merged.
	ViaReconcile = "reconcile"
)

// Errors reported by the train.
var (
	// ErrInvalidRequest reports an enqueue or cancel request the train refuses.
	ErrInvalidRequest = errors.New("mergetrain: invalid request")
	// ErrNotFound reports a pull request that is not in the queue.
	ErrNotFound = errors.New("mergetrain: pull request not in the queue")
	// ErrStore reports a queue file that could not be read or written.
	ErrStore = errors.New("mergetrain: queue store failed")
)

// Entry is one pull request as the train remembers it. Entries are the unit of
// persistence: the queue is the ordered list of entries still in StateQueued,
// and every landed, rejected or cancelled entry stays in the file as history so
// an agent can ask what happened to the pull request it enqueued.
type Entry struct {
	Number int    `json:"number"`
	Repo   string `json:"repo"`
	// EntryID identifies this queue entry, not the pull request: a pull request
	// that is enqueued again after it left the queue gets a new one. A caller
	// that wants to cancel exactly the entry it enqueued uses this.
	EntryID string `json:"entryId,omitempty"`
	// WorkID is the caller's own identifier for the work the pull request
	// belongs to. The train carries it so a caller can find its entry again; it
	// never interprets it.
	WorkID string `json:"workId,omitempty"`
	// ExpectedHeadSHA is the head commit the caller asked the train to land. The
	// train refuses to merge anything else.
	ExpectedHeadSHA string   `json:"expectedHeadSha"`
	HeadRef         string   `json:"headRef,omitempty"`
	Branch          string   `json:"branch,omitempty"`
	BaseBranch      string   `json:"baseBranch"`
	ScopePaths      []string `json:"scopePaths,omitempty"`
	// ScopeViolations lists the files that were outside the declared scope when
	// the train refused the entry. It is empty for an entry that never broke
	// its scope.
	ScopeViolations []string `json:"scopeViolations,omitempty"`
	RequestedBy     string   `json:"requestedBy,omitempty"`
	Title           string   `json:"title,omitempty"`
	// Seq is the enqueue order. The train always looks at the lowest seq first.
	Seq          int        `json:"seq"`
	State        State      `json:"state"`
	Reason       string     `json:"reason,omitempty"`
	Detail       string     `json:"detail,omitempty"`
	ChangedFiles []string   `json:"changedFiles,omitempty"`
	MergeCommit  string     `json:"mergeCommit,omitempty"`
	BatchID      string     `json:"batchId,omitempty"`
	Via          string     `json:"via,omitempty"`
	Attempts     int        `json:"attempts,omitempty"`
	LastError    string     `json:"lastError,omitempty"`
	EnqueuedAt   time.Time  `json:"enqueuedAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
	CompletedAt  *time.Time `json:"completedAt,omitempty"`
}

// Key identifies an entry inside the queue file.
func (e Entry) Key() string { return fmt.Sprintf("%s#%d", e.Repo, e.Number) }

// Terminal reports whether the entry has left the queue for good.
func (e Entry) Terminal() bool { return e.State != StateQueued }

// EnqueueRequest asks the train to land one pull request at one exact head.
type EnqueueRequest struct {
	Number          int
	Repo            string
	ExpectedHeadSHA string
	HeadRef         string
	Branch          string
	BaseBranch      string
	ScopePaths      []string
	RequestedBy     string
	Title           string
	// WorkID is the caller's identifier for the work this pull request belongs
	// to. The train stores it with the entry and hands it back; it is optional.
	WorkID string
	// EntryID lets a caller name the entry itself. It is optional too: the train
	// mints one when it is left out, and an id that is already in the queue is
	// refused rather than reused.
	EntryID string
}

// normalize trims the request and fills in the fields the train can infer.
func (r EnqueueRequest) normalize(cfg Config) EnqueueRequest {
	out := r
	out.Repo = strings.TrimSpace(out.Repo)
	if out.Repo == "" {
		out.Repo = cfg.Repo
	}
	out.ExpectedHeadSHA = strings.ToLower(strings.TrimSpace(out.ExpectedHeadSHA))
	out.HeadRef = strings.TrimSpace(out.HeadRef)
	out.Branch = strings.TrimSpace(out.Branch)
	out.BaseBranch = strings.TrimSpace(out.BaseBranch)
	if out.BaseBranch == "" {
		out.BaseBranch = cfg.BaseBranch
	}
	out.RequestedBy = strings.TrimSpace(out.RequestedBy)
	out.Title = strings.TrimSpace(out.Title)
	out.WorkID = strings.TrimSpace(out.WorkID)
	out.EntryID = strings.TrimSpace(out.EntryID)
	if len(r.ScopePaths) > 0 {
		scopes := make([]string, 0, len(r.ScopePaths))
		for _, scope := range r.ScopePaths {
			if trimmed := strings.TrimSpace(scope); trimmed != "" {
				scopes = append(scopes, trimmed)
			}
		}
		out.ScopePaths = scopes
	}
	return out
}

// validate refuses a request the train could not honour safely.
func (r EnqueueRequest) validate(cfg Config) error {
	if r.Number <= 0 {
		return fmt.Errorf("%w: pull request number %d is not valid", ErrInvalidRequest, r.Number)
	}
	if r.Repo == "" {
		return fmt.Errorf("%w: pull request #%d has no repository", ErrInvalidRequest, r.Number)
	}
	if _, err := validateRepo(r.Repo); err != nil {
		return err
	}
	if r.Repo != cfg.Repo {
		return fmt.Errorf("%w: pull request #%d is in %s, but this train lands %s", ErrInvalidRequest, r.Number, r.Repo, cfg.Repo)
	}
	if hasControl(r.EntryID) || strings.HasPrefix(r.EntryID, "-") {
		return fmt.Errorf("%w: pull request #%d has entry id %q, which is not a usable identifier", ErrInvalidRequest, r.Number, r.EntryID)
	}
	if hasControl(r.WorkID) {
		return fmt.Errorf("%w: pull request #%d has work id %q, which contains a control character", ErrInvalidRequest, r.Number, r.WorkID)
	}
	if r.ExpectedHeadSHA == "" {
		return fmt.Errorf("%w: pull request #%d has no expectedHeadSha; the train never merges a head it cannot verify", ErrInvalidRequest, r.Number)
	}
	if !isCommitSHA(r.ExpectedHeadSHA) {
		return fmt.Errorf("%w: pull request #%d has expectedHeadSha %q, which is not a commit SHA", ErrInvalidRequest, r.Number, r.ExpectedHeadSHA)
	}
	if r.BaseBranch != cfg.BaseBranch {
		return fmt.Errorf("%w: pull request #%d targets %s, but this train lands %s", ErrInvalidRequest, r.Number, r.BaseBranch, cfg.BaseBranch)
	}
	return nil
}

// isCommitSHA reports whether s looks like a git object name: at least seven
// hexadecimal characters. Abbreviated names are accepted because git accepts
// them, but anything that is not hexadecimal is refused.
func isCommitSHA(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		default:
			return false
		}
	}
	return true
}

// MergedPR records one pull request the train landed during a step.
type MergedPR struct {
	Number      int    `json:"number"`
	MergeCommit string `json:"mergeCommit,omitempty"`
	Via         string `json:"via"`
	BatchID     string `json:"batchId,omitempty"`
}

// RejectedPR records one pull request the train refused to land during a step.
type RejectedPR struct {
	Number int    `json:"number"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// StepReport is what one StepOnce did. It is returned to the caller and the last
// report is kept in the queue file so Status can show what the train last did.
type StepReport struct {
	StartedAt  time.Time    `json:"startedAt"`
	FinishedAt time.Time    `json:"finishedAt"`
	BaseSHA    string       `json:"baseSha,omitempty"`
	FastPath   bool         `json:"fastPath,omitempty"`
	BatchID    string       `json:"batchId,omitempty"`
	BatchSize  int          `json:"batchSize,omitempty"`
	Merged     []MergedPR   `json:"merged,omitempty"`
	Rejected   []RejectedPR `json:"rejected,omitempty"`
	Pending    int          `json:"pending"`
	PushError  string       `json:"pushError,omitempty"`
	// BaseError is why the round could not read the base branch, when that is
	// what stopped it. A round that could not read the base did nothing else.
	BaseError string   `json:"baseError,omitempty"`
	Errors    []string `json:"errors,omitempty"`
}

// Counts summarises the queue file by state.
type Counts struct {
	Queued    int `json:"queued"`
	Merged    int `json:"merged"`
	Rejected  int `json:"rejected"`
	Cancelled int `json:"cancelled"`
}

// Status is the answer to "what is the train doing". It is a copy: mutating it
// cannot corrupt the queue.
type Status struct {
	Repo         string      `json:"repo"`
	BaseBranch   string      `json:"baseBranch"`
	MaxBatchSize int         `json:"maxBatchSize"`
	Path         string      `json:"path"`
	UpdatedAt    time.Time   `json:"updatedAt"`
	Counts       Counts      `json:"counts"`
	Queued       []Entry     `json:"queued"`
	Merged       []Entry     `json:"merged"`
	Rejected     []Entry     `json:"rejected"`
	Cancelled    []Entry     `json:"cancelled"`
	LastStep     *StepReport `json:"lastStep,omitempty"`
}

// Config is what a train needs to know about its daemon and its repository.
type Config struct {
	// DataDir is the daemon data directory. The queue file and the integration
	// worktrees live under it.
	DataDir string
	// RepoDir is a local clone of Repo. Every worktree the train creates is
	// created out of this clone.
	RepoDir string
	// Repo is the forge repository, "owner/name".
	Repo string
	// Remote is the git remote name inside RepoDir. Defaults to "origin".
	Remote string
	// BaseBranch is the branch the train lands into. Defaults to "main".
	BaseBranch string
	// MergeMethod is what the forge is asked to use on the fast path. Defaults
	// to "squash".
	MergeMethod string
	// RequiredChecks names the checks that must be green before a pull request
	// may land. An empty list means "every check the forge reports", and a
	// commit with no checks at all is never green.
	RequiredChecks []string
	// MaxBatchSize caps how many disjoint pull requests one batch may carry.
	// Defaults to 6.
	MaxBatchSize int
	// MaxAttempts caps how many rounds may record a transient failure on one
	// entry before the train stops retrying it. Defaults to 5, and 0 means the
	// default; a negative value is refused.
	MaxAttempts int
	// DeleteBranchAfterMerge decides whether the head branch of a pull request
	// is deleted on the forge once it landed. Defaults to true.
	DeleteBranchAfterMerge *bool
	// PollInterval is how long Run waits between steps. Defaults to 5s.
	PollInterval time.Duration
	// RebaseTimeout is how long one head may take to be rebased and merged onto
	// the base branch before the round gives up on it. It is the budget a policy
	// sets per rebase, so a machine that is merely slow never has its pull
	// requests evicted: the entry keeps its place and the next round tries again.
	// Defaults to DefaultRebaseTimeout, and 0 means the default.
	RebaseTimeout time.Duration
	// Now is the clock. Tests replace it; production leaves it nil.
	Now func() time.Time
	// Logf receives one line per non-fatal failure. Nil discards them.
	Logf func(string, ...any)
}

// withDefaults fills in the values a caller may leave out.
func (c Config) withDefaults() Config {
	out := c
	if out.Remote == "" {
		out.Remote = "origin"
	}
	if out.BaseBranch == "" {
		out.BaseBranch = "main"
	}
	if out.MergeMethod == "" {
		out.MergeMethod = "squash"
	}
	if out.MaxBatchSize == 0 {
		out.MaxBatchSize = 6
	}
	if out.MaxAttempts == 0 {
		out.MaxAttempts = 5
	}
	if out.PollInterval == 0 {
		out.PollInterval = 5 * time.Second
	}
	if out.RebaseTimeout == 0 {
		out.RebaseTimeout = DefaultRebaseTimeout
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	if out.Logf == nil {
		out.Logf = func(string, ...any) {}
	}
	return out
}

// validate reports the first field that would keep the train from working.
func (c Config) validate() error {
	switch {
	case c.DataDir == "":
		return fmt.Errorf("%w: Config.DataDir is required", ErrInvalidRequest)
	case c.RepoDir == "":
		return fmt.Errorf("%w: Config.RepoDir is required", ErrInvalidRequest)
	case c.Repo == "":
		return fmt.Errorf("%w: Config.Repo is required", ErrInvalidRequest)
	case c.MaxBatchSize < 1:
		return fmt.Errorf("%w: Config.MaxBatchSize is %d, want at least 1", ErrInvalidRequest, c.MaxBatchSize)
	case c.MaxAttempts < 1:
		return fmt.Errorf("%w: Config.MaxAttempts is %d, want at least 1", ErrInvalidRequest, c.MaxAttempts)
	case c.PollInterval <= 0:
		return fmt.Errorf("%w: Config.PollInterval is %s, want a positive duration", ErrInvalidRequest, c.PollInterval)
	case c.RebaseTimeout < 0:
		return fmt.Errorf("%w: Config.RebaseTimeout is %s, want a positive duration", ErrInvalidRequest, c.RebaseTimeout)
	}
	if _, err := validateMergeMethod(c.MergeMethod); err != nil {
		return err
	}
	if _, err := validateRemote(c.Remote); err != nil {
		return err
	}
	if err := validateName("base branch", c.BaseBranch); err != nil {
		return err
	}
	if _, err := validateRepo(c.Repo); err != nil {
		return err
	}
	return nil
}

// deleteBranchAfterMerge reports whether a landed pull request loses its head
// branch. A caller that never set the switch gets the default, which is yes.
func (c Config) deleteBranchAfterMerge() bool {
	if c.DeleteBranchAfterMerge == nil {
		return true
	}
	return *c.DeleteBranchAfterMerge
}

// ForgePR is what the forge knows about one pull request.
type ForgePR struct {
	Number     int    `json:"number"`
	HeadSHA    string `json:"headSha"`
	HeadRef    string `json:"headRef"`
	Branch     string `json:"branch"`
	BaseBranch string `json:"baseBranch"`
	Title      string `json:"title"`
	Author     string `json:"author"`
	State      string `json:"state"`
	Mergeable  bool   `json:"mergeable"`
	MergeState string `json:"mergeState"`
	// MergeCommit is the commit the forge created when the pull request was
	// merged. It is empty while the pull request is open.
	MergeCommit string `json:"mergeCommit,omitempty"`
}

// Pull request states a forge driver may report.
const (
	PRStateOpen   = "open"
	PRStateMerged = "merged"
	PRStateClosed = "closed"
)

// Check is one status the forge reports for a commit.
type Check struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

// Check conclusions the train treats as green.
const (
	CheckSuccess = "success"
	CheckNeutral = "neutral"
	CheckSkipped = "skipped"
)

// ForgeMergeResult is the outcome of asking the forge to merge a pull request.
type ForgeMergeResult struct {
	Merged      bool
	MergeCommit string
	// HeadMoved reports that the pull request head is no longer the commit the
	// train asked to merge.
	HeadMoved bool
	// Conflict reports that the forge refused the merge because the pull request
	// does not merge cleanly into its base.
	Conflict bool
	Message  string
}

// ForgeDriver is everything the train asks of the forge. The default
// implementation drives the gh CLI; tests use an in-memory fake.
type ForgeDriver interface {
	// PullRequest reports the current state of one pull request.
	PullRequest(ctx context.Context, repo string, number int) (ForgePR, error)
	// ChangedFiles lists the files the pull request touches, relative to the
	// repository root.
	ChangedFiles(ctx context.Context, repo string, number int) ([]string, error)
	// Checks reports the checks the forge has for one commit.
	Checks(ctx context.Context, repo string, sha string) ([]Check, error)
	// Merge asks the forge to merge the pull request, but only if its head is
	// still headSHA.
	Merge(ctx context.Context, repo string, number int, headSHA string, method string) (ForgeMergeResult, error)
}

// MergeResult is the outcome of merging one revision into a working tree.
type MergeResult struct {
	Merged bool
	Commit string
	// Conflicts lists the paths git left unmerged. It is only filled in when the
	// merge failed because of a conflict.
	Conflicts []string
}

// GitDriver is everything the train asks of git. The default implementation
// shells out to the git CLI; tests point it at a bare repository under
// t.TempDir().
type GitDriver interface {
	// FetchBase refreshes remote/baseBranch and returns the commit it points at.
	FetchBase(ctx context.Context, repoDir string, remote string, baseBranch string) (string, error)
	// FetchRef fetches remoteRef from remote into localRef and returns the commit
	// localRef now points at.
	FetchRef(ctx context.Context, repoDir string, remote string, remoteRef string, localRef string) (string, error)
	// WorktreeAdd creates a worktree at path, on a new branch, at rev.
	WorktreeAdd(ctx context.Context, repoDir string, path string, branch string, rev string) error
	// WorktreeRemove deletes the worktree at path, discarding its changes.
	WorktreeRemove(ctx context.Context, repoDir string, path string) error
	// MergeIntoWorktree merges rev into the worktree at path. A conflict aborts
	// the merge and is reported in the result, not as an error.
	MergeIntoWorktree(ctx context.Context, worktree string, rev string) (MergeResult, error)
	// PushBranch pushes refspec from dir to remote.
	PushBranch(ctx context.Context, dir string, remote string, refspec string) error
	// DeleteRemoteBranch deletes branch on remote.
	DeleteRemoteBranch(ctx context.Context, repoDir string, remote string, branch string) error
	// DeleteLocalBranch deletes branch in repoDir. A branch that is already gone
	// is not an error.
	DeleteLocalBranch(ctx context.Context, repoDir string, branch string) error
}
