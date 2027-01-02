package sessionworktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// mergeCase is a project with one copy, and the author a merge commit needs.
func mergeCase(t *testing.T, files map[string]string) (git Git, root string, made Copy) {
	t.Helper()
	git, root = testGit(t), newRepo(t, files)
	runGit(t, root, "config", "user.name", "HoneyComb")
	runGit(t, root, "config", "user.email", "honeycomb@example.com")
	runGit(t, root, "config", "commit.gpgsign", "false")
	made = create(t, git, Request{Project: root, Folder: filepath.Join(t.TempDir(), "copies", "session-1"), Title: "Roses", SessionID: "session-1"})
	return git, root, made
}

// assertUntouched checks that a refused merge left the project where it was.
func assertUntouched(t *testing.T, root, head, status string) {
	t.Helper()
	if got := runGit(t, root, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD of the project = %s, want %s", got, head)
	}
	if got := runGit(t, root, "status", "--porcelain"); got != status {
		t.Errorf("status of the project = %q, want %q", got, status)
	}
}

func TestMergeCopyBringsTheCommitsIntoTheProject(t *testing.T) {
	git, root, made := mergeCase(t, nil)
	writeFiles(t, made.Root, map[string]string{"roses.txt": "white\n", "deep/new.txt": "new\n"})
	commit(t, made.Root, "white roses")
	writeFiles(t, root, map[string]string{"tulips.txt": "yellow\n"})
	commit(t, root, "tulips")
	writeFiles(t, root, map[string]string{"note.txt": "mine\n"})

	merged, err := MergeCopy(context.Background(), git, root, made, "main")
	if err != nil {
		t.Fatalf("MergeCopy() error = %v", err)
	}
	if merged.Branch != made.Branch || merged.Target != "main" || merged.Commits != 1 || merged.Commit != runGit(t, root, "rev-parse", "main") {
		t.Errorf("merged = %+v", merged)
	}
	if readFile(t, filepath.Join(root, "roses.txt")) != "white\n" || readFile(t, filepath.Join(root, "deep", "new.txt")) != "new\n" ||
		readFile(t, filepath.Join(root, "note.txt")) != "mine\n" {
		t.Error("the project does not hold both sides")
	}
	again, err := MergeCopy(context.Background(), git, root, made, "main")
	if err != nil || again.Commits != 0 || again.Commit != merged.Commit {
		t.Errorf("a second merge = %+v, %v, want no commit", again, err)
	}
	if _, err := os.Stat(made.Root); err != nil {
		t.Errorf("the copy went with the merge: %v", err)
	}
}

func TestMergeCopyTakesAConflictBack(t *testing.T) {
	git, root, made := mergeCase(t, nil)
	writeFiles(t, made.Root, map[string]string{"roses.txt": "white\n"})
	commit(t, made.Root, "white")
	writeFiles(t, root, map[string]string{"roses.txt": "black\n"})
	commit(t, root, "black")
	head := runGit(t, root, "rev-parse", "HEAD")

	_, err := MergeCopy(context.Background(), git, root, made, "main")
	var conflict *ConflictError
	if !errors.As(err, &conflict) || !slices.Equal(conflict.Files, []string{"roses.txt"}) {
		t.Fatalf("MergeCopy() error = %v, want a conflict in roses.txt", err)
	}
	assertUntouched(t, root, head, "")
	if got := readFile(t, filepath.Join(root, "roses.txt")); got != "black\n" {
		t.Errorf("roses.txt = %q", got)
	}
}

func TestMergeCopyRefusesWhatCouldLoseWork(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T, root string, made Copy)
		target string
		want   string
	}{
		{"changed project", func(t *testing.T, root string, _ Copy) {
			writeFiles(t, root, map[string]string{"roses.txt": "black\n"})
		}, "main", ErrProjectChanged.Error()},
		{"staged project", func(t *testing.T, root string, _ Copy) {
			writeFiles(t, root, map[string]string{"staged.txt": "x\n"})
			runGit(t, root, "add", "staged.txt")
		}, "main", ErrProjectChanged.Error()},
		{"changed copy", func(t *testing.T, _ string, made Copy) {
			writeFiles(t, made.Root, map[string]string{"roses.txt": "pink\n"})
		}, "main", ErrCopyChanged.Error()},
		{"untracked in copy", func(t *testing.T, _ string, made Copy) {
			writeFiles(t, made.Root, map[string]string{"left.txt": "x\n"})
		}, "main", ErrCopyChanged.Error()},
		{"detached copy", func(t *testing.T, _ string, made Copy) {
			runGit(t, made.Root, "checkout", "-q", "--detach")
		}, "main", ErrDetachedCopy.Error()},
		{"detached project", func(t *testing.T, root string, _ Copy) {
			runGit(t, root, "checkout", "-q", "--detach")
		}, "main", ErrNoTarget.Error()},
		{"another target", func(t *testing.T, root string, _ Copy) {
			runGit(t, root, "checkout", "-q", "-b", "other")
		}, "main", "on other now, not on main"},
		{"ignored file in the way", func(t *testing.T, root string, _ Copy) {
			writeFiles(t, root, map[string]string{".git/info/exclude": "added.txt\n", "added.txt": "secret\n"})
		}, "main", "added.txt"},
		{"work left on the first branch", func(t *testing.T, _ string, made Copy) {
			runGit(t, made.Root, "checkout", "-q", "-b", "elsewhere", "HEAD~1")
		}, "main", "holds commits"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			git, root, made := mergeCase(t, nil)
			writeFiles(t, made.Root, map[string]string{"added.txt": "new\n"})
			commit(t, made.Root, "added")
			tc.setup(t, root, made)
			head, status := runGit(t, root, "rev-parse", "HEAD"), runGit(t, root, "status", "--porcelain")
			_, err := MergeCopy(context.Background(), git, root, made, tc.target)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("MergeCopy() error = %v, want %q", err, tc.want)
			}
			assertUntouched(t, root, head, status)
		})
	}
}

func TestMergeCopyRefusesATargetThatNeverHeldItsStart(t *testing.T) {
	git, root, _ := mergeCase(t, nil)
	runGit(t, root, "checkout", "-q", "-b", "feature")
	writeFiles(t, root, map[string]string{"feature.txt": "x\n"})
	commit(t, root, "feature")
	made := create(t, git, Request{Project: root, Folder: filepath.Join(t.TempDir(), "session-2"), Title: "Two", SessionID: "session-2"})
	writeFiles(t, made.Root, map[string]string{"two.txt": "2\n"})
	commit(t, made.Root, "two")
	runGit(t, root, "checkout", "-q", "main")
	head := runGit(t, root, "rev-parse", "HEAD")
	if _, err := MergeCopy(context.Background(), git, root, made, "main"); err == nil || !strings.Contains(err.Error(), "started from commit") {
		t.Fatalf("MergeCopy() error = %v", err)
	}
	assertUntouched(t, root, head, "")
}

func TestMergeCopyLeavesAMergeOfTheUserAlone(t *testing.T) {
	git, root, made := mergeCase(t, nil)
	writeFiles(t, made.Root, map[string]string{"added.txt": "new\n"})
	commit(t, made.Root, "added")
	runGit(t, root, "checkout", "-q", "-b", "side")
	writeFiles(t, root, map[string]string{"side.txt": "x\n"})
	commit(t, root, "side")
	runGit(t, root, "checkout", "-q", "main")
	runGit(t, root, "merge", "--no-ff", "--no-commit", "-q", "side")
	if _, err := MergeCopy(context.Background(), git, root, made, "main"); err == nil || !strings.Contains(err.Error(), "in the middle") {
		t.Fatalf("MergeCopy() error = %v", err)
	}
	runGit(t, root, "rev-parse", "--verify", "MERGE_HEAD")
}

func TestFindCopyKnowsOnlyTheWorktreesOfTheProject(t *testing.T) {
	git, root, made := mergeCase(t, nil)
	target, err := FindTarget(context.Background(), git, root)
	if err != nil {
		t.Fatal(err)
	}
	found, ok := FindCopy(context.Background(), git, made.Root, target)
	if !ok || found.Branch != made.Branch || found.BaseCommit != made.BaseCommit {
		t.Errorf("FindCopy() = %+v, %v", found, ok)
	}
	if _, ok := FindCopy(context.Background(), git, root, target); ok {
		t.Error("the project folder passed for a copy")
	}
	other := newRepo(t, nil)
	stranger, err := FindTarget(context.Background(), git, other)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := FindCopy(context.Background(), git, made.Root, stranger); ok {
		t.Error("a copy passed for one of another repository")
	}
	runGit(t, made.Root, "checkout", "-q", "-b", "mine")
	if found, ok := FindCopy(context.Background(), git, made.Root, target); !ok || found.Branch != "" {
		t.Errorf("a branch of the user is named as the one to drop: %+v, %v", found, ok)
	}
}
