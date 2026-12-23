package studio

import (
	"errors"
	"image"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/theme"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/ui/deck"
	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/workspace"
)

// movingClock is the clock of a window a test moves on.
type movingClock struct{ offset atomic.Int64 }

func moveClock(model *Model) *movingClock {
	clock := &movingClock{}
	model.now = func() time.Time { return fixedNow().Add(time.Duration(clock.offset.Load())) }
	return clock
}

func (c *movingClock) pass(d time.Duration) { c.offset.Add(int64(d)) }

// moved is pull request #7 after somebody pushed to it.
func (e *prPanelEnv) moved() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.on("gh pr view 7 --json ", strings.NewReplacer(
		"9f2c1ab44e1d3f1c0d0f1c9d2a3b4c5d6e7f8091", "1234567890abcdef1234567890abcdef12345678",
		"The panel creates pull requests.", "The panel does more now.",
	).Replace(prPanelDetail))
}

// quiet lets everything the window started come back, and fails when a command
// with this prefix ran meanwhile.
func (e *prPanelEnv) quiet(t *testing.T, tt *ui.Tester, prefix string, before int, why string) {
	t.Helper()
	for range 5 {
		time.Sleep(20 * time.Millisecond)
		tt.Frame()
	}
	if got := e.times(prefix); got != before {
		t.Errorf("%s: %q ran %d times, want %d", why, prefix, got, before)
	}
}

func TestAPullRequestThatGrewOldIsReadAgainBehindThePage(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := openPullRequestPanel(t, env)
	clock := moveClock(model)
	env.moved()
	reads := env.times("gh pr view 7 ")

	// Coming back at once asks for nothing.
	clock.pass(prStale - time.Second)
	click(t, tt, "Files")
	click(t, tt, "Pull request")
	model.Focused()
	env.quiet(t, tt, "gh pr view 7 ", reads, "facts that are still fresh")

	// Nothing is asked for while another panel shows, however old it gets.
	click(t, tt, "Files")
	clock.pass(time.Hour)
	model.Focused()
	env.quiet(t, tt, "gh pr view 7 ", reads, "a panel nobody sees")

	// Coming back to the panel reads it again, and the page stays meanwhile.
	release := env.late(t, "gh pr view 7 ")
	click(t, tt, "Pull request")
	tt.Frame()
	if !tt.HasText("Head commit 9f2c1ab") || tt.HasText("Loading the pull request via gh...") {
		t.Errorf("the page went away while it was read again: %q", tt.Texts())
	}
	release()
	prWaitTexts(t, tt, "Head commit 1234567", "The panel does more now.")
	if got := env.times("gh pr view 7 "); got != reads+1 {
		t.Errorf("reads = %d, want one more than %d", got, reads)
	}
}

func TestComingBackToTheWindowReadsThePullRequestAgain(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := openPullRequestPanel(t, env)
	clock := moveClock(model)
	env.moved()

	// A collapsed deck shows no pull request.
	model.act(func() error { model.shell.Deck().ToggleCollapsed(); return nil })
	tt.Frame()
	if !model.shell.Deck().Collapsed() {
		t.Fatal("the deck is still open")
	}
	clock.pass(prStale)
	reads := env.times("gh pr view 7 ")
	model.Focused()
	env.quiet(t, tt, "gh pr view 7 ", reads, "a deck that is collapsed")

	model.act(func() error { model.shell.Deck().ToggleCollapsed(); return nil })
	prWaitTexts(t, tt, "Head commit 1234567")

	// A read that fails leaves the page as it is, and says nothing.
	env.mu.Lock()
	env.onErr("gh pr view 7 ", "could not resolve host: api.github.com")
	env.mu.Unlock()
	clock.pass(prStale)
	reads = env.times("gh pr view 7 ")
	model.Focused()
	waitUntil(t, tt, 3*time.Second, func() bool { return env.times("gh pr view 7 ") == reads+1 }, "the window's focus to read it again")
	env.quiet(t, tt, "gh pr view 7 ", reads+1, "a read that failed")
	if !tt.HasText("Head commit 1234567") || tt.HasText("could not be read") {
		t.Errorf("a read behind the page changed it though it failed: %q", tt.Texts())
	}
}

func TestNewerFactsWaitForTheReviewBeingWritten(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := openPullRequestPanel(t, env)
	clock := moveClock(model)
	env.moved()
	if err := tt.Focus("Review comment"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Half a sen")
	clock.pass(prStale)
	model.Focused()
	state := model.prState()
	waitUntil(t, tt, 3*time.Second, func() bool { return state.waiting != nil }, "the newer facts to arrive")
	tt.Frame()
	if !tt.HasText("Head commit 9f2c1ab") {
		t.Errorf("the page changed under a review being written: %q", tt.Texts())
	}
	tt.Type("tence")
	if got := state.review.Peek(); got != "Half a sentence" || !tt.Focused("Review comment") {
		t.Errorf("review = %q, focused %v, want the typing to go on", got, tt.Focused("Review comment"))
	}

	// They show once the user is done typing, and the words stay.
	tt.SetFocused(false)
	prWaitTexts(t, tt, "Head commit 1234567")
	if got := state.review.Peek(); got != "Half a sentence" {
		t.Errorf("review = %q after the page changed, want it kept", got)
	}
}

func TestNewerFactsWaitForTheMergeBeingDecided(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := openPullRequestPanel(t, env)
	clock := moveClock(model)
	env.moved()
	click(t, tt, "Squash and merge")
	prWaitTexts(t, tt, "Confirm merge")
	clock.pass(prStale)
	model.Focused()
	state := model.prState()
	waitUntil(t, tt, 3*time.Second, func() bool { return state.waiting != nil }, "the newer facts to arrive")
	tt.Frame()
	if !tt.HasText("Confirm merge") || !tt.HasText("still 9f2c1ab") {
		t.Errorf("the question about the merge changed under the user: %q", tt.Texts())
	}
	click(t, tt, "Cancel the merge")
	prWaitTexts(t, tt, "Head commit 1234567")

	// The answer names how it is merged, and the commit is the one on the page.
	click(t, tt, "Squash and merge")
	prWaitTexts(t, tt, `Merge #7 "Add the panel" into main with squash and merge?`, "still 1234567")
}

func TestAListThatGrewOldIsReadAgainBehindTheOneShown(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := prPanel(t, env)
	clock := moveClock(model)
	env.mu.Lock()
	env.on("gh pr list --state open ", strings.ReplaceAll(prPanelList, "Add the panel", "Add the better panel"))
	env.mu.Unlock()
	lists := env.times("gh pr list --state open ")
	model.Focused()
	env.quiet(t, tt, "gh pr list --state open ", lists, "a list that is still fresh")

	release := env.late(t, "gh pr list --state open ")
	clock.pass(prStale)
	model.Focused()
	tt.Frame()
	if !tt.HasText("Add the panel") || tt.HasText("Loading") {
		t.Errorf("the list went away while it was read again: %q", tt.Texts())
	}
	release()
	prWaitTexts(t, tt, "Add the better panel")
}

// TestWhatStopsAPullRequestIsSaidPlainly covers the causes a user can meet
// before anything about the project is wrong. None of them shows the command.
func TestWhatStopsAPullRequestIsSaidPlainly(t *testing.T) {
	const command = "gh pr list --state open --limit 30 --json number,title,state"
	for _, test := range []struct {
		name, detail string
		err          error
		want         []string
		plain        bool
	}{
		{"no remote", "no git remotes found", errors.New("exit status 1"), []string{"not connected to GitHub", "git remote add origin"}, true},
		{"another host", "none of the git remotes configured for this repository point to a known GitHub host.", errors.New("exit status 1"), []string{"not connected to GitHub"}, true},
		{"not signed in", "To get started with GitHub CLI, please run:  gh auth login", errors.New("exit status 4"), []string{"not signed in", "gh auth login"}, true},
		{"no repository", "fatal: not a git repository (or any of the parent directories): .git", errors.New("exit status 128"), []string{"not a git repository", "git init"}, true},
		{"unknown", "GraphQL: Something new went wrong", errors.New("exit status 1"), []string{command, "exit status 1", "GraphQL: Something new went wrong"}, false},
	} {
		err := workspace.ClassifyPRError(&workspace.CommandError{Line: command, Err: test.err, Detail: test.detail})
		got := prProblem(err)
		for _, want := range test.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q does not say %q", test.name, got, want)
			}
		}
		if test.plain && (strings.Contains(got, "--json") || strings.Contains(got, "exit status")) {
			t.Errorf("%s: %q shows the command", test.name, got)
		}
	}
	if got := prProblem(workspace.ErrGHUnavailable); !strings.Contains(got, "not installed") || !strings.Contains(got, "cli.github.com") {
		t.Errorf("without gh: %q", got)
	}
}

func TestAProjectWithoutAGitHubRemoteSaysSo(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := prPanel(t, env)
	env.mu.Lock()
	env.onErr("gh pr list --state open ", "gh pr list --state open --json number: exit status 1: no git remotes found")
	env.mu.Unlock()
	click(t, tt, "Refresh")
	prWaitTexts(t, tt, "This project is not connected to GitHub")
	if tt.HasText("gh pr list") || tt.HasText("exit status") {
		t.Errorf("the panel shows the command: %q", tt.Texts())
	}
	_ = model
}

// fieldLook is how a field is drawn: its frame, what is inside, and how far in
// the words start.
type fieldLook struct {
	frame, inside [4]uint8
	inset         int
}

// lookOf reads a field with words in it off the screen. The words stand at the
// first pixel from the left that is not the ground of the field.
func lookOf(t *testing.T, tt *ui.Tester, name string) fieldLook {
	t.Helper()
	box, ok := tt.Find(name)
	if !ok {
		t.Fatalf("no field %q", name)
	}
	picture := tt.Image()
	at := func(x, y int) [4]uint8 { return [4]uint8(picture.Pix[picture.PixOffset(x, y):][:4]) }
	left, middle := int(box.X), int(box.Y)+12
	look := fieldLook{frame: at(left, middle), inside: at(left+4, middle)}
	words := image.Rect(left+4, int(box.Y)+4, left+60, int(box.Y)+24)
	for x := words.Min.X; x < words.Max.X; x++ {
		for y := words.Min.Y; y < words.Max.Y; y++ {
			if at(x, y) != look.inside {
				look.inset = x - left
				return look
			}
		}
	}
	t.Fatalf("no words in the field %q", name)
	return look
}

// TestTheLongFieldsLookLikeTheShortOnes compares the fields for more than one
// line with the one-line field between them, at rest and with the focus, in a
// dark and a light theme.
func TestTheLongFieldsLookLikeTheShortOnes(t *testing.T) {
	env := newPRPanelEnv()
	model, tt := prPanel(t, env)
	click(t, tt, "Create pull request")
	prWaitTexts(t, tt, "COMMIT MESSAGE", "DESCRIPTION")
	state := model.prState()
	state.message.Set("Lay out")
	state.title.Set("Lay out")
	state.body.Set("Lay out")
	for _, id := range []string{theme.PresetMidnightPlumDarkID, theme.PresetDaylightHoneycombID} {
		model.act(func() error { _, err := model.Shell().SelectTheme(id); return err })
		tt.SetDark(id == theme.PresetMidnightPlumDarkID)
		if err := tt.Focus("Branch name"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
		rest := lookOf(t, tt, "Pull request title")
		if rest.frame == rest.inside {
			t.Fatalf("%s: the one-line field shows no frame", id)
		}
		for _, name := range []string{"Commit message", "Pull request description"} {
			if got := lookOf(t, tt, name); got != rest {
				t.Errorf("%s: %q looks like %v, want %v as the one-line field", id, name, got, rest)
			}
		}
		focused := map[string]fieldLook{}
		for _, name := range []string{"Pull request title", "Commit message", "Pull request description"} {
			if err := tt.Focus(name); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			look := lookOf(t, tt, name)
			look.inset = 0 // the caret and the selection stand there too
			focused[name] = look
		}
		if focused["Pull request title"].frame == rest.frame {
			t.Errorf("%s: the frame does not show the focus", id)
		}
		for name, look := range focused {
			if look != focused["Pull request title"] {
				t.Errorf("%s: %q with the focus looks like %v, want %v", id, name, look, focused["Pull request title"])
			}
		}
	}
	if model.shell.Deck().Active() != deck.TabPullRequest {
		t.Error("the panel is gone")
	}
}
