package mergetrain

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Train is the merge train. One daemon owns one Train, and every lead agent
// shares it through Enqueue, Cancel, Status and StepOnce, so two agents that
// merge at the same time are serialised by the train instead of racing each
// other on the base branch.
//
// A Train is safe for concurrent use. Steps are serialised: a StepOnce that
// arrives while another one is running waits for it.
type Train struct {
	cfg   Config
	forge ForgeDriver
	git   GitDriver
	store *Store

	// mu guards the persisted document.
	mu  sync.Mutex
	doc Document

	// stepMu serialises StepOnce.
	stepMu sync.Mutex

	// batchSeq is the counter that keeps two batches apart when the clock
	// cannot. It is guarded by mu.
	batchSeq int

	// runMu guards the background loop.
	runMu   sync.Mutex
	running bool
}

// New opens the queue in cfg.DataDir and returns a train ready to step.
//
// A queue file that is already there is loaded, so a daemon that restarts in
// the middle of a busy merge day picks up the same queue where it left off.
func New(cfg Config, forge ForgeDriver, git GitDriver) (*Train, error) {
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if forge == nil {
		return nil, fmt.Errorf("%w: a ForgeDriver is required", ErrInvalidRequest)
	}
	if git == nil {
		return nil, fmt.Errorf("%w: a GitDriver is required", ErrInvalidRequest)
	}
	store := NewStore(cfg.DataDir)
	doc, err := store.Load()
	if err != nil {
		return nil, err
	}
	if doc.Entries == nil {
		doc.Entries = []Entry{}
	}
	return &Train{cfg: cfg, forge: forge, git: git, store: store, doc: doc}, nil
}

// Config returns the configuration the train runs with, defaults filled in.
func (t *Train) Config() Config { return t.cfg }

// Path returns the queue file the train persists to.
func (t *Train) Path() string { return t.store.Path() }

// Enqueue adds one pull request to the queue.
//
// The call is idempotent on the pull request number: enqueueing the same number
// at the same head twice returns the entry that is already there and creates
// nothing. A new head for a pull request that is still queued supersedes the old
// one in place, so a worker that pushes a fix keeps its place in line. A pull
// request that already left the queue is only enqueued again when its head
// changed; the same head never produces a second entry.
func (t *Train) Enqueue(req EnqueueRequest) (Entry, bool, error) {
	req = req.normalize(t.cfg)
	if err := req.validate(t.cfg); err != nil {
		return Entry{}, false, err
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.cfg.Now()
	for i := range t.doc.Entries {
		existing := t.doc.Entries[i]
		if existing.Repo != req.Repo || existing.Number != req.Number {
			continue
		}
		if sameCommit(existing.ExpectedHeadSHA, req.ExpectedHeadSHA) {
			// The same pull request at the same head is already known.
			return existing, false, nil
		}
		if existing.Terminal() {
			// A new head for a pull request that already left the queue: fall
			// through and enqueue it again.
			continue
		}
		updated := existing
		updated.ExpectedHeadSHA = req.ExpectedHeadSHA
		if req.HeadRef != "" {
			updated.HeadRef = req.HeadRef
		}
		if req.Branch != "" {
			updated.Branch = req.Branch
		}
		if len(req.ScopePaths) > 0 {
			updated.ScopePaths = req.ScopePaths
		}
		if req.RequestedBy != "" {
			updated.RequestedBy = req.RequestedBy
		}
		if req.Title != "" {
			updated.Title = req.Title
		}
		if req.WorkID != "" {
			updated.WorkID = req.WorkID
		}
		if updated.EntryID == "" {
			updated.EntryID = mintEntryID(req.Number, existing.Seq)
		}
		updated.Attempts = 0
		updated.LastError = ""
		updated.ChangedFiles = nil
		updated.ScopeViolations = nil
		updated.UpdatedAt = now
		t.doc.Entries[i] = updated
		if err := t.persistLocked(); err != nil {
			// Nothing reached the file, so the queue in memory has to keep the
			// entry it had before the call.
			t.doc.Entries[i] = existing
			return existing, false, err
		}
		return updated, false, nil
	}

	if req.EntryID != "" {
		for _, existing := range t.doc.Entries {
			if existing.EntryID == req.EntryID {
				return Entry{}, false, fmt.Errorf("%w: entry id %q is already in the queue", ErrInvalidRequest, req.EntryID)
			}
		}
	}

	seq := t.doc.NextSeq
	entryID := req.EntryID
	if entryID == "" {
		entryID = mintEntryID(req.Number, seq)
	}
	entry := Entry{
		Number:          req.Number,
		Repo:            req.Repo,
		EntryID:         entryID,
		WorkID:          req.WorkID,
		ExpectedHeadSHA: req.ExpectedHeadSHA,
		HeadRef:         req.HeadRef,
		Branch:          req.Branch,
		BaseBranch:      req.BaseBranch,
		ScopePaths:      req.ScopePaths,
		RequestedBy:     req.RequestedBy,
		Title:           req.Title,
		Seq:             seq,
		State:           StateQueued,
		EnqueuedAt:      now,
		UpdatedAt:       now,
	}
	previousSeq := t.doc.NextSeq
	t.doc.NextSeq = seq + 1
	t.doc.Entries = append(t.doc.Entries, entry)
	if err := t.persistLocked(); err != nil {
		// The queue file is unchanged, so the entry is not in the queue either.
		t.doc.Entries = t.doc.Entries[:len(t.doc.Entries)-1]
		t.doc.NextSeq = previousSeq
		return Entry{}, false, err
	}
	return entry, true, nil
}

// mintEntryID names one queue entry. The pull request number and the enqueue
// sequence are both unique for an entry, so the id is too, and it survives a
// restart without a counter of its own.
func mintEntryID(number int, seq int) string {
	return fmt.Sprintf("entry-%d-%d", number, seq)
}

// Cancel takes the waiting entry of one pull request back out of the train.
//
// The second return value reports whether this call is the one that cancelled
// it; cancelling something that already left the queue changes nothing and
// reports false.
//
// The queue file can hold several entries for one pull request: the history of
// a head the train refused or a caller cancelled, and the entry that was
// enqueued again afterwards. Only the entry that is still waiting is the pull
// request the caller means, so the history is never touched.
func (t *Train) Cancel(number int) (Entry, bool, error) {
	return t.CancelWithReason(number, "")
}

// CancelWithReason cancels the waiting entry of one pull request and keeps the
// reason the caller gave as the detail of the entry, which is what the people
// who ask why it left the train are shown. A cancel without a reason is Cancel.
func (t *Train) CancelWithReason(number int, reason string) (Entry, bool, error) {
	repo := t.cfg.Repo
	return t.cancelEntry(
		func(entry Entry) bool { return entry.Repo == repo && entry.Number == number },
		fmt.Errorf("%w: pull request #%d", ErrNotFound, number),
		reason,
	)
}

// CancelEntry takes exactly one queue entry back out of the train, named by the
// entry id Enqueue handed out. It is the way to cancel an entry of a pull
// request that has been enqueued more than once.
func (t *Train) CancelEntry(entryID string) (Entry, bool, error) {
	return t.CancelEntryWithReason(entryID, "")
}

// CancelEntryWithReason cancels exactly one queue entry and keeps the reason its
// caller gave, the way CancelWithReason does for a pull request.
func (t *Train) CancelEntryWithReason(entryID string, reason string) (Entry, bool, error) {
	id := strings.TrimSpace(entryID)
	if id == "" || hasControl(id) {
		return Entry{}, false, fmt.Errorf("%w: %q is not a usable entry id", ErrInvalidRequest, entryID)
	}
	return t.cancelEntry(
		func(entry Entry) bool { return entry.EntryID == id },
		fmt.Errorf("%w: entry %q", ErrNotFound, id),
		reason,
	)
}

// cancelDetail is what a cancelled entry says about why it left the train: the
// reason its caller gave when there was one, and the wording the train gives
// itself when there was none.
func cancelDetail(reason string) string {
	detail := strings.TrimSpace(reason)
	if detail == "" {
		return "cancelled by a caller before it landed"
	}
	return detail
}

// cancelEntry cancels the first entry the match function accepts.
func (t *Train) cancelEntry(match func(Entry) bool, missing error, reason string) (Entry, bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	for i := range t.doc.Entries {
		entry := t.doc.Entries[i]
		if !match(entry) || entry.Terminal() {
			continue
		}
		now := t.cfg.Now()
		cancelled := entry
		cancelled.State = StateCancelled
		cancelled.Reason = ReasonCancelled
		cancelled.Detail = cancelDetail(reason)
		cancelled.CompletedAt = &now
		cancelled.UpdatedAt = now
		t.doc.Entries[i] = cancelled
		if err := t.persistLocked(); err != nil {
			// The file still holds the entry as queued, so the queue in memory
			// has to say the same.
			t.doc.Entries[i] = entry
			return entry, false, err
		}
		return cancelled, true, nil
	}
	// Nothing was cancelled. An entry that already left the queue is reported as
	// it stands rather than as missing.
	for _, entry := range t.doc.Entries {
		if match(entry) {
			return cloneEntry(entry), false, nil
		}
	}
	return Entry{}, false, missing
}

// Status returns a copy of the queue as the train sees it.
func (t *Train) Status() Status {
	t.mu.Lock()
	defer t.mu.Unlock()

	out := Status{
		Repo:         t.cfg.Repo,
		BaseBranch:   t.cfg.BaseBranch,
		MaxBatchSize: t.cfg.MaxBatchSize,
		Path:         t.store.Path(),
		UpdatedAt:    t.doc.UpdatedAt,
	}
	for _, entry := range t.doc.Entries {
		clone := cloneEntry(entry)
		switch entry.State {
		case StateQueued:
			out.Queued = append(out.Queued, clone)
			out.Counts.Queued++
		case StateMerged:
			out.Merged = append(out.Merged, clone)
			out.Counts.Merged++
		case StateRejected:
			out.Rejected = append(out.Rejected, clone)
			out.Counts.Rejected++
		case StateCancelled:
			out.Cancelled = append(out.Cancelled, clone)
			out.Counts.Cancelled++
		}
	}
	sortEntries(out.Queued)
	sortEntries(out.Merged)
	sortEntries(out.Rejected)
	sortEntries(out.Cancelled)
	if t.doc.LastStep != nil {
		last := *t.doc.LastStep
		out.LastStep = &last
	}
	return out
}

// StepOnce runs one round of the train and reports what it did.
//
// One round is: read the freshest base, drop the entries the forge already
// settled or that moved under us, try the fast path on the head of the queue,
// then pre-integrate a disjoint batch of the remaining pull requests and land
// the whole batch with a single push.
func (t *Train) StepOnce(ctx context.Context) (report StepReport, err error) {
	t.stepMu.Lock()
	defer t.stepMu.Unlock()

	report = StepReport{StartedAt: t.cfg.Now()}
	defer func() {
		report.FinishedAt = t.cfg.Now()
		report.Pending = t.queuedCount()
		t.recordStep(report)
	}()

	base, err := t.git.FetchBase(ctx, t.cfg.RepoDir, t.cfg.Remote, t.cfg.BaseBranch)
	if err != nil {
		// A base the train could not read is the reason the round did nothing,
		// so it belongs in the report the caller and Status see.
		report.BaseError = err.Error()
		t.note(&report, fmt.Sprintf("fetch base %s: %v", t.cfg.BaseBranch, err))
		return report, fmt.Errorf("mergetrain: fetch base: %w", err)
	}
	report.BaseSHA = base

	if err := t.step(ctx, &report, base); err != nil {
		return report, err
	}
	return report, nil
}

// Run steps the train every PollInterval until ctx is cancelled. A step that
// fails is logged and retried on the next tick: a flaky forge call must not end
// the train.
func (t *Train) Run(ctx context.Context) error {
	t.runMu.Lock()
	if t.running {
		t.runMu.Unlock()
		return fmt.Errorf("%w: the train is already running", ErrInvalidRequest)
	}
	t.running = true
	t.runMu.Unlock()
	defer func() {
		t.runMu.Lock()
		t.running = false
		t.runMu.Unlock()
	}()

	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			if _, err := t.StepOnce(ctx); err != nil && ctx.Err() == nil {
				t.cfg.Logf("mergetrain: step failed: %v", err)
			}
			timer.Reset(t.cfg.PollInterval)
		}
	}
}

// candidate is one queued pull request the train is willing to land right now.
type candidate struct {
	entry  Entry
	info   ForgePR
	checks []Check
	files  []string
	green  bool
}

// completion is what the train decided about one entry.
type completion struct {
	state   State
	reason  string
	detail  string
	commit  string
	batchID string
	via     string
	// expectSHA is the head this verdict belongs to. A verdict is never written
	// onto an entry whose head moved while the round was running.
	expectSHA string
	// scopeViolations lists the files that broke the declared scope, when the
	// verdict is ReasonScopeViolation.
	scopeViolations []string
}

// step is the body of one round.
func (t *Train) step(ctx context.Context, report *StepReport, base string) error {
	queue := t.queuedEntries()
	if len(queue) == 0 {
		return nil
	}

	candidates := t.reconcile(ctx, report, queue)
	if len(candidates) == 0 {
		return nil
	}

	// Stage 1: the fast path. The head of the queue lands on the forge as is
	// when it is green and merges cleanly, so nothing has to be re-run.
	if consumed := t.fastPath(ctx, report, candidates[0]); consumed {
		candidates = candidates[1:]
		refreshed, err := t.git.FetchBase(ctx, t.cfg.RepoDir, t.cfg.Remote, t.cfg.BaseBranch)
		if err != nil {
			t.note(report, fmt.Sprintf("refresh base after the fast path: %v", err))
		} else {
			base = refreshed
			report.BaseSHA = refreshed
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	// Stage 2: pick the disjoint batch.
	planInput := make([]batchCandidate, 0, len(candidates))
	byNumber := make(map[int]*candidate, len(candidates))
	for _, c := range candidates {
		if !c.green {
			// Still waiting for checks; it keeps its place in the queue.
			continue
		}
		files, err := t.forge.ChangedFiles(ctx, c.entry.Repo, c.entry.Number)
		if err != nil {
			t.noteEntry(report, c.entry, fmt.Sprintf("read changed files: %v", err))
			continue
		}
		c.files = normalizeFiles(files)
		t.recordFiles(c.entry, c.files)
		planInput = append(planInput, batchCandidate{
			Number:     c.entry.Number,
			Files:      c.files,
			ScopePaths: c.entry.ScopePaths,
		})
		byNumber[c.entry.Number] = c
	}

	plan := planBatch(planInput, t.cfg.MaxBatchSize)
	for _, violation := range plan.Violations {
		c, ok := byNumber[violation.Number]
		if !ok {
			continue
		}
		t.settle(report, entryRef(c.entry), completion{
			state:           StateRejected,
			reason:          ReasonScopeViolation,
			detail:          "touched files outside the declared scope: " + strings.Join(violation.Files, ", "),
			expectSHA:       c.entry.ExpectedHeadSHA,
			scopeViolations: violation.Files,
		})
	}
	if len(plan.Chosen) == 0 {
		return nil
	}

	// Stage 3: pre-integrate the batch in an isolated worktree and evict the
	// members that do not make it, one at a time.
	return t.integrate(ctx, report, base, plan, byNumber)
}

// reconcile reads the forge for every queued pull request and keeps the ones
// that are still worth landing.
func (t *Train) reconcile(ctx context.Context, report *StepReport, queue []Entry) []*candidate {
	candidates := make([]*candidate, 0, len(queue))
	for _, entry := range queue {
		info, err := t.forge.PullRequest(ctx, entry.Repo, entry.Number)
		if err != nil {
			t.noteEntry(report, entry, fmt.Sprintf("read pull request: %v", err))
			continue
		}
		switch {
		case info.State == PRStateMerged:
			t.settle(report, entryRef(entry), completion{
				state:     StateMerged,
				detail:    "already merged on the forge",
				commit:    info.MergeCommit,
				via:       ViaReconcile,
				expectSHA: entry.ExpectedHeadSHA,
			})
			t.cleanupBranch(ctx, entry, report)
			continue
		case info.State == PRStateClosed:
			t.settle(report, entryRef(entry), completion{
				state:     StateRejected,
				reason:    ReasonPullRequestClosed,
				detail:    "the pull request was closed without merging",
				expectSHA: entry.ExpectedHeadSHA,
			})
			continue
		}
		if !sameCommit(info.HeadSHA, entry.ExpectedHeadSHA) {
			t.settle(report, entryRef(entry), completion{
				state:     StateRejected,
				reason:    ReasonHeadMoved,
				detail:    fmt.Sprintf("head is %s, expected %s; enqueue the new head to land it", shortSHA(info.HeadSHA), shortSHA(entry.ExpectedHeadSHA)),
				expectSHA: entry.ExpectedHeadSHA,
			})
			continue
		}
		if info.BaseBranch != "" && info.BaseBranch != t.cfg.BaseBranch {
			t.settle(report, entryRef(entry), completion{
				state:     StateRejected,
				reason:    ReasonBaseBranchMismatch,
				detail:    fmt.Sprintf("the pull request targets %s, not %s", info.BaseBranch, t.cfg.BaseBranch),
				expectSHA: entry.ExpectedHeadSHA,
			})
			continue
		}
		entry = t.refreshRef(entry, info)

		checks, err := t.forge.Checks(ctx, entry.Repo, entry.ExpectedHeadSHA)
		if err != nil {
			t.noteEntry(report, entry, fmt.Sprintf("read checks: %v", err))
			continue
		}
		c := &candidate{entry: entry, info: info, checks: checks}
		switch checkVerdict(checks, t.cfg.RequiredChecks) {
		case verdictFailed:
			t.settle(report, entryRef(entry), completion{
				state:     StateRejected,
				reason:    ReasonChecksFailed,
				detail:    describeFailedChecks(checks, t.cfg.RequiredChecks),
				expectSHA: entry.ExpectedHeadSHA,
			})
			continue
		case verdictGreen:
			c.green = true
		}
		candidates = append(candidates, c)
	}
	return candidates
}

// fastPath lands the head of the queue straight on the forge when its checks
// are green and the forge can merge it without help. It reports whether the
// head left the queue.
func (t *Train) fastPath(ctx context.Context, report *StepReport, head *candidate) bool {
	if head == nil || !head.green || !head.info.Mergeable {
		return false
	}
	// The fast path skips the batch, not the scope gate: a head that touches a
	// file it never declared is evicted on its own here, exactly as it would be
	// in a batch, and never merged.
	files, err := t.forge.ChangedFiles(ctx, head.entry.Repo, head.entry.Number)
	if err != nil {
		t.noteEntry(report, head.entry, fmt.Sprintf("read changed files: %v", err))
		return false
	}
	head.files = normalizeFiles(files)
	t.recordFiles(head.entry, head.files)
	if violations := scopeViolations(head.entry.ScopePaths, head.files); len(violations) > 0 {
		t.settle(report, entryRef(head.entry), completion{
			state:           StateRejected,
			reason:          ReasonScopeViolation,
			detail:          "touched files outside the declared scope: " + strings.Join(violations, ", "),
			expectSHA:       head.entry.ExpectedHeadSHA,
			scopeViolations: violations,
		})
		return true
	}

	// The forge is about to merge a head on the train's word. Nothing may have
	// taken the entry out of the queue, or moved it to another head, since the
	// round read it.
	if _, queued, sameHead := t.recheckQueued(head.entry, head.entry.ExpectedHeadSHA); !queued || !sameHead {
		// The entry left the queue, or the caller enqueued another head, while
		// the round was running: this candidate is stale and must not land.
		return true
	}

	result, err := t.forge.Merge(ctx, head.entry.Repo, head.entry.Number, head.entry.ExpectedHeadSHA, t.cfg.MergeMethod)
	if err != nil {
		t.noteEntry(report, head.entry, fmt.Sprintf("fast path merge: %v", err))
		return false
	}
	switch {
	case result.Merged:
		report.FastPath = true
		t.settle(report, entryRef(head.entry), completion{
			state:     StateMerged,
			detail:    "fast path: checks green and a clean merge",
			commit:    result.MergeCommit,
			via:       ViaFastPath,
			expectSHA: head.entry.ExpectedHeadSHA,
		})
		t.cleanupBranch(ctx, head.entry, report)
		return true
	case result.HeadMoved:
		t.settle(report, entryRef(head.entry), completion{
			state:     StateRejected,
			reason:    ReasonHeadMoved,
			detail:    result.Message,
			expectSHA: head.entry.ExpectedHeadSHA,
		})
		return true
	}
	// A conflict on the fast path is not a verdict yet: the batch path tests the
	// merge against the freshest base and evicts the pull request there.
	return false
}

// integrate merges the chosen batch into one worktree and pushes it as a single
// update of the base branch.
func (t *Train) integrate(ctx context.Context, report *StepReport, base string, plan batchPlan, byNumber map[int]*candidate) error {
	batchID := t.nextBatchID()
	report.BatchID = batchID
	report.BatchSize = len(plan.Chosen)

	worktree := filepath.Join(t.cfg.DataDir, "mergetrain-work", "batch-"+batchID)
	branch := "mergetrain/" + batchID
	if err := t.git.WorktreeAdd(ctx, t.cfg.RepoDir, worktree, branch, base); err != nil {
		return fmt.Errorf("mergetrain: create integration worktree: %w", err)
	}
	defer func() {
		cleanup := context.WithoutCancel(ctx)
		if err := t.git.WorktreeRemove(cleanup, t.cfg.RepoDir, worktree); err != nil {
			t.cfg.Logf("mergetrain: remove worktree %s: %v", worktree, err)
		}
		if err := t.git.DeleteLocalBranch(cleanup, t.cfg.RepoDir, branch); err != nil {
			t.cfg.Logf("mergetrain: delete local branch %s: %v", branch, err)
		}
	}()

	type landed struct {
		candidate *candidate
		commit    string
	}
	landedPRs := make([]landed, 0, len(plan.Chosen))
	for _, chosen := range plan.Chosen {
		c, ok := byNumber[chosen.Number]
		if !ok {
			continue
		}
		localRef := fmt.Sprintf("refs/mergetrain/pr-%d", c.entry.Number)
		sha, err := t.git.FetchRef(ctx, t.cfg.RepoDir, t.cfg.Remote, c.entry.HeadRef, localRef)
		if err != nil {
			// The head could not be fetched, so it could not be verified. The
			// pull request keeps its place and the batch lands without it.
			t.noteEntry(report, c.entry, fmt.Sprintf("fetch %s: %v", c.entry.HeadRef, err))
			continue
		}
		if !sameCommit(sha, c.entry.ExpectedHeadSHA) {
			t.settle(report, entryRef(c.entry), completion{
				state:     StateRejected,
				reason:    ReasonHeadMoved,
				detail:    fmt.Sprintf("fetched head %s, expected %s", shortSHA(sha), shortSHA(c.entry.ExpectedHeadSHA)),
				batchID:   batchID,
				expectSHA: c.entry.ExpectedHeadSHA,
			})
			continue
		}
		// One rebase of one head gets the budget the policy sets for it. A head
		// that runs past it is given up on: the worktree may hold half a merge,
		// so the batch stops here, nothing is pushed, and the next round starts
		// from a worktree of its own.
		mergeCtx, cancelMerge := context.WithTimeout(ctx, t.cfg.RebaseTimeout)
		result, err := t.git.MergeIntoWorktree(mergeCtx, worktree, sha)
		ranOut := errors.Is(mergeCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
		cancelMerge()
		if err != nil {
			if ranOut {
				t.noteEntry(report, c.entry, fmt.Sprintf("rebase of %s ran past the %s this policy gives one rebase; the batch stops here", shortSHA(sha), t.cfg.RebaseTimeout))
				return nil
			}
			t.noteEntry(report, c.entry, fmt.Sprintf("merge %s: %v", shortSHA(sha), err))
			continue
		}
		if !result.Merged {
			t.settle(report, entryRef(c.entry), completion{
				state:     StateRejected,
				reason:    ReasonMergeConflict,
				detail:    "conflicts: " + strings.Join(result.Conflicts, ", "),
				batchID:   batchID,
				expectSHA: c.entry.ExpectedHeadSHA,
			})
			continue
		}
		landedPRs = append(landedPRs, landed{candidate: c, commit: result.Commit})
	}
	if len(landedPRs) == 0 {
		return nil
	}

	// One push lands the whole batch, so every member has to be the entry the
	// round read: a pull request a caller cancelled, or moved to another head,
	// while the batch was being prepared must not reach the base branch with it.
	for _, l := range landedPRs {
		if _, queued, sameHead := t.recheckQueued(l.candidate.entry, l.candidate.entry.ExpectedHeadSHA); !queued || !sameHead {
			t.note(report, fmt.Sprintf("batch %s not pushed: %s is no longer queued at %s", batchID, l.candidate.entry.Key(), shortSHA(l.candidate.entry.ExpectedHeadSHA)))
			return nil
		}
	}

	// The base branch is read again right before the push. A base that moved
	// while the batch was integrated would refuse the push, and the refusal would
	// look like the fault of the pull requests in it; instead the round is
	// dropped, no attempt is spent, and the next round integrates the same batch
	// on the base that is there now.
	current, err := t.git.FetchBase(ctx, t.cfg.RepoDir, t.cfg.Remote, t.cfg.BaseBranch)
	if err != nil {
		t.note(report, fmt.Sprintf("batch %s not pushed: base branch %s could not be read again: %v", batchID, t.cfg.BaseBranch, err))
		return nil
	}
	if !sameCommit(current, base) {
		t.note(report, fmt.Sprintf("batch %s not pushed: base branch %s moved from %s to %s while the batch was integrated", batchID, t.cfg.BaseBranch, shortSHA(base), shortSHA(current)))
		return nil
	}

	refspec := fmt.Sprintf("HEAD:refs/heads/%s", t.cfg.BaseBranch)
	if err := t.git.PushBranch(ctx, worktree, t.cfg.Remote, refspec); err != nil {
		report.PushError = err.Error()
		// A push the remote refuses is either the base moving in the small window
		// between the check above and the push, or a failure of this round. Only
		// the second is the fault of the pull requests in the batch: the first
		// leaves them queued with the attempts they had, so a base that keeps
		// moving never uses up the attempts of the work waiting for it.
		moved := false
		if after, readErr := t.git.FetchBase(ctx, t.cfg.RepoDir, t.cfg.Remote, t.cfg.BaseBranch); readErr == nil && !sameCommit(after, base) {
			moved = true
		}
		for _, l := range landedPRs {
			if moved {
				t.note(report, fmt.Sprintf("batch %s not pushed: base branch %s moved under it, so %s keeps its place", batchID, t.cfg.BaseBranch, l.candidate.entry.Key()))
				continue
			}
			t.noteEntry(report, l.candidate.entry, fmt.Sprintf("push rejected: %v", err))
		}
		return nil
	}
	for _, l := range landedPRs {
		t.settle(report, entryRef(l.candidate.entry), completion{
			state:     StateMerged,
			detail:    "merged in batch " + batchID,
			commit:    l.commit,
			batchID:   batchID,
			via:       ViaBatch,
			expectSHA: l.candidate.entry.ExpectedHeadSHA,
		})
		t.cleanupBranch(ctx, l.candidate.entry, report)
	}
	return nil
}

// cleanupBranch deletes the head branch of a pull request that already landed.
// It is best effort: a branch that is already gone, or one the token may not
// delete, does not change the merge that already happened.
func (t *Train) cleanupBranch(ctx context.Context, entry Entry, report *StepReport) {
	if !t.cfg.deleteBranchAfterMerge() {
		return
	}
	branch := strings.TrimSpace(entry.Branch)
	if branch == "" {
		return
	}
	// A head branch that names the base branch is a mistake in the enqueue
	// request, not an instruction: deleting it would take the branch every
	// merge lands on with it.
	if branch == t.cfg.BaseBranch || branch == entry.BaseBranch || branch == "refs/heads/"+t.cfg.BaseBranch {
		t.note(report, fmt.Sprintf("refusing to delete branch %s: it is the base branch", branch))
		return
	}
	if err := t.git.DeleteRemoteBranch(ctx, t.cfg.RepoDir, t.cfg.Remote, branch); err != nil {
		t.note(report, fmt.Sprintf("delete branch %s: %v", branch, err))
	}
}

// settle records the verdict on one entry, persists it and appends it to the
// step report.
//
// A verdict names the head it was reached for. An entry whose head moved while
// the round was running keeps its place: the caller asked for a different head,
// and the verdict on the old one would be a lie about the new one.
func (t *Train) settle(report *StepReport, ref string, done completion) (Entry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	for i := range t.doc.Entries {
		entry := t.doc.Entries[i]
		if !matchesRef(ref, entry) || entry.Terminal() {
			continue
		}
		if done.expectSHA != "" && !sameCommit(entry.ExpectedHeadSHA, done.expectSHA) {
			continue
		}
		now := t.cfg.Now()
		entry.State = done.state
		entry.Reason = done.reason
		entry.Detail = done.detail
		if done.commit != "" {
			entry.MergeCommit = done.commit
		}
		if done.batchID != "" {
			entry.BatchID = done.batchID
		}
		if done.via != "" {
			entry.Via = done.via
		}
		if len(done.scopeViolations) > 0 {
			entry.ScopeViolations = append([]string(nil), done.scopeViolations...)
		}
		entry.LastError = ""
		entry.CompletedAt = &now
		entry.UpdatedAt = now
		t.doc.Entries[i] = entry
		if err := t.persistLocked(); err != nil {
			t.cfg.Logf("mergetrain: persist entry %s: %v", ref, err)
		}
		switch done.state {
		case StateMerged:
			report.Merged = append(report.Merged, MergedPR{
				Number:      entry.Number,
				MergeCommit: entry.MergeCommit,
				Via:         done.via,
				BatchID:     done.batchID,
			})
		case StateRejected:
			report.Rejected = append(report.Rejected, RejectedPR{
				Number: entry.Number,
				Reason: done.reason,
				Detail: done.detail,
			})
		}
		return entry, true
	}
	return Entry{}, false
}

// noteEntry records a transient failure on one entry without taking it out of
// the queue, up to the attempts the configuration allows. An entry that has
// failed that many rounds is refused, so one broken head cannot keep the train
// spinning forever.
func (t *Train) noteEntry(report *StepReport, entry Entry, message string) {
	ref := entryRef(entry)
	t.note(report, entry.Key()+": "+message)
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.doc.Entries {
		current := t.doc.Entries[i]
		if !matchesRef(ref, current) || current.Terminal() {
			continue
		}
		now := t.cfg.Now()
		current.Attempts++
		current.LastError = message
		current.UpdatedAt = now
		exhausted := current.Attempts >= t.cfg.MaxAttempts
		if exhausted {
			current.State = StateRejected
			current.Reason = ReasonAttemptsExhausted
			current.Detail = fmt.Sprintf("gave up after %d rounds; last error: %s", current.Attempts, message)
			current.CompletedAt = &now
		}
		t.doc.Entries[i] = current
		if err := t.persistLocked(); err != nil {
			t.cfg.Logf("mergetrain: persist entry %s: %v", ref, err)
		}
		if exhausted {
			report.Rejected = append(report.Rejected, RejectedPR{
				Number: current.Number,
				Reason: ReasonAttemptsExhausted,
				Detail: current.Detail,
			})
		}
		return
	}
}

// note appends one line to the step report and to the log.
func (t *Train) note(report *StepReport, message string) {
	report.Errors = append(report.Errors, message)
	t.cfg.Logf("mergetrain: %s", message)
}

// refreshRef remembers the head ref and branch the forge just reported, so the
// batch path fetches the right ref even for a pull request that was enqueued
// without one.
func (t *Train) refreshRef(entry Entry, info ForgePR) Entry {
	headRef := info.HeadRef
	if headRef == "" {
		headRef = entry.HeadRef
	}
	if headRef == "" {
		headRef = fmt.Sprintf("refs/pull/%d/head", entry.Number)
	}
	branch := info.Branch
	if branch == "" {
		branch = entry.Branch
	}
	if headRef == entry.HeadRef && branch == entry.Branch {
		entry.HeadRef = headRef
		return entry
	}
	entry.HeadRef = headRef
	entry.Branch = branch

	ref := entryRef(entry)
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.doc.Entries {
		if !matchesRef(ref, t.doc.Entries[i]) || t.doc.Entries[i].Terminal() {
			continue
		}
		t.doc.Entries[i].HeadRef = headRef
		t.doc.Entries[i].Branch = branch
		t.doc.Entries[i].UpdatedAt = t.cfg.Now()
		if err := t.persistLocked(); err != nil {
			t.cfg.Logf("mergetrain: persist entry %s: %v", ref, err)
		}
		break
	}
	return entry
}

// recordFiles remembers the files a pull request touches, so an operator can
// see why the train batched what it batched.
//
// Only an entry that is still waiting is written: a settled entry is history,
// and the files a pull request touches now are not what it touched when it was
// refused or cancelled.
func (t *Train) recordFiles(entry Entry, files []string) {
	ref := entryRef(entry)
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.doc.Entries {
		current := t.doc.Entries[i]
		if !matchesRef(ref, current) || current.Terminal() {
			continue
		}
		current.ChangedFiles = append([]string(nil), files...)
		current.UpdatedAt = t.cfg.Now()
		t.doc.Entries[i] = current
		if err := t.persistLocked(); err != nil {
			t.cfg.Logf("mergetrain: persist entry %s: %v", ref, err)
		}
		return
	}
}

// recordStep keeps the last report in the queue file.
func (t *Train) recordStep(report StepReport) {
	t.mu.Lock()
	defer t.mu.Unlock()
	snapshot := report
	t.doc.LastStep = &snapshot
	if err := t.persistLocked(); err != nil {
		t.cfg.Logf("mergetrain: persist step report: %v", err)
	}
}

// persistLocked writes the document. The caller holds mu.
// UpdatedAt is only committed to memory after Save succeeds so a write failure
// leaves in-memory state identical to disk.
func (t *Train) persistLocked() error {
	now := t.cfg.Now()
	doc := t.doc
	doc.UpdatedAt = now
	if err := t.store.Save(doc); err != nil {
		return err
	}
	t.doc.UpdatedAt = now
	return nil
}

// queuedEntries returns the queue in enqueue order.
func (t *Train) queuedEntries() []Entry {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Entry, 0, len(t.doc.Entries))
	for _, entry := range t.doc.Entries {
		if entry.State == StateQueued {
			out = append(out, cloneEntry(entry))
		}
	}
	sortEntries(out)
	return out
}

// queuedCount reports how many pull requests are still waiting.
func (t *Train) queuedCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	count := 0
	for _, entry := range t.doc.Entries {
		if entry.State == StateQueued {
			count++
		}
	}
	return count
}

// nextBatchID returns an identifier that is unique across restarts: the clock
// names the round and a counter keeps two rounds apart even when the clock
// cannot tell them apart.
func (t *Train) nextBatchID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.batchSeq++
	return fmt.Sprintf("%d-%d", t.cfg.Now().UTC().UnixNano(), t.batchSeq)
}

// entryRef names one entry for the helpers that settle, note or record it. The
// entry id is preferred, because the queue file can hold several entries of the
// same pull request at once; the pull request key is the fallback for a queue
// file written before entry ids existed.
func entryRef(entry Entry) string {
	if entry.EntryID != "" {
		return entry.EntryID
	}
	return entry.Key()
}

// matchesRef reports whether an entry is the one a ref names. When an entry
// carries its own EntryID, only that EntryID matches (preventing a custom
// EntryID from colliding with another PR's legacy Key); legacy entries without
// an EntryID fall back to matching Key.
func matchesRef(ref string, entry Entry) bool {
	if entry.EntryID != "" {
		return entry.EntryID == ref
	}
	return entry.Key() == ref
}

// recheckQueued reads one entry as the queue holds it now and reports whether
// it is still waiting and still pinned to expectedSHA. A step calls it right
// before it asks the forge to merge, or pushes a batch, so a caller that
// cancelled the entry, or enqueued a new head, in the middle of a round cannot
// have the old head landed.
func (t *Train) recheckQueued(entry Entry, expectedSHA string) (Entry, bool, bool) {
	ref := entryRef(entry)
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, current := range t.doc.Entries {
		if !matchesRef(ref, current) || current.Terminal() {
			continue
		}
		if expectedSHA != "" && !sameCommit(current.ExpectedHeadSHA, expectedSHA) {
			return cloneEntry(current), true, false
		}
		return cloneEntry(current), true, true
	}
	return Entry{}, false, false
}

// sortEntries orders entries by enqueue order.
func sortEntries(entries []Entry) {
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Seq < entries[j].Seq })
}

// cloneEntry copies an entry so a caller cannot mutate the queue through it.
func cloneEntry(entry Entry) Entry {
	out := entry
	out.ScopePaths = append([]string(nil), entry.ScopePaths...)
	out.ScopeViolations = append([]string(nil), entry.ScopeViolations...)
	out.ChangedFiles = append([]string(nil), entry.ChangedFiles...)
	if entry.CompletedAt != nil {
		at := *entry.CompletedAt
		out.CompletedAt = &at
	}
	return out
}

// shortSHA abbreviates a commit name for a human-readable detail line.
func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// sameCommit reports whether two commit names are the same commit, allowing the
// abbreviation git itself allows.
func sameCommit(a, b string) bool {
	a = strings.ToLower(strings.TrimSpace(a))
	b = strings.ToLower(strings.TrimSpace(b))
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if len(a) >= 7 && len(b) >= 7 {
		return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
	}
	return false
}
