package sessionworktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// hold keeps a copy from being moved until the returned function is called. On
// Windows a program stands in it, as a shell or the git of a scan does.
// Elsewhere that stops nothing, so the folder loses its write bit.
func hold(t *testing.T, folder string) (release func()) {
	t.Helper()
	if os.PathSeparator == '\\' {
		held := exec.Command("ping", "-n", "60", "127.0.0.1")
		held.Dir = folder
		if err := held.Start(); err != nil {
			t.Fatal(err)
		}
		release = func() {
			_ = held.Process.Kill()
			_ = held.Wait()
		}
	} else {
		if err := os.Chmod(folder, 0o500); err != nil {
			t.Fatal(err)
		}
		release = func() { _ = os.Chmod(folder, 0o700) }
	}
	t.Cleanup(release)
	return release
}

// TestRemoveWaitsForAProgramThatIsAboutToLeave covers the shell that was just
// closed and the window that was just reading: both let go a moment later.
func TestRemoveWaitsForAProgramThatIsAboutToLeave(t *testing.T) {
	if os.Geteuid() == 0 {
		return // Nothing keeps root from moving a folder.
	}
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	made := makeCopy(t, git, repo, "session-leaving")
	release := hold(t, made.Root)
	timer := time.AfterFunc(600*time.Millisecond, release)
	defer timer.Stop()
	if _, err := Remove(context.Background(), git, made, BranchRemoval{Name: made.Branch, Whatever: true}); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if _, err := os.Lstat(made.Root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy is still there: %v", err)
	}
}

// TestRemoveLeavesACopyThatStaysInUse covers a program that does not leave: the
// error says so, and the copy is whole and can be removed later.
func TestRemoveLeavesACopyThatStaysInUse(t *testing.T) {
	if os.Geteuid() == 0 {
		return // Nothing keeps root from moving a folder.
	}
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	made := makeCopy(t, git, repo, "session-held")
	writeFiles(t, made.Root, map[string]string{"tulips.txt": "yellow\n"})
	release := hold(t, made.Root)
	_, err := Remove(context.Background(), git, made, BranchRemoval{Name: made.Branch, Whatever: true})
	if err == nil || !strings.Contains(err.Error(), "still in use, so nothing was deleted") {
		t.Fatalf("Remove() error = %v, want it to say the copy is in use", err)
	}
	if got := runGit(t, made.Root, "status", "--porcelain"); got != "?? tulips.txt" {
		t.Errorf("git status in the copy = %q", got)
	}
	if got := readFile(t, made.Root+"/roses.txt"); got != "red\n" {
		t.Errorf("roses.txt = %q", got)
	}
	release()
	if _, err := Remove(context.Background(), git, made, BranchRemoval{Name: made.Branch, Whatever: true}); err != nil {
		t.Errorf("Remove() once it is free = %v", err)
	}
}
