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
	// defaultBaseBranch is the pull request base branch when none is given.
	defaultBaseBranch = "main"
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
	// BaseBranch is the branch the pull request targets. It defaults to main and
	// never receives the push.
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
	// Draft requests a draft pull request when a new one is created.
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
	Files []string
	// Client performs the pull request calls.
	Client PRClient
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
// base branch from the remote default branch when it is empty.
func (req PublishRequest) resolved(ctx context.Context, git GitRunner, dir string) (PublishRequest, error) {
	req = req.normalized()
	if req.HeadBranch == "" {
		branch, err := CurrentBranch(ctx, git, dir)
		if err != nil {
			return req, err
		}
		req.HeadBranch = branch
	}
	req.BaseBranch = ResolveBaseBranch(ctx, git, dir, req.Remote, req.BaseBranch)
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
	return mergePaths(paths, normalizePaths(req.Files)), nil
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
	resolved, err := req.resolved(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	req = resolved
	if req.Preview {
		return previewPublish(ctx, req, git, dir)
	}
	report := evaluatePublishRequest(ctx, req)
	if len(report.Violations) > 0 {
		return nil, &GuardError{Violations: report.Violations}
	}
	if req.Client == nil {
		return nil, errors.New("worktree: publish requires a pull request client")
	}
	if err := verifyCheckout(ctx, git, dir, req); err != nil {
		return nil, err
	}
	working, err := worktreeChanges(ctx, git, dir)
	if err != nil {
		return nil, err
	}
	ahead, err := aheadChanges(ctx, git, dir, req.Remote, req.BaseBranch)
	if err != nil {
		return nil, err
	}
	var staged []string
	commitSHA := ""
	if len(working) > 0 {
		stagePaths := mergePaths(changePaths(working), normalizePaths(req.Files))
		staged, err = stageChanges(ctx, git, dir, stagePaths)
		if err != nil {
			return nil, err
		}
		identityArgs, err := commitIdentityArgs(ctx, git, dir, req)
		if err != nil {
			return nil, err
		}
		commitArgs := append(identityArgs, "commit", "--no-verify", "-m", req.CommitMessage)
		if _, err := git.Run(ctx, dir, commitArgs...); err != nil {
			return nil, fmt.Errorf("worktree: commit changes: %w", err)
		}
		if commitSHA, err = headCommit(ctx, git, dir); err != nil {
			return nil, err
		}
	} else if len(ahead) == 0 && len(req.Files) > 0 {
		// The caller explicitly listed paths that the status scan does not
		// report, so they still need to be staged and committed.
		staged, err = stageChanges(ctx, git, dir, normalizePaths(req.Files))
		if err != nil {
			return nil, err
		}
		identityArgs, err := commitIdentityArgs(ctx, git, dir, req)
		if err != nil {
			return nil, err
		}
		commitArgs := append(identityArgs, "commit", "--no-verify", "-m", req.CommitMessage)
		if _, err := git.Run(ctx, dir, commitArgs...); err != nil {
			return nil, fmt.Errorf("worktree: commit changes: %w", err)
		}
		if commitSHA, err = headCommit(ctx, git, dir); err != nil {
			return nil, err
		}
	} else {
		// A previous attempt already committed and may even have pushed the
		// branch. Continue from HEAD without creating another commit.
		if commitSHA, err = headCommit(ctx, git, dir); err != nil {
			return nil, err
		}
		staged = changePaths(report.Changes)
	}
	result := &PublishResult{
		Branch:       req.HeadBranch,
		BaseBranch:   req.BaseBranch,
		Remote:       req.Remote,
		CommitSHA:    commitSHA,
		StagedFiles:  staged,
		Files:        describeChanges(dir, report.Changes),
		AllowedFiles: report.Allowed,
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
func previewPublish(ctx context.Context, req PublishRequest, git GitRunner, dir string) (*PublishResult, error) {
	report := evaluatePublishRequest(ctx, req)
	violations := append([]GuardViolation(nil), report.Violations...)
	if err := verifyCheckout(ctx, git, dir, req); err != nil {
		violations = append(violations, GuardViolation{Code: CodeGitFailure, Message: err.Error()})
	}
	return &PublishResult{
		Branch:       req.HeadBranch,
		BaseBranch:   req.BaseBranch,
		Remote:       req.Remote,
		Preview:      true,
		Ready:        len(violations) == 0,
		Files:        describeChanges(dir, report.Changes),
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

// stageChanges stages exactly the approved paths and reports what was staged.
func stageChanges(ctx context.Context, git GitRunner, dir string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, errors.New("worktree: no changes to stage for commit")
	}
	args := append([]string{"add", "--"}, paths...)
	if _, err := git.Run(ctx, dir, args...); err != nil {
		return nil, fmt.Errorf("worktree: stage changes: %w", err)
	}
	res, err := git.Run(ctx, dir, "diff", "--cached", "--name-only", "-z")
	if err != nil {
		return nil, fmt.Errorf("worktree: inspect staged changes: %w", err)
	}
	staged := parseZList(res.Stdout)
	if len(staged) == 0 {
		return nil, errors.New("worktree: no changes staged for commit")
	}
	return staged, nil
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
		return nil, errors.New("worktree: commit identity is required (configure user.name and user.email, or set AuthorName and AuthorEmail)")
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

// upsertPullRequest creates a pull request, or turns an existing draft into a
// ready pull request and refreshes its content.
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
	if existing.Draft {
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

// gitChangedFiles lists every path that differs from HEAD in dir.
func gitChangedFiles(ctx context.Context, git GitRunner, dir string) ([]string, error) {
	res, err := git.Run(ctx, dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, fmt.Errorf("worktree: inspect changes in %s: %w", dir, err)
	}
	return parsePorcelainZ(res.Stdout), nil
}

// parsePorcelainZ decodes git status --porcelain=v1 -z output.
func parsePorcelainZ(output string) []string {
	records := strings.Split(output, "\x00")
	paths := make([]string, 0, len(records))
	for index := 0; index < len(records); index++ {
		record := records[index]
		if len(record) < 4 {
			continue
		}
		status := record[:2]
		paths = append(paths, record[3:])
		if strings.ContainsAny(status, "RC") {
			// Renames and copies record the original path next; check both
			// paths so moving a file into scope cannot bypass guardrails.
			if index+1 < len(records) {
				index++
				if records[index] != "" {
					paths = append(paths, records[index])
				}
			}
		}
	}
	return paths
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
