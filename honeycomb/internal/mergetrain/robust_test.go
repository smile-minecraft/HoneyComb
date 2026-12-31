package mergetrain

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	stubSHA1 = "1111111111111111111111111111111111111111"
	stubSHA2 = "2222222222222222222222222222222222222222"
	stubSHA3 = "3333333333333333333333333333333333333333"
)

// TestFastPathRefusesAHeadOutsideItsScope is the gate the fast path used to
// skip: the head of the queue is green and merges cleanly, but it touches a
// file it never declared. It is evicted on its own and never merged.
func TestFastPathRefusesAHeadOutsideItsScope(t *testing.T) {
	forge := &stubForge{
		pr:          ForgePR{HeadSHA: stubSHA1, HeadRef: "refs/heads/pr-901", Branch: "pr-901", Mergeable: true, State: PRStateOpen},
		checks:      greenStubChecks(),
		files:       []string{"other/out.txt"},
		mergeResult: ForgeMergeResult{Merged: true, MergeCommit: stubSHA2},
	}
	train := newUnitTrain(t, forge, &stubGit{}, nil)
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 901, ExpectedHeadSHA: stubSHA1, ScopePaths: []string{"files/p1/**"}}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if merges := forge.merges(); len(merges) != 0 {
		t.Fatalf("the forge was asked to merge %v, want the out of scope head never merged", merges)
	}
	if report.FastPath {
		t.Error("report.FastPath = true, want the head evicted before the merge")
	}
	if got, want := mergedNumbers(report), []int(nil); !sameInts(got, want) {
		t.Errorf("merged = %v, want nothing", got)
	}
	reasons := rejectedReasons(report)
	if reasons[901] != ReasonScopeViolation {
		t.Fatalf("rejected = %v, want pull request #901 rejected with %q", report.Rejected, ReasonScopeViolation)
	}
	status := train.Status()
	if status.Counts.Queued != 0 || status.Counts.Rejected != 1 {
		t.Fatalf("counts = %+v, want the head out of the queue", status.Counts)
	}
	if len(status.Rejected) != 1 {
		t.Fatalf("rejected entries = %+v, want one", status.Rejected)
	}
	if got := status.Rejected[0].ScopeViolations; len(got) != 1 || got[0] != "other/out.txt" {
		t.Errorf("scopeViolations = %v, want the file that broke the scope", got)
	}
}

// TestFastPathMergesAHeadInsideItsScope is the other half of the gate: a head
// whose files are all inside the scope it declared still lands on the fast path.
func TestFastPathMergesAHeadInsideItsScope(t *testing.T) {
	forge := &stubForge{
		pr:          ForgePR{HeadSHA: stubSHA1, HeadRef: "refs/heads/pr-902", Branch: "pr-902", Mergeable: true, State: PRStateOpen},
		checks:      greenStubChecks(),
		files:       []string{"files/p1/one.txt"},
		mergeResult: ForgeMergeResult{Merged: true, MergeCommit: stubSHA2},
	}
	git := &stubGit{}
	train := newUnitTrain(t, forge, git, nil)
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 902, ExpectedHeadSHA: stubSHA1, ScopePaths: []string{"files/p1/**"}}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if !report.FastPath {
		t.Error("report.FastPath = false, want the head to land on the fast path")
	}
	if got, want := mergedNumbers(report), []int{902}; !sameInts(got, want) {
		t.Errorf("merged = %v, want %v", got, want)
	}
	if merges := forge.merges(); len(merges) != 1 || merges[0] != 902 {
		t.Errorf("merge calls = %v, want exactly one for pull request #902", merges)
	}
	if deletions := git.remoteDeletions(); len(deletions) != 1 || deletions[0] != "pr-902" {
		t.Errorf("deleted branches = %v, want the landed head branch cleaned up", deletions)
	}
}

// TestFastPathDoesNotMergeAnEntryCancelledMidRound is the race the fast path
// has to survive: a caller cancels the entry between the check read and the
// merge. The forge is never asked to merge it.
func TestFastPathDoesNotMergeAnEntryCancelledMidRound(t *testing.T) {
	forge := &stubForge{
		pr:          ForgePR{HeadSHA: stubSHA1, HeadRef: "refs/heads/pr-903", Branch: "pr-903", Mergeable: true, State: PRStateOpen},
		checks:      greenStubChecks(),
		files:       []string{"files/p1/one.txt"},
		mergeResult: ForgeMergeResult{Merged: true, MergeCommit: stubSHA2},
	}
	train := newUnitTrain(t, forge, &stubGit{}, nil)
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 903, ExpectedHeadSHA: stubSHA1, ScopePaths: []string{"files/p1/**"}}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	forge.onChangedFiles = func(number int) {
		if number == 903 {
			if _, cancelled, err := train.Cancel(903); err != nil || !cancelled {
				t.Errorf("Cancel = %v, %v; want the entry cancelled mid round", cancelled, err)
			}
		}
	}

	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if merges := forge.merges(); len(merges) != 0 {
		t.Fatalf("the forge was asked to merge %v, want a cancelled entry never merged", merges)
	}
	if report.FastPath {
		t.Error("report.FastPath = true, want no fast path merge for a cancelled entry")
	}
	if len(report.Merged) != 0 || len(report.Rejected) != 0 {
		t.Errorf("report = %+v, want the cancelled entry left alone", report)
	}
	if counts := train.Status().Counts; counts.Cancelled != 1 || counts.Merged != 0 {
		t.Errorf("counts = %+v, want the entry cancelled and not merged", counts)
	}
}

// TestBatchPushIsDroppedWhenAMemberLeftTheQueue is the same race for the batch
// path: one member of the batch is cancelled while the batch is being prepared,
// so the single push that would land the whole batch is not made.
func TestBatchPushIsDroppedWhenAMemberLeftTheQueue(t *testing.T) {
	forge := &stubForge{
		// The head is not mergeable, so the round goes to the batch path.
		pr:            ForgePR{HeadSHA: stubSHA1, HeadRef: "refs/heads/pr-904", Branch: "pr-904", Mergeable: false, State: PRStateOpen},
		checks:        greenStubChecks(),
		filesByNumber: map[int][]string{904: {"files/a.txt"}, 905: {"files/b.txt"}},
	}
	git := &stubGit{
		fetchRefSHA: stubSHA1,
		mergeResult: MergeResult{Merged: true, Commit: stubSHA2},
	}
	train := newUnitTrain(t, forge, git, nil)
	for _, number := range []int{904, 905} {
		if _, _, err := train.Enqueue(EnqueueRequest{Number: number, ExpectedHeadSHA: stubSHA1, ScopePaths: []string{"files/**"}}); err != nil {
			t.Fatalf("Enqueue(#%d): %v", number, err)
		}
	}
	cancelled := false
	forge.onChangedFiles = func(number int) {
		if cancelled || number != 905 {
			return
		}
		cancelled = true
		if _, ok, err := train.Cancel(905); err != nil || !ok {
			t.Errorf("Cancel = %v, %v; want the second member cancelled mid round", ok, err)
		}
	}

	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if !cancelled {
		t.Fatal("the hook never ran, so the race was not exercised")
	}
	if len(git.pushed) != 0 {
		t.Fatalf("pushed %v, want no push for a batch that lost a member", git.pushed)
	}
	if report.PushError != "" {
		t.Errorf("report.PushError = %q, want the dropped push reported as a note", report.PushError)
	}
	if len(report.Merged) != 0 {
		t.Errorf("report.Merged = %+v, want nothing landed", report.Merged)
	}
	found := false
	for _, message := range report.Errors {
		if strings.Contains(message, "no longer queued") {
			found = true
		}
	}
	if !found {
		t.Errorf("report.Errors = %v, want the dropped push explained", report.Errors)
	}
}

func TestSettleIgnoresAVerdictForAnotherHead(t *testing.T) {
	train := newUnitTrain(t, &stubForge{}, &stubGit{}, nil)
	entry, _, err := train.Enqueue(EnqueueRequest{Number: 906, ExpectedHeadSHA: stubSHA1})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	report := StepReport{}

	if _, ok := train.settle(&report, entryRef(entry), completion{
		state:     StateRejected,
		reason:    ReasonHeadMoved,
		detail:    "a verdict on another head",
		expectSHA: stubSHA2,
	}); ok {
		t.Fatal("settle applied a verdict for another head, want it ignored")
	}
	if counts := train.Status().Counts; counts.Queued != 1 || counts.Rejected != 0 {
		t.Fatalf("counts = %+v, want the entry still queued", counts)
	}

	if _, ok := train.settle(&report, entryRef(entry), completion{
		state:     StateRejected,
		reason:    ReasonHeadMoved,
		detail:    "a verdict on the head that is queued",
		expectSHA: stubSHA1,
	}); !ok {
		t.Fatal("settle ignored a verdict for the queued head")
	}
	if counts := train.Status().Counts; counts.Queued != 0 || counts.Rejected != 1 {
		t.Fatalf("counts = %+v, want the entry rejected", counts)
	}
}

func TestRecordFilesLeavesSettledHistoryAlone(t *testing.T) {
	train := newUnitTrain(t, &stubForge{}, &stubGit{}, nil)
	first, _, err := train.Enqueue(EnqueueRequest{Number: 907, ExpectedHeadSHA: stubSHA1})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if _, cancelled, err := train.Cancel(907); err != nil || !cancelled {
		t.Fatalf("Cancel = %v, %v; want the entry cancelled", cancelled, err)
	}
	second, created, err := train.Enqueue(EnqueueRequest{Number: 907, ExpectedHeadSHA: stubSHA2})
	if err != nil || !created {
		t.Fatalf("Enqueue at a new head = %v, %v; want a new entry", created, err)
	}
	if second.EntryID == first.EntryID {
		t.Fatalf("entry id = %q for both entries, want a fresh one for the new head", second.EntryID)
	}

	train.recordFiles(second, []string{"files/new.txt"})

	status := train.Status()
	if len(status.Cancelled) != 1 || len(status.Queued) != 1 {
		t.Fatalf("status = %+v, want one cancelled entry and one queued entry", status)
	}
	if files := status.Cancelled[0].ChangedFiles; len(files) != 0 {
		t.Errorf("the cancelled history entry has changedFiles %v, want it left alone", files)
	}
	if files := status.Queued[0].ChangedFiles; len(files) != 1 || files[0] != "files/new.txt" {
		t.Errorf("the queued entry has changedFiles %v, want the files just read", files)
	}
}

func TestCancelByNumberCancelsTheWaitingEntry(t *testing.T) {
	train := newUnitTrain(t, &stubForge{}, &stubGit{}, nil)
	first, _, err := train.Enqueue(EnqueueRequest{Number: 908, ExpectedHeadSHA: stubSHA1})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if _, cancelled, err := train.Cancel(908); err != nil || !cancelled {
		t.Fatalf("Cancel = %v, %v; want the first entry cancelled", cancelled, err)
	}
	second, created, err := train.Enqueue(EnqueueRequest{Number: 908, ExpectedHeadSHA: stubSHA2})
	if err != nil || !created {
		t.Fatalf("Enqueue at a new head = %v, %v; want a new entry", created, err)
	}

	entry, cancelled, err := train.Cancel(908)
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if !cancelled {
		t.Fatal("Cancel reported false, want the entry that was still waiting cancelled")
	}
	if entry.EntryID != second.EntryID || entry.ExpectedHeadSHA != stubSHA2 {
		t.Fatalf("cancelled entry = %+v, want the waiting entry at head %s", entry, stubSHA2)
	}
	if entry.Seq == first.Seq {
		t.Fatal("Cancel cancelled the history entry, want the waiting one")
	}
	status := train.Status()
	if status.Counts.Queued != 0 || status.Counts.Cancelled != 2 {
		t.Fatalf("counts = %+v, want both entries cancelled and nothing queued", status.Counts)
	}
	for _, entry := range status.Cancelled {
		if entry.Reason != ReasonCancelled {
			t.Errorf("cancelled entry #%d reason = %q, want %q", entry.Number, entry.Reason, ReasonCancelled)
		}
	}
	if _, again, err := train.Cancel(908); err != nil || again {
		t.Errorf("cancelling twice = %v, %v; want false, nil", again, err)
	}
}

func TestCancelEntryNamesOneExactEntry(t *testing.T) {
	train := newUnitTrain(t, &stubForge{}, &stubGit{}, nil)
	if _, _, err := train.CancelEntry(""); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("CancelEntry(\"\") = %v, want an ErrInvalidRequest", err)
	}
	if _, _, err := train.CancelEntry("no-such-entry"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CancelEntry(unknown) = %v, want an ErrNotFound", err)
	}

	entry, _, err := train.Enqueue(EnqueueRequest{Number: 909, ExpectedHeadSHA: stubSHA1, WorkID: "work-abc", EntryID: "entry-caller-chosen"})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if entry.EntryID != "entry-caller-chosen" || entry.WorkID != "work-abc" {
		t.Fatalf("entry = %+v, want the caller's entry id and work id kept", entry)
	}
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 910, ExpectedHeadSHA: stubSHA2, EntryID: "entry-caller-chosen"}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("Enqueue with a duplicate entry id = %v, want an ErrInvalidRequest", err)
	}

	cancelled, ok, err := train.CancelEntry("entry-caller-chosen")
	if err != nil || !ok {
		t.Fatalf("CancelEntry = %v, %v; want the entry cancelled", ok, err)
	}
	if cancelled.State != StateCancelled || cancelled.WorkID != "work-abc" {
		t.Errorf("cancelled entry = %+v, want it cancelled with its work id intact", cancelled)
	}
	if _, again, err := train.CancelEntry("entry-caller-chosen"); err != nil || again {
		t.Errorf("cancelling a settled entry = %v, %v; want false, nil", again, err)
	}

	// The queue carries both identifiers back to a caller that asks.
	if _, created, err := train.Enqueue(EnqueueRequest{Number: 909, ExpectedHeadSHA: stubSHA2, WorkID: "work-abc"}); err != nil || !created {
		t.Fatalf("Enqueue at a new head = %v, %v; want a new entry", created, err)
	}
	status := train.Status()
	if len(status.Queued) != 1 || status.Queued[0].WorkID != "work-abc" {
		t.Fatalf("queued = %+v, want the work id carried through", status.Queued)
	}
	if status.Queued[0].EntryID == "" {
		t.Error("the queued entry has no entry id, want the train to mint one")
	}
}

// TestEnqueueRollsBackWhenTheQueueCannotBeWritten covers the half of the write
// that is easy to forget: when the queue file cannot be written, the queue in
// memory has to stay exactly where the file is.
func TestEnqueueRollsBackWhenTheQueueCannotBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("read-only directories do not stop a write on windows")
	}
	dir := t.TempDir()
	train := newUnitTrain(t, &stubForge{}, &stubGit{}, func(cfg *Config) { cfg.DataDir = dir })
	first, _, err := train.Enqueue(EnqueueRequest{Number: 911, ExpectedHeadSHA: stubSHA1})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if _, _, err := train.Enqueue(EnqueueRequest{Number: 912, ExpectedHeadSHA: stubSHA2}); !errors.Is(err, ErrStore) {
		t.Fatalf("Enqueue into a read-only directory = %v, want an ErrStore", err)
	}
	if counts := train.Status().Counts; counts.Queued != 1 {
		t.Fatalf("counts = %+v, want the refused entry rolled back", counts)
	}

	if _, _, err := train.Enqueue(EnqueueRequest{Number: 911, ExpectedHeadSHA: stubSHA2}); !errors.Is(err, ErrStore) {
		t.Fatalf("Enqueue a new head into a read-only directory = %v, want an ErrStore", err)
	}
	status := train.Status()
	if len(status.Queued) != 1 {
		t.Fatalf("queued = %+v, want one entry", status.Queued)
	}
	if status.Queued[0].ExpectedHeadSHA != first.ExpectedHeadSHA {
		t.Errorf("queued head = %s, want the head the file still holds (%s)", status.Queued[0].ExpectedHeadSHA, first.ExpectedHeadSHA)
	}
}

func TestCancelRollsBackWhenTheQueueCannotBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("read-only directories do not stop a write on windows")
	}
	dir := t.TempDir()
	train := newUnitTrain(t, &stubForge{}, &stubGit{}, func(cfg *Config) { cfg.DataDir = dir })
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 913, ExpectedHeadSHA: stubSHA1}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	entry, cancelled, err := train.Cancel(913)
	if !errors.Is(err, ErrStore) {
		t.Fatalf("Cancel = %v, want an ErrStore", err)
	}
	if cancelled {
		t.Error("Cancel reported the entry cancelled, want the failed write reported as a failure")
	}
	if entry.State != StateQueued {
		t.Errorf("entry state = %q, want it still queued after the failed write", entry.State)
	}
	if counts := train.Status().Counts; counts.Queued != 1 || counts.Cancelled != 0 {
		t.Fatalf("counts = %+v, want the entry still queued", counts)
	}
}

func TestNoteEntryGivesUpAfterMaxAttempts(t *testing.T) {
	forge := &stubForge{prErr: errors.New("the forge is down")}
	train := newUnitTrain(t, forge, &stubGit{}, func(cfg *Config) { cfg.MaxAttempts = 3 })
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 914, ExpectedHeadSHA: stubSHA1}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	for round := 1; round <= 2; round++ {
		report, err := train.StepOnce(context.Background())
		if err != nil {
			t.Fatalf("StepOnce %d: %v", round, err)
		}
		if len(report.Rejected) != 0 {
			t.Fatalf("round %d rejected %+v, want the entry kept while attempts remain", round, report.Rejected)
		}
	}
	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if len(report.Rejected) != 1 || report.Rejected[0].Reason != ReasonAttemptsExhausted {
		t.Fatalf("rejected = %+v, want pull request #914 rejected with %q", report.Rejected, ReasonAttemptsExhausted)
	}
	status := train.Status()
	if status.Counts.Queued != 0 || status.Counts.Rejected != 1 {
		t.Fatalf("counts = %+v, want the entry out of the queue", status.Counts)
	}
	if status.Rejected[0].Attempts != 3 {
		t.Errorf("attempts = %d, want 3", status.Rejected[0].Attempts)
	}
	if status.Rejected[0].LastError == "" {
		t.Error("lastError is empty, want the failure that used up the attempts")
	}

	// The entry is out of the queue, so a further round does nothing.
	again, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if len(again.Rejected) != 0 || len(again.Merged) != 0 {
		t.Errorf("a round after the entry left the queue = %+v, want an idle round", again)
	}
}

func TestStepReportCarriesAFetchBaseFailure(t *testing.T) {
	git := &stubGit{baseErr: errors.New("fatal: could not read from remote")}
	train := newUnitTrain(t, &stubForge{}, git, nil)
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 915, ExpectedHeadSHA: stubSHA1}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	report, err := train.StepOnce(context.Background())
	if err == nil {
		t.Fatal("StepOnce = nil error, want the failed fetch reported")
	}
	if report.BaseError == "" {
		t.Error("report.BaseError is empty, want the reason the round could not read the base")
	}
	if !strings.Contains(report.BaseError, "could not read from remote") {
		t.Errorf("report.BaseError = %q, want the git failure", report.BaseError)
	}
	if len(report.Errors) == 0 {
		t.Error("report.Errors is empty, want the failure recorded")
	}
	if report.Pending != 1 {
		t.Errorf("report.Pending = %d, want the entry still waiting", report.Pending)
	}
	status := train.Status()
	if status.LastStep == nil || status.LastStep.BaseError == "" {
		t.Error("the last step kept in the queue file has no base error, want it recorded")
	}
}

func TestNextBatchIDIsUniqueEvenWithAFixedClock(t *testing.T) {
	frozen := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	train := newUnitTrain(t, &stubForge{}, &stubGit{}, func(cfg *Config) {
		cfg.Now = func() time.Time { return frozen }
	})
	seen := make(map[string]struct{}, 64)
	for i := 0; i < 64; i++ {
		id := train.nextBatchID()
		if id == "" {
			t.Fatal("nextBatchID returned an empty id")
		}
		if _, ok := seen[id]; ok {
			t.Fatalf("nextBatchID returned %q twice, want every batch named apart", id)
		}
		seen[id] = struct{}{}
	}
}

// slowMergeGit is a GitDriver whose merge takes longer than any budget a test
// gives the train, and which stops as soon as the round gives up on it.
type slowMergeGit struct {
	*stubGit
	delay time.Duration
}

func (g *slowMergeGit) MergeIntoWorktree(ctx context.Context, worktree string, rev string) (MergeResult, error) {
	select {
	case <-time.After(g.delay):
	case <-ctx.Done():
		return MergeResult{}, ctx.Err()
	}
	return g.stubGit.MergeIntoWorktree(ctx, worktree, rev)
}

// TestABaseThatMovedUnderABatchIsNoFaultOfItsMembers is the race a push has to
// survive: the base branch moves while the batch is being integrated, so the
// push would be refused by the remote. The round is dropped before it pushes and
// no pull request of it is blamed: neither a verdict nor an attempt is spent on
// a base that moved, and the next round integrates the same batch on the base
// that is there now.
func TestABaseThatMovedUnderABatchIsNoFaultOfItsMembers(t *testing.T) {
	forge := &stubForge{
		pr:            ForgePR{HeadSHA: stubSHA1, HeadRef: "refs/heads/pr-920", Branch: "pr-920", Mergeable: false, State: PRStateOpen},
		checks:        greenStubChecks(),
		filesByNumber: map[int][]string{920: {"files/a.txt"}, 921: {"files/b.txt"}},
	}
	git := &stubGit{
		fetchRefSHA: stubSHA1,
		mergeResult: MergeResult{Merged: true, Commit: stubSHA2},
		// The base the round starts on, then the base that is there now.
		fetchBaseAnswers: []string{stubSHA1, stubSHA3, stubSHA3},
	}
	train := newUnitTrain(t, forge, git, func(cfg *Config) { cfg.MaxAttempts = 2 })
	for _, number := range []int{920, 921} {
		if _, _, err := train.Enqueue(EnqueueRequest{Number: number, ExpectedHeadSHA: stubSHA1, ScopePaths: []string{"files/**"}}); err != nil {
			t.Fatalf("Enqueue(#%d): %v", number, err)
		}
	}

	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if len(git.pushed) != 0 {
		t.Errorf("pushed %v, want no push on a base that moved", git.pushed)
	}
	if report.PushError != "" {
		t.Errorf("report.PushError = %q, want the dropped round reported as a note", report.PushError)
	}
	if len(report.Merged) != 0 || len(report.Rejected) != 0 {
		t.Errorf("report = %+v, want neither a landing nor a verdict on a base that moved", report)
	}
	status := train.Status()
	if status.Counts.Queued != 2 {
		t.Fatalf("counts = %+v, want both entries still queued", status.Counts)
	}
	for _, entry := range status.Queued {
		if entry.Attempts != 0 {
			t.Errorf("#%d attempts = %d, want none spent on a base that moved", entry.Number, entry.Attempts)
		}
		if entry.LastError != "" {
			t.Errorf("#%d lastError = %q, want no failure recorded for a base that moved", entry.Number, entry.LastError)
		}
	}

	// The next round integrates the same batch on the base that is there now.
	report, err = train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if len(report.Merged) != 2 {
		t.Fatalf("report.Merged = %+v, want both entries landed on the base that is there now", report.Merged)
	}
	if len(git.pushed) != 1 {
		t.Errorf("pushed %v, want one push", git.pushed)
	}
}

// TestAPushRefusedByAMovedBaseSpendsNoAttempt covers the narrower window: the
// base was still the tip when the round checked it, and moved exactly while the
// push ran. The push is refused, and the pull requests of it keep their place
// and their attempts, because the refusal was no fault of theirs.
func TestAPushRefusedByAMovedBaseSpendsNoAttempt(t *testing.T) {
	forge := &stubForge{
		pr:            ForgePR{HeadSHA: stubSHA1, HeadRef: "refs/heads/pr-922", Branch: "pr-922", Mergeable: false, State: PRStateOpen},
		checks:        greenStubChecks(),
		filesByNumber: map[int][]string{922: {"files/a.txt"}},
	}
	git := &stubGit{
		fetchRefSHA: stubSHA1,
		mergeResult: MergeResult{Merged: true, Commit: stubSHA2},
		pushErr:     errors.New("! [rejected] HEAD -> main (fetch first)"),
		// The base the round starts on, the base it checks before pushing, and
		// the base that is there once the push was refused.
		fetchBaseAnswers: []string{stubSHA1, stubSHA1, stubSHA3},
	}
	train := newUnitTrain(t, forge, git, func(cfg *Config) { cfg.MaxAttempts = 1 })
	for _, number := range []int{922} {
		if _, _, err := train.Enqueue(EnqueueRequest{Number: number, ExpectedHeadSHA: stubSHA1, ScopePaths: []string{"files/**"}}); err != nil {
			t.Fatalf("Enqueue(#%d): %v", number, err)
		}
	}

	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if report.PushError == "" {
		t.Error("report.PushError is empty, want the refusal of the push reported")
	}
	if len(report.Rejected) != 0 {
		t.Fatalf("report.Rejected = %+v, want no verdict for a push a moved base refused", report.Rejected)
	}
	status := train.Status()
	if status.Counts.Queued != 1 {
		t.Fatalf("counts = %+v, want the entry still queued", status.Counts)
	}
	if entry := status.Queued[0]; entry.Attempts != 0 {
		t.Errorf("attempts = %d, want none spent on a push a moved base refused", entry.Attempts)
	}
}

// TestAPushThatFailsOnAStillBaseSpendsAnAttempt is the other half of the pair: a
// push the remote refuses while the base stands still is a real failure, so it
// is recorded on the entries and a head the remote keeps refusing eventually
// leaves the queue instead of spinning there forever.
func TestAPushThatFailsOnAStillBaseSpendsAnAttempt(t *testing.T) {
	forge := &stubForge{
		pr:            ForgePR{HeadSHA: stubSHA1, HeadRef: "refs/heads/pr-923", Branch: "pr-923", Mergeable: false, State: PRStateOpen},
		checks:        greenStubChecks(),
		filesByNumber: map[int][]string{923: {"files/a.txt"}},
	}
	git := &stubGit{
		fetchRefSHA:      stubSHA1,
		mergeResult:      MergeResult{Merged: true, Commit: stubSHA2},
		pushErr:          errors.New("remote: permission to write denied"),
		fetchBaseAnswers: []string{stubSHA1},
	}
	train := newUnitTrain(t, forge, git, func(cfg *Config) { cfg.MaxAttempts = 1 })
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 923, ExpectedHeadSHA: stubSHA1, ScopePaths: []string{"files/**"}}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if report.PushError == "" {
		t.Error("report.PushError is empty, want the refusal of the push reported")
	}
	if len(report.Rejected) != 1 || report.Rejected[0].Number != 923 {
		t.Fatalf("report.Rejected = %+v, want #923 out of the queue after its one attempt", report.Rejected)
	}
	if report.Rejected[0].Detail == "" {
		t.Error("detail is empty, want the refusal that used up the attempt")
	}
}

// TestAMergeThatOutrunsTheRebaseBudgetKeepsItsPlace pins the budget of one
// rebase: a merge that takes longer than the timeout the policy sets is given
// up, the round is not pushed, and the entry keeps its place instead of being
// evicted, because a slow machine is no fault of the pull request.
func TestAMergeThatOutrunsTheRebaseBudgetKeepsItsPlace(t *testing.T) {
	forge := &stubForge{
		pr:     ForgePR{HeadSHA: stubSHA1, HeadRef: "refs/heads/pr-924", Branch: "pr-924", Mergeable: false, State: PRStateOpen},
		checks: greenStubChecks(),
		files:  []string{"files/a.txt"},
	}
	git := &slowMergeGit{
		stubGit: &stubGit{fetchRefSHA: stubSHA1, mergeResult: MergeResult{Merged: true, Commit: stubSHA2}},
		delay:   10 * time.Second,
	}
	train := newUnitTrain(t, forge, git, func(cfg *Config) { cfg.RebaseTimeout = 40 * time.Millisecond })
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 924, ExpectedHeadSHA: stubSHA1, ScopePaths: []string{"files/**"}}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	begun := time.Now()
	report, err := train.StepOnce(context.Background())
	if err != nil {
		t.Fatalf("StepOnce: %v", err)
	}
	if took := time.Since(begun); took > 2*time.Second {
		t.Errorf("the round took %v, want the merge given up at the rebase budget", took)
	}
	if len(report.Merged) != 0 || len(git.pushed) != 0 {
		t.Errorf("report = %+v, pushed %v; want nothing landed and no push", report, git.pushed)
	}
	status := train.Status()
	if status.Counts.Queued != 1 {
		t.Fatalf("counts = %+v, want the entry still queued after a rebase that ran out of time", status.Counts)
	}
	entry := status.Queued[0]
	if !strings.Contains(entry.LastError, "rebase") || !strings.Contains(entry.LastError, "40ms") {
		t.Errorf("lastError = %q, want it to name the rebase and its budget", entry.LastError)
	}
}

// TestACancelKeepsTheReasonItWasGiven pins what a caller's reason is for: it is
// what the other people see when they ask why a pull request left the train.
func TestACancelKeepsTheReasonItWasGiven(t *testing.T) {
	train := newUnitTrain(t, &stubForge{}, &stubGit{}, nil)
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 925, ExpectedHeadSHA: stubSHA1}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if _, _, err := train.Enqueue(EnqueueRequest{Number: 926, ExpectedHeadSHA: stubSHA1}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	cancelled, ok, err := train.CancelWithReason(925, "  the branch is being rewritten  ")
	if err != nil || !ok {
		t.Fatalf("CancelWithReason = %v, %v; want the entry cancelled", ok, err)
	}
	if cancelled.Detail != "the branch is being rewritten" {
		t.Errorf("detail = %q, want the reason the caller gave", cancelled.Detail)
	}
	status := train.Status()
	if len(status.Cancelled) != 1 || status.Cancelled[0].Detail != "the branch is being rewritten" {
		t.Errorf("cancelled = %+v, want the reason kept for the status", status.Cancelled)
	}

	// A cancel without a reason keeps the wording the train gives itself.
	entry := status.Queued[0]
	byID, ok, err := train.CancelEntryWithReason(entry.EntryID, "")
	if err != nil || !ok {
		t.Fatalf("CancelEntryWithReason = %v, %v; want the entry cancelled", ok, err)
	}
	if byID.Detail == "" {
		t.Error("detail is empty, want the wording the train gives a cancel without a reason")
	}
}

func TestCheckVerdictAggregatesRunsOfTheSameName(t *testing.T) {
	cases := []struct {
		name     string
		checks   []Check
		required []string
		want     verdict
	}{
		{
			name: "a re-run that failed next to a run that passed",
			checks: []Check{
				{Name: "build", Status: "completed", Conclusion: CheckSuccess},
				{Name: "build", Status: "completed", Conclusion: "failure"},
			},
			required: []string{"build"},
			want:     verdictFailed,
		},
		{
			name: "a run that passed next to a re-run that is still going",
			checks: []Check{
				{Name: "build", Status: "completed", Conclusion: CheckSuccess},
				{Name: "build", Status: "in_progress", Conclusion: ""},
			},
			required: []string{"build"},
			want:     verdictPending,
		},
		{
			name: "a failure beats a run that is still going",
			checks: []Check{
				{Name: "build", Status: "in_progress", Conclusion: ""},
				{Name: "build", Status: "completed", Conclusion: "failure"},
			},
			required: []string{"build"},
			want:     verdictFailed,
		},
		{
			name: "every run of the name passed",
			checks: []Check{
				{Name: "build", Status: "completed", Conclusion: CheckSuccess},
				{Name: "build", Status: "completed", Conclusion: CheckSkipped},
			},
			required: []string{"build"},
			want:     verdictGreen,
		},
		{
			name: "without a required list a duplicate failure still blocks",
			checks: []Check{
				{Name: "test", Status: "completed", Conclusion: CheckSuccess},
				{Name: "test", Status: "completed", Conclusion: "timed_out"},
			},
			required: nil,
			want:     verdictFailed,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkVerdict(tc.checks, tc.required); got != tc.want {
				t.Fatalf("checkVerdict = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDescribeFailedChecksNamesTheWorstRunOfAName(t *testing.T) {
	checks := []Check{
		{Name: "build", Status: "completed", Conclusion: CheckSuccess},
		{Name: "build", Status: "completed", Conclusion: "failure"},
		{Name: "test", Status: "completed", Conclusion: CheckSuccess},
	}
	got := describeFailedChecks(checks, []string{"build", "test"})
	if !strings.Contains(got, "build=failure") {
		t.Errorf("describeFailedChecks = %q, want the failed run named", got)
	}
	if strings.Contains(got, "test") {
		t.Errorf("describeFailedChecks = %q, want the green check left out", got)
	}
}

func TestCleanRepoPathNormalisesAndKeepsTraversalVisible(t *testing.T) {
	cases := map[string]string{
		"a/b.txt":       "a/b.txt",
		"./a/b.txt":     "a/b.txt",
		"a//b.txt":      "a/b.txt",
		"a/./b.txt":     "a/b.txt",
		"/a/b.txt":      "a/b.txt",
		" a/b.txt ":     "a/b.txt",
		"a\\b.txt":      "a/b.txt",
		"":              "",
		"   ":           "",
		".":             "",
		"../escape.txt": "../escape.txt",
	}
	for input, want := range cases {
		if got := cleanRepoPath(input); got != want {
			t.Errorf("cleanRepoPath(%q) = %q, want %q", input, got, want)
		}
	}
	if got := scopeViolations([]string{"files/**"}, []string{"../escape.txt"}); len(got) != 1 {
		t.Errorf("scopeViolations for a path outside the tree = %v, want it reported", got)
	}
}
