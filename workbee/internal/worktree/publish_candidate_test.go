package worktree

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

// candidateFilePaths returns the sorted paths a preview or publish result
// reports.
func candidateFilePaths(files []PublishFile) []string {
	paths := make([]string, 0, len(files))
	for _, file := range files {
		paths = append(paths, file.Path)
	}
	sort.Strings(paths)
	return paths
}

// remoteChangePaths lists the paths the bare remote changes between its base
// branch and its published branch, which is what the pull request shows.
func remoteChangePaths(t *testing.T, repo testRepo, base, head string) []string {
	t.Helper()
	out := mustRawGit(t, repo.git, repo.bare, "diff", "--no-renames", "--name-only", "-z", "refs/heads/"+base, "refs/heads/"+head)
	paths := parseZList(out)
	sort.Strings(paths)
	return paths
}

// indexState renders the porcelain status and the staged diff of the worktree,
// which together describe exactly what the user has staged.
func indexState(t *testing.T, repo testRepo) string {
	t.Helper()
	status := mustRawGit(t, repo.git, repo.work, "status", "--porcelain=v1", "--no-renames", "--untracked-files=all")
	staged := mustRawGit(t, repo.git, repo.work, "diff", "--cached", "--no-renames")
	return status + "|" + staged
}

// requireCandidateAgreement previews and publishes req and insists that the
// preview files, the published files and the files the remote commit really
// changes are the same list.
func requireCandidateAgreement(t *testing.T, repo testRepo, req PublishRequest, want []string) (*PublishResult, *PublishResult) {
	t.Helper()
	preview := attackPreview(t, req)
	if len(preview.Violations) > 0 {
		t.Fatalf("preview violations = %+v, want none", preview.Violations)
	}
	if !preview.Ready {
		t.Fatalf("preview = %+v, want a ready preview", preview)
	}
	published := attackPublished(t, req)
	wantPaths := sortedCopy(want)
	if got := candidateFilePaths(preview.Files); !reflect.DeepEqual(got, wantPaths) {
		t.Errorf("preview files = %v, want %v", got, wantPaths)
	}
	if got := candidateFilePaths(published.Files); !reflect.DeepEqual(got, wantPaths) {
		t.Errorf("published files = %v, want %v", got, wantPaths)
	}
	if got := remoteChangePaths(t, repo, req.BaseBranch, req.HeadBranch); !reflect.DeepEqual(got, wantPaths) {
		t.Errorf("remote diff = %v, want %v", got, wantPaths)
	}
	return preview, published
}

// requireNoChangesRefused insists that the preview and the publish report the
// same no changes violation and that nothing is committed or pushed.
func requireNoChangesRefused(t *testing.T, repo testRepo, req PublishRequest) {
	t.Helper()
	before := indexState(t, repo)
	head := repo.head(t, repo.work)
	preview := attackPreview(t, req)
	if preview.Ready {
		t.Fatalf("preview ready with files %+v, want a no changes violation", preview.Files)
	}
	if len(preview.Files) != 0 {
		t.Errorf("preview files = %+v, want none for a net zero worktree", preview.Files)
	}
	previewMessage := ""
	for _, violation := range preview.Violations {
		if violation.Code == CodeNoChanges {
			previewMessage = violation.Message
		}
	}
	if previewMessage == "" {
		t.Fatalf("preview violations = %+v, want code %s", preview.Violations, CodeNoChanges)
	}
	violations := attackRefused(t, req, CodeNoChanges)
	publishMessage := ""
	for _, violation := range violations {
		if violation.Code == CodeNoChanges {
			publishMessage = violation.Message
		}
	}
	if publishMessage != previewMessage {
		t.Errorf("publish message = %q, want the preview message %q", publishMessage, previewMessage)
	}
	if after := indexState(t, repo); after != before {
		t.Errorf("index state after refusal = %q, want %q", after, before)
	}
	if got := repo.head(t, repo.work); got != head {
		t.Errorf("HEAD moved from %s to %s without a commit", head, got)
	}
	requireNoRemoteBranch(t, repo, req.HeadBranch)
}

// requireRefusedWithoutSideEffects publishes req, insists on the guard code and
// insists the index and the worktree are unchanged afterwards.
func requireRefusedWithoutSideEffects(t *testing.T, repo testRepo, req PublishRequest, code string) {
	t.Helper()
	before := indexState(t, repo)
	head := repo.head(t, repo.work)
	attackRefused(t, req, code)
	if after := indexState(t, repo); after != before {
		t.Errorf("index state after refusal = %q, want %q", after, before)
	}
	if got := repo.head(t, repo.work); got != head {
		t.Errorf("HEAD moved from %s to %s after a refusal", head, got)
	}
	requireNoRemoteBranch(t, repo, req.HeadBranch)
}

// submoduleRepo seeds a base branch that tracks workbee/submodule as a gitlink
// and leaves the checked out submodule repository in place.
func submoduleRepo(t *testing.T, withUntracked bool) (testRepo, PublishRequest) {
	t.Helper()
	repo := newTestRepo(t)
	nested := filepath.Join(repo.work, "workbee", "submodule")
	if err := os.MkdirAll(nested, 0o750); err != nil {
		t.Fatalf("create submodule directory: %v", err)
	}
	mustGit(t, repo.git, nested, "init", "--initial-branch=main", ".")
	mustGit(t, repo.git, nested, "config", "user.name", "Test Author")
	mustGit(t, repo.git, nested, "config", "user.email", "author@example.com")
	mustGit(t, repo.git, nested, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(nested, "README.md"), "# submodule\n")
	mustGit(t, repo.git, nested, "add", "--", "README.md")
	mustGit(t, repo.git, nested, "commit", "-m", "chore: seed the submodule repository")
	sha := mustGit(t, repo.git, nested, "rev-parse", "HEAD")
	mustGit(t, repo.git, repo.work, "update-index", "--add", "--cacheinfo", "160000,"+sha+",workbee/submodule")
	mustGit(t, repo.git, repo.work, "commit", "-m", "chore(workbee): track the submodule entry")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	if withUntracked {
		writeFile(t, filepath.Join(nested, "notes.txt"), "untracked work\n")
	}
	req := publishRequestFor(repo)
	req.Client = &fakePRClient{}
	return repo, req
}

func TestPublishCandidateIgnoredFileListedAlone(t *testing.T) {
	repo, req := attackRepo(t,
		attackFile{Path: "workbee/.gitignore", Content: "*.ignored\n"},
		attackFile{Path: "workbee/keep.go", Content: "package workbee\n"},
	)
	writeAttackFile(t, repo.work, "workbee/generated.ignored", "generated\n")
	req.Files = []string{"workbee/generated.ignored"}

	_, published := requireCandidateAgreement(t, repo, req, []string{"workbee/generated.ignored"})
	if got := sortedCopy(published.StagedFiles); !reflect.DeepEqual(got, []string{"workbee/generated.ignored"}) {
		t.Errorf("staged files = %v, want [workbee/generated.ignored]", got)
	}
}

func TestPublishCandidateIgnoredFileMixedWithWorktreeChange(t *testing.T) {
	repo, req := attackRepo(t,
		attackFile{Path: "workbee/.gitignore", Content: "*.ignored\n"},
		attackFile{Path: "workbee/keep.go", Content: "package workbee\n"},
	)
	writeAttackFile(t, repo.work, "workbee/generated.ignored", "generated\n")
	writeAttackFile(t, repo.work, "workbee/keep.go", "package workbee\n\nvar _ = 1\n")
	req.Files = []string{"workbee/generated.ignored"}

	requireCandidateAgreement(t, repo, req, []string{"workbee/generated.ignored", "workbee/keep.go"})
}

func TestPublishCandidateIgnoredFileAllowed(t *testing.T) {
	repo, req := attackRepo(t, attackFile{Path: "workbee/.gitignore", Content: "*.bin\n"})
	req.MaxNewFileBytes = 16
	writeAttackFile(t, repo.work, "workbee/generated.bin", strings.Repeat("x", 64))
	req.Files = []string{"workbee/generated.bin"}

	preview := attackPreview(t, req)
	if preview.Ready {
		t.Fatalf("preview ready with files %+v, want the ignored new file rejected", preview.Files)
	}
	if !hasViolationCode(preview.Violations, "workbee/generated.bin", CodeOversizedFile) {
		t.Fatalf("preview violations = %+v, want %s for workbee/generated.bin", preview.Violations, CodeOversizedFile)
	}
	requireRefusedWithoutSideEffects(t, repo, req, CodeOversizedFile)

	req.AllowFiles = []AllowedFile{{Path: "workbee/generated.bin", Reason: "recorded fixture"}}
	_, published := requireCandidateAgreement(t, repo, req, []string{"workbee/generated.bin"})
	if len(published.AllowedFiles) != 1 || published.AllowedFiles[0].Path != "workbee/generated.bin" {
		t.Errorf("allowed files = %+v, want the ignored file reported as allowed", published.AllowedFiles)
	}
}

func TestPublishCandidateCachedRemovalWithSameContent(t *testing.T) {
	repo, req := attackRepo(t, attackFile{Path: "workbee/kept.go", Content: "package workbee\n"})
	mustGit(t, repo.git, repo.work, "rm", "--cached", "--", "workbee/kept.go")

	requireNoChangesRefused(t, repo, req)
	if _, err := os.Stat(filepath.Join(repo.work, "workbee", "kept.go")); err != nil {
		t.Errorf("worktree file was removed: %v", err)
	}
}

func TestPublishCandidateCachedRemovalWithNewContent(t *testing.T) {
	repo, req := attackRepo(t, attackFile{Path: "workbee/kept.go", Content: "package workbee\n"})
	mustGit(t, repo.git, repo.work, "rm", "--cached", "--", "workbee/kept.go")
	writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n\nvar _ = 2\n")

	_, published := requireCandidateAgreement(t, repo, req, []string{"workbee/kept.go"})
	if got := remoteBlob(t, repo, req.HeadBranch, "workbee/kept.go"); !strings.Contains(got, "var _ = 2") {
		t.Errorf("remote content = %q, want the modified content published", got)
	}
	if got := sortedCopy(published.StagedFiles); !reflect.DeepEqual(got, []string{"workbee/kept.go"}) {
		t.Errorf("staged files = %v, want [workbee/kept.go]", got)
	}
}

func TestPublishCandidateStagedThenRestoredToHead(t *testing.T) {
	repo, req := attackRepo(t, attackFile{Path: "workbee/kept.go", Content: "package workbee\n"})
	writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n\nvar _ = 3\n")
	mustGit(t, repo.git, repo.work, "add", "--", "workbee/kept.go")
	writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n")
	if status := attackStatus(t, repo); !strings.Contains(status, "MM workbee/kept.go") {
		t.Fatalf("status = %q, want a staged and reverted entry", status)
	}

	requireNoChangesRefused(t, repo, req)
}

func TestPublishCandidateNetZeroWithAheadCommit(t *testing.T) {
	repo, req := attackRepo(t,
		attackFile{Path: "workbee/kept.go", Content: "package workbee\n"},
		attackFile{Path: "workbee/.gitignore", Content: "*.ignored\n"},
	)
	writeAttackFile(t, repo.work, "workbee/committed.go", "package workbee\n\nvar _ = 4\n")
	commitAttackPaths(t, repo, "feat(workbee): add a committed file", "workbee/committed.go")
	// The worktree change is net zero, so it must neither create a commit nor
	// block the push of the commit the branch already carries.
	writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n\nvar _ = 5\n")
	mustGit(t, repo.git, repo.work, "add", "--", "workbee/kept.go")
	writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n")
	head := repo.head(t, repo.work)

	_, published := requireCandidateAgreement(t, repo, req, []string{"workbee/committed.go"})
	if got := repo.head(t, repo.work); got != head {
		t.Errorf("HEAD moved from %s to %s, want the existing commit pushed as is", head, got)
	}
	if len(published.StagedFiles) != 0 {
		t.Errorf("staged files = %v, want none when only existing commits are pushed", published.StagedFiles)
	}
}

func TestPublishCandidateNoChangesAtAll(t *testing.T) {
	repo, req := attackRepo(t, attackFile{Path: "workbee/keep.go", Content: "package workbee\n"})

	requireNoChangesRefused(t, repo, req)
}

func TestPublishCandidateSubmoduleWithUntrackedContentOnly(t *testing.T) {
	repo, req := submoduleRepo(t, true)

	requireNoChangesRefused(t, repo, req)
}

func TestPublishCandidateSubmoduleWithUntrackedContentAndChange(t *testing.T) {
	repo, req := submoduleRepo(t, true)
	writeAttackFile(t, repo.work, "workbee/feature.go", "package workbee\n")

	_, published := requireCandidateAgreement(t, repo, req, []string{"workbee/feature.go"})
	if got := sortedCopy(published.StagedFiles); !reflect.DeepEqual(got, []string{"workbee/feature.go"}) {
		t.Errorf("staged files = %v, want [workbee/feature.go]", got)
	}
}

func TestPublishCandidateFailureLeavesIndexUntouched(t *testing.T) {
	t.Run("blocked large file", func(t *testing.T) {
		repo, req := attackRepo(t, attackFile{Path: "workbee/keep.go", Content: "package workbee\n"})
		req.MaxNewFileBytes = 16
		writeAttackFile(t, repo.work, "workbee/big.txt", strings.Repeat("a", 128))
		writeAttackFile(t, repo.work, "workbee/staged.go", "package workbee\n\nvar _ = 6\n")
		mustGit(t, repo.git, repo.work, "add", "--", "workbee/staged.go")

		requireRefusedWithoutSideEffects(t, repo, req, CodeOversizedFile)
		if status := attackStatus(t, repo); !strings.Contains(status, "A  workbee/staged.go") {
			t.Errorf("status = %q, want the staged file still staged", status)
		}
	})

	t.Run("out of scope path", func(t *testing.T) {
		repo, req := attackRepo(t, attackFile{Path: "workbee/keep.go", Content: "package workbee\n"})
		writeAttackFile(t, repo.work, "README.md", "# demo\n\nupdated\n")
		writeAttackFile(t, repo.work, "workbee/staged.go", "package workbee\n\nvar _ = 7\n")
		mustGit(t, repo.git, repo.work, "add", "--", "workbee/staged.go")

		requireRefusedWithoutSideEffects(t, repo, req, CodeOutOfScope)
	})

	t.Run("missing identity", func(t *testing.T) {
		repo, req := attackRepo(t, attackFile{Path: "workbee/keep.go", Content: "package workbee\n"})
		writeAttackFile(t, repo.work, "workbee/feature.go", "package workbee\n")
		writeAttackFile(t, repo.work, "workbee/staged.go", "package workbee\n\nvar _ = 8\n")
		mustGit(t, repo.git, repo.work, "add", "--", "workbee/staged.go")
		mustGit(t, repo.git, repo.work, "config", "--unset", "user.name")
		mustGit(t, repo.git, repo.work, "config", "--unset", "user.email")

		preview := attackPreview(t, req)
		message := ""
		for _, violation := range preview.Violations {
			if violation.Code == CodeCommitIdentity {
				message = violation.Message
			}
		}
		if message == "" {
			t.Fatalf("preview violations = %+v, want code %s", preview.Violations, CodeCommitIdentity)
		}
		before := indexState(t, repo)
		head := repo.head(t, repo.work)
		returned, err := PublishPR(context.Background(), req)
		if err == nil {
			t.Fatalf("PublishPR = %+v, want a missing identity error", returned)
		}
		if err.Error() != message {
			t.Errorf("publish error = %q, want the preview message %q", err.Error(), message)
		}
		if after := indexState(t, repo); after != before {
			t.Errorf("index state after refusal = %q, want %q", after, before)
		}
		if got := repo.head(t, repo.work); got != head {
			t.Errorf("HEAD moved from %s to %s after a refusal", head, got)
		}
		requireNoRemoteBranch(t, repo, req.HeadBranch)
	})
}

func TestPublishCandidateLocalBaseBranchCannotHideUnpushedFile(t *testing.T) {
	repo, req := attackRepo(t, attackFile{Path: "workbee/keep.go", Content: "package workbee\n"})
	req.MaxNewFileBytes = 1024
	mustGit(t, repo.git, repo.work, "checkout", "main")
	writeAttackFile(t, repo.work, "workbee/unpushed.txt", strings.Repeat("a", 4096))
	commitAttackPaths(t, repo, "feat(workbee): add a large file on local main", "workbee/unpushed.txt")
	mustGit(t, repo.git, repo.work, "checkout", publishRequestBranch)
	mustGit(t, repo.git, repo.work, "merge", "--ff-only", "main")
	writeAttackFile(t, repo.work, "workbee/feature.go", "package workbee\n")

	preview := attackPreview(t, req)
	if preview.Ready {
		t.Fatalf("preview ready with files %+v, want the unpushed large file rejected", preview.Files)
	}
	if !hasViolationCode(preview.Violations, "workbee/unpushed.txt", CodeOversizedFile) {
		t.Fatalf("preview violations = %+v, want %s for workbee/unpushed.txt", preview.Violations, CodeOversizedFile)
	}
	requireRefusedWithoutSideEffects(t, repo, req, CodeOversizedFile)
}

func TestPublishCandidateNestedRepositoryIsBlocked(t *testing.T) {
	repo, req := attackRepo(t, attackFile{Path: "workbee/keep.go", Content: "package workbee\n"})
	writeAttackFile(t, repo.work, "workbee/feature.go", "package workbee\n")
	nested := filepath.Join(repo.work, "workbee", "nested")
	if err := os.MkdirAll(nested, 0o750); err != nil {
		t.Fatalf("create nested directory: %v", err)
	}
	mustGit(t, repo.git, nested, "init", "--initial-branch=main", ".")
	mustGit(t, repo.git, nested, "config", "user.name", "Test Author")
	mustGit(t, repo.git, nested, "config", "user.email", "author@example.com")
	mustGit(t, repo.git, nested, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(nested, "README.md"), "# nested repository\n")
	mustGit(t, repo.git, nested, "add", "--", "README.md")
	mustGit(t, repo.git, nested, "commit", "-m", "chore: seed the nested repository")

	preview := attackPreview(t, req)
	if preview.Ready {
		t.Fatalf("preview ready with files %+v, want the nested repository rejected", preview.Files)
	}
	message := ""
	for _, violation := range preview.Violations {
		if violation.Code == CodeNestedRepository && violation.Path == "workbee/nested" {
			message = violation.Message
		}
	}
	if message == "" {
		t.Fatalf("preview violations = %+v, want %s for workbee/nested", preview.Violations, CodeNestedRepository)
	}
	for _, want := range []string{"gitignore", "submodule"} {
		if !strings.Contains(message, want) {
			t.Errorf("violation message %q does not explain how to fix the nested repository", message)
		}
	}
	requireRefusedWithoutSideEffects(t, repo, req, CodeNestedRepository)
}

// syncRepo seeds a base branch with a tracked file and checks out a branch.
func syncRepo(t *testing.T) testRepo {
	t.Helper()
	repo := newTestRepo(t)
	writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n")
	commitAttackPaths(t, repo, "chore(workbee): seed the sync file", "workbee/kept.go")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/net-zero")
	return repo
}

// requireSyncWithoutCommit runs SyncBase and insists a net zero worktree
// neither fails the sync nor creates a commit.
func requireSyncWithoutCommit(t *testing.T, repo testRepo) {
	t.Helper()
	before := indexState(t, repo)
	head := repo.head(t, repo.work)
	result, err := SyncBase(context.Background(), SyncBaseRequest{
		RepoRoot:     repo.work,
		WorktreePath: repo.work,
		ScopePaths:   []string{"workbee/**"},
		Git:          repo.git,
	})
	if err != nil {
		t.Fatalf("SyncBase error = %v, want the net zero worktree change ignored", err)
	}
	if result.CommitCreated {
		t.Errorf("result = %+v, want no commit for a net zero worktree", result)
	}
	if got := repo.head(t, repo.work); got != head {
		t.Errorf("HEAD moved from %s to %s, want no commit", head, got)
	}
	if got := sortedCopy(result.StagedFiles); len(got) != 0 {
		t.Errorf("staged files = %v, want none", got)
	}
	if after := indexState(t, repo); after != before {
		t.Errorf("index state after sync = %q, want %q", after, before)
	}
}

func TestSyncBaseIgnoresNetZeroWorktreeChanges(t *testing.T) {
	t.Run("staged change restored to head", func(t *testing.T) {
		repo := syncRepo(t)
		writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n\nvar _ = 9\n")
		mustGit(t, repo.git, repo.work, "add", "--", "workbee/kept.go")
		writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n")
		if status := attackStatus(t, repo); !strings.Contains(status, "MM workbee/kept.go") {
			t.Fatalf("status = %q, want a staged and reverted entry", status)
		}

		requireSyncWithoutCommit(t, repo)
	})

	t.Run("cached removal with same content", func(t *testing.T) {
		repo := syncRepo(t)
		mustGit(t, repo.git, repo.work, "rm", "--cached", "--", "workbee/kept.go")

		requireSyncWithoutCommit(t, repo)
	})
}

// TestPublishCandidateRefusedFilesAreNeverCopiedIntoTheRepository forgets a
// dependency folder in the worktree: it is reported without writing its files
// into the object store first.
func TestPublishCandidateRefusedFilesAreNeverCopiedIntoTheRepository(t *testing.T) {
	repo, req := attackRepo(t, attackFile{Path: "workbee/keep.go", Content: "package workbee\n"})
	writeAttackFile(t, repo.work, "workbee/node_modules/dep/index.js", "module.exports = 1\n")
	writeAttackFile(t, repo.work, "workbee/feature.go", "package workbee\n")
	before := mustRawGit(t, repo.git, repo.work, "count-objects", "-v")
	state := indexState(t, repo)
	preview := attackPreview(t, req)
	if preview.Ready || len(preview.Violations) == 0 {
		t.Fatalf("preview = %+v, want the dependency folder refused", preview)
	}
	if after := mustRawGit(t, repo.git, repo.work, "count-objects", "-v"); after != before {
		t.Errorf("a refused preview wrote objects:\nbefore %s\nafter %s", before, after)
	}
	if after := indexState(t, repo); after != state {
		t.Errorf("a refused preview changed the index:\nbefore %s\nafter %s", state, after)
	}
}

// TestPublishCandidateNeverLosesStagedContent stages something, takes it back
// in the worktree only, and publishes another file: the staged content exists
// nowhere else, so the publish has to stop instead of dropping it.
func TestPublishCandidateNeverLosesStagedContent(t *testing.T) {
	seed := attackFile{Path: "workbee/kept.go", Content: "package workbee\n"}
	cases := map[string]func(t *testing.T, repo testRepo){
		"staged change restored to head": func(t *testing.T, repo testRepo) {
			writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n\nvar stagedOnly = 1\n")
			mustGit(t, repo.git, repo.work, "add", "--", "workbee/kept.go")
			writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n")
		},
		"cached removal with same content": func(t *testing.T, repo testRepo) {
			mustGit(t, repo.git, repo.work, "rm", "--cached", "--", "workbee/kept.go")
		},
		"staged new file deleted from the worktree": func(t *testing.T, repo testRepo) {
			writeAttackFile(t, repo.work, "workbee/draft.go", "package workbee\n\nvar draft = 1\n")
			mustGit(t, repo.git, repo.work, "add", "--", "workbee/draft.go")
			if err := os.Remove(filepath.Join(repo.work, "workbee", "draft.go")); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, stage := range cases {
		t.Run(name, func(t *testing.T) {
			repo, req := attackRepo(t, seed)
			stage(t, repo)
			writeAttackFile(t, repo.work, "workbee/feature.go", "package workbee\n")
			before := indexState(t, repo)
			preview := attackPreview(t, req)
			if preview.Ready || !slices.ContainsFunc(preview.Violations, func(v GuardViolation) bool { return v.Code == CodeStagedContent }) {
				t.Fatalf("preview = %+v, want the staged content reported", preview)
			}
			requireRefusedWithoutSideEffects(t, repo, req, CodeStagedContent)
			if _, err := SyncBase(context.Background(), SyncBaseRequest{
				RepoRoot:      repo.work,
				WorktreePath:  repo.work,
				ScopePaths:    []string{"workbee/**"},
				CommitMessage: "feat(workbee): add a feature",
				Git:           repo.git,
			}); err == nil || !strings.Contains(err.Error(), CodeStagedContent) {
				t.Errorf("SyncBase error = %v, want the staged content reported", err)
			}
			if after := indexState(t, repo); after != before {
				t.Errorf("index state = %q, want %q", after, before)
			}
		})
	}
}

// TestPublishCandidateRefusesConflictsWithoutAMerge stops a cherry-pick on a
// conflict: there is no merge to finish, and the markers must not be published.
func TestPublishCandidateRefusesConflictsWithoutAMerge(t *testing.T) {
	repo, req := attackRepo(t, attackFile{Path: "workbee/kept.go", Content: "package workbee\n"})
	branch := repo.branch(t, repo.work)
	mustGit(t, repo.git, repo.work, "checkout", "-b", "other")
	writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n\nvar a = 1\n")
	mustGit(t, repo.git, repo.work, "commit", "-am", "feat(workbee): one side")
	mustGit(t, repo.git, repo.work, "checkout", branch)
	writeAttackFile(t, repo.work, "workbee/kept.go", "package workbee\n\nvar b = 2\n")
	mustGit(t, repo.git, repo.work, "commit", "-am", "feat(workbee): other side")
	if _, err := tryGit(t, repo.git, repo.work, "cherry-pick", "other"); err == nil {
		t.Fatal("the cherry-pick did not stop on a conflict")
	}
	if preview := attackPreview(t, req); preview.Ready {
		t.Errorf("preview = %+v, want the conflict reported", preview)
	}
	requireRefusedWithoutSideEffects(t, repo, req, CodeMergeInProgress)
}

// TestRefusedFilesAreNeverWrittenBySecretScopeOrSync covers the other ways a
// refused file could reach the object store.
func TestRefusedFilesAreNeverWrittenBySecretScopeOrSync(t *testing.T) {
	for _, path := range []string{"workbee/.env", "elsewhere/notes.go", "workbee/node_modules/dep/index.js"} {
		t.Run(path, func(t *testing.T) {
			repo, req := attackRepo(t, attackFile{Path: "workbee/kept.go", Content: "package workbee\n"})
			writeAttackFile(t, repo.work, path, "placeholder "+path+"\n")
			before := mustRawGit(t, repo.git, repo.work, "count-objects", "-v")
			if preview := attackPreview(t, req); preview.Ready {
				t.Fatalf("preview = %+v, want %s refused", preview, path)
			}
			for _, message := range []string{"", "feat(workbee): add a feature"} {
				if _, err := SyncBase(context.Background(), SyncBaseRequest{
					RepoRoot:      repo.work,
					WorktreePath:  repo.work,
					ScopePaths:    []string{"workbee/**"},
					CommitMessage: message,
					Git:           repo.git,
				}); err == nil {
					t.Errorf("SyncBase with message %q accepted %s", message, path)
				}
			}
			if after := mustRawGit(t, repo.git, repo.work, "count-objects", "-v"); after != before {
				t.Errorf("a refused file was written:\nbefore %s\nafter %s", before, after)
			}
		})
	}
}
