package mergetrain

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// repoHarness is a bare "origin" repository plus the two clones the tests use:
// one to author pull request branches and one the train runs its worktrees out
// of. Everything lives under t.TempDir(), and git runs with HOME pointing there
// too, so no test ever reads or writes the real home directory.
type repoHarness struct {
	t      *testing.T
	root   string
	origin string
	seed   string
	work   string
	data   string
	env    []string
}

func newRepoHarness(t *testing.T) *repoHarness {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("create home: %v", err)
	}
	h := &repoHarness{
		t:      t,
		root:   root,
		origin: filepath.Join(root, "origin.git"),
		seed:   filepath.Join(root, "seed"),
		work:   filepath.Join(root, "work"),
		data:   filepath.Join(root, "data"),
		env: []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + home,
			"GIT_CONFIG_GLOBAL=" + filepath.Join(home, "gitconfig"),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_TERMINAL_PROMPT=0",
			"GIT_AUTHOR_NAME=Test Worker",
			"GIT_AUTHOR_EMAIL=worker@honeycomb.invalid",
			"GIT_COMMITTER_NAME=Test Worker",
			"GIT_COMMITTER_EMAIL=worker@honeycomb.invalid",
			"LC_ALL=C",
		},
	}
	h.git(root, "init", "--bare", "--initial-branch=main", h.origin)
	h.git(root, "init", "--initial-branch=main", h.seed)
	h.git(h.seed, "remote", "add", "origin", h.origin)
	h.writeFile(h.seed, "docs/notes.txt", "alpha\nbeta\ngamma\n")
	h.writeFile(h.seed, "files/keep.txt", "keep\n")
	h.git(h.seed, "add", "-A")
	h.git(h.seed, "commit", "-m", "initial")
	h.git(h.seed, "push", "origin", "main")
	h.git(h.origin, "symbolic-ref", "HEAD", "refs/heads/main")
	h.git(root, "clone", h.origin, h.work)
	return h
}

// git runs one git command and fails the test if it does not succeed.
func (h *repoHarness) git(dir string, args ...string) string {
	h.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = h.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		h.t.Fatalf("git %s in %s: %v\nstdout: %s\nstderr: %s", strings.Join(args, " "), dir, err, stdout.String(), stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

func (h *repoHarness) writeFile(dir, rel, content string) {
	h.t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		h.t.Fatalf("create %s: %v", filepath.Dir(full), err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		h.t.Fatalf("write %s: %v", full, err)
	}
}

// branchFrom creates a pull request branch from base, commits files onto it and
// pushes it to origin. It returns the head commit.
func (h *repoHarness) branchFrom(base, branch string, files map[string]string, message string) string {
	h.t.Helper()
	h.git(h.seed, "checkout", "--quiet", "-B", branch, base)
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		h.writeFile(h.seed, path, files[path])
	}
	h.git(h.seed, "add", "-A")
	h.git(h.seed, "commit", "--quiet", "-m", message)
	sha := h.git(h.seed, "rev-parse", "HEAD")
	h.git(h.seed, "push", "--quiet", "origin", "refs/heads/"+branch+":refs/heads/"+branch)
	return sha
}

// advanceMain commits onto main in the seed clone and pushes it, standing in
// for the work that lands on the base branch while pull requests are open.
func (h *repoHarness) advanceMain(files map[string]string, message string) string {
	h.t.Helper()
	h.git(h.seed, "checkout", "--quiet", "main")
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		h.writeFile(h.seed, path, files[path])
	}
	h.git(h.seed, "add", "-A")
	h.git(h.seed, "commit", "--quiet", "-m", message)
	sha := h.git(h.seed, "rev-parse", "HEAD")
	h.git(h.seed, "push", "--quiet", "origin", "main")
	return sha
}

func (h *repoHarness) mainTip() string {
	h.t.Helper()
	return h.git(h.origin, "rev-parse", "refs/heads/main")
}

// fileOnMain returns the content of one path on origin/main, and whether the
// path is there at all.
func (h *repoHarness) fileOnMain(path string) (string, bool) {
	h.t.Helper()
	cmd := exec.Command("git", "show", "refs/heads/main:"+path)
	cmd.Dir = h.origin
	cmd.Env = h.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return stdout.String(), true
}

// remoteBranches lists the branches origin holds.
func (h *repoHarness) remoteBranches() []string {
	h.t.Helper()
	out := h.git(h.origin, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// hasRemoteBranch reports whether origin still holds branch.
func (h *repoHarness) hasRemoteBranch(branch string) bool {
	h.t.Helper()
	for _, name := range h.remoteBranches() {
		if name == branch {
			return true
		}
	}
	return false
}

// fakePR is one pull request as the fake forge remembers it.
type fakePR struct {
	number      int
	headSHA     string
	branch      string
	baseBranch  string
	title       string
	author      string
	state       string
	mergeable   bool
	checks      []Check
	files       []string
	mergeCommit string
}

// fakeForge is the ForgeDriver the tests use. It answers from memory and, when
// asked to merge, performs the merge on the local bare origin, so the fast path
// moves origin/main exactly like the forge would.
type fakeForge struct {
	harness *repoHarness
	git     GitDriver

	mu          sync.Mutex
	prs         map[int]*fakePR
	mergeCalls  []int
	mergeErrors map[int]error
}

func newFakeForge(h *repoHarness, git GitDriver) *fakeForge {
	return &fakeForge{
		harness:     h,
		git:         git,
		prs:         make(map[int]*fakePR),
		mergeErrors: make(map[int]error),
	}
}

func (f *fakeForge) add(pr *fakePR) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pr.baseBranch == "" {
		pr.baseBranch = "main"
	}
	if pr.state == "" {
		pr.state = PRStateOpen
	}
	f.prs[pr.number] = pr
}

func (f *fakeForge) setChecks(number int, checks []Check) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pr, ok := f.prs[number]; ok {
		pr.checks = checks
	}
}

func (f *fakeForge) mergedNumbers() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []int
	for _, pr := range f.prs {
		if pr.state == PRStateMerged {
			out = append(out, pr.number)
		}
	}
	sort.Ints(out)
	return out
}

func (f *fakeForge) mergeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.mergeCalls)
}

func (f *fakeForge) PullRequest(_ context.Context, repo string, number int) (ForgePR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pr, ok := f.prs[number]
	if !ok {
		return ForgePR{}, fmt.Errorf("fake forge: no pull request #%d in %s", number, repo)
	}
	return ForgePR{
		Number:      pr.number,
		HeadSHA:     pr.headSHA,
		HeadRef:     "refs/heads/" + pr.branch,
		Branch:      pr.branch,
		BaseBranch:  pr.baseBranch,
		Title:       pr.title,
		Author:      pr.author,
		State:       pr.state,
		Mergeable:   pr.mergeable,
		MergeCommit: pr.mergeCommit,
	}, nil
}

func (f *fakeForge) ChangedFiles(_ context.Context, _ string, number int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pr, ok := f.prs[number]
	if !ok {
		return nil, fmt.Errorf("fake forge: no pull request #%d", number)
	}
	return append([]string(nil), pr.files...), nil
}

func (f *fakeForge) Checks(_ context.Context, _ string, sha string) ([]Check, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, pr := range f.prs {
		if pr.headSHA == sha {
			return append([]Check(nil), pr.checks...), nil
		}
	}
	return nil, nil
}

// Merge performs the fast path merge on the local bare origin.
func (f *fakeForge) Merge(ctx context.Context, _ string, number int, headSHA string, _ string) (ForgeMergeResult, error) {
	f.mu.Lock()
	f.mergeCalls = append(f.mergeCalls, number)
	pr, ok := f.prs[number]
	var injected error
	if ok {
		injected = f.mergeErrors[number]
	}
	head := ""
	mergeable := false
	if ok {
		head = pr.headSHA
		mergeable = pr.mergeable
	}
	f.mu.Unlock()

	if !ok {
		return ForgeMergeResult{}, fmt.Errorf("fake forge: no pull request #%d", number)
	}
	if injected != nil {
		return ForgeMergeResult{}, injected
	}
	if head != headSHA {
		return ForgeMergeResult{HeadMoved: true, Message: "the head branch was modified"}, nil
	}
	if !mergeable {
		return ForgeMergeResult{Conflict: true, Message: "the pull request is not mergeable"}, nil
	}

	// The forge can merge a head it can read; the local clone has to fetch the
	// branch first, exactly like a worker that pushed it from another machine.
	headBranch := ""
	f.mu.Lock()
	if current, ok := f.prs[number]; ok {
		headBranch = current.branch
	}
	f.mu.Unlock()
	fetched, err := f.git.FetchRef(ctx, f.harness.work, "origin", "refs/heads/"+headBranch, fmt.Sprintf("refs/mergetrain/forge-pr-%d", number))
	if err != nil {
		return ForgeMergeResult{}, err
	}
	if fetched != headSHA {
		return ForgeMergeResult{HeadMoved: true, Message: "the head branch was modified"}, nil
	}
	base, err := f.git.FetchBase(ctx, f.harness.work, "origin", "main")
	if err != nil {
		return ForgeMergeResult{}, err
	}
	worktree := filepath.Join(f.harness.root, fmt.Sprintf("fastpath-%d", number))
	branch := fmt.Sprintf("fastpath/%d", number)
	if err := f.git.WorktreeAdd(ctx, f.harness.work, worktree, branch, base); err != nil {
		return ForgeMergeResult{}, err
	}
	defer func() { _ = f.git.WorktreeRemove(context.WithoutCancel(ctx), f.harness.work, worktree) }()
	result, err := f.git.MergeIntoWorktree(ctx, worktree, headSHA)
	if err != nil {
		return ForgeMergeResult{}, err
	}
	if !result.Merged {
		return ForgeMergeResult{Conflict: true, Message: "conflicts: " + strings.Join(result.Conflicts, ", ")}, nil
	}
	if err := f.git.PushBranch(ctx, worktree, "origin", "HEAD:refs/heads/main"); err != nil {
		return ForgeMergeResult{}, err
	}

	f.mu.Lock()
	pr.state = PRStateMerged
	pr.mergeCommit = result.Commit
	f.mu.Unlock()
	return ForgeMergeResult{Merged: true, MergeCommit: result.Commit}, nil
}
