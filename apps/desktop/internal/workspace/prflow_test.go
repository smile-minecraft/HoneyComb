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
	f := &fakePREnv{}
	f.on("git rev-parse --is-inside-work-tree", "true\n")
	f.on("git remote -v", "origin\tgit@github.com:acme/app.git (fetch)\norigin\tgit@github.com:acme/app.git (push)\n")
	f.on("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", "origin/main\n")
	f.on("git symbolic-ref --quiet --short HEAD", "main\n")
	f.on("git switch --create ", "")
	f.on("git add -- ", "")
	f.on("git diff --cached --name-only -- ", "app.go\n")
	f.on("git commit --file=-", "")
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
		"git symbolic-ref --quiet --short refs/remotes/origin/HEAD",
		"git symbolic-ref --quiet --short HEAD",
		"git switch --create feat/add-the-pull-request-panel",
		"git add -- app.go",
		"git diff --cached --name-only -- app.go",
		"git commit --file=-",
		"git push --set-upstream origin feat/add-the-pull-request-panel",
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
	f := prEnvOnMain()
	f.rules = nil
	f.on("git rev-parse --is-inside-work-tree", "true\n")
	f.on("git remote -v", "origin\tgit@github.com:acme/app.git (fetch)\n")
	f.on("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", "origin/main\n")
	f.on("git symbolic-ref --quiet --short HEAD", "fix/the-bug\n")
	f.on("git add -- ", "")
	f.on("git diff --cached --name-only -- ", "app.go\n")
	f.on("git commit --file=-", "")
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
		staged string
	}{
		{name: "no file chosen", files: nil, staged: "app.go\n"},
		{name: "nothing staged", files: []string{"app.go"}, staged: "\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := prEnvOnMain()
			f.rules = slices.DeleteFunc(f.rules, func(rule fakeRule) bool {
				return strings.HasPrefix(rule.prefix, "git diff --cached")
			})
			f.on("git diff --cached --name-only -- ", test.staged)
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
			if !f.ran("git push --set-upstream origin ") {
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
		f.onErr("git symbolic-ref --quiet --short HEAD", errors.New("fatal: ref HEAD is not a symbolic ref"))
		f.onErr("git rev-parse --verify --quiet refs/heads/main", errors.New("missing"))
		f.on("git rev-parse --verify --quiet refs/heads/master", "")
		repo, err := ReadRepository(context.Background(), f.shell(), "/work")
		if err != nil {
			t.Fatalf("ReadRepository: %v", err)
		}
		if repo.Current != "" || repo.DefaultBranch != "main" || !repo.OnDefaultBranch() {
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
