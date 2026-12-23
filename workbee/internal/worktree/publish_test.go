package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// fakePRClient records every pull request call. The interface it implements has
// no merge capability, so this fake cannot merge either.
type fakePRClient struct {
	mu        sync.Mutex
	existing  *PR
	findErr   error
	createErr error
	markErr   error
	updateErr error
	created   []PRSpec
	updated   []PRSpec
	marked    []string
	calls     []string
	nextID    int
	// preflightErr fails the client preflight and preflightCalls counts it.
	preflightErr   error
	preflightCalls int
}

// Preflight implements PreflightClient so every publish records one preflight
// call before it touches the repository.
func (c *fakePRClient) Preflight(_ context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.record("preflight")
	c.preflightCalls++
	return c.preflightErr
}

func (c *fakePRClient) record(call string) {
	c.calls = append(c.calls, call)
}

func (c *fakePRClient) FindPRByBranch(_ context.Context, branch string) (*PR, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.record("find:" + branch)
	if c.findErr != nil {
		return nil, c.findErr
	}
	if c.existing == nil || c.existing.Branch != branch {
		return nil, nil
	}
	clone := *c.existing
	return &clone, nil
}

func (c *fakePRClient) CreatePR(_ context.Context, spec PRSpec) (*PR, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.record("create")
	if c.createErr != nil {
		return nil, c.createErr
	}
	c.created = append(c.created, spec)
	c.nextID++
	pr := &PR{
		ID:         fmt.Sprintf("pr-%d", c.nextID),
		Number:     c.nextID,
		URL:        fmt.Sprintf("https://example.test/pr/%d", c.nextID),
		Branch:     spec.Branch,
		BaseBranch: spec.BaseBranch,
		Title:      spec.Title,
		Body:       spec.Body,
		Draft:      spec.Draft,
		State:      "open",
	}
	c.existing = pr
	return pr, nil
}

func (c *fakePRClient) MarkReady(_ context.Context, prID string) (*PR, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.record("mark_ready:" + prID)
	if c.markErr != nil {
		return nil, c.markErr
	}
	c.marked = append(c.marked, prID)
	if c.existing != nil && c.existing.ID == prID {
		c.existing.Draft = false
		clone := *c.existing
		return &clone, nil
	}
	return &PR{ID: prID}, nil
}

func (c *fakePRClient) UpdatePR(_ context.Context, prID string, spec PRSpec) (*PR, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.record("update:" + prID)
	if c.updateErr != nil {
		return nil, c.updateErr
	}
	c.updated = append(c.updated, spec)
	if c.existing != nil && c.existing.ID == prID {
		c.existing.Title = spec.Title
		c.existing.Body = spec.Body
		c.existing.Draft = spec.Draft
		clone := *c.existing
		return &clone, nil
	}
	return &PR{ID: prID, Title: spec.Title, Body: spec.Body, Draft: spec.Draft}, nil
}

// snapshot returns a copy of the recorded calls.
func (c *fakePRClient) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...)
}

func TestPRClientInterfaceHasNoMergeCapability(t *testing.T) {
	clientType := reflect.TypeOf((*PRClient)(nil)).Elem()
	if clientType.NumMethod() != 4 {
		t.Fatalf("PRClient has %d methods, want 4", clientType.NumMethod())
	}
	for index := 0; index < clientType.NumMethod(); index++ {
		name := clientType.Method(index).Name
		lowered := strings.ToLower(name)
		for _, banned := range []string{"merge", "squash", "rebase", "approve", "close"} {
			if strings.Contains(lowered, banned) {
				t.Errorf("PRClient exposes %q, which must never merge or approve pull requests", name)
			}
		}
	}
	for _, want := range []string{"FindPRByBranch", "CreatePR", "MarkReady", "UpdatePR"} {
		if _, ok := clientType.MethodByName(want); !ok {
			t.Errorf("PRClient is missing %s", want)
		}
	}
}

func TestPublishPRCreatesPullRequest(t *testing.T) {
	repo, req := newGuardRepo(t)
	client := &fakePRClient{}
	req.Client = client
	before := repo.head(t, repo.work)

	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if result.Action != ActionCreated {
		t.Errorf("action = %q, want %q", result.Action, ActionCreated)
	}
	if !result.Pushed {
		t.Error("result.Pushed = false, want true")
	}
	if result.Branch != publishRequestBranch || result.BaseBranch != "main" || result.Remote != "origin" {
		t.Errorf("result branches = %q -> %q on %q, want %q -> main on origin",
			result.Branch, result.BaseBranch, result.Remote, publishRequestBranch)
	}
	if result.PR == nil || result.PR.Draft {
		t.Errorf("result.PR = %+v, want a ready pull request", result.PR)
	}

	head := repo.head(t, repo.work)
	if head == before {
		t.Fatal("publish did not create a commit")
	}
	if result.CommitSHA != head {
		t.Errorf("result.CommitSHA = %s, want %s", result.CommitSHA, head)
	}
	if got := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); got != head {
		t.Errorf("remote refs/heads/%s = %q, want %s", publishRequestBranch, got, head)
	}
	if got := mustGit(t, repo.git, repo.work, "rev-parse", "--abbrev-ref", publishRequestBranch+"@{upstream}"); got != "origin/"+publishRequestBranch {
		t.Errorf("upstream of %s = %q, want origin/%s", publishRequestBranch, got, publishRequestBranch)
	}
	if got := mustGit(t, repo.git, repo.work, "log", "-1", "--pretty=%B"); got != req.CommitMessage {
		t.Errorf("commit message = %q, want %q", got, req.CommitMessage)
	}
	if got := mustGit(t, repo.git, repo.work, "show", "--name-only", "--pretty=format:", "HEAD"); got != "workbee/internal/worktree/pool.go" {
		t.Errorf("committed files = %q, want only workbee/internal/worktree/pool.go", got)
	}
	if got := mustGit(t, repo.git, repo.work, "status", "--porcelain"); got != "" {
		t.Errorf("working tree is dirty after publish: %q", got)
	}

	calls := client.snapshot()
	wantCalls := []string{"preflight", "find:" + publishRequestBranch, "create"}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("client calls = %v, want %v", calls, wantCalls)
	}
	if len(client.created) != 1 {
		t.Fatalf("created pull requests = %d, want 1", len(client.created))
	}
	spec := client.created[0]
	if spec.Branch != publishRequestBranch || spec.BaseBranch != "main" {
		t.Errorf("created spec branches = %q -> %q", spec.Branch, spec.BaseBranch)
	}
	if spec.Title != req.PRTitle || spec.Body != req.PRBody || spec.Draft != req.Draft {
		t.Errorf("created spec = %+v, want title %q body %q draft %v", spec, req.PRTitle, req.PRBody, req.Draft)
	}
}

func TestPublishPRMarksExistingDraftReady(t *testing.T) {
	repo, req := newGuardRepo(t)
	client := &fakePRClient{existing: &PR{
		ID:         "pr-7",
		Number:     7,
		URL:        "https://example.test/pr/7",
		Branch:     publishRequestBranch,
		BaseBranch: "main",
		Title:      "Draft warm pool",
		Body:       "Old draft body.",
		Draft:      true,
		State:      "open",
	}}
	req.Client = client
	req.Draft = false

	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if result.Action != ActionMarkedReady {
		t.Errorf("action = %q, want %q", result.Action, ActionMarkedReady)
	}
	if !result.Pushed {
		t.Error("result.Pushed = false, want true")
	}
	if got := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); got != result.CommitSHA {
		t.Errorf("remote ref = %q, want %s", got, result.CommitSHA)
	}

	calls := client.snapshot()
	wantCalls := []string{"preflight", "find:" + publishRequestBranch, "mark_ready:pr-7", "update:pr-7"}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("client calls = %v, want %v", calls, wantCalls)
	}
	if len(client.created) != 0 {
		t.Errorf("created pull requests = %d, want 0 for an existing draft", len(client.created))
	}
	if len(client.marked) != 1 || client.marked[0] != "pr-7" {
		t.Errorf("marked ready = %v, want [pr-7]", client.marked)
	}
	if len(client.updated) != 1 {
		t.Fatalf("updated pull requests = %d, want 1", len(client.updated))
	}
	if spec := client.updated[0]; spec.Title != req.PRTitle || spec.Body != req.PRBody || spec.Draft {
		t.Errorf("updated spec = %+v, want title %q body %q and draft false", spec, req.PRTitle, req.PRBody)
	}
	if result.PR == nil || result.PR.Draft {
		t.Errorf("result.PR = %+v, want a ready pull request", result.PR)
	}
}

func TestPublishPRKeepsExistingDraftWhenDraftIsRequested(t *testing.T) {
	repo, req := newGuardRepo(t)
	client := &fakePRClient{existing: &PR{
		ID:         "pr-7",
		Number:     7,
		URL:        "https://example.test/pr/7",
		Branch:     publishRequestBranch,
		BaseBranch: "main",
		Title:      "Draft warm pool",
		Body:       "Old draft body.",
		Draft:      true,
		State:      "open",
	}}
	req.Client = client
	req.Draft = true

	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if result.Action != ActionUpdated {
		t.Errorf("action = %q, want %q for a draft request on an existing draft", result.Action, ActionUpdated)
	}
	if got := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); got != result.CommitSHA {
		t.Errorf("remote ref = %q, want %s", got, result.CommitSHA)
	}
	wantCalls := []string{"preflight", "find:" + publishRequestBranch, "update:pr-7"}
	if calls := client.snapshot(); !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("client calls = %v, want %v so the draft is never marked ready", calls, wantCalls)
	}
	if len(client.marked) != 0 {
		t.Errorf("marked ready = %v, want none while a draft is requested", client.marked)
	}
	if len(client.updated) != 1 || !client.updated[0].Draft {
		t.Errorf("updated specs = %+v, want one draft update", client.updated)
	}
	if result.PR == nil || !result.PR.Draft {
		t.Errorf("result.PR = %+v, want the pull request to stay a draft", result.PR)
	}
}

func TestPublishPRUpdatesExistingReadyPullRequest(t *testing.T) {
	_, req := newGuardRepo(t)
	client := &fakePRClient{existing: &PR{
		ID:         "pr-9",
		Number:     9,
		URL:        "https://example.test/pr/9",
		Branch:     publishRequestBranch,
		BaseBranch: "main",
		Title:      "Stale title",
		Body:       "Stale body.",
		Draft:      false,
		State:      "open",
	}}
	req.Client = client

	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if result.Action != ActionUpdated {
		t.Errorf("action = %q, want %q", result.Action, ActionUpdated)
	}
	calls := client.snapshot()
	wantCalls := []string{"preflight", "find:" + publishRequestBranch, "update:pr-9"}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("client calls = %v, want %v", calls, wantCalls)
	}
	if len(client.created) != 0 || len(client.marked) != 0 {
		t.Errorf("created = %d marked = %d, want 0 and 0", len(client.created), len(client.marked))
	}
	if len(client.updated) != 1 {
		t.Fatalf("updated pull requests = %d, want 1", len(client.updated))
	}
	if spec := client.updated[0]; spec.Title != req.PRTitle || spec.Body != req.PRBody {
		t.Errorf("updated spec = %+v, want title %q body %q", spec, req.PRTitle, req.PRBody)
	}
}

func TestPublishPRNeverCommitsOrPushesWhenGuardFails(t *testing.T) {
	baseSetup := func(t *testing.T, repo testRepo) {
		t.Helper()
		mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
		writeFile(t, filepath.Join(repo.work, "workbee", "internal", "worktree", "pool.go"), "package worktree\n")
	}
	cases := []struct {
		name     string
		setup    func(t *testing.T, repo testRepo)
		mutate   func(req *PublishRequest)
		wantCode string
	}{
		{
			name:     "protected main branch",
			setup:    baseSetup,
			mutate:   func(req *PublishRequest) { req.HeadBranch = "main" },
			wantCode: CodeProtectedBranch,
		},
		{
			name:     "protected master branch",
			setup:    baseSetup,
			mutate:   func(req *PublishRequest) { req.HeadBranch = "master" },
			wantCode: CodeProtectedBranch,
		},
		{
			name: "forbidden env file",
			setup: func(t *testing.T, repo testRepo) {
				t.Helper()
				baseSetup(t, repo)
				writeFile(t, filepath.Join(repo.work, ".env"), "TOKEN=1\n")
			},
			wantCode: CodeForbiddenFile,
		},
		{
			name: "forbidden internal document",
			setup: func(t *testing.T, repo testRepo) {
				t.Helper()
				baseSetup(t, repo)
				writeFile(t, filepath.Join(repo.work, ".project-doc", "design.md"), "notes\n")
			},
			wantCode: CodeForbiddenFile,
		},
		{
			name: "forbidden database file",
			setup: func(t *testing.T, repo testRepo) {
				t.Helper()
				baseSetup(t, repo)
				writeFile(t, filepath.Join(repo.work, "state.db"), "sqlite\n")
			},
			wantCode: CodeForbiddenFile,
		},
		{
			name: "out of scope file",
			setup: func(t *testing.T, repo testRepo) {
				t.Helper()
				baseSetup(t, repo)
				writeFile(t, filepath.Join(repo.work, "hivework", "cmd", "main.go"), "package main\n")
			},
			wantCode: CodeOutOfScope,
		},
		{
			name:     "chinese commit message",
			setup:    baseSetup,
			mutate:   func(req *PublishRequest) { req.CommitMessage = "修正工作樹池的錯誤" },
			wantCode: CodeNonEnglish,
		},
		{
			name:     "chinese pull request body",
			setup:    baseSetup,
			mutate:   func(req *PublishRequest) { req.PRBody = "這個 PR 新增了工作樹預熱池。" },
			wantCode: CodeNonEnglish,
		},
		{
			name:     "ai attribution",
			setup:    baseSetup,
			mutate:   func(req *PublishRequest) { req.PRBody = "Generated with ChatGPT" },
			wantCode: CodeAIAttribution,
		},
		{
			name:     "empty pull request title",
			setup:    baseSetup,
			mutate:   func(req *PublishRequest) { req.PRTitle = "" },
			wantCode: CodeEmptyField,
		},
		{
			name:     "leaked work identifier",
			setup:    baseSetup,
			mutate:   func(req *PublishRequest) { req.CommitMessage = "feat: publish " + sampleWorkID() },
			wantCode: CodeInternalIdentifier,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newTestRepo(t)
			tc.setup(t, repo)
			client := &fakePRClient{}
			req := publishRequestFor(repo)
			req.Client = client
			if tc.mutate != nil {
				tc.mutate(&req)
			}
			head := repo.head(t, repo.work)
			remoteRef := "refs/heads/" + req.HeadBranch
			beforeRef := repo.remoteRef(t, remoteRef)
			statusBefore := mustGit(t, repo.git, repo.work, "status", "--porcelain")

			result, err := PublishPR(context.Background(), req)
			if result != nil {
				t.Errorf("result = %+v, want nil when the guard rejects the request", result)
			}
			var guardErr *GuardError
			if !errors.As(err, &guardErr) {
				t.Fatalf("error = %v, want a *GuardError", err)
			}
			if !guardErr.HasCode(tc.wantCode) {
				t.Errorf("codes = %v, want %s", guardErr.Codes(), tc.wantCode)
			}
			if after := repo.head(t, repo.work); after != head {
				t.Errorf("HEAD moved from %s to %s, want no commit", head, after)
			}
			if after := repo.remoteRef(t, remoteRef); after != beforeRef {
				t.Errorf("remote %s = %q, want it unchanged (%q)", remoteRef, after, beforeRef)
			}
			if calls := client.snapshot(); len(calls) != 0 {
				t.Errorf("client calls = %v, want none", calls)
			}
			if after := mustGit(t, repo.git, repo.work, "status", "--porcelain"); after != statusBefore {
				t.Errorf("worktree status changed to %q, want no staging", after)
			}
			staged, diffErr := tryGit(t, repo.git, repo.work, "diff", "--cached", "--name-only")
			if diffErr == nil && staged != "" {
				t.Errorf("staged files = %q, want none when the guard rejects the request", staged)
			}
		})
	}
}

func TestPublishPRRequiresPullRequestClient(t *testing.T) {
	repo, req := newGuardRepo(t)
	req.Client = nil
	head := repo.head(t, repo.work)

	if _, err := PublishPR(context.Background(), req); err == nil {
		t.Fatal("publish without a client = nil, want an error")
	}
	if after := repo.head(t, repo.work); after != head {
		t.Errorf("HEAD moved from %s to %s, want no commit", head, after)
	}
	if got := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); got != "" {
		t.Errorf("remote refs/heads/%s = %q, want the branch to stay unpushed", publishRequestBranch, got)
	}
}

func TestPublishPRRejectsBranchMismatch(t *testing.T) {
	repo, req := newGuardRepo(t)
	client := &fakePRClient{}
	req.Client = client
	req.HeadBranch = "feat/other"
	head := repo.head(t, repo.work)

	_, err := PublishPR(context.Background(), req)
	if err == nil {
		t.Fatal("publish from a different branch = nil, want an error")
	}
	if !strings.Contains(err.Error(), "is on branch") {
		t.Errorf("error = %v, want a branch mismatch description", err)
	}
	if after := repo.head(t, repo.work); after != head {
		t.Errorf("HEAD moved from %s to %s, want no commit", head, after)
	}
	if got := repo.remoteRef(t, "refs/heads/feat/other"); got != "" {
		t.Errorf("remote refs/heads/feat/other = %q, want nothing pushed", got)
	}
	if calls := client.snapshot(); len(calls) != 0 {
		t.Errorf("client calls = %v, want none", calls)
	}
}

func TestPublishPRStagesOnlyApprovedFiles(t *testing.T) {
	repo := newTestRepo(t)
	writeFile(t, filepath.Join(repo.work, ".gitignore"), "scratch.tmp\n")
	mustGit(t, repo.git, repo.work, "add", "--", ".gitignore")
	mustGit(t, repo.git, repo.work, "commit", "-m", "chore: ignore scratch files")
	// The pull request compares against the remote base branch, so the ignore
	// rule has to reach the remote instead of travelling with the branch.
	mustGit(t, repo.git, repo.work, "push", "origin", "main")
	mustGit(t, repo.git, repo.work, "checkout", "-b", publishRequestBranch)
	writeFile(t, filepath.Join(repo.work, "workbee", "internal", "worktree", "pool.go"), "package worktree\n")
	writeFile(t, filepath.Join(repo.work, "scratch.tmp"), "scratch\n")

	client := &fakePRClient{}
	req := publishRequestFor(repo)
	req.Client = client

	result, err := PublishPR(context.Background(), req)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if len(result.StagedFiles) != 1 || result.StagedFiles[0] != "workbee/internal/worktree/pool.go" {
		t.Errorf("staged files = %v, want only workbee/internal/worktree/pool.go", result.StagedFiles)
	}
	if got := mustGit(t, repo.git, repo.work, "show", "--name-only", "--pretty=format:", "HEAD"); got != "workbee/internal/worktree/pool.go" {
		t.Errorf("committed files = %q, want only the approved file", got)
	}
	if _, err := os.Stat(filepath.Join(repo.work, "scratch.tmp")); err != nil {
		t.Errorf("ignored scratch file was removed: %v", err)
	}
}

func TestPublishPRRejectsUnknownRemote(t *testing.T) {
	repo, req := newGuardRepo(t)
	client := &fakePRClient{}
	req.Client = client
	req.Remote = "upstream"
	head := repo.head(t, repo.work)

	_, err := PublishPR(context.Background(), req)
	if err == nil {
		t.Fatal("publish to an unknown remote = nil, want an error")
	}
	if !strings.Contains(err.Error(), "not configured") {
		t.Errorf("error = %v, want a missing remote description", err)
	}
	if after := repo.head(t, repo.work); after != head {
		t.Errorf("HEAD moved from %s to %s, want no commit", head, after)
	}
	if calls := client.snapshot(); len(calls) != 0 {
		t.Errorf("client calls = %v, want none", calls)
	}
}

func TestPublishPRReportsPushFailure(t *testing.T) {
	repo, req := newGuardRepo(t)
	hook := filepath.Join(repo.bare, "hooks", "pre-receive")
	writeFile(t, hook, "#!/bin/sh\necho rejected by test hook >&2\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatalf("make pre-receive hook executable: %v", err)
	}
	client := &fakePRClient{}
	req.Client = client

	result, err := PublishPR(context.Background(), req)
	if err == nil {
		t.Fatal("publish against a rejecting remote = nil, want an error")
	}
	if result == nil {
		t.Fatal("result = nil, want the committed sha to be reported")
	}
	if result.Pushed {
		t.Error("result.Pushed = true, want false when the push is rejected")
	}
	if result.CommitSHA == "" {
		t.Error("result.CommitSHA is empty, want the local commit")
	}
	if result.PR != nil || result.Action != "" {
		t.Errorf("result.PR = %+v action = %q, want no pull request", result.PR, result.Action)
	}
	if got := repo.remoteRef(t, "refs/heads/"+publishRequestBranch); got != "" {
		t.Errorf("remote refs/heads/%s = %q, want the push rejected", publishRequestBranch, got)
	}
	if calls := client.snapshot(); !reflect.DeepEqual(calls, []string{"preflight"}) {
		t.Errorf("client calls = %v, want only the preflight after a failed push", calls)
	}
}

func TestPublishPRPropagatesClientErrors(t *testing.T) {
	cases := []struct {
		name   string
		client *fakePRClient
	}{
		{"find fails", &fakePRClient{findErr: errors.New("lookup exploded")}},
		{"create fails", &fakePRClient{createErr: errors.New("create exploded")}},
		{"mark ready fails", &fakePRClient{
			existing: &PR{ID: "pr-3", Branch: publishRequestBranch, Draft: true},
			markErr:  errors.New("mark exploded"),
		}},
		{"update fails", &fakePRClient{
			existing:  &PR{ID: "pr-4", Branch: publishRequestBranch},
			updateErr: errors.New("update exploded"),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, req := newGuardRepo(t)
			req.Client = tc.client
			result, err := PublishPR(context.Background(), req)
			if err == nil {
				t.Fatal("publish = nil, want the client error")
			}
			if result == nil || !result.Pushed {
				t.Fatalf("result = %+v, want a pushed result so the caller knows about the push", result)
			}
			if result.PR != nil || result.Action != "" {
				t.Errorf("result.PR = %+v action = %q, want no pull request", result.PR, result.Action)
			}
		})
	}
}
