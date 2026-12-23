package worktree

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// countingGit records every git invocation so a test can prove which commands a
// publish ran.
type countingGit struct {
	inner GitRunner
	mu    sync.Mutex
	calls [][]string
}

func (c *countingGit) Run(ctx context.Context, dir string, args ...string) (GitResult, error) {
	c.record(args)
	return c.inner.Run(ctx, dir, args...)
}

// RunWithEnv implements GitEnvRunner so the candidate index lookups still run
// through the counting wrapper.
func (c *countingGit) RunWithEnv(ctx context.Context, dir string, env []string, args ...string) (GitResult, error) {
	c.record(args)
	if runner, ok := c.inner.(GitEnvRunner); ok {
		return runner.RunWithEnv(ctx, dir, env, args...)
	}
	return c.inner.Run(ctx, dir, args...)
}

// record keeps one invocation for the ls-remote assertions.
func (c *countingGit) record(args []string) {
	c.mu.Lock()
	c.calls = append(c.calls, append([]string(nil), args...))
	c.mu.Unlock()
}

// count reports how many recorded invocations start with prefix.
func (c *countingGit) count(prefix ...string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := 0
	for _, call := range c.calls {
		if len(call) < len(prefix) {
			continue
		}
		matched := true
		for index, want := range prefix {
			if call[index] != want {
				matched = false
				break
			}
		}
		if matched {
			total++
		}
	}
	return total
}

// backslashFileNameCases returns the file names the platform can create. A
// backslash is an ordinary file name character on macOS and Linux, where
// "workbee\evil.txt" in the repository root must stay out of a "workbee/**"
// scope, but a separator on Windows, where that name cannot exist at all.
func backslashFileNameCases() []struct {
	name       string
	outOfScope bool
} {
	cases := []struct {
		name       string
		outOfScope bool
	}{
		{"workbee/inside.md", false},
	}
	if runtime.GOOS != "windows" {
		cases = append(cases, struct {
			name       string
			outOfScope bool
		}{"workbee\\evil.txt", true})
	}
	return cases
}

func TestBackslashFileNameCannotPassAsScopedPath(t *testing.T) {
	for _, tc := range backslashFileNameCases() {
		t.Run(tc.name, func(t *testing.T) {
			repo, req := newGuardRepo(t)
			writeFile(t, filepath.Join(repo.work, tc.name), "contents\n")
			req.Preview = true

			result, err := PublishPR(context.Background(), req)
			if err != nil {
				t.Fatalf("preview: %v", err)
			}
			listed := false
			for _, file := range result.Files {
				if file.Path == tc.name {
					listed = true
				}
			}
			if !listed {
				t.Fatalf("preview files = %+v, want the file %q listed verbatim", result.Files, tc.name)
			}
			outOfScope := false
			for _, violation := range result.Violations {
				if violation.Code == CodeOutOfScope && violation.Path == tc.name {
					outOfScope = true
				}
			}
			if outOfScope != tc.outOfScope {
				t.Errorf("out of scope violation for %q = %v, want %v (violations = %+v)", tc.name, outOfScope, tc.outOfScope, result.Violations)
			}
		})
	}
}

func TestCommittedRenameOutsideScopeIsReported(t *testing.T) {
	repo, req := newGuardRepo(t)
	mustGit(t, repo.git, repo.work, "mv", "README.md", "workbee/README.md")
	mustGit(t, repo.git, repo.work, "commit", "-m", "docs(workbee): move the readme")
	req.Preview = true

	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	deleted := false
	for _, file := range result.Files {
		if file.Path == "README.md" && file.Status == "D" {
			deleted = true
		}
	}
	if !deleted {
		t.Errorf("preview files = %+v, want the committed rename source README.md reported as deleted", result.Files)
	}
	if !violationHasCode(result.Violations, CodeOutOfScope) {
		t.Errorf("violations = %+v, want the rename source reported as out of scope", result.Violations)
	}
}

func TestCommittedRenameCannotSmuggleLargeBinaryIntoScope(t *testing.T) {
	repo, req := newGuardRepo(t)
	// The large binary exists in the base branch, outside the scope.
	mustGit(t, repo.git, repo.work, "checkout", "main")
	writeFile(t, filepath.Join(repo.work, "tools", "blob.bin"), string(bytes.Repeat([]byte("x"), 2<<20)))
	mustGit(t, repo.git, repo.work, "add", "--", "tools/blob.bin")
	mustGit(t, repo.git, repo.work, "commit", "-m", "chore: seed a large blob")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", publishRequestBranch)
	// Fast forward onto the base branch so the branch already holds the blob
	// and the commit is a rename of a file that exists in the base branch.
	mustGit(t, repo.git, repo.work, "merge", "--ff-only", "main")
	mustGit(t, repo.git, repo.work, "mv", "tools/blob.bin", "workbee/blob.bin")
	mustGit(t, repo.git, repo.work, "commit", "-m", "refactor(workbee): move the blob into the scope")
	req.Preview = true

	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	oversized := false
	for _, violation := range result.Violations {
		if violation.Code == CodeOversizedFile && violation.Path == "workbee/blob.bin" {
			oversized = true
		}
	}
	if !oversized {
		t.Errorf("violations = %+v, want the renamed in binary checked as a new file", result.Violations)
	}
	renamedIn := false
	for _, file := range result.Files {
		if file.Path == "workbee/blob.bin" && file.New {
			renamedIn = true
		}
	}
	if !renamedIn {
		t.Errorf("preview files = %+v, want the renamed in binary listed as a new file", result.Files)
	}
	removed := false
	for _, file := range result.Files {
		if file.Path == "tools/blob.bin" && file.Status == "D" {
			removed = true
		}
	}
	if !removed {
		t.Errorf("preview files = %+v, want the rename source tools/blob.bin listed as deleted", result.Files)
	}
}

func TestStageChangesKeepsBothSidesOfARename(t *testing.T) {
	repo := newTestRepo(t)
	if err := os.MkdirAll(filepath.Join(repo.work, "workbee"), 0o750); err != nil {
		t.Fatalf("create directory: %v", err)
	}
	if err := os.Rename(filepath.Join(repo.work, "README.md"), filepath.Join(repo.work, "workbee", "README.md")); err != nil {
		t.Fatalf("rename file: %v", err)
	}
	staged, err := stageChanges(context.Background(), repo.git, repo.work, []string{"README.md", "workbee/README.md"})
	if err != nil {
		t.Fatalf("stage changes: %v", err)
	}
	want := []string{"README.md", "workbee/README.md"}
	if !reflect.DeepEqual(staged, want) {
		t.Errorf("staged = %v, want %v so the removed source is checked too", staged, want)
	}
}

func TestListedFilesMustStayInsideTheRepository(t *testing.T) {
	repo, req := newGuardRepo(t)
	if err := os.MkdirAll(filepath.Join(repo.work, "workbee"), 0o750); err != nil {
		t.Fatalf("create directory: %v", err)
	}
	writeFile(t, filepath.Join(repo.work, "workbee", "notes.md"), "notes\n")
	req.Files = []string{"../evil.txt", "/etc/passwd", "./workbee/./notes.md"}

	preview, err := PublishPR(context.Background(), withPreview(req))
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	invalid := map[string]bool{}
	for _, violation := range preview.Violations {
		if violation.Code == CodeInvalidPath {
			invalid[violation.Path] = true
		}
	}
	for _, rejected := range []string{"../evil.txt", "/etc/passwd"} {
		if !invalid[rejected] {
			t.Errorf("preview violations = %+v, want %q rejected as an invalid path", preview.Violations, rejected)
		}
	}
	if invalid["./workbee/./notes.md"] {
		t.Errorf("preview violations = %+v, want the relative ./workbee/./notes.md cleaned instead of rejected", preview.Violations)
	}
	if !hasPublishFilePath(preview.Files, "workbee/notes.md") {
		t.Errorf("preview files = %+v, want the cleaned path workbee/notes.md", preview.Files)
	}

	req.Client = &fakePRClient{}
	_, err = PublishPR(context.Background(), req)
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("publish error = %v, want a GuardError", err)
	}
	publishInvalid := map[string]bool{}
	for _, violation := range guardErr.Violations {
		if violation.Code == CodeInvalidPath {
			publishInvalid[violation.Path] = true
		}
	}
	for _, rejected := range []string{"../evil.txt", "/etc/passwd"} {
		if !publishInvalid[rejected] {
			t.Errorf("publish violations = %+v, want %q rejected as an invalid path", guardErr.Violations, rejected)
		}
	}
}

func TestListedFilesUseTheirRealGitState(t *testing.T) {
	t.Run("ignored file is checked as a new file", func(t *testing.T) {
		repo, req := newGuardRepo(t)
		writeFile(t, filepath.Join(repo.work, "workbee", ".gitignore"), "ignored.bin\n")
		writeFile(t, filepath.Join(repo.work, "workbee", "ignored.bin"), string(bytes.Repeat([]byte("x"), 2<<20)))
		req.Files = []string{"workbee/ignored.bin"}
		req.Preview = true

		result, err := PublishPR(context.Background(), req)
		if err != nil {
			t.Fatalf("preview: %v", err)
		}
		oversized := false
		for _, violation := range result.Violations {
			if violation.Code == CodeOversizedFile && violation.Path == "workbee/ignored.bin" {
				oversized = true
			}
		}
		if !oversized {
			t.Errorf("violations = %+v, want the listed ignored file checked as new", result.Violations)
		}
	})

	t.Run("tracked file is not a new file", func(t *testing.T) {
		repo, req := newGuardRepo(t)
		// The file is tracked in the base branch, so the change list is clean
		// and only the explicit Files entry names it.
		mustGit(t, repo.git, repo.work, "checkout", "main")
		writeFile(t, filepath.Join(repo.work, "workbee", "seeded.txt"), "seeded\n")
		mustGit(t, repo.git, repo.work, "add", "--", "workbee/seeded.txt")
		mustGit(t, repo.git, repo.work, "commit", "-m", "chore(workbee): seed a tracked file")
		mustGit(t, repo.git, repo.work, "push", "origin", "main")
		mustGit(t, repo.git, repo.work, "checkout", publishRequestBranch)
		mustGit(t, repo.git, repo.work, "merge", "--ff-only", "main")
		req.Files = []string{"workbee/seeded.txt"}
		req.Preview = true

		result, err := PublishPR(context.Background(), req)
		if err != nil {
			t.Fatalf("preview: %v", err)
		}
		for _, file := range result.Files {
			if file.Path == "workbee/seeded.txt" && file.New {
				t.Errorf("preview files = %+v, want the tracked file reported as a modification", result.Files)
			}
		}
	})
}

func TestExplicitBaseBranchNeverQueriesTheRemote(t *testing.T) {
	t.Run("tracking ref present", func(t *testing.T) {
		repo, req := newGuardRepo(t)
		req.BaseBranch = "main"
		counting := &countingGit{inner: repo.git}
		req.Git = counting
		req.Client = &fakePRClient{}

		if _, err := PublishPR(context.Background(), req); err != nil {
			t.Fatalf("publish: %v", err)
		}
		if got := counting.count("ls-remote"); got != 0 {
			t.Errorf("ls-remote calls = %d, want none when baseBranch is given", got)
		}
	})

	t.Run("tracking ref missing fails closed without the network", func(t *testing.T) {
		repo, req := newGuardRepo(t)
		req.BaseBranch = "main"
		mustGit(t, repo.git, repo.work, "symbolic-ref", "-d", "refs/remotes/origin/HEAD")
		counting := &countingGit{inner: repo.git}
		req.Git = counting
		req.Client = &fakePRClient{}

		_, err := PublishPR(context.Background(), req)
		var guardErr *GuardError
		if !errors.As(err, &guardErr) {
			t.Fatalf("publish error = %v, want a GuardError", err)
		}
		if !violationHasCode(guardErr.Violations, CodeGitFailure) || !strings.Contains(err.Error(), "remote default branch") {
			t.Errorf("violations = %+v, want the unverifiable remote default branch reported", guardErr.Violations)
		}
		if got := counting.count("ls-remote"); got != 0 {
			t.Errorf("ls-remote calls = %d, want none when baseBranch is given", got)
		}
	})
}

func TestBranchNamesStartingWithDashAreRejected(t *testing.T) {
	repo, req := newGuardRepo(t)
	req.Preview = true
	req.HeadBranch = "--upload-pack=touch /tmp/pwned"
	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !violationHasCode(result.Violations, CodeInvalidBranch) {
		t.Errorf("violations = %+v, want a head branch starting with a dash rejected", result.Violations)
	}

	req.HeadBranch = publishRequestBranch
	req.BaseBranch = "--upload-pack=touch /tmp/pwned"
	result, err = PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !violationHasCode(result.Violations, CodeInvalidBranch) {
		t.Errorf("violations = %+v, want a base branch starting with a dash rejected", result.Violations)
	}

	_, err = SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath: repo.work,
		BaseBranch:   "--upload-pack=touch /tmp/pwned",
		Git:          repo.git,
	})
	if err == nil || !strings.Contains(err.Error(), "dash") {
		t.Errorf("SyncBase error = %v, want the dashed base branch rejected", err)
	}
}

// withPreview returns a copy of req that only runs the guardrails.
func withPreview(req PublishRequest) PublishRequest {
	req.Preview = true
	return req
}
