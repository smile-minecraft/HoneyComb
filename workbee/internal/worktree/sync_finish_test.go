package worktree

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// mergeConflict runs the syncBase merge action and fails when it does not end
// in conflicts.
func mergeConflict(t *testing.T, repo testRepo, scopes ...string) *SyncBaseResult {
	t.Helper()
	result, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath: repo.work,
		ScopePaths:   scopes,
		Git:          repo.git,
	})
	if err != nil {
		t.Fatalf("SyncBase merge error = %v, want conflicts", err)
	}
	if result.Result != SyncResultConflicts {
		t.Fatalf("SyncBase merge result = %+v, want conflicts", result)
	}
	return result
}

func TestSyncBaseFinishResolvedFilesThenPublishes(t *testing.T) {
	repo := conflictedRepo(t)
	mergeConflict(t, repo, "workbee/**")
	// The worker only has file tools: it edits the file and lists the path.
	writeFile(t, filepath.Join(repo.work, "workbee", "conflict.txt"), "feature and base\n")

	finished, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		Action:        SyncActionFinish,
		ResolvedFiles: []string{"workbee/conflict.txt"},
		ScopePaths:    []string{"workbee/**"},
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("SyncBase finish error = %v", err)
	}
	if finished.Result != SyncResultFinished || !finished.Merged {
		t.Fatalf("finish result = %+v, want finished", finished)
	}
	if !reflect.DeepEqual(finished.ResolvedFiles, []string{"workbee/conflict.txt"}) {
		t.Errorf("ResolvedFiles = %v, want [workbee/conflict.txt]", finished.ResolvedFiles)
	}
	if syncInProgress(t, repo) {
		t.Fatal("merge still in progress after finish")
	}
	if got := mustGit(t, repo.git, repo.work, "show", "HEAD:workbee/conflict.txt"); got != "feature and base" {
		t.Errorf("merge commit workbee/conflict.txt = %q, want the resolved content", got)
	}

	client := &fakePRClient{}
	req := publishRequestFor(repo)
	req.HeadBranch = "feat/conflict"
	req.ScopePaths = []string{"workbee/**"}
	req.Client = client
	published, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("PublishPR after finish error = %v", err)
	}
	if !published.Pushed || published.Action != ActionCreated {
		t.Fatalf("publish result = %+v, want a pushed pull request", published)
	}
	if got := repo.remoteRef(t, "refs/heads/feat/conflict"); got != published.CommitSHA {
		t.Errorf("remote branch = %q, want %s", got, published.CommitSHA)
	}
	if len(client.created) != 1 {
		t.Errorf("created pull requests = %d, want 1", len(client.created))
	}
}

func TestSyncBaseFinishNeedsEveryConflictedPath(t *testing.T) {
	repo := conflictedRepo(t)
	mergeConflict(t, repo, "workbee/**")
	head := repo.head(t, repo.work)
	writeFile(t, filepath.Join(repo.work, "workbee", "conflict.txt"), "resolved content\n")

	// Listing a clean, unrelated path does not resolve the conflict.
	result, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		Action:        SyncActionFinish,
		ResolvedFiles: []string{"README.md"},
		ScopePaths:    []string{"workbee/**"},
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("finish error = %v", err)
	}
	if result.Result != SyncResultConflicts || !reflect.DeepEqual(result.ConflictFiles, []string{"workbee/conflict.txt"}) {
		t.Fatalf("finish result = %+v, want the missing conflicted path listed", result)
	}
	if !syncInProgress(t, repo) || repo.head(t, repo.work) != head {
		t.Fatal("finish moved HEAD or closed the merge without the conflicted path")
	}
	if stale := mustGit(t, repo.git, repo.work, "diff", "--cached", "--name-only"); strings.Contains(stale, "README.md") {
		t.Errorf("finish staged %q for an unrelated listed path, want the unrelated path unscanned", stale)
	}
}

func TestSyncBaseFinishReportsDirtyListedFilesAsUnlisted(t *testing.T) {
	repo := conflictedRepo(t)
	mergeConflict(t, repo, "workbee/**")
	writeFile(t, filepath.Join(repo.work, "workbee", "conflict.txt"), "resolved content\n")
	// A listed path that never conflicted stays out of the merge commit, so it
	// must still be reported as left out.
	dirty := filepath.Join(repo.work, "workbee", "extra.txt")
	writeFile(t, dirty, "dirty work in progress\n")

	finished, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		Action:        SyncActionFinish,
		ResolvedFiles: []string{"workbee/conflict.txt", "workbee/extra.txt"},
		ScopePaths:    []string{"workbee/**"},
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("finish error = %v", err)
	}
	if finished.Result != SyncResultFinished {
		t.Fatalf("finish result = %+v, want finished", finished)
	}
	if !reflect.DeepEqual(finished.UnlistedChanges, []string{"workbee/extra.txt"}) {
		t.Errorf("UnlistedChanges = %v, want [workbee/extra.txt]", finished.UnlistedChanges)
	}
	if committed := mustGit(t, repo.git, repo.work, "show", "--name-only", "--pretty=format:", "HEAD"); strings.Contains(committed, "extra.txt") {
		t.Errorf("merge commit files = %q, want the non conflicted dirty file left out", committed)
	}
	if _, err := os.Stat(dirty); err != nil {
		t.Errorf("dirty file was removed: %v", err)
	}
}

func TestSyncBaseFinishRejectsConflictMarkers(t *testing.T) {
	repo := conflictedRepo(t)
	mergeConflict(t, repo, "workbee/**")
	path := filepath.Join(repo.work, "workbee", "conflict.txt")
	head := repo.head(t, repo.work)

	writeFile(t, path, "<<<<<<< HEAD\nfeature\n=======\nbase\n>>>>>>> origin/main\n")
	marked, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		Action:        SyncActionFinish,
		ResolvedFiles: []string{"workbee/conflict.txt"},
		ScopePaths:    []string{"workbee/**"},
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("finish with markers error = %v", err)
	}
	if marked.Result != SyncResultConflicts || !reflect.DeepEqual(marked.ConflictFiles, []string{"workbee/conflict.txt"}) {
		t.Fatalf("finish with markers = %+v, want the marked file reported", marked)
	}
	if !syncInProgress(t, repo) || repo.head(t, repo.work) != head {
		t.Fatal("finish completed the merge although conflict markers remained")
	}

	// A lone "=======" heading underline and an unpaired opening marker are
	// not conflicts.
	writeFile(t, path, "Heading\n=======\n<<<<<<< unpaired line\nresolved\n")
	accepted, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		Action:        SyncActionFinish,
		ResolvedFiles: []string{"workbee/conflict.txt"},
		ScopePaths:    []string{"workbee/**"},
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("finish with unpaired marker error = %v", err)
	}
	if accepted.Result != SyncResultFinished {
		t.Fatalf("finish with unpaired marker = %+v, want finished", accepted)
	}
}

func TestSyncBaseFinishIgnoresBaseBranchConflictLikeContent(t *testing.T) {
	repo := newTestRepo(t)
	mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/docs")
	syncCommit(t, repo, "workbee/conflict.txt", "feature side\n", "feat: change conflicting file")
	mustGit(t, repo.git, repo.work, "checkout", "main")
	syncCommit(t, repo, "workbee/conflict.txt", "base side\n", "chore: change conflicting file on base")
	// A Markdown heading underline and an unpaired opening marker arrive from
	// the base branch and must never block finish.
	writeFile(t, filepath.Join(repo.work, "docs", "guide.md"), "Guide\n=======\nBody\n")
	writeFile(t, filepath.Join(repo.work, "docs", "notes.md"), "<<<<<<< heading\nnot a conflict\n")
	mustGit(t, repo.git, repo.work, "add", "--", "docs/guide.md", "docs/notes.md")
	mustGit(t, repo.git, repo.work, "commit", "-m", "docs: add guide with heading underline")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "feat/docs")

	mergeConflict(t, repo, "workbee/**", "docs/**")
	writeFile(t, filepath.Join(repo.work, "workbee", "conflict.txt"), "Resolved\n=======\nBody\n")
	finished, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		Action:        SyncActionFinish,
		ResolvedFiles: []string{"workbee/conflict.txt"},
		ScopePaths:    []string{"workbee/**", "docs/**"},
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("finish error = %v", err)
	}
	if finished.Result != SyncResultFinished || !finished.Merged {
		t.Fatalf("finish result = %+v, want finished despite base branch content with =======", finished)
	}
	if got := mustGit(t, repo.git, repo.work, "show", "HEAD:docs/notes.md"); got != "<<<<<<< heading\nnot a conflict" {
		t.Errorf("docs/notes.md in the merge commit = %q, want the base branch content", got)
	}
}

func TestSyncBaseFinishSeparatesOutOfScopeConflicts(t *testing.T) {
	repo := conflictedRepo(t)
	result := mergeConflict(t, repo, "docs/**")
	if len(result.ConflictFiles) != 0 {
		t.Errorf("ConflictFiles = %v, want none inside the docs scope", result.ConflictFiles)
	}
	if !reflect.DeepEqual(result.OutOfScopeConflictFiles, []string{"workbee/conflict.txt"}) {
		t.Fatalf("OutOfScopeConflictFiles = %v, want [workbee/conflict.txt]", result.OutOfScopeConflictFiles)
	}

	// A missing resolution outside the scope is reported as out of scope too.
	writeFile(t, filepath.Join(repo.work, "workbee", "conflict.txt"), "resolved\n")
	outOfScopeFinish, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath: repo.work,
		Action:       SyncActionFinish,
		ScopePaths:   []string{"docs/**"},
		Git:          repo.git,
	})
	if err != nil {
		t.Fatalf("finish error = %v", err)
	}
	if len(outOfScopeFinish.ConflictFiles) != 0 {
		t.Errorf("finish ConflictFiles = %v, want none inside the docs scope", outOfScopeFinish.ConflictFiles)
	}
	if !reflect.DeepEqual(outOfScopeFinish.OutOfScopeConflictFiles, []string{"workbee/conflict.txt"}) {
		t.Errorf("finish OutOfScopeConflictFiles = %v, want [workbee/conflict.txt]", outOfScopeFinish.OutOfScopeConflictFiles)
	}

	// The same conflict inside the declared scope is reported as a conflict
	// file the worker can resolve.
	inScopeRepo := conflictedRepo(t)
	inScope := mergeConflict(t, inScopeRepo, "workbee/**")
	if !reflect.DeepEqual(inScope.ConflictFiles, []string{"workbee/conflict.txt"}) {
		t.Errorf("ConflictFiles = %v, want [workbee/conflict.txt] in scope", inScope.ConflictFiles)
	}
	if len(inScope.OutOfScopeConflictFiles) != 0 {
		t.Errorf("OutOfScopeConflictFiles = %v, want none", inScope.OutOfScopeConflictFiles)
	}
}

// modifyDeleteRepo prepares a branch whose file was modified locally and
// deleted on origin/main, which leaves a modify/delete conflict without markers.
func modifyDeleteRepo(t *testing.T) testRepo {
	t.Helper()
	repo := newTestRepo(t)
	syncCommit(t, repo, "workbee/doc.txt", "original\n", "chore: add doc")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/md")
	syncCommit(t, repo, "workbee/doc.txt", "modified locally\n", "feat: modify doc")
	mustGit(t, repo.git, repo.work, "checkout", "main")
	mustGit(t, repo.git, repo.work, "rm", "--", "workbee/doc.txt")
	mustGit(t, repo.git, repo.work, "commit", "-m", "chore: delete doc on base")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "feat/md")
	return repo
}

func TestSyncBaseFinishResolvesModifyDeleteConflicts(t *testing.T) {
	t.Run("keep the modified file", func(t *testing.T) {
		repo := modifyDeleteRepo(t)
		mergeConflict(t, repo, "workbee/**")
		writeFile(t, filepath.Join(repo.work, "workbee", "doc.txt"), "kept\n")
		finished, err := SyncBase(context.Background(), SyncBaseRequest{
			WorktreePath:  repo.work,
			Action:        SyncActionFinish,
			ResolvedFiles: []string{"workbee/doc.txt"},
			ScopePaths:    []string{"workbee/**"},
			Git:           repo.git,
		})
		if err != nil {
			t.Fatalf("finish error = %v", err)
		}
		if finished.Result != SyncResultFinished {
			t.Fatalf("finish result = %+v, want finished", finished)
		}
		if got := mustGit(t, repo.git, repo.work, "show", "HEAD:workbee/doc.txt"); got != "kept" {
			t.Errorf("merge commit doc.txt = %q, want kept", got)
		}
	})

	t.Run("accept the deletion", func(t *testing.T) {
		repo := modifyDeleteRepo(t)
		mergeConflict(t, repo, "workbee/**")
		if err := os.Remove(filepath.Join(repo.work, "workbee", "doc.txt")); err != nil {
			t.Fatalf("remove doc.txt: %v", err)
		}
		finished, err := SyncBase(context.Background(), SyncBaseRequest{
			WorktreePath:  repo.work,
			Action:        SyncActionFinish,
			ResolvedFiles: []string{"workbee/doc.txt"},
			ScopePaths:    []string{"workbee/**"},
			Git:           repo.git,
		})
		if err != nil {
			t.Fatalf("finish error = %v", err)
		}
		if finished.Result != SyncResultFinished {
			t.Fatalf("finish result = %+v, want finished", finished)
		}
		if _, err := tryGit(t, repo.git, repo.work, "cat-file", "-e", "HEAD:workbee/doc.txt"); err == nil {
			t.Error("workbee/doc.txt is still in the merge commit, want the deletion accepted")
		}
	})
}

func TestSyncBaseFinishResolvesBinaryConflicts(t *testing.T) {
	repo := newTestRepo(t)
	path := "workbee/data.bin"
	writeFile(t, filepath.Join(repo.work, filepath.FromSlash(path)), "\x00base\x01\n")
	mustGit(t, repo.git, repo.work, "add", "--", path)
	mustGit(t, repo.git, repo.work, "commit", "-m", "chore: add binary fixture")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/bin")
	writeFile(t, filepath.Join(repo.work, filepath.FromSlash(path)), "\x00feature\x01\n")
	syncCommit(t, repo, path, "\x00feature\x01\n", "feat: change binary fixture")
	mustGit(t, repo.git, repo.work, "checkout", "main")
	syncCommit(t, repo, path, "\x00base side\x01\n", "chore: change binary fixture on base")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "feat/bin")

	mergeConflict(t, repo, "workbee/**")
	writeFile(t, filepath.Join(repo.work, filepath.FromSlash(path)), "\x00resolved\x01\n")
	finished, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		Action:        SyncActionFinish,
		ResolvedFiles: []string{path},
		ScopePaths:    []string{"workbee/**"},
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("finish error = %v", err)
	}
	if finished.Result != SyncResultFinished {
		t.Fatalf("finish result = %+v, want a binary conflict resolved by listing it", finished)
	}
	res, err := repo.git.Run(context.Background(), repo.work, "show", "HEAD:"+path)
	if err != nil {
		t.Fatalf("read committed binary: %v", err)
	}
	if res.Stdout != "\x00resolved\x01\n" {
		t.Errorf("committed binary = %q, want the resolved bytes", res.Stdout)
	}
}

// A conflict without markers must not be settled by a worker whose scope does
// not cover the path, even when the path is listed as resolved.
func TestSyncBaseFinishRefusesListedOutOfScopeConflicts(t *testing.T) {
	repo := modifyDeleteRepo(t)
	unmerged := mergeConflict(t, repo, "docs/**").OutOfScopeConflictFiles
	if len(unmerged) == 0 {
		t.Fatal("the fixture produced no conflict outside the scope")
	}
	before, err := headCommit(context.Background(), repo.git, repo.work)
	if err != nil {
		t.Fatal(err)
	}
	finished, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		Action:        SyncActionFinish,
		ResolvedFiles: unmerged,
		ScopePaths:    []string{"docs/**"},
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("finish error = %v", err)
	}
	if finished.Result != SyncResultConflicts || !reflect.DeepEqual(finished.OutOfScopeConflictFiles, unmerged) {
		t.Fatalf("finish result = %+v, want the conflict refused as outside the scope", finished)
	}
	after, err := headCommit(context.Background(), repo.git, repo.work)
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("HEAD moved from %s to %s, want no merge commit", before, after)
	}
}

func TestSyncBaseFinishLeavesUnlistedChangesOutOfMergeCommit(t *testing.T) {
	repo := conflictedRepo(t)
	mergeConflict(t, repo, "workbee/**")
	writeFile(t, filepath.Join(repo.work, "workbee", "conflict.txt"), "resolved content\n")
	// Other worktree changes must never ride along into the merge commit.
	writeFile(t, filepath.Join(repo.work, "workbee", "scratch.txt"), "unlisted\n")
	writeFile(t, filepath.Join(repo.work, "README.md"), "# local edit\n")

	finished, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		Action:        SyncActionFinish,
		ResolvedFiles: []string{"workbee/conflict.txt"},
		ScopePaths:    []string{"workbee/**"},
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("finish error = %v", err)
	}
	if finished.Result != SyncResultFinished {
		t.Fatalf("finish result = %+v, want finished", finished)
	}
	if _, err := tryGit(t, repo.git, repo.work, "cat-file", "-e", "HEAD:workbee/scratch.txt"); err == nil {
		t.Error("workbee/scratch.txt is in the merge commit, want unlisted changes excluded")
	}
	if got := mustGit(t, repo.git, repo.work, "show", "HEAD:README.md"); got != "# demo" {
		t.Errorf("merge commit README.md = %q, want the committed content", got)
	}
	if list := finished.UnlistedChanges; !containsPath(list, "workbee/scratch.txt") || !containsPath(list, "README.md") {
		t.Errorf("UnlistedChanges = %v, want the unlisted scratch file and README edit", list)
	}
	if data, err := os.ReadFile(filepath.Join(repo.work, "workbee", "scratch.txt")); err != nil || string(data) != "unlisted\n" {
		t.Errorf("unlisted scratch file after finish = %q, %v, want it preserved", string(data), err)
	}
}

func containsPath(paths []string, want string) bool {
	for _, path := range paths {
		if path == want {
			return true
		}
	}
	return false
}

func TestSyncBaseFinishUsesLiteralPathspecsOnly(t *testing.T) {
	repo := newTestRepo(t)
	branch := "feat/pathspec"
	mustGit(t, repo.git, repo.work, "checkout", "-b", branch)
	syncCommit(t, repo, "workbee/[ab].txt", "feature side\n", "feat: add bracketed file")
	mustGit(t, repo.git, repo.work, "checkout", "main")
	syncCommit(t, repo, "workbee/[ab].txt", "base side\n", "chore: change bracketed file on base")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", branch)

	mergeConflict(t, repo, "workbee/**")
	writeFile(t, filepath.Join(repo.work, "workbee", "[ab].txt"), "resolved\n")
	// workbee/a.txt matches the glob "[ab].txt" and was never approved.
	writeFile(t, filepath.Join(repo.work, "workbee", "a.txt"), "not approved\n")

	finished, err := SyncBase(context.Background(), SyncBaseRequest{
		WorktreePath:  repo.work,
		Action:        SyncActionFinish,
		ResolvedFiles: []string{"workbee/[ab].txt"},
		ScopePaths:    []string{"workbee/**"},
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("finish error = %v", err)
	}
	if finished.Result != SyncResultFinished {
		t.Fatalf("finish result = %+v, want finished", finished)
	}
	if got := mustGit(t, repo.git, repo.work, "show", "HEAD:workbee/[ab].txt"); got != "resolved" {
		t.Errorf("merge commit workbee/[ab].txt = %q, want resolved", got)
	}
	if _, err := tryGit(t, repo.git, repo.work, "cat-file", "-e", "HEAD:workbee/a.txt"); err == nil {
		t.Error("workbee/a.txt was staged through the glob, want literal pathspecs only")
	}
	if !containsPath(finished.UnlistedChanges, "workbee/a.txt") {
		t.Errorf("UnlistedChanges = %v, want workbee/a.txt reported", finished.UnlistedChanges)
	}
}
