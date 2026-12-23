package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
)

func sortedCopy(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

func TestPublishPRRetryAfterCreateFailureResumesWithoutDuplicates(t *testing.T) {
	repo, req := newGuardRepo(t)
	client := &fakePRClient{createErr: errors.New("gh pr create exploded")}
	req.Client = client

	first, err := PublishPR(context.Background(), req)
	if err == nil {
		t.Fatal("PublishPR with failing create = nil, want an error")
	}
	if first == nil || !first.Pushed || first.CommitSHA == "" {
		t.Fatalf("first result = %+v, want a committed and pushed sha", first)
	}
	if first.PR != nil {
		t.Errorf("first result PR = %+v, want none after create failed", first.PR)
	}
	headAfterFirst := repo.head(t, repo.work)
	if got := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); got != headAfterFirst {
		t.Fatalf("remote branch = %q, want pushed commit %s", got, headAfterFirst)
	}
	client.createErr = nil

	second, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("retry PublishPR error = %v", err)
	}
	if second.CommitSHA != first.CommitSHA {
		t.Errorf("retry commit = %s, want the original commit %s", second.CommitSHA, first.CommitSHA)
	}
	if repo.head(t, repo.work) != headAfterFirst {
		t.Errorf("HEAD changed on retry: %s -> %s", headAfterFirst, repo.head(t, repo.work))
	}
	count := strings.TrimSpace(mustGit(t, repo.git, repo.work, "rev-list", "--count", "main..HEAD"))
	if count != "1" {
		t.Errorf("commits ahead of main = %s, want exactly 1", count)
	}
	if len(client.created) != 1 {
		t.Errorf("created pull requests = %d, want 1", len(client.created))
	}
	if second.PR == nil || second.Action != ActionCreated {
		t.Errorf("second result = %+v, want created pull request", second)
	}
}

func TestPublishPRRetryAfterPushFailureReusesCommit(t *testing.T) {
	repo, req := newGuardRepo(t)
	hook := filepath.Join(repo.bare, "hooks", "pre-receive")
	writeFile(t, hook, "#!/bin/sh\necho rejected by test hook >&2\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatalf("make pre-receive hook executable: %v", err)
	}
	client := &fakePRClient{}
	req.Client = client

	first, err := PublishPR(context.Background(), req)
	if err == nil {
		t.Fatal("PublishPR against rejecting hook = nil, want an error")
	}
	if first == nil || first.Pushed || first.CommitSHA == "" {
		t.Fatalf("first result = %+v, want a commit without a push", first)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatalf("remove rejecting hook: %v", err)
	}
	second, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("retry PublishPR error = %v", err)
	}
	if second.CommitSHA != first.CommitSHA || !second.Pushed {
		t.Errorf("retry result = %+v, want pushed original commit %s", second, first.CommitSHA)
	}
	count := strings.TrimSpace(mustGit(t, repo.git, repo.work, "rev-list", "--count", "main..HEAD"))
	if count != "1" {
		t.Errorf("commits ahead of main = %s, want exactly 1", count)
	}
	if len(client.created) != 1 {
		t.Errorf("created pull requests = %d, want 1", len(client.created))
	}
}

func TestPublishPRAheadCommitsOnlyPushesAndChecksThem(t *testing.T) {
	t.Run("valid ahead commit", func(t *testing.T) {
		repo := newTestRepo(t)
		mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/ahead")
		syncCommit(t, repo, "workbee/ahead.go", "package workbee\n", "feat: add ahead file")
		client := &fakePRClient{}
		req := publishRequestFor(repo)
		req.HeadBranch = "feat/ahead"
		req.Client = client
		before := repo.head(t, repo.work)

		result, err := PublishPR(context.Background(), req)
		if err != nil {
			t.Fatalf("PublishPR ahead-only error = %v", err)
		}
		if result.CommitSHA != before || !result.Pushed || result.Action != ActionCreated {
			t.Fatalf("result = %+v, want the existing commit pushed and a created pull request", result)
		}
		if repo.head(t, repo.work) != before {
			t.Errorf("HEAD changed from %s to %s, want no extra commit", before, repo.head(t, repo.work))
		}
		if got := repo.remoteRef(t, "refs/heads/feat/ahead"); got != before {
			t.Errorf("remote branch = %q, want %s", got, before)
		}
		if len(client.created) != 1 || client.created[0].Title != req.PRTitle {
			t.Errorf("created = %+v, want one pull request from the request", client.created)
		}
	})

	t.Run("guarded ahead commit is rejected before pushing", func(t *testing.T) {
		repo := newTestRepo(t)
		mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/ahead-bad")
		syncCommit(t, repo, "workbee/node_modules/pkg/index.js", "dep\n", "chore: commit dependencies")
		client := &fakePRClient{}
		req := publishRequestFor(repo)
		req.HeadBranch = "feat/ahead-bad"
		req.Client = client

		_, err := PublishPR(context.Background(), req)
		var guardErr *GuardError
		if !errors.As(err, &guardErr) || !violationHasCode(guardErr.Violations, CodeCacheArtifact) {
			t.Fatalf("PublishPR error = %v, want GuardError with %s for ahead commit", err, CodeCacheArtifact)
		}
		if got := repo.remoteRef(t, "refs/heads/feat/ahead-bad"); got != "" {
			t.Errorf("remote branch = %q, want nothing pushed for a guarded commit", got)
		}
		if calls := client.snapshot(); len(calls) != 0 {
			t.Errorf("client calls = %v, want none", calls)
		}
	})
}

func TestPublishPRHandlesAwkwardFileNames(t *testing.T) {
	repo, req := newGuardRepo(t)
	req.Client = &fakePRClient{}
	req.ScopePaths = []string{"workbee/**"}
	// Every platform tests these names. Leading dashes and spaces, spaces
	// inside a name and non ASCII characters are valid everywhere.
	names := []string{
		"workbee/notes with spaces.md",
		"workbee/中文 檔名.md",
		"workbee/-leading-dash.md",
		"workbee/ leading space.md",
		"workbee/name#with%odd&chars+x.txt",
	}
	if runtime.GOOS != "windows" {
		// Windows rejects these characters in file names, so only the other
		// platforms can create them.
		names = append(names,
			"workbee/line\nbreak.md",
			"workbee/star*name.md",
			"workbee/colon:name.md",
			"workbee/query?name.md",
			"workbee/quote\"name.md",
			"workbee/angle<name>.md",
			"workbee/pipe|name.md",
			"workbee/trailing space.md ",
			"workbee/trailing dot.md.",
		)
	}
	for _, name := range names {
		writeFile(t, filepath.Join(repo.work, filepath.FromSlash(name)), "content of "+name+"\n")
	}
	previewReq := req
	previewReq.Preview = true
	preview, err := PublishPR(context.Background(), previewReq)
	if err != nil {
		t.Fatalf("preview error = %v", err)
	}
	for _, name := range names {
		if !hasPublishFile(preview.Files, name) {
			t.Errorf("preview files = %+v, want %q", preview.Files, name)
		}
	}

	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("PublishPR awkward names error = %v", err)
	}
	stagedWant := append([]string{"workbee/internal/worktree/pool.go"}, names...)
	if got := sortedCopy(result.StagedFiles); !reflect.DeepEqual(got, sortedCopy(stagedWant)) {
		t.Errorf("staged files = %q, want %q", got, sortedCopy(stagedWant))
	}
	treeWant := append([]string{"README.md"}, stagedWant...)
	commit := repo.head(t, repo.work)
	tree := parseZList(mustRawGit(t, repo.git, repo.work, "ls-tree", "-r", "--name-only", "-z", commit))
	if !reflect.DeepEqual(sortedCopy(tree), sortedCopy(treeWant)) {
		t.Errorf("committed tree = %q, want %q", sortedCopy(tree), sortedCopy(treeWant))
	}
	for _, name := range names {
		if got := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); got != commit {
			t.Fatalf("remote branch = %q, want %s", got, commit)
		}
		data, readErr := os.ReadFile(filepath.Join(repo.work, filepath.FromSlash(name)))
		if readErr != nil || !strings.HasPrefix(string(data), "content of ") {
			t.Errorf("file %q content = %q, %v", name, string(data), readErr)
		}
	}
}

func hasPublishFile(files []PublishFile, path string) bool {
	for _, file := range files {
		if file.Path == path && file.Size > 0 && file.Status != "" {
			return true
		}
	}
	return false
}

// mustRawGit returns raw stdout without trimming so NUL separated listings stay
// intact.
func mustRawGit(t *testing.T, git GitRunner, dir string, args ...string) string {
	t.Helper()
	res, err := git.Run(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return res.Stdout
}

func TestPublishPRHandlesRenameAndDelete(t *testing.T) {
	repo := newTestRepo(t)
	syncCommit(t, repo, "workbee/old name.txt", "rename me\n", "chore: add files to rename")
	syncCommit(t, repo, "workbee/doomed.txt", "delete me\n", "chore: add file to delete")
	syncCommit(t, repo, "workbee/keep.txt", "keep\n", "chore: add kept file")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	if err := os.Rename(filepath.Join(repo.work, "workbee", "old name.txt"), filepath.Join(repo.work, "workbee", "new name.txt")); err != nil {
		t.Fatalf("rename file: %v", err)
	}
	if err := os.Remove(filepath.Join(repo.work, "workbee", "doomed.txt")); err != nil {
		t.Fatalf("delete file: %v", err)
	}
	client := &fakePRClient{}
	req := publishRequestFor(repo)
	req.Client = client
	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("PublishPR rename/delete error = %v", err)
	}
	if !result.Pushed || result.PR == nil {
		t.Fatalf("result = %+v, want pushed with pull request", result)
	}
	commit := repo.head(t, repo.work)
	tree := parseZList(mustRawGit(t, repo.git, repo.work, "ls-tree", "-r", "--name-only", "-z", commit))
	joined := strings.Join(sortedCopy(tree), "\n")
	if !strings.Contains(joined, "workbee/new name.txt") || !strings.Contains(joined, "workbee/keep.txt") {
		t.Errorf("committed tree = %q, want renamed and kept files", joined)
	}
	if strings.Contains(joined, "workbee/old name.txt") || strings.Contains(joined, "workbee/doomed.txt") {
		t.Errorf("committed tree = %q, want old and deleted files gone", joined)
	}
	if got := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); got != commit {
		t.Errorf("remote branch = %q, want %s", got, commit)
	}
}

func TestPublishPRHandlesSymlinkAndSubmoduleEntries(t *testing.T) {
	repo := newTestRepo(t)
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	// A symlink points at a large binary outside the repository. Guard checks
	// must not follow it and must treat the link payload, not the target, as
	// the published content.
	outside := t.TempDir()
	target := filepath.Join(outside, "payload.bin")
	if err := os.WriteFile(target, append([]byte{0x7f, 'E', 'L', 'F'}, make([]byte, int(DefaultMaxNewFileBytes)+16)...), 0o644); err != nil {
		t.Fatalf("write binary target: %v", err)
	}
	linkPath := filepath.Join(repo.work, "workbee", "payload-link")
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o750); err != nil {
		t.Fatalf("create link dir: %v", err)
	}
	if err := os.Symlink(target, linkPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	// A gitlink entry represents a submodule commit, not regular file content.
	nested := t.TempDir()
	nestedGit := testGit(t)
	mustGit(t, nestedGit, nested, "init", "--initial-branch=main", ".")
	mustGit(t, nestedGit, nested, "config", "user.name", "Test Author")
	mustGit(t, nestedGit, nested, "config", "user.email", "author@example.com")
	mustGit(t, nestedGit, nested, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(nested, "README.md"), "# submodule\n")
	mustGit(t, nestedGit, nested, "add", "--", "README.md")
	mustGit(t, nestedGit, nested, "commit", "-m", "chore: seed submodule")
	subSHA := mustGit(t, nestedGit, nested, "rev-parse", "HEAD")
	subPath := filepath.Join(repo.work, "workbee", "submodule")
	if err := os.MkdirAll(subPath, 0o750); err != nil {
		t.Fatalf("create submodule dir: %v", err)
	}
	mustGit(t, repo.git, repo.work, "update-index", "--add", "--cacheinfo", "160000,"+subSHA+",workbee/submodule")

	client := &fakePRClient{}
	req := publishRequestFor(repo)
	req.Client = client
	req.ScopePaths = []string{"workbee/**"}

	previewReq := req
	previewReq.Preview = true
	preview, err := PublishPR(context.Background(), previewReq)
	if err != nil {
		t.Fatalf("preview symlink/submodule error = %v", err)
	}
	if len(preview.Violations) != 0 {
		t.Fatalf("preview violations = %+v, want none for symlink and submodule", preview.Violations)
	}
	if !hasPublishFilePath(preview.Files, "workbee/payload-link") || !hasPublishFilePath(preview.Files, "workbee/submodule") {
		t.Errorf("preview files = %+v, want symlink and submodule entries", preview.Files)
	}

	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("PublishPR symlink/submodule error = %v", err)
	}
	if !result.Pushed || result.PR == nil {
		t.Fatalf("result = %+v, want pushed with pull request", result)
	}
	commit := repo.head(t, repo.work)
	entries := mustRawGit(t, repo.git, repo.work, "ls-tree", "-z", commit, "--", "workbee/payload-link", "workbee/submodule")
	if !strings.Contains(entries, "120000 blob") || !strings.Contains(entries, "160000 commit") {
		t.Errorf("ls-tree entries = %q, want symlink mode 120000 and gitlink mode 160000", entries)
	}
	if got := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); got != commit {
		t.Errorf("remote branch = %q, want %s", got, commit)
	}
}

func hasPublishFilePath(files []PublishFile, path string) bool {
	for _, file := range files {
		if file.Path == path {
			return true
		}
	}
	return false
}

// windowsNameCases returns the path inputs the platform can express. A
// backslash is a directory separator on Windows but an ordinary file name
// character on macOS and Linux, so the same input means two different files.
type windowsNameCase struct {
	input string
	want  string
}

func windowsNameCases() []windowsNameCase {
	cases := []windowsNameCase{
		{"workbee/internal/worktree/pool.go", "workbee/internal/worktree/pool.go"},
	}
	if runtime.GOOS == "windows" {
		return append(cases, []windowsNameCase{
			{"workbee\\internal\\worktree\\pool.go", "workbee/internal/worktree/pool.go"},
			{".\\workbee\\notes with spaces\\new.md", "workbee/notes with spaces/new.md"},
			{"workbee\\line\nbreak\\file.md", "workbee/line\nbreak/file.md"},
			{"workbee\\-leading\\file.md", "workbee/-leading/file.md"},
			{"workbee\\  padded name.txt  ", "workbee/  padded name.txt  "},
		}...)
	}
	// Outside Windows a backslash is kept verbatim, so a file named
	// "workbee\evil.txt" in the repository root stays at the root.
	return append(cases, []windowsNameCase{
		{"workbee\\evil.txt", "workbee\\evil.txt"},
		{".\\workbee\\notes with spaces\\new.md", ".\\workbee\\notes with spaces\\new.md"},
		{"workbee\\line\nbreak\\file.md", "workbee\\line\nbreak\\file.md"},
	}...)
}

func TestWindowsPathsNormalizeAndMatchScope(t *testing.T) {
	for _, tc := range windowsNameCases() {
		if got := normalizePath(tc.input); got != tc.want {
			t.Errorf("normalizePath(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
	scopes := normalizePaths([]string{"workbee\\**\\*.go"})
	if !pathInScope("", scopes, "workbee/internal/worktree/pool.go") {
		t.Errorf("scope %q did not match a slash path", scopes)
	}
	if pathInScope("", scopes, "workbee/internal/worktree/pool.txt") {
		t.Errorf("scope %q matched a non Go file", scopes)
	}
	if runtime.GOOS == "windows" {
		if !pathInScope("", scopes, "workbee\\internal\\worktree\\pool.go") {
			t.Errorf("scope %q did not match a Windows style path", scopes)
		}
		if reason := forbiddenPathReason("workbee\\.project-doc\\notes.md"); reason == "" {
			t.Error("forbiddenPathReason did not reject a Windows style internal directory path")
		}
		return
	}
	// Outside Windows the scope pattern still converts its separators, but a
	// backslash file name is a different file at the repository root and must
	// never match the scope.
	if pathInScope("", scopes, "workbee\\internal\\worktree\\pool.go") {
		t.Errorf("scope %q matched a root level file whose name contains backslashes", scopes)
	}
	if pathInScope("", []string{"workbee/**"}, "workbee\\evil.txt") {
		t.Error("scope workbee/** matched a root level file named workbee\\evil.txt")
	}
	if reason := forbiddenPathReason("workbee\\.project-doc\\notes.md"); reason != "" {
		t.Errorf("forbiddenPathReason(%q) = %q, want the backslash name treated as an ordinary root file", "workbee\\.project-doc\\notes.md", reason)
	}
}

func TestNormalizePathPreservesFileNamesWithWhitespace(t *testing.T) {
	for _, name := range []string{
		"workbee/ leading.md",
		"workbee/trailing.md ",
		"workbee/line\nbreak.md",
	} {
		if got := normalizePath(name); got != name {
			t.Errorf("normalizePath(%q) = %q, want the path unchanged", name, got)
		}
	}
}
