package mergetrain

import (
	"context"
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
		existing.ExpectedHeadSHA = req.ExpectedHeadSHA
		if req.HeadRef != "" {
			existing.HeadRef = req.HeadRef
		}
		if req.Branch != "" {
			existing.Branch = req.Branch
		}
		if len(req.ScopePaths) > 0 {
			existing.ScopePaths = req.ScopePaths
		}
		if req.RequestedBy != "" {
			existing.RequestedBy = req.RequestedBy
		}
		if req.Title != "" {
			existing.Title = req.Title
		}
		existing.Attempts = 0
		existing.LastError = ""
		existing.UpdatedAt = now
		t.doc.Entries[i] = existing
		if err := t.persistLocked(); err != nil {
			return existing, false, err
		}
		return existing, false, nil
	}

	entry := Entry{
		Number:          req.Number,
		Repo:            req.Repo,
		ExpectedHeadSHA: req.ExpectedHeadSHA,
		HeadRef:         req.HeadRef,
		Branch:          req.Branch,
		BaseBranch:      req.BaseBranch,
		ScopePaths:      req.ScopePaths,
		RequestedBy:     req.RequestedBy,
		Title:           req.Title,
		Seq:             t.doc.NextSeq,
		State:           StateQueued,
		EnqueuedAt:      now,
		UpdatedAt:       now,
	}
	t.doc.NextSeq++
	t.doc.Entries = append(t.doc.Entries, entry)
	if err := t.persistLocked(); err != nil {
		return entry, false, err
	}
	return entry, true, nil
}

// Cancel takes a queued pull request back out of the train.
//
// The second return value reports whether this call is the one that cancelled
// it; cancelling something that already left the queue changes nothing and
// reports false.
func (t *Train) Cancel(number int) (Entry, bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	for i := range t.doc.Entries {
		entry := t.doc.Entries[i]
		if entry.Repo != t.cfg.Repo || entry.Number != number {
			continue
		}
		if entry.Terminal() {
			return entry, false, nil
		}
		now := t.cfg.Now()
		entry.State = StateCancelled
		entry.Reason = ReasonCancelled
		entry.Detail = "cancelled by a caller before it landed"
		entry.CompletedAt = &now
		entry.UpdatedAt = now
		t.doc.Entries[i] = entry
		if err := t.persistLocked(); err != nil {
			return entry, true, err
		}
		return entry, true, nil
	}
	return Entry{}, false, fmt.Errorf("%w: pull request #%d", ErrNotFound, number)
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
			t.noteEntry(report, c.entry.Key(), fmt.Sprintf("read changed files: %v", err))
			continue
		}
		c.files = normalizeFiles(files)
		t.recordFiles(c.entry.Key(), c.files)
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
		t.settle(report, c.entry.Key(), completion{
			state:  StateRejected,
			reason: ReasonScopeViolation,
			detail: "touched files outside the declared scope: " + strings.Join(violation.Files, ", "),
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
			t.noteEntry(report, entry.Key(), fmt.Sprintf("read pull request: %v", err))
			continue
		}
		switch {
		case info.State == PRStateMerged:
			t.settle(report, entry.Key(), completion{
				state:  StateMerged,
				detail: "already merged on the forge",
				commit: info.MergeCommit,
				via:    ViaReconcile,
			})
			t.cleanupBranch(ctx, entry, report)
			continue
		case info.State == PRStateClosed:
			t.settle(report, entry.Key(), completion{
				state:  StateRejected,
				reason: ReasonPullRequestClosed,
				detail: "the pull request was closed without merging",
			})
			continue
		}
		if !sameCommit(info.HeadSHA, entry.ExpectedHeadSHA) {
			t.settle(report, entry.Key(), completion{
				state:  StateRejected,
				reason: ReasonHeadMoved,
				detail: fmt.Sprintf("head is %s, expected %s; enqueue the new head to land it", shortSHA(info.HeadSHA), shortSHA(entry.ExpectedHeadSHA)),
			})
			continue
		}
		if info.BaseBranch != "" && info.BaseBranch != t.cfg.BaseBranch {
			t.settle(report, entry.Key(), completion{
				state:  StateRejected,
				reason: ReasonBaseBranchMismatch,
				detail: fmt.Sprintf("the pull request targets %s, not %s", info.BaseBranch, t.cfg.BaseBranch),
			})
			continue
		}
		entry = t.refreshRef(entry, info)

		checks, err := t.forge.Checks(ctx, entry.Repo, entry.ExpectedHeadSHA)
		if err != nil {
			t.noteEntry(report, entry.Key(), fmt.Sprintf("read checks: %v", err))
			continue
		}
		c := &candidate{entry: entry, info: info, checks: checks}
		switch checkVerdict(checks, t.cfg.RequiredChecks) {
		case verdictFailed:
			t.settle(report, entry.Key(), completion{
				state:  StateRejected,
				reason: ReasonChecksFailed,
				detail: describeFailedChecks(checks, t.cfg.RequiredChecks),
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
	result, err := t.forge.Merge(ctx, head.entry.Repo, head.entry.Number, head.entry.ExpectedHeadSHA, t.cfg.MergeMethod)
	if err != nil {
		t.noteEntry(report, head.entry.Key(), fmt.Sprintf("fast path merge: %v", err))
		return false
	}
	switch {
	case result.Merged:
		report.FastPath = true
		t.settle(report, head.entry.Key(), completion{
			state:  StateMerged,
			detail: "fast path: checks green and a clean merge",
			commit: result.MergeCommit,
			via:    ViaFastPath,
		})
		t.cleanupBranch(ctx, head.entry, report)
		return true
	case result.HeadMoved:
		t.settle(report, head.entry.Key(), completion{
			state:  StateRejected,
			reason: ReasonHeadMoved,
			detail: result.Message,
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
			t.noteEntry(report, c.entry.Key(), fmt.Sprintf("fetch %s: %v", c.entry.HeadRef, err))
			continue
		}
		if !sameCommit(sha, c.entry.ExpectedHeadSHA) {
			t.settle(report, c.entry.Key(), completion{
				state:   StateRejected,
				reason:  ReasonHeadMoved,
				detail:  fmt.Sprintf("fetched head %s, expected %s", shortSHA(sha), shortSHA(c.entry.ExpectedHeadSHA)),
				batchID: batchID,
			})
			continue
		}
		result, err := t.git.MergeIntoWorktree(ctx, worktree, sha)
		if err != nil {
			t.noteEntry(report, c.entry.Key(), fmt.Sprintf("merge %s: %v", shortSHA(sha), err))
			continue
		}
		if !result.Merged {
			t.settle(report, c.entry.Key(), completion{
				state:   StateRejected,
				reason:  ReasonMergeConflict,
				detail:  "conflicts: " + strings.Join(result.Conflicts, ", "),
				batchID: batchID,
			})
			continue
		}
		landedPRs = append(landedPRs, landed{candidate: c, commit: result.Commit})
	}
	if len(landedPRs) == 0 {
		return nil
	}

	refspec := fmt.Sprintf("HEAD:refs/heads/%s", t.cfg.BaseBranch)
	if err := t.git.PushBranch(ctx, worktree, t.cfg.Remote, refspec); err != nil {
		// The base branch moved under the batch. Nothing is lost: the members
		// stay queued and the next round pre-integrates them again.
		report.PushError = err.Error()
		for _, l := range landedPRs {
			t.noteEntry(report, l.candidate.entry.Key(), fmt.Sprintf("push rejected: %v", err))
		}
		return nil
	}
	for _, l := range landedPRs {
		t.settle(report, l.candidate.entry.Key(), completion{
			state:   StateMerged,
			detail:  "merged in batch " + batchID,
			commit:  l.commit,
			batchID: batchID,
			via:     ViaBatch,
		})
		t.cleanupBranch(ctx, l.candidate.entry, report)
	}
	return nil
}

// cleanupBranch deletes the head branch of a pull request that already landed.
// It is best effort: a branch that is already gone, or one the token may not
// delete, does not change the merge that already happened.
func (t *Train) cleanupBranch(ctx context.Context, entry Entry, report *StepReport) {
	branch := entry.Branch
	if branch == "" {
		return
	}
	if err := t.git.DeleteRemoteBranch(ctx, t.cfg.RepoDir, t.cfg.Remote, branch); err != nil {
		t.note(report, fmt.Sprintf("delete branch %s: %v", branch, err))
	}
}

// settle records the verdict on one entry, persists it and appends it to the
// step report.
func (t *Train) settle(report *StepReport, key string, done completion) (Entry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	for i := range t.doc.Entries {
		entry := t.doc.Entries[i]
		if entry.Key() != key || entry.Terminal() {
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
		entry.LastError = ""
		entry.CompletedAt = &now
		entry.UpdatedAt = now
		t.doc.Entries[i] = entry
		if err := t.persistLocked(); err != nil {
			t.cfg.Logf("mergetrain: persist entry %s: %v", key, err)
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
// the queue.
func (t *Train) noteEntry(report *StepReport, key string, message string) {
	t.note(report, key+": "+message)
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.doc.Entries {
		entry := t.doc.Entries[i]
		if entry.Key() != key || entry.Terminal() {
			continue
		}
		entry.Attempts++
		entry.LastError = message
		entry.UpdatedAt = t.cfg.Now()
		t.doc.Entries[i] = entry
		if err := t.persistLocked(); err != nil {
			t.cfg.Logf("mergetrain: persist entry %s: %v", key, err)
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

	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.doc.Entries {
		if t.doc.Entries[i].Key() != entry.Key() || t.doc.Entries[i].Terminal() {
			continue
		}
		t.doc.Entries[i].HeadRef = headRef
		t.doc.Entries[i].Branch = branch
		t.doc.Entries[i].UpdatedAt = t.cfg.Now()
		if err := t.persistLocked(); err != nil {
			t.cfg.Logf("mergetrain: persist entry %s: %v", entry.Key(), err)
		}
		break
	}
	return entry
}

// recordFiles remembers the files a pull request touches, so an operator can
// see why the train batched what it batched.
func (t *Train) recordFiles(key string, files []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.doc.Entries {
		if t.doc.Entries[i].Key() != key {
			continue
		}
		t.doc.Entries[i].ChangedFiles = files
		t.doc.Entries[i].UpdatedAt = t.cfg.Now()
		if err := t.persistLocked(); err != nil {
			t.cfg.Logf("mergetrain: persist entry %s: %v", key, err)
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
func (t *Train) persistLocked() error {
	t.doc.UpdatedAt = t.cfg.Now()
	if err := t.store.Save(t.doc); err != nil {
		return err
	}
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

// nextBatchID returns an identifier that is unique across restarts.
func (t *Train) nextBatchID() string {
	return fmt.Sprintf("%d", t.cfg.Now().UTC().UnixNano())
}

// sortEntries orders entries by enqueue order.
func sortEntries(entries []Entry) {
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Seq < entries[j].Seq })
}

// cloneEntry copies an entry so a caller cannot mutate the queue through it.
func cloneEntry(entry Entry) Entry {
	out := entry
	out.ScopePaths = append([]string(nil), entry.ScopePaths...)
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
