package worktree

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func commitOnMain(t *testing.T, repo testRepo, path, content, message string) {
	t.Helper()
	writeFile(t, filepath.Join(repo.work, filepath.FromSlash(path)), content)
	mustGit(t, repo.git, repo.work, "add", "--", path)
	mustGit(t, repo.git, repo.work, "commit", "-m", message)
}

func TestPublishGuardEnforcesConventionalCommitsFromBaseHistory(t *testing.T) {
	repo := newTestRepo(t)
	commitOnMain(t, repo, "workbee/a.go", "package workbee\n", "chore: add workbee package")
	commitOnMain(t, repo, "workbee/b.go", "package workbee\n", "fix: correct typo")
	commitOnMain(t, repo, "workbee/c.go", "package workbee\n", "update notes without a type")
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	writeFile(t, filepath.Join(repo.work, "workbee", "internal", "worktree", "pool.go"), "package worktree\n")

	req := publishRequestFor(repo)
	if err := ValidatePublishRequest(context.Background(), req); err != nil {
		t.Fatalf("ValidatePublishRequest valid request error = %v", err)
	}
	req.CommitMessage = "add warm pool support"
	err := ValidatePublishRequest(context.Background(), req)
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("ValidatePublishRequest error = %v, want GuardError", err)
	}
	found := false
	for _, violation := range guardErr.Violations {
		if violation.Code == CodeCommitConvention && violation.Field == FieldCommitMessage {
			found = true
			if !strings.Contains(violation.Message, "feat(scope): summary") {
				t.Errorf("commit message guidance %q does not include a Conventional Commit example", violation.Message)
			}
		}
	}
	if !found {
		t.Errorf("commit message violation missing: %+v", guardErr.Violations)
	}

	req = publishRequestFor(repo)
	req.PRTitle = "Add warm pool support"
	err = ValidatePublishRequest(context.Background(), req)
	guardErr = nil
	if !errors.As(err, &guardErr) {
		t.Fatalf("ValidatePublishRequest title error = %v, want GuardError", err)
	}
	found = false
	for _, violation := range guardErr.Violations {
		if violation.Code == CodeCommitConvention && violation.Field == FieldPRTitle {
			found = true
			if !strings.Contains(violation.Message, "feat: summary") {
				t.Errorf("title guidance %q does not include a Conventional Commit example", violation.Message)
			}
		}
	}
	if !found {
		t.Errorf("pull request title violation missing: %+v", guardErr.Violations)
	}
}

func TestPublishGuardSkipsConventionalCheckForFreeFormHistory(t *testing.T) {
	repo := newTestRepo(t)
	commitOnMain(t, repo, "docs/a.md", "a\n", "update docs")
	commitOnMain(t, repo, "docs/b.md", "b\n", "fix typo in readme")
	commitOnMain(t, repo, "docs/c.md", "c\n", "tidy structure")
	commitOnMain(t, repo, "docs/d.md", "d\n", "drop unused notes")
	// The history the pull request is judged against is the remote base
	// branch, so the free-form commits have to reach the remote.
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	writeFile(t, filepath.Join(repo.work, "workbee", "internal", "worktree", "pool.go"), "package worktree\n")

	req := publishRequestFor(repo)
	req.CommitMessage = "add warm pool support"
	req.PRTitle = "Add warm pool support"
	if err := ValidatePublishRequest(context.Background(), req); err != nil {
		t.Fatalf("ValidatePublishRequest free-form history error = %v", err)
	}
}

func TestConventionalHistoryIgnoresMergeCommits(t *testing.T) {
	repo := newTestRepo(t)
	commitOnMain(t, repo, "workbee/a.go", "package workbee\n", "chore: add workbee package")
	commitOnMain(t, repo, "workbee/b.go", "package workbee\n", "fix: correct typo")
	mustGit(t, repo.git, repo.work, "checkout", "-b", "side")
	commitOnMain(t, repo, "workbee/side.go", "package workbee\n", "update side file without a type")
	mustGit(t, repo.git, repo.work, "checkout", "main")
	mustGit(t, repo.git, repo.work, "merge", "--no-ff", "-m", "Merge side branch with free form subject", "side")
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	writeFile(t, filepath.Join(repo.work, "workbee", "internal", "worktree", "pool.go"), "package worktree\n")

	req := publishRequestFor(repo)
	req.CommitMessage = "add warm pool support"
	err := ValidatePublishRequest(context.Background(), req)
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("ValidatePublishRequest error = %v, want GuardError", err)
	}
	found := false
	for _, violation := range guardErr.Violations {
		if violation.Code == CodeCommitConvention {
			found = true
		}
	}
	if !found {
		t.Errorf("merge commit subjects must not dilute non-merge history: %+v", guardErr.Violations)
	}
}
