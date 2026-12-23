package worktree

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type ghCall struct {
	dir   string
	stdin string
	args  []string
}

type fakeGhRunner struct {
	calls   []ghCall
	handler func(args []string, stdin string) (GhResult, error)
}

func (f *fakeGhRunner) Run(_ context.Context, dir, stdin string, args ...string) (GhResult, error) {
	f.calls = append(f.calls, ghCall{dir: dir, stdin: stdin, args: append([]string(nil), args...)})
	if f.handler == nil {
		return GhResult{}, nil
	}
	return f.handler(args, stdin)
}

type stubRemoteGit struct {
	url   string
	err   error
	calls [][]string
}

func (s *stubRemoteGit) Run(_ context.Context, _ string, args ...string) (GitResult, error) {
	s.calls = append(s.calls, append([]string(nil), args...))
	if s.err != nil {
		return GitResult{ExitCode: 1}, s.err
	}
	return GitResult{Stdout: s.url + "\n"}, nil
}

// fakeToken builds a token shaped string at runtime so no credential shaped
// literal is ever written into the repository.
func fakeToken() string {
	return "ghp_" + strings.Repeat("0a1b2c3d", 5)
}

func githubClient(runner GhRunner, git GitRunner) GhCLIClient {
	return GhCLIClient{Dir: "/repo/worktree", Remote: "origin", Runner: runner, Git: git}
}

func TestGhClientPreflightErrorsAreReadable(t *testing.T) {
	t.Run("gh missing", func(t *testing.T) {
		runner := &fakeGhRunner{handler: func([]string, string) (GhResult, error) {
			return GhResult{}, ErrGhNotInstalled
		}}
		client := githubClient(runner, &stubRemoteGit{url: "git@github.com:owner/repo.git"})
		err := client.Preflight(context.Background())
		if !errors.Is(err, ErrGhNotInstalled) {
			t.Fatalf("error = %v, want ErrGhNotInstalled", err)
		}
		if !strings.Contains(err.Error(), "not installed") || !strings.Contains(err.Error(), "gh auth login") {
			t.Errorf("error = %q, want install and login guidance", err)
		}
	})

	t.Run("not logged in", func(t *testing.T) {
		runner := &fakeGhRunner{handler: func(args []string, _ string) (GhResult, error) {
			res := GhResult{ExitCode: 1, Stderr: "You are not logged into any GitHub hosts. Run gh auth login"}
			return res, &GhCommandError{Dir: "/repo/worktree", Args: args, Result: res}
		}}
		client := githubClient(runner, &stubRemoteGit{url: "git@github.com:owner/repo.git"})
		err := client.Preflight(context.Background())
		if !errors.Is(err, ErrGhNotLoggedIn) {
			t.Fatalf("error = %v, want ErrGhNotLoggedIn", err)
		}
		if !strings.Contains(err.Error(), "gh auth login") {
			t.Errorf("error = %q, want gh auth login guidance", err)
		}
	})

	t.Run("no remote", func(t *testing.T) {
		runner := &fakeGhRunner{handler: func([]string, string) (GhResult, error) { return GhResult{}, nil }}
		git := &stubRemoteGit{err: errors.New("fatal: No such remote 'origin'")}
		client := githubClient(runner, git)
		err := client.Preflight(context.Background())
		if !errors.Is(err, ErrNoRemote) {
			t.Fatalf("error = %v, want ErrNoRemote", err)
		}
		if !strings.Contains(err.Error(), "origin") {
			t.Errorf("error = %q, want the missing remote name", err)
		}
	})

	t.Run("non github remote", func(t *testing.T) {
		runner := &fakeGhRunner{handler: func([]string, string) (GhResult, error) { return GhResult{}, nil }}
		git := &stubRemoteGit{url: "https://gitlab.com/owner/repo.git"}
		client := githubClient(runner, git)
		err := client.Preflight(context.Background())
		if !errors.Is(err, ErrNotGitHubRemote) {
			t.Fatalf("error = %v, want ErrNotGitHubRemote", err)
		}
		if !strings.Contains(err.Error(), "gitlab.com") || !strings.Contains(err.Error(), "origin") {
			t.Errorf("error = %q, want the remote name and the offending host", err)
		}
		if strings.Contains(err.Error(), "https://") {
			t.Errorf("error = %q, want no remote URL echoed", err)
		}
	})

	t.Run("non github remote hides credentials", func(t *testing.T) {
		token := fakeToken()
		runner := &fakeGhRunner{handler: func([]string, string) (GhResult, error) { return GhResult{}, nil }}
		git := &stubRemoteGit{url: "https://oauth2:" + token + "@gitlab.com/owner/repo.git?private_token=" + token}
		client := githubClient(runner, git)
		err := client.Preflight(context.Background())
		if !errors.Is(err, ErrNotGitHubRemote) {
			t.Fatalf("error = %v, want ErrNotGitHubRemote", err)
		}
		if strings.Contains(err.Error(), token) {
			t.Errorf("error = %q, want the token masked", err)
		}
		if !strings.Contains(err.Error(), "gitlab.com") {
			t.Errorf("error = %q, want the offending host kept so the user can fix the remote", err)
		}
	})

	t.Run("auth status failure that is not a missing login", func(t *testing.T) {
		runner := &fakeGhRunner{handler: func(args []string, _ string) (GhResult, error) {
			res := GhResult{ExitCode: 1, Stderr: "error connecting to api.github.com: proxyconnect tcp: dial tcp: i/o timeout"}
			return res, &GhCommandError{Dir: "/repo/worktree", Args: args, Result: res}
		}}
		client := githubClient(runner, &stubRemoteGit{url: "git@github.com:owner/repo.git"})
		err := client.Preflight(context.Background())
		if errors.Is(err, ErrGhNotLoggedIn) {
			t.Fatalf("error = %v, want a proxy failure reported as itself and not as a missing login", err)
		}
		if err == nil || !strings.Contains(err.Error(), "proxyconnect") {
			t.Errorf("error = %v, want the gh failure reason included", err)
		}
	})

	t.Run("command failure never echoes URL credentials", func(t *testing.T) {
		token := fakeToken()
		runner := &fakeGhRunner{handler: func(args []string, _ string) (GhResult, error) {
			res := GhResult{ExitCode: 1, Stderr: "fatal: unable to access 'https://oauth2:" + token + "@github.com/owner/repo.git/': Could not resolve host"}
			return res, &GhCommandError{Dir: "/repo/worktree", Args: args, Result: res}
		}}
		client := githubClient(runner, &stubRemoteGit{url: "git@github.com:owner/repo.git"})
		_, err := client.FindPRByBranch(context.Background(), "feat/credentials")
		if err == nil {
			t.Fatal("error = nil, want the gh failure reported")
		}
		if strings.Contains(err.Error(), token) {
			t.Errorf("error = %q, want the token masked", err)
		}
		if !strings.Contains(err.Error(), "github.com") {
			t.Errorf("error = %q, want the host kept", err)
		}
	})

	t.Run("local bare remote is not github", func(t *testing.T) {
		repo := newTestRepo(t)
		runner := &fakeGhRunner{handler: func([]string, string) (GhResult, error) { return GhResult{}, nil }}
		client := GhCLIClient{Dir: repo.work, Remote: "origin", Runner: runner, Git: repo.git}
		err := client.Preflight(context.Background())
		if !errors.Is(err, ErrNotGitHubRemote) {
			t.Fatalf("error = %v, want ErrNotGitHubRemote for local bare remote", err)
		}
	})
}

func TestIsGitHubRemoteURL(t *testing.T) {
	cases := map[string]bool{
		"git@github.com:owner/repo.git":         true,
		"https://github.com/owner/repo.git":     true,
		"ssh://git@github.com/owner/repo.git":   true,
		"git://github.com/owner/repo.git":       true,
		"https://github.com:443/owner/repo.git": true,
		"github.com:owner/repo.git":             true,
		"git@gitlab.com:owner/repo.git":         false,
		"https://gitlab.com/owner/repo.git":     false,
		"/tmp/remote.git":                       false,
		"file:///tmp/remote.git":                false,
		"":                                      false,
	}
	for value, want := range cases {
		if got := isGitHubRemoteURL(value); got != want {
			t.Errorf("isGitHubRemoteURL(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestGhClientCreatePRUsesArgvAndStdin(t *testing.T) {
	runner := &fakeGhRunner{}
	runner.handler = func(args []string, stdin string) (GhResult, error) {
		if len(args) >= 2 && args[0] == "pr" && args[1] == "create" {
			return GhResult{Stdout: "Creating pull request for feat/weird-name into main in owner/repo\n\nhttps://github.com/owner/repo/pull/42\n"}, nil
		}
		return GhResult{}, errors.New("unexpected gh args: " + strings.Join(args, " "))
	}
	client := githubClient(runner, &stubRemoteGit{url: "git@github.com:owner/repo.git"})
	body := "- first bullet\n支援中文與空格\nsecond line"
	spec := PRSpec{
		Branch:     "feat/weird-name",
		BaseBranch: "main",
		Draft:      true,
		Title:      "feat: 支援中文 --looks-like-flag",
		Body:       body,
	}
	pr, err := client.CreatePR(context.Background(), spec)
	if err != nil {
		t.Fatalf("CreatePR error = %v", err)
	}
	if pr.Number != 42 || pr.URL != "https://github.com/owner/repo/pull/42" || pr.ID == "" {
		t.Errorf("PR = %+v, want URL and number 42", pr)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("gh calls = %+v, want only the create call without a repeated auth check", runner.calls)
	}
	create := runner.calls[0]
	if create.stdin != body {
		t.Errorf("create stdin = %q, want body over stdin", create.stdin)
	}
	for _, want := range []string{
		"pr",
		"create",
		"--head=feat/weird-name",
		"--base=main",
		"--title=feat: 支援中文 --looks-like-flag",
		"--body-file=-",
		"--draft",
	} {
		if !containsString(create.args, want) {
			t.Errorf("create args = %v, want %q", create.args, want)
		}
	}
	for _, arg := range create.args {
		if strings.Contains(strings.ToLower(arg), "merge") || strings.Contains(strings.ToLower(arg), "approve") {
			t.Errorf("gh create args %v must never merge or approve", create.args)
		}
	}
}

func TestGhClientFindReadyUpdate(t *testing.T) {
	runner := &fakeGhRunner{}
	runner.handler = func(args []string, stdin string) (GhResult, error) {
		switch {
		case len(args) >= 2 && args[0] == "auth":
			return GhResult{}, nil
		case len(args) >= 2 && args[0] == "pr" && args[1] == "list":
			return GhResult{Stdout: `[{"number":7,"url":"https://github.com/o/r/pull/7","headRefName":"feat/x","baseRefName":"main","title":"feat: x","body":"body","isDraft":true,"state":"OPEN"}]`}, nil
		case len(args) >= 2 && args[0] == "pr" && args[1] == "ready":
			return GhResult{}, nil
		case len(args) >= 2 && args[0] == "pr" && args[1] == "edit":
			return GhResult{}, nil
		}
		return GhResult{}, errors.New("unexpected args " + strings.Join(args, " "))
	}
	client := githubClient(runner, &stubRemoteGit{url: "https://github.com/o/r.git"})
	pr, err := client.FindPRByBranch(context.Background(), "feat/x")
	if err != nil {
		t.Fatalf("FindPRByBranch error = %v", err)
	}
	if pr == nil || pr.ID != "https://github.com/o/r/pull/7" || !pr.Draft || pr.BaseBranch != "main" || pr.Branch != "feat/x" {
		t.Fatalf("FindPRByBranch = %+v", pr)
	}
	listArgs := runner.calls[0].args
	if !containsString(listArgs, "--head=feat/x") || !containsString(listArgs, "--state=open") {
		t.Errorf("list args = %v, want head and state filters", listArgs)
	}

	ready, err := client.MarkReady(context.Background(), pr.ID)
	if err != nil {
		t.Fatalf("MarkReady error = %v", err)
	}
	if ready.Draft {
		t.Errorf("MarkReady result is still draft: %+v", ready)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("gh calls = %+v, want list then ready without repeated auth checks", runner.calls)
	}
	readyArgs := runner.calls[1].args
	if len(readyArgs) != 3 || readyArgs[0] != "pr" || readyArgs[1] != "ready" || readyArgs[2] != pr.ID {
		t.Errorf("ready args = %v, want pr ready <id>", readyArgs)
	}

	updated, err := client.UpdatePR(context.Background(), pr.ID, PRSpec{Branch: "feat/x", BaseBranch: "main", Title: "feat: new", Body: "- body\n"})
	if err != nil {
		t.Fatalf("UpdatePR error = %v", err)
	}
	if updated.Title != "feat: new" {
		t.Errorf("updated = %+v", updated)
	}
	if len(runner.calls) != 3 {
		t.Fatalf("gh calls = %+v, want edit after ready", runner.calls)
	}
	edit := runner.calls[2]
	if edit.stdin != "- body\n" {
		t.Errorf("edit stdin = %q, want body over stdin", edit.stdin)
	}
	for _, want := range []string{"--title=feat: new", "--body-file=-"} {
		if !containsString(edit.args, want) {
			t.Errorf("edit args = %v, want %q", edit.args, want)
		}
	}
}

func TestGhClientFindPRReturnsNilWhenNoneOpen(t *testing.T) {
	runner := &fakeGhRunner{}
	runner.handler = func(args []string, _ string) (GhResult, error) {
		if args[0] == "auth" {
			return GhResult{}, nil
		}
		return GhResult{Stdout: "[]"}, nil
	}
	client := githubClient(runner, &stubRemoteGit{url: "git@github.com:o/r.git"})
	pr, err := client.FindPRByBranch(context.Background(), "feat/none")
	if err != nil || pr != nil {
		t.Fatalf("FindPRByBranch = %+v, %v, want nil and nil error", pr, err)
	}
}
func TestGhClientPreflightChecksGithubHostnameOnce(t *testing.T) {
	runner := &fakeGhRunner{handler: func(args []string, _ string) (GhResult, error) {
		switch {
		case len(args) > 0 && args[0] == "auth":
			return GhResult{}, nil
		case len(args) >= 2 && args[0] == "pr" && args[1] == "list":
			return GhResult{Stdout: "[]"}, nil
		case len(args) >= 2 && args[0] == "pr" && args[1] == "ready":
			return GhResult{}, nil
		}
		return GhResult{}, errors.New("unexpected args " + strings.Join(args, " "))
	}}
	client := githubClient(runner, &stubRemoteGit{url: "git@github.com:owner/repo.git"})
	if err := client.Preflight(context.Background()); err != nil {
		t.Fatalf("Preflight error = %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("gh calls = %+v, want one auth status call", runner.calls)
	}
	authArgs := runner.calls[0].args
	if len(authArgs) != 4 || authArgs[0] != "auth" || authArgs[1] != "status" || authArgs[2] != "--hostname" || authArgs[3] != "github.com" {
		t.Errorf("auth args = %v, want auth status --hostname github.com", authArgs)
	}
	// Later pull request calls never repeat the auth check.
	if _, err := client.FindPRByBranch(context.Background(), "feat/x"); err != nil {
		t.Fatalf("FindPRByBranch error = %v", err)
	}
	if _, err := client.MarkReady(context.Background(), "https://github.com/o/r/pull/1"); err != nil {
		t.Fatalf("MarkReady error = %v", err)
	}
	for _, call := range runner.calls[1:] {
		if len(call.args) > 0 && call.args[0] == "auth" {
			t.Errorf("gh call %v repeated the auth check after preflight", call.args)
		}
	}
}
