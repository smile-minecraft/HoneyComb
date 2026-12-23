package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Errors the pull request panel tells apart. A window says which of these it
// ran into instead of showing the raw output of a command.
var (
	// ErrGHNotLoggedIn reports a GitHub CLI with no signed-in account.
	ErrGHNotLoggedIn = errors.New("workspace: the GitHub CLI (gh) is not signed in")
	// ErrNotGitRepository reports a folder that is not inside a git worktree.
	ErrNotGitRepository = errors.New("workspace: this folder is not a git repository")
	// ErrNoGitHubRemote reports a repository whose remotes point at no GitHub host.
	ErrNoGitHubRemote = errors.New("workspace: this repository has no GitHub remote")
	// ErrNetwork reports a command that could not reach GitHub.
	ErrNetwork = errors.New("workspace: GitHub could not be reached")
	// ErrDefaultBranch reports an attempt to commit or push on the branch the
	// repository is checked out on by default.
	ErrDefaultBranch = errors.New("workspace: the default branch is never committed or pushed to")
	// ErrOwnPullRequest reports the approval GitHub refuses, because the
	// reviewer wrote the pull request.
	ErrOwnPullRequest = errors.New("workspace: GitHub does not let you approve your own pull request")
	// ErrBranchChanged reports a work tree that moved to another branch, or to
	// another commit, while a create flow was stopped in the middle: the flow
	// stops instead of carrying its commit to a branch it never read.
	ErrBranchChanged = errors.New("workspace: the branch of this flow is no longer the one it read")
)

// prCommandTimeout bounds one git or gh command of a flow, so a network that
// never answers stops instead of hanging the panel.
const prCommandTimeout = 90 * time.Second

// InputRunner runs one command with text on its standard input.
//
// The flows hand long text to git and gh this way: a commit message, a
// description, a comment or a review body is written by the user, may hold
// several lines, and may start with a dash, which no argument list carries
// safely.
type InputRunner func(ctx context.Context, dir, name, stdin string, args ...string) ([]byte, error)

// Shell runs the commands of the pull request flows. Run lists pull requests
// and reads their state; Input also carries the text a command reads from its
// standard input. A zero Shell runs the commands of this machine.
type Shell struct {
	Run   Runner
	Input InputRunner
}

// do runs one command of a flow, with stdin on its standard input when the
// command reads one. Every command is bounded by a timeout of its own.
func (s Shell) do(ctx context.Context, dir, name, stdin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, prCommandTimeout)
	defer cancel()
	if stdin != "" {
		switch {
		case s.Input != nil:
			return s.Input(ctx, dir, name, stdin, args...)
		case s.Run == nil:
			return ExecInputRunner(ctx, dir, name, stdin, args...)
		default:
			return nil, fmt.Errorf("%s %s: this runner cannot send standard input", name, strings.Join(args, " "))
		}
	}
	if s.Run != nil {
		return s.Run(ctx, dir, name, args...)
	}
	return ExecRunner(ctx, dir, name, args...)
}

// ExecInputRunner runs one command of this machine with text on its standard
// input.
func ExecInputRunner(ctx context.Context, dir, name, stdin string, args ...string) ([]byte, error) {
	return runCommand(ctx, dir, name, stdin, args...)
}

// ClassifyPRError names the cause behind a failed git or gh command: no gh on
// this machine, no signed-in account, a folder that is not a repository, no
// GitHub remote, a network that did not answer. An error it does not know is
// returned as it came.
func ClassifyPRError(err error) error {
	if err == nil {
		return nil
	}
	for _, known := range []error{
		ErrGHUnavailable, ErrGHNotLoggedIn, ErrNotGitRepository, ErrNoGitHubRemote,
		ErrNetwork, ErrDefaultBranch, ErrOwnPullRequest, ErrBranchChanged,
		ErrTimedOut, ErrCancelled,
	} {
		if errors.Is(err, known) {
			return err
		}
	}
	text := strings.ToLower(err.Error())
	switch {
	case containsAny(text, "executable file not found", "command not found"):
		return fmt.Errorf("%w: %w", ErrGHUnavailable, err)
	case containsAny(text, "not logged into any github hosts", "gh auth login", "no oauth token", "not authenticated", "authentication token"):
		return fmt.Errorf("%w: %w", ErrGHNotLoggedIn, err)
	case containsAny(text, "not a git repository"):
		return fmt.Errorf("%w: %w", ErrNotGitRepository, err)
	case containsAny(text, "no git remotes found", "none of the git remotes configured", "no remotes found"):
		return fmt.Errorf("%w: %w", ErrNoGitHubRemote, err)
	case containsAny(text, "can not approve your own", "cannot approve your own", "can not request changes on your own"):
		return fmt.Errorf("%w: %w", ErrOwnPullRequest, err)
	case containsAny(text, "ran out of time", "signal: killed", "dial tcp", "no such host", "i/o timeout", "timeout", "network is unreachable",
		"connection refused", "connection reset", "tls handshake", "temporary failure in name resolution",
		"context deadline exceeded", "unexpected eof"):
		return fmt.Errorf("%w: %w", ErrNetwork, err)
	}
	return err
}

// containsAny reports whether text holds one of the fragments.
func containsAny(text string, fragments ...string) bool {
	for _, fragment := range fragments {
		if strings.Contains(text, fragment) {
			return true
		}
	}
	return false
}

// PRRepository is what the create form reads of a repository before it offers
// to open a pull request.
type PRRepository struct {
	// Remote is the name of the GitHub remote the branch is pushed to.
	Remote string
	// Current is the checked out branch, empty on a detached HEAD.
	Current string
	// DefaultBranch is the branch the repository is checked out on by default,
	// and the one the flow never commits or pushes to.
	DefaultBranch string
	// DefaultKnown reports whether DefaultBranch was read from the remote. A
	// repository whose default branch could not be read is treated as one the
	// flow may not commit to at all.
	DefaultKnown bool
}

// OnDefaultBranch reports whether the work tree can not be committed to as it
// stands, so the flow has to make a branch before it commits anything. A
// repository whose default branch the flow could not read answers yes: a
// branch it can not tell apart from the default one is never committed to.
func (r PRRepository) OnDefaultBranch() bool {
	if !r.DefaultKnown {
		return true
	}
	return r.Current == "" || r.Current == r.DefaultBranch
}

// ReadRepository reads the state the create form needs.
func ReadRepository(ctx context.Context, sh Shell, root string) (PRRepository, error) {
	if strings.TrimSpace(root) == "" {
		return PRRepository{}, errors.New("open a project folder first")
	}
	out, err := sh.do(ctx, root, "git", "", "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return PRRepository{}, fmt.Errorf("%w: %v", ErrNotGitRepository, err)
	}
	if strings.TrimSpace(string(out)) != "true" {
		return PRRepository{}, ErrNotGitRepository
	}
	remotes, err := sh.do(ctx, root, "git", "", "remote", "-v")
	if err != nil {
		return PRRepository{}, ClassifyPRError(err)
	}
	repo := PRRepository{Remote: githubRemote(string(remotes))}
	if repo.Remote == "" {
		return PRRepository{}, ErrNoGitHubRemote
	}
	if out, err := sh.do(ctx, root, "git", "", "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		repo.Current = strings.TrimSpace(string(out))
	}
	repo.DefaultBranch, repo.DefaultKnown = defaultBranch(ctx, sh, root, repo.Remote)
	return repo, nil
}

// githubRemote picks the remote a pull request can be pushed to: the first one
// whose address names a GitHub host.
func githubRemote(remotes string) string {
	for _, line := range strings.Split(remotes, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if strings.Contains(strings.ToLower(fields[1]), "github.com") {
			return fields[0]
		}
	}
	return ""
}

// defaultBranch reads the branch the remote is checked out on by default. It
// asks the remote head the clone holds, then the GitHub CLI, then the remote
// itself, and reports that it does not know the branch when all three fail: a
// guess from the branches a repository happens to hold is what let a flow
// commit to a branch it never read.
func defaultBranch(ctx context.Context, sh Shell, root, remote string) (string, bool) {
	ref := "refs/remotes/" + remote + "/HEAD"
	if out, err := sh.do(ctx, root, "git", "", "symbolic-ref", "--quiet", "--short", ref); err == nil {
		if name := knownBranch(strings.TrimPrefix(strings.TrimSpace(string(out)), remote+"/")); name != "" {
			return name, true
		}
	}
	if out, err := sh.do(ctx, root, "gh", "", "repo", "view", "--json", "defaultBranchRef"); err == nil {
		var wire struct {
			DefaultBranchRef struct {
				Name string `json:"name"`
			} `json:"defaultBranchRef"`
		}
		if json.Unmarshal(out, &wire) == nil {
			if name := knownBranch(wire.DefaultBranchRef.Name); name != "" {
				return name, true
			}
		}
	}
	return liveDefaultBranch(ctx, sh, root, remote)
}

// knownBranch is the branch name a remote named, or "" when it named something
// that is no branch of this repository.
func knownBranch(name string) string {
	name = strings.TrimSpace(name)
	if ValidBranchName(name) != nil {
		return ""
	}
	return name
}

// PRStep names one step of the flow that turns a working tree into a pull
// request. The steps run in order, and a step that already finished is not run
// again when the user retries after a failure.
type PRStep string

// The steps of the create flow, in the order they run.
const (
	StepInspect PRStep = "inspect"
	StepBranch  PRStep = "branch"
	StepCommit  PRStep = "commit"
	StepPush    PRStep = "push"
	StepCreate  PRStep = "create"
)

// PRSteps are the steps of the create flow, in the order they run.
var PRSteps = []PRStep{StepInspect, StepBranch, StepCommit, StepPush, StepCreate}

// PRStepTitle names one step the way the panel shows it while it runs.
func PRStepTitle(step PRStep) string {
	switch step {
	case StepInspect:
		return "Reading the repository"
	case StepBranch:
		return "Preparing the branch"
	case StepCommit:
		return "Committing the changes"
	case StepPush:
		return "Pushing the branch"
	case StepCreate:
		return "Opening the pull request"
	}
	return "Working"
}

// PRStepNumber is the place of a step in the flow, counting from one.
func PRStepNumber(step PRStep) int {
	for i, known := range PRSteps {
		if known == step {
			return i + 1
		}
	}
	return 0
}

// StepError names the step a failure belongs to, so the panel can say where
// the flow stopped and where a retry starts.
type StepError struct {
	Step PRStep
	Err  error
}

// Error reports the cause of the failure.
func (e *StepError) Error() string { return e.Err.Error() }

// Unwrap returns the cause, so a caller can tell a missing gh from a network
// failure inside the step.
func (e *StepError) Unwrap() error { return e.Err }

// FailedStep reports the step a failure stopped at.
func FailedStep(err error) (PRStep, bool) {
	var stepErr *StepError
	if errors.As(err, &stepErr) {
		return stepErr.Step, true
	}
	return "", false
}

// PRCreateRequest is what the create form collected: which changed files to
// commit, the message of the commit, the branch, and the pull request itself.
type PRCreateRequest struct {
	Root    string
	Files   []string
	Message string
	Branch  string
	Base    string
	Title   string
	Body    string
	Draft   bool
}

// PRCreateRun is how far a create flow got. The panel keeps it across a
// failure: a retry picks up at the step that failed, and a commit that already
// landed is never made twice.
type PRCreateRun struct {
	// Remote is the name of the GitHub remote the branch is pushed to.
	Remote string
	// DefaultBranch is the branch the remote itself says it is checked out on
	// by default, read again right before the flow writes anything, and empty
	// when the remote did not answer.
	DefaultBranch string
	// DefaultKnown reports whether the remote named DefaultBranch in time.
	DefaultKnown bool
	// CachedBranch is the default branch the clone's own remote head names. A
	// clone keeps that answer from the day it was cloned, so it is held apart
	// from the live one: the flow protects both and writes on neither.
	CachedBranch string
	// CachedKnown reports whether the clone named CachedBranch at all.
	CachedKnown bool
	// PushSHA is the commit the push sends. It is recorded before the push runs,
	// so a work tree that moves meanwhile never decides what leaves this machine.
	PushSHA string
	// Current is the branch the flow found checked out.
	Current string
	// Branch is the branch the flow works on, made when the repository sat on
	// the default branch or the flow could not read which branch that is.
	Branch string
	// Base is the branch the pull request goes into, and the one the flow never
	// commits or pushes to either.
	Base string
	// Committed reports whether the flow made a commit.
	Committed bool
	// HeadSHA is the commit the flow made. A retry carries on only while the
	// branch still ends at it.
	HeadSHA string
	// Done marks the steps that finished.
	Done map[PRStep]bool
	// Result is what the finished flow opened.
	Result PRCreateResult
}

// Clone copies the progress, for work that runs off the window's thread: the
// window reads and shows the copy only when the work comes back.
func (r PRCreateRun) Clone() *PRCreateRun {
	out := r
	out.Done = make(map[PRStep]bool, len(r.Done))
	for step, done := range r.Done {
		out.Done[step] = done
	}
	return &out
}

// Finished reports whether a step already ran.
func (r *PRCreateRun) Finished(step PRStep) bool { return r.Done[step] }

// PRCreateResult is what the create flow left: the pull request it opened, or
// the one that was already open for the branch.
type PRCreateResult struct {
	Number int
	URL    string
	Branch string
	// Existing reports an open pull request of the same branch that the flow
	// opened instead of making a second one.
	Existing bool
}

// CreatePullRequest takes a working tree to an open pull request: it makes a
// branch when the repository sits on its default branch, commits the chosen
// files, pushes the branch and opens the pull request.
//
// A step that already finished is skipped, so a flow that failed half way
// carries on where it stopped. progress is told which step is running.
func CreatePullRequest(ctx context.Context, sh Shell, req PRCreateRequest, run *PRCreateRun, progress func(PRStep)) (PRCreateResult, error) {
	if run == nil {
		run = &PRCreateRun{}
	}
	if run.Done == nil {
		run.Done = map[PRStep]bool{}
	}
	root := strings.TrimSpace(req.Root)
	fail := func(step PRStep, err error) (PRCreateResult, error) {
		return PRCreateResult{}, &StepError{Step: step, Err: ClassifyPRError(err)}
	}
	report := func(step PRStep) {
		if progress != nil {
			progress(step)
		}
	}
	if root == "" {
		return fail(StepInspect, errors.New("open a project folder first"))
	}

	if !run.Finished(StepInspect) {
		report(StepInspect)
		repo, err := ReadRepository(ctx, sh, root)
		if err != nil {
			return fail(StepInspect, err)
		}
		run.Remote, run.Current = repo.Remote, repo.Current
		// The clone answers what the remote was checked out on the day it was
		// cloned, and it keeps that answer after the remote moved on. The flow
		// therefore asks the remote itself before it writes anything, and a
		// remote that does not answer leaves the default branch unknown.
		run.CachedBranch, run.CachedKnown = repo.DefaultBranch, repo.DefaultKnown
		run.DefaultBranch, run.DefaultKnown = liveDefaultBranch(ctx, sh, root, repo.Remote)
		run.Done[StepInspect] = true
	}

	if !run.Finished(StepBranch) {
		// What the commit would refuse is refused before the flow makes a branch:
		// a form that has to change first must not leave the work tree on a
		// branch named after its old title.
		if _, err := checkCommit(ctx, sh, req); err != nil {
			return fail(StepCommit, err)
		}
		report(StepBranch)
		branch, err := prepareBranch(ctx, sh, req, run)
		if err != nil {
			return fail(StepBranch, err)
		}
		run.Branch = branch
		run.Done[StepBranch] = true
	}
	// The flow never commits or pushes to the default branch, nor to the branch
	// the pull request goes into, whatever the form held or the progress claims.
	if err := run.refuses(run.Branch); err != nil {
		return fail(StepBranch, err)
	}

	if !run.Finished(StepCommit) {
		report(StepCommit)
		if err := guardBranch(ctx, sh, root, run); err != nil {
			return fail(StepCommit, err)
		}
		committed, head, err := commitChanges(ctx, sh, req, run)
		if err != nil {
			return fail(StepCommit, err)
		}
		run.Committed = committed
		if committed {
			run.HeadSHA = head
			run.PushSHA = head
		} else {
			// A flow that commits nothing pins the commit the branch ends at
			// now, so the push sends that one and not whatever the branch holds
			// by the time the push runs.
			out, err := sh.do(ctx, root, "git", "", "rev-parse", "HEAD")
			if err != nil {
				return fail(StepCommit, fmt.Errorf("the branch has no commit to push: %w", err))
			}
			run.PushSHA = strings.TrimSpace(string(out))
		}
		run.Done[StepCommit] = true
	}

	if !run.Finished(StepPush) {
		report(StepPush)
		if err := guardBranch(ctx, sh, root, run); err != nil {
			return fail(StepPush, err)
		}
		// The refspec names the commit this flow recorded and the branch it goes
		// to: a work tree that moved after the guard still pushes what the flow
		// read, the push never depends on the upstream of a branch, and it never
		// needs --force.
		if run.PushSHA == "" {
			return fail(StepPush, errors.New("this flow recorded no commit to push"))
		}
		refspec := run.PushSHA + ":refs/heads/" + run.Branch
		if _, err := sh.do(ctx, root, "git", "", "push", run.Remote, refspec); err != nil {
			return fail(StepPush, err)
		}
		// The tracking of the local branch is set apart from the push, so a push
		// that landed is never reported as failed because the tracking did not.
		setUpstream(ctx, sh, root, run.Remote, run.Branch)
		run.Done[StepPush] = true
	}

	if !run.Finished(StepCreate) {
		report(StepCreate)
		result, err := openPullRequest(ctx, sh, req, run)
		if err != nil {
			return fail(StepCreate, err)
		}
		run.Result = result
		run.Done[StepCreate] = true
	}
	return run.Result, nil
}

// prepareBranch picks the branch the work goes to: the one that is already
// checked out when it is neither the default branch nor the branch the pull
// request goes into, and a new branch the flow makes otherwise. A repository
// whose default branch the flow could not read always gets a new branch.
func prepareBranch(ctx context.Context, sh Shell, req PRCreateRequest, run *PRCreateRun) (string, error) {
	base, err := resolveBase(req, run)
	if err != nil {
		return "", err
	}
	run.Base = base
	current, err := currentBranch(ctx, sh, req.Root)
	if err != nil {
		return "", err
	}
	// The branch the work tree sits on is kept only when the remote answered
	// and that branch is neither the default one nor the base of the pull
	// request. Without a live answer the flow makes a branch of its own.
	if run.DefaultKnown && current != "" && run.refuses(current) == nil {
		return current, nil
	}
	name := strings.TrimSpace(req.Branch)
	if name == "" {
		name = BranchFromTitle(req.Title)
	}
	if err := ValidBranchName(name); err != nil {
		return "", err
	}
	if err := run.refuses(name); err != nil {
		return "", err
	}
	if _, err := sh.do(ctx, req.Root, "git", "", "switch", "--create", name); err != nil {
		return "", err
	}
	return name, nil
}

// resolveBase is the branch the pull request goes into: the one the form names,
// and the branch the remote is checked out on when the form names none.
func resolveBase(req PRCreateRequest, run *PRCreateRun) (string, error) {
	base := strings.TrimSpace(req.Base)
	if base == "" {
		base = run.DefaultBranch
	}
	if base == "" {
		return "", errors.New("the default branch of this repository could not be read, so name the branch the pull request goes into")
	}
	if err := ValidBranchName(base); err != nil {
		return "", fmt.Errorf("the base branch is not a branch name: %w", err)
	}
	return base, nil
}

// currentBranch reads the branch the work tree is on right now.
func currentBranch(ctx context.Context, sh Shell, root string) (string, error) {
	out, err := sh.do(ctx, root, "git", "", "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", errors.New("the work tree is on no branch, so the flow stops without committing")
	}
	return strings.TrimSpace(string(out)), nil
}

// guardBranch stops a flow that would commit or push to a branch it never read:
// the work tree moved to another branch, or its branch ends somewhere else than
// at the commit this flow made.
func guardBranch(ctx context.Context, sh Shell, root string, run *PRCreateRun) error {
	current, err := currentBranch(ctx, sh, root)
	if err != nil {
		return err
	}
	if err := run.refuses(current); err != nil {
		return err
	}
	if run.Branch != "" && current != run.Branch {
		return fmt.Errorf("%w: it moved from %q to %q, so nothing was committed; start the flow again",
			ErrBranchChanged, run.Branch, current)
	}
	if !run.Committed || run.HeadSHA == "" {
		return nil
	}
	out, err := sh.do(ctx, root, "git", "", "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head := strings.TrimSpace(string(out)); head != run.HeadSHA {
		return fmt.Errorf("%w: %s moved from %s to %s, so nothing was committed; start the flow again",
			ErrBranchChanged, current, shortCommit(run.HeadSHA), shortCommit(head))
	}
	return nil
}

// shortCommit is the first seven characters of a commit id.
func shortCommit(sha string) string {
	if len(sha) <= 7 {
		return sha
	}
	return sha[:7]
}

// refuses reports why the flow never commits or pushes to a branch: it is the
// default branch the remote named, the one the clone holds as the head of the
// remote, or the branch the pull request goes into. An empty name names no
// branch at all and is refused the same way.
func (r *PRCreateRun) refuses(branch string) error {
	switch {
	case branch == "":
		return ErrDefaultBranch
	case r.DefaultKnown && branch == r.DefaultBranch:
		return fmt.Errorf("%w: %q is the branch the repository is checked out on by default", ErrDefaultBranch, branch)
	case r.CachedKnown && branch == r.CachedBranch:
		return fmt.Errorf("%w: %q is the branch the remote head this clone holds names", ErrDefaultBranch, branch)
	case r.Base != "" && branch == r.Base:
		return fmt.Errorf("%w: %q is the branch the pull request goes into", ErrDefaultBranch, branch)
	}
	return nil
}

// liveDefaultBranch asks the remote itself which branch it is checked out on.
// The clone holds an answer of its own from the day it was cloned, and that
// answer outlives a remote that changed its default branch, so the flow asks
// again and treats a remote that does not answer as one whose default branch is
// unknown.
func liveDefaultBranch(ctx context.Context, sh Shell, root, remote string) (string, bool) {
	if remote == "" {
		return "", false
	}
	out, err := sh.do(ctx, root, "git", "", "ls-remote", "--symref", remote, "HEAD")
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, "ref: ") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "ref: "))
		if len(fields) == 0 {
			continue
		}
		if name := knownBranch(strings.TrimPrefix(fields[0], "refs/heads/")); name != "" {
			return name, true
		}
	}
	return "", false
}

// setUpstream makes the local branch track the remote branch it was pushed to.
// A tracking that cannot be set changes nothing about the push that landed, so
// it is never reported as a failed push.
func setUpstream(ctx context.Context, sh Shell, root, remote, branch string) {
	if _, err := sh.do(ctx, root, "git", "", "branch", "--set-upstream-to="+remote+"/"+branch, branch); err != nil {
		return
	}
}

// projectPrefix is the path from the top of the work tree to the folder the
// flow works in, as git prints it.
func projectPrefix(ctx context.Context, sh Shell, root string) (string, error) {
	out, err := sh.do(ctx, root, "git", "", "rev-parse", "--show-prefix")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// withinProject turns a path git printed from the top of the work tree into the
// path the form lists, and reports a path outside the folder the form shows.
func withinProject(path, prefix string) (string, bool) {
	if prefix == "" {
		return path, path != ""
	}
	rest, ok := strings.CutPrefix(path, prefix)
	if !ok || rest == "" {
		return "", false
	}
	return rest, true
}

// literalSpecs names paths the way git reads them as the files they are. The
// magic prefix is part of each path rather than a flag of the environment, so a
// hook the commit runs still reads its own pathspecs the way its author wrote
// them, and a star, a colon or a space in a name is the name itself.
func literalSpecs(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		out = append(out, ":(literal)"+path)
	}
	return out
}

// commitChanges commits the files the form chose, and only them, and reports
// the commit it made.
//
// The commit is made with --only, so the changes the user staged for the files
// the form left out stay staged the way they were: git records the work tree of
// the named paths and leaves the index of every other path alone. A form that
// chose no file skips the commit; a form that chose files and has nothing to
// commit fails instead of carrying on to a pull request of no change.
func commitChanges(ctx context.Context, sh Shell, req PRCreateRequest, run *PRCreateRun) (bool, string, error) {
	plan, err := checkCommit(ctx, sh, req)
	if err != nil || len(plan.Commit) == 0 {
		return false, "", err
	}
	added, err := addIntentToAdd(ctx, sh, req.Root, plan.Untracked)
	if err != nil {
		return false, "", err
	}
	// The message goes in on standard input: it may hold several lines, its
	// first word may start with a dash, and --cleanup=whitespace keeps the lines
	// that start with a hash. Every path carries the :(literal) magic, so a
	// star, a colon or a leading space in a name is the name itself.
	args := append([]string{"commit", "--only", "--cleanup=whitespace", "--file=-", "--"}, literalSpecs(plan.Commit)...)
	if _, err := sh.do(ctx, req.Root, "git", req.Message, args...); err != nil {
		if added {
			// The index goes back the way the user had it even though the
			// command that failed may have run out of time or lost its context.
			// A restore that fails is told to the user: the index is then left
			// with entries the user never made.
			if restoreErr := restoreIntentToAdd(ctx, sh, req.Root, plan.Untracked); restoreErr != nil {
				return false, "", fmt.Errorf("%w; the index of the files the failed commit named could not be put back: %v", err, restoreErr)
			}
		}
		return false, "", err
	}
	out, err := sh.do(ctx, req.Root, "git", "", "rev-parse", "HEAD")
	if err != nil {
		return true, "", err
	}
	return true, strings.TrimSpace(string(out)), nil
}

// checkCommit reads what a commit of the chosen files would carry and refuses
// what can not be committed. It changes nothing. A form that chose no file gets
// an empty plan.
func checkCommit(ctx context.Context, sh Shell, req PRCreateRequest) (commitPlan, error) {
	files := literalPaths(req.Files)
	if len(files) == 0 {
		return commitPlan{}, nil
	}
	if strings.TrimSpace(req.Message) == "" {
		return commitPlan{}, errors.New("a commit message is required to commit the chosen files")
	}
	// A work tree in the middle of a merge carries the merge itself into the
	// commit, which is not the change the form chose.
	if _, err := sh.do(ctx, req.Root, "git", "", "rev-parse", "--quiet", "--verify", "MERGE_HEAD"); err == nil {
		return commitPlan{}, errors.New("a merge is in progress in this work tree: finish it before a pull request commits")
	}
	plan, err := planCommit(ctx, sh, req.Root, files)
	if err != nil {
		return commitPlan{}, err
	}
	if len(plan.Commit) == 0 {
		return commitPlan{}, errors.New("none of the chosen files has a change to commit; change one or choose none of them")
	}
	return plan, nil
}

// commitPlan is what a commit of the chosen files carries.
type commitPlan struct {
	// Commit holds the paths the commit names, with the path a rename came from
	// in front of the path it went to: a commit that names only the new side of
	// a rename records a new file and leaves the old one behind.
	Commit []string
	// Untracked holds the paths the index does not know yet.
	Untracked []string
}

// planCommit reads the changed paths of the work tree and keeps the ones the
// form chose. Nothing else is named: a changed file the form left out stays out
// of the commit whether or not the user staged it before.
//
// The form lists the paths of the folder it shows, while git prints them from
// the top of the work tree, so every path is turned into the path of that
// folder and a path outside it is never named. A chosen file that is only
// partly staged stops the plan before anything is written: git records the work
// tree of a named path, so a commit of it would carry the changes the user kept
// out of the index.
func planCommit(ctx context.Context, sh Shell, root string, chosen []string) (commitPlan, error) {
	out, err := sh.do(ctx, root, "git", "", "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return commitPlan{}, err
	}
	prefix, err := projectPrefix(ctx, sh, root)
	if err != nil {
		return commitPlan{}, err
	}
	wanted := make(map[string]bool, len(chosen))
	for _, path := range chosen {
		wanted[path] = true
	}
	var plan commitPlan
	seen := map[string]bool{}
	for _, change := range parseStatusRecords(string(out)) {
		path, ok := withinProject(change.Path, prefix)
		if !ok {
			continue
		}
		origPath := ""
		if change.OrigPath != "" {
			from, inside := withinProject(change.OrigPath, prefix)
			if !inside {
				// A rename that moves a file out of the folder the form shows
				// (or in from outside it) is not this folder's change to record.
				continue
			}
			origPath = from
		}
		if !wanted[path] && !wanted[origPath] {
			continue
		}
		if partlyStaged(change) {
			return commitPlan{}, fmt.Errorf("the file %q has only some of its changes staged; stage the rest of it or unstage it before the pull request commits", path)
		}
		for _, named := range []string{origPath, path} {
			if named == "" || seen[named] {
				continue
			}
			seen[named] = true
			plan.Commit = append(plan.Commit, named)
		}
		if change.Untracked {
			plan.Untracked = append(plan.Untracked, path)
		}
	}
	return plan, nil
}

// partlyStaged reports a file whose index entry differs from its commit and
// whose work tree differs from its index: the user staged some of its changes
// and kept the rest out. An untracked file is not one of them.
func partlyStaged(change statusRecord) bool {
	if change.Untracked || len(change.Code) < 2 {
		return false
	}
	return change.Code[0] != ' ' && change.Code[0] != '?' && change.Code[0] != '!' &&
		change.Code[1] != ' ' && change.Code[1] != '!'
}

// statusRecord is one changed path of a work tree, as
// git status --porcelain=v1 -z prints it.
type statusRecord struct {
	// Code is the two letters of the change: the index on the left, the work
	// tree on the right.
	Code string
	// Path is the path the file has now, exactly as git printed it.
	Path string
	// OrigPath is the path a rename or a copy came from.
	OrigPath string
	// Untracked reports a file the index does not know.
	Untracked bool
}

// parseStatusRecords splits the NUL separated records of a porcelain status.
// The paths are kept as they are: a name may start with a space, hold one, or
// be a name git would read as a pattern.
func parseStatusRecords(text string) []statusRecord {
	records := strings.Split(text, "\x00")
	out := make([]statusRecord, 0, len(records))
	for i := 0; i < len(records); i++ {
		record := records[i]
		if len(record) < 4 {
			continue
		}
		code, path := record[:2], record[3:]
		change := statusRecord{Code: code, Path: path, Untracked: code == "??"}
		switch code[0] {
		case 'R', 'C':
			i++
			if i < len(records) {
				change.OrigPath = records[i]
			}
		}
		out = append(out, change)
	}
	return out
}

// addIntentToAdd puts the untracked files the commit carries into the index,
// which is what git asks for before it accepts a path the index does not know.
// It reports whether it touched the index, so a commit that does not go through
// leaves the work tree as the user had it.
func addIntentToAdd(ctx context.Context, sh Shell, root string, untracked []string) (bool, error) {
	if len(untracked) == 0 {
		return false, nil
	}
	if _, err := sh.do(ctx, root, "git", "", append([]string{"add", "--intent-to-add", "--"}, literalSpecs(untracked)...)...); err != nil {
		return false, err
	}
	return true, nil
}

// restoreIntentToAdd takes those index entries back out, so the files the
// failed commit named stay untracked.
//
// It runs on a context of its own, without the end of the one the caller holds:
// the command that failed may have used up the time of the flow or lost its
// context to a window that left the project, and the index still has to be put
// back. A restore that fails comes back as an error, because the index is then
// left with entries the user did not make.
func restoreIntentToAdd(ctx context.Context, sh Shell, root string, untracked []string) error {
	if len(untracked) == 0 {
		return nil
	}
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), prCommandTimeout)
	defer cancel()
	args := append([]string{"reset", "--quiet", "--"}, literalSpecs(untracked)...)
	if _, err := sh.do(restoreCtx, root, "git", "", args...); err != nil {
		return fmt.Errorf("reset the index of the untracked files: %w", err)
	}
	return nil
}

// openPullRequest opens the pull request of the branch, or reports the one
// that is already open for it.
func openPullRequest(ctx context.Context, sh Shell, req PRCreateRequest, run *PRCreateRun) (PRCreateResult, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return PRCreateResult{}, errors.New("a pull request title is required")
	}
	base := strings.TrimSpace(req.Base)
	if base == "" {
		base = run.Base
	}
	if base == "" {
		base = run.DefaultBranch
	}
	if base == "" {
		return PRCreateResult{}, errors.New("a pull request needs a base branch")
	}
	if base == run.Branch {
		return PRCreateResult{}, fmt.Errorf("the base branch %q is the branch being pushed", base)
	}
	out, err := sh.do(ctx, req.Root, "gh", "", "pr", "list", "--head", run.Branch, "--state", "open", "--json", "number,url")
	if err != nil {
		return PRCreateResult{}, err
	}
	var open []struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal(out, &open); err != nil {
		return PRCreateResult{}, fmt.Errorf("workspace: decode gh pr list: %w", err)
	}
	if len(open) > 0 {
		return PRCreateResult{Number: open[0].Number, URL: open[0].URL, Branch: run.Branch, Existing: true}, nil
	}
	args := []string{
		"pr", "create",
		"--base=" + base,
		"--head=" + run.Branch,
		"--title=" + title,
		"--body-file=-",
	}
	if req.Draft {
		args = append(args, "--draft")
	}
	out, err = sh.do(ctx, req.Root, "gh", req.Body, args...)
	if err != nil {
		return PRCreateResult{}, err
	}
	url := lastURL(string(out))
	return PRCreateResult{Number: PRNumberFromURL(url), URL: url, Branch: run.Branch}, nil
}

// literalPaths keeps the slash paths of the form in the order they were given,
// exactly as the work tree names them, and drops the ones no work tree holds.
// A name may start with a space, a dash or a colon, and trimming or cleaning it
// would commit another file.
func literalPaths(files []string) []string {
	out := make([]string, 0, len(files))
	for _, file := range files {
		path := filepath.ToSlash(file)
		switch {
		case path == "", path == ".", path == "..":
			continue
		case strings.HasPrefix(path, "/"), strings.ContainsRune(path, 0):
			continue
		case strings.HasPrefix(path, "../"), strings.Contains(path, "/../"):
			continue
		}
		out = append(out, path)
	}
	return out
}

// BranchFromTitle turns a pull request title into a readable branch name. A
// title without ASCII letters or digits, as a title in another script may be,
// falls back to a plain name.
func BranchFromTitle(title string) string {
	slug := slugify(title)
	if slug == "" {
		slug = "update"
	}
	return "feat/" + slug
}

// slugify keeps the letters and digits of a title, in lowercase, joined by
// single dashes.
func slugify(text string) string {
	var out strings.Builder
	dash := false
	for _, r := range strings.ToLower(text) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			out.WriteRune(r)
			dash = false
		case dash || out.Len() == 0:
			// No branch starts with a dash or holds two in a row.
		default:
			dash = true
			out.WriteByte('-')
		}
	}
	slug := strings.Trim(out.String(), "-")
	if len(slug) > 48 {
		slug = strings.Trim(slug[:48], "-")
	}
	return slug
}

// ValidBranchName reports why git would refuse a branch name, before a command
// carries the name to the repository.
func ValidBranchName(name string) error {
	switch {
	case name == "":
		return errors.New("a branch name is required")
	case strings.HasPrefix(name, "-"):
		return fmt.Errorf("the branch name %q starts with a dash", name)
	case name == "@":
		return fmt.Errorf("the branch name %q is reserved", name)
	case strings.Contains(name, ".."), strings.Contains(name, "@{"), strings.Contains(name, "//"):
		return fmt.Errorf("the branch name %q is not a valid branch name", name)
	case strings.HasPrefix(name, "/"), strings.HasSuffix(name, "/"), strings.HasSuffix(name, "."),
		strings.HasSuffix(name, ".lock"), strings.HasPrefix(name, "."), strings.Contains(name, "/."):
		return fmt.Errorf("the branch name %q is not a valid branch name", name)
	case strings.ContainsAny(name, " ~^:?*[\\"), strings.ContainsRune(name, 0x7f),
		strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 }):
		return fmt.Errorf("the branch name %q holds a character git refuses", name)
	}
	return nil
}

// lastURL reports the address a command printed, so the URL gh prints at the
// end of pr create is read rather than its progress lines.
func lastURL(out string) string {
	url := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
			url = line
		}
	}
	return url
}

// PRNumberFromURL reads the number of a pull request out of its address.
func PRNumberFromURL(url string) int {
	const marker = "/pull/"
	i := strings.LastIndex(url, marker)
	if i < 0 {
		return 0
	}
	number, err := strconv.Atoi(strings.Trim(url[i+len(marker):], "/"))
	if err != nil || number <= 0 {
		return 0
	}
	return number
}

// PRCheck is one check of a pull request: the name of the job and how it
// ended.
type PRCheck struct {
	Name string
	// Status is the state of the job: queued, in progress or completed.
	Status string
	// Conclusion is how a completed job ended.
	Conclusion string
	// State is the state of a commit status, the older kind of check, which
	// carries no conclusion.
	State string
}

// Result is the single word the panel puts next to a check.
func (c PRCheck) Result() string {
	state := strings.ToUpper(strings.TrimSpace(c.Conclusion))
	if state == "" {
		state = strings.ToUpper(strings.TrimSpace(c.State))
	}
	switch state {
	case "SUCCESS", "NEUTRAL", "SKIPPED", "PASSED":
		return "Passed"
	case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE":
		return "Failed"
	case "PENDING", "EXPECTED", "IN_PROGRESS", "QUEUED", "WAITING", "":
		return "Pending"
	}
	return strings.ToUpper(state[:1]) + strings.ToLower(state[1:])
}

// PRReview is one review of a pull request.
type PRReview struct {
	Author      string
	State       string
	Body        string
	SubmittedAt time.Time
}

// PRComment is one comment of a pull request.
type PRComment struct {
	Author    string
	Body      string
	CreatedAt time.Time
}

// PRFile is one changed file of a pull request.
type PRFile struct {
	Path      string
	Additions int
	Deletions int
}

// PRDetail is what the panel shows of one pull request.
type PRDetail struct {
	Number           int
	Title            string
	Body             string
	State            string
	URL              string
	Author           string
	HeadRefName      string
	BaseRefName      string
	HeadRefOID       string
	IsDraft          bool
	ReviewDecision   string
	Mergeable        string
	MergeStateStatus string
	Additions        int
	Deletions        int
	Checks           []PRCheck
	Reviews          []PRReview
	Comments         []PRComment
	Files            []PRFile
}

// Conflicting reports a pull request GitHub can not merge as it stands.
func (d PRDetail) Conflicting() bool {
	return strings.EqualFold(d.Mergeable, "CONFLICTING") || strings.EqualFold(d.MergeStateStatus, "DIRTY")
}

// prDetailFields are the gh JSON fields the detail view reads.
const prDetailFields = "number,title,body,state,url,headRefName,baseRefName,headRefOid,isDraft,reviewDecision,mergeable,mergeStateStatus,additions,deletions,author,statusCheckRollup,reviews,comments,files"

// ViewPullRequest reads one pull request in full: what it says, who wrote it,
// how its checks went, what was said about it and which files it changes.
func ViewPullRequest(ctx context.Context, sh Shell, root string, number int) (PRDetail, error) {
	if number <= 0 {
		return PRDetail{}, errors.New("workspace: a pull request number must be positive")
	}
	out, err := sh.do(ctx, root, "gh", "", "pr", "view", strconv.Itoa(number), "--json", prDetailFields)
	if err != nil {
		return PRDetail{}, ClassifyPRError(err)
	}
	var wire struct {
		Number           int    `json:"number"`
		Title            string `json:"title"`
		Body             string `json:"body"`
		State            string `json:"state"`
		URL              string `json:"url"`
		HeadRefName      string `json:"headRefName"`
		BaseRefName      string `json:"baseRefName"`
		HeadRefOID       string `json:"headRefOid"`
		IsDraft          bool   `json:"isDraft"`
		ReviewDecision   string `json:"reviewDecision"`
		Mergeable        string `json:"mergeable"`
		MergeStateStatus string `json:"mergeStateStatus"`
		Additions        int    `json:"additions"`
		Deletions        int    `json:"deletions"`
		Author           struct {
			Login string `json:"login"`
		} `json:"author"`
		StatusCheckRollup []struct {
			Name       string `json:"name"`
			Context    string `json:"context"`
			Status     string `json:"status"`
			State      string `json:"state"`
			Conclusion string `json:"conclusion"`
		} `json:"statusCheckRollup"`
		Reviews []struct {
			Author struct {
				Login string `json:"login"`
			} `json:"author"`
			State       string    `json:"state"`
			Body        string    `json:"body"`
			SubmittedAt time.Time `json:"submittedAt"`
		} `json:"reviews"`
		Comments []struct {
			Author struct {
				Login string `json:"login"`
			} `json:"author"`
			Body      string    `json:"body"`
			CreatedAt time.Time `json:"createdAt"`
		} `json:"comments"`
		Files []struct {
			Path      string `json:"path"`
			Additions int    `json:"additions"`
			Deletions int    `json:"deletions"`
		} `json:"files"`
	}
	if err := json.Unmarshal(out, &wire); err != nil {
		return PRDetail{}, fmt.Errorf("workspace: decode gh pr view: %w", err)
	}
	detail := PRDetail{
		Number: wire.Number, Title: wire.Title, Body: wire.Body, State: wire.State, URL: wire.URL,
		Author: wire.Author.Login, HeadRefName: wire.HeadRefName, BaseRefName: wire.BaseRefName,
		HeadRefOID: wire.HeadRefOID, IsDraft: wire.IsDraft, ReviewDecision: wire.ReviewDecision,
		Mergeable: wire.Mergeable, MergeStateStatus: wire.MergeStateStatus,
		Additions: wire.Additions, Deletions: wire.Deletions,
	}
	if detail.Number == 0 {
		detail.Number = number
	}
	for _, check := range wire.StatusCheckRollup {
		name := check.Name
		if name == "" {
			name = check.Context
		}
		detail.Checks = append(detail.Checks, PRCheck{Name: name, Status: check.Status, State: check.State, Conclusion: check.Conclusion})
	}
	for _, review := range wire.Reviews {
		detail.Reviews = append(detail.Reviews, PRReview{Author: review.Author.Login, State: review.State, Body: review.Body, SubmittedAt: review.SubmittedAt})
	}
	for _, comment := range wire.Comments {
		detail.Comments = append(detail.Comments, PRComment{Author: comment.Author.Login, Body: comment.Body, CreatedAt: comment.CreatedAt})
	}
	for _, file := range wire.Files {
		detail.Files = append(detail.Files, PRFile{Path: file.Path, Additions: file.Additions, Deletions: file.Deletions})
	}
	return detail, nil
}

// PRFileDiff is the change of one file of a pull request, as the two sides the
// diff viewer draws.
type PRFileDiff struct {
	Path    string
	Old     string
	New     string
	Added   int
	Deleted int
}

// PRDiff reads the changes of a pull request through gh and splits them into
// one entry per file.
func PRDiff(ctx context.Context, sh Shell, root string, number int) ([]PRFileDiff, error) {
	if number <= 0 {
		return nil, errors.New("workspace: a pull request number must be positive")
	}
	out, err := sh.do(ctx, root, "gh", "", "pr", "diff", strconv.Itoa(number))
	if err != nil {
		return nil, ClassifyPRError(err)
	}
	return ParsePRDiff(string(out)), nil
}

// ParsePRDiff splits the unified diff gh prints into the files it changes.
func ParsePRDiff(patch string) []PRFileDiff {
	var files []PRFileDiff
	var current *PRFileDiff
	var old, added []string
	flush := func() {
		if current == nil {
			return
		}
		current.Old = strings.Join(old, "\n")
		current.New = strings.Join(added, "\n")
		files = append(files, *current)
		current = nil
		old, added = old[:0], added[:0]
	}
	inHunk := false
	for _, line := range strings.Split(strings.TrimSuffix(patch, "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()
			current = &PRFileDiff{Path: diffPath(line)}
			inHunk = false
			continue
		case current == nil:
			continue
		case !inHunk && strings.HasPrefix(line, "+++ "):
			// The new side names the file, which a rename moves.
			path := strings.TrimPrefix(strings.TrimSpace(line[4:]), "b/")
			if path != "" && path != "/dev/null" {
				current.Path = path
			}
			continue
		case !inHunk && (strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "index ")):
			continue
		case strings.HasPrefix(line, "@@"):
			inHunk = true
			continue
		case strings.HasPrefix(line, "\\"):
			// "No newline at end of file" is a note about the line before it.
			continue
		}
		if !inHunk {
			continue
		}
		switch {
		case strings.HasPrefix(line, "+"):
			added = append(added, line[1:])
			current.Added++
		case strings.HasPrefix(line, "-"):
			old = append(old, line[1:])
			current.Deleted++
		default:
			text := strings.TrimPrefix(line, " ")
			old = append(old, text)
			added = append(added, text)
		}
	}
	flush()
	return files
}

// diffPath reads the path a "diff --git a/x b/x" line names.
func diffPath(line string) string {
	rest := strings.TrimPrefix(line, "diff --git ")
	if i := strings.LastIndex(rest, " b/"); i >= 0 {
		return strings.TrimSpace(rest[i+3:])
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return ""
	}
	return strings.TrimPrefix(fields[len(fields)-1], "b/")
}

// PRReviewAction names what a review sends.
type PRReviewAction string

// The reviews the panel sends.
const (
	ReviewComment        PRReviewAction = "comment"
	ReviewApprove        PRReviewAction = "approve"
	ReviewRequestChanges PRReviewAction = "request-changes"
)

// ReviewPullRequest sends a comment, an approval or a request for changes to
// one pull request. A comment needs words, and so does a request for changes;
// an approval may go without.
func ReviewPullRequest(ctx context.Context, sh Shell, root string, number int, action PRReviewAction, body string) error {
	if number <= 0 {
		return errors.New("workspace: a pull request number must be positive")
	}
	text := strings.TrimSpace(body)
	args := []string{"pr", "review", strconv.Itoa(number)}
	switch action {
	case ReviewComment:
		if text == "" {
			return errors.New("a comment needs some words in it")
		}
		// A plain comment is not a review: it asks for no verdict the user did
		// not give.
		args = []string{"pr", "comment", strconv.Itoa(number), "--body-file=-"}
	case ReviewApprove:
		args = append(args, "--approve")
		if text != "" {
			args = append(args, "--body-file=-")
		}
	case ReviewRequestChanges:
		if text == "" {
			return errors.New("requesting changes needs a comment that says what to change")
		}
		args = append(args, "--request-changes", "--body-file=-")
	default:
		return fmt.Errorf("workspace: unknown review action %q", action)
	}
	if _, err := sh.do(ctx, root, "gh", text, args...); err != nil {
		return ClassifyPRError(err)
	}
	return nil
}

// PRMergeMethod is how a pull request is merged.
type PRMergeMethod string

// The ways a pull request can be merged.
const (
	MergeCommit PRMergeMethod = "merge"
	MergeSquash PRMergeMethod = "squash"
	MergeRebase PRMergeMethod = "rebase"
)

// PRMergeMethods is what a repository allows.
type PRMergeMethods struct {
	Merge  bool `json:"mergeCommitAllowed"`
	Squash bool `json:"squashMergeAllowed"`
	Rebase bool `json:"rebaseMergeAllowed"`
}

// Allowed lists the merge methods the repository allows, in a stable order.
func (m PRMergeMethods) Allowed() []PRMergeMethod {
	var out []PRMergeMethod
	if m.Squash {
		out = append(out, MergeSquash)
	}
	if m.Merge {
		out = append(out, MergeCommit)
	}
	if m.Rebase {
		out = append(out, MergeRebase)
	}
	return out
}

// Allows reports whether the repository allows one merge method.
func (m PRMergeMethods) Allows(method PRMergeMethod) bool {
	for _, allowed := range m.Allowed() {
		if allowed == method {
			return true
		}
	}
	return false
}

// ReadMergeMethods asks GitHub which merge methods the repository allows, so
// the panel only offers the ones that will work.
func ReadMergeMethods(ctx context.Context, sh Shell, root string) (PRMergeMethods, error) {
	out, err := sh.do(ctx, root, "gh", "", "repo", "view", "--json", "mergeCommitAllowed,squashMergeAllowed,rebaseMergeAllowed")
	if err != nil {
		return PRMergeMethods{}, ClassifyPRError(err)
	}
	var methods PRMergeMethods
	if err := json.Unmarshal(out, &methods); err != nil {
		return PRMergeMethods{}, fmt.Errorf("workspace: decode gh repo view: %w", err)
	}
	return methods, nil
}

// PRMergeTitle names one merge method the way the panel shows it.
func PRMergeTitle(method PRMergeMethod) string {
	switch method {
	case MergeSquash:
		return "Squash and merge"
	case MergeCommit:
		return "Merge commit"
	case MergeRebase:
		return "Rebase and merge"
	}
	return string(method)
}

// ValidCommitSHA reports whether text names a commit the way the merge guard
// needs it.
func ValidCommitSHA(text string) error {
	sha := strings.TrimSpace(text)
	if len(sha) < 7 || len(sha) > 40 {
		return fmt.Errorf("the head commit %q is not a commit id", text)
	}
	for _, r := range sha {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return fmt.Errorf("the head commit %q is not a commit id", text)
		}
	}
	return nil
}

// MergePullRequest merges one pull request with a merge method the repository
// allows, and only while its head is still the commit the panel showed: a push
// that landed meanwhile is never merged unseen.
func MergePullRequest(ctx context.Context, sh Shell, root string, number int, method PRMergeMethod, headSHA string) error {
	if number <= 0 {
		return errors.New("workspace: a pull request number must be positive")
	}
	if err := ValidCommitSHA(headSHA); err != nil {
		return fmt.Errorf("%w; reload the pull request before merging", err)
	}
	switch method {
	case MergeCommit, MergeSquash, MergeRebase:
	default:
		return fmt.Errorf("workspace: unknown merge method %q", method)
	}
	args := []string{
		"pr", "merge", strconv.Itoa(number),
		"--" + string(method),
		"--match-head-commit=" + strings.TrimSpace(headSHA),
	}
	if _, err := sh.do(ctx, root, "gh", "", args...); err != nil {
		return ClassifyPRError(err)
	}
	return nil
}
