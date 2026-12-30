package mergetrain

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// greenChecks is the check set every well behaved pull request carries.
func greenChecks() []Check {
	return []Check{
		{Name: "build", Status: "completed", Conclusion: "success"},
		{Name: "test", Status: "completed", Conclusion: "success"},
	}
}

func newTestTrain(t *testing.T, h *repoHarness, forge ForgeDriver, git GitDriver, mutate func(*Config)) *Train {
	t.Helper()
	cfg := Config{
		DataDir:        h.data,
		RepoDir:        h.work,
		Repo:           "honeycomb/test",
		Remote:         "origin",
		BaseBranch:     "main",
		RequiredChecks: []string{"build", "test"},
		MaxBatchSize:   8,
		PollInterval:   10 * time.Millisecond,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	train, err := New(cfg, forge, git)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return train
}

func mergedNumbers(report StepReport) []int {
	out := make([]int, 0, len(report.Merged))
	for _, merged := range report.Merged {
		out = append(out, merged.Number)
	}
	sort.Ints(out)
	return out
}

func rejectedReasons(report StepReport) map[int]string {
	out := make(map[int]string, len(report.Rejected))
	for _, rejected := range report.Rejected {
		out[rejected.Number] = rejected.Reason
	}
	return out
}

func sameInts(got, want []int) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestMergeTrainLandsDisjointBatchAndEvictsTheBadOnes is the case the train
// exists for: two lead agents push eight pull requests at once, every one of
// them behind main. Six of them touch disjoint files, one of them conflicts with
// work that already landed on main, and one of them touches a file outside the
// scope it declared.
//
// One round of the train has to land the six, evict exactly the two that cannot
// land, and leave the base branch with a single update instead of six.
func TestMergeTrainLandsDisjointBatchAndEvictsTheBadOnes(t *testing.T) {
	h := newRepoHarness(t)
	git := NewGitCLIDriver().WithEnv(h.env)
	forge := newFakeForge(h, git)
	train := newTestTrain(t, h, forge, git, nil)

	initial := h.mainTip()

	type scenario struct {
		number int
		agent  string
		branch string
		files  map[string]string
		scope  []string
	}
	scenarios := make([]scenario, 0, 8)
	for i := 1; i <= 6; i++ {
		number := 100 + i
		file := fmt.Sprintf("files/p%d.txt", i)
		agent := "lead-a"
		if i%2 == 0 {
			agent = "lead-b"
		}
		scenarios = append(scenarios, scenario{
			number: number,
			agent:  agent,
			branch: fmt.Sprintf("pr-%d", number),
			files:  map[string]string{file: fmt.Sprintf("feature %d\n", i)},
			scope:  []string{file},
		})
	}
	// The conflicting pull request edits the same lines main has moved on since
	// it branched.
	scenarios = append(scenarios, scenario{
		number: 107,
		agent:  "lead-a",
		branch: "pr-107",
		files:  map[string]string{"docs/notes.txt": "alpha\nbeta-pr\ngamma\n"},
		scope:  []string{"docs/notes.txt"},
	})
	// The out of scope pull request only declared files/p7/.
	scenarios = append(scenarios, scenario{
		number: 108,
		agent:  "lead-b",
		branch: "pr-108",
		files:  map[string]string{"other/out.txt": "out of scope\n"},
		scope:  []string{"files/p7/**"},
	})

	for _, s := range scenarios {
		head := h.branchFrom(initial, s.branch, s.files, fmt.Sprintf("pull request %d", s.number))
		changed := make([]string, 0, len(s.files))
		for path := range s.files {
			changed = append(changed, path)
		}
		sort.Strings(changed)
		forge.add(&fakePR{
			number:    s.number,
			headSHA:   head,
			branch:    s.branch,
			title:     fmt.Sprintf("pull request %d", s.number),
			author:    s.agent,
			mergeable: s.number != 107,
			checks:    greenChecks(),
			files:     changed,
		})
	}
	// Main moves on while the pull requests are open, which is what makes the
	// conflicting pull request a real conflict rather than a guess.
	h.advanceMain(map[string]string{"docs/notes.txt": "alpha\nbeta-main\ngamma\n"}, "main work")

	// Both agents enqueue at the same time, interleaved, which is exactly the
	// race the train has to serialise.
	for index, s := range scenarios {
		agent := s.agent
		if index%2 == 1 {
			agent = "lead-b"
		}
		entry, created, err := train.Enqueue(EnqueueRequest{
			Number:          s.number,
			ExpectedHeadSHA: headOf(t, h, s.branch),
			ScopePaths:      s.scope,
			RequestedBy:     agent,
			Title:           fmt.Sprintf("pull request %d", s.number),
		})
		if err != nil {
			t.Fatalf("Enqueue(#%d): %v", s.number, err)
		}
		if !created {
			t.Fatalf("Enqueue(#%d) created = false, want a new entry", s.number)
		}
		if entry.State != StateQueued {
			t.Fatalf("Enqueue(#%d) state = %q, want %q", s.number, entry.State, StateQueued)
		}
	}

	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}

	if !report.FastPath {
		t.Errorf("report.FastPath = false, want the head of the queue to land on the fast path")
	}
	if report.BatchID == "" {
		t.Errorf("report.BatchID is empty, want the disjoint batch to be identified")
	}
	if report.PushError != "" {
		t.Errorf("report.PushError = %q, want none", report.PushError)
	}
	if got, want := mergedNumbers(report), []int{101, 102, 103, 104, 105, 106}; !sameInts(got, want) {
		t.Errorf("merged = %v, want %v", got, want)
	}
	if got := len(report.Merged); got != 6 {
		t.Errorf("merged %d pull requests, want 6", got)
	}
	reasons := rejectedReasons(report)
	if len(reasons) != 2 {
		t.Fatalf("rejected %v, want exactly two pull requests", report.Rejected)
	}
	if reasons[107] != ReasonMergeConflict {
		t.Errorf("pull request #107 rejected with %q, want %q", reasons[107], ReasonMergeConflict)
	}
	if reasons[108] != ReasonScopeViolation {
		t.Errorf("pull request #108 rejected with %q, want %q", reasons[108], ReasonScopeViolation)
	}

	// Every landed pull request is on origin/main, and main's own work survived.
	for i := 1; i <= 6; i++ {
		path := fmt.Sprintf("files/p%d.txt", i)
		content, ok := h.fileOnMain(path)
		if !ok {
			t.Errorf("%s is not on origin/main after the batch landed", path)
			continue
		}
		if want := fmt.Sprintf("feature %d\n", i); content != want {
			t.Errorf("%s on origin/main = %q, want %q", path, content, want)
		}
	}
	notes, ok := h.fileOnMain("docs/notes.txt")
	if !ok {
		t.Fatal("docs/notes.txt is missing from origin/main")
	}
	if want := "alpha\nbeta-main\ngamma\n"; notes != want {
		t.Errorf("docs/notes.txt on origin/main = %q, want main's own version %q", notes, want)
	}
	if _, ok := h.fileOnMain("other/out.txt"); ok {
		t.Error("other/out.txt reached origin/main, want the out of scope pull request evicted")
	}

	// The whole batch landed as one update of the base branch: on the first
	// parent chain there is the initial commit, the work that was already on
	// main, one fast path merge, and one merge per batched pull request. Six
	// pull requests landing means six merge commits, not six pushes.
	if count := h.git(h.origin, "rev-list", "--first-parent", "--count", "refs/heads/main"); count != "8" {
		t.Errorf("origin/main has %s commits on its first parent chain, want 8", count)
	}

	// Branches of landed pull requests are cleaned up; the evicted ones are left
	// alone so their authors can fix them.
	for i := 1; i <= 6; i++ {
		branch := fmt.Sprintf("pr-%d", 100+i)
		if h.hasRemoteBranch(branch) {
			t.Errorf("branch %s is still on origin, want it cleaned up after the merge", branch)
		}
	}
	for _, branch := range []string{"pr-107", "pr-108"} {
		if !h.hasRemoteBranch(branch) {
			t.Errorf("branch %s was deleted, want it kept for the author", branch)
		}
	}

	// The integration worktree is gone, so the next round starts clean.
	if worktrees := h.git(h.work, "worktree", "list", "--porcelain"); strings.Count(worktrees, "worktree ") != 1 {
		t.Errorf("worktrees left behind:\n%s", worktrees)
	}

	// A second round has nothing left to do: the queue was drained in one go.
	settled := h.mainTip()
	again, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("second StepOnce: %v", err)
	}
	if len(again.Merged) != 0 || len(again.Rejected) != 0 || again.BatchID != "" {
		t.Errorf("second round = %+v, want an idle round", again)
	}
	if tip := h.mainTip(); tip != settled {
		t.Errorf("origin/main moved from %s to %s during an idle round", shortSHA(settled), shortSHA(tip))
	}

	status := train.Status()
	if status.Counts.Queued != 0 || status.Counts.Merged != 6 || status.Counts.Rejected != 2 {
		t.Errorf("status counts = %+v, want 0 queued, 6 merged, 2 rejected", status.Counts)
	}
	if status.LastStep == nil {
		t.Error("status.LastStep is nil, want the last step report kept in the queue file")
	}
	for _, entry := range status.Merged {
		if entry.MergeCommit == "" {
			t.Errorf("merged entry #%d has no merge commit", entry.Number)
		}
		if entry.Via == "" {
			t.Errorf("merged entry #%d has no via", entry.Number)
		}
	}
}

// headOf reads the head of a branch on origin.
func headOf(t *testing.T, h *repoHarness, branch string) string {
	t.Helper()
	return h.git(h.origin, "rev-parse", "refs/heads/"+branch)
}

// TestFastPathLandsTheHeadWithoutABatch covers stage one on its own: a head that
// is green and merges cleanly lands straight on the forge, with no integration
// worktree and no re-run.
func TestFastPathLandsTheHeadWithoutABatch(t *testing.T) {
	h := newRepoHarness(t)
	git := NewGitCLIDriver().WithEnv(h.env)
	forge := newFakeForge(h, git)
	train := newTestTrain(t, h, forge, git, nil)

	head := h.branchFrom(h.mainTip(), "pr-201", map[string]string{"files/one.txt": "one\n"}, "pull request 201")
	forge.add(&fakePR{
		number:    201,
		headSHA:   head,
		branch:    "pr-201",
		title:     "pull request 201",
		mergeable: true,
		checks:    greenChecks(),
		files:     []string{"files/one.txt"},
	})
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 201, ExpectedHeadSHA: head, ScopePaths: []string{"files/one.txt"}}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if !report.FastPath {
		t.Error("report.FastPath = false, want the fast path to land the head")
	}
	if report.BatchID != "" || report.BatchSize != 0 {
		t.Errorf("report.BatchID = %q, BatchSize = %d, want no batch on the fast path", report.BatchID, report.BatchSize)
	}
	if got, want := mergedNumbers(report), []int{201}; !sameInts(got, want) {
		t.Errorf("merged = %v, want %v", got, want)
	}
	if forge.mergeCount() != 1 {
		t.Errorf("the forge was asked to merge %d times, want exactly 1", forge.mergeCount())
	}
	if _, ok := h.fileOnMain("files/one.txt"); !ok {
		t.Error("files/one.txt is not on origin/main, want the fast path to have landed it")
	}
	if h.hasRemoteBranch("pr-201") {
		t.Error("branch pr-201 is still on origin, want it cleaned up after the fast path merge")
	}
	status := train.Status()
	if len(status.Merged) != 1 || status.Merged[0].Via != ViaFastPath {
		t.Errorf("status.Merged = %+v, want one entry merged via %s", status.Merged, ViaFastPath)
	}
}

// TestARedCheckEvictsOnlyThatPullRequest covers stage three for checks: the
// pull request that went red is dropped on its own, and the one behind it still
// lands in the same round.
func TestARedCheckEvictsOnlyThatPullRequest(t *testing.T) {
	h := newRepoHarness(t)
	git := NewGitCLIDriver().WithEnv(h.env)
	forge := newFakeForge(h, git)
	train := newTestTrain(t, h, forge, git, nil)

	initial := h.mainTip()
	redHead := h.branchFrom(initial, "pr-301", map[string]string{"files/red.txt": "red\n"}, "pull request 301")
	greenHead := h.branchFrom(initial, "pr-302", map[string]string{"files/green.txt": "green\n"}, "pull request 302")
	forge.add(&fakePR{
		number:    301,
		headSHA:   redHead,
		branch:    "pr-301",
		mergeable: true,
		checks: []Check{
			{Name: "build", Status: "completed", Conclusion: "success"},
			{Name: "test", Status: "completed", Conclusion: "failure"},
		},
		files: []string{"files/red.txt"},
	})
	forge.add(&fakePR{
		number:    302,
		headSHA:   greenHead,
		branch:    "pr-302",
		mergeable: true,
		checks:    greenChecks(),
		files:     []string{"files/green.txt"},
	})
	for _, req := range []EnqueueRequest{
		{Number: 301, ExpectedHeadSHA: redHead},
		{Number: 302, ExpectedHeadSHA: greenHead},
	} {
		if _, _, err := train.Enqueue(req); err != nil {
			t.Fatalf("Enqueue(#%d): %v", req.Number, err)
		}
	}

	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if got, want := mergedNumbers(report), []int{302}; !sameInts(got, want) {
		t.Errorf("merged = %v, want %v", got, want)
	}
	reasons := rejectedReasons(report)
	if len(reasons) != 1 || reasons[301] != ReasonChecksFailed {
		t.Errorf("rejected = %v, want pull request #301 rejected with %q", report.Rejected, ReasonChecksFailed)
	}
	if _, ok := h.fileOnMain("files/green.txt"); !ok {
		t.Error("files/green.txt is not on origin/main, want the green pull request to land")
	}
	if _, ok := h.fileOnMain("files/red.txt"); ok {
		t.Error("files/red.txt reached origin/main, want the red pull request kept out")
	}
}

// TestPendingChecksKeepThePullRequestQueued makes sure the train does not punish
// a pull request whose checks are still running.
func TestPendingChecksKeepThePullRequestQueued(t *testing.T) {
	h := newRepoHarness(t)
	git := NewGitCLIDriver().WithEnv(h.env)
	forge := newFakeForge(h, git)
	train := newTestTrain(t, h, forge, git, nil)

	head := h.branchFrom(h.mainTip(), "pr-401", map[string]string{"files/wip.txt": "wip\n"}, "pull request 401")
	forge.add(&fakePR{
		number:    401,
		headSHA:   head,
		branch:    "pr-401",
		mergeable: true,
		checks: []Check{
			{Name: "build", Status: "completed", Conclusion: "success"},
			{Name: "test", Status: "in_progress", Conclusion: ""},
		},
		files: []string{"files/wip.txt"},
	})
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 401, ExpectedHeadSHA: head}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if len(report.Merged) != 0 || len(report.Rejected) != 0 {
		t.Errorf("report = %+v, want nothing merged and nothing rejected while checks run", report)
	}
	status := train.Status()
	if status.Counts.Queued != 1 {
		t.Fatalf("queued = %d, want the pull request to keep its place", status.Counts.Queued)
	}
	if status.Counts.Rejected != 0 {
		t.Errorf("rejected = %d, want the pending pull request left alone", status.Counts.Rejected)
	}

	// Once the check reports, the same entry lands without being enqueued again.
	forge.setChecks(401, greenChecks())
	report, err = train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if got, want := mergedNumbers(report), []int{401}; !sameInts(got, want) {
		t.Errorf("merged = %v, want %v", got, want)
	}
}

// TestQueueSurvivesARestart covers the persistence contract: the queue is in
// <DataDir>/mergetrain.json with owner-only permissions, and a daemon that
// restarts picks up exactly the queue it left.
func TestQueueSurvivesARestart(t *testing.T) {
	h := newRepoHarness(t)
	git := NewGitCLIDriver().WithEnv(h.env)
	forge := newFakeForge(h, git)
	train := newTestTrain(t, h, forge, git, nil)

	initial := h.mainTip()
	heads := make(map[int]string, 3)
	for i := 1; i <= 3; i++ {
		number := 500 + i
		branch := fmt.Sprintf("pr-%d", number)
		file := fmt.Sprintf("files/r%d.txt", i)
		head := h.branchFrom(initial, branch, map[string]string{file: "restart\n"}, branch)
		heads[number] = head
		forge.add(&fakePR{
			number:    number,
			headSHA:   head,
			branch:    branch,
			mergeable: true,
			checks:    greenChecks(),
			files:     []string{file},
		})
		if _, _, err := train.Enqueue(EnqueueRequest{Number: number, ExpectedHeadSHA: head, RequestedBy: "lead-a"}); err != nil {
			t.Fatalf("Enqueue(#%d): %v", number, err)
		}
	}

	// The daemon restarts: a brand new train on the same data directory.
	restarted := newTestTrain(t, h, forge, git, nil)
	status := restarted.Status()
	if status.Counts.Queued != 3 {
		t.Fatalf("queued after restart = %d, want 3", status.Counts.Queued)
	}
	for _, entry := range status.Queued {
		if entry.ExpectedHeadSHA != heads[entry.Number] {
			t.Errorf("entry #%d came back with head %s, want %s", entry.Number, entry.ExpectedHeadSHA, heads[entry.Number])
		}
		if entry.RequestedBy != "lead-a" {
			t.Errorf("entry #%d came back with requestedBy %q, want lead-a", entry.Number, entry.RequestedBy)
		}
	}

	// The queue file is owner-only.
	info, err := os.Stat(filepath.Join(h.data, queueFileName))
	if err != nil {
		t.Fatalf("stat queue file: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("queue file mode = %o, want 600", perm)
		}
	}

	// And the restarted train drains the queue it recovered.
	report, err := restarted.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if got, want := mergedNumbers(report), []int{501, 502, 503}; !sameInts(got, want) {
		t.Errorf("merged = %v, want %v", got, want)
	}
	if counts := restarted.Status().Counts; counts.Queued != 0 || counts.Merged != 3 {
		t.Errorf("counts = %+v, want 0 queued and 3 merged", counts)
	}
}

// TestEnqueueIsIdempotentOnThePullRequestNumber covers the guard against a
// worker enqueueing the same pull request twice.
func TestEnqueueIsIdempotentOnThePullRequestNumber(t *testing.T) {
	h := newRepoHarness(t)
	git := NewGitCLIDriver().WithEnv(h.env)
	forge := newFakeForge(h, git)
	train := newTestTrain(t, h, forge, git, nil)

	initial := h.mainTip()
	first := h.branchFrom(initial, "pr-601", map[string]string{"files/idem.txt": "one\n"}, "pull request 601")

	entry, created, err := train.Enqueue(EnqueueRequest{Number: 601, ExpectedHeadSHA: first})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if !created {
		t.Fatal("the first Enqueue created = false, want a new entry")
	}
	again, created, err := train.Enqueue(EnqueueRequest{Number: 601, ExpectedHeadSHA: first})
	if err != nil {
		t.Fatalf("Enqueue again: %v", err)
	}
	if created {
		t.Error("the second Enqueue created a second entry, want the same one back")
	}
	if again.Seq != entry.Seq {
		t.Errorf("second Enqueue returned seq %d, want %d", again.Seq, entry.Seq)
	}
	if status := train.Status(); status.Counts.Queued != 1 {
		t.Fatalf("queued = %d, want exactly 1", status.Counts.Queued)
	}

	// A new head for a queued pull request supersedes the old one in place.
	second := h.branchFrom(first, "pr-601", map[string]string{"files/idem.txt": "two\n"}, "pull request 601 again")
	updated, created, err := train.Enqueue(EnqueueRequest{Number: 601, ExpectedHeadSHA: second})
	if err != nil {
		t.Fatalf("Enqueue the new head: %v", err)
	}
	if created {
		t.Error("the new head of a queued pull request created a second entry, want it superseded in place")
	}
	if updated.Seq != entry.Seq {
		t.Errorf("superseded entry seq = %d, want it to keep %d", updated.Seq, entry.Seq)
	}
	if updated.ExpectedHeadSHA != second {
		t.Errorf("superseded entry head = %s, want %s", updated.ExpectedHeadSHA, second)
	}
	if status := train.Status(); status.Counts.Queued != 1 {
		t.Fatalf("queued = %d, want exactly 1 after the head moved", status.Counts.Queued)
	}

	// Once an entry left the queue, the same head never produces a second one,
	// but a new head does.
	if _, cancelled, err := train.Cancel(601); err != nil || !cancelled {
		t.Fatalf("Cancel = %v, %v; want the entry cancelled", cancelled, err)
	}
	if _, created, err := train.Enqueue(EnqueueRequest{Number: 601, ExpectedHeadSHA: second}); err != nil || created {
		t.Errorf("re-enqueueing a cancelled entry at the same head created = %v, %v; want false, nil", created, err)
	}
	third := h.branchFrom(second, "pr-601", map[string]string{"files/idem.txt": "three\n"}, "pull request 601 third")
	if _, created, err := train.Enqueue(EnqueueRequest{Number: 601, ExpectedHeadSHA: third}); err != nil || !created {
		t.Errorf("enqueueing a new head after the entry left the queue created = %v, %v; want true, nil", created, err)
	}
}

// TestEnqueueRefusesAPullRequestWithoutAnExpectedHead is the hard rule: the
// train never lands a head it cannot verify.
func TestEnqueueRefusesAPullRequestWithoutAnExpectedHead(t *testing.T) {
	h := newRepoHarness(t)
	git := NewGitCLIDriver().WithEnv(h.env)
	forge := newFakeForge(h, git)
	train := newTestTrain(t, h, forge, git, nil)

	cases := []struct {
		name string
		req  EnqueueRequest
	}{
		{"no head", EnqueueRequest{Number: 1}},
		{"not a sha", EnqueueRequest{Number: 1, ExpectedHeadSHA: "main"}},
		{"too short", EnqueueRequest{Number: 1, ExpectedHeadSHA: "abc12"}},
		{"no number", EnqueueRequest{ExpectedHeadSHA: "0123456789abcdef0123456789abcdef01234567"}},
		{"another repository", EnqueueRequest{Number: 1, Repo: "someone/else", ExpectedHeadSHA: "0123456789abcdef0123456789abcdef01234567"}},
		{"another base", EnqueueRequest{Number: 1, BaseBranch: "release", ExpectedHeadSHA: "0123456789abcdef0123456789abcdef01234567"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := train.Enqueue(tc.req); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("Enqueue = %v, want an ErrInvalidRequest", err)
			}
		})
	}
	if status := train.Status(); status.Counts.Queued != 0 {
		t.Errorf("queued = %d, want nothing enqueued by a refused request", status.Counts.Queued)
	}
}

// TestCancelTakesAPullRequestOutOfTheQueue covers the caller taking a pull
// request back before it lands.
func TestCancelTakesAPullRequestOutOfTheQueue(t *testing.T) {
	h := newRepoHarness(t)
	git := NewGitCLIDriver().WithEnv(h.env)
	forge := newFakeForge(h, git)
	train := newTestTrain(t, h, forge, git, nil)

	head := h.branchFrom(h.mainTip(), "pr-701", map[string]string{"files/cancel.txt": "cancel\n"}, "pull request 701")
	forge.add(&fakePR{number: 701, headSHA: head, branch: "pr-701", mergeable: true, checks: greenChecks(), files: []string{"files/cancel.txt"}})
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 701, ExpectedHeadSHA: head}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	entry, cancelled, err := train.Cancel(701)
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if !cancelled {
		t.Fatal("Cancel reported false, want the entry cancelled")
	}
	if entry.State != StateCancelled || entry.Reason != ReasonCancelled {
		t.Errorf("cancelled entry = %q/%q, want %q/%q", entry.State, entry.Reason, StateCancelled, ReasonCancelled)
	}
	if _, again, err := train.Cancel(701); err != nil || again {
		t.Errorf("cancelling twice = %v, %v; want false, nil", again, err)
	}
	if _, _, err := train.Cancel(9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("cancelling an unknown pull request = %v, want ErrNotFound", err)
	}

	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if len(report.Merged) != 0 || len(report.Rejected) != 0 {
		t.Errorf("report = %+v, want the cancelled pull request left alone", report)
	}
	if _, ok := h.fileOnMain("files/cancel.txt"); ok {
		t.Error("files/cancel.txt reached origin/main, want the cancelled pull request kept out")
	}
}

// TestRunDrainsTheQueueInTheBackground covers the daemon loop: the train lands
// what is queued without anyone calling StepOnce.
func TestRunDrainsTheQueueInTheBackground(t *testing.T) {
	h := newRepoHarness(t)
	git := NewGitCLIDriver().WithEnv(h.env)
	forge := newFakeForge(h, git)
	train := newTestTrain(t, h, forge, git, func(cfg *Config) { cfg.PollInterval = 5 * time.Millisecond })

	initial := h.mainTip()
	for i := 1; i <= 3; i++ {
		number := 800 + i
		branch := fmt.Sprintf("pr-%d", number)
		file := fmt.Sprintf("files/loop%d.txt", i)
		head := h.branchFrom(initial, branch, map[string]string{file: "loop\n"}, branch)
		forge.add(&fakePR{number: number, headSHA: head, branch: branch, mergeable: true, checks: greenChecks(), files: []string{file}})
		if _, _, err := train.Enqueue(EnqueueRequest{Number: number, ExpectedHeadSHA: head}); err != nil {
			t.Fatalf("Enqueue(#%d): %v", number, err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- train.Run(ctx) }()

	deadline := time.Now().Add(15 * time.Second)
	for {
		counts := train.Status().Counts
		if counts.Queued == 0 && counts.Merged == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the background train did not drain the queue: %+v", counts)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not stop when its context was cancelled")
	}

	for i := 1; i <= 3; i++ {
		path := fmt.Sprintf("files/loop%d.txt", i)
		if _, ok := h.fileOnMain(path); !ok {
			t.Errorf("%s is not on origin/main, want the background train to have landed it", path)
		}
	}
}
