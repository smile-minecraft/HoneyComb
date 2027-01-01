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
	// head is the branch the work tree is on and commit the commit it ends at.
	// The panel asks for them before it commits, so the machine answers the way
	// a repository does and moves them when the flow makes a branch or commits.
	head   string
	commit string
	// status is what the work tree holds, as git status --porcelain=v1 -z
	// prints it.
	status string
	// gate holds the answers of the commands that start with gatePrefix until
	// gate is closed, so a test can make one answer land after a newer one.
	gatePrefix string
	gate       chan struct{}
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

// late makes the answer of the commands that start with prefix wait until the
// returned function is called, or the test ends, so a test can let the answer
// of one pull request land after the answer of another.
func (e *prPanelEnv) late(t *testing.T, prefix string) func() {
	t.Helper()
	release := make(chan struct{})
	var once sync.Once
	open := func() { once.Do(func() { close(release) }) }
	t.Cleanup(open)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.gatePrefix, e.gate = prefix, release
	return open
}

// waitLate holds the answer of one command while the test keeps it back.
func (e *prPanelEnv) waitLate(joined string) {
	e.mu.Lock()
	gate, prefix := e.gate, e.gatePrefix
	e.mu.Unlock()
	if gate != nil && strings.HasPrefix(joined, prefix) {
		<-gate
	}
}

// answer is what the machine says about one command.
func (e *prPanelEnv) answer(name string, args []string, input string) ([]byte, error) {
	joined := strings.Join(append([]string{name}, args...), " ")
	e.waitLate(joined)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ran = append(e.ran, joined)
	e.stdin = append(e.stdin, input)
	switch {
	case joined == "git symbolic-ref --quiet --short HEAD":
		if e.head == "" {
			return nil, errors.New("fatal: ref HEAD is not a symbolic ref")
		}
		return []byte(e.head + "\n"), nil
	case joined == "git rev-parse HEAD":
		if e.commit == "" {
			return nil, errors.New("fatal: ambiguous argument 'HEAD'")
		}
		return []byte(e.commit + "\n"), nil
	case joined == "git status --porcelain=v1 -z --untracked-files=all":
		return []byte(e.status), nil
	case strings.HasPrefix(joined, "git switch --create "):
		e.head = strings.TrimSpace(strings.TrimPrefix(joined, "git switch --create "))
		return nil, nil
	case strings.HasPrefix(joined, "git commit --only "):
		e.commit = fmt.Sprintf("%040d", len(e.ran))
		return nil, nil
	}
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
	env := &prPanelEnv{
		head:   "main",
		commit: "9f2c1ab44e1d3f1c0d0f1c9d2a3b4c5d6e7f8091",
		status: " M main.go\x00",
	}
	env.
		on("git rev-parse --is-inside-work-tree", "true\n").
		on("git remote -v", "origin\tgit@github.com:acme/app.git (fetch)\norigin\tgit@github.com:acme/app.git (push)\n").
		on("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", "origin/main\n").
		on("git ls-remote --symref origin HEAD", "ref: refs/heads/main\tHEAD\n9f2c1ab44e1d3f1c0d0f1c9d2a3b4c5d6e7f8091\tHEAD\n").
		on("git rev-parse --show-prefix", "\n").
		onErr("git rev-parse --quiet --verify MERGE_HEAD", "fatal: Needed a single revision").
		on("git push origin ", "").
		on("git branch --set-upstream-to=", "").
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

// typeIntoField types text into the form field labeled label and waits until
// the words are in the field the way the model holds them.
//
// The create form reads the changed files and the branch while it is on
// screen, and each answer rebuilds the fields of the page: a rebuild between
// the focus and the typing leaves the words in no field at all, and nothing of
// them in the model. The focus is taken again for words that did land nowhere,
// and a field that keeps nothing is still a failure.
func typeIntoField(t *testing.T, tt *ui.Tester, label, text string, holds func() string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if err := tt.Focus(label); err != nil {
			t.Fatalf("Focus(%s): %v", label, err)
		}
		tt.Type(text)
		if got := holds(); got == text {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the words %q never reached the field %q, which holds %q", text, label, holds())
		}
	}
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
	// The changed files and the branches are two reads, so the files being on
	// the screen does not mean the branches are.
	waitUntil(t, tt, 3*time.Second, func() bool { return model.prState().repoRead }, "the branches of the repository to be read")
	if model.prState().repo.Current != "main" {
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
	// The form reads the changed files and the branches in two answers, and
	// each answer rebuilds its fields: wait for both of them, and type the
	// words in the way the model holds them. A rebuild between the focus of a
	// field and its typing leaves the words in no field at all, and the flow
	// then sends a form that is missing them.
	prWaitTexts(t, tt, "CHANGES TO COMMIT", "1 of 1 chosen")
	waitUntil(t, tt, 3*time.Second, func() bool { return model.prState().repoRead }, "the branches of the repository to be read")
	typeIntoField(t, tt, "Pull request title", "Add the panel", func() string { return model.prState().title.Peek() })
	typeIntoField(t, tt, "Commit message", "-m add the panel", func() string { return model.prState().message.Peek() })
	typeIntoField(t, tt, "Pull request description", "It adds the panel.", func() string { return model.prState().body.Peek() })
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
	env.onErr("git push origin ", "git push origin feat/add-the-panel: exit status 1: connection reset by peer")
	model, tt := prPanel(t, env)
	click(t, tt, "Create pull request")
	typeIntoField(t, tt, "Pull request title", "Add the panel", func() string { return model.prState().title.Peek() })
	typeIntoField(t, tt, "Commit message", "Add the panel", func() string { return model.prState().message.Peek() })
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
	if got := env.times("git push origin "); got != 2 {
		t.Errorf("pushes = %d, want the one that failed and the retry", got)
	}
	if got := env.lastIs("git push origin "); !strings.HasSuffix(got, ":refs/heads/feat/add-the-panel") {
		t.Errorf("push = %q, want the branch it makes", got)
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

	// The page reads the pull request again once a review is in, and shows no
	// form until that answer lands.
	focusForm := func() {
		t.Helper()
		waitUntil(t, tt, 3*time.Second, func() bool {
			return !model.prState().detailBusy && tt.Focus("Review comment") == nil
		}, "the review form to come back")
	}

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

	focusForm()
	tt.Type("Looks good to me")
	click(t, tt, "Approve this pull request")
	waitUntil(t, tt, 3*time.Second, func() bool {
		return env.lastIs("gh pr review") == "gh pr review 7 --approve --body-file=-"
	}, "the approval to reach GitHub")
	prWaitTexts(t, tt, "Pull request #7: approval sent.")

	focusForm()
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
	if tt.HasText("The merge did not go through") {
		t.Errorf("a review that failed is told as a merge that did not go through: %q", tt.Texts())
	}
}

func TestPullRequestPanelMergesOnlyAfterAConfirmation(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := openPullRequestPanel(t, env)
	click(t, tt, "Squash and merge")
	prWaitTexts(t, tt, `Merge #7 "Add the panel" into main with squash and merge?`, "still 9f2c1ab")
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
	if tt.HasText("The review did not go through") {
		t.Errorf("a merge that failed is told as a review that did not go through: %q", tt.Texts())
	}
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

// prPanelDetailFor is the gh answer to the read of one pull request, for the
// number and the commit of that one.
func prPanelDetailFor(t *testing.T, number int, head string) string {
	t.Helper()
	out := strings.ReplaceAll(prPanelDetail, "\"number\": 7", fmt.Sprintf("\"number\": %d", number))
	out = strings.ReplaceAll(out, "9f2c1ab44e1d3f1c0d0f1c9d2a3b4c5d6e7f8091", head)
	return out
}

// prPanelListOf is the gh answer to the listing, for the pull requests named.
func prPanelListOf(t *testing.T, numbers ...int) string {
	t.Helper()
	entries := make([]string, 0, len(numbers))
	for i, number := range numbers {
		title := fmt.Sprintf("Pull request %d", number)
		entries = append(entries, fmt.Sprintf(
			"{\"number\": %d, \"title\": %q, \"state\": \"OPEN\", \"url\": \"https://github.com/acme/app/pull/%d\", "+
				"\"headRefName\": \"feat/%d\", \"baseRefName\": \"main\", \"isDraft\": false, \"reviewDecision\": \"APPROVED\", "+
				"\"additions\": %d, \"deletions\": 1, \"updatedAt\": \"2026-12-1%dT10:00:00Z\", \"author\": {\"login\": \"agy\"}}",
			number, title, number, number, i+1, i))
	}
	return "[" + strings.Join(entries, ",\n") + "]"
}

// TestPullRequestPanelKeepsThePullRequestItOpenedLast covers the answer of a
// read the user left behind: the page of the pull request opened last stays the
// page the buttons act on, and a slow answer of another one never fills it.
func TestPullRequestPanelKeepsThePullRequestItOpenedLast(t *testing.T) {
	const otherHead = "bbbbbbb1111111111111111111111111111111111"
	env := newPRPanelEnv()
	env.
		on("gh pr list --state open ", prPanelListOf(t, 7, 8)).
		on("gh pr view 8 --json ", prPanelDetailFor(t, 8, otherHead)).
		on("gh pr diff 8", prPanelPatch)
	model, tt := prPanel(t, env)

	// Hold every answer, the way a window whose main loop is busy does.
	var mu sync.Mutex
	var held []func()
	model.post = func(apply func()) {
		mu.Lock()
		held = append(held, apply)
		mu.Unlock()
	}
	// The read of the pull request the user left is slow: it lands only after
	// the answer of the pull request opened last, whatever the order the
	// machine answers in.
	release := env.late(t, "gh pr view 7 --json ")
	takeHeld := func(what string) func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			mu.Lock()
			if len(held) > 0 {
				apply := held[0]
				held = held[1:]
				mu.Unlock()
				return apply
			}
			mu.Unlock()
			if time.Now().After(deadline) {
				t.Fatalf("the answer of %s did not come", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	click(t, tt, "PR #7 Pull request 7")
	click(t, tt, "Back")
	click(t, tt, "PR #8 Pull request 8")

	// The answer of the pull request opened last lands first, then the slow
	// answer of the one the user left.
	takeHeld("PR #8")()
	release()
	takeHeld("PR #7")()
	tt.Frame()
	state := model.prState()
	if state.number != 8 || state.detail.Number != 8 {
		t.Fatalf("page = #%d of #%d, want #8", state.number, state.detail.Number)
	}
	if state.detail.HeadRefOID != otherHead {
		t.Errorf("page head = %q, want the commit of #8", state.detail.HeadRefOID)
	}
	if !tt.HasText("Head commit " + otherHead[:7]) {
		t.Errorf("the page does not show the head commit of #8 (texts %q)", tt.Texts())
	}
	if state.detailBusy {
		t.Error("the page still waits for a read that is done")
	}
}

// TestPullRequestPanelWillNotMergeAPullRequestThatMoved keeps a merge to the
// commit the page showed: a pull request that moved on while the confirmation
// was open merges nothing.
func TestPullRequestPanelWillNotMergeAPullRequestThatMoved(t *testing.T) {
	const otherHead = "ccccccc2222222222222222222222222222222222"
	env := newPRPanelEnv()
	model, tt := openPullRequestPanel(t, env)
	stale := model.prState().detail

	env.on("gh pr view 7 --json ", prPanelDetailFor(t, 7, otherHead))
	click(t, tt, "Reload this pull request")
	prWaitTexts(t, tt, "Head commit "+otherHead[:7])

	// The confirmation the user opened belongs to the commit the page showed
	// before the reload.
	model.mergePullRequest(model.prState(), stale, workspace.MergeSquash)
	prWaitTexts(t, tt, "no longer the one this page showed")
	if env.ranAny("gh pr merge") {
		t.Errorf("a merge of another commit reached GitHub: %q", env.lastIs("gh pr merge"))
	}
}

// TestPullRequestPanelAsksForABranchWhenItCannotReadTheDefault keeps a
// repository whose default branch is unknown away from the branch it finds: the
// form asks for the branch the flow makes, and for the base to go to.
func TestPullRequestPanelAsksForABranchWhenItCannotReadTheDefault(t *testing.T) {
	env := newPRPanelEnv()
	env.
		onErr("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", "fatal: no such ref").
		onErr("gh repo view --json defaultBranchRef", "gh: not installed").
		onErr("git ls-remote --symref origin HEAD", "fatal: could not read from remote")
	model, tt := prPanel(t, env)
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt,
		"The default branch of this repository could not be read, so the flow never commits to the branch it finds: it makes a new branch.",
		"Name the branch the pull request goes into: the default branch of this repository could not be read.",
	)
	if err := tt.Focus("Branch name"); err != nil {
		t.Errorf("the form does not offer a branch to make: %v", err)
	}
	if got := model.prState().repo.DefaultKnown; got {
		t.Errorf("repository = %+v, want no default branch it could not read", model.prState().repo)
	}
}

// TestPullRequestPanelStartsAgainWhenTheFormChanged keeps the run of a failed
// form away from a form the user changed: the branch and the commit of that run
// answer the words it held, not these.
func TestPullRequestPanelStartsAgainWhenTheFormChanged(t *testing.T) {
	env := newPRPanelEnv()
	env.onErr("git push origin ", "git push origin feat/add-the-panel: exit status 1: connection reset by peer")
	_, tt := prPanel(t, env)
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
	prWaitTexts(t, tt, "Stopped at: Pushing the branch")
	inspected := env.times("git rev-parse --is-inside-work-tree")

	// The user changes the title, which is the branch the flow makes, and
	// presses the button again.
	if err := tt.Focus("Pull request title"); err != nil {
		t.Fatalf("Focus(Pull request title): %v", err)
	}
	tt.Type(" and the list")
	env.recover()
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "#7 Add the panel")
	if got := env.times("git rev-parse --is-inside-work-tree"); got <= inspected {
		t.Errorf("repository reads = %d, want the changed form to start the flow again", got)
	}
}

// TestPullRequestPanelForgetsTheRunWhenTheFormIsLeft is the other half of a run
// that stopped: a form the user leaves and opens again starts at the beginning.
func TestPullRequestPanelForgetsTheRunWhenTheFormIsLeft(t *testing.T) {
	env := newPRPanelEnv()
	env.onErr("git push origin ", "git push origin feat/add-the-panel: exit status 1: connection reset by peer")
	model, tt := prPanel(t, env)
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "CHANGES TO COMMIT")
	click(t, tt, "Back to the pull request list")
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "CHANGES TO COMMIT")
	if got := model.prState().run.Done; len(got) != 0 {
		t.Errorf("progress = %v, want a form that starts at the beginning", got)
	}
}

// TestPullRequestPanelDropsTheAnswerOfAPullRequestItLeft covers the answers of
// the three actions of a detail page: each one is about the pull request the
// page showed, so an answer that comes back after the user opened another pull
// request only clears the busy mark and writes no notice, no error and no read
// of the page it left.
func TestPullRequestPanelDropsTheAnswerOfAPullRequestItLeft(t *testing.T) {
	const nextHead = "b41d0f9c2a7e5d3b1f0a9c8e7d6c5b4a3f2e1d09"
	cases := []struct {
		name    string
		reaches string
		send    func(t *testing.T, tt *ui.Tester)
	}{
		{
			name:    "approval",
			reaches: "gh pr review",
			send: func(t *testing.T, tt *ui.Tester) {
				click(t, tt, "Approve this pull request")
			},
		},
		{
			name:    "comment",
			reaches: "gh pr comment",
			send: func(t *testing.T, tt *ui.Tester) {
				if err := tt.Focus("Review comment"); err != nil {
					t.Fatalf("Focus(Review comment): %v", err)
				}
				tt.Type("One more word")
				click(t, tt, "Send the comment")
			},
		},
		{
			name:    "merge",
			reaches: "gh pr merge",
			send: func(t *testing.T, tt *ui.Tester) {
				click(t, tt, "Squash and merge")
				prWaitTexts(t, tt, "Confirm merge")
				click(t, tt, "Confirm merge")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newPRPanelEnv()
			env.
				on("gh pr list --state open ", prPanelListOf(t, 7, 8)).
				on("gh pr view 8 --json ", prPanelDetailFor(t, 8, nextHead)).
				on("gh pr diff 8", prPanelPatch)
			model, tt := prPanel(t, env)
			click(t, tt, "PR #7 Pull request 7")
			waitUntil(t, tt, 3*time.Second, func() bool { return tt.HasText("Head commit 9f2c1ab") }, "the detail of #7 to arrive")

			// From here on the answers are held back, the way a slow network
			// holds them.
			var mu sync.Mutex
			var held []func()
			model.post = func(apply func()) {
				mu.Lock()
				held = append(held, apply)
				mu.Unlock()
			}
			takeHeld := func(want int) []func() {
				t.Helper()
				deadline := time.Now().Add(3 * time.Second)
				for {
					mu.Lock()
					if len(held) >= want {
						out := slices.Clone(held)
						held = nil
						mu.Unlock()
						return out
					}
					mu.Unlock()
					if time.Now().After(deadline) {
						t.Fatalf("held answers = %d, want %d", len(held), want)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}

			tc.send(t, tt)
			waitUntil(t, tt, 3*time.Second, func() bool { return env.ranAny(tc.reaches) }, tc.name+" to reach GitHub")

			// The user goes back and opens #8 while the answer of #7 is still on
			// its way.
			click(t, tt, "Back to the pull request list")
			click(t, tt, "PR #8 Pull request 8")
			for _, apply := range takeHeld(2) {
				apply()
			}
			tt.Frame()

			state := model.prState()
			if state.number != 8 || state.detail.Number != 8 {
				t.Fatalf("page = #%d with #%d, want #8", state.number, state.detail.Number)
			}
			if len(state.acting) > 0 || state.detailBusy {
				t.Errorf("busy = acting %v, reading %v, want a page that waits for nothing", state.acting, state.detailBusy)
			}
			if state.notice != "" {
				t.Errorf("notice = %q, want no word of #7", state.notice)
			}
			if state.reviewErr != nil || state.mergeErr != nil {
				t.Errorf("errors = %v / %v, want no word of #7", state.reviewErr, state.mergeErr)
			}
			for _, word := range []string{"#7: approval sent.", "#7: comment sent.", "#7 merged with", "The review did not go through", "The merge did not go through"} {
				if tt.HasText(word) {
					t.Errorf("the page of #8 shows %q of the pull request it took the place of", word)
				}
			}
			if !tt.HasText("Head commit " + nextHead[:7]) {
				t.Errorf("the page of #8 shows no detail of its own (texts %q)", tt.Texts())
			}
		})
	}
}

// holdAnswers keeps the answers of a window back, the way a slow network does,
// and returns what lets the next one land.
func holdAnswers(t *testing.T, model *Model) func() {
	t.Helper()
	held := make(chan func(), 16)
	model.post = func(apply func()) { held <- apply }
	return func() {
		t.Helper()
		select {
		case apply := <-held:
			apply()
		case <-time.After(3 * time.Second):
			t.Fatal("no answer arrived")
		}
	}
}

// TestPullRequestPanelSaysOnTheListWhatCameOfAPageItLeft covers an answer that
// lands on the list: the list names the pull request it is about, and the page
// of the next pull request shows no word of it.
func TestPullRequestPanelSaysOnTheListWhatCameOfAPageItLeft(t *testing.T) {
	approve := func(t *testing.T, tt *ui.Tester) { click(t, tt, "Approve this pull request") }
	merge := func(t *testing.T, tt *ui.Tester) {
		click(t, tt, "Squash and merge")
		prWaitTexts(t, tt, "Confirm merge")
		click(t, tt, "Confirm merge")
	}
	for _, tc := range []struct {
		name, reaches, fails, want string
		send                       func(t *testing.T, tt *ui.Tester)
	}{
		{name: "approval", reaches: "gh pr review", want: "Pull request #7: approval sent.", send: approve},
		{name: "merge", reaches: "gh pr merge", want: "Pull request #7: merged with squash and merge.", send: merge},
		{name: "failed merge", reaches: "gh pr merge", fails: "the base branch was modified", want: "Pull request #7: not merged. ", send: merge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newPRPanelEnv()
			env.
				on("gh pr list --state open ", prPanelListOf(t, 7, 8)).
				on("gh pr view 8 --json ", prPanelDetailFor(t, 8, "b41d0f9c2a7e5d3b1f0a9c8e7d6c5b4a3f2e1d09")).
				on("gh pr diff 8", prPanelPatch)
			if tc.fails != "" {
				env.onErr(tc.reaches, tc.fails)
			}
			model, tt := prPanel(t, env)
			click(t, tt, "PR #7 Pull request 7")
			prWaitTexts(t, tt, "Head commit 9f2c1ab")
			land := holdAnswers(t, model)
			tc.send(t, tt)
			click(t, tt, "Back to the pull request list")
			land()
			tt.Frame()

			state := model.prState()
			if state.view != prViewList || len(state.acting) > 0 || state.notice != "" {
				t.Fatalf("view %v, acting %v, notice %q, want an idle list", state.view, state.acting, state.notice)
			}
			if len(state.outcomes) != 1 {
				t.Fatalf("the list says %q, want one outcome", state.outcomes)
			}
			outcome := state.outcomes[0]
			if !strings.HasPrefix(outcome, tc.want) || !tt.HasText(outcome) {
				t.Errorf("the list says %q, want it to start with %q", outcome, tc.want)
			}
			if tc.fails != "" && !strings.Contains(outcome, tc.fails) {
				t.Errorf("the list says %q, want the cause %q", outcome, tc.fails)
			}
			if tc.fails == "" {
				// A review or merge that succeeded leaves the list with a new read.
				land()
				tt.Frame()
			}
			click(t, tt, "PR #8 Pull request 8")
			land()
			tt.Frame()
			if state.number != 8 || state.detail.Number != 8 || state.notice != "" || tt.HasText(outcome) {
				t.Errorf("page = #%d with #%d and %q, want #8 without a word of #7", state.number, state.detail.Number, state.notice)
			}
		})
	}
}

// TestPullRequestPanelStaysOnThePageOpenedAfterTheForm covers a create flow that
// ends after the user left its form: the page they opened keeps its place and
// the words typed there, and the list says what came of the form.
func TestPullRequestPanelStaysOnThePageOpenedAfterTheForm(t *testing.T) {
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprintf("fails %v", fails), func(t *testing.T) {
			env := newPRPanelEnv()
			if fails {
				env.onErr("git push origin ", "connection reset by peer")
			}
			model, tt := prPanel(t, env)
			click(t, tt, "Create pull request")
			prWaitTexts(t, tt, "CHANGES TO COMMIT")
			for label, text := range map[string]string{"Pull request title": "Add the panel", "Commit message": "Add the panel"} {
				if err := tt.Focus(label); err != nil {
					t.Fatalf("Focus(%s): %v", label, err)
				}
				tt.Type(text)
			}
			land := holdAnswers(t, model)
			click(t, tt, "Create pull request")
			state := model.prState()
			click(t, tt, "Back to the pull request list")
			click(t, tt, "PR #7 Add the panel")
			state.review.Set("half a thought")
			for state.busy || state.detailBusy {
				land()
			}
			tt.Frame()
			if state.view != prViewDetail || state.number != 7 || state.review.Peek() != "half a thought" {
				t.Fatalf("view %v on #%d with %q, want the page the user opened as they left it", state.view, state.number, state.review.Peek())
			}
			want := "is open for"
			if fails {
				want = "connection reset by peer"
			}
			if len(state.outcomes) != 1 || !strings.Contains(state.outcomes[0], want) {
				t.Errorf("outcomes = %q, want one with %q", state.outcomes, want)
			}
		})
	}
}

// TestPullRequestPanelKeepsTheFormOfALaterVisit covers a create flow that ends
// after the user left its form and came back to it: new words stay, the page
// stays, and the form says what came of the flow. Words nobody changed were
// sent, so they are cleared.
func TestPullRequestPanelKeepsTheFormOfALaterVisit(t *testing.T) {
	for _, tc := range []struct {
		name, title, want string
		fails             bool
	}{
		{name: "changed words", title: "The next change", want: "The next change"},
		{name: "changed words after a failure", title: "The next change", want: "The next change", fails: true},
		{name: "same words", title: "Add the panel", want: ""},
		{name: "same words after a failure", title: "Add the panel", want: "Add the panel", fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newPRPanelEnv()
			if tc.fails {
				env.onErr("git push origin ", "connection reset by peer")
			}
			model, tt := prPanel(t, env)
			click(t, tt, "Create pull request")
			prWaitTexts(t, tt, "CHANGES TO COMMIT")
			state := model.prState()
			state.title.Set("Add the panel")
			state.message.Set("Add the panel")
			tt.Frame()
			land := holdAnswers(t, model)
			click(t, tt, "Create pull request")
			click(t, tt, "Back to the pull request list")
			click(t, tt, "Create pull request")
			state.title.Set(tc.title)
			for state.busy || state.repoBusy || model.ws.prBusy {
				land()
			}
			tt.Frame()
			if state.view != prViewCreate || state.title.Peek() != tc.want {
				t.Fatalf("view %v with title %q, want the form with %q", state.view, state.title.Peek(), tc.want)
			}
			if state.err != nil || state.runPlan != "" || len(state.run.Done) != 0 {
				t.Errorf("err %v, plan %q, run %+v, want a form that starts a flow of its own", state.err, state.runPlan, state.run)
			}
			if len(state.outcomes) != 1 || !tt.HasText(state.outcomes[0]) {
				t.Errorf("the form says %q, want what came of the flow", state.outcomes)
			}
		})
	}
}

// TestPullRequestPanelKeepsPullRequestsApart covers two pull requests with a
// merge on its way at the same time: one never locks the other, both outcomes
// stay on the list, and the words of a review that never arrived are still
// there.
func TestPullRequestPanelKeepsPullRequestsApart(t *testing.T) {
	env := newPRPanelEnv()
	env.
		on("gh pr list --state open ", prPanelListOf(t, 7, 8)).
		on("gh pr view 8 --json ", prPanelDetailFor(t, 8, "b41d0f9c2a7e5d3b1f0a9c8e7d6c5b4a3f2e1d09")).
		on("gh pr diff 8", prPanelPatch).
		onErr("gh pr review 7", "the connection was lost")
	model, tt := prPanel(t, env)
	state := model.prState()
	click(t, tt, "PR #7 Pull request 7")
	prWaitTexts(t, tt, "Head commit 9f2c1ab")
	state.review.Set("Please split this")
	land := holdAnswers(t, model)
	click(t, tt, "Request changes to this pull request")
	waitUntil(t, tt, 3*time.Second, func() bool { return env.ranAny("gh pr review 7") }, "the review of #7 to reach GitHub")
	time.Sleep(50 * time.Millisecond)

	click(t, tt, "Back to the pull request list")
	click(t, tt, "PR #8 Pull request 8")
	if state.review.Peek() != "" {
		t.Errorf("the review of #8 starts with %q, want no words of #7", state.review.Peek())
	}
	for state.detailBusy {
		land()
	}
	tt.Frame()
	if tt.HasText("Talking to GitHub...") || tt.HasText("Merging on GitHub...") {
		t.Error("the page of #8 waits for an answer about #7")
	}
	click(t, tt, "Approve this pull request")
	click(t, tt, "Back to the pull request list")
	for len(state.acting) > 0 || len(state.outcomes) < 2 || model.ws.prBusy {
		land()
	}
	tt.Frame()
	if len(state.outcomes) != 2 || !tt.HasText(state.outcomes[0]) || !tt.HasText(state.outcomes[1]) {
		t.Fatalf("the list says %q, want what came of both", state.outcomes)
	}
	click(t, tt, "PR #7 Pull request 7")
	if state.review.Peek() != "Please split this" {
		t.Errorf("the review of #7 = %q, want the words that never arrived", state.review.Peek())
	}
}

// TestPullRequestPanelTellsThePageThatOpenedAgain covers a merge that lands
// after the user left the page of its pull request and opened it again: the
// page says so and reads the pull request once more.
func TestPullRequestPanelTellsThePageThatOpenedAgain(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := prPanel(t, env)
	state := model.prState()
	click(t, tt, "PR #7 Add the panel")
	prWaitTexts(t, tt, "Head commit 9f2c1ab")
	land := holdAnswers(t, model)
	click(t, tt, "Squash and merge")
	prWaitTexts(t, tt, "Confirm merge")
	click(t, tt, "Confirm merge")
	click(t, tt, "Back to the pull request list")
	click(t, tt, "PR #7 Add the panel")
	reads := state.detailGen
	for len(state.acting) > 0 || state.detailBusy {
		land()
	}
	tt.Frame()
	if want := "Pull request #7 merged with squash and merge."; state.notice != want || !tt.HasText(want) {
		t.Errorf("the page says %q, want %q", state.notice, want)
	}
	if state.detailGen <= reads || len(state.outcomes) != 0 {
		t.Errorf("reads %d then %d, outcomes %q, want one more read and nothing for the list", reads, state.detailGen, state.outcomes)
	}
}

// TestPullRequestListReadsAgainAfterAChangeDuringARead covers a merge that lands
// while the list is being read: the answer on its way is older than the merge,
// so the list is read once more.
func TestPullRequestListReadsAgainAfterAChangeDuringARead(t *testing.T) {
	env := newPRPanelEnv()
	model, _ := prPanel(t, env)
	land := holdAnswers(t, model)
	before := env.times("gh pr list")
	model.loadPullRequests()
	model.loadPullRequests()
	model.loadPullRequests()
	for model.ws.prBusy {
		land()
	}
	if got := env.times("gh pr list") - before; got != 2 {
		t.Errorf("reads = %d, want the one on its way and one after it", got)
	}
}
