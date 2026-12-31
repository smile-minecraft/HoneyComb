package studio

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPullRequestBackAfterPushFailureReloadsChangedFiles retries from the list
// after a commit landed but the push failed: coming back to the form must read
// the changed files again so the retry only pushes and opens the pull request.
func TestPullRequestBackAfterPushFailureReloadsChangedFiles(t *testing.T) {
	env := newPRPanelEnv()
	env.onErr("git push origin ", "fatal: network down")
	model, tt := prPanel(t, env)
	click(t, tt, "Create pull request")
	typeIntoField(t, tt, "Pull request title", "Add the panel", func() string { return model.prState().title.Peek() })
	typeIntoField(t, tt, "Commit message", "Add the panel", func() string { return model.prState().message.Peek() })
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "The pull request could not be opened", "Stopped at: Pushing the branch")
	env.mu.Lock()
	env.status = ""
	env.mu.Unlock()
	// The commit the flow reports as landed must be in the folder too: the
	// changed files of a workspace come from git, not from the fake runner.
	commitAll(t, model.ws.root, "Add the panel")
	env.recover()
	click(t, tt, "Back to the pull request list")
	prWaitTexts(t, tt, "Pull requests list", "Create pull request")
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "Commit message")
	// The form reads the changed files again as it comes back, and the answer
	// lands a moment after the form shows: the list is waited for.
	waitUntil(t, tt, 3*time.Second, func() bool {
		return len(model.ChangedFiles()) == 0
	}, "the changed files are read again as empty")
	if got := len(model.ChangedFiles()); got != 0 {
		t.Fatalf("changed files after coming back = %d, want the list read again as empty", got)
	}
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "#7 Add the panel")
	if tt.HasText("none of the chosen files has a change to commit") {
		t.Errorf("the retry blamed the chosen files: %q", tt.Texts())
	}
	if got := env.times("git commit"); got != 1 {
		t.Fatalf("commits = %d, want the one from the first run", got)
	}
	if got := env.times("git push origin "); got != 2 {
		t.Fatalf("pushes = %d, want the failed one and the retry", got)
	}
}

// TestSendingAReviewReadsThePullRequestListAgain sends an approval and checks
// the list is the thing read again, so the review state on it is GitHub's.
func TestSendingAReviewReadsThePullRequestListAgain(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := openPullRequestPanel(t, env)
	if got := env.times("gh pr list --state open "); got != 1 {
		t.Fatalf("list reads before the review = %d, want 1", got)
	}
	env.on("gh pr list --state open ", strings.Replace(prPanelList,
		"\"reviewDecision\": \"APPROVED\"", "\"reviewDecision\": \"CHANGES_REQUESTED\"", 1))
	click(t, tt, "Approve this pull request")
	waitUntil(t, tt, 3*time.Second, func() bool {
		prs, err := model.PullRequests()
		return err == nil && len(prs) == 1 && prs[0].ReviewDecision == "CHANGES_REQUESTED"
	}, "the pull request list to be read again after the review")
	if got := env.times("gh pr list --state open "); got != 2 {
		t.Fatalf("list reads after the review = %d, want 2", got)
	}
}

// TestReviewAndMergeDoNotBorrowEachOthersProgressText checks a review in flight
// never shows the merge progress, and a merge in flight never shows the review
// progress.
func TestReviewAndMergeDoNotBorrowEachOthersProgressText(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := openPullRequestPanel(t, env)
	origInput := model.prInputRunner
	reviewGate := make(chan struct{})
	reviewReached := make(chan struct{})
	mergeGate := make(chan struct{})
	mergeReached := make(chan struct{})
	var reviewOnce sync.Once
	gateReview := func(joined string) {
		if strings.HasPrefix(joined, "gh pr review") {
			reviewOnce.Do(func() {
				close(reviewReached)
				<-reviewGate
			})
		}
	}
	model.prInputRunner = func(ctx context.Context, dir, name, input string, args ...string) ([]byte, error) {
		gateReview(strings.Join(append([]string{name}, args...), " "))
		return origInput(ctx, dir, name, input, args...)
	}
	origRun := model.prRunner
	model.prRunner = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		joined := strings.Join(append([]string{name}, args...), " ")
		gateReview(joined)
		if strings.HasPrefix(joined, "gh pr merge") {
			close(mergeReached)
			<-mergeGate
		}
		return origRun(ctx, dir, name, args...)
	}
	click(t, tt, "Approve this pull request")
	select {
	case <-reviewReached:
	case <-time.After(3 * time.Second):
		t.Fatal("the review never reached the runner")
	}
	prWaitTexts(t, tt, "Talking to GitHub...")
	if tt.HasText("Merging on GitHub...") {
		t.Errorf("a review in flight showed the merge progress: %q", tt.Texts())
	}
	close(reviewGate)
	waitUntil(t, tt, 3*time.Second, func() bool {
		return !tt.HasText("Talking to GitHub...")
	}, "the review to finish")
	prWaitTexts(t, tt, "Squash and merge")
	click(t, tt, "Squash and merge")
	prWaitTexts(t, tt, "Confirm merge")
	click(t, tt, "Confirm merge")
	select {
	case <-mergeReached:
	case <-time.After(3 * time.Second):
		t.Fatal("the merge never reached the runner")
	}
	prWaitTexts(t, tt, "Merging on GitHub...")
	if tt.HasText("Talking to GitHub...") {
		t.Errorf("a merge in flight showed the review progress: %q", tt.Texts())
	}
	close(mergeGate)
	waitUntil(t, tt, 3*time.Second, func() bool {
		return !tt.HasText("Merging on GitHub...")
	}, "the merge to finish")
}

// commitAll makes a real commit in a test repository without reading the
// machine's own git settings.
func commitAll(t *testing.T, root, message string) {
	t.Helper()
	cmd := exec.Command("git", "-C", root, "-c", "user.name=Test Author",
		"-c", "user.email=test@example.invalid", "commit", "-q", "-am", message)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
}
