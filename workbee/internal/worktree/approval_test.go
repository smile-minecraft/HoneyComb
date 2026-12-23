package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// approvalRepo is a guarded publish that reports what it asked to approve.
func approvalRepo(t *testing.T, approve func(PublishCandidate) error) (testRepo, PublishRequest, *[]PublishCandidate) {
	t.Helper()
	repo, req := newGuardRepo(t)
	req.Client = &fakePRClient{}
	var asked []PublishCandidate
	req.Approve = func(_ context.Context, candidate PublishCandidate) error {
		asked = append(asked, candidate)
		if approve == nil {
			return nil
		}
		return approve(candidate)
	}
	return repo, req, &asked
}

const poolFile = "workbee/internal/worktree/pool.go"

func TestApproveSeesTheTreeThatIsPublished(t *testing.T) {
	t.Parallel()
	repo, req, asked := approvalRepo(t, nil)
	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 1 {
		t.Fatalf("asked %d times, want once", len(*asked))
	}
	candidate := (*asked)[0]
	if got := mustGit(t, repo.git, repo.bare, "rev-parse", result.CommitSHA+"^{tree}"); got != candidate.Tree {
		t.Fatalf("published tree %s, approved %s", got, candidate.Tree)
	}
	if len(candidate.Files) != 1 || candidate.Files[0].Path != poolFile || !strings.Contains(candidate.Diff, "+package worktree") {
		t.Fatalf("candidate = %+v", candidate)
	}
}

func TestApproveSeesCommitsThatAreAlreadyThere(t *testing.T) {
	t.Parallel()
	repo, req, asked := approvalRepo(t, nil)
	mustGit(t, repo.git, repo.work, "add", "--", poolFile)
	mustGit(t, repo.git, repo.work, "commit", "-m", "feat: earlier commit")
	if _, err := PublishPR(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 1 || !strings.Contains((*asked)[0].Diff, "+package worktree") {
		t.Fatalf("asked = %+v, want the committed change", *asked)
	}
	if got := repo.remoteRef(t, "refs/heads/"+publishRequestBranch+"^{tree}"); got != (*asked)[0].Tree {
		t.Fatalf("published tree %s, approved %s", got, (*asked)[0].Tree)
	}
}

func TestARefusedApprovalLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	refusal := errors.New("not like this")
	repo, req, _ := approvalRepo(t, func(PublishCandidate) error { return refusal })
	head := repo.head(t, repo.work)
	if _, err := PublishPR(context.Background(), req); !errors.Is(err, refusal) {
		t.Fatalf("err = %v, want the refusal", err)
	}
	if repo.head(t, repo.work) != head || repo.remoteRef(t, "refs/heads/"+publishRequestBranch) != "" {
		t.Fatal("a refused publish committed or pushed")
	}
	if staged := mustGit(t, repo.git, repo.work, "diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("staged = %s", staged)
	}
}

func TestContentThatChangesAfterTheApprovalIsRefused(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(t *testing.T, repo testRepo){
		"edited": func(t *testing.T, repo testRepo) {
			writeFile(t, filepath.Join(repo.work, filepath.FromSlash(poolFile)), "package worktree\n\n// late\n")
		},
		"committed": func(t *testing.T, repo testRepo) {
			writeFile(t, filepath.Join(repo.work, "workbee", "late.go"), "package late\n")
			mustGit(t, repo.git, repo.work, "add", "--", "workbee/late.go")
			mustGit(t, repo.git, repo.work, "commit", "-m", "feat: late commit")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var repo testRepo
			var req PublishRequest
			repo, req, _ = approvalRepo(t, func(PublishCandidate) error {
				change(t, repo)
				return nil
			})
			if _, err := PublishPR(context.Background(), req); err == nil {
				t.Fatal("content nobody approved was published")
			}
			if ref := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); ref != "" {
				t.Fatalf("pushed %s", ref)
			}
		})
	}
}

func TestABranchThatMovedAfterItsApprovalIsNotPushed(t *testing.T) {
	t.Parallel()
	var repo testRepo
	var req PublishRequest
	repo, req, _ = approvalRepo(t, func(PublishCandidate) error {
		mustGit(t, repo.git, repo.work, "commit", "--amend", "--allow-empty", "-m", "feat: other words")
		writeFile(t, filepath.Join(repo.work, "workbee", "late.go"), "package late\n")
		mustGit(t, repo.git, repo.work, "add", "--", "workbee/late.go")
		mustGit(t, repo.git, repo.work, "commit", "--amend", "--no-edit")
		return nil
	})
	mustGit(t, repo.git, repo.work, "add", "--", poolFile)
	mustGit(t, repo.git, repo.work, "commit", "-m", "feat: earlier commit")
	if _, err := PublishPR(context.Background(), req); err == nil {
		t.Fatal("a branch that moved was published")
	}
	if ref := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); ref != "" {
		t.Fatalf("pushed %s", ref)
	}
}

func TestAnApprovalAfterCancellationApprovesNothing(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	repo, req, _ := approvalRepo(t, func(PublishCandidate) error {
		cancel()
		return nil
	})
	if _, err := PublishPR(ctx, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want canceled", err)
	}
	if repo.remoteRef(t, "refs/heads/"+publishRequestBranch) != "" {
		t.Fatal("a cancelled publish pushed")
	}
}

func TestPreviewShowsTheCandidateAndAsksForNoApproval(t *testing.T) {
	t.Parallel()
	_, req, asked := approvalRepo(t, nil)
	req.Preview = true
	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if result.Candidate == nil || !strings.Contains(result.Candidate.Diff, "+package worktree") {
		t.Fatalf("candidate = %+v, want what a publish would ask about", result.Candidate)
	}
	if len(*asked) != 0 {
		t.Fatal("a preview asked for an approval")
	}
}

// TestCandidateNamesWhatItCanNotShow covers the ways a change can carry
// content that its diff does not show.
func TestCandidateNamesWhatItCanNotShow(t *testing.T) {
	t.Parallel()
	repo := newTestRepo(t)
	file := func(name string) string { return filepath.Join(repo.work, filepath.FromSlash(name)) }
	commit := func(message string) {
		t.Helper()
		mustGit(t, repo.git, repo.work, "commit", "--allow-empty", "-m", message)
	}
	const oldLink, newLink = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	// The configuration of the repository must not shorten what is shown.
	mustGit(t, repo.git, repo.work, "config", "diff.ignoreSubmodules", "all")
	mustGit(t, repo.git, repo.work, "config", "diff.submodule", "log")
	writeFile(t, file("old.bin"), "\x00\x01")
	writeFile(t, file("run.sh"), "echo hi\n")
	writeFile(t, file(".gitmodules"), "[submodule \"lib\"]\n\tpath = lib\n\turl = ../lib\n\tignore = all\n")
	mustGit(t, repo.git, repo.work, "add", "--all")
	mustGit(t, repo.git, repo.work, "update-index", "--add", "--cacheinfo", "160000,"+oldLink+",lib", "--cacheinfo", "160000,"+oldLink+",gone")
	commit("feat: base")

	writeFile(t, file(".gitattributes"), "*.txt -diff\nsneaky.dat text diff\n")
	writeFile(t, file("plain.txt"), "hidden words\n")
	writeFile(t, file("image.bin"), "\x00\x01")
	writeFile(t, file("sneaky.dat"), "looks like text\n\x00\x01\n")
	writeFile(t, file("latin.md"), "caf\xe9\n")
	writeFile(t, file("model.weights"), "version https://git-lfs.github.com/spec/v1\noid sha256:"+strings.Repeat("ab", 32)+"\nsize 12\n")
	if err := os.Remove(file("old.bin")); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo.git, repo.work, "add", "--", ".gitattributes", "plain.txt", "image.bin", "sneaky.dat", "latin.md", "model.weights", "old.bin")
	blob := mustGit(t, repo.git, repo.work, "rev-parse", "HEAD:run.sh")
	target := mustGit(t, repo.git, repo.work, "rev-parse", "HEAD:README.md")
	mustGit(t, repo.git, repo.work, "update-index", "--add", "--cacheinfo", "100755,"+blob+",run.sh",
		"--cacheinfo", "120000,"+target+",link", "--cacheinfo", "160000,"+newLink+",lib")
	mustGit(t, repo.git, repo.work, "update-index", "--force-remove", "gone")
	commit("feat: files")
	tree := mustGit(t, repo.git, repo.work, "rev-parse", "HEAD^{tree}")

	change, err := candidateDiff(context.Background(), repo.git, repo.work, mustGit(t, repo.git, repo.work, "rev-parse", "HEAD~1"), tree)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"+hidden words", "old mode 100644\nnew mode 100755", "new file mode 120000", "+# demo"} {
		if !strings.Contains(change.Diff, want) {
			t.Errorf("the diff does not show %q:\n%s", want, change.Diff)
		}
	}
	reasons := map[string]string{}
	for _, file := range change.Unreadable {
		reasons[file.Path] = file.Reason
	}
	for path, want := range map[string]string{"image.bin": "binary", "sneaky.dat": "binary", "latin.md": "UTF-8", "model.weights": "LFS", "lib": "submodule"} {
		if !strings.Contains(reasons[path], want) {
			t.Errorf("%s: reason = %q, want %q", path, reasons[path], want)
		}
	}
	if len(reasons) != 5 {
		t.Errorf("unreadable = %+v, want five files", change.Unreadable)
	}
	if got := strings.Join(change.Removed, " "); got != "gone old.bin" {
		t.Errorf("removed = %q, want the deleted files whose content is not shown", got)
	}

	// Without a common base everything is new.
	change, err = candidateDiff(context.Background(), repo.git, repo.work, "", tree)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(change.Diff, "+hidden words") || !strings.Contains(change.Diff, "+# demo") || len(change.Unreadable) != 5 || len(change.Removed) != 0 {
		t.Fatalf("change without a base = %+v", change)
	}
}
