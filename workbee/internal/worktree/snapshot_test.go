package worktree

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSnapshotFollowsContentOnly(t *testing.T) {
	t.Parallel()
	repo := newTestRepo(t)
	take := func() *FileSnapshot {
		t.Helper()
		snapshot, err := SnapshotFiles(context.Background(), repo.git, repo.work)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	file := func(name string) string { return filepath.Join(repo.work, name) }
	expect := func(step string, before *FileSnapshot, want ...string) *FileSnapshot {
		t.Helper()
		now := take()
		if got := now.ChangedSince(before); !reflect.DeepEqual(got, want) || (now.Fingerprint == before.Fingerprint) != (want == nil) {
			t.Fatalf("%s: changed = %q, want %q", step, got, want)
		}
		return now
	}

	writeFile(t, file(".gitignore"), "build/\n")
	start := take()
	writeFile(t, file("build/out.txt"), "x")
	expect("an ignored file", start)

	info, err := os.Stat(file("README.md"))
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo.git, repo.work, "update-index", "--assume-unchanged", "README.md")
	writeFile(t, file("README.md"), "# DEMO\n")
	if err := os.Chtimes(file("README.md"), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	expect("an edit with its old time, size and a frozen index entry", start, "README.md")
	writeFile(t, file("README.md"), "# demo\n")
	expect("the edit undone", start)

	writeFile(t, file("new.txt"), "")
	added := expect("an empty new file", start, "new.txt")
	mustGit(t, repo.git, repo.work, "add", "--", "new.txt")
	mustGit(t, repo.git, repo.work, "commit", "-m", "feat: commit")
	expect("a commit of the same content", added)
	if err := os.Remove(file("new.txt")); err != nil {
		t.Fatal(err)
	}
	expect("a deleted file", added, "new.txt")

	writeFile(t, file("lib.rs"), "fn two() {}\n#[cfg(test)]\nmod tests {}\n")
	rust := take()
	writeFile(t, file("lib.rs"), "fn two() {}\n#[cfg(test)]\nmod tests { }\n")
	expect("the tests of a Rust file", rust, "lib.rs"+InlineTests)
	writeFile(t, file("lib.rs"), "fn two() { }\n#[cfg(test)]\nmod tests {}\n")
	expect("the code of a Rust file", rust, "lib.rs")
}

func TestSnapshotNeedsARepository(t *testing.T) {
	t.Parallel()
	if _, err := SnapshotFiles(context.Background(), testGit(t), t.TempDir()); err == nil {
		t.Fatal("a folder without git has a snapshot")
	}
}
