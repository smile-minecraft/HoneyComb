package mergetrain

import (
	"context"
	"sync"
	"testing"
	"time"
)

// stubGit is a GitDriver that answers from memory and records the calls it was
// asked to make. Tests that exercise the train's own bookkeeping use it instead
// of a real repository, so they run in milliseconds and can inject the failures
// a real git would only produce by accident.
type stubGit struct {
	mu sync.Mutex

	baseSHA string
	baseErr error
	// fetchBaseAnswers is what FetchBase answers, one for each call; the last
	// answer repeats once the list is used up. A test that leaves it out gets
	// baseSHA every time.
	fetchBaseAnswers []string
	fetchBaseCalls   int

	fetchRefSHA string
	fetchRefErr error

	mergeResult MergeResult
	mergeErr    error

	pushErr error

	deletedRemote []string
	deletedLocal  []string
	pushed        []string
}

func (s *stubGit) FetchBase(_ context.Context, _ string, _ string, _ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.baseErr != nil {
		return "", s.baseErr
	}
	if last := len(s.fetchBaseAnswers) - 1; last >= 0 {
		at := s.fetchBaseCalls
		if at > last {
			at = last
		}
		s.fetchBaseCalls++
		return s.fetchBaseAnswers[at], nil
	}
	if s.baseSHA == "" {
		return "1111111111111111111111111111111111111111", nil
	}
	return s.baseSHA, nil
}

func (s *stubGit) FetchRef(_ context.Context, _ string, _ string, _ string, _ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fetchRefErr != nil {
		return "", s.fetchRefErr
	}
	return s.fetchRefSHA, nil
}

func (s *stubGit) WorktreeAdd(_ context.Context, _ string, _ string, _ string, _ string) error {
	return nil
}

func (s *stubGit) WorktreeRemove(_ context.Context, _ string, _ string) error { return nil }

func (s *stubGit) MergeIntoWorktree(_ context.Context, _ string, _ string) (MergeResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mergeErr != nil {
		return MergeResult{}, s.mergeErr
	}
	return s.mergeResult, nil
}

func (s *stubGit) PushBranch(_ context.Context, _ string, _ string, refspec string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pushed = append(s.pushed, refspec)
	return s.pushErr
}

func (s *stubGit) DeleteRemoteBranch(_ context.Context, _ string, _ string, branch string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deletedRemote = append(s.deletedRemote, branch)
	return nil
}

func (s *stubGit) DeleteLocalBranch(_ context.Context, _ string, branch string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deletedLocal = append(s.deletedLocal, branch)
	return nil
}

func (s *stubGit) remoteDeletions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.deletedRemote...)
}

// stubForge is a ForgeDriver that answers from memory and records what it was
// asked to do. Every hook is optional.
type stubForge struct {
	mu sync.Mutex

	pr        ForgePR
	prErr     error
	checks    []Check
	checksErr error
	files     []string
	// filesByNumber answers with the files of one pull request, so a test can
	// give two pull requests disjoint files. A number that is not in the map
	// gets files.
	filesByNumber map[int][]string
	filesErr      error

	mergeResult ForgeMergeResult
	mergeErr    error
	mergeCalls  []int

	// onChangedFiles runs after the changed files of a pull request were read
	// and before they are returned, which is the window the train has to be
	// ready for.
	onChangedFiles func(number int)
}

func (s *stubForge) PullRequest(_ context.Context, repo string, number int) (ForgePR, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prErr != nil {
		return ForgePR{}, s.prErr
	}
	pr := s.pr
	pr.Number = number
	if pr.BaseBranch == "" {
		pr.BaseBranch = "main"
	}
	if pr.State == "" {
		pr.State = PRStateOpen
	}
	return pr, nil
}

func (s *stubForge) ChangedFiles(_ context.Context, _ string, number int) ([]string, error) {
	s.mu.Lock()
	files := s.files
	if perNumber, ok := s.filesByNumber[number]; ok {
		files = perNumber
	}
	files = append([]string(nil), files...)
	err := s.filesErr
	hook := s.onChangedFiles
	s.mu.Unlock()
	if hook != nil {
		hook(number)
	}
	if err != nil {
		return nil, err
	}
	return files, nil
}

func (s *stubForge) Checks(_ context.Context, _ string, _ string) ([]Check, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checksErr != nil {
		return nil, s.checksErr
	}
	return append([]Check(nil), s.checks...), nil
}

func (s *stubForge) Merge(_ context.Context, _ string, number int, _ string, _ string) (ForgeMergeResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mergeCalls = append(s.mergeCalls, number)
	if s.mergeErr != nil {
		return ForgeMergeResult{}, s.mergeErr
	}
	return s.mergeResult, nil
}

func (s *stubForge) merges() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int(nil), s.mergeCalls...)
}

// newUnitTrain builds a train over in-memory drivers, with a data directory of
// its own and a clock the test controls.
func newUnitTrain(t *testing.T, forge ForgeDriver, git GitDriver, mutate func(*Config)) *Train {
	t.Helper()
	cfg := Config{
		DataDir:        t.TempDir(),
		RepoDir:        t.TempDir(),
		Repo:           "honeycomb/test",
		Remote:         "origin",
		BaseBranch:     "main",
		MaxBatchSize:   6,
		PollInterval:   time.Second,
		RequiredChecks: []string{"build", "test"},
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

// greenStubChecks is the check set a well behaved stub pull request carries.
func greenStubChecks() []Check {
	return []Check{
		{Name: "build", Status: "completed", Conclusion: CheckSuccess},
		{Name: "test", Status: "completed", Conclusion: CheckSuccess},
	}
}
