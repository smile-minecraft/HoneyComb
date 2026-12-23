package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func syncCommit(t *testing.T, repo testRepo, path, content, message string) {
	t.Helper()
	writeFile(t, filepath.Join(repo.work, filepath.FromSlash(path)), content)
	mustGit(t, repo.git, repo.work, "add", "--", path)
	mustGit(t, repo.git, repo.work, "commit", "-m", message)
}

func syncInProgress(t *testing.T, repo testRepo) bool {
	t.Helper()
	res, err := repo.git.Run(context.Background(), repo.work, "rev-parse", "--verify", "--quiet", "MERGE_HEAD")
	return err == nil && strings.TrimSpace(res.Stdout) != ""
}

func TestSyncBaseFetchesAndMergesAdvancedBase(t *testing.T) {
	repo := newTestRepo(t)
	mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/sync")
	syncCommit(t, repo, "workbee/feature.go", "package workbee\n", "feat: add feature file")
	mustGit(t, repo.git, repo.work, "checkout", "main")
	syncCommit(t, repo, "workbee/base.txt", "base update\n", "chore: advance base branch")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "feat/sync")

	result, err := SyncBase(context.Background(), SyncBaseRequest{
		RepoRoot:     repo.work,
		WorktreePath: repo.work,
		Git:          repo.git,
	})
	if err != nil {
		t.Fatalf("SyncBase error = %v", err)
	}
	if result.Result != SyncResultMerged || !result.Merged {
		t.Fatalf("SyncBase result = %+v, want merged", result)
	}
	if result.Branch != "feat/sync" || result.BaseBranch != "main" || result.Remote != "origin" {
		t.Errorf("SyncBase branch fields = %+v, want feat/sync merged from origin/main", result)
	}
	if syncInProgress(t, repo) {
		t.Fatal("merge is still in progress after a clean syncBase")
	}
	data, err := os.ReadFile(filepath.Join(repo.work, "workbee", "base.txt"))
	if err != nil || string(data) != "base update\n" {
		t.Fatalf("base file after merge = %q, %v, want merged base content", string(data), err)
	}
	parents := strings.Fields(mustGit(t, repo.git, repo.work, "rev-list", "--parents", "-n", "1", "HEAD"))
	if len(parents) != 3 {
		t.Errorf("merge commit parents = %v, want a two-parent merge", parents)
	}
}

func TestSyncBaseCommitsDirtyWorktreeOnlyWithMessage(t *testing.T) {
	repo := newTestRepo(t)
	mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/sync-dirty")
	writeFile(t, filepath.Join(repo.work, "workbee", "dirty.go"), "package workbee\n")
	before := repo.head(t, repo.work)

	_, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath: repo.work,
		ScopePaths:   []string{"workbee/**"},
		Git:          repo.git,
	})
	if err == nil || !strings.Contains(err.Error(), "commitMessage") {
		t.Fatalf("SyncBase without commitMessage error = %v, want guidance to provide commitMessage", err)
	}
	if after := repo.head(t, repo.work); after != before {
		t.Fatalf("HEAD moved from %s to %s without commitMessage", before, after)
	}
	if _, statErr := os.Stat(filepath.Join(repo.work, "workbee", "dirty.go")); statErr != nil {
		t.Fatalf("dirty file was removed: %v", statErr)
	}

	result, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		ScopePaths:    []string{"workbee/**"},
		CommitMessage: "feat: keep dirty work before syncing",
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("SyncBase with commitMessage error = %v", err)
	}
	if !result.CommitCreated {
		t.Fatalf("result = %+v, want CommitCreated", result)
	}
	if !reflect.DeepEqual(result.StagedFiles, []string{"workbee/dirty.go"}) {
		t.Errorf("StagedFiles = %v, want [workbee/dirty.go]", result.StagedFiles)
	}
	if after := repo.head(t, repo.work); after == before {
		t.Error("HEAD did not advance after committing dirty worktree")
	}
	if result.Result != SyncResultUpToDate {
		t.Errorf("result.Result = %q, want up_to_date when base did not move", result.Result)
	}
	status := mustGit(t, repo.git, repo.work, "status", "--porcelain=v1")
	if status != "" {
		t.Errorf("worktree status after dirty commit = %q, want clean", status)
	}
}

func TestSyncBaseRejectsDirtyArtifactsBeforeCommitting(t *testing.T) {
	repo := newTestRepo(t)
	mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/sync-artifact")
	writeFile(t, filepath.Join(repo.work, "workbee", "node_modules", "pkg", "index.js"), "dep\n")
	before := repo.head(t, repo.work)

	_, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		ScopePaths:    []string{"workbee/**"},
		CommitMessage: "chore: commit everything",
		Git:           repo.git,
	})
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("SyncBase error = %v, want GuardError for the cache artifact", err)
	}
	if !violationHasCode(guardErr.Violations, CodeCacheArtifact) {
		t.Errorf("violations = %+v, want %s", guardErr.Violations, CodeCacheArtifact)
	}
	if after := repo.head(t, repo.work); after != before {
		t.Errorf("HEAD moved from %s to %s despite rejected dirty commit", before, after)
	}
	if _, statErr := os.Stat(filepath.Join(repo.work, "workbee", "node_modules", "pkg", "index.js")); statErr != nil {
		t.Errorf("dirty artifact was removed on rejection: %v", statErr)
	}
}

// conflictedRepo prepares a feature branch whose change conflicts with a newer
// commit on origin/main, leaving the repo on the feature branch.
func conflictedRepo(t *testing.T) testRepo {
	t.Helper()
	repo := newTestRepo(t)
	mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/conflict")
	syncCommit(t, repo, "workbee/conflict.txt", "feature side\n", "feat: add conflicting file")
	mustGit(t, repo.git, repo.work, "checkout", "main")
	syncCommit(t, repo, "workbee/conflict.txt", "base side\n", "chore: change conflicting file on base")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "feat/conflict")
	return repo
}

func TestSyncBaseConflictKeepsMergeAndBlocksPublish(t *testing.T) {
	repo := conflictedRepo(t)
	result, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath: repo.work,
		Git:          repo.git,
	})
	if err != nil {
		t.Fatalf("SyncBase error = %v, want a conflict result", err)
	}
	if result.Result != SyncResultConflicts || !reflect.DeepEqual(result.ConflictFiles, []string{"workbee/conflict.txt"}) {
		t.Fatalf("SyncBase result = %+v, want conflicts on workbee/conflict.txt", result)
	}
	if !syncInProgress(t, repo) {
		t.Fatal("merge state was not preserved after a conflict")
	}

	client := &fakePRClient{}
	before := repo.head(t, repo.work)
	req := publishRequestFor(repo)
	req.HeadBranch = "feat/conflict"
	req.Client = client
	req.ScopePaths = []string{"workbee/**"}
	_, err = PublishPR(context.Background(), req)
	var guardErr *GuardError
	if !errors.As(err, &guardErr) || !violationHasCode(guardErr.Violations, CodeMergeInProgress) {
		t.Fatalf("PublishPR during merge error = %v, want %s violation", err, CodeMergeInProgress)
	}
	if calls := client.snapshot(); len(calls) != 0 {
		t.Errorf("client calls during merge = %v, want none", calls)
	}
	if after := repo.head(t, repo.work); after != before {
		t.Errorf("HEAD moved during rejected publish: %s -> %s", before, after)
	}

	finish, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath: repo.work,
		Action:       SyncActionFinish,
		Git:          repo.git,
	})
	if err != nil {
		t.Fatalf("finish with unresolved conflicts error = %v", err)
	}
	if finish.Result != SyncResultConflicts || !reflect.DeepEqual(finish.ConflictFiles, []string{"workbee/conflict.txt"}) {
		t.Fatalf("finish unresolved result = %+v, want conflicts still reported", finish)
	}
	if !syncInProgress(t, repo) {
		t.Fatal("finish with unresolved conflicts completed the merge")
	}

	// The worker cannot run git add: it edits the file and lists the path.
	writeFile(t, filepath.Join(repo.work, "workbee", "conflict.txt"), "resolved content\n")
	finished, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		Action:        SyncActionFinish,
		ResolvedFiles: []string{"workbee/conflict.txt"},
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("finish resolved error = %v", err)
	}
	if finished.Result != SyncResultFinished || !finished.Merged {
		t.Fatalf("finish resolved = %+v, want finished", finished)
	}
	if !reflect.DeepEqual(finished.ResolvedFiles, []string{"workbee/conflict.txt"}) {
		t.Errorf("ResolvedFiles = %v, want [workbee/conflict.txt]", finished.ResolvedFiles)
	}
	if syncInProgress(t, repo) {
		t.Fatal("merge still in progress after finish")
	}
	data, err := os.ReadFile(filepath.Join(repo.work, "workbee", "conflict.txt"))
	if err != nil || string(data) != "resolved content\n" {
		t.Fatalf("resolved file = %q, %v", string(data), err)
	}
}

func TestSyncBaseAbortRestoresPreMergeAndKeepsLocalWork(t *testing.T) {
	repo := conflictedRepo(t)
	result, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath: repo.work,
		Git:          repo.git,
	})
	if err != nil || result.Result != SyncResultConflicts {
		t.Fatalf("SyncBase merge result = %+v, %v, want conflicts", result, err)
	}
	preMergeHead := mustGit(t, repo.git, repo.work, "rev-parse", "HEAD")
	// Local work that is unrelated to the merge must survive the abort.
	writeFile(t, filepath.Join(repo.work, "README.md"), "# local edit during merge\n")
	writeFile(t, filepath.Join(repo.work, "workbee", "local-notes.txt"), "untracked local note\n")

	aborted, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath: repo.work,
		Action:       SyncActionAbort,
		Git:          repo.git,
	})
	if err != nil {
		t.Fatalf("abort error = %v", err)
	}
	if aborted.Result != SyncResultAborted || aborted.Merged {
		t.Fatalf("abort result = %+v, want aborted", aborted)
	}
	if syncInProgress(t, repo) {
		t.Fatal("merge still in progress after abort")
	}
	if after := repo.head(t, repo.work); after != preMergeHead {
		t.Errorf("HEAD after abort = %s, want pre-merge %s", after, preMergeHead)
	}
	conflict, err := os.ReadFile(filepath.Join(repo.work, "workbee", "conflict.txt"))
	if err != nil || string(conflict) != "feature side\n" {
		t.Errorf("conflict file after abort = %q, %v, want feature side", string(conflict), err)
	}
	readme, err := os.ReadFile(filepath.Join(repo.work, "README.md"))
	if err != nil || string(readme) != "# local edit during merge\n" {
		t.Errorf("local uncommitted edit after abort = %q, %v, want preserved", string(readme), err)
	}
	if notes, err := os.ReadFile(filepath.Join(repo.work, "workbee", "local-notes.txt")); err != nil || string(notes) != "untracked local note\n" {
		t.Errorf("untracked local file after abort = %q, %v, want preserved", string(notes), err)
	}
}
