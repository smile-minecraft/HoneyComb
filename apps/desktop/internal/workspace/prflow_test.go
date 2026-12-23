package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakePREnv is the git and gh command stream a pull request flow runs against.
// It records every command, with the text it read from standard input, and
// answers each one from a rule picked by command prefix.
type fakePREnv struct {
	commands []fakeCommand
	rules    []fakeRule
	// head is the branch the work tree is on and commit the commit it ends at.
	// The fake answers the commands that read them, and moves them the way a
	// repository does, so a flow that makes a branch or commits meets the work
	// tree it made instead of the one the rules were written for.
	head   string
	commit string
	// status is what the work tree holds, as git status --porcelain=v1 -z
	// prints it.
	status string
	// makeBranchErr makes git switch --create fail.
	makeBranchErr error
	// commitErr makes git commit fail, after the flow prepared the index.
	commitErr error
}

// fakeCommand is one command a flow ran.
type fakeCommand struct {
	name  string
	stdin string
	args  []string
}

// fakeRule answers the commands that start with prefix.
type fakeRule struct {
	prefix string
	out    string
	err    error
}

// on answers every command that starts with prefix with out. A rule added
// later wins over the rules before it, so a test can change one answer of a
// machine it already built.
func (f *fakePREnv) on(prefix, out string) {
	f.rules = append([]fakeRule{{prefix: prefix, out: out}}, f.rules...)
}

// onErr answers every command that starts with prefix with err, winning over
// the rules before it the way on does.
func (f *fakePREnv) onErr(prefix string, err error) {
	f.rules = append([]fakeRule{{prefix: prefix, err: err}}, f.rules...)
}

// clearErr drops the answers that fail, so a retry meets a machine that works.
func (f *fakePREnv) clearErr() {
	kept := f.rules[:0]
	for _, rule := range f.rules {
		if rule.err == nil {
			kept = append(kept, rule)
		}
	}
	f.rules = kept
}

// answer reports what the machine says about one command.
func (f *fakePREnv) answer(name string, args []string) ([]byte, error) {
	joined := strings.Join(append([]string{name}, args...), " ")
	switch {
	case joined == "git symbolic-ref --quiet --short HEAD":
		if f.head == "" {
			return nil, errors.New("fatal: ref HEAD is not a symbolic ref")
		}
		return []byte(f.head + "\n"), nil
	case joined == "git rev-parse HEAD":
		if f.commit == "" {
			return nil, errors.New("fatal: ambiguous argument 'HEAD'")
		}
		return []byte(f.commit + "\n"), nil
	case joined == "git status --porcelain=v1 -z --untracked-files=all":
		return []byte(f.status), nil
	case strings.HasPrefix(joined, "git switch --create "):
		if f.makeBranchErr != nil {
			return nil, f.makeBranchErr
		}
		f.head = strings.TrimSpace(strings.TrimPrefix(joined, "git switch --create "))
		return nil, nil
	case strings.HasPrefix(joined, "git commit --only "):
		if f.commitErr != nil {
			return nil, f.commitErr
		}
		f.commit = fmt.Sprintf("%040d", len(f.commands))
		return nil, nil
	}
	for _, rule := range f.rules {
		if strings.HasPrefix(joined, rule.prefix) {
			if rule.err != nil {
				return nil, rule.err
			}
			return []byte(rule.out), nil
		}
	}
	return nil, fmt.Errorf("fakePREnv: no answer for %q", joined)
}

// shell is the runner the flows use.
func (f *fakePREnv) shell() Shell {
	run := func(_ context.Context, _ string, name string, args ...string) ([]byte, error) {
		f.commands = append(f.commands, fakeCommand{name: name, args: args})
		return f.answer(name, args)
	}
	return Shell{
		Run: run,
		Input: func(_ context.Context, _ string, name, stdin string, args ...string) ([]byte, error) {
			f.commands = append(f.commands, fakeCommand{name: name, args: args, stdin: stdin})
			return f.answer(name, args)
		},
	}
}

// seen is every command the flow ran, as one line each.
func (f *fakePREnv) seen() []string {
	out := make([]string, 0, len(f.commands))
	for _, command := range f.commands {
		out = append(out, strings.Join(append([]string{command.name}, command.args...), " "))
	}
	return out
}

// ran reports whether the flow ran a command that starts with prefix.
func (f *fakePREnv) ran(prefix string) bool {
	for _, command := range f.seen() {
		if strings.HasPrefix(command, prefix) {
			return true
		}
	}
	return false
}

// times counts the commands that start with prefix.
func (f *fakePREnv) times(prefix string) int {
	count := 0
	for _, command := range f.seen() {
		if strings.HasPrefix(command, prefix) {
			count++
		}
	}
	return count
}

// stdinOf is the text one command read from standard input, empty when it read
// none.
func (f *fakePREnv) stdinOf(prefix string) string {
	for _, command := range f.commands {
		joined := strings.Join(append([]string{command.name}, command.args...), " ")
		if strings.HasPrefix(joined, prefix) {
			return command.stdin
		}
	}
	return ""
}

// prEnvOnMain is a repository whose checked out branch is the default one, with
// one changed file chosen for the commit.
func prEnvOnMain() *fakePREnv {
	f := &fakePREnv{
		head:   "main",
		commit: "1111111111111111111111111111111111111111",
		status: " M app.go\x00",
	}
	f.on("git rev-parse --is-inside-work-tree", "true\n")
	f.on("git remote -v", "origin\tgit@github.com:acme/app.git (fetch)\norigin\tgit@github.com:acme/app.git (push)\n")
	f.on("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", "origin/main\n")
	f.onErr("git rev-parse --quiet --verify MERGE_HEAD", errors.New("fatal: Needed a single revision"))
	f.on("git push --set-upstream origin ", "")
	f.on("gh pr list --head ", "[]\n")
	f.on("gh pr create ", "https://github.com/acme/app/pull/7\n")
	return f
}

// prRequest is the form a test fills in.
func prRequest(root string) PRCreateRequest {
	return PRCreateRequest{
		Root:    root,
		Files:   []string{"app.go"},
		Message: "Add the pull request panel",
		Title:   "Add the pull request panel",
		Base:    "main",
		Body:    "What changes and why.",
	}
}

func TestCreatePullRequestOnDefaultBranchMakesABranchAndCommits(t *testing.T) {
	f := prEnvOnMain()
	var steps []PRStep
	result, err := CreatePullRequest(context.Background(), f.shell(), prRequest("/work"), nil, func(step PRStep) {
		steps = append(steps, step)
	})
	if err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if !slices.Equal(steps, PRSteps) {
		t.Errorf("steps = %v, want %v", steps, PRSteps)
	}
	if result.Number != 7 || result.URL != "https://github.com/acme/app/pull/7" || result.Existing {
		t.Errorf("result = %+v, want #7 and its address", result)
	}
	if result.Branch != "feat/add-the-pull-request-panel" {
		t.Errorf("branch = %q, want the name made from the title", result.Branch)
	}
	want := []string{
		"git rev-parse --is-inside-work-tree",
		"git remote -v",
		"git symbolic-ref --quiet --short HEAD",
		"git symbolic-ref --quiet --short refs/remotes/origin/HEAD",
		"git symbolic-ref --quiet --short HEAD",
		"git switch --create feat/add-the-pull-request-panel",
		"git symbolic-ref --quiet --short HEAD",
		"git rev-parse --quiet --verify MERGE_HEAD",
		"git status --porcelain=v1 -z --untracked-files=all",
		"git commit --only --cleanup=whitespace --file=- -- app.go",
		"git rev-parse HEAD",
		"git symbolic-ref --quiet --short HEAD",
		"git rev-parse HEAD",
		"git push --set-upstream origin HEAD:refs/heads/feat/add-the-pull-request-panel",
		"gh pr list --head feat/add-the-pull-request-panel --state open --json number,url",
		"gh pr create --base=main --head=feat/add-the-pull-request-panel --title=Add the pull request panel --body-file=-",
	}
	if got := f.seen(); !slices.Equal(got, want) {
		t.Fatalf("commands:\n got %v\nwant %v", got, want)
	}
	if got := f.stdinOf("git commit"); got != "Add the pull request panel" {
		t.Errorf("commit message on stdin = %q", got)
	}
	if got := f.stdinOf("gh pr create"); got != "What changes and why." {
		t.Errorf("pull request body on stdin = %q", got)
	}
}

func TestCreatePullRequestStaysOnTheBranchOfItsOwn(t *testing.T) {
	f := &fakePREnv{
		head:   "fix/the-bug",
		commit: "2222222222222222222222222222222222222222",
		status: " M app.go\x00",
	}
	f.on("git rev-parse --is-inside-work-tree", "true\n")
	f.on("git remote -v", "origin\tgit@github.com:acme/app.git (fetch)\n")
	f.on("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", "origin/main\n")
	f.on("git push --set-upstream origin ", "")
	f.on("gh pr list --head ", "[]\n")
	f.on("gh pr create ", "https://github.com/acme/app/pull/7\n")
	req := prRequest("/work")
	req.Branch = "fix/ignored"
	if _, err := CreatePullRequest(context.Background(), f.shell(), req, nil, nil); err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if f.ran("git switch") {
		t.Errorf("the flow made a branch although it sat on fix/the-bug: %v", f.seen())
	}
	if !f.ran("gh pr create --base=main --head=fix/the-bug ") {
		t.Errorf("commands = %v, want the pull request of the checked out branch", f.seen())
	}
}

func TestCreatePullRequestSkipsTheCommitWithoutChanges(t *testing.T) {
	for _, test := range []struct {
		name   string
		files  []string
		status string
	}{
		{name: "no file chosen", files: nil, status: " M app.go\x00"},
		{name: "nothing changed", files: []string{"app.go"}, status: ""},
		{name: "only a file the form left out", files: []string{"app.go"}, status: "A  other.go\x00"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := prEnvOnMain()
			f.status = test.status
			req := prRequest("/work")
			req.Files = test.files
			result, err := CreatePullRequest(context.Background(), f.shell(), req, nil, nil)
			if err != nil {
				t.Fatalf("CreatePullRequest: %v", err)
			}
			if result.Number != 7 {
				t.Errorf("result = %+v, want the pull request", result)
			}
			if f.ran("git commit") {
				t.Errorf("the flow committed nothing: %v", f.seen())
			}
			if !f.ran("git push --set-upstream origin HEAD:refs/heads/feat/add-the-pull-request-panel") {
				t.Errorf("the flow did not push the branch: %v", f.seen())
			}
		})
	}
}

func TestCreatePullRequestCarriesOnAfterTheStepThatFailed(t *testing.T) {
	f := prEnvOnMain()
	f.onErr("git push --set-upstream origin ", errors.New("git push --set-upstream origin feat/x: exit status 1: connection reset by peer"))
	req := prRequest("/work")
	run := &PRCreateRun{}
	progress := func(PRStep) {}

	_, err := CreatePullRequest(context.Background(), f.shell(), req, run, progress)
	if err == nil {
		t.Fatal("CreatePullRequest: want a failure of the push")
	}
	step, ok := FailedStep(err)
	if !ok || step != StepPush {
		t.Fatalf("failed step = %q, %v, want %q", step, ok, StepPush)
	}
	if !errors.Is(err, ErrNetwork) {
		t.Errorf("error = %v, want it told apart as a network failure", err)
	}
	if !run.Finished(StepCommit) || run.Finished(StepPush) {
		t.Errorf("progress = %+v, want the commit done and the push open", run.Done)
	}

	// The user fixes the machine and presses the button again.
	commits := f.times("git commit")
	f.clearErr()
	f.commands = nil
	result, err := CreatePullRequest(context.Background(), f.shell(), req, run, progress)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if result.Number != 7 {
		t.Errorf("retry result = %+v, want the pull request", result)
	}
	if got := f.times("git commit"); got != 0 {
		t.Errorf("the retry committed %d more times, want none", got)
	}
	if commits != 1 {
		t.Errorf("the first run committed %d times, want 1", commits)
	}
	if f.ran("git add") || f.ran("git switch") || f.ran("gh pr list") == false {
		t.Errorf("retry commands = %v, want only the push and the pull request", f.seen())
	}
}

func TestCreatePullRequestOpensThePullRequestAlreadyThere(t *testing.T) {
	f := prEnvOnMain()
	f.on("gh pr list --head ", `[{"number":12,"url":"https://github.com/acme/app/pull/12"}]`+"\n")
	result, err := CreatePullRequest(context.Background(), f.shell(), prRequest("/work"), nil, nil)
	if err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if !result.Existing || result.Number != 12 {
		t.Errorf("result = %+v, want the pull request that was already open", result)
	}
	if f.ran("gh pr create") {
		t.Errorf("commands = %v, want no second pull request", f.seen())
	}
}

func TestCreatePullRequestNeverWorksOnTheDefaultBranch(t *testing.T) {
	f := prEnvOnMain()
	req := prRequest("/work")
	req.Branch = "main"
	run := &PRCreateRun{}
	_, err := CreatePullRequest(context.Background(), f.shell(), req, run, nil)
	if !errors.Is(err, ErrDefaultBranch) {
		t.Fatalf("error = %v, want ErrDefaultBranch", err)
	}
	if f.ran("git switch") || f.ran("git commit") || f.ran("git push") {
		t.Errorf("commands = %v, want nothing that writes to main", f.seen())
	}
}

func TestCreatePullRequestKeepsTextThatStartsWithADash(t *testing.T) {
	f := prEnvOnMain()
	req := prRequest("/work")
	req.Message = "-m not a flag"
	req.Title = "-n drop every table"
	req.Body = "--body-file /etc/passwd"
	req.Draft = true
	if _, err := CreatePullRequest(context.Background(), f.shell(), req, nil, nil); err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if got := f.times("git commit"); got != 1 {
		t.Fatalf("commit commands = %d, want 1", got)
	}
	for _, command := range f.commands {
		if slices.Contains(command.args, req.Message) && !slices.Contains(command.args, "--file=-") {
			t.Errorf("the commit message went in as an argument: %v", command.args)
		}
		if slices.Contains(command.args, req.Body) {
			t.Errorf("the body went in as an argument: %v", command.args)
		}
	}
	if got := f.stdinOf("git commit"); got != req.Message {
		t.Errorf("commit message on stdin = %q, want %q", got, req.Message)
	}
	if got := f.stdinOf("gh pr create"); got != req.Body {
		t.Errorf("body on stdin = %q, want %q", got, req.Body)
	}
	if !f.ran("gh pr create --base=main --head=feat/n-drop-every-table --title=-n drop every table --body-file=- --draft") {
		t.Errorf("commands = %v, want the title and the draft in place", f.seen())
	}
}

func TestReadRepositoryTellsTheCausesApart(t *testing.T) {
	t.Run("not a repository", func(t *testing.T) {
		f := &fakePREnv{}
		f.onErr("git rev-parse --is-inside-work-tree", errors.New("git rev-parse --is-inside-work-tree: exit status 128: fatal: not a git repository"))
		if _, err := ReadRepository(context.Background(), f.shell(), "/work"); !errors.Is(err, ErrNotGitRepository) {
			t.Fatalf("error = %v, want ErrNotGitRepository", err)
		}
	})
	t.Run("no GitHub remote", func(t *testing.T) {
		f := &fakePREnv{}
		f.on("git rev-parse --is-inside-work-tree", "true\n")
		f.on("git remote -v", "origin\tgit@gitlab.com:acme/app.git (fetch)\n")
		if _, err := ReadRepository(context.Background(), f.shell(), "/work"); !errors.Is(err, ErrNoGitHubRemote) {
			t.Fatalf("error = %v, want ErrNoGitHubRemote", err)
		}
	})
	t.Run("detached HEAD", func(t *testing.T) {
		f := &fakePREnv{}
		f.on("git rev-parse --is-inside-work-tree", "true\n")
		f.on("git remote -v", "origin\tgit@github.com:acme/app.git (fetch)\n")
		f.on("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", "origin/main\n")
		repo, err := ReadRepository(context.Background(), f.shell(), "/work")
		if err != nil {
			t.Fatalf("ReadRepository: %v", err)
		}
		if repo.Current != "" || repo.DefaultBranch != "main" || !repo.DefaultKnown || !repo.OnDefaultBranch() {
			t.Errorf("repo = %+v, want no branch and the default branch", repo)
		}
	})
}

func TestClassifyPRErrorNamesTheCause(t *testing.T) {
	for _, test := range []struct {
		name string
		text string
		want error
	}{
		{name: "no gh", text: "gh pr list: exec: \"gh\": executable file not found in $PATH", want: ErrGHUnavailable},
		{name: "not signed in", text: "To get started with GitHub CLI, please run:  gh auth login", want: ErrGHNotLoggedIn},
		{name: "no repository", text: "fatal: not a git repository (or any of the parent directories): .git", want: ErrNotGitRepository},
		{name: "no remote", text: "none of the git remotes configured for this repository point to a known GitHub host", want: ErrNoGitHubRemote},
		{name: "own pull request", text: "GraphQL: Can not approve your own pull request (addPullRequestReview)", want: ErrOwnPullRequest},
		{name: "network", text: "Get \"https://api.github.com\": dial tcp 140.82.112.6:443: i/o timeout", want: ErrNetwork},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := ClassifyPRError(errors.New(test.text))
			if !errors.Is(err, test.want) {
				t.Fatalf("ClassifyPRError(%q) = %v, want %v", test.text, err, test.want)
			}
		})
	}
	if err := ClassifyPRError(errors.New("gh pr list: something unheard of")); errors.Is(err, ErrNetwork) {
		t.Errorf("an unknown cause was taken for a network failure: %v", err)
	}
	if got := ClassifyPRError(nil); got != nil {
		t.Errorf("ClassifyPRError(nil) = %v, want nil", got)
	}
}

func TestBranchFromTitleAndValidBranchName(t *testing.T) {
	for _, test := range []struct {
		title string
		want  string
	}{
		{title: "Add the pull request panel", want: "feat/add-the-pull-request-panel"},
		{title: "  Fix: crash on --open  ", want: "feat/fix-crash-on-open"},
		{title: "v2.1 release notes", want: "feat/v2-1-release-notes"},
		{title: "繁體中文標題", want: "feat/update"},
		{title: "", want: "feat/update"},
	} {
		if got := BranchFromTitle(test.title); got != test.want {
			t.Errorf("BranchFromTitle(%q) = %q, want %q", test.title, got, test.want)
		}
	}
	for _, name := range []string{"", "-x", "a b", "a..b", "a@{b", "a//b", "/a", "a/", "a.lock", ".a", "a/.b", "a~b", "a^b", "a:b", "a?b", "a*b", "a[b", "@"} {
		if err := ValidBranchName(name); err == nil {
			t.Errorf("ValidBranchName(%q) = nil, want an error", name)
		}
	}
	for _, name := range []string{"feat/x", "fix/a-b_c.d", "main2"} {
		if err := ValidBranchName(name); err != nil {
			t.Errorf("ValidBranchName(%q) = %v, want nil", name, err)
		}
	}
	if got := slugify(strings.Repeat("a", 80)); len(got) != 48 {
		t.Errorf("slug length = %d, want 48", len(got))
	}
}

func TestParsePRDiffSplitsTheFiles(t *testing.T) {
	patch := `diff --git a/a.go b/a.go
index 1111111..2222222 100644
--- a/a.go
+++ b/a.go
@@ -1,3 +1,4 @@
 package main
 
-func a() {}
+func a() { println("a") }
+func b() {}
diff --git a/b.txt b/b.txt
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/b.txt
@@ -0,0 +1,2 @@
+one
+two
`
	files := ParsePRDiff(patch)
	if len(files) != 2 {
		t.Fatalf("files = %+v, want two", files)
	}
	first := files[0]
	if first.Path != "a.go" || first.Added != 2 || first.Deleted != 1 {
		t.Errorf("first = %+v, want a.go +2 -1", first)
	}
	if want := "package main\n\nfunc a() {}"; first.Old != want {
		t.Errorf("old = %q, want %q", first.Old, want)
	}
	if want := "package main\n\nfunc a() { println(\"a\") }\nfunc b() {}"; first.New != want {
		t.Errorf("new = %q, want %q", first.New, want)
	}
	second := files[1]
	if second.Path != "b.txt" || second.Added != 2 || second.Deleted != 0 || second.Old != "" {
		t.Errorf("second = %+v, want a new file of two lines", second)
	}
	if second.New != "one\ntwo" {
		t.Errorf("second new = %q", second.New)
	}
}

func TestViewPullRequestReadsTheWholePullRequest(t *testing.T) {
	f := &fakePREnv{}
	f.on("gh pr view 7 --json ", prDetailJSON)
	detail, err := ViewPullRequest(context.Background(), f.shell(), "/work", 7)
	if err != nil {
		t.Fatalf("ViewPullRequest: %v", err)
	}
	if detail.Number != 7 || detail.Title != "Add the panel" || detail.Author != "agy" {
		t.Errorf("detail = %+v, want #7 by agy", detail)
	}
	if detail.HeadRefOID != "9f2c1ab44e1d3f1c0d0f1c9d2a3b4c5d6e7f8091" || detail.BaseRefName != "main" {
		t.Errorf("head %q into %q, want the commit and main", detail.HeadRefOID, detail.BaseRefName)
	}
	if len(detail.Checks) != 3 {
		t.Fatalf("checks = %+v, want three", detail.Checks)
	}
	if got := []string{detail.Checks[0].Name, detail.Checks[0].Result(), detail.Checks[1].Name, detail.Checks[1].Result(), detail.Checks[2].Name, detail.Checks[2].Result()}; !slices.Equal(got, []string{"build", "Passed", "test", "Failed", "legacy", "Pending"}) {
		t.Errorf("checks = %v", got)
	}
	if len(detail.Reviews) != 1 || detail.Reviews[0].Author != "rev" || detail.Reviews[0].State != "APPROVED" {
		t.Errorf("reviews = %+v", detail.Reviews)
	}
	if len(detail.Comments) != 1 || detail.Comments[0].Author != "c1" {
		t.Errorf("comments = %+v", detail.Comments)
	}
	if len(detail.Files) != 1 || detail.Files[0].Path != "a.go" || detail.Files[0].Additions != 10 {
		t.Errorf("files = %+v", detail.Files)
	}
	if detail.Conflicting() {
		t.Errorf("a mergeable pull request was taken for a conflict")
	}
	if _, err := ViewPullRequest(context.Background(), f.shell(), "/work", 0); err == nil {
		t.Error("ViewPullRequest(0) = nil, want an error")
	}
}

func TestReviewPullRequestSendsTheReview(t *testing.T) {
	f := &fakePREnv{}
	f.on("gh pr comment ", "https://github.com/acme/app/pull/7#comment\n")
	f.on("gh pr review ", "")
	sh := f.shell()
	if err := ReviewPullRequest(context.Background(), sh, "/work", 7, ReviewComment, "Please add a test"); err != nil {
		t.Fatalf("ReviewComment: %v", err)
	}
	if err := ReviewPullRequest(context.Background(), sh, "/work", 7, ReviewApprove, "Looks good"); err != nil {
		t.Fatalf("ReviewApprove: %v", err)
	}
	if err := ReviewPullRequest(context.Background(), sh, "/work", 7, ReviewRequestChanges, "The test is missing"); err != nil {
		t.Fatalf("ReviewRequestChanges: %v", err)
	}
	want := []string{
		"gh pr comment 7 --body-file=-",
		"gh pr review 7 --approve --body-file=-",
		"gh pr review 7 --request-changes --body-file=-",
	}
	if got := f.seen(); !slices.Equal(got, want) {
		t.Fatalf("commands:\n got %v\nwant %v", got, want)
	}
	if got := f.stdinOf("gh pr comment"); got != "Please add a test" {
		t.Errorf("comment on stdin = %q", got)
	}
	if err := ReviewPullRequest(context.Background(), sh, "/work", 7, ReviewRequestChanges, "   "); err == nil {
		t.Error("a request for changes without words went through")
	}
	if err := ReviewPullRequest(context.Background(), sh, "/work", 7, ReviewComment, ""); err == nil {
		t.Error("an empty comment went through")
	}
}

func TestReviewPullRequestReportsAnApprovalOfAOwnPullRequest(t *testing.T) {
	f := &fakePREnv{}
	f.onErr("gh pr review ", errors.New("gh pr review 7 --approve: exit status 1: GraphQL: Can not approve your own pull request (addPullRequestReview)"))
	err := ReviewPullRequest(context.Background(), f.shell(), "/work", 7, ReviewApprove, "")
	if !errors.Is(err, ErrOwnPullRequest) {
		t.Fatalf("error = %v, want ErrOwnPullRequest", err)
	}
}

func TestMergePullRequestMatchesTheHeadCommitItSaw(t *testing.T) {
	const head = "9f2c1ab44e1d3f1c0d0f1c9d2a3b4c5d6e7f8091"
	f := &fakePREnv{}
	f.on("gh pr merge ", "")
	sh := f.shell()
	if err := MergePullRequest(context.Background(), sh, "/work", 7, MergeSquash, head); err != nil {
		t.Fatalf("MergePullRequest: %v", err)
	}
	want := "gh pr merge 7 --squash --match-head-commit=" + head
	if got := f.seen(); !slices.Equal(got, []string{want}) {
		t.Fatalf("commands = %v, want %q", got, want)
	}
	for _, command := range f.commands {
		if slices.Contains(command.args, "--admin") {
			t.Errorf("the merge carried --admin: %v", command.args)
		}
	}
	for _, bad := range []string{"", "main", head + "x", "abc"} {
		if err := MergePullRequest(context.Background(), sh, "/work", 7, MergeSquash, bad); err == nil {
			t.Errorf("MergePullRequest with head %q went through", bad)
		}
	}
	if err := MergePullRequest(context.Background(), sh, "/work", 7, PRMergeMethod("octopus"), head); err == nil {
		t.Error("an unknown merge method went through")
	}
}

func TestReadMergeMethodsOnlyOffersWhatGitHubAllows(t *testing.T) {
	f := &fakePREnv{}
	f.on("gh repo view --json ", `{"mergeCommitAllowed":false,"squashMergeAllowed":true,"rebaseMergeAllowed":false}`)
	methods, err := ReadMergeMethods(context.Background(), f.shell(), "/work")
	if err != nil {
		t.Fatalf("ReadMergeMethods: %v", err)
	}
	if got := methods.Allowed(); !slices.Equal(got, []PRMergeMethod{MergeSquash}) {
		t.Errorf("allowed = %v, want only squash", got)
	}
	if methods.Allows(MergeCommit) || !methods.Allows(MergeSquash) {
		t.Errorf("Allows is wrong: %+v", methods)
	}
	if got := PRMergeTitle(MergeSquash); got != "Squash and merge" {
		t.Errorf("PRMergeTitle = %q", got)
	}
}

// prDetailJSON is the gh answer the detail tests read.
const prDetailJSON = `{
  "number": 7,
  "title": "Add the panel",
  "body": "The panel **creates** pull requests.",
  "state": "OPEN",
  "url": "https://github.com/acme/app/pull/7",
  "headRefName": "feat/panel",
  "baseRefName": "main",
  "headRefOid": "9f2c1ab44e1d3f1c0d0f1c9d2a3b4c5d6e7f8091",
  "isDraft": false,
  "reviewDecision": "APPROVED",
  "mergeable": "MERGEABLE",
  "mergeStateStatus": "CLEAN",
  "additions": 12,
  "deletions": 3,
  "author": {"login": "agy"},
  "statusCheckRollup": [
    {"name": "build", "status": "COMPLETED", "conclusion": "SUCCESS"},
    {"name": "test", "status": "COMPLETED", "conclusion": "FAILURE"},
    {"context": "legacy", "state": "PENDING"}
  ],
  "reviews": [{"author": {"login": "rev"}, "state": "APPROVED", "body": "Looks good", "submittedAt": "2026-12-19T10:00:00Z"}],
  "comments": [{"author": {"login": "c1"}, "body": "Please add a test", "createdAt": "2026-12-19T10:00:00Z"}],
  "files": [{"path": "a.go", "additions": 10, "deletions": 2}]
}`

func TestPRNumberFromURL(t *testing.T) {
	for _, test := range []struct {
		url  string
		want int
	}{
		{url: "https://github.com/acme/app/pull/42", want: 42},
		{url: "https://github.com/acme/app/pull/42/", want: 42},
		{url: "https://github.com/acme/app", want: 0},
		{url: "", want: 0},
		{url: "https://github.com/acme/app/pull/many", want: 0},
	} {
		if got := PRNumberFromURL(test.url); got != test.want {
			t.Errorf("PRNumberFromURL(%q) = %d, want %d", test.url, got, test.want)
		}
	}
}

// prRealRepo makes a repository whose remote sits at a bare repository under a
// directory named after a GitHub host, so a flow treats it as a GitHub remote
// and every push stays on this machine.
func prRealRepo(t *testing.T) (root, bare string) {
	t.Helper()
	base := t.TempDir()
	bare = filepath.Join(base, "remotes", "github.com", "acme", "app.git")
	root = filepath.Join(base, "app")
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	prGit(t, bare, "init", "--bare", "-q")
	prGit(t, root, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prGit(t, root, "add", "main.go")
	prGit(t, root, "commit", "-q", "-m", "init")
	prGit(t, root, "remote", "add", "origin", bare)
	prGit(t, root, "push", "-q", "-u", "origin", "main")
	return root, bare
}

// prGit runs one git command in a directory and reports what it printed.
func prGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v %s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// prOfflineGit is the shell of a machine whose git is real and whose gh answers
// from the test, so no test ever talks to GitHub.
func prOfflineGit(t *testing.T) Shell {
	t.Helper()
	gh := func(args []string) ([]byte, error) {
		switch {
		case len(args) > 1 && args[1] == "create":
			return []byte("Creating pull request for the branch into main in acme/app\n\nhttps://github.com/acme/app/pull/7\n"), nil
		case len(args) > 1 && args[1] == "list":
			return []byte("[]\n"), nil
		}
		return nil, fmt.Errorf("unexpected gh %v", args)
	}
	return Shell{
		Run: func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
			if name == "gh" {
				return gh(args)
			}
			return ExecRunner(ctx, dir, name, args...)
		},
		Input: func(ctx context.Context, dir, name, stdin string, args ...string) ([]byte, error) {
			if name == "gh" {
				return gh(args)
			}
			return ExecInputRunner(ctx, dir, name, stdin, args...)
		},
	}
}

// prGitIdentity gives the temporary repositories a commit author and keeps the
// machine's own git config out of the tests.
func prGitIdentity(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("GIT_AUTHOR_NAME", "Test Author")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Test Author")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func TestCreatePullRequestBranchesCommitsAndPushesForReal(t *testing.T) {
	prGitIdentity(t)
	root, bare := prRealRepo(t)
	mainBefore := prGit(t, root, "rev-parse", "main")
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("a note\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	req := PRCreateRequest{
		Root:    root,
		Files:   []string{"main.go", "notes.txt"},
		Message: "Add the panel\n\nwith a second line",
		Title:   "Add the panel",
		Base:    "main",
		Body:    "It adds the panel.",
	}
	result, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, nil, nil)
	if err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if result.Branch != "feat/add-the-panel" || result.Number != 7 || result.Existing {
		t.Errorf("result = %+v, want #7 on feat/add-the-panel", result)
	}
	if got := prGit(t, root, "rev-parse", "--abbrev-ref", "HEAD"); got != "feat/add-the-panel" {
		t.Errorf("checked out branch = %q, want the new branch", got)
	}
	if got := prGit(t, root, "rev-parse", "main"); got != mainBefore {
		t.Errorf("main moved from %s to %s", mainBefore, got)
	}
	if got := prGit(t, root, "log", "-1", "--pretty=%s"); got != "Add the panel" {
		t.Errorf("commit subject = %q", got)
	}
	if got := prGit(t, root, "log", "-1", "--pretty=%b"); got != "with a second line" {
		t.Errorf("commit body = %q, want the second line", got)
	}
	if got := prGit(t, root, "status", "--porcelain"); got != "" {
		t.Errorf("working tree after the commit = %q, want it clean", got)
	}
	if got := prGit(t, bare, "rev-parse", "--verify", "refs/heads/feat/add-the-panel"); got == "" {
		t.Error("the remote holds no branch of the pull request")
	}
}

func TestCreatePullRequestSkipsTheCommitInARealRepository(t *testing.T) {
	prGitIdentity(t)
	root, bare := prRealRepo(t)
	req := PRCreateRequest{Root: root, Title: "An empty branch", Base: "main", Body: "No change yet."}
	result, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, nil, nil)
	if err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if result.Branch != "feat/an-empty-branch" {
		t.Errorf("branch = %q", result.Branch)
	}
	if got := prGit(t, root, "rev-list", "--count", "HEAD"); got != "1" {
		t.Errorf("commits = %s, want the one the repository started with", got)
	}
	if got := prGit(t, bare, "rev-parse", "--verify", "refs/heads/feat/an-empty-branch"); got == "" {
		t.Error("the remote holds no branch of the pull request")
	}
}

func TestCreatePullRequestRefusesToCommitToMainForReal(t *testing.T) {
	prGitIdentity(t)
	root, _ := prRealRepo(t)
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() { println(\"x\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := PRCreateRequest{Root: root, Files: []string{"main.go"}, Message: "Never on main", Title: "Never on main", Base: "main", Branch: "main"}
	_, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, nil, nil)
	if !errors.Is(err, ErrDefaultBranch) {
		t.Fatalf("error = %v, want ErrDefaultBranch", err)
	}
	if got := prGit(t, root, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Errorf("branch = %q, want main untouched", got)
	}
	if got := prGit(t, root, "rev-list", "--count", "HEAD"); got != "1" {
		t.Errorf("commits = %s, want nothing committed", got)
	}
}

// TestReadRepositoryNeverGuessesTheDefaultBranch keeps the flows away from a
// branch that only looks like the default one: a clone whose remote is checked
// out on trunk still holds a local main, and a flow that guesses from the
// branches it finds commits to a branch the remote never calls its default.
func TestReadRepositoryNeverGuessesTheDefaultBranch(t *testing.T) {
	t.Run("the remote names another branch", func(t *testing.T) {
		f := &fakePREnv{head: "main"}
		f.on("git rev-parse --is-inside-work-tree", "true\n")
		f.on("git remote -v", "origin https://github.com/acme/app.git (fetch)\n")
		f.on("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", "origin/trunk\n")
		repo, err := ReadRepository(context.Background(), f.shell(), "/work")
		if err != nil {
			t.Fatalf("ReadRepository: %v", err)
		}
		if !repo.DefaultKnown || repo.DefaultBranch != "trunk" {
			t.Errorf("default = %q known %v, want trunk from the remote", repo.DefaultBranch, repo.DefaultKnown)
		}
		if repo.OnDefaultBranch() {
			t.Error("the repository was treated as safe to commit to although its remote is on trunk")
		}
	})

	t.Run("a branch the clone holds is not the default", func(t *testing.T) {
		// The work tree sits on the branch the remote is checked out on, and the
		// only branch the clone holds besides it is main.
		f := &fakePREnv{head: "trunk"}
		f.on("git rev-parse --is-inside-work-tree", "true\n")
		f.on("git remote -v", "origin https://github.com/acme/app.git (fetch)\n")
		f.onErr("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", errors.New("fatal: no such ref"))
		f.onErr("gh repo view --json defaultBranchRef", errors.New("gh: not installed"))
		f.onErr("git ls-remote --symref origin HEAD", errors.New("fatal: could not read from remote"))
		f.on("git rev-parse --verify --quiet refs/heads/main", "1111\n")
		repo, err := ReadRepository(context.Background(), f.shell(), "/work")
		if err != nil {
			t.Fatalf("ReadRepository: %v", err)
		}
		if repo.DefaultKnown {
			t.Errorf("default = %q, want none: a branch the clone holds is not what the remote calls its default", repo.DefaultBranch)
		}
		if !repo.OnDefaultBranch() {
			t.Error("a local main was taken for the default branch, and trunk was left open to a commit")
		}
	})

	t.Run("the GitHub CLI names it", func(t *testing.T) {
		f := &fakePREnv{head: "main"}
		f.on("git rev-parse --is-inside-work-tree", "true\n")
		f.on("git remote -v", "origin https://github.com/acme/app.git (fetch)\n")
		f.onErr("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", errors.New("fatal: no such ref"))
		f.on("gh repo view --json defaultBranchRef", "{\"defaultBranchRef\":{\"name\":\"trunk\"}}\n")
		repo, err := ReadRepository(context.Background(), f.shell(), "/work")
		if err != nil {
			t.Fatalf("ReadRepository: %v", err)
		}
		if !repo.DefaultKnown || repo.DefaultBranch != "trunk" {
			t.Errorf("default = %q known %v, want trunk from gh", repo.DefaultBranch, repo.DefaultKnown)
		}
	})

	t.Run("the remote itself names it", func(t *testing.T) {
		f := &fakePREnv{head: "main"}
		f.on("git rev-parse --is-inside-work-tree", "true\n")
		f.on("git remote -v", "origin https://github.com/acme/app.git (fetch)\n")
		f.onErr("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", errors.New("fatal: no such ref"))
		f.onErr("gh repo view --json defaultBranchRef", errors.New("gh: not signed in"))
		f.on("git ls-remote --symref origin HEAD", "ref: refs/heads/trunk\tHEAD\n1111\tHEAD\n")
		repo, err := ReadRepository(context.Background(), f.shell(), "/work")
		if err != nil {
			t.Fatalf("ReadRepository: %v", err)
		}
		if !repo.DefaultKnown || repo.DefaultBranch != "trunk" {
			t.Errorf("default = %q known %v, want trunk from ls-remote", repo.DefaultBranch, repo.DefaultKnown)
		}
	})

	t.Run("no source answers", func(t *testing.T) {
		f := &fakePREnv{head: "main"}
		f.on("git rev-parse --is-inside-work-tree", "true\n")
		f.on("git remote -v", "origin https://github.com/acme/app.git (fetch)\n")
		f.onErr("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", errors.New("fatal: no such ref"))
		f.onErr("gh repo view --json defaultBranchRef", errors.New("gh: not installed"))
		f.onErr("git ls-remote --symref origin HEAD", errors.New("fatal: could not read from remote"))
		repo, err := ReadRepository(context.Background(), f.shell(), "/work")
		if err != nil {
			t.Fatalf("ReadRepository: %v", err)
		}
		if repo.DefaultKnown {
			t.Errorf("default = %q, want none reported", repo.DefaultBranch)
		}
		if !repo.OnDefaultBranch() {
			t.Error("a repository whose default branch is unknown was treated as safe to commit to")
		}
	})
}

// TestCreatePullRequestMakesItsOwnBranchWhenTheDefaultIsUnknown is the flow a
// repository with no readable default branch gets: it never works on the branch
// it finds, it makes one of its own and pushes that.
func TestCreatePullRequestMakesItsOwnBranchWhenTheDefaultIsUnknown(t *testing.T) {
	f := prEnvOnMain()
	f.status = " M app.go\x00"
	f.onErr("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", errors.New("fatal: no such ref"))
	f.onErr("gh repo view --json defaultBranchRef", errors.New("gh: not installed"))
	f.onErr("git ls-remote --symref origin HEAD", errors.New("fatal: could not read from remote"))

	result, err := CreatePullRequest(context.Background(), f.shell(), prRequest("/work"), nil, nil)
	if err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if result.Branch != "feat/add-the-pull-request-panel" {
		t.Errorf("branch = %q, want one the flow made", result.Branch)
	}
	if f.head != "feat/add-the-pull-request-panel" {
		t.Errorf("work tree branch = %q, want the branch the flow made", f.head)
	}
	if !f.ran("git switch --create feat/add-the-pull-request-panel") {
		t.Errorf("commands = %v, want the new branch", f.seen())
	}
	if !f.ran("git push --set-upstream origin HEAD:refs/heads/feat/add-the-pull-request-panel") {
		t.Errorf("commands = %v, want the push of that branch", f.seen())
	}
}

// TestCreatePullRequestNamesTheBaseWhenItCannotReadTheDefault is the other half
// of a default branch the flow could not read: with no base to go to there is
// nothing to open a pull request against, and the flow says so instead of
// guessing.
func TestCreatePullRequestNamesTheBaseWhenItCannotReadTheDefault(t *testing.T) {
	f := prEnvOnMain()
	f.onErr("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", errors.New("fatal: no such ref"))
	f.onErr("gh repo view --json defaultBranchRef", errors.New("gh: not installed"))
	f.onErr("git ls-remote --symref origin HEAD", errors.New("fatal: could not read from remote"))
	req := prRequest("/work")
	req.Base = ""
	_, err := CreatePullRequest(context.Background(), f.shell(), req, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "name the branch the pull request goes into") {
		t.Fatalf("error = %v, want a request for the base branch", err)
	}
	if f.ran("git commit") || f.ran("git push") {
		t.Errorf("commands = %v, want nothing written without a base branch", f.seen())
	}
}

// TestCreatePullRequestStopsOnTheBranchThatMoved is the retry after a failure
// that met another work tree: a branch switched outside the form, or a commit
// made elsewhere, stops the flow before it writes anything.
func TestCreatePullRequestStopsOnTheBranchThatMoved(t *testing.T) {
	stopped := func(t *testing.T, run *PRCreateRun, head, commit string) error {
		t.Helper()
		f := prEnvOnMain()
		f.head, f.commit = head, commit
		_, err := CreatePullRequest(context.Background(), f.shell(), prRequest("/work"), run, nil)
		if f.ran("git commit") || f.ran("git push") {
			t.Errorf("commands = %v, want nothing written", f.seen())
		}
		return err
	}
	resumed := func() *PRCreateRun {
		return &PRCreateRun{
			Done:          map[PRStep]bool{StepInspect: true, StepBranch: true},
			Remote:        "origin",
			DefaultBranch: "main",
			DefaultKnown:  true,
			Base:          "main",
			Branch:        "feat/add-the-pull-request-panel",
		}
	}

	t.Run("the work tree is on the default branch", func(t *testing.T) {
		if err := stopped(t, resumed(), "main", "1111111111111111111111111111111111111111"); !errors.Is(err, ErrDefaultBranch) {
			t.Fatalf("error = %v, want ErrDefaultBranch", err)
		}
	})

	t.Run("the work tree is on the base branch", func(t *testing.T) {
		run := resumed()
		run.Base = "release"
		if err := stopped(t, run, "release", "1111111111111111111111111111111111111111"); !errors.Is(err, ErrDefaultBranch) {
			t.Fatalf("error = %v, want ErrDefaultBranch", err)
		}
	})

	t.Run("the work tree is on another branch", func(t *testing.T) {
		if err := stopped(t, resumed(), "feat/another", "1111111111111111111111111111111111111111"); !errors.Is(err, ErrBranchChanged) {
			t.Fatalf("error = %v, want ErrBranchChanged", err)
		}
	})

	t.Run("the branch ends at another commit", func(t *testing.T) {
		run := resumed()
		run.Done[StepCommit] = true
		run.Committed = true
		run.HeadSHA = "2222222222222222222222222222222222222222"
		err := stopped(t, run, "feat/add-the-pull-request-panel", "3333333333333333333333333333333333333333")
		if !errors.Is(err, ErrBranchChanged) {
			t.Fatalf("error = %v, want ErrBranchChanged", err)
		}
		if !strings.Contains(err.Error(), "2222222") || !strings.Contains(err.Error(), "3333333") {
			t.Errorf("error = %v, want both commits in the words", err)
		}
	})
}

// TestCreatePullRequestSaysWhenAStepRunsOutOfTime names the step of a command
// that never came back instead of the signal that ended it.
func TestCreatePullRequestSaysWhenAStepRunsOutOfTime(t *testing.T) {
	f := prEnvOnMain()
	f.onErr("git push --set-upstream origin ", fmt.Errorf("git push --set-upstream origin HEAD:refs/heads/feat/x: %w", ErrTimedOut))
	_, err := CreatePullRequest(context.Background(), f.shell(), prRequest("/work"), &PRCreateRun{}, nil)
	step, ok := FailedStep(err)
	if !ok || step != StepPush {
		t.Fatalf("step = %q, %v, want %q", step, ok, StepPush)
	}
	if !errors.Is(err, ErrTimedOut) {
		t.Fatalf("error = %v, want ErrTimedOut", err)
	}
	if !strings.Contains(err.Error(), "ran out of time") {
		t.Errorf("error = %v, want the words that say it ran out of time", err)
	}
}

// prRealRepoWithDefault is a repository whose remote names main as the branch it
// is checked out on, so a flow reads the default branch from the remote instead
// of making one of its own.
func prRealRepoWithDefault(t *testing.T) (root, bare string) {
	t.Helper()
	root, bare = prRealRepo(t)
	prGit(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")
	return root, bare
}

// prWriteFile writes one file of a fixture.
func prWriteFile(t *testing.T, root, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// prAppendFile adds a line to one file of a fixture.
func prAppendFile(t *testing.T, root, name, body string) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(root, name), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(body); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

// prGitMayFail runs one git command and reports its exit code, for the steps a
// fixture expects to stop on.
func prGitMayFail(t *testing.T, dir string, args ...string) int {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	_ = cmd.Run()
	return cmd.ProcessState.ExitCode()
}

// TestReadRepositoryReadsTheDefaultBranchFromTheRemote is the source of the
// default branch a clone can answer without the network: the head the remote
// itself names.
func TestReadRepositoryReadsTheDefaultBranchFromTheRemote(t *testing.T) {
	prGitIdentity(t)
	root, _ := prRealRepoWithDefault(t)
	repo, err := ReadRepository(context.Background(), prOfflineGit(t), root)
	if err != nil {
		t.Fatalf("ReadRepository: %v", err)
	}
	if !repo.DefaultKnown || repo.DefaultBranch != "main" {
		t.Errorf("default = %q known %v, want main from the remote", repo.DefaultBranch, repo.DefaultKnown)
	}
	if repo.Current != "main" || !repo.OnDefaultBranch() {
		t.Errorf("repo = %+v, want the work tree on the default branch", repo)
	}
}

// TestCreatePullRequestCommitsOnlyTheChosenFilesForReal keeps the commit to the
// files the form chose: the change the user staged for another file stays
// staged, and a file the form left out stays out of the commit.
func TestCreatePullRequestCommitsOnlyTheChosenFilesForReal(t *testing.T) {
	prGitIdentity(t)
	root, _ := prRealRepoWithDefault(t)
	prWriteFile(t, root, "a.txt", "a one\n")
	prWriteFile(t, root, "b.txt", "b one\n")
	prGit(t, root, "add", "a.txt", "b.txt")
	prGit(t, root, "commit", "-q", "-m", "the files the flow works on")

	// The user stages a change of b.txt and the first half of a.txt before the
	// form opens, and starts a file the index does not know yet.
	prWriteFile(t, root, "b.txt", "b two\n")
	prGit(t, root, "add", "b.txt")
	prWriteFile(t, root, "a.txt", "a two\n")
	prGit(t, root, "add", "a.txt")
	prWriteFile(t, root, "a.txt", "a two\na three\n")
	prWriteFile(t, root, "c.txt", "c one\n")

	req := PRCreateRequest{
		Root:    root,
		Files:   []string{"a.txt", "c.txt"},
		Message: "# The chosen files\n\nOnly the chosen files.",
		Title:   "The chosen files",
		Base:    "main",
		Body:    "Only the chosen files.",
	}
	if _, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, nil, nil); err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if got, want := prGit(t, root, "show", "--name-only", "--format=", "HEAD"), "a.txt\nc.txt"; got != want {
		t.Errorf("files in the commit = %q, want %q", got, want)
	}
	if got, want := prGit(t, root, "show", "HEAD:a.txt"), "a two\na three"; got != want {
		t.Errorf("a.txt in the commit = %q, want the whole work tree of the chosen file", got)
	}
	if got, want := prGit(t, root, "status", "--porcelain"), "M  b.txt"; got != want {
		t.Errorf("work tree = %q, want the staged change of b.txt untouched", got)
	}
	// A line that starts with a hash is part of the message the user wrote.
	if got := prGit(t, root, "log", "-1", "--format=%B"); !strings.HasPrefix(got, "# The chosen files") {
		t.Errorf("message = %q, want the line that starts with a hash kept", got)
	}
}

// TestCreatePullRequestRecordsTheOldNameOfARenameForReal commits both sides of a
// staged rename: a commit that names only the new file records a new file and
// leaves the old one in the repository.
func TestCreatePullRequestRecordsTheOldNameOfARenameForReal(t *testing.T) {
	prGitIdentity(t)
	root, _ := prRealRepoWithDefault(t)
	prWriteFile(t, root, "old.txt", "the body\n")
	prGit(t, root, "add", "old.txt")
	prGit(t, root, "commit", "-q", "-m", "a file to rename")
	if err := os.Rename(filepath.Join(root, "old.txt"), filepath.Join(root, "new.txt")); err != nil {
		t.Fatal(err)
	}
	prGit(t, root, "add", "-A")

	req := PRCreateRequest{Root: root, Files: []string{"new.txt"}, Message: "Rename the file", Title: "Rename the file", Base: "main", Body: "It renames a file."}
	if _, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, nil, nil); err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if got, want := prGit(t, root, "show", "--name-status", "--format=", "HEAD"), "R100\told.txt\tnew.txt"; got != want {
		t.Errorf("commit = %q, want the rename of both names", got)
	}
	if got, want := prGit(t, root, "ls-tree", "--name-only", "HEAD"), "main.go\nnew.txt"; got != want {
		t.Errorf("files after the commit = %q, want %q", got, want)
	}
}

// TestCreatePullRequestRecordsADeletedFileForReal commits a deletion the form
// chose, so the file leaves the repository with the pull request.
func TestCreatePullRequestRecordsADeletedFileForReal(t *testing.T) {
	prGitIdentity(t)
	root, _ := prRealRepoWithDefault(t)
	prWriteFile(t, root, "gone.txt", "bye\n")
	prGit(t, root, "add", "gone.txt")
	prGit(t, root, "commit", "-q", "-m", "a file to delete")
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}

	req := PRCreateRequest{Root: root, Files: []string{"gone.txt"}, Message: "Delete the file", Title: "Delete the file", Base: "main", Body: "It deletes a file."}
	if _, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, nil, nil); err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if got, want := prGit(t, root, "show", "--name-status", "--format=", "HEAD"), "D\tgone.txt"; got != want {
		t.Errorf("commit = %q, want the deletion", got)
	}
}

// TestCreatePullRequestCommitsTheNamesItWasGivenForReal commits files whose
// names git would read as a pattern or trim: a flow that pathed them instead of
// naming them commits another file, or none at all.
func TestCreatePullRequestCommitsTheNamesItWasGivenForReal(t *testing.T) {
	prGitIdentity(t)
	root, _ := prRealRepoWithDefault(t)
	names := []string{"a*b.txt", "axb.txt", ":(top)other.txt", "other.txt", " lead.txt", "trail .txt", "\u4e2d \u6587.txt", "-x", "tail\n.txt"}
	for _, name := range names {
		prWriteFile(t, root, name, name+" one\n")
	}
	prGit(t, root, "add", "-A")
	prGit(t, root, "commit", "-q", "-m", "names a pattern would read")
	for _, name := range names {
		prAppendFile(t, root, name, "two\n")
	}
	chosen := []string{"a*b.txt", ":(top)other.txt", " lead.txt", "trail .txt", "\u4e2d \u6587.txt", "-x", "tail\n.txt"}

	req := PRCreateRequest{Root: root, Files: chosen, Message: "The names as they are", Title: "The names as they are", Base: "main", Body: "Names a pattern would read."}
	if _, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, nil, nil); err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if got, want := prGit(t, root, "diff", "--name-only"), "axb.txt\nother.txt"; got != want {
		t.Errorf("changed files = %q, want only the files the form left out", got)
	}
	if got := prGit(t, root, "diff", "--cached", "--name-only"); got != "" {
		t.Errorf("staged files = %q, want nothing left in the index", got)
	}
}

// TestCreatePullRequestKeepsTheIndexWhenAHookFailsForReal leaves the work tree
// as the user had it after a commit a hook refused: the file it made room for in
// the index is untracked again, and the retry commits what the form now holds.
func TestCreatePullRequestKeepsTheIndexWhenAHookFailsForReal(t *testing.T) {
	prGitIdentity(t)
	root, _ := prRealRepoWithDefault(t)
	prWriteFile(t, root, "a.txt", "a one\n")
	prGit(t, root, "add", "a.txt")
	prGit(t, root, "commit", "-q", "-m", "a file to change")
	prWriteFile(t, root, "a.txt", "a two\n")
	prWriteFile(t, root, "c.txt", "c one\n")
	hook := filepath.Join(root, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	req := PRCreateRequest{Root: root, Files: []string{"a.txt", "c.txt"}, Message: "The first try", Title: "The first try", Base: "main", Body: "It tries."}
	run := &PRCreateRun{}
	_, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, run, nil)
	if err == nil {
		t.Fatal("CreatePullRequest: the hook refused the commit and the flow went on")
	}
	if step, ok := FailedStep(err); !ok || step != StepCommit {
		t.Fatalf("error = %v, want the commit step", err)
	}
	if got, want := prGit(t, root, "diff", "--name-only"), "a.txt"; got != want {
		t.Errorf("changed files = %q, want it as the user left it", got)
	}
	if got, want := prGit(t, root, "ls-files", "--others", "--exclude-standard"), "c.txt"; got != want {
		t.Errorf("untracked files = %q, want %q: a commit that failed keeps them untracked", got, want)
	}

	// The user takes the hook away, unchecks the file the hook refused and
	// presses the button again.
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	req.Files = []string{"a.txt"}
	if _, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, run, nil); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if got := prGit(t, root, "show", "--name-only", "--format=", "HEAD"); got != "a.txt" {
		t.Errorf("files in the commit = %q, want only the file the form holds now", got)
	}
	if got, want := prGit(t, root, "ls-files", "--others", "--exclude-standard"), "c.txt"; got != want {
		t.Errorf("untracked files = %q, want the unchecked file still untracked", got)
	}
}

// TestCreatePullRequestStopsWhenTheBranchMovedForReal is the retry after the
// user switched branches: the flow never commits to the branch it now finds.
func TestCreatePullRequestStopsWhenTheBranchMovedForReal(t *testing.T) {
	prGitIdentity(t)
	root, _ := prRealRepoWithDefault(t)
	mainBefore := prGit(t, root, "rev-parse", "main")
	prWriteFile(t, root, "main.go", "package main\n\nfunc main() { println(\"x\") }\n")
	hook := filepath.Join(root, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	req := PRCreateRequest{Root: root, Files: []string{"main.go"}, Message: "Never on main", Title: "Never on main", Base: "main", Body: "It never lands on main."}
	run := &PRCreateRun{}
	if _, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, run, nil); err == nil {
		t.Fatal("the hook refused the commit and the flow went on")
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	// The user makes another branch and presses the button again.
	prGit(t, root, "switch", "-q", "-c", "feat/another")
	_, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, run, nil)
	if !errors.Is(err, ErrBranchChanged) {
		t.Fatalf("error = %v, want ErrBranchChanged", err)
	}
	if got := prGit(t, root, "rev-parse", "main"); got != mainBefore {
		t.Errorf("main moved from %s to %s", mainBefore, got)
	}
	if got, want := prGit(t, root, "diff", "--name-only"), "main.go"; got != want {
		t.Errorf("changed files = %q, want the change still there", got)
	}
	if got := prGit(t, root, "rev-list", "--count", "feat/another"); got != "1" {
		t.Errorf("commits on the branch the flow found = %s, want none made", got)
	}
}

// TestCreatePullRequestRefusesWhileAMergeIsInProgressForReal keeps a merge out
// of the commit: the form chose files, not the merge the work tree holds.
func TestCreatePullRequestRefusesWhileAMergeIsInProgressForReal(t *testing.T) {
	prGitIdentity(t)
	root, _ := prRealRepoWithDefault(t)
	prGit(t, root, "switch", "-q", "-c", "feat/the-merge")
	prWriteFile(t, root, "main.go", "package side\n")
	prGit(t, root, "commit", "-qam", "the side of the merge")
	prGit(t, root, "switch", "-q", "main")
	prWriteFile(t, root, "main.go", "package main\n\nfunc main() {}\n")
	prGit(t, root, "commit", "-qam", "the other side of the merge")
	prGit(t, root, "switch", "-q", "feat/the-merge")
	prWriteFile(t, root, "main.go", "package mine\n")
	prGit(t, root, "commit", "-qam", "the branch the merge lands on")
	if code := prGitMayFail(t, root, "merge", "main"); code == 0 {
		t.Fatal("the merge went through, so no merge is in progress")
	}

	req := PRCreateRequest{Root: root, Files: []string{"main.go"}, Message: "The merge", Title: "The merge", Base: "main", Body: "It refuses a merge."}
	_, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, &PRCreateRun{}, nil)
	if err == nil || !strings.Contains(err.Error(), "a merge is in progress") {
		t.Fatalf("error = %v, want the words that say a merge is in progress", err)
	}
	if got := prGit(t, root, "rev-parse", "--verify", "MERGE_HEAD"); got == "" {
		t.Error("the merge is gone, so the flow changed the work tree")
	}
}

// TestCreatePullRequestCommitsASubmoduleThatMovedForReal commits a submodule the
// form chose: git keeps it as one entry of the index, and the flow names that
// entry instead of the files under it.
func TestCreatePullRequestCommitsASubmoduleThatMovedForReal(t *testing.T) {
	prGitIdentity(t)
	root, _ := prRealRepoWithDefault(t)
	lib := t.TempDir()
	prGit(t, lib, "init", "-q", "-b", "main")
	prWriteFile(t, lib, "lib.txt", "one\n")
	prGit(t, lib, "add", "lib.txt")
	prGit(t, lib, "commit", "-q", "-m", "the submodule")
	prGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "sub")
	prGit(t, root, "commit", "-q", "-m", "a submodule")

	// The submodule moves to a commit the work tree does not hold yet.
	prWriteFile(t, lib, "lib.txt", "two\n")
	prGit(t, lib, "commit", "-qam", "the submodule moves")
	prGit(t, filepath.Join(root, "sub"), "-c", "protocol.file.allow=always", "pull", "-q")

	req := PRCreateRequest{Root: root, Files: []string{"sub"}, Message: "Move the submodule", Title: "Move the submodule", Base: "main", Body: "It moves a submodule."}
	if _, err := CreatePullRequest(context.Background(), prOfflineGit(t), req, nil, nil); err != nil {
		t.Fatalf("CreatePullRequest: %v", err)
	}
	if got, want := prGit(t, root, "show", "--name-status", "--format=", "HEAD"), "M\tsub"; got != want {
		t.Errorf("commit = %q, want the submodule entry", got)
	}
	if got := prGit(t, root, "diff", "--name-only"); got != "" {
		t.Errorf("changed files = %q, want the submodule committed", got)
	}
}
