package studio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

// prPanelEnv is the git and gh command stream the pull request panel meets in
// a test: every command is recorded and answered from the first rule whose
// prefix matches.
type prPanelEnv struct {
	mu    sync.Mutex
	rules []prPanelRule
	ran   []string
	stdin []string
}

// prPanelRule answers the commands that start with prefix.
type prPanelRule struct {
	prefix string
	out    string
	err    error
}

// on answers every command that starts with prefix with out. A rule added
// later wins over the rules before it.
func (e *prPanelEnv) on(prefix, out string) *prPanelEnv {
	e.rules = append([]prPanelRule{{prefix: prefix, out: out}}, e.rules...)
	return e
}

// onErr answers every command that starts with prefix with an error.
func (e *prPanelEnv) onErr(prefix, message string) *prPanelEnv {
	e.rules = append([]prPanelRule{{prefix: prefix, err: errors.New(message)}}, e.rules...)
	return e
}

// recover drops every failing rule, as a machine does when the user fixes
// what was wrong and presses the button again.
func (e *prPanelEnv) recover() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rules = slices.DeleteFunc(e.rules, func(rule prPanelRule) bool { return rule.err != nil })
}

// answer is what the machine says about one command.
func (e *prPanelEnv) answer(name string, args []string, input string) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	joined := strings.Join(append([]string{name}, args...), " ")
	e.ran = append(e.ran, joined)
	e.stdin = append(e.stdin, input)
	for _, rule := range e.rules {
		if strings.HasPrefix(joined, rule.prefix) {
			if rule.err != nil {
				return nil, rule.err
			}
			return []byte(rule.out), nil
		}
	}
	return nil, fmt.Errorf("prPanelEnv: no answer for %q", joined)
}

// install hands the panel this machine.
func (e *prPanelEnv) install(model *Model) {
	model.prRunner = func(_ context.Context, _ string, name string, args ...string) ([]byte, error) {
		return e.answer(name, args, "")
	}
	model.prInputRunner = func(_ context.Context, _, name, input string, args ...string) ([]byte, error) {
		return e.answer(name, args, input)
	}
}

// times counts the commands that start with prefix.
func (e *prPanelEnv) times(prefix string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	count := 0
	for _, command := range e.ran {
		if strings.HasPrefix(command, prefix) {
			count++
		}
	}
	return count
}

// ranAny reports whether a command started with prefix.
func (e *prPanelEnv) ranAny(prefix string) bool { return e.times(prefix) > 0 }

// lastIs the last command that started with prefix.
func (e *prPanelEnv) lastIs(prefix string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	last := ""
	for _, command := range e.ran {
		if strings.HasPrefix(command, prefix) {
			last = command
		}
	}
	return last
}

// stdinOf is the text one command read from standard input.
func (e *prPanelEnv) stdinOf(prefix string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, command := range e.ran {
		if strings.HasPrefix(command, prefix) {
			return e.stdin[i]
		}
	}
	return ""
}

// newPRPanelEnv is a machine with a GitHub remote, a branch on the default one
// and one pull request open.
func newPRPanelEnv() *prPanelEnv {
	env := &prPanelEnv{}
	env.
		on("git rev-parse --is-inside-work-tree", "true\n").
		on("git remote -v", "origin\tgit@github.com:acme/app.git (fetch)\norigin\tgit@github.com:acme/app.git (push)\n").
		on("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", "origin/main\n").
		on("git symbolic-ref --quiet --short HEAD", "main\n").
		on("git switch --create ", "").
		on("git add -- ", "").
		on("git diff --cached --name-only -- ", "main.go\n").
		on("git commit --file=-", "").
		on("git push --set-upstream origin ", "").
		on("gh pr list --head ", "[]\n").
		on("gh pr list --state open ", prPanelList).
		on("gh pr create ", "https://github.com/acme/app/pull/7\n").
		on("gh pr view 7 --json ", prPanelDetail).
		on("gh pr diff 7", prPanelPatch).
		on("gh repo view --json ", `{"mergeCommitAllowed":false,"squashMergeAllowed":true,"rebaseMergeAllowed":false}`).
		on("gh pr comment ", "https://github.com/acme/app/pull/7#comment-1\n").
		on("gh pr review ", "").
		on("gh pr merge ", "")
	return env
}

// prPanelList is the gh answer to the listing of the panel.
const prPanelList = `[
  {
    "number": 7,
    "title": "Add the panel",
    "state": "OPEN",
    "url": "https://github.com/acme/app/pull/7",
    "headRefName": "feat/panel",
    "baseRefName": "main",
    "isDraft": false,
    "reviewDecision": "APPROVED",
    "additions": 12,
    "deletions": 3,
    "updatedAt": "2026-12-19T10:00:00Z",
    "author": {"login": "agy"}
  }
]`

// prPanelDetail is the gh answer to the read of one pull request.
const prPanelDetail = `{
  "number": 7,
  "title": "Add the panel",
  "body": "The panel creates pull requests.",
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
    {"name": "test", "status": "COMPLETED", "conclusion": "FAILURE"}
  ],
  "reviews": [{"author": {"login": "rev"}, "state": "APPROVED", "body": "Looks good", "submittedAt": "2026-12-19T10:00:00Z"}],
  "comments": [{"author": {"login": "c1"}, "body": "Please add a test", "createdAt": "2026-12-19T10:00:00Z"}],
  "files": [{"path": "a.go", "additions": 10, "deletions": 2}]
}`

// prPanelPatch is the gh answer to the changes of one pull request.
const prPanelPatch = `diff --git a/a.go b/a.go
index 1111111..2222222 100644
--- a/a.go
+++ b/a.go
@@ -1,3 +1,4 @@
 package main
 
-func a() {}
+func a() { println("a") }
+func b() {}
`

// prTestRoot makes a temporary repository with one modified file, so the create
// form has something to commit.
func prTestRoot(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Test Author", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=Test Author", "GIT_COMMITTER_EMAIL=test@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("init", "-q", "-b", "main")
	run("add", "main.go")
	run("commit", "-q", "-m", "init")
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// prWindow is a window tall enough to show the whole detail of a pull
// request without scrolling, so a test reaches its merge controls.
func prWindow(t *testing.T) (*Model, *ui.Tester) {
	t.Helper()
	model, err := NewDemoModel(fixedNow, app.PlatformMacOS)
	if err != nil {
		t.Fatalf("NewDemoModel: %v", err)
	}
	tt := ui.NewTesterWith(model.View, DefaultWindowWidth, 1600, ui.TesterOptions{Dark: true, Now: fixedNow()})
	t.Cleanup(tt.Close)
	return model, tt
}

// prPanel opens the pull request surface of a window that sits on a project
// root with one changed file, and waits for the list gh answered.
func prPanel(t *testing.T, env *prPanelEnv) (*Model, *ui.Tester) {
	t.Helper()
	model, tt := prWindow(t)
	env.install(model)
	model.setRoot(prTestRoot(t))
	click(t, tt, "Open a surface")
	click(t, tt, "Pull request")
	waitUntil(t, tt, 3*time.Second, func() bool { return tt.HasText("#7") }, "the list of pull requests to arrive")
	return model, tt
}

// openPullRequestPanel opens the surface and the pull request #7 of the list.
func openPullRequestPanel(t *testing.T, env *prPanelEnv) (*Model, *ui.Tester) {
	t.Helper()
	model, tt := prPanel(t, env)
	click(t, tt, "PR #7 Add the panel")
	waitUntil(t, tt, 3*time.Second, func() bool { return tt.HasText("Head commit 9f2c1ab") }, "the detail of #7 to arrive")
	return model, tt
}

// prWaitTexts waits until every one of these words is on the screen.
func prWaitTexts(t *testing.T, tt *ui.Tester, want ...string) {
	t.Helper()
	waitUntil(t, tt, 3*time.Second, func() bool {
		for _, text := range want {
			if !tt.HasText(text) {
				return false
			}
		}
		return true
	}, fmt.Sprintf("the screen to show %q", want))
}

func TestPullRequestPanelShowsTheListAndOpensTheForm(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := prPanel(t, env)
	prWaitTexts(t, tt, "Pull Requests", "Refresh", "Create pull request", "#7", "Add the panel", "Approved")
	if got, err := model.PullRequests(); err != nil || len(got) != 1 || got[0].Number != 7 {
		t.Fatalf("listed pull requests = %+v, %v, want #7", got, err)
	}

	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "COMMIT MESSAGE", "main.go", "1 of 1 chosen", "BRANCH", "BASE BRANCH", "TITLE", "DESCRIPTION", "Open as a draft")
	if !model.prState().repoRead || model.prState().repo.Current != "main" {
		t.Errorf("repository = %+v, want the branch it read", model.prState().repo)
	}

	// The branch a title asks for is offered before anything is committed.
	if err := tt.Focus("Pull request title"); err != nil {
		t.Fatalf("Focus(Pull request title): %v", err)
	}
	tt.Type("Add the pull request panel")
	prWaitTexts(t, tt, "New branch: feat/add-the-pull-request-panel")

	// A file the user unchooses stays out of the commit.
	click(t, tt, "Include main.go")
	prWaitTexts(t, tt, "0 of 1 chosen")
	click(t, tt, "Include main.go")
	prWaitTexts(t, tt, "1 of 1 chosen")
}

func TestPullRequestPanelCreatesAPullRequest(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := prPanel(t, env)
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "CHANGES TO COMMIT")
	if err := tt.Focus("Pull request title"); err != nil {
		t.Fatalf("Focus(Pull request title): %v", err)
	}
	tt.Type("Add the panel")
	if err := tt.Focus("Commit message"); err != nil {
		t.Fatalf("Focus(Commit message): %v", err)
	}
	tt.Type("-m add the panel")
	if err := tt.Focus("Pull request description"); err != nil {
		t.Fatalf("Focus(Pull request description): %v", err)
	}
	tt.Type("It adds the panel.")
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "#7 Add the panel", "The panel creates pull requests.")

	if got := env.lastIs("git switch --create "); got != "git switch --create feat/add-the-panel" {
		t.Errorf("branch command = %q, want the branch made from the title", got)
	}
	if got := env.stdinOf("git commit"); got != "-m add the panel" {
		t.Errorf("commit message on stdin = %q, want the text the form held", got)
	}
	if got := env.stdinOf("gh pr create"); got != "It adds the panel." {
		t.Errorf("pull request body on stdin = %q", got)
	}
	if got := env.lastIs("gh pr create "); !strings.Contains(got, "--title=Add the panel") {
		t.Errorf("create command = %q, want the title of the form", got)
	}
	if model.prState().view != prViewDetail || model.prState().number != 7 {
		t.Errorf("view = %v on #%d, want the detail of #7", model.prState().view, model.prState().number)
	}
}

func TestPullRequestPanelContinuesAtTheStepThatFailed(t *testing.T) {
	env := newPRPanelEnv()
	env.onErr("git push --set-upstream origin ", "git push --set-upstream origin feat/add-the-panel: exit status 1: connection reset by peer")
	model, tt := prPanel(t, env)
	click(t, tt, "Create pull request")
	if err := tt.Focus("Pull request title"); err != nil {
		t.Fatalf("Focus(Pull request title): %v", err)
	}
	tt.Type("Add the panel")
	if err := tt.Focus("Commit message"); err != nil {
		t.Fatalf("Focus(Commit message): %v", err)
	}
	tt.Type("Add the panel")
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "The pull request could not be opened", "Stopped at: Pushing the branch")

	if got := model.prState().title.Peek(); got != "Add the panel" {
		t.Errorf("title kept = %q, want the words the user typed", got)
	}
	if got := model.prState().message.Peek(); got != "Add the panel" {
		t.Errorf("commit message kept = %q, want the words the user typed", got)
	}
	if got := env.times("git commit"); got != 1 {
		t.Fatalf("commits = %d, want the one the failed run made", got)
	}
	if !model.prState().run.Finished(workspace.StepCommit) {
		t.Errorf("progress = %+v, want the commit done", model.prState().run.Done)
	}

	// The machine answers again and the user presses the button once more.
	env.recover()
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "#7 Add the panel")
	if got := env.times("git commit"); got != 1 {
		t.Errorf("the retry committed again: %d commits in all, want 1", got)
	}
	if got := env.times("git add"); got != 1 {
		t.Errorf("the retry staged again: %d calls, want 1", got)
	}
}

func TestPullRequestPanelShowsTheDetailOfOnePullRequest(t *testing.T) {
	env := newPRPanelEnv()
	_, tt := openPullRequestPanel(t, env)
	prWaitTexts(t, tt,
		"#7 Add the panel", "@agy", "feat/panel -> main", "+12 -3", "Open in browser",
		"Head commit 9f2c1ab",
		"The panel creates pull requests.",
		"build", "Passed", "test", "Failed",
		"Looks good", "Please add a test",
		"a.go", "+2 -1",
	)
	if _, ok := tt.Find("Changes of a.go"); !ok {
		t.Errorf("the panel draws no diff for the changed file (texts %q)", tt.Texts())
	}
	if tt.HasText("Merge commit") {
		t.Errorf("the panel offers a merge method the repository does not allow")
	}
	click(t, tt, "Back to the pull request list")
	prWaitTexts(t, tt, "Create pull request", "Pull requests list")
}

func TestPullRequestPanelSendsReviews(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := openPullRequestPanel(t, env)

	// A request for changes needs words.
	click(t, tt, "Request changes to this pull request")
	prWaitTexts(t, tt, "requesting changes needs a comment that says what to change")
	if env.ranAny("gh pr review") {
		t.Errorf("a request without words reached GitHub: %q", env.lastIs("gh pr review"))
	}

	if err := tt.Focus("Review comment"); err != nil {
		t.Fatalf("Focus(Review comment): %v", err)
	}
	tt.Type("Please add a test for the merge guard")
	click(t, tt, "Request changes to this pull request")
	waitUntil(t, tt, 3*time.Second, func() bool { return env.ranAny("gh pr review") }, "the review to reach GitHub")
	if got := env.lastIs("gh pr review"); got != "gh pr review 7 --request-changes --body-file=-" {
		t.Fatalf("review command = %q, want a request for changes", got)
	}
	if got := env.stdinOf("gh pr review"); got != "Please add a test for the merge guard" {
		t.Errorf("review body on stdin = %q", got)
	}
	prWaitTexts(t, tt, "Pull request #7: request for changes sent.")
	if got := model.prState().review.Peek(); got != "" {
		t.Errorf("the review text stayed in the form: %q", got)
	}

	if err := tt.Focus("Review comment"); err != nil {
		t.Fatalf("Focus(Review comment): %v", err)
	}
	tt.Type("Looks good to me")
	click(t, tt, "Approve this pull request")
	waitUntil(t, tt, 3*time.Second, func() bool {
		return env.lastIs("gh pr review") == "gh pr review 7 --approve --body-file=-"
	}, "the approval to reach GitHub")

	if err := tt.Focus("Review comment"); err != nil {
		t.Fatalf("Focus(Review comment): %v", err)
	}
	tt.Type("One more word")
	click(t, tt, "Send the comment")
	waitUntil(t, tt, 3*time.Second, func() bool { return env.ranAny("gh pr comment") }, "the comment to reach GitHub")
	if got := env.lastIs("gh pr comment"); got != "gh pr comment 7 --body-file=-" {
		t.Errorf("comment command = %q, want a plain comment", got)
	}
	if got := env.stdinOf("gh pr comment"); got != "One more word" {
		t.Errorf("comment body on stdin = %q", got)
	}
}

func TestPullRequestPanelSaysWhyAnApprovalIsRefused(t *testing.T) {
	env := newPRPanelEnv()
	env.onErr("gh pr review ", "gh pr review 7 --approve: exit status 1: GraphQL: Can not approve your own pull request (addPullRequestReview)")
	_, tt := openPullRequestPanel(t, env)
	click(t, tt, "Approve this pull request")
	prWaitTexts(t, tt, "The review did not go through", "GitHub does not let you approve your own pull request")
}

func TestPullRequestPanelMergesOnlyAfterAConfirmation(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := openPullRequestPanel(t, env)
	click(t, tt, "Squash and merge")
	prWaitTexts(t, tt, `Merge #7 "Add the panel" into main?`, "still 9f2c1ab")
	if env.ranAny("gh pr merge") {
		t.Fatalf("the merge ran before the user confirmed it: %q", env.lastIs("gh pr merge"))
	}

	click(t, tt, "Cancel the merge")
	if model.prState().confirm || env.ranAny("gh pr merge") {
		t.Fatalf("cancelling still merged: %q", env.lastIs("gh pr merge"))
	}
	prWaitTexts(t, tt, "Squash and merge")

	click(t, tt, "Squash and merge")
	prWaitTexts(t, tt, "Confirm merge")
	click(t, tt, "Confirm merge")
	waitUntil(t, tt, 3*time.Second, func() bool { return env.ranAny("gh pr merge") }, "the merge to reach GitHub")
	want := "gh pr merge 7 --squash --match-head-commit=9f2c1ab44e1d3f1c0d0f1c9d2a3b4c5d6e7f8091"
	if got := env.lastIs("gh pr merge"); got != want {
		t.Fatalf("merge command = %q, want %q", got, want)
	}
}

func TestPullRequestPanelSaysWhyAMergeDidNotGoThrough(t *testing.T) {
	env := newPRPanelEnv()
	env.onErr("gh pr merge ", "gh pr merge 7 --squash --match-head-commit=9f2c1ab: exit status 1: Pull request #7 is not mergeable: the merge commit is blocked by a failing check")
	_, tt := openPullRequestPanel(t, env)
	click(t, tt, "Squash and merge")
	prWaitTexts(t, tt, "Confirm merge")
	click(t, tt, "Confirm merge")
	prWaitTexts(t, tt, "The merge did not go through", "blocked by a failing check")
}

func TestPullRequestPanelDropsAnAnswerForAProjectItLeft(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := prWindow(t)
	env.install(model)
	model.setRoot(prTestRoot(t))

	// Hold every answer the window gets, the way a window whose main loop is
	// busy does.
	var mu sync.Mutex
	var held []func()
	model.post = func(apply func()) {
		mu.Lock()
		held = append(held, apply)
		mu.Unlock()
	}
	model.loadPullRequests()
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		ready := len(held) > 0
		mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("gh answered nothing in three seconds")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// The user switches project before the answer comes in.
	model.setRoot(prTestRoot(t))
	mu.Lock()
	answers := slices.Clone(held)
	held = nil
	mu.Unlock()
	for _, apply := range answers {
		apply()
	}
	if got, err := model.PullRequests(); err != nil || len(got) != 0 || model.ws.prLoaded || model.ws.prErr != nil {
		t.Fatalf("the answer of the project left behind landed in the new one: %+v, %v, loaded %v", got, err, model.ws.prLoaded)
	}
	tt.Frame()
	if tt.HasText("Add the panel") {
		t.Errorf("the panel of the new project lists a pull request of the old one")
	}
}
