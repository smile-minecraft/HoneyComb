package main

// The merge train of this computer: one shared queue, one policy, five RPCs and
// the broker-owned tools every Lead agent of a project shares.
//
// A daemon owns exactly one train. Every lead agent enqueues its reviewed pull
// requests into it through the capability broker, the train lands them in
// batches on the base branch instead of letting two agents race on the same
// branch, and a pull request that landed gives back the clean working copy of
// the task that made it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/mergetrain"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/sessionworktree"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

const (
	// mergeTrainPolicyFileName keeps the batching policy of this computer between
	// boots. The queue itself lives in mergetrain.json, which the train owns.
	mergeTrainPolicyFileName = "mergetrain-policy.json"
	// eventSessionWorktreeReleased tells every shell that the clean working copy
	// of a task was given back because its pull request landed.
	eventSessionWorktreeReleased = "session.worktree.released"
	// mergeTrainWatchEvery is how often the daemon looks at the queue of the
	// train for merges to clean up after and for changes to publish.
	mergeTrainWatchEvery = 2 * time.Second
)

// mergeTrainRepo is the repository the shared train lands pull requests on.
type mergeTrainRepo struct {
	// ProjectID is the project whose folder is the clone of the train.
	ProjectID string
	// Dir is the local clone every integration worktree is made out of.
	Dir string
	// Slug is the forge repository, "owner/name".
	Slug string
	// BaseBranch is the branch every pull request lands on.
	BaseBranch string
}

// mergeTrainEnqueue is one pull request a caller asks the train to land, whoever
// the caller is: the control plane of this computer or a Lead agent through the
// capability broker.
type mergeTrainEnqueue struct {
	ProjectID   string
	Number      int
	HeadSHA     string
	Branch      string
	Title       string
	WorkID      string
	ScopePaths  []string
	RequestedBy string
	BaseBranch  string
}

// mergeTrainService owns the one train of this boot.
type mergeTrainService struct {
	d *Daemon

	mu sync.Mutex
	// train is the queue of this computer. Nil until the repository of the train
	// is known, which is what the control plane answers before that.
	train *mergetrain.Train
	// forge looks a pull request up when a caller left its head or its branch
	// empty. It is the same driver the train asks.
	forge mergetrain.ForgeDriver
	// policy is the batching policy the train runs with, as it is stored.
	policy protocol.MergeTrainPolicy
	// announcedAt is when the queue last changed as far as a shell was told, so a
	// change is published once.
	announcedAt time.Time
	// openedAt is when the train of this boot was opened, which is the last time
	// its queue changed while nothing was ever asked of it.
	openedAt time.Time
	// cleaned holds the entries whose working copies were already given back, by
	// entry id, so a merge is cleaned up once.
	cleaned map[string]bool
	// stopLoop ends the loop of the train when the daemon stops.
	stopLoop context.CancelFunc
	// wg tracks the active Run/watch goroutines so restart and close wait for
	// any in-flight StepOnce persistence before opening a new Train or exiting.
	wg sync.WaitGroup
	// policyMu serializes policy writes and restarts.
	policyMu sync.Mutex
	// started says the loop of the train runs, and base is the context it is a
	// child of, so a policy that changed opens the train again under the same
	// daemon. closed prevents restart from spawning loops after close().
	started bool
	closed  bool
	base    context.Context

	// repo resolves the repository the train lands on. Nil reads the registered
	// projects of this daemon; a test names a folder of its own.
	repo func(ctx context.Context) (mergeTrainRepo, error)
	// build makes the train for one configuration. Nil builds the one of this
	// computer, on git and the gh forge driver.
	build func(cfg mergetrain.Config, forge mergetrain.ForgeDriver, git mergetrain.GitDriver) (*mergetrain.Train, error)
	// watcher is the PR babysitter of this boot. It shares the pull request
	// state machine with the train through trainOwns, so a pull request the
	// train queued is never watched twice.
	watcher *prWatchService
}

// newMergeTrainService builds the service of one daemon and reads the policy the
// last boot left behind.
func newMergeTrainService(d *Daemon) *mergeTrainService {
	s := &mergeTrainService{
		d:       d,
		policy:  protocol.DefaultMergeTrainPolicy(),
		cleaned: map[string]bool{},
	}
	if stored, err := readMergeTrainPolicy(d.cfg.DataDir); err == nil {
		s.policy = stored
	}
	s.watcher = newPRWatchService(s)
	return s
}

// trainOwns reports whether the merge train of this computer took one pull
// request over: it sits in the queue of the train right now. The PR watch asks
// it before a watch starts and on every poll, which is how the two halves of
// one pull request state machine never babysit the same pull request twice.
func (s *mergeTrainService) trainOwns(ctx context.Context, repo string, number int) bool {
	s.mu.Lock()
	train := s.train
	s.mu.Unlock()
	if train == nil {
		return false
	}
	// Status reads the queue of the train without touching the repository.
	_ = ctx
	status := train.Status()
	for _, entry := range status.Queued {
		if entry.Number != number {
			continue
		}
		if repo == "" || entry.Repo == repo {
			return true
		}
	}
	return false
}

// registerMergeTrainMethods installs the merge train on the trusted local socket
// and the read-only half on the listener of paired devices. A phone reads the
// queue and the policy it runs with; it never enqueues a pull request, withdraws
// one or changes the policy of the train of this computer.
func (d *Daemon) registerMergeTrainMethods() error {
	local := map[string]gateway.RPCHandlerFunc{
		client.MethodPRTrainStatus:    d.handlePRTrainStatus,
		client.MethodPRTrainEnqueue:   d.handlePRTrainEnqueue,
		client.MethodPRTrainCancel:    d.handlePRTrainCancel,
		client.MethodPRTrainPolicyGet: d.handlePRTrainPolicyGet,
		client.MethodPRTrainPolicySet: d.handlePRTrainPolicySet,
		client.MethodPRWatchStart:     d.handlePRWatchStart,
		client.MethodPRWatchStatus:    d.handlePRWatchStatus,
		client.MethodPRWatchStop:      d.handlePRWatchStop,
	}
	for name, handler := range local {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	remote := map[string]gateway.RPCHandlerFunc{
		client.MethodPRTrainStatus:    d.handlePRTrainStatus,
		client.MethodPRTrainPolicyGet: d.handlePRTrainPolicyGet,
		client.MethodPRWatchStatus:    d.handlePRWatchStatus,
	}
	for name, handler := range remote {
		if err := d.remote.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	// The storage governor belongs to the same control plane surfaces: one
	// scheduler for the data directory, one status and one collection entry.
	if err := d.registerStorageGovernorMethods(); err != nil {
		return err
	}
	return nil
}

// start opens the train of the repository of this computer and runs it. A
// computer whose projects hold no forge repository has no train to run: the
// policy is still answered, the queue is empty and an enqueue says why it can
// not land anything yet.
func (s *mergeTrainService) start(ctx context.Context) {
	train, err := s.running(ctx)
	if err != nil {
		s.d.logger.Info("merge train not started", daemonlog.ErrorKey, err)
		return
	}
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started, s.base = true, ctx
	loop, cancel := context.WithCancel(ctx)
	s.stopLoop = cancel
	s.mu.Unlock()
	s.loop(loop, train)
}

// loop runs the train and the watcher of its queue until ctx is done.
func (s *mergeTrainService) loop(ctx context.Context, train *mergetrain.Train) {
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		if err := train.Run(ctx); err != nil {
			s.d.logger.Error("merge train stopped", daemonlog.ErrorKey, err)
		}
	}()
	go func() {
		defer s.wg.Done()
		s.watch(ctx, train)
	}()
}

// restart opens the train again with the policy that is stored now. The queue
// file is shared, so nothing that waits is lost, and a train that was running
// runs again on the new policy. Callers hold policyMu.
func (s *mergeTrainService) restart() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	started, base := s.started, s.base
	previous := s.stopLoop
	s.stopLoop = nil
	s.mu.Unlock()
	if previous != nil {
		previous()
	}
	s.wg.Wait()
	s.mu.Lock()
	s.train = nil
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	if !started || base == nil {
		return nil
	}
	loop, cancel := context.WithCancel(base)
	s.mu.Lock()
	s.stopLoop = cancel
	s.mu.Unlock()
	train, err := s.running(loop)
	if err != nil {
		cancel()
		return internalError(err)
	}
	s.loop(loop, train)
	return nil
}

// close stops the loop of the train and waits for in-flight steps to finish.
func (s *mergeTrainService) close() {
	s.policyMu.Lock()
	defer s.policyMu.Unlock()
	if s.watcher != nil {
		s.watcher.close()
	}
	s.mu.Lock()
	s.closed = true
	s.started = false
	cancel := s.stopLoop
	s.stopLoop = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

// running returns the train of this boot, opening it the first time it is asked
// for.
func (s *mergeTrainService) running(ctx context.Context) (*mergetrain.Train, error) {
	s.mu.Lock()
	train := s.train
	s.mu.Unlock()
	if train != nil {
		return train, nil
	}
	repo, err := s.repository(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.train != nil {
		return s.train, nil
	}
	policy := s.policy.Normalize()
	cfg := mergetrain.Config{
		DataDir:                s.d.cfg.DataDir,
		RepoDir:                repo.Dir,
		Repo:                   repo.Slug,
		BaseBranch:             repo.BaseBranch,
		MergeMethod:            string(policy.MergeMethod),
		MaxBatchSize:           policy.MaxBatchSize,
		DeleteBranchAfterMerge: policy.DeleteBranchAfterMerge,
		RebaseTimeout:          time.Duration(policy.RebaseTimeoutSeconds) * time.Second,
		Now:                    s.d.now,
		Logf: func(format string, args ...any) {
			s.d.logger.Warn("merge train", "detail", fmt.Sprintf(format, args...))
		},
	}
	// A test names the forge itself; every other daemon asks gh.
	if s.forge == nil {
		s.forge = mergetrain.NewGhForgeDriver()
	}
	forge := s.forge
	build := s.build
	if build == nil {
		build = mergetrain.New
	}
	train, err = build(cfg, forge, mergetrain.NewGitCLIDriver())
	if err != nil {
		return nil, err
	}
	s.train, s.openedAt = train, s.d.now()
	return train, nil
}

// repository answers the repository the train of this computer lands on: the
// first registered project whose folder is a git repository with a forge remote.
// A project a test named itself is asked first.
func (s *mergeTrainService) repository(ctx context.Context) (mergeTrainRepo, error) {
	if s.repo != nil {
		return s.repo(ctx)
	}
	hive, err := s.d.engine()
	if err != nil {
		return mergeTrainRepo{}, errors.New("this daemon has no HiveWork engine open, so no repository is known yet")
	}
	projects, err := hive.ListProjects(ctx)
	if err != nil {
		return mergeTrainRepo{}, err
	}
	for _, project := range projects {
		root := strings.TrimSpace(project.RootPath)
		if root == "" {
			continue
		}
		url, err := gitOriginURL(ctx, root)
		if err != nil {
			continue
		}
		slug, err := forgeRepoSlug(url)
		if err != nil {
			continue
		}
		return mergeTrainRepo{ProjectID: project.ID, Dir: root, Slug: slug, BaseBranch: defaultMergeTrainBaseBranch}, nil
	}
	return mergeTrainRepo{}, errors.New("no registered project is a repository with a forge remote, so no merge train runs")
}

// defaultMergeTrainBaseBranch is the branch a train lands on when the daemon
// learns nothing else about its repository.
const defaultMergeTrainBaseBranch = "main"

// gitOriginURL reads the URL of the origin remote of one repository. git runs
// with the environment rules the daemon uses everywhere: no GIT_* variable of
// the process it was started from and no prompt for a login.
func gitOriginURL(ctx context.Context, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "config", "--get", "remote.origin.url")
	cmd.Dir = dir
	env := make([]string, 0, len(os.Environ())+2)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(name), "GIT_") {
			continue
		}
		env = append(env, entry)
	}
	cmd.Env = append(env, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("read the origin remote of %s: %w", dir, err)
	}
	url := strings.TrimSpace(string(out))
	if url == "" {
		return "", fmt.Errorf("%s has no origin remote", dir)
	}
	return url, nil
}

// forgeRepoSlug reads "owner/name" out of the URL of a git remote. A URL that
// names no repository on a forge is refused, so a train never lands pull
// requests of a repository nobody named.
func forgeRepoSlug(url string) (string, error) {
	url = strings.TrimSpace(url)
	url = strings.TrimSuffix(url, ".git")
	url = strings.TrimSuffix(url, "/")
	var path string
	switch {
	case strings.Contains(url, "://"):
		_, rest, _ := strings.Cut(url, "://")
		_, after, ok := strings.Cut(rest, "/")
		if !ok {
			return "", fmt.Errorf("the remote %q names no repository", url)
		}
		path = after
	case strings.Contains(url, ":"):
		_, after, _ := strings.Cut(url, ":")
		path = after
	default:
		return "", fmt.Errorf("the remote %q names no repository", url)
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 {
		return "", fmt.Errorf("the remote %q names no repository", url)
	}
	owner, name := strings.TrimSpace(parts[len(parts)-2]), strings.TrimSpace(parts[len(parts)-1])
	if owner == "" || name == "" {
		return "", fmt.Errorf("the remote %q names no repository", url)
	}
	return owner + "/" + name, nil
}

// mergeTrainID names the train of one repository and base branch, so an update
// can be applied to the train it belongs to.
func mergeTrainID(repo, baseBranch string) string {
	return repo + "@" + baseBranch
}

// watch looks at the queue of the train for what it changed, publishes the
// snapshot and gives back the clean working copies of the tasks whose pull
// requests landed.
func (s *mergeTrainService) watch(ctx context.Context, train *mergetrain.Train) {
	ticker := time.NewTicker(mergeTrainWatchEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.reconcile(ctx, train)
		}
	}
}

// reconcile handles the merges this boot has not handled yet and publishes the
// queue when it changed since a shell was last told.
func (s *mergeTrainService) reconcile(ctx context.Context, train *mergetrain.Train) {
	status := train.Status()
	s.mu.Lock()
	var landed []mergetrain.Entry
	for _, entry := range status.Merged {
		if entry.EntryID != "" && s.cleaned[entry.EntryID] {
			continue
		}
		if entry.EntryID != "" {
			s.cleaned[entry.EntryID] = true
		}
		landed = append(landed, entry)
	}
	s.mu.Unlock()
	if len(landed) > 0 {
		s.d.releaseMergedWorktrees(ctx, landed)
	}
	s.announce(train)
}

// announce publishes the snapshot of the train when the queue changed since the
// last time it was published.
func (s *mergeTrainService) announce(train *mergetrain.Train) {
	snapshot, err := s.snapshotOf(train)
	if err != nil {
		s.d.logger.Error("the merge train snapshot could not be built", daemonlog.ErrorKey, err)
		return
	}
	s.mu.Lock()
	changed := !snapshot.UpdatedAt.Equal(s.announcedAt)
	if changed {
		s.announcedAt = snapshot.UpdatedAt
	}
	s.mu.Unlock()
	if changed {
		s.d.publish(client.EventPRTrainUpdated, snapshot)
	}
}

// snapshotOf is the train as the control plane and the UI see it.
func (s *mergeTrainService) snapshotOf(train *mergetrain.Train) (protocol.MergeTrainSnapshot, error) {
	status := train.Status()
	s.mu.Lock()
	policy, openedAt := s.policy, s.openedAt
	s.mu.Unlock()
	updatedAt := status.UpdatedAt
	if updatedAt.IsZero() {
		// A queue nothing was ever asked of changed last when the train of this
		// boot was opened.
		updatedAt = openedAt
	}
	snapshot := protocol.MergeTrainSnapshot{
		TrainID:    mergeTrainID(status.Repo, status.BaseBranch),
		BaseBranch: status.BaseBranch,
		Policy:     policy,
		Items:      mergeTrainItems(status),
		UpdatedAt:  updatedAt,
	}.Normalize()
	if err := snapshot.Validate(); err != nil {
		return protocol.MergeTrainSnapshot{}, err
	}
	return snapshot, nil
}

// mergeTrainItems turns the queue of the train into the items of a snapshot:
// what still waits in the order the train will process it, then the history of
// what landed, was refused or was withdrawn.
func mergeTrainItems(status mergetrain.Status) []protocol.MergeTrainItem {
	entries := make([]mergetrain.Entry, 0, len(status.Queued)+len(status.Merged)+len(status.Rejected)+len(status.Cancelled))
	entries = append(entries, status.Queued...)
	entries = append(entries, status.Merged...)
	entries = append(entries, status.Rejected...)
	entries = append(entries, status.Cancelled...)
	items := make([]protocol.MergeTrainItem, 0, len(entries))
	for _, entry := range entries {
		items = append(items, mergeTrainItem(entry))
	}
	return items
}

// mergeTrainItem is one entry of the queue as a snapshot item.
func mergeTrainItem(entry mergetrain.Entry) protocol.MergeTrainItem {
	item := protocol.MergeTrainItem{
		PullRequestNumber: entry.Number,
		HeadSHA:           entry.ExpectedHeadSHA,
		BranchName:        mergeTrainBranchOf(entry),
		Title:             entry.Title,
		WorkID:            entry.WorkID,
		State:             mergeTrainItemState(entry),
		EnqueuedAt:        entry.EnqueuedAt,
		FinishedAt:        entry.CompletedAt,
		MergeCommitSHA:    entry.MergeCommit,
		Attempts:          entry.Attempts,
		ScopeViolations:   entry.ScopeViolations,
	}
	if item.State.IsFailure() {
		item.Reason = strings.TrimSpace(entry.Detail)
		if item.Reason == "" {
			item.Reason = strings.TrimSpace(entry.Reason)
		}
		if item.Reason == "" {
			item.Reason = fmt.Sprintf("pull request #%d left the train", entry.Number)
		}
	}
	if item.State == protocol.MergeTrainStateCanceled && strings.TrimSpace(item.Reason) == "" {
		item.Reason = strings.TrimSpace(entry.Detail)
	}
	return item
}

// mergeTrainBranchOf is the head branch of one entry: the branch the forge
// reported, or the reference the caller named.
func mergeTrainBranchOf(entry mergetrain.Entry) string {
	if branch := strings.TrimSpace(entry.Branch); branch != "" {
		return branch
	}
	return strings.TrimSpace(entry.HeadRef)
}

// mergeTrainItemState maps the state of a queue entry onto the state a snapshot
// names. A pull request the train refused is reported by what refused it, so a
// conflict, a scope violation and red checks stay apart, and the reason a
// forward-only snapshot has no name of its own for travels in the reason text:
// a head that moved is not a red check, and calling it one sends the reader to
// the wrong place. Such an entry is reported the way an entry a caller took back
// is: it is out of the queue and has to be enqueued again.
func mergeTrainItemState(entry mergetrain.Entry) protocol.MergeTrainItemState {
	switch entry.State {
	case mergetrain.StateMerged:
		return protocol.MergeTrainStateMerged
	case mergetrain.StateCancelled:
		return protocol.MergeTrainStateCanceled
	case mergetrain.StateRejected:
		switch entry.Reason {
		case mergetrain.ReasonScopeViolation:
			return protocol.MergeTrainStateScopeViolation
		case mergetrain.ReasonMergeConflict:
			return protocol.MergeTrainStateConflict
		case mergetrain.ReasonChecksFailed:
			return protocol.MergeTrainStateChecksFailed
		default:
			return protocol.MergeTrainStateCanceled
		}
	default:
		return protocol.MergeTrainStateQueued
	}
}

// enqueue puts one pull request of one project on the train and reports the
// entry it landed in.
func (s *mergeTrainService) enqueue(ctx context.Context, in mergeTrainEnqueue) (mergetrain.Entry, error) {
	train, err := s.running(ctx)
	if err != nil {
		return mergetrain.Entry{}, refused(err)
	}
	cfg := train.Config()
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID != "" {
		repo, err := s.repository(ctx)
		if err != nil {
			return mergetrain.Entry{}, refused(err)
		}
		if repo.ProjectID != "" && repo.ProjectID != projectID {
			return mergetrain.Entry{}, refused(fmt.Errorf("the merge train of this computer lands the pull requests of project %s, not of %s", repo.ProjectID, projectID))
		}
	}
	if base := strings.TrimSpace(in.BaseBranch); base != "" && base != cfg.BaseBranch {
		return mergetrain.Entry{}, refused(fmt.Errorf("this merge train lands %s, not %s", cfg.BaseBranch, base))
	}
	head := strings.TrimSpace(in.HeadSHA)
	branch := strings.TrimSpace(in.Branch)
	title := strings.TrimSpace(in.Title)
	if head == "" || branch == "" || title == "" {
		forge, err := s.forgeDriver()
		if err != nil {
			return mergetrain.Entry{}, refused(err)
		}
		pr, err := forge.PullRequest(ctx, cfg.Repo, in.Number)
		if err != nil {
			return mergetrain.Entry{}, refused(fmt.Errorf("pull request #%d could not be read from %s: %w", in.Number, cfg.Repo, err))
		}
		if head == "" {
			head = pr.HeadSHA
		}
		if branch == "" {
			branch = pr.Branch
			if branch == "" {
				branch = pr.HeadRef
			}
		}
		if title == "" {
			title = pr.Title
		}
	}
	if branch == "" {
		return mergetrain.Entry{}, refused(fmt.Errorf("pull request #%d has no head branch; name the branch to enqueue it", in.Number))
	}
	entry, _, err := train.Enqueue(mergetrain.EnqueueRequest{
		Number:          in.Number,
		Repo:            cfg.Repo,
		ExpectedHeadSHA: head,
		HeadRef:         branch,
		Branch:          branch,
		BaseBranch:      cfg.BaseBranch,
		ScopePaths:      in.ScopePaths,
		RequestedBy:     strings.TrimSpace(in.RequestedBy),
		Title:           title,
		WorkID:          strings.TrimSpace(in.WorkID),
	})
	if err != nil {
		return mergetrain.Entry{}, refused(err)
	}
	s.announce(train)
	return entry, nil
}

// cancel withdraws one pull request from the train. A pull request that is not
// waiting is answered as not found: what landed or was refused stays as history.
func (s *mergeTrainService) cancel(ctx context.Context, projectID string, number int, entryID string, reason string) (mergetrain.Entry, error) {
	train, err := s.running(ctx)
	if err != nil {
		return mergetrain.Entry{}, refused(err)
	}
	if projectID = strings.TrimSpace(projectID); projectID != "" {
		repo, err := s.repository(ctx)
		if err != nil {
			return mergetrain.Entry{}, refused(err)
		}
		if repo.ProjectID != "" && repo.ProjectID != projectID {
			return mergetrain.Entry{}, refused(fmt.Errorf("the merge train of this computer lands the pull requests of project %s, not of %s", repo.ProjectID, projectID))
		}
	}
	var (
		entry     mergetrain.Entry
		cancelled bool
	)
	if id := strings.TrimSpace(entryID); id != "" {
		entry, cancelled, err = train.CancelEntryWithReason(id, reason)
	} else {
		entry, cancelled, err = train.CancelWithReason(number, reason)
	}
	if err != nil {
		if errors.Is(err, mergetrain.ErrNotFound) {
			return mergetrain.Entry{}, notFound("%v", err)
		}
		return mergetrain.Entry{}, refused(err)
	}
	if !cancelled {
		return mergetrain.Entry{}, notFound("pull request #%d is not waiting on the merge train", number)
	}
	s.announce(train)
	return entry, nil
}

// forgeDriver is the forge the service looks pull requests up with.
func (s *mergeTrainService) forgeDriver() (mergetrain.ForgeDriver, error) {
	s.mu.Lock()
	forge := s.forge
	s.mu.Unlock()
	if forge != nil {
		return forge, nil
	}
	if _, err := s.running(context.Background()); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.forge == nil {
		return nil, errors.New("this daemon holds no forge driver")
	}
	return s.forge, nil
}

// policyView is the policy of the train with the bounds every field is validated
// against.
func (s *mergeTrainService) policyView() client.PRTrainPolicyView {
	s.mu.Lock()
	policy := s.policy
	s.mu.Unlock()
	return client.PRTrainPolicyView{
		Policy: policy.Normalize(),
		Limits: client.DefaultMergeTrainPolicyLimits(),
	}
}

// setPolicy stores a new batching policy of the train and rebuilds the train
// that runs with it. The queue file is shared, so nothing that waits is lost.
func (s *mergeTrainService) setPolicy(policy protocol.MergeTrainPolicy) error {
	policy = policy.Normalize()
	if err := policy.Validate(); err != nil {
		return invalidParams("policy: %v", err)
	}
	s.policyMu.Lock()
	defer s.policyMu.Unlock()
	s.mu.Lock()
	train := s.train
	previous := s.policy
	s.policy = policy
	s.mu.Unlock()
	if err := writeMergeTrainPolicy(s.d.cfg.DataDir, policy); err != nil {
		s.mu.Lock()
		s.policy = previous
		s.mu.Unlock()
		return internalError(err)
	}
	if train == nil {
		return nil
	}
	// The train reads its configuration when it is opened, so the one that runs
	// with the new policy is opened again over the same queue file.
	return s.restart()
}

// handlePRTrainStatus answers pr.train.status: the queue of the train, the
// policy it runs with and when it last changed. A paired device reads it too.
func (d *Daemon) handlePRTrainStatus(ctx context.Context, params json.RawMessage) (any, error) {
	var p client.PRTrainStatusParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	p = p.Normalize()
	train, err := d.mergeTrain.running(ctx)
	if err != nil {
		return nil, refused(err)
	}
	if err := mergeTrainIs(train, p.TrainID, p.BaseBranch); err != nil {
		return nil, err
	}
	snapshot, err := d.mergeTrain.snapshotOf(train)
	if err != nil {
		return nil, internalError(err)
	}
	return snapshot, nil
}

// handlePRTrainEnqueue answers pr.train.enqueue: one or more pull requests the
// person at this computer asks the train to land.
func (d *Daemon) handlePRTrainEnqueue(ctx context.Context, params json.RawMessage) (any, error) {
	var req client.PRTrainEnqueueRequest
	if err := decodeParams(params, &req); err != nil {
		return nil, err
	}
	req = req.Normalize()
	if err := req.Validate(); err != nil {
		return nil, invalidParams("%v", err)
	}
	if len(req.PullRequests) == 0 {
		return nil, invalidParams("pullRequests: at least one pull request is required")
	}
	// The train a caller names has to be the train of this computer: a pull
	// request enqueued on the wrong one would land where nobody asked.
	train, err := d.mergeTrain.running(ctx)
	if err != nil {
		return nil, refused(err)
	}
	if err := mergeTrainIs(train, req.TrainID, req.BaseBranch); err != nil {
		return nil, err
	}
	if req.Policy != nil {
		if err := d.mergeTrain.setPolicy(*req.Policy); err != nil {
			return nil, err
		}
		train, err = d.mergeTrain.running(ctx)
		if err != nil {
			return nil, refused(err)
		}
	}
	for _, item := range req.PullRequests {
		if _, err := d.mergeTrain.enqueue(ctx, mergeTrainEnqueue{
			Number:      item.PullRequestNumber,
			HeadSHA:     item.HeadSHA,
			Branch:      item.BranchName,
			Title:       item.Title,
			WorkID:      item.WorkID,
			ScopePaths:  item.ScopePaths,
			BaseBranch:  req.BaseBranch,
			RequestedBy: "local",
		}); err != nil {
			return nil, err
		}
	}
	snapshot, err := d.mergeTrain.snapshotOf(train)
	if err != nil {
		return nil, internalError(err)
	}
	return snapshot, nil
}

// mergeTrainIs refuses a call that names a train or a base branch this computer
// does not run.
func mergeTrainIs(train *mergetrain.Train, trainID, baseBranch string) error {
	cfg := train.Config()
	if trainID != "" && trainID != mergeTrainID(cfg.Repo, cfg.BaseBranch) {
		return notFound("this computer runs no merge train %q", trainID)
	}
	if baseBranch != "" && baseBranch != cfg.BaseBranch {
		return notFound("this computer runs no merge train that lands %s", baseBranch)
	}
	return nil
}

// handlePRTrainCancel answers pr.train.cancel: one pull request the person at
// this computer takes back out of the queue.
func (d *Daemon) handlePRTrainCancel(ctx context.Context, params json.RawMessage) (any, error) {
	var req client.PRTrainCancelRequest
	if err := decodeParams(params, &req); err != nil {
		return nil, err
	}
	req = req.Normalize()
	if err := req.Validate(); err != nil {
		return nil, invalidParams("%v", err)
	}
	train, err := d.mergeTrain.running(ctx)
	if err != nil {
		return nil, refused(err)
	}
	if err := mergeTrainIs(train, req.TrainID, req.BaseBranch); err != nil {
		return nil, err
	}
	if _, err := d.mergeTrain.cancel(ctx, "", req.PullRequestNumber, "", req.Reason); err != nil {
		return nil, err
	}
	snapshot, err := d.mergeTrain.snapshotOf(train)
	if err != nil {
		return nil, internalError(err)
	}
	return snapshot, nil
}

// handlePRTrainPolicyGet answers pr.train.policy.get: the policy the train runs
// with and the bounds every field is validated against. A paired device reads it
// too.
func (d *Daemon) handlePRTrainPolicyGet(_ context.Context, _ json.RawMessage) (any, error) {
	return d.mergeTrain.policyView(), nil
}

// handlePRTrainPolicySet answers pr.train.policy.set: the policy itself is the
// parameter payload, and the answer is the policy as the daemon stores it.
func (d *Daemon) handlePRTrainPolicySet(_ context.Context, params json.RawMessage) (any, error) {
	policy := protocol.DefaultMergeTrainPolicy()
	if err := decodeParams(params, &policy); err != nil {
		return nil, err
	}
	if err := d.mergeTrain.setPolicy(policy); err != nil {
		return nil, err
	}
	return d.mergeTrain.policyView(), nil
}

// mergeTrainBackend serves the broker-owned merge train tools from this daemon.
// The broker owns the identity and the authorization of every call; this backend
// only lands what the broker resolved on the one train of this computer.
type mergeTrainBackend struct{ d *Daemon }

// EnqueuePR implements capbroker.MergeTrainBackend.
func (b mergeTrainBackend) EnqueuePR(ctx context.Context, req capbroker.MergeTrainRequest) (capbroker.MergeTrainEntry, error) {
	entry, err := b.d.mergeTrain.enqueue(ctx, mergeTrainEnqueue{
		ProjectID:   req.ProjectID,
		Number:      req.PRNumber,
		HeadSHA:     req.ExpectedHeadSHA,
		WorkID:      req.WorkID,
		ScopePaths:  req.ScopePaths,
		Title:       req.Title,
		RequestedBy: req.RequestedBy,
	})
	if err != nil {
		return capbroker.MergeTrainEntry{}, err
	}
	return mergeTrainBrokerEntry(entry, req.ProjectID), nil
}

// TrainStatus implements capbroker.MergeTrainBackend.
func (b mergeTrainBackend) TrainStatus(ctx context.Context, projectID string) (capbroker.MergeTrainStatus, error) {
	train, err := b.d.mergeTrain.running(ctx)
	if err != nil {
		return capbroker.MergeTrainStatus{}, err
	}
	status := train.Status()
	all := make([]mergetrain.Entry, 0, len(status.Queued)+len(status.Merged)+len(status.Rejected)+len(status.Cancelled))
	all = append(all, status.Queued...)
	all = append(all, status.Merged...)
	all = append(all, status.Rejected...)
	all = append(all, status.Cancelled...)
	sort.SliceStable(all, func(i, j int) bool {
		return all[i].EnqueuedAt.Before(all[j].EnqueuedAt)
	})
	entries := make([]capbroker.MergeTrainEntry, 0, len(all))
	for _, entry := range all {
		entries = append(entries, mergeTrainBrokerEntry(entry, projectID))
	}
	return capbroker.MergeTrainStatus{ProjectID: projectID, Entries: entries, Total: len(entries)}, nil
}

// CancelPR implements capbroker.MergeTrainBackend.
func (b mergeTrainBackend) CancelPR(ctx context.Context, req capbroker.MergeTrainCancelRequest) (capbroker.MergeTrainEntry, error) {
	// The broker names no reason: the Lead tool that reaches this has no field
	// for one, so the entry keeps the wording the train gives a cancel.
	entry, err := b.d.mergeTrain.cancel(ctx, req.ProjectID, req.PRNumber, req.EntryID, "")
	if err != nil {
		return capbroker.MergeTrainEntry{}, err
	}
	return mergeTrainBrokerEntry(entry, req.ProjectID), nil
}

// mergeTrainBrokerEntry is one entry of the queue as the broker reports it.
func mergeTrainBrokerEntry(entry mergetrain.Entry, projectID string) capbroker.MergeTrainEntry {
	// The broker reads the state of the entry itself rather than the state a
	// snapshot names, so a pull request the train refused is reported as failed
	// whatever refused it.
	status := capbroker.MergeTrainEntryQueued
	switch entry.State {
	case mergetrain.StateMerged:
		status = capbroker.MergeTrainEntryMerged
	case mergetrain.StateCancelled:
		status = capbroker.MergeTrainEntryCancelled
	case mergetrain.StateRejected:
		status = capbroker.MergeTrainEntryFailed
	}
	out := capbroker.MergeTrainEntry{
		EntryID:         entry.EntryID,
		ProjectID:       projectID,
		PRNumber:        entry.Number,
		ExpectedHeadSHA: entry.ExpectedHeadSHA,
		WorkID:          entry.WorkID,
		ScopePaths:      entry.ScopePaths,
		Title:           entry.Title,
		RequestedBy:     entry.RequestedBy,
		Status:          status,
		MergeCommitSHA:  entry.MergeCommit,
	}
	if strings.TrimSpace(entry.Detail) != "" {
		out.Result = entry.Detail
	} else {
		out.Result = entry.Reason
	}
	return out
}

// releaseMergedWorktrees gives back the clean working copies of the tasks whose
// pull requests the train just merged. A copy that holds work nobody judged -
// uncommitted changes, untracked or ignored files, a commit the forge does not
// hold - stays where it is, and so does a copy an agent or a terminal works in.
func (d *Daemon) releaseMergedWorktrees(ctx context.Context, entries []mergetrain.Entry) {
	if d.sessions == nil {
		return
	}
	busy := map[string]bool{}
	if d.agents != nil {
		busy = d.agents.Busy()
	}
	for _, entry := range entries {
		branch := mergeTrainBranchOf(entry)
		if branch == "" {
			continue
		}
		for _, child := range d.sessions.HandedOut() {
			if ctx.Err() != nil {
				return
			}
			if child.ParentID == "" || busy[child.ID] || d.sessionHasTerminals(child.ID) {
				continue
			}
			record, ok := d.sessions.Find(child.ID)
			if !ok || record.Session.ParentID == "" {
				continue
			}
			owner, stored := record.workingCopy()
			// Only the copy a session owns itself: a shared one belongs to another
			// conversation, which would be left without it.
			if stored == nil || owner != record.Session.ID || stored.Branch != branch {
				continue
			}
			if err := d.checkSessionWorktreePath(record.Session.ID, stored); err != nil {
				continue
			}
			verdict, err := d.assessCopy(ctx, record.Session.ID, stored)
			if err != nil || verdict.Gone || !verdict.Removable || verdict.Ignored {
				continue
			}
			// Release any idle live agent process still holding the worktree as its
			// working directory before removing the folder (especially important on
			// Windows and to prevent future tool calls from running in a deleted cwd).
			if d.agents != nil {
				closeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = d.agents.CloseSession(closeCtx, record.Session.ID)
				cancel()
				d.agents.ForgetSession(record.Session.ID)
			}
			removed, err := sessionworktree.Remove(ctx, d.worktreeGit, copyOf(stored), sessionworktree.BranchRemoval{
				Name: stored.Branch,
				At:   verdict.BranchCommit,
			})
			if err != nil {
				d.logger.Error("the working copy of a merged task was not taken back",
					"session", record.Session.ID, daemonlog.ErrorKey, err)
				continue
			}
			if err := d.sessions.update(record.Session.ID, func(rec *sessionRecord) {
				rec.Session.Worktree = nil
				rec.Shared = nil
				rec.Session.UpdatedAt = time.Now().UTC()
			}); err != nil {
				d.logger.Error("failed to clear released worktree on session record",
					"session", record.Session.ID, daemonlog.ErrorKey, err)
			}
			d.logger.Info("the working copy of a merged task was taken back",
				"session", record.Session.ID, "branch", removed.Branch, "pullRequest", entry.Number)
			d.publish(eventSessionWorktreeReleased, sessionWorktreeReleased{
				SessionID:   record.Session.ID,
				Branch:      removed.Branch,
				PullRequest: entry.Number,
				Reason:      "the pull request of this task landed on the merge train",
			})
		}
	}
}

// sessionWorktreeReleased is the payload of the event that tells every shell the
// clean working copy of a task was given back. It names no folder: a paired
// device reads the same event.
type sessionWorktreeReleased struct {
	SessionID   string `json:"sessionId"`
	Branch      string `json:"branch,omitempty"`
	PullRequest int    `json:"pullRequestNumber,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// readMergeTrainPolicy reads the policy the last boot stored. A file that is not
// there is not an error: the daemon then runs with the default policy.
func readMergeTrainPolicy(dataDir string) (protocol.MergeTrainPolicy, error) {
	raw, err := os.ReadFile(filepath.Join(dataDir, mergeTrainPolicyFileName))
	if err != nil {
		return protocol.MergeTrainPolicy{}, err
	}
	var policy protocol.MergeTrainPolicy
	if err := json.Unmarshal(raw, &policy); err != nil {
		return protocol.MergeTrainPolicy{}, err
	}
	policy = policy.Normalize()
	if err := policy.Validate(); err != nil {
		return protocol.MergeTrainPolicy{}, err
	}
	return policy, nil
}

// writeMergeTrainPolicy stores the policy of the train in the data directory.
func writeMergeTrainPolicy(dataDir string, policy protocol.MergeTrainPolicy) error {
	raw, err := json.MarshalIndent(policy.Normalize(), "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dataDir, mergeTrainPolicyFileName)
	tmpFile, err := os.CreateTemp(dataDir, mergeTrainPolicyFileName+".*.tmp")
	if err != nil {
		return err
	}
	tmp := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if _, err := tmpFile.Write(append(raw, '\n')); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
