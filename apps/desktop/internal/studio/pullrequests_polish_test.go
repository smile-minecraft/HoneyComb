package studio

import (
	"context"
	"strings"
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
	env.mu.Lock()
	env.status = ""
	env.recover()
	env.mu.Unlock()
	click(t, tt, "Back to the pull request list")
	prWaitTexts(t, tt, "Pull requests list", "Create pull request")
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "Commit message")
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
	model.prInputRunner = func(ctx context.Context, dir, name, input string, args ...string) ([]byte, error) {
		joined := strings.Join(append([]string{name}, args...), " ")
		if strings.HasPrefix(joined, "gh pr review") {
			close(reviewReached)
			<-reviewGate
		}
		return origInput(ctx, dir, name, input, args...)
	}
	origRun := model.prRunner
	model.prRunner = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		joined := strings.Join(append([]string{name}, args...), " ")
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
