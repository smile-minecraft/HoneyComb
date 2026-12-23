package worktree

import (
	"context"
	"errors"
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

func TestPreviewAsksForNoApproval(t *testing.T) {
	t.Parallel()
	_, req, asked := approvalRepo(t, nil)
	req.Preview = true
	if _, err := PublishPR(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 0 {
		t.Fatal("a preview asked for an approval")
	}
}

// TestCandidateDiffHidesNothing covers the ways a repository can keep a file
// out of a diff, and a change without a common base.
func TestCandidateDiffHidesNothing(t *testing.T) {
	t.Parallel()
	repo := newTestRepo(t)
	writeFile(t, filepath.Join(repo.work, ".gitattributes"), "*.txt -diff\n")
	writeFile(t, filepath.Join(repo.work, "plain.txt"), "hidden words\n")
	writeFile(t, filepath.Join(repo.work, "image.bin"), "\x00\x01")
	mustGit(t, repo.git, repo.work, "add", "--all")
	mustGit(t, repo.git, repo.work, "commit", "-m", "feat: files")
	tree := mustGit(t, repo.git, repo.work, "rev-parse", "HEAD^{tree}")
	for _, base := range []string{mustGit(t, repo.git, repo.work, "rev-parse", "HEAD~1"), ""} {
		diff, unshown, err := candidateDiff(context.Background(), repo.git, repo.work, base, tree)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(diff, "+hidden words") || len(unshown) != 1 || unshown[0] != "image.bin" {
			t.Fatalf("base %q: unshown = %v, diff =\n%s", base, unshown, diff)
		}
		if strings.Contains(diff, "+# demo") != (base == "") {
			t.Fatalf("base %q: diff =\n%s", base, diff)
		}
	}
}
