package mergetrain

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateRepoAcceptsOnlyAnOwnerNamePair(t *testing.T) {
	good := []string{"honeycomb/test", "honeycomb/honeycomb", "a/b", "Owner-1/re.po_name"}
	for _, repo := range good {
		if _, err := validateRepo(repo); err != nil {
			t.Errorf("validateRepo(%q) = %v, want it accepted", repo, err)
		}
	}
	bad := []string{
		"",
		"honeycomb",
		"honeycomb/test/extra",
		"/test",
		"honeycomb/",
		"../test",
		"honeycomb/..",
		"-owner/test",
		"honeycomb/te st",
		"honeycomb/test\n",
		"honeycomb/te%2Fst",
		"honeycomb/test?x=1",
	}
	for _, repo := range bad {
		if _, err := validateRepo(repo); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("validateRepo(%q) = %v, want an ErrInvalidRequest", repo, err)
		}
	}
}

func TestValidateNamesRefuseOptionsAndTraversal(t *testing.T) {
	bad := []string{"", "-f", "--force", "a..b", "../main", "refs/heads/main.lock", "main\n", "a b", "a~1", "a@{1}", "/main", "main/", "a//b", "main."}
	for _, name := range bad {
		if err := validateName("branch", name); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("validateName(%q) = %v, want an ErrInvalidRequest", name, err)
		}
	}
	good := []string{"main", "feat/merge-train", "refs/heads/main", "refs/pull/42/head", "pr-101"}
	for _, name := range good {
		if err := validateName("branch", name); err != nil {
			t.Errorf("validateName(%q) = %v, want it accepted", name, err)
		}
	}
}

func TestValidateRefspecAcceptsOnlyASrcDstPair(t *testing.T) {
	if _, err := validateRefspec("HEAD:refs/heads/main"); err != nil {
		t.Fatalf("validateRefspec(HEAD:refs/heads/main) = %v, want it accepted", err)
	}
	if _, err := validateRefspec("+HEAD:refs/heads/main"); err != nil {
		t.Fatalf("validateRefspec(+HEAD:refs/heads/main) = %v, want it accepted", err)
	}
	for _, refspec := range []string{"", "-f", "HEAD", "HEAD:main", "HEAD:refs/heads/--force", ":refs/heads/main", "HEAD:refs/heads/main\n", "+-f:refs/heads/main"} {
		if _, err := validateRefspec(refspec); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("validateRefspec(%q) = %v, want an ErrInvalidRequest", refspec, err)
		}
	}
}

func TestValidateMergeMethodAcceptsTheThreeForgeMethods(t *testing.T) {
	for _, method := range []string{"merge", "squash", "rebase", "SQUASH", " squash ", ""} {
		if _, err := validateMergeMethod(method); err != nil {
			t.Errorf("validateMergeMethod(%q) = %v, want it accepted", method, err)
		}
	}
	for _, method := range []string{"fast-forward", "squash\n", "-f", "squash merge"} {
		if _, err := validateMergeMethod(method); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("validateMergeMethod(%q) = %v, want an ErrInvalidRequest", method, err)
		}
	}
}

// TestGitDriverRefusesHostileInputsBeforeRunningGit is the boundary that keeps a
// caller from turning a branch name into an option: every call below is refused
// by the driver itself, so the git binary is never started. The driver is
// pointed at a git that does not exist, which is how the test tells the two
// kinds of failure apart.
func TestGitDriverRefusesHostileInputsBeforeRunningGit(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	worktree := filepath.Join(t.TempDir(), "worktree")
	driver := NewGitCLIDriver().WithGitPath(filepath.Join(t.TempDir(), "no-such-git"))

	cases := []struct {
		name string
		call func(*GitCLIDriver) error
	}{
		{"fetch base with an option as the remote", func(d *GitCLIDriver) error {
			_, err := d.FetchBase(ctx, repoDir, "--upload-pack=evil", "main")
			return err
		}},
		{"fetch base with an option as the branch", func(d *GitCLIDriver) error {
			_, err := d.FetchBase(ctx, repoDir, "origin", "--upload-pack=evil")
			return err
		}},
		{"fetch base without a repository directory", func(d *GitCLIDriver) error {
			_, err := d.FetchBase(ctx, "", "origin", "main")
			return err
		}},
		{"fetch ref with an option as the remote ref", func(d *GitCLIDriver) error {
			_, err := d.FetchRef(ctx, repoDir, "origin", "--force", "refs/mergetrain/pr-1")
			return err
		}},
		{"fetch ref with a traversal as the local ref", func(d *GitCLIDriver) error {
			_, err := d.FetchRef(ctx, repoDir, "origin", "refs/heads/x", "../escape")
			return err
		}},
		{"worktree add with an option as the branch", func(d *GitCLIDriver) error {
			return d.WorktreeAdd(ctx, repoDir, worktree, "--force", "1111111111111111111111111111111111111111")
		}},
		{"worktree add with a branch name that is not a commit", func(d *GitCLIDriver) error {
			return d.WorktreeAdd(ctx, repoDir, worktree, "mergetrain/b1", "main")
		}},
		{"worktree add with a control character in the path", func(d *GitCLIDriver) error {
			return d.WorktreeAdd(ctx, repoDir, worktree+"\n", "mergetrain/b1", "1111111111111111111111111111111111111111")
		}},
		{"worktree remove without a path", func(d *GitCLIDriver) error {
			return d.WorktreeRemove(ctx, repoDir, "-rf")
		}},
		{"merge with a branch name instead of a commit", func(d *GitCLIDriver) error {
			_, err := d.MergeIntoWorktree(ctx, worktree, "--abort")
			return err
		}},
		{"push with an option as the remote", func(d *GitCLIDriver) error {
			return d.PushBranch(ctx, worktree, "--receive-pack=evil", "HEAD:refs/heads/main")
		}},
		{"push with a refspec that is not a src:dst pair", func(d *GitCLIDriver) error {
			return d.PushBranch(ctx, worktree, "origin", "--force")
		}},
		{"push with a refspec outside refs", func(d *GitCLIDriver) error {
			return d.PushBranch(ctx, worktree, "origin", "HEAD:main")
		}},
		{"delete remote branch that looks like an option", func(d *GitCLIDriver) error {
			return d.DeleteRemoteBranch(ctx, repoDir, "origin", "--force")
		}},
		{"delete remote branch with a traversal", func(d *GitCLIDriver) error {
			return d.DeleteRemoteBranch(ctx, repoDir, "origin", "../main")
		}},
		{"delete local branch that looks like an option", func(d *GitCLIDriver) error {
			return d.DeleteLocalBranch(ctx, repoDir, "-D")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call(driver)
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("error = %v, want an ErrInvalidRequest from the driver itself", err)
			}
		})
	}

	// A call the driver accepts reaches the binary: with a git that is not
	// there it fails for another reason, which is how the test knows the
	// validators above are not simply refusing everything.
	err := driver.DeleteLocalBranch(ctx, repoDir, "pr-101")
	if err == nil {
		t.Fatal("DeleteLocalBranch against a missing git = nil, want an error")
	}
	if errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("DeleteLocalBranch with a plain branch = %v, want it to reach git", err)
	}
}

func TestGhDriverRefusesHostileInputsBeforeCallingGh(t *testing.T) {
	ctx := context.Background()
	gh := &fakeGh{}
	driver := NewGhForgeDriver().WithRunner(gh.run)
	sha := "0123456789abcdef0123456789abcdef01234567"

	cases := []struct {
		name string
		call func() error
	}{
		{"repository with an extra path segment", func() error {
			_, err := driver.PullRequest(ctx, "honeycomb/honeycomb/extra", 1)
			return err
		}},
		{"repository that walks up the API path", func() error {
			_, err := driver.PullRequest(ctx, "../secrets", 1)
			return err
		}},
		{"repository that looks like an option", func() error {
			_, err := driver.ChangedFiles(ctx, "--repo", 1)
			return err
		}},
		{"pull request number zero", func() error {
			_, err := driver.PullRequest(ctx, "honeycomb/honeycomb", 0)
			return err
		}},
		{"pull request number below zero", func() error {
			_, err := driver.ChangedFiles(ctx, "honeycomb/honeycomb", -7)
			return err
		}},
		{"checks for a branch name instead of a commit", func() error {
			_, err := driver.Checks(ctx, "honeycomb/honeycomb", "main")
			return err
		}},
		{"checks for a commit with a path in it", func() error {
			_, err := driver.Checks(ctx, "honeycomb/honeycomb", sha+"/../../x")
			return err
		}},
		{"merge with a head that is not a commit", func() error {
			_, err := driver.Merge(ctx, "honeycomb/honeycomb", 1, "main", "squash")
			return err
		}},
		{"merge with an unknown method", func() error {
			_, err := driver.Merge(ctx, "honeycomb/honeycomb", 1, sha, "fast-forward")
			return err
		}},
		{"merge with a method that carries a control character", func() error {
			_, err := driver.Merge(ctx, "honeycomb/honeycomb", 1, sha, "squash\n")
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("error = %v, want an ErrInvalidRequest", err)
			}
		})
	}
	if len(gh.calls) != 0 {
		t.Fatalf("gh was called %d times for refused requests, want none: %v", len(gh.calls), gh.calls)
	}
}

func TestGitDriverRunsWithACLocale(t *testing.T) {
	driver := NewGitCLIDriver()
	found := false
	for _, entry := range driver.env {
		if entry == "LC_ALL=C" {
			found = true
		}
	}
	if !found {
		t.Errorf("driver env = %v, want LC_ALL=C so git messages do not follow the operator's locale", driver.env)
	}
}

func TestGhDriverMergePropagatesFailuresItCannotClassify(t *testing.T) {
	ctx := context.Background()
	sha := "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		name string
		err  error
	}{
		{"the forge answered with a server error", errors.New("gh api: exit status 1: gh: HTTP 502 Bad Gateway")},
		{"the token was refused", errors.New("gh api: exit status 1: gh: HTTP 401 Unauthorized")},
		{"gh is not installed", exec.ErrNotFound},
		{"the context was cancelled", context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			driver := NewGhForgeDriver().WithRunner((&fakeGh{errs: []error{tc.err}}).run)
			_, err := driver.Merge(ctx, "honeycomb/honeycomb", 12, sha, "squash")
			if err == nil {
				t.Fatalf("Merge = nil error, want the failure %v reported to the caller", tc.err)
			}
		})
	}
}

func TestGhDriverMergeStillClassifiesAMovedHeadAndAConflict(t *testing.T) {
	ctx := context.Background()
	sha := "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		name      string
		err       error
		wantMoved bool
		wantClash bool
	}{
		{"the head moved", errors.New("gh: Head branch was modified. Review and try the merge again. (HTTP 409)"), true, false},
		{"the pull request does not merge", errors.New("gh: Pull Request is not mergeable (HTTP 405)"), false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			driver := NewGhForgeDriver().WithRunner((&fakeGh{errs: []error{tc.err}}).run)
			result, err := driver.Merge(ctx, "honeycomb/honeycomb", 12, sha, "squash")
			if err != nil {
				t.Fatalf("Merge = %v, want the failure classified into the result", err)
			}
			if result.HeadMoved != tc.wantMoved || result.Conflict != tc.wantClash {
				t.Fatalf("result = %+v, want headMoved %v conflict %v", result, tc.wantMoved, tc.wantClash)
			}
		})
	}
}

func TestDeleteRemoteBranchDeletesTheFullRefName(t *testing.T) {
	h := newRepoHarness(t)
	driver := NewGitCLIDriver().WithEnv(h.env)
	head := h.branchFrom(h.mainTip(), "pr-1234", map[string]string{"files/del.txt": "del\n"}, "pull request 1234")
	if head == "" {
		t.Fatal("the pull request branch was not created")
	}
	if !h.hasRemoteBranch("pr-1234") {
		t.Fatal("pr-1234 is not on origin before the delete")
	}
	if err := driver.DeleteRemoteBranch(context.Background(), h.work, "origin", "pr-1234"); err != nil {
		t.Fatalf("DeleteRemoteBranch: %v", err)
	}
	if h.hasRemoteBranch("pr-1234") {
		t.Error("pr-1234 is still on origin, want it deleted by its full ref name")
	}
}

func TestConfigDefaultsForWaveTwo(t *testing.T) {
	cfg := Config{}.withDefaults()
	if cfg.MaxBatchSize != 6 {
		t.Errorf("MaxBatchSize = %d, want 6", cfg.MaxBatchSize)
	}
	if cfg.MaxAttempts != 5 {
		t.Errorf("MaxAttempts = %d, want 5", cfg.MaxAttempts)
	}
	if !cfg.deleteBranchAfterMerge() {
		t.Error("deleteBranchAfterMerge() = false, want true by default")
	}
	if cfg.MergeMethod != "squash" {
		t.Errorf("MergeMethod = %q, want squash", cfg.MergeMethod)
	}

	no := false
	kept := Config{MaxBatchSize: 3, MaxAttempts: 2, DeleteBranchAfterMerge: &no}.withDefaults()
	if kept.MaxBatchSize != 3 || kept.MaxAttempts != 2 {
		t.Errorf("explicit values were overwritten: %+v", kept)
	}
	if kept.deleteBranchAfterMerge() {
		t.Error("deleteBranchAfterMerge() = true, want the caller's false to stand")
	}
	yes := true
	if !(Config{DeleteBranchAfterMerge: &yes}).deleteBranchAfterMerge() {
		t.Error("deleteBranchAfterMerge() = false, want the caller's true to stand")
	}
}

func TestConfigRefusesUnsafeValues(t *testing.T) {
	base := Config{
		DataDir:      t.TempDir(),
		RepoDir:      t.TempDir(),
		Repo:         "honeycomb/test",
		Remote:       "origin",
		BaseBranch:   "main",
		MaxBatchSize: 6,
		PollInterval: time.Second,
	}.withDefaults()

	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"merge method the forge does not know", func(c *Config) { c.MergeMethod = "fast-forward" }},
		{"remote that looks like an option", func(c *Config) { c.Remote = "--upload-pack=evil" }},
		{"base branch that looks like an option", func(c *Config) { c.BaseBranch = "--force" }},
		{"repository that is not an owner/name pair", func(c *Config) { c.Repo = "honeycomb" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			if err := cfg.validate(); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("validate() = %v, want an ErrInvalidRequest", err)
			}
			if _, err := New(cfg, &stubForge{}, &stubGit{}); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("New = %v, want an ErrInvalidRequest", err)
			}
		})
	}
}

func TestCleanupBranchRefusesToDeleteTheBaseBranch(t *testing.T) {
	git := &stubGit{}
	train := newUnitTrain(t, &stubForge{}, git, nil)
	report := StepReport{}

	train.cleanupBranch(context.Background(), Entry{Number: 1, Repo: "honeycomb/test", Branch: "main", BaseBranch: "main"}, &report)
	train.cleanupBranch(context.Background(), Entry{Number: 2, Repo: "honeycomb/test", Branch: "refs/heads/main"}, &report)

	if deletions := git.remoteDeletions(); len(deletions) != 0 {
		t.Fatalf("deleted %v, want the base branch left alone", deletions)
	}
	if len(report.Errors) != 2 {
		t.Fatalf("report.Errors = %v, want the two refusals recorded", report.Errors)
	}
	for _, message := range report.Errors {
		if !strings.Contains(message, "base branch") {
			t.Errorf("report message = %q, want it to name the base branch", message)
		}
	}

	// A feature branch is still cleaned up.
	train.cleanupBranch(context.Background(), Entry{Number: 3, Repo: "honeycomb/test", Branch: "pr-3", BaseBranch: "main"}, &report)
	if deletions := git.remoteDeletions(); len(deletions) != 1 || deletions[0] != "pr-3" {
		t.Fatalf("deleted %v, want pr-3 deleted", deletions)
	}
}

func TestCleanupBranchHonoursTheDeletePolicy(t *testing.T) {
	no := false
	git := &stubGit{}
	train := newUnitTrain(t, &stubForge{}, git, func(cfg *Config) { cfg.DeleteBranchAfterMerge = &no })
	report := StepReport{}
	train.cleanupBranch(context.Background(), Entry{Number: 4, Repo: "honeycomb/test", Branch: "pr-4", BaseBranch: "main"}, &report)
	if deletions := git.remoteDeletions(); len(deletions) != 0 {
		t.Fatalf("deleted %v, want the branch kept when DeleteBranchAfterMerge is false", deletions)
	}
	if len(report.Errors) != 0 {
		t.Errorf("report.Errors = %v, want no complaints", report.Errors)
	}
}

func TestConfigRejectsNegativeBatchAttemptsAndPollInterval(t *testing.T) {
	base := func() Config {
		return Config{
			DataDir: t.TempDir(),
			RepoDir: t.TempDir(),
			Repo:    "honeycomb/test",
		}
	}
	cases := []struct {
		name  string
		patch func(*Config)
	}{
		{"negative MaxBatchSize", func(c *Config) { c.MaxBatchSize = -1 }},
		{"negative MaxAttempts", func(c *Config) { c.MaxAttempts = -1 }},
		{"negative PollInterval", func(c *Config) { c.PollInterval = -time.Second }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base()
			tc.patch(&cfg)
			if _, err := New(cfg, &stubForge{}, &stubGit{}); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("New(%s) error = %v, want ErrInvalidRequest", tc.name, err)
			}
		})
	}
}

func TestMatchesRefDoesNotCollideCustomEntryIDWithLegacyKey(t *testing.T) {
	pr42 := Entry{EntryID: "mt-42-1", Repo: "owner/repo", Number: 42}
	if matchesRef("owner/repo#42", pr42) {
		t.Fatal("entry with non-empty EntryID matched a custom ref equal to its Key")
	}
	if !matchesRef("mt-42-1", pr42) {
		t.Fatal("entry did not match its own EntryID")
	}
	legacy := Entry{Repo: "owner/repo", Number: 42}
	if !matchesRef("owner/repo#42", legacy) {
		t.Fatal("legacy entry without EntryID did not fall back to Key")
	}
}
