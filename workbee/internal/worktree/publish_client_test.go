package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestSyncBaseMergeUsesIdentityArgsWithoutGitConfig(t *testing.T) {
	repo := newTestRepo(t)
	mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/identity")
	syncCommit(t, repo, "workbee/feature.go", "package workbee\n", "feat: add feature file")
	mustGit(t, repo.git, repo.work, "checkout", "main")
	syncCommit(t, repo, "workbee/base.txt", "base update\n", "chore: advance base branch")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "feat/identity")
	// No git config identity is available for the merge commit.
	mustGit(t, repo.git, repo.work, "config", "--unset", "user.name")
	mustGit(t, repo.git, repo.work, "config", "--unset", "user.email")
	// Refuse a guessed identity, so the test only passes when the request
	// identity is really used.
	mustGit(t, repo.git, repo.work, "config", "user.useConfigOnly", "true")

	result, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath: repo.work,
		AuthorName:   "Bee Bot",
		AuthorEmail:  "bee@example.test",
		Git:          repo.git,
	})
	if err != nil {
		t.Fatalf("SyncBase error = %v, want a merge commit with the given identity", err)
	}
	if result.Result != SyncResultMerged || !result.Merged {
		t.Fatalf("SyncBase result = %+v, want merged", result)
	}
	got := mustGit(t, repo.git, repo.work, "log", "-1", "--format=%an|%ae|%cn|%ce")
	if got != "Bee Bot|bee@example.test|Bee Bot|bee@example.test" {
		t.Errorf("merge commit identity = %q, want the request identity for author and committer", got)
	}
}

func TestCommitIdentityIsCheckedBeforeAnyCommit(t *testing.T) {
	t.Run("syncBase merge", func(t *testing.T) {
		repo := newTestRepo(t)
		mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/no-identity")
		syncCommit(t, repo, "workbee/feature.go", "package workbee\n", "feat: add feature file")
		mustGit(t, repo.git, repo.work, "checkout", "main")
		syncCommit(t, repo, "workbee/base.txt", "base update\n", "chore: advance base branch")
		mustGit(t, repo.git, repo.work, "push", "origin", "main")
		mustGit(t, repo.git, repo.work, "checkout", "feat/no-identity")
		mustGit(t, repo.git, repo.work, "config", "--unset", "user.name")
		mustGit(t, repo.git, repo.work, "config", "--unset", "user.email")
		mustGit(t, repo.git, repo.work, "config", "user.useConfigOnly", "true")
		head := repo.head(t, repo.work)
		writeFile(t, filepath.Join(repo.work, "workbee", "dirty.go"), "package workbee\n")

		_, err := SyncBase(context.Background(), SyncBaseRequest{
			WorktreePath:  repo.work,
			ScopePaths:    []string{"workbee/**"},
			CommitMessage: "feat: dirty work",
			Git:           repo.git,
		})
		if err == nil || !strings.Contains(err.Error(), "identity") {
			t.Fatalf("SyncBase error = %v, want a missing identity error", err)
		}
		// The message must name a next step the model can actually take: git
		// configuration belongs to the user, not to the worker.
		for _, want := range []string{"user.name", "user.email", "ask the user"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("SyncBase error = %v, want it to tell the model to ask the user to set %s", err, want)
			}
		}
		if after := repo.head(t, repo.work); after != head {
			t.Errorf("HEAD moved from %s to %s without an identity", head, after)
		}
		if syncInProgress(t, repo) {
			t.Error("merge started without a commit identity")
		}
		if data, readErr := os.ReadFile(filepath.Join(repo.work, "workbee", "dirty.go")); readErr != nil || string(data) != "package workbee\n" {
			t.Errorf("dirty file = %q, %v, want it untouched", string(data), readErr)
		}
	})

	t.Run("publishPr", func(t *testing.T) {
		repo, req := newGuardRepo(t)
		mustGit(t, repo.git, repo.work, "config", "--unset", "user.name")
		mustGit(t, repo.git, repo.work, "config", "--unset", "user.email")
		mustGit(t, repo.git, repo.work, "config", "user.useConfigOnly", "true")
		head := repo.head(t, repo.work)
		client := &fakePRClient{}
		req.Client = client

		_, err := PublishPR(context.Background(), req)
		if err == nil || !strings.Contains(err.Error(), "identity") {
			t.Fatalf("PublishPR error = %v, want a missing identity error", err)
		}
		if after := repo.head(t, repo.work); after != head {
			t.Errorf("HEAD moved from %s to %s without an identity", head, after)
		}
		if staged := mustGit(t, repo.git, repo.work, "diff", "--cached", "--name-only"); staged != "" {
			t.Errorf("staged files after a missing identity = %q, want none", staged)
		}
		if calls := client.snapshot(); len(calls) != 0 {
			t.Errorf("client calls = %v, want none before the identity is known", calls)
		}
	})
}

func TestBaseBranchResolutionFailsClosed(t *testing.T) {
	repo, req := newGuardRepo(t)
	// The remote default branch cannot be read from here: the remote is
	// unreachable and the local tracking HEAD is gone.
	mustGit(t, repo.git, repo.work, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	mustGit(t, repo.git, repo.work, "symbolic-ref", "-d", "refs/remotes/origin/HEAD")

	req.BaseBranch = ""
	client := &fakePRClient{}
	req.Client = client
	head := repo.head(t, repo.work)
	_, err := PublishPR(context.Background(), req)
	if err == nil {
		t.Fatal("PublishPR with an unresolvable base branch = nil, want an error")
	}
	if !strings.Contains(err.Error(), "default branch") {
		t.Errorf("error = %v, want it to name the unresolvable default branch", err)
	}
	if strings.Contains(err.Error(), "gitlab") || strings.EqualFold(strings.TrimSpace(err.Error()), "main") {
		t.Errorf("error = %v, want the real reason instead of a guessed branch", err)
	}
	if after := repo.head(t, repo.work); after != head {
		t.Errorf("HEAD moved from %s to %s despite an unresolvable base branch", head, after)
	}
	if calls := client.snapshot(); len(calls) != 0 {
		t.Errorf("client calls = %v, want none", calls)
	}

	// An explicit base branch still fails closed when the remote default
	// branch cannot be verified, instead of assuming main is not protected.
	req.BaseBranch = "main"
	_, err = PublishPR(context.Background(), req)
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("PublishPR error = %v, want a GuardError", err)
	}
	if !violationHasCode(guardErr.Violations, CodeGitFailure) || !strings.Contains(err.Error(), "remote default branch") {
		t.Errorf("violations = %+v, want the unverifiable remote default branch reported", guardErr.Violations)
	}

	// syncBase reports the same reason instead of merging main.
	_, err = SyncBase(context.Background(), SyncBaseRequest{WorktreePath: repo.work, Git: repo.git})
	if err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Errorf("SyncBase error = %v, want the unresolvable default branch reported", err)
	}
	if syncInProgress(t, repo) {
		t.Error("syncBase started a merge with an unresolvable base branch")
	}
}

func TestEmptyBaseBranchResolvesFromRemoteTrackingHead(t *testing.T) {
	repo, req := newGuardRepo(t)
	// With refs/remotes/origin/HEAD present the default resolves without
	// touching the network, even when the remote URL is unreachable.
	mustGit(t, repo.git, repo.work, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	mustGit(t, repo.git, repo.work, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	req.BaseBranch = ""
	probe := newRepoProbe(context.Background(), repo.git, repo.work, req.Remote)
	resolved, err := req.resolved(context.Background(), probe)
	if err != nil {
		t.Fatalf("resolved error = %v, want the tracking default branch", err)
	}
	if resolved.BaseBranch != "main" {
		t.Errorf("resolved BaseBranch = %q, want main from refs/remotes/origin/HEAD", resolved.BaseBranch)
	}
}

func TestPublishPRPreflightFailureLeavesRepositoryUntouched(t *testing.T) {
	repo, req := newGuardRepo(t)
	client := &fakePRClient{preflightErr: errors.New("gh is not logged in")}
	req.Client = client
	head := repo.head(t, repo.work)
	before := mustGit(t, repo.git, repo.work, "status", "--porcelain=v1", "--untracked-files=all")

	_, err := PublishPR(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "gh is not logged in") {
		t.Fatalf("PublishPR error = %v, want the preflight failure", err)
	}
	if after := repo.head(t, repo.work); after != head {
		t.Errorf("HEAD moved from %s to %s despite a failed preflight", head, after)
	}
	if got := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); got != "" {
		t.Errorf("remote branch = %q, want nothing pushed after a failed preflight", got)
	}
	if after := mustGit(t, repo.git, repo.work, "status", "--porcelain=v1", "--untracked-files=all"); after != before {
		t.Errorf("worktree status = %q, want the unchanged %q", after, before)
	}
	if client.preflightCalls != 1 {
		t.Errorf("preflight calls = %d, want 1", client.preflightCalls)
	}
	if calls := client.snapshot(); !reflect.DeepEqual(calls, []string{"preflight"}) {
		t.Errorf("client calls = %v, want only the preflight before any pull request call", calls)
	}
}

func TestPublishPreviewReportsPreflightFailure(t *testing.T) {
	repo, req := newGuardRepo(t)
	client := &fakePRClient{preflightErr: errors.New("remote origin is not a GitHub remote")}
	req.Client = client
	req.Preview = true
	head := repo.head(t, repo.work)

	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("preview error = %v", err)
	}
	if result.Ready || !result.Preview {
		t.Fatalf("preview result = %+v, want a not ready preview", result)
	}
	var found *GuardViolation
	for index, violation := range result.Violations {
		if violation.Code == CodePullRequestClient {
			found = &result.Violations[index]
		}
	}
	if found == nil || !strings.Contains(found.Message, "not a GitHub remote") {
		t.Fatalf("violations = %+v, want %s with the preflight reason", result.Violations, CodePullRequestClient)
	}
	if after := repo.head(t, repo.work); after != head {
		t.Errorf("HEAD moved from %s to %s during a preview", head, after)
	}
	if calls := client.snapshot(); !reflect.DeepEqual(calls, []string{"preflight"}) {
		t.Errorf("client calls = %v, want only the preflight in a preview", calls)
	}
}

func TestPublishPRPreflightsOncePerPublish(t *testing.T) {
	cases := []struct {
		name      string
		existing  *PR
		wantCalls []string
	}{
		{
			name:      "create",
			wantCalls: []string{"preflight", "find:" + publishRequestBranch, "create"},
		},
		{
			name:      "update draft",
			existing:  &PR{ID: "pr-7", Branch: publishRequestBranch, Draft: true},
			wantCalls: []string{"preflight", "find:" + publishRequestBranch, "mark_ready:pr-7", "update:pr-7"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, req := newGuardRepo(t)
			client := &fakePRClient{existing: tc.existing}
			req.Client = client
			if _, err := PublishPR(context.Background(), req); err != nil {
				t.Fatalf("PublishPR error = %v", err)
			}
			if client.preflightCalls != 1 {
				t.Errorf("preflight calls = %d, want exactly one per publish", client.preflightCalls)
			}
			if calls := client.snapshot(); !reflect.DeepEqual(calls, tc.wantCalls) {
				t.Errorf("client calls = %v, want %v", calls, tc.wantCalls)
			}
		})
	}
}

func TestStageChangesUsesLiteralPathspecs(t *testing.T) {
	repo := newTestRepo(t)
	writeFile(t, filepath.Join(repo.work, "workbee", "[ab].txt"), "bracketed\n")
	writeFile(t, filepath.Join(repo.work, "workbee", "a.txt"), "not approved\n")
	names := []string{"workbee/[ab].txt"}
	if runtime.GOOS != "windows" {
		writeFile(t, filepath.Join(repo.work, "workbee", "*.txt"), "starred\n")
		names = append(names, "workbee/*.txt")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			staged, err := stageChanges(context.Background(), repo.git, repo.work, []string{name})
			if err != nil {
				t.Fatalf("stageChanges error = %v", err)
			}
			if !reflect.DeepEqual(staged, []string{name}) {
				t.Errorf("staged = %v, want only %q", staged, name)
			}
			status := mustGit(t, repo.git, repo.work, "status", "--porcelain=v1", "--untracked-files=all")
			if !strings.Contains(status, "?? workbee/a.txt") {
				t.Errorf("status = %q, want workbee/a.txt still untracked", status)
			}
			// Leave the index clean for the next case.
			mustGit(t, repo.git, repo.work, "reset", "-q", "HEAD", "--", name)
		})
	}
}

func TestStageChangesRejectsUnexpectedStagedPaths(t *testing.T) {
	repo := newTestRepo(t)
	writeFile(t, filepath.Join(repo.work, "workbee", "[ab].txt"), "bracketed\n")
	writeFile(t, filepath.Join(repo.work, "workbee", "extra.txt"), "already staged\n")
	mustGit(t, repo.git, repo.work, "add", "--", "workbee/extra.txt")

	_, err := stageChanges(context.Background(), repo.git, repo.work, []string{"workbee/[ab].txt"})
	if err == nil || !strings.Contains(err.Error(), "workbee/extra.txt") {
		t.Fatalf("stageChanges error = %v, want the unexpected staged path reported", err)
	}
	if staged := mustGit(t, repo.git, repo.work, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("staged after rejection = %q, want the index restored", staged)
	}
	if _, statErr := os.Stat(filepath.Join(repo.work, "workbee", "extra.txt")); statErr != nil {
		t.Errorf("extra.txt was deleted during the rollback: %v", statErr)
	}
}
