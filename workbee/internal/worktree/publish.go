package worktree

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const (
	// defaultRemote is the git remote PublishPR pushes to when none is given.
	defaultRemote = "origin"
)

// Publish actions reported in PublishResult.Action.
const (
	// ActionCreated reports that a new pull request was opened.
	ActionCreated = "created"
	// ActionUpdated reports that an existing ready pull request was refreshed.
	ActionUpdated = "updated"
	// ActionMarkedReady reports that an existing draft pull request was turned
	// into a ready pull request and refreshed.
	ActionMarkedReady = "marked_ready"
)

// PRSpec is the pull request content handed to a PRClient.
type PRSpec struct {
	// Branch is the head branch of the pull request.
	Branch string
	// BaseBranch is the branch the pull request targets.
	BaseBranch string
	// Title is the pull request title.
	Title string
	// Body is the pull request description.
	Body string
	// Draft requests a draft pull request.
	Draft bool
}

// PR is a pull request as reported by a PRClient.
type PR struct {
	ID         string
	Number     int
	URL        string
	Branch     string
	BaseBranch string
	Title      string
	Body       string
	Draft      bool
	State      string
}

// PRClient is the pull request transport used by PublishPR. The interface
// intentionally offers no merge or approve capability: publishing a pull
// request never merges it, and that restriction is part of the contract.
type PRClient interface {
	// FindPRByBranch returns the open pull request for branch, or nil when
	// there is none.
	FindPRByBranch(ctx context.Context, branch string) (*PR, error)
	// CreatePR opens a new pull request.
	CreatePR(ctx context.Context, spec PRSpec) (*PR, error)
	// MarkReady turns a draft pull request into a ready one.
	MarkReady(ctx context.Context, prID string) (*PR, error)
	// UpdatePR refreshes the title, body and draft flag of a pull request.
	UpdatePR(ctx context.Context, prID string, spec PRSpec) (*PR, error)
}

// PreflightClient is the optional capability of a PRClient that verifies its
// transport (the gh CLI, the login and the remote host) before the publish
// mutates the repository. PublishPR calls it at most once per publish.
type PreflightClient interface {
	// Preflight reports whether the pull request transport can work.
	Preflight(ctx context.Context) error
}

// AllowedFile waives the new file guardrails of one path with a reason.
type AllowedFile struct {
	// Path is the repository relative path to allow.
	Path string `json:"path"`
	// Reason explains why the file must be committed.
	Reason string `json:"reason"`
}

// PublishRequest describes one guarded commit, push and pull request update.
type PublishRequest struct {
	// RepoRoot is the repository that owns the worktree. It is optional when
	// WorktreePath is set.
	RepoRoot string
	// WorktreePath is the directory whose changes are published. It defaults to
	// RepoRoot.
	WorktreePath string
	// Remote is the git remote to push to. It defaults to origin.
	Remote string
	// BaseBranch is the branch the pull request targets. It defaults to the
	// remote default branch and never receives the push.
	BaseBranch string
	// HeadBranch is the branch that is pushed and proposed. It must never be a
	// protected branch.
	HeadBranch string
	// ScopePaths lists the glob patterns every changed file must match.
	ScopePaths []string
	// CommitMessage is the commit message of the published change.
	CommitMessage string
	// PRTitle and PRBody describe the pull request.
	PRTitle string
	PRBody  string
	// Draft requests a draft pull request. An existing draft pull request is
	// refreshed and stays a draft; only Draft being false turns a draft into a
	// ready pull request.
	Draft bool
	// Preview runs every guardrail and reports the files and violations
	// without staging, committing, pushing or opening a pull request.
	Preview bool
	// AllowFiles waives the new file artifact, size and binary checks for the
	// listed paths. Sensitive files, forbidden directories and paths outside
	// the scope can never be allowed.
	AllowFiles []AllowedFile
	// MaxNewFileBytes overrides the default 1 MiB new file size limit.
	MaxNewFileBytes int64
	// MaxNewFiles overrides the default limit of 300 new files per change.
	MaxNewFiles int
	// AuthorName and AuthorEmail override the commit identity.
	AuthorName  string
	AuthorEmail string
	// Files lists extra changed paths. The worktree status is always scanned.
	// Each path must be relative to the repository root; absolute paths and
	// paths that climb out with ".." are rejected.
	Files []string
	// Client performs the pull request calls.
	Client PRClient
	// Approve, when set, decides about the exact content of the publish after
	// every guardrail passed and before anything is staged, committed or
	// pushed. The publish then carries the approved tree or fails. A preview
	// never asks for it and returns the candidate instead.
	Approve ApproveFunc
	// Git overrides the git CLI runner. Nil means CLIGit.
	Git GitRunner
}

// PublishResult reports what PublishPR changed.
type PublishResult struct {
	// Branch is the pushed head branch.
	Branch string
	// BaseBranch is the pull request base branch.
	BaseBranch string
	// Remote is the remote the branch was pushed to.
	Remote string
	// CommitSHA is the commit that carries the published change.
	CommitSHA string
	// Pushed reports whether the branch reached the remote.
	Pushed bool
	// StagedFiles lists the files that were committed.
	StagedFiles []string
	// PR is the pull request that was created or updated.
	PR *PR
	// Action is one of the Action constants.
	Action string
	// Preview reports whether this result came from a preview request.
	Preview bool
	// Ready reports whether a preview found no violations.
	Ready bool
	// Files lists the files the publish would include or did include.
	Files []PublishFile
	// Violations lists every guardrail violation found in a preview.
	Violations []GuardViolation
	// AllowedFiles lists the allowFiles entries that were applied.
	AllowedFiles []AllowedFile
	// Candidate is what Approve would decide about. Only a preview with an
	// Approve hook and no guardrail violation sets it.
	Candidate *PublishCandidate
}

// normalized applies the documented defaults to a publish request.
func (req PublishRequest) normalized() PublishRequest {
	if strings.TrimSpace(req.Remote) == "" {
		req.Remote = defaultRemote
	}
	req.Remote = strings.TrimSpace(req.Remote)
	req.BaseBranch = strings.TrimSpace(req.BaseBranch)
	req.HeadBranch = strings.TrimSpace(req.HeadBranch)
	return req
}

// resolved fills the head branch from the checkout when it is empty and the
// base branch from the remote default branch when it is empty. A base branch
// that cannot be resolved is an error, never a silent fallback to main.
func (req PublishRequest) resolved(ctx context.Context, probe *repoProbe) (PublishRequest, error) {
	req = req.normalized()
	if req.HeadBranch == "" {
		branch, err := CurrentBranch(ctx, probe.git, probe.dir)
		if err != nil {
			return req, err
		}
		req.HeadBranch = branch
	}
	base, err := probe.resolveBaseBranch(req.BaseBranch)
	if err != nil {
		return req, err
	}
	req.BaseBranch = base
	return req, nil
}

// workDir returns the directory whose changes are published.
func (req PublishRequest) workDir() string {
	if dir := strings.TrimSpace(req.WorktreePath); dir != "" {
		return dir
	}
	return strings.TrimSpace(req.RepoRoot)
}

// changedFiles returns every path that differs from HEAD, including staged,
// unstaged and untracked entries, plus any path the caller listed explicitly.
func (req PublishRequest) changedFiles(ctx context.Context) ([]string, error) {
	dir := req.workDir()
	if dir == "" {
		return nil, errors.New("publish request requires WorktreePath or RepoRoot")
	}
	paths, err := gitChangedFiles(ctx, gitOrCLI(req.Git), dir)
	if err != nil {
		return nil, err
	}
	return mergePaths(paths, cleanRequestedPaths(req.Files)), nil
}

// PublishPR guards, commits, pushes and publishes one change. Every guardrail
// runs before the first git mutation, so a rejected request never commits and
// never pushes. PublishPR never merges a pull request.
func PublishPR(ctx context.Context, req PublishRequest) (*PublishResult, error) {
	req = req.normalized()
	git := gitOrCLI(req.Git)
	dir := req.workDir()
	if dir == "" {
		return nil, errors.New("worktree: publish request requires WorktreePath or RepoRoot")
	}
	probe := newRepoProbe(ctx, git, dir, req.Remote)
	resolved, err := req.resolved(ctx, probe)
	if err != nil {
		return nil, err
	}
	req = resolved
	if req.Preview {
		return previewPublish(ctx, req, probe)
	}
	report := evaluateRequest(ctx, req, true, probe)
	if len(report.Violations) > 0 {
		return nil, &GuardError{Violations: report.Violations}
	}
	if req.Client == nil {
		return nil, errors.New("worktree: publish requires a pull request client")
	}
	if err := verifyCheckout(ctx, git, dir, req); err != nil {
		return nil, err
	}
	// The evaluation already ran these lookups; reuse them instead of
	// forking git again for the same request. The candidate is the only
	// worktree change set, so a net zero worktree state never reaches this
	// point as a change and never creates an empty commit.
	candidate := report.Working
	ahead := report.Ahead
	// The commit identity is resolved before the preflight and before the
	// first repository mutation, so a missing identity never leaves a
	// preflight, a commit or a push behind.
	var identityArgs []string
	if len(candidate) > 0 {
		identityArgs, err = commitIdentityArgs(ctx, git, dir, req)
		if err != nil {
			return nil, err
		}
	}
	// Preflight runs before the first repository mutation so a broken gh CLI,
	// a missing login or a non GitHub remote never leaves a commit or a push
	// behind.
	if err := preflightClient(ctx, req.Client); err != nil {
		return nil, err
	}
	approved, err := approveCandidate(ctx, git, probe, req, report)
	if err != nil {
		return nil, err
	}
	staged := changePaths(candidate)
	commitSHA := ""
	if len(candidate) > 0 {
		commitSHA, err = commitCandidate(ctx, git, dir, report.Stage, candidate, identityArgs, req.CommitMessage, approved)
		if err != nil {
			return nil, err
		}
	} else if len(ahead) > 0 {
		// The candidate is empty, but the branch already carries commits the
		// base branch does not have, so they are pushed without another commit.
		if commitSHA, err = headCommit(ctx, git, dir); err != nil {
			return nil, err
		}
	}
	result := &PublishResult{
		Branch:       req.HeadBranch,
		BaseBranch:   req.BaseBranch,
		Remote:       req.Remote,
		CommitSHA:    commitSHA,
		StagedFiles:  staged,
		Files:        describeChanges(probe.dir, report.Changes),
		AllowedFiles: report.Allowed,
	}
	if err := requirePushedCommit(ctx, git, dir, req.HeadBranch, commitSHA, approved); err != nil {
		return result, err
	}
	if _, err := git.Run(ctx, dir, "push", "--set-upstream", req.Remote, req.HeadBranch); err != nil {
		return result, fmt.Errorf("worktree: push %s to %s: %w", req.HeadBranch, req.Remote, err)
	}
	result.Pushed = true
	pr, action, err := upsertPullRequest(ctx, req.Client, req)
	if err != nil {
		return result, err
	}
	result.PR = pr
	result.Action = action
	result.Ready = true
	return result, nil
}

// previewPublish runs the publish guardrails without mutating the repository.
// It still reports files and violations when the request is not publishable.
func previewPublish(ctx context.Context, req PublishRequest, probe *repoProbe) (*PublishResult, error) {
	report := evaluateRequest(ctx, req, true, probe)
	violations := append([]GuardViolation(nil), report.Violations...)
	// A commit is only created when the candidate is not empty, so the preview
	// checks the identity exactly when the publish would need it and reports
	// the same message the publish fails with.
	if len(report.Working) > 0 {
		if _, err := commitIdentityArgs(ctx, probe.git, probe.dir, req); err != nil {
			violations = append(violations, GuardViolation{Code: CodeCommitIdentity, Message: err.Error()})
		}
	}
	if req.Client != nil {
		if err := preflightClient(ctx, req.Client); err != nil {
			violations = append(violations, GuardViolation{Code: CodePullRequestClient, Message: err.Error()})
		}
	}
	if err := verifyCheckout(ctx, probe.git, probe.dir, req); err != nil {
		violations = append(violations, GuardViolation{Code: CodeGitFailure, Message: err.Error()})
	}
	// What an approval would look at can only be told for a change the guardrails
	// let through.
	var preview *PublishCandidate
	if req.Approve != nil && len(report.Violations) == 0 {
		var err error
		if preview, err = describeCandidate(ctx, probe.git, probe, req, report); err != nil {
			return nil, err
		}
	}
	return &PublishResult{
		Candidate:    preview,
		Branch:       req.HeadBranch,
		BaseBranch:   req.BaseBranch,
		Remote:       req.Remote,
		Preview:      true,
		Ready:        len(violations) == 0,
		Files:        describeChanges(probe.dir, report.Changes),
		Violations:   violations,
		AllowedFiles: report.Allowed,
	}, nil
}

// verifyCheckout confirms that the publish happens on the declared branch, that
// the branch is configured, and that the remote exists, before anything is
// committed.
func verifyCheckout(ctx context.Context, git GitRunner, dir string, req PublishRequest) error {
	res, err := git.Run(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return fmt.Errorf("worktree: inspect %s: %w", dir, err)
	}
	current := strings.TrimSpace(res.Stdout)
	if current != req.HeadBranch {
		return fmt.Errorf("worktree: %s is on branch %q, not %q", dir, current, req.HeadBranch)
	}
	if _, err := git.Run(ctx, dir, "remote", "get-url", req.Remote); err != nil {
		return fmt.Errorf("worktree: remote %q is not configured: %w", req.Remote, err)
	}
	return nil
}

// stageChanges stages the approved paths that still have unstaged worktree
// changes and reports what was staged. Fully staged entries (a clean "D ",
// "A " or "M ") are not passed to git add again, because a staged deletion no
// longer has an on-disk path for git add to match. Literal pathspecs keep
// names such as "[ab].txt" or "*.txt" from being read as globs that would
// stage files nobody checked, and the staged list is verified to be a subset
// of the approved paths before any commit.
func stageChanges(ctx context.Context, git GitRunner, dir string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, errors.New("worktree: no changes to stage for commit")
	}
	approved := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		approved[path] = struct{}{}
	}
	statusRes, err := git.Run(ctx, dir, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return nil, fmt.Errorf("worktree: inspect changes before staging: %w", err)
	}
	working, err := parsePorcelainChanges(statusRes.Stdout)
	if err != nil {
		return nil, err
	}
	pending := make([]string, 0, len(paths))
	queued := make(map[string]struct{}, len(paths))
	for _, change := range working {
		if _, ok := approved[change.Path]; !ok {
			continue
		}
		if !hasUnstagedWorktreeChange(change.Status) {
			continue
		}
		if _, done := queued[change.Path]; done {
			continue
		}
		queued[change.Path] = struct{}{}
		pending = append(pending, change.Path)
	}
	if len(pending) > 0 {
		args := append([]string{"--literal-pathspecs", "add", "--"}, pending...)
		if _, err := git.Run(ctx, dir, args...); err != nil {
			return nil, fmt.Errorf("worktree: stage changes: %w", err)
		}
	}
	// --no-renames keeps a staged rename from hiding the removal of the old
	// path, so the staged list can be compared with the approved paths.
	res, err := git.Run(ctx, dir, "diff", "--cached", "--no-renames", "--name-only", "-z")
	if err != nil {
		return nil, fmt.Errorf("worktree: inspect staged changes: %w", err)
	}
	staged := parseZList(res.Stdout)
	if len(staged) == 0 {
		return nil, errors.New("worktree: no changes staged for commit")
	}
	var unexpected []string
	for _, path := range staged {
		if _, ok := approved[path]; !ok {
			unexpected = append(unexpected, path)
		}
	}
	if len(unexpected) > 0 {
		// Restore the index to HEAD so nothing unapproved stays staged, then
		// fail closed.
		resetArgs := append([]string{"--literal-pathspecs", "reset", "-q", "HEAD", "--"}, staged...)
		if _, resetErr := git.Run(ctx, dir, resetArgs...); resetErr != nil {
			return nil, fmt.Errorf("worktree: staged paths %q were not approved for this commit and could not be unstaged: %w", unexpected, resetErr)
		}
		return nil, fmt.Errorf("worktree: staged paths %q were not approved for this commit and the index was restored", unexpected)
	}
	return staged, nil
}

// hasUnstagedWorktreeChange reports whether a porcelain XY status still has a
// worktree change to stage, including the "??" untracked status. A blank
// worktree column means the entry is already fully staged.
func hasUnstagedWorktreeChange(status string) bool {
	if len(status) != 2 {
		return false
	}
	return status[1] != ' '
}

// preflightClient asks a client that supports preflight to verify its
// transport before the publish touches the repository.
func preflightClient(ctx context.Context, client PRClient) error {
	checker, ok := client.(PreflightClient)
	if !ok {
		return nil
	}
	if err := checker.Preflight(ctx); err != nil {
		return fmt.Errorf("worktree: pull request preflight failed: %w", err)
	}
	return nil
}

// commitIdentityArgs resolves the commit identity and renders the git -c flags
// that carry it.
func commitIdentityArgs(ctx context.Context, git GitRunner, dir string, req PublishRequest) ([]string, error) {
	name := strings.TrimSpace(req.AuthorName)
	email := strings.TrimSpace(req.AuthorEmail)
	if name == "" {
		name = gitConfigValue(ctx, git, dir, "user.name")
	}
	if email == "" {
		email = gitConfigValue(ctx, git, dir, "user.email")
	}
	if name == "" || email == "" {
		return nil, errors.New("worktree: the commit identity is missing because git user.name and user.email are not configured; ask the user to set them with git config --global user.name \"Your Name\" and git config --global user.email \"you@example.com\", then retry")
	}
	if strings.ContainsAny(name, "\n\r") || strings.ContainsAny(email, "\n\r") {
		return nil, errors.New("worktree: commit identity must be a single line")
	}
	return []string{"-c", "user.name=" + name, "-c", "user.email=" + email}, nil
}

// gitConfigValue reads one git configuration value, returning an empty string
// when it is not set.
func gitConfigValue(ctx context.Context, git GitRunner, dir, key string) string {
	res, err := git.Run(ctx, dir, "config", "--get", key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(res.Stdout)
}

// headCommit reports the commit HEAD points at.
func headCommit(ctx context.Context, git GitRunner, dir string) (string, error) {
	res, err := git.Run(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("worktree: read HEAD: %w", err)
	}
	commit := strings.TrimSpace(res.Stdout)
	if commit == "" {
		return "", errors.New("worktree: read HEAD: empty commit id")
	}
	return commit, nil
}

// upsertPullRequest creates a pull request or refreshes the existing one. An
// existing draft pull request becomes ready only when req.Draft is false, so a
// draft request keeps its draft state instead of silently publishing it.
func upsertPullRequest(ctx context.Context, client PRClient, req PublishRequest) (*PR, string, error) {
	spec := PRSpec{
		Branch:     req.HeadBranch,
		BaseBranch: req.BaseBranch,
		Title:      req.PRTitle,
		Body:       req.PRBody,
		Draft:      req.Draft,
	}
	existing, err := client.FindPRByBranch(ctx, req.HeadBranch)
	if err != nil {
		return nil, "", fmt.Errorf("worktree: look up pull request for %s: %w", req.HeadBranch, err)
	}
	if existing == nil {
		created, createErr := client.CreatePR(ctx, spec)
		if createErr != nil {
			return nil, "", fmt.Errorf("worktree: create pull request for %s: %w", req.HeadBranch, createErr)
		}
		return created, ActionCreated, nil
	}
	if existing.Draft && !req.Draft {
		ready, markErr := client.MarkReady(ctx, existing.ID)
		if markErr != nil {
			return nil, "", fmt.Errorf("worktree: mark pull request %s ready: %w", existing.ID, markErr)
		}
		spec.Draft = false
		updated, updateErr := client.UpdatePR(ctx, existing.ID, spec)
		if updateErr != nil {
			return nil, "", fmt.Errorf("worktree: update pull request %s: %w", existing.ID, updateErr)
		}
		return firstPR(updated, ready, existing), ActionMarkedReady, nil
	}
	updated, updateErr := client.UpdatePR(ctx, existing.ID, spec)
	if updateErr != nil {
		return nil, "", fmt.Errorf("worktree: update pull request %s: %w", existing.ID, updateErr)
	}
	return firstPR(updated, existing), ActionUpdated, nil
}

// firstPR returns the first non-nil pull request of the candidates.
func firstPR(candidates ...*PR) *PR {
	for _, candidate := range candidates {
		if candidate != nil {
			return candidate
		}
	}
	return nil
}

// gitChangedFiles lists every path that differs from HEAD in dir. Rename
// detection is disabled so a rename reports the deleted old path and the new
// destination as separate entries, matching the guarded change listing.
func gitChangedFiles(ctx context.Context, git GitRunner, dir string) ([]string, error) {
	res, err := git.Run(ctx, dir, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return nil, fmt.Errorf("worktree: inspect changes in %s: %w", dir, err)
	}
	return parsePorcelainZ(res.Stdout)
}

// parsePorcelainZ decodes git status --porcelain=v1 -z output produced with
// --no-renames. A rename or copy status is an error instead of an unwrapped
// record because it would hide one side of the rename.
func parsePorcelainZ(output string) ([]string, error) {
	records := strings.Split(output, "\x00")
	paths := make([]string, 0, len(records))
	for _, record := range records {
		if len(record) < 4 {
			continue
		}
		status := record[:2]
		if strings.ContainsAny(status, "RC") {
			return nil, fmt.Errorf("worktree: unexpected rename or copy status %q for %q; git status must run with --no-renames", status, record[3:])
		}
		paths = append(paths, record[3:])
	}
	return paths, nil
}

// parseZList decodes NUL separated path output.
func parseZList(output string) []string {
	records := strings.Split(output, "\x00")
	paths := make([]string, 0, len(records))
	for _, record := range records {
		if record == "" {
			continue
		}
		paths = append(paths, record)
	}
	return paths
}
