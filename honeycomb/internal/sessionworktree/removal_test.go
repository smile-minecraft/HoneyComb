package sessionworktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestAssessSeesTheCommitsOfTheBranchOfADetachedCopy covers a copy an agent
// moved off its own branch: the branch still holds the commit, the copy does
// not show it any more, and deleting the copy would lose it all the same.
func TestAssessSeesTheCommitsOfTheBranchOfADetachedCopy(t *testing.T) {
	git := testGit(t)
	ctx := context.Background()
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	made := create(t, git, Request{Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-detach"})

	writeFiles(t, made.Path, map[string]string{"roses.txt": "white\n"})
	commit(t, made.Path, "white roses")
	runGit(t, made.Path, "switch", "--detach", made.BaseCommit)
	if got := runGit(t, made.Path, "rev-parse", "--abbrev-ref", "HEAD"); got != "HEAD" {
		t.Fatalf("the copy stands on %q, want a detached HEAD", got)
	}

	verdict, err := Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() error = %v", err)
	}
	if verdict.Removable || !verdict.Unpushed {
		t.Fatalf("a copy whose branch holds a commit that no remote branch holds = %+v", verdict)
	}
	want := runGit(t, repo, "rev-parse", "refs/heads/"+made.Branch)
	if verdict.BranchCommit != want {
		t.Errorf("the commit of the branch that was judged = %q, want %q", verdict.BranchCommit, want)
	}
}

// TestRemoveKeepsABranchThatMovedAfterItWasJudged covers the commit that lands
// between looking at a copy and removing it: the branch of the copy no longer
// points at the commit that was judged, so it stays.
func TestRemoveKeepsABranchThatMovedAfterItWasJudged(t *testing.T) {
	git := testGit(t)
	ctx := context.Background()
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	made := create(t, git, Request{Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-moved"})

	verdict, err := Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() error = %v", err)
	}
	if !verdict.Removable || verdict.BranchCommit == "" {
		t.Fatalf("a fresh copy = %+v", verdict)
	}
	writeFiles(t, made.Path, map[string]string{"roses.txt": "white\n"})
	commit(t, made.Path, "white roses")

	removed, err := Remove(ctx, git, made, BranchRemoval{Name: made.Branch, At: verdict.BranchCommit})
	if err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if removed.Branch != "" {
		t.Errorf("the branch that moved after it was judged was dropped: %+v", removed)
	}
	if _, err := os.Lstat(made.Root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy is still there: %v", err)
	}
	if got := runGit(t, repo, "rev-parse", "--verify", "refs/heads/"+made.Branch); got == "" {
		t.Error("the commit that landed after the copy was judged is in no ref any more")
	}
	if !strings.Contains(removed.Notice, made.Branch) {
		t.Errorf("the notice does not name the branch that was kept: %q", removed.Notice)
	}
}

// TestRemoveDropsTheBranchAtTheCommitThatWasJudged is the other half: the
// branch held the work that was weighed, so it goes with the copy.
func TestRemoveDropsTheBranchAtTheCommitThatWasJudged(t *testing.T) {
	git := testGit(t)
	ctx := context.Background()
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	made := create(t, git, Request{Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-dropped"})

	verdict, err := Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() error = %v", err)
	}
	removed, err := Remove(ctx, git, made, BranchRemoval{Name: made.Branch, At: verdict.BranchCommit})
	if err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if removed.Branch != made.Branch {
		t.Errorf("the branch that was dropped = %q, want %q", removed.Branch, made.Branch)
	}
	if branches := runGit(t, repo, "branch", "--list", made.Branch); branches != "" {
		t.Errorf("the branch of the copy is still there: %q", branches)
	}
}

// TestAssessAsksAboutAnIgnoredFileButOnlyMentionsAnIgnoredFolder covers the
// files git was told to forget: a .env of a copy asks a question, a node_modules
// folder is only named, because asking about it would ask on every project a
// package manager has filled.
func TestAssessAsksAboutAnIgnoredFileButOnlyMentionsAnIgnoredFolder(t *testing.T) {
	git := testGit(t)
	ctx := context.Background()
	repo := newRepo(t, map[string]string{"roses.txt": "red\n", ".gitignore": ".env\nnode_modules/\n"})
	made := create(t, git, Request{Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-ignored"})

	writeFiles(t, made.Path, map[string]string{".env": "SECRET=1\n"})
	verdict, err := Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() error = %v", err)
	}
	if !verdict.Ignored || verdict.Removable {
		t.Fatalf("a copy with an ignored file = %+v", verdict)
	}
	if !strings.Contains(verdict.Reason, ".env") {
		t.Errorf("the reason does not name the ignored file: %q", verdict.Reason)
	}
	if got := readFile(t, filepath.Join(made.Path, ".env")); got != "SECRET=1\n" {
		t.Errorf("looking at the copy changed it: %q", got)
	}

	if err := os.Remove(filepath.Join(made.Path, ".env")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, made.Path, map[string]string{"node_modules/pkg/index.js": "module.exports = 1\n"})
	verdict, err = Assess(ctx, git, made)
	if err != nil {
		t.Fatalf("Assess() error = %v", err)
	}
	if !verdict.Removable || verdict.Ignored {
		t.Fatalf("an ignored folder asked for a confirmation: %+v", verdict)
	}
	if len(verdict.IgnoredFolders) == 0 || !strings.Contains(verdict.Reason, "node_modules/") {
		t.Errorf("the reason does not mention the ignored folder: %+v", verdict)
	}
}

// TestTheTermsOfABranchAnAgentRenamedAreStillMet covers an agent that renamed
// or dropped the branch of its copy: the copy still goes, the branch an agent
// made stays, and the outcome says so.
func TestTheTermsOfABranchAnAgentRenamedAreStillMet(t *testing.T) {
	git := testGit(t)
	ctx := context.Background()
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	made := create(t, git, Request{Project: repo, Folder: filepath.Join(t.TempDir(), "copy"), Title: "Roses", SessionID: "session-renamed"})

	writeFiles(t, made.Path, map[string]string{"roses.txt": "white\n"})
	commit(t, made.Path, "white roses")
	runGit(t, made.Path, "branch", "-m", made.Branch, "honeycomb/elsewhere")

	removed, err := Remove(ctx, git, made, BranchRemoval{Name: made.Branch, At: made.BaseCommit})
	if err != nil {
		t.Fatalf("Remove() of a copy whose branch was renamed = %v", err)
	}
	if _, err := os.Lstat(made.Root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy is still there: %v", err)
	}
	if removed.Branch != "" {
		t.Errorf("a branch that was renamed was reported as dropped: %+v", removed)
	}
	if got := runGit(t, repo, "branch", "--list", "honeycomb/elsewhere"); got == "" {
		t.Error("the branch the agent made was dropped")
	}
	if !strings.Contains(removed.Notice, "honeycomb/elsewhere") {
		t.Errorf("the notice does not say the branch is still in the project: %q", removed.Notice)
	}
}

// TestACopyThatFailsLeavesNothingBehind covers a git that is ended in the middle
// of a worktree add: the folder, the branch and the registration of the
// worktree are taken back, and the project folder is left as it was.
func TestACopyThatFailsLeavesNothingBehind(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	// A smudge filter that sleeps keeps the checkout busy, so the budget of the
	// call runs out while git is writing the copy.
	runGit(t, repo, "config", "filter.slow.smudge", "sleep 2; cat")
	runGit(t, repo, "config", "filter.slow.clean", "cat")
	runGit(t, repo, "config", "filter.slow.required", "true")
	writeFiles(t, repo, map[string]string{".gitattributes": "roses.txt filter=slow\n"})
	commit(t, repo, "slow filter")
	head := runGit(t, repo, "rev-parse", "HEAD")

	git.AddTimeout = 300 * time.Millisecond
	folder := filepath.Join(t.TempDir(), "copy")
	_, err := Create(context.Background(), git, Request{Project: repo, Folder: folder, Title: "Roses", SessionID: "session-slow"})
	if err == nil {
		t.Fatal("a checkout that never finished was reported as a made copy")
	}
	if !strings.Contains(err.Error(), "ran longer than") {
		t.Errorf("the failure of a slow checkout = %v", err)
	}
	if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder of the failed copy is still there: %v", err)
	}
	if listed := runGit(t, repo, "worktree", "list", "--porcelain"); strings.Contains(strings.ToLower(listed), strings.ToLower(filepath.ToSlash(folder))) {
		t.Errorf("git still lists the failed copy: %s", listed)
	}
	if branches := runGit(t, repo, "branch", "--list", "honeycomb/*"); branches != "" {
		t.Errorf("the branch of the failed copy is still there: %q", branches)
	}
	// The project folder is the one the user had.
	if got := runGit(t, repo, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Errorf("the project branch = %q", got)
	}
	if got := runGit(t, repo, "rev-parse", "HEAD"); got != head {
		t.Errorf("the project commit = %q, want %q", got, head)
	}
	if got := runGit(t, repo, "status", "--porcelain"); got != "" {
		t.Errorf("the project folder changed: %q", got)
	}
}

// TestACopyTheCallerGaveUpOnLeavesNothingBehind covers a caller that stops
// waiting for a copy - a client that hung up cancels its call: git ends where it
// is, and what it made until then is taken back on a context of its own.
func TestACopyTheCallerGaveUpOnLeavesNothingBehind(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	runGit(t, repo, "config", "filter.slow.smudge", "sleep 2; cat")
	runGit(t, repo, "config", "filter.slow.clean", "cat")
	runGit(t, repo, "config", "filter.slow.required", "true")
	writeFiles(t, repo, map[string]string{".gitattributes": "roses.txt filter=slow\n"})
	commit(t, repo, "slow filter")

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	folder := filepath.Join(t.TempDir(), "copy")
	go func() {
		// The caller gives up while git is writing the copy, not before.
		for ctx.Err() == nil {
			if _, err := os.Lstat(folder); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		stop()
	}()
	_, err := Create(ctx, git, Request{Project: repo, Folder: folder, Title: "Roses", SessionID: "session-given-up"})
	if err == nil {
		t.Fatal("a copy the caller gave up on was reported as made")
	}
	if !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("the failure of a cancelled call = %v", err)
	}
	if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder of the copy the caller gave up on is still there: %v", err)
	}
	if listed := runGit(t, repo, "worktree", "list", "--porcelain"); strings.Contains(strings.ToLower(filepath.ToSlash(listed)), strings.ToLower(filepath.ToSlash(folder))) {
		t.Errorf("git still lists the copy of a cancelled call: %s", listed)
	}
	if branches := runGit(t, repo, "branch", "--list", "honeycomb/*"); branches != "" {
		t.Errorf("the branch of the copy of a cancelled call is still there: %q", branches)
	}
}

// TestTheGitCommandOfAnErrorNamesTheSubcommand covers the sentence a user reads
// when git fails: it names what git was asked to do, not the folder its data
// lives in.
func TestTheGitCommandOfAnErrorNamesTheSubcommand(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--git-dir=/data/repo/.git", "worktree", "remove", "--force"}, "worktree"},
		{[]string{"--git-dir", "/data/repo/.git", "worktree", "remove"}, "worktree"},
		{[]string{"-c", "core.hooksPath=/nowhere", "status", "--porcelain"}, "status"},
		{[]string{"-C", "/data/repo", "rev-parse", "HEAD"}, "rev-parse"},
		{nil, "git"},
	}
	for _, tc := range cases {
		if got := gitCommand(tc.args); got != tc.want {
			t.Errorf("gitCommand(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

// TestAGitCallSaysWhyItStopped covers what a call that did not finish says: a
// caller that gave up, a caller whose deadline passed and a git that ran too
// long are three different things.
func TestAGitCallSaysWhyItStopped(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})

	cancelled, stop := context.WithCancel(context.Background())
	stop()
	if _, err := git.run(cancelled, repo, "rev-parse", "HEAD"); err == nil {
		t.Fatal("a cancelled call was reported as done")
	} else if !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("a cancelled call says %q", err)
	}

	soon, pass := context.WithTimeout(context.Background(), time.Nanosecond)
	defer pass()
	time.Sleep(time.Millisecond)
	if _, err := git.run(soon, repo, "rev-parse", "HEAD"); err == nil {
		t.Fatal("a call whose caller's deadline passed was reported as done")
	} else if strings.Contains(err.Error(), "longer than") || !strings.Contains(err.Error(), "deadline") {
		t.Errorf("a call whose caller's deadline passed says %q", err)
	}
}

// TestAFolderThatIsGoneIsStillFoundBehindALink covers the list git prints: it
// names the real folder of a copy, and a copy that is already gone cannot be
// resolved on its own any more.
func TestAFolderThatIsGoneIsStillFoundBehindALink(t *testing.T) {
	real, links := t.TempDir(), t.TempDir()
	link := filepath.Join(links, "data")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("this machine makes no symbolic links: %v", err)
	}
	if !SamePath(filepath.Join(link, "worktrees", "gone"), filepath.Join(ResolvePath(real), "worktrees", "gone")) {
		t.Error("a missing folder behind a link is not the folder it names")
	}
	if SamePath(filepath.Join(link, "worktrees", "gone"), filepath.Join(real, "worktrees", "other")) {
		t.Error("two missing folders are the same folder")
	}
}

// TestAGitThatIsEndedTakesItsChildrenAlong covers the checkout git runs in a
// child of its own: once the call is over, nothing writes into the copy any
// more.
func TestAGitThatIsEndedTakesItsChildrenAlong(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	late := filepath.Join(t.TempDir(), "late")
	runGit(t, repo, "config", "filter.slow.smudge", "sleep 2; touch '"+filepath.ToSlash(late)+"'; cat")
	runGit(t, repo, "config", "filter.slow.clean", "cat")
	writeFiles(t, repo, map[string]string{".gitattributes": "roses.txt filter=slow\n"})
	commit(t, repo, "slow filter")

	git.AddTimeout = 500 * time.Millisecond
	folder := filepath.Join(t.TempDir(), "copy")
	if _, err := Create(context.Background(), git, Request{Project: repo, Folder: folder, Title: "Roses", SessionID: "session-tree"}); err == nil {
		t.Fatal("a checkout that never finished was reported as a made copy")
	}
	time.Sleep(3 * time.Second)
	if _, err := os.Lstat(late); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a child of git worked on after the call was over: %v", err)
	}
	if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder of the failed copy came back: %v", err)
	}
}

// TestCopiesMadeAtOnceNeverShareABranch covers two sessions that want one name:
// each gets a branch of its own, and none loses it to the other.
func TestCopiesMadeAtOnceNeverShareABranch(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	parent := t.TempDir()
	const copies = 6
	made := make([]Copy, copies)
	failed := make([]error, copies)
	var wait sync.WaitGroup
	for i := range copies {
		wait.Add(1)
		go func() {
			defer wait.Done()
			made[i], failed[i] = Create(context.Background(), git, Request{
				Project: repo, Folder: filepath.Join(parent, "copy-"+strconv.Itoa(i)), Title: "Roses", SessionID: "session-same",
			})
		}()
	}
	wait.Wait()
	seen := map[string]bool{}
	for i, one := range made {
		if failed[i] != nil {
			t.Errorf("copy %d = %v", i, failed[i])
			continue
		}
		if seen[one.Branch] {
			t.Errorf("two copies share the branch %s", one.Branch)
		}
		seen[one.Branch] = true
		if got := runGit(t, one.Root, "rev-parse", "HEAD"); got != one.BaseCommit {
			t.Errorf("copy %d stands at %q, want %q", i, got, one.BaseCommit)
		}
	}
}

func TestAReservedBranchIsNeverTakenOver(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	ctx := context.Background()
	head := runGit(t, repo, "rev-parse", "HEAD")
	first, err := reserveBranch(ctx, git, repo, "Roses", "session-same", head)
	if err != nil {
		t.Fatal(err)
	}
	second, err := reserveBranch(ctx, git, repo, "Roses", "session-same", head)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("one branch was given out twice: %s", first)
	}
}

func TestLongSessionIDsThatStartAlikeStayApart(t *testing.T) {
	one, other := shortID("aaaaaaaaaaaaaaaa-1"), shortID("aaaaaaaaaaaaaaaa-2")
	if one == other || len(one) > maxShortIDLength || len(other) > maxShortIDLength {
		t.Errorf("short ids = %q and %q", one, other)
	}
}

// TestRemoveKeepsABranchSomebodyElseWorksOn covers a branch that went to another
// folder after the agent of the copy left it: even a confirmed removal of the
// copy leaves the commits of the other one alone.
func TestRemoveKeepsABranchSomebodyElseWorksOn(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	made := makeCopy(t, git, repo, "session-a")
	runGit(t, made.Root, "checkout", "--detach")
	other := filepath.Join(t.TempDir(), "other")
	runGit(t, repo, "worktree", "add", other, made.Branch)
	writeFiles(t, other, map[string]string{"roses.txt": "white\n"})
	commit(t, other, "work of somebody else")
	head := runGit(t, other, "rev-parse", "HEAD")

	removed, err := Remove(context.Background(), git, made, BranchRemoval{Name: made.Branch, Whatever: true})
	if err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if removed.Branch != "" || !strings.Contains(removed.Notice, "in use in another folder") {
		t.Errorf("removed = %+v", removed)
	}
	if got := runGit(t, repo, "rev-parse", made.Branch); got != head {
		t.Errorf("the branch of the other folder = %q, want %q", got, head)
	}
}

// TestRemoveNeverFollowsALink covers a copy that was replaced by a link to
// another copy, with the registration of the first one gone.
func TestRemoveNeverFollowsALink(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	victim, target := makeCopy(t, git, repo, "session-victim"), makeCopy(t, git, repo, "session-target")
	writeFiles(t, victim.Root, map[string]string{"notes.txt": "keep me\n"})
	if err := os.Rename(target.Root, target.Root+"-elsewhere"); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "worktree", "prune")
	if err := os.Symlink(victim.Root, target.Root); err != nil {
		t.Skipf("this machine makes no symbolic links: %v", err)
	}
	if _, err := Remove(context.Background(), git, target, BranchRemoval{Name: target.Branch, Whatever: true}); err == nil {
		t.Error("a link was removed as if it were a copy")
	}
	// The files of the link's target do not pass for those of the copy either.
	if _, err := registrationOf(target.Root, target.Root); err == nil {
		t.Error("the registration behind a link passes for the one of the copy")
	}
	if got := readFile(t, filepath.Join(victim.Root, "notes.txt")); got != "keep me\n" {
		t.Errorf("the other copy lost its file: %q", got)
	}
	runGit(t, victim.Root, "status", "--porcelain")
}

// TestRemoveDeletesFoldersWithoutTheWriteBit covers what a module cache leaves
// in a copy, and the rest of a removal that was cut short before.
func TestRemoveDeletesFoldersWithoutTheWriteBit(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	made := makeCopy(t, git, repo, "session-sealed")
	sealed := filepath.Join(made.Root, "cache", "module")
	writeFiles(t, made.Root, map[string]string{"cache/module/file.txt": "x\n"})
	if err := os.Chmod(sealed, 0o500); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Dir(made.Root)
	writeFiles(t, parent, map[string]string{removingPrefix + "old/copy/file.txt": "x\n"})
	removed, err := Remove(context.Background(), git, made, BranchRemoval{Name: made.Branch, Whatever: true})
	if err != nil || removed.Notice != "" {
		t.Fatalf("Remove() = %+v, %v", removed, err)
	}
	if left, err := os.ReadDir(parent); err != nil || len(left) != 0 {
		t.Errorf("left next to the copies = %v, %v", left, err)
	}
	if listed := runGit(t, repo, "worktree", "list"); strings.Contains(listed, "session-sealed") {
		t.Errorf("git still lists the copy: %s", listed)
	}
}

// TestAnUnfinishedRegistrationIsTakenBack covers a git that was ended before it
// wrote where its worktree is: git reads no worktree of the repository until
// that folder is gone.
func TestAnUnfinishedRegistrationIsTakenBack(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	kept := makeCopy(t, git, repo, "session-1")
	folder := filepath.Join(t.TempDir(), "session-12")
	half := filepath.Join(repo, ".git", "worktrees", "session-12")
	if err := os.MkdirAll(half, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, half, map[string]string{"locked": "initializing\n", "gitdir": ""})
	head := runGit(t, repo, "rev-parse", "HEAD")
	runGit(t, repo, "branch", "honeycomb/half")
	if left := takeBack(context.Background(), git, repo, folder, "honeycomb/half", head); left != "" {
		t.Errorf("left = %q", left)
	}
	if _, err := os.Lstat(half); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the unfinished registration is still there: %v", err)
	}
	if listed := runGit(t, repo, "worktree", "list", "--porcelain"); !strings.Contains(listed, kept.Branch) {
		t.Errorf("the other copy lost its registration: %s", listed)
	}
}

// makeCopy makes one copy in a folder of its own, named after its session.
func makeCopy(t *testing.T, git Git, repo, session string) Copy {
	t.Helper()
	made, err := Create(context.Background(), git, Request{
		Project: repo, Folder: filepath.Join(t.TempDir(), session), Title: "Roses", SessionID: session,
	})
	if err != nil {
		t.Fatal(err)
	}
	return made
}

func TestAnUnfinishedRegistrationIsTheOneOfItsFolderAlone(t *testing.T) {
	common := t.TempDir()
	for _, name := range []string{"session-1", "session-12", "roses", "roses1", "roses-2"} {
		if err := os.MkdirAll(filepath.Join(common, "worktrees", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for folder, want := range map[string]string{"session-1": "session-1", "session-12": "session-12", "roses": "roses roses1"} {
		var got []string
		for _, admin := range registrationsFor(common, filepath.Join(t.TempDir(), folder)) {
			got = append(got, filepath.Base(admin))
		}
		if strings.Join(got, " ") != want {
			t.Errorf("registrationsFor(%q) = %v, want %q", folder, got, want)
		}
	}
}

func TestACopyIsRefusedWhenItsBaseHoldsALinkInPlaceOfTheProject(t *testing.T) {
	git := testGit(t)
	repo := newRepo(t, map[string]string{"roses.txt": "red\n"})
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(repo, "app")); err != nil {
		t.Skipf("this machine cannot make a link: %v", err)
	}
	runGit(t, repo, "config", "core.symlinks", "true")
	commit(t, repo, "a link")
	linked := runGit(t, repo, "rev-parse", "HEAD")
	if err := os.Remove(filepath.Join(repo, "app")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, repo, map[string]string{"app/deep/tulips.txt": "yellow\n"})
	commit(t, repo, "a folder")

	folder := filepath.Join(t.TempDir(), "copy")
	_, err := Create(context.Background(), git, Request{
		Project: filepath.Join(repo, "app", "deep"), Folder: folder, Title: "Roses", SessionID: "session-1", BaseRef: linked,
	})
	if err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Fatalf("Create() from a commit with a link in place of the project = %v", err)
	}
	if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 0 {
		t.Errorf("the folder behind the link = %v, %v, want nothing made there", entries, err)
	}
	if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused copy is still there: %v", err)
	}
	if left := runGit(t, repo, "branch", "--list", "honeycomb/*"); left != "" {
		t.Errorf("the refused copy left a branch: %q", left)
	}
}

func TestFolderInsideAcceptsOnlyFoldersOfTheirOwn(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"sub/deep/roses.txt": "red\n"})
	for path, want := range map[string]string{
		".": "", "sub/deep": "", "sub/deep/roses.txt": "is not a folder", "..": "is not inside", "../other": "is not inside",
	} {
		err := FolderInside(root, filepath.Join(root, filepath.FromSlash(path)))
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("FolderInside(%q) = %v, want %q", path, err, want)
		}
	}
	if err := FolderInside(root, filepath.Join(root, "sub", "gone")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("FolderInside() of a missing folder = %v", err)
	}
}
