package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

// attackFile is one file the base branch of an attack repository tracks.
type attackFile struct {
	Path    string
	Content string
}

// attackRepo seeds main with files, pushes them to the bare remote, checks out
// the publish branch and attaches a pull request client that records every
// call. The repository, the remote and the client are all local, so no test
// here reaches a real GitHub repository.
func attackRepo(t *testing.T, files ...attackFile) (testRepo, PublishRequest) {
	t.Helper()
	repo := newTestRepo(t)
	seedAttackBase(t, repo, files...)
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	req := publishRequestFor(repo)
	req.Client = &fakePRClient{}
	return repo, req
}

// seedAttackBase commits files on main and pushes them to the bare remote so
// the base commit the guardrails compare with already tracks them.
func seedAttackBase(t *testing.T, repo testRepo, files ...attackFile) {
	t.Helper()
	if len(files) == 0 {
		return
	}
	paths := make([]string, 0, len(files))
	for _, file := range files {
		writeAttackFile(t, repo.work, file.Path, file.Content)
		paths = append(paths, file.Path)
	}
	commitAttackPaths(t, repo, "chore: seed the base branch", paths...)
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
}

// commitAttackPaths stages paths with literal pathspecs and commits them.
func commitAttackPaths(t *testing.T, repo testRepo, message string, paths ...string) {
	t.Helper()
	if len(paths) == 0 {
		t.Fatal("commitAttackPaths needs at least one path")
	}
	args := append([]string{"--literal-pathspecs", "add", "--"}, paths...)
	mustGit(t, repo.git, repo.work, args...)
	mustGit(t, repo.git, repo.work, "commit", "-m", message)
}

// writeAttackFile writes a fixture file inside dir using git style slashes.
func writeAttackFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, filepath.FromSlash(rel)), content)
}

// appendAttackByte appends one byte, leaving a plain worktree edit behind.
func appendAttackByte(t *testing.T, dir, rel string, value byte) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open %s for append: %v", rel, err)
	}
	if _, err := file.Write([]byte{value}); err != nil {
		file.Close()
		t.Fatalf("append to %s: %v", rel, err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close %s: %v", rel, err)
	}
}

// attackStatus returns the porcelain status with renames disabled, matching
// the scan the guardrails run.
func attackStatus(t *testing.T, repo testRepo) string {
	t.Helper()
	return mustGit(t, repo.git, repo.work, "status", "--porcelain=v1", "--no-renames", "--untracked-files=all")
}

// attackPreview runs the publish preview of req.
func attackPreview(t *testing.T, req PublishRequest) *PublishResult {
	t.Helper()
	preview := req
	preview.Preview = true
	returned, err := PublishPR(context.Background(), preview)
	if err != nil {
		t.Fatalf("preview PublishPR error = %v", err)
	}
	if returned == nil {
		t.Fatal("preview PublishPR returned no result")
	}
	return returned
}

// attackRefused publishes req and insists on a guard error carrying code.
func attackRefused(t *testing.T, req PublishRequest, code string) []GuardViolation {
	t.Helper()
	returned, err := PublishPR(context.Background(), req)
	if err == nil {
		t.Fatalf("PublishPR succeeded with %+v, want a guard error carrying %q", returned, code)
	}
	var guardErr *GuardError
	if !errors.As(err, &guardErr) {
		t.Fatalf("PublishPR error = %v, want a *GuardError carrying %q", err, code)
	}
	if !violationHasCode(guardErr.Violations, code) {
		t.Fatalf("violations = %v, want code %q", guardErr.Codes(), code)
	}
	return guardErr.Violations
}

// attackPublished publishes req and insists that the branch reached the remote
// together with a pull request.
func attackPublished(t *testing.T, req PublishRequest) *PublishResult {
	t.Helper()
	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("PublishPR error = %v", err)
	}
	if !result.Pushed || result.PR == nil {
		t.Fatalf("result = %+v, want a pushed branch with a pull request", result)
	}
	return result
}

// remoteTree lists every path the bare remote holds on branch.
func remoteTree(t *testing.T, repo testRepo, branch string) []string {
	t.Helper()
	out := mustRawGit(t, repo.git, repo.bare, "ls-tree", "-r", "--name-only", "-z", "refs/heads/"+branch)
	paths := parseZList(out)
	sort.Strings(paths)
	return paths
}

// remoteBlob returns the content of path on branch in the bare remote.
func remoteBlob(t *testing.T, repo testRepo, branch, path string) string {
	t.Helper()
	return mustRawGit(t, repo.git, repo.bare, "show", "refs/heads/"+branch+":"+path)
}

// requireAttackTree fails unless the remote tree holds every want path and none
// of the unwanted ones.
func requireAttackTree(t *testing.T, tree, want, unwanted []string) {
	t.Helper()
	held := map[string]struct{}{}
	for _, path := range tree {
		held[path] = struct{}{}
	}
	for _, path := range want {
		if _, ok := held[path]; !ok {
			t.Errorf("remote tree %v is missing %q", tree, path)
		}
	}
	for _, path := range unwanted {
		if _, ok := held[path]; ok {
			t.Errorf("remote tree %v still holds %q", tree, path)
		}
	}
}

// requireNoRemoteBranch fails when the bare remote already published branch.
func requireNoRemoteBranch(t *testing.T, repo testRepo, branch string) {
	t.Helper()
	if got := repo.remoteRef(t, "refs/heads/"+branch); got != "" {
		t.Fatalf("bare remote has %s at %s, want the branch to stay unpublished", branch, got)
	}
}

func TestPublishAttackBlocksCommittedOversizedFileAfterAppend(t *testing.T) {
	repo, req := attackRepo(t)
	req.MaxNewFileBytes = 1024
	rel := "workbee/big.txt"
	writeAttackFile(t, repo.work, rel, strings.Repeat("a", 4096))
	commitAttackPaths(t, repo, "feat: add a large text file", rel)
	appendAttackByte(t, repo.work, rel, 'b')
	before := repo.head(t, repo.work)

	preview := attackPreview(t, req)
	if preview.Ready {
		t.Fatalf("preview ready with violations %v, want the oversized file rejected", preview.Violations)
	}
	if !hasViolationCode(preview.Violations, rel, CodeOversizedFile) {
		t.Fatalf("preview violations = %v, want %q on %q", preview.Violations, CodeOversizedFile, rel)
	}

	attackRefused(t, req, CodeOversizedFile)
	requireNoRemoteBranch(t, repo, req.HeadBranch)
	if got := repo.head(t, repo.work); got != before {
		t.Errorf("HEAD = %s, want the refused publish to leave %s", got, before)
	}
}

func TestPublishAttackBlocksCommittedBinaryFileAfterEdit(t *testing.T) {
	repo, req := attackRepo(t)
	rel := "workbee/tool"
	binary := append([]byte{0x7f, 'E', 'L', 'F'}, make([]byte, 60)...)
	writeAttackFile(t, repo.work, rel, string(binary))
	commitAttackPaths(t, repo, "feat: add a built binary", rel)
	appendAttackByte(t, repo.work, rel, 0x01)
	before := repo.head(t, repo.work)

	preview := attackPreview(t, req)
	if preview.Ready {
		t.Fatalf("preview ready with violations %v, want the binary file rejected", preview.Violations)
	}
	if !hasViolationCode(preview.Violations, rel, CodeBinaryFile) {
		t.Fatalf("preview violations = %v, want %q on %q", preview.Violations, CodeBinaryFile, rel)
	}

	attackRefused(t, req, CodeBinaryFile)
	requireNoRemoteBranch(t, repo, req.HeadBranch)
	if got := repo.head(t, repo.work); got != before {
		t.Errorf("HEAD = %s, want the refused publish to leave %s", got, before)
	}
}

func TestPublishAttackBlocksRenameIntoNodeModules(t *testing.T) {
	repo, req := attackRepo(t)
	if err := os.MkdirAll(filepath.Join(repo.work, "workbee", "node_modules"), 0o750); err != nil {
		t.Fatalf("create node_modules directory: %v", err)
	}
	// README.md is tracked by the base commit, so git mv stages a rename and
	// the recreated file keeps the old path in the worktree.
	mustGit(t, repo.git, repo.work, "mv", "README.md", "workbee/node_modules/README.md")
	writeAttackFile(t, repo.work, "README.md", "# demo\n")
	req.ScopePaths = []string{"workbee/**", "README.md"}

	preview := attackPreview(t, req)
	if preview.Ready {
		t.Fatalf("preview ready with violations %v, want the rename into node_modules rejected", preview.Violations)
	}
	if !hasViolationCode(preview.Violations, "workbee/node_modules/README.md", CodeCacheArtifact) {
		t.Fatalf("preview violations = %v, want %q on the renamed file", preview.Violations, CodeCacheArtifact)
	}
	if hasViolationCode(preview.Violations, "README.md", CodeOutOfScope) {
		t.Fatalf("preview violations = %v, want the declared README.md scope honored", preview.Violations)
	}

	attackRefused(t, req, CodeCacheArtifact)
	requireNoRemoteBranch(t, repo, req.HeadBranch)
	if _, err := os.Stat(filepath.Join(repo.work, "README.md")); err != nil {
		t.Errorf("README.md after the refused publish: %v, want the recreated file untouched", err)
	}
}

func TestPublishAttackAllowsDeletingInScopeFile(t *testing.T) {
	repo, req := attackRepo(t, attackFile{Path: "workbee/tracked.go", Content: "package workbee\n"})
	mustGit(t, repo.git, repo.work, "rm", "--", "workbee/tracked.go")

	preview := attackPreview(t, req)
	if !preview.Ready {
		t.Fatalf("preview violations = %v, want the deletion allowed", preview.Violations)
	}
	result := attackPublished(t, req)
	if got := repo.remoteRef(t, "refs/heads/"+req.HeadBranch); got != result.CommitSHA {
		t.Errorf("remote branch = %q, want commit %s", got, result.CommitSHA)
	}
	requireAttackTree(t, remoteTree(t, repo, req.HeadBranch), []string{"README.md"}, []string{"workbee/tracked.go"})
}

func TestPublishAttackAllowsInScopeRename(t *testing.T) {
	const renamed = "package workbee\n\n// renamed\n"
	repo, req := attackRepo(t, attackFile{Path: "workbee/old.go", Content: renamed})
	mustGit(t, repo.git, repo.work, "mv", "workbee/old.go", "workbee/new.go")

	preview := attackPreview(t, req)
	if !preview.Ready {
		t.Fatalf("preview violations = %v, want the rename allowed", preview.Violations)
	}
	result := attackPublished(t, req)
	if got := repo.remoteRef(t, "refs/heads/"+req.HeadBranch); got != result.CommitSHA {
		t.Errorf("remote branch = %q, want commit %s", got, result.CommitSHA)
	}
	requireAttackTree(t, remoteTree(t, repo, req.HeadBranch), []string{"workbee/new.go"}, []string{"workbee/old.go"})
	if got := remoteBlob(t, repo, req.HeadBranch, "workbee/new.go"); got != renamed {
		t.Errorf("remote workbee/new.go = %q, want the renamed content", got)
	}
}

func TestPublishAttackPublishesWhatTheWorktreeHolds(t *testing.T) {
	t.Run("staged rename with a worktree edit", func(t *testing.T) {
		const edited = "package workbee\n\n// edited after the rename\n"
		repo, req := attackRepo(t, attackFile{Path: "workbee/old.go", Content: "package workbee\n\n// old\n"})
		mustGit(t, repo.git, repo.work, "mv", "workbee/old.go", "workbee/new.go")
		writeAttackFile(t, repo.work, "workbee/new.go", edited)
		status := attackStatus(t, repo)
		if !strings.Contains(status, "AM workbee/new.go") {
			t.Fatalf("status = %q, want a staged add that still has a worktree edit", status)
		}

		preview := attackPreview(t, req)
		if !preview.Ready {
			t.Fatalf("preview violations = %v, want the rename with an edit allowed", preview.Violations)
		}
		attackPublished(t, req)
		requireAttackTree(t, remoteTree(t, repo, req.HeadBranch), []string{"workbee/new.go"}, []string{"workbee/old.go"})
		if got := remoteBlob(t, repo, req.HeadBranch, "workbee/new.go"); got != edited {
			t.Errorf("remote workbee/new.go = %q, want the worktree content %q", got, edited)
		}
	})

	t.Run("staged removal with the file still on disk", func(t *testing.T) {
		repo, req := attackRepo(t,
			attackFile{Path: "workbee/tracked.go", Content: "package workbee\n"},
			attackFile{Path: "workbee/note.txt", Content: "note\n"},
		)
		mustGit(t, repo.git, repo.work, "rm", "--cached", "--", "workbee/tracked.go")
		writeAttackFile(t, repo.work, "workbee/note.txt", "note updated\n")
		status := attackStatus(t, repo)
		if !strings.Contains(status, "D  workbee/tracked.go") || !strings.Contains(status, "?? workbee/tracked.go") {
			t.Fatalf("status = %q, want the staged removal and the untracked leftover", status)
		}

		if preview := attackPreview(t, req); preview.Ready {
			t.Fatalf("preview = %+v, want the staged removal reported", preview)
		}
		requireRefusedWithoutSideEffects(t, repo, req, CodeStagedContent)

		// Once the removal is unstaged the worktree is all there is to publish.
		mustGit(t, repo.git, repo.work, "restore", "--staged", "--", "workbee/tracked.go")
		attackPublished(t, req)
		requireAttackTree(t, remoteTree(t, repo, req.HeadBranch), []string{"workbee/tracked.go", "workbee/note.txt"}, nil)
		if got := remoteBlob(t, repo, req.HeadBranch, "workbee/tracked.go"); got != "package workbee\n" {
			t.Errorf("remote workbee/tracked.go = %q, want the file the worktree still holds", got)
		}
		if got := remoteBlob(t, repo, req.HeadBranch, "workbee/note.txt"); got != "note updated\n" {
			t.Errorf("remote workbee/note.txt = %q, want the worktree content", got)
		}
	})
}

func TestPublishAttackBlocksRenameFromOutsideScope(t *testing.T) {
	repo, req := attackRepo(t, attackFile{Path: "docs/guide.md", Content: "# guide\n"})
	if err := os.MkdirAll(filepath.Join(repo.work, "workbee"), 0o750); err != nil {
		t.Fatalf("create the destination directory: %v", err)
	}
	mustGit(t, repo.git, repo.work, "mv", "docs/guide.md", "workbee/guide.md")

	preview := attackPreview(t, req)
	if preview.Ready {
		t.Fatalf("preview ready with violations %v, want the rename from outside the scope rejected", preview.Violations)
	}
	if !hasViolationCode(preview.Violations, "docs/guide.md", CodeOutOfScope) {
		t.Fatalf("preview violations = %v, want %q on the removed path", preview.Violations, CodeOutOfScope)
	}
	if hasViolationCode(preview.Violations, "workbee/guide.md", CodeOutOfScope) {
		t.Fatalf("preview violations = %v, want the new in-scope path inside the scope", preview.Violations)
	}

	violations := attackRefused(t, req, CodeOutOfScope)
	for _, violation := range violations {
		if violation.Code == CodeOutOfScope && violation.Path != "docs/guide.md" {
			t.Errorf("out of scope violation = %+v, want only the removed path docs/guide.md", violation)
		}
	}
	requireNoRemoteBranch(t, repo, req.HeadBranch)
}

func TestPublishAttackAllowsLargeTrackedFileEdit(t *testing.T) {
	const big = 4096
	repo, req := attackRepo(t, attackFile{Path: "workbee/big.txt", Content: strings.Repeat("a", big)})
	req.MaxNewFileBytes = 1024
	updated := strings.Repeat("a", big) + "b"
	writeAttackFile(t, repo.work, "workbee/big.txt", updated)

	preview := attackPreview(t, req)
	if !preview.Ready {
		t.Fatalf("preview violations = %v, want the tracked large file allowed", preview.Violations)
	}
	attackPublished(t, req)
	if got := remoteBlob(t, repo, req.HeadBranch, "workbee/big.txt"); got != updated {
		t.Errorf("remote workbee/big.txt = %d bytes, want the edited content", len(got))
	}
}

func TestPublishAttackResolvesBaseBranchFromRemoteHead(t *testing.T) {
	repo := newTestRepo(t)
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	writeAttackFile(t, repo.work, "workbee/feature.go", "package workbee\n")
	// The clone has no refs/remotes/origin/HEAD, so only the bare remote knows
	// that main is its default branch.
	mustGit(t, repo.git, repo.work, "symbolic-ref", "-d", "refs/remotes/origin/HEAD")
	client := &fakePRClient{}
	req := publishRequestFor(repo)
	req.BaseBranch = ""
	req.Client = client

	preview := attackPreview(t, req)
	if !preview.Ready {
		t.Fatalf("preview violations = %v, want the pull request toward main allowed", preview.Violations)
	}
	if preview.BaseBranch != "main" {
		t.Errorf("preview base branch = %q, want the remote default branch main", preview.BaseBranch)
	}

	result := attackPublished(t, req)
	if result.BaseBranch != "main" || result.PR.BaseBranch != "main" {
		t.Errorf("publish base branch = %q / %q, want main", result.BaseBranch, result.PR.BaseBranch)
	}
	if len(client.created) != 1 || client.created[0].BaseBranch != "main" {
		t.Errorf("created pull requests = %+v, want one against main", client.created)
	}
	if got := repo.remoteRef(t, "refs/heads/"+req.HeadBranch); got != result.CommitSHA {
		t.Errorf("remote branch = %q, want commit %s", got, result.CommitSHA)
	}
}

func TestPublishAttackRedactsRemoteUserInErrors(t *testing.T) {
	const scpRemote = "oauth2token@host.example:owner/repo.git"
	const scpKept = "host.example:owner/repo.git"

	message := redactSecrets("fatal: Could not read from remote repository '" + scpRemote + "'.")
	if strings.Contains(message, "oauth2token") {
		t.Errorf("redactSecrets(%q) = %q, want the remote user masked", scpRemote, message)
	}
	if !strings.Contains(message, scpKept) {
		t.Errorf("redactSecrets = %q, want the host and path %q kept", message, scpKept)
	}

	const email = "author@example.com"
	if got := redactSecrets("commit author " + email + " rejected"); got != "commit author "+email+" rejected" {
		t.Errorf("redactSecrets = %q, want the email address untouched", got)
	}

	ssh := redactSecrets("push failed for git@github.com:owner/repo.git")
	if strings.Contains(ssh, "git@github.com") {
		t.Errorf("redactSecrets = %q, want the ssh user masked", ssh)
	}
	if !strings.Contains(ssh, "github.com:owner/repo.git") {
		t.Errorf("redactSecrets = %q, want the host and path kept", ssh)
	}

	tokenURL := "https://oauth2:" + "s3cr3t" + "@example.test/owner/repo.git?access_token=leaked"
	if got := redactSecrets("fatal: unable to access '" + tokenURL + "'"); strings.Contains(got, "s3cr3t") || strings.Contains(got, "leaked") {
		t.Errorf("redactSecrets = %q, want the token and query masked", got)
	}

	// git echoes the remote on push, fetch and ls-remote failures, so the error
	// text itself must carry the masked remote.
	cmdErr := &GitCommandError{
		Dir:  "/tmp/repo",
		Args: []string{"push", scpRemote, publishRequestBranch},
		Result: GitResult{
			Stderr:   "fatal: Could not read from remote repository '" + scpRemote + "'.\n",
			ExitCode: 128,
		},
	}
	errMessage := cmdErr.Error()
	if strings.Contains(errMessage, "oauth2token") {
		t.Errorf("GitCommandError.Error() = %q, want the remote user masked", errMessage)
	}
	if !strings.Contains(errMessage, scpKept) {
		t.Errorf("GitCommandError.Error() = %q, want the host and path kept", errMessage)
	}
}

// scopeAttackCase is one scope pattern and repository relative path pair the
// sandbox write check and the publish scope check must agree on.
type scopeAttackCase struct {
	name    string
	pattern string
	path    string
	want    bool
}

// scopeAttackCases pairs every documented scope pattern with several paths.
// internal/sandbox/scope_shared_test.go holds the same rows, so both sides of
// the shared matcher stay pinned to the same expectations.
func scopeAttackCases(root string) []scopeAttackCase {
	backslash := "\\"
	absScope := filepath.Join(root, "workbee")
	outsideScope := filepath.Join(filepath.Dir(root), "outside", "workbee")
	cases := []scopeAttackCase{
		{"bare directory matches itself", "workbee", "workbee", true},
		{"bare directory matches a child", "workbee", "workbee/x.go", true},
		{"bare directory matches a nested child", "workbee", "workbee/internal/worktree/pool.go", true},
		{"bare directory rejects a prefix sibling", "workbee", "hivework/x.go", false},
		{"bare directory is case sensitive", "workbee", "WORKBEE/x.go", false},

		{"trailing slash matches a child", "workbee/", "workbee/x.go", true},
		{"trailing slash matches a nested child", "workbee/", "workbee/internal/worktree/pool.go", true},
		{"trailing slash matches the directory", "workbee/", "workbee", true},
		{"trailing slash rejects a prefix sibling", "workbee/", "hivework/x.go", false},

		{"double star matches a direct child", "workbee/**", "workbee/x.go", true},
		{"double star matches a nested child", "workbee/**", "workbee/a/b/c.go", true},
		{"double star matches the directory", "workbee/**", "workbee", true},
		{"double star rejects a prefix sibling", "workbee/**", "workbee-other/x.go", false},
		{"double star rejects a parent directory", "workbee/**", "x/workbee/x.go", false},

		{"absolute directory matches a child", absScope, "workbee/x.go", true},
		{"absolute directory matches a nested child", absScope, "workbee/deep/y.go", true},
		{"absolute directory rejects a sibling", absScope, "hivework/x.go", false},

		{"absolute double star matches a child", absScope + "/**", "workbee/x.go", true},
		{"absolute double star matches a nested child", absScope + "/**", "workbee/deep/y.go", true},
		{"absolute double star rejects a sibling", absScope + "/**", "hivework/x.go", false},

		{"absolute path outside root matches nothing", outsideScope, "workbee/x.go", false},
		{"absolute path outside root rejects its own subtree name", outsideScope, "outside/workbee/x.go", false},

		{"star matches one segment only", "*.go", "pool.go", true},
		{"star rejects a nested file", "*.go", "workbee/pool.go", false},
		{"star rejects a longer suffix", "*.go", "pool.go.bak", false},
		{"star rejects another extension", "*.go", "readme.md", false},

		{"question mark matches one byte", "a?c/**", "abc/x.go", true},
		{"question mark matches a nested child", "a?c/**", "abc/deep/y.go", true},
		{"question mark needs exactly one byte", "a?c/**", "ac/x.go", false},
		{"question mark rejects two bytes", "a?c/**", "abbc/x.go", false},

		{"leading dot slash matches a child", "./workbee", "workbee/x.go", true},
		{"leading dot slash matches the directory", "./workbee", "workbee", true},
		{"leading dot slash rejects a sibling", "./workbee", "hivework/x.go", false},

		{"backslashes in a pattern are separators", "workbee" + backslash + "**", "workbee/x.go", true},
	}
	if runtime.GOOS != "windows" {
		// Outside Windows a backslash is an ordinary file name character, so a
		// root level file called "workbee\evil.txt" is not inside workbee/**.
		cases = append(cases,
			scopeAttackCase{"backslash file name stays outside", "workbee/**", "workbee" + backslash + "evil.txt", false},
			scopeAttackCase{"backslash file name is not a separator", "workbee/**", "workbee" + backslash + "internal" + backslash + "pool.go", false},
		)
	}
	return cases
}

// removeAttackFile deletes rel and the directories that held it inside root.
func removeAttackFile(t *testing.T, root, rel string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.Remove(full); err != nil {
		t.Fatalf("remove %s: %v", rel, err)
	}
	canonical := filepath.Clean(root)
	for dir := filepath.Dir(full); dir != canonical && strings.HasPrefix(dir, canonical); dir = filepath.Dir(dir) {
		if err := os.Remove(dir); err != nil {
			return
		}
	}
}

func TestPublishAttackScopeAgreesWithSandbox(t *testing.T) {
	repo, req := attackRepo(t)
	root := repo.work

	t.Run("shared matcher and sandbox write check", func(t *testing.T) {
		for _, tc := range scopeAttackCases(root) {
			t.Run(tc.name, func(t *testing.T) {
				scopes := []string{tc.pattern}
				if got := pathInScope(root, scopes, tc.path); got != tc.want {
					t.Errorf("pathInScope(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
				}
				if got := sandbox.PathInScope(root, scopes, tc.path); got != tc.want {
					t.Errorf("sandbox.PathInScope(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
				}
				policy := sandbox.Policy{Role: sandbox.RoleWorker, WorktreeRoot: root, ScopePaths: scopes}
				_, err := policy.CheckPath(tc.path, true)
				if allowed := err == nil; allowed != tc.want {
					t.Errorf("sandbox Policy.CheckPath(%q, write) under scope %q error = %v, want allowed=%v", tc.path, tc.pattern, err, tc.want)
				}
			})
		}
	})

	t.Run("preview publish flags the same paths", func(t *testing.T) {
		previewCases := []scopeAttackCase{
			{"bare directory allows a child", "workbee", "workbee/probe.go", true},
			{"trailing slash rejects a prefix sibling", "workbee/", "hivework/probe.go", false},
			{"double star rejects a parent directory", "workbee/**", "hivework/probe.go", false},
			{"star allows a root file", "*.go", "probe.go", true},
			{"star rejects a nested file", "*.go", "workbee/probe.go", false},
			{"question mark allows one byte", "a?c/**", "abc/probe.go", true},
			{"question mark rejects zero bytes", "a?c/**", "ac/probe.go", false},
			{"leading dot slash allows a child", "./workbee", "workbee/probe.go", true},
			{"absolute directory allows a child", filepath.Join(root, "workbee"), "workbee/probe.go", true},
			{"absolute path outside root rejects", filepath.Join(filepath.Dir(root), "outside", "workbee"), "workbee/probe.go", false},
		}
		for _, tc := range previewCases {
			t.Run(tc.name, func(t *testing.T) {
				writeAttackFile(t, root, tc.path, "package scope\n")
				defer removeAttackFile(t, root, tc.path)
				probe := req
				probe.ScopePaths = []string{tc.pattern}
				preview := attackPreview(t, probe)
				outOfScope := hasViolationCode(preview.Violations, tc.path, CodeOutOfScope)
				if outOfScope == tc.want {
					t.Fatalf("preview out of scope for %q under %q = %v, want %v (violations %v)",
						tc.path, tc.pattern, outOfScope, !tc.want, preview.Violations)
				}
			})
		}
	})
}

func TestSyncBasePreservesStagedRenameContent(t *testing.T) {
	const renamed = "package workbee\n\n// renamed content\n"
	repo := newTestRepo(t)
	syncCommit(t, repo, "workbee/old.go", renamed, "chore: add a file to rename")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "-b", "feat/sync-rename")
	// Advance main so the sync has to merge instead of reporting up to date.
	mustGit(t, repo.git, repo.work, "checkout", "main")
	syncCommit(t, repo, "workbee/base.txt", "base update\n", "chore: advance the base branch")
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "feat/sync-rename")
	mustGit(t, repo.git, repo.work, "mv", "workbee/old.go", "workbee/new.go")

	result, err := SyncBase(context.Background(), SyncBaseRequest{
		RepoRoot:      repo.work,
		WorktreePath:  repo.work,
		BaseBranch:    "main",
		ScopePaths:    []string{"workbee/**"},
		CommitMessage: "refactor(workbee): rename the guarded file",
		Git:           repo.git,
	})
	if err != nil {
		t.Fatalf("SyncBase error = %v", err)
	}
	if !result.Merged || result.Result != SyncResultMerged {
		t.Fatalf("SyncBase result = %+v, want a clean merge", result)
	}
	if !result.CommitCreated {
		t.Error("SyncBase CommitCreated = false, want the staged rename committed before the merge")
	}
	if syncInProgress(t, repo) {
		t.Fatal("merge is still in progress after a clean syncBase")
	}
	requireAttackTree(t, parseZList(mustRawGit(t, repo.git, repo.work, "ls-tree", "-r", "--name-only", "-z", "HEAD")),
		[]string{"workbee/new.go", "workbee/base.txt"}, []string{"workbee/old.go"})
	if got := mustRawGit(t, repo.git, repo.work, "show", "HEAD:workbee/new.go"); got != renamed {
		t.Errorf("HEAD:workbee/new.go = %q, want the renamed content", got)
	}
	if got := mustRawGit(t, repo.git, repo.work, "show", "HEAD:workbee/base.txt"); got != "base update\n" {
		t.Errorf("HEAD:workbee/base.txt = %q, want the merged base content", got)
	}
	data, err := os.ReadFile(filepath.Join(repo.work, "workbee", "new.go"))
	if err != nil || string(data) != renamed {
		t.Errorf("workbee/new.go = %q, %v, want the renamed content", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(repo.work, "workbee", "old.go")); err == nil {
		t.Error("workbee/old.go still exists after the rename and the merge")
	}
}
