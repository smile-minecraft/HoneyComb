package worktree

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
)

// Sentinel errors returned by the gh CLI pull request client. Their messages
// are written so a worker can understand and fix the environment problem.
var (
	ErrGhNotInstalled  = errors.New("the GitHub CLI (gh) is not installed or not on PATH; install it from https://cli.github.com and run gh auth login")
	ErrGhNotLoggedIn   = errors.New("the GitHub CLI (gh) is not logged in; run gh auth login")
	ErrNoRemote        = errors.New("no git remote is configured")
	ErrNotGitHubRemote = errors.New("the git remote is not a GitHub repository")
)

// GhResult captures the outcome of one gh CLI invocation.
type GhResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// GhRunner executes gh commands inside a working directory with optional
// standard input. Tests inject a fake implementation; production uses CLIGh.
type GhRunner interface {
	Run(ctx context.Context, dir, stdin string, args ...string) (GhResult, error)
}

// GhCommandError reports a gh invocation that exited non-zero or could not
// start. The captured output stays available for diagnostics.
type GhCommandError struct {
	Dir    string
	Args   []string
	Result GhResult
	cause  error
}

// Error implements error.
func (e *GhCommandError) Error() string {
	command := "gh " + strings.Join(e.Args, " ")
	if e.cause != nil {
		return fmt.Sprintf("%s (in %s): %s", redactSecrets(command), e.Dir, redactSecrets(e.cause.Error()))
	}
	detail := strings.TrimSpace(e.Result.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(e.Result.Stdout)
	}
	if detail == "" {
		detail = "exit status " + strconv.Itoa(e.Result.ExitCode)
	}
	return fmt.Sprintf("%s (in %s): exit %d: %s", redactSecrets(command), e.Dir, e.Result.ExitCode, redactSecrets(detail))
}

// Unwrap exposes the underlying execution error, if any.
func (e *GhCommandError) Unwrap() error { return e.cause }

// CLIGh runs the gh binary found on PATH. Arguments are always passed through
// argv and pull request bodies travel over standard input, never a shell.
type CLIGh struct {
	// Env holds extra KEY=VALUE pairs layered over the process environment.
	Env []string
	// Timeout bounds one gh invocation. Zero uses defaultGhTimeout.
	Timeout time.Duration
}

// defaultGhTimeout bounds every gh CLI invocation.
const defaultGhTimeout = 2 * time.Minute

// Run implements GhRunner.
func (g CLIGh) Run(ctx context.Context, dir, stdin string, args ...string) (GhResult, error) {
	timeout := g.Timeout
	if timeout <= 0 {
		timeout = defaultGhTimeout
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	cmd.Env = childenv.Strip(append(append(os.Environ(), "GH_PROMPT_DISABLED=1"), g.Env...))
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	result := GhResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if runErr != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.ExitCode = -1
			return result, &GhCommandError{Dir: dir, Args: args, Result: result, cause: fmt.Errorf("timed out after %s", timeout)}
		}
		if errors.Is(runErr, exec.ErrNotFound) || errors.Is(runErr, os.ErrNotExist) {
			return result, ErrGhNotInstalled
		}
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			result.ExitCode = exitErr.ExitCode()
			return result, &GhCommandError{Dir: dir, Args: args, Result: result}
		}
		result.ExitCode = -1
		return result, &GhCommandError{Dir: dir, Args: args, Result: result, cause: runErr}
	}
	return result, nil
}

// GhCLIClient implements PRClient with the gh CLI. It never offers merge or
// approve operations.
type GhCLIClient struct {
	// Dir is the repository worktree the gh commands run in.
	Dir string
	// Remote is the git remote that must point at GitHub. It defaults to origin.
	Remote string
	// Git inspects the configured remote. Nil uses CLIGit.
	Git GitRunner
	// Runner executes gh. Nil uses CLIGh.
	Runner GhRunner
}

// FindPRByBranch returns the open pull request for branch, or nil when there
// is none.
func (c GhCLIClient) FindPRByBranch(ctx context.Context, branch string) (*PR, error) {
	stdout, err := c.run(ctx, "", "pr", "list",
		"--head="+branch,
		"--state=open",
		"--limit=1",
		"--json=number,url,headRefName,baseRefName,title,body,isDraft,state")
	if err != nil {
		return nil, err
	}
	var listed []ghPR
	if err := json.Unmarshal([]byte(stdout), &listed); err != nil {
		return nil, fmt.Errorf("worktree: decode gh pr list output: %w", err)
	}
	if len(listed) == 0 {
		return nil, nil
	}
	return listed[0].pr(), nil
}

// CreatePR opens a new pull request with the body passed over stdin.
func (c GhCLIClient) CreatePR(ctx context.Context, spec PRSpec) (*PR, error) {
	args := []string{
		"pr", "create",
		"--head=" + spec.Branch,
		"--base=" + spec.BaseBranch,
		"--title=" + spec.Title,
		"--body-file=-",
	}
	if spec.Draft {
		args = append(args, "--draft")
	}
	stdout, err := c.run(ctx, spec.Body, args...)
	if err != nil {
		return nil, err
	}
	link := extractPRURL(stdout)
	if link == "" {
		return nil, fmt.Errorf("worktree: gh pr create returned no pull request URL: %q", redactSecrets(strings.TrimSpace(stdout)))
	}
	number := 0
	if _, after, found := strings.Cut(link, "/pull/"); found {
		digits := after
		if slash := strings.IndexByte(digits, '/'); slash >= 0 {
			digits = digits[:slash]
		}
		if parsed, err := strconv.Atoi(digits); err == nil {
			number = parsed
		}
	}
	return &PR{
		ID:         link,
		Number:     number,
		URL:        link,
		Branch:     spec.Branch,
		BaseBranch: spec.BaseBranch,
		Title:      spec.Title,
		Body:       spec.Body,
		Draft:      spec.Draft,
		State:      "open",
	}, nil
}

// MarkReady turns a draft pull request into a ready one.
func (c GhCLIClient) MarkReady(ctx context.Context, prID string) (*PR, error) {
	if _, err := c.run(ctx, "", "pr", "ready", prID); err != nil {
		return nil, err
	}
	result := &PR{ID: prID, Draft: false, State: "open"}
	if strings.HasPrefix(prID, "http") {
		result.URL = prID
	}
	return result, nil
}

// UpdatePR refreshes the title and body of an existing pull request.
func (c GhCLIClient) UpdatePR(ctx context.Context, prID string, spec PRSpec) (*PR, error) {
	args := []string{
		"pr", "edit", prID,
		"--title=" + spec.Title,
		"--body-file=-",
	}
	if _, err := c.run(ctx, spec.Body, args...); err != nil {
		return nil, err
	}
	result := &PR{
		ID:         prID,
		Branch:     spec.Branch,
		BaseBranch: spec.BaseBranch,
		Title:      spec.Title,
		Body:       spec.Body,
		Draft:      spec.Draft,
		State:      "open",
	}
	if strings.HasPrefix(prID, "http") {
		result.URL = prID
	}
	return result, nil
}

// ghPR is the JSON shape returned by gh pr list --json.
type ghPR struct {
	Number      int    `json:"number"`
	URL         string `json:"url"`
	HeadRefName string `json:"headRefName"`
	BaseRefName string `json:"baseRefName"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	IsDraft     bool   `json:"isDraft"`
	State       string `json:"state"`
}

func (p ghPR) pr() *PR {
	id := p.URL
	if id == "" && p.Number > 0 {
		id = strconv.Itoa(p.Number)
	}
	return &PR{
		ID:         id,
		Number:     p.Number,
		URL:        p.URL,
		Branch:     p.HeadRefName,
		BaseBranch: p.BaseRefName,
		Title:      p.Title,
		Body:       p.Body,
		Draft:      p.IsDraft,
		State:      p.State,
	}
}

// Preflight implements PreflightClient. It checks the gh installation, the
// github.com login and the remote before any mutation so each failure has one
// clear, actionable message. PublishPR calls it once per publish instead of
// repeating it for every pull request call.
func (c GhCLIClient) Preflight(ctx context.Context) error {
	if strings.TrimSpace(c.Dir) == "" {
		return errors.New("worktree: the GitHub CLI client needs a repository directory")
	}
	runner := c.runner()
	if _, err := runner.Run(ctx, c.Dir, "", "auth", "status", "--hostname", "github.com"); err != nil {
		if errors.Is(err, ErrGhNotInstalled) {
			return err
		}
		if ghReportsMissingLogin(err) {
			return ErrGhNotLoggedIn
		}
		// A proxy, DNS or TLS failure is not a missing login: report what gh
		// actually said, with credentials masked.
		return fmt.Errorf("workbee: gh auth status failed: %s", redactSecrets(err.Error()))
	}
	remote := strings.TrimSpace(c.Remote)
	if remote == "" {
		remote = defaultRemote
	}
	git := c.git()
	res, err := git.Run(ctx, c.Dir, "remote", "get-url", remote)
	if err != nil {
		return fmt.Errorf("%w: add remote %q with git remote add %s <github-url>: %v", ErrNoRemote, remote, remote, err)
	}
	remoteURL := strings.TrimSpace(res.Stdout)
	if !isGitHubRemoteURL(remoteURL) {
		// Only the remote name and its host are reported: a remote URL may
		// carry a token in its userinfo, which must never reach the output.
		return fmt.Errorf("%w: remote %q points at host %q; configure a github.com remote with git remote set-url %s <github-url>", ErrNotGitHubRemote, remote, remoteHost(remoteURL), remote)
	}
	return nil
}

// run executes one gh command.
func (c GhCLIClient) run(ctx context.Context, stdin string, args ...string) (string, error) {
	res, err := c.runner().Run(ctx, c.Dir, stdin, args...)
	if err != nil {
		if errors.Is(err, ErrGhNotInstalled) {
			return "", err
		}
		if ghReportsMissingLogin(err) || strings.Contains(strings.ToLower(err.Error()), "authentication") {
			return "", fmt.Errorf("%w: %s", ErrGhNotLoggedIn, redactSecrets(err.Error()))
		}
		return "", fmt.Errorf("worktree: %s", redactSecrets(err.Error()))
	}
	return res.Stdout, nil
}

// ghReportsMissingLogin reports whether a gh failure says that the user is not
// logged in. Any other failure, such as a proxy or network error, is reported
// as itself instead of being mistaken for a missing login.
func ghReportsMissingLogin(err error) bool {
	lower := strings.ToLower(err.Error())
	for _, marker := range []string{"not logged", "not logged in", "gh auth login", "no oauth token"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func (c GhCLIClient) runner() GhRunner {
	if c.Runner == nil {
		return CLIGh{}
	}
	return c.Runner
}

func (c GhCLIClient) git() GitRunner {
	if c.Git == nil {
		return CLIGit{}
	}
	return c.Git
}

// extractPRURL finds the pull request URL in gh pr create output.
func extractPRURL(stdout string) string {
	for _, field := range strings.Fields(stdout) {
		candidate := strings.Trim(field, "<>\"'")
		if strings.HasPrefix(candidate, "https://") && strings.Contains(candidate, "/pull/") {
			return candidate
		}
	}
	return ""
}

// isGitHubRemoteURL reports whether remoteURL points at github.com. Local
// paths and non GitHub hosts are rejected so gh never targets the wrong forge.
func isGitHubRemoteURL(remoteURL string) bool {
	trimmed := strings.TrimSpace(remoteURL)
	if trimmed == "" {
		return false
	}
	host := ""
	if strings.Contains(trimmed, "://") {
		parsed, err := url.Parse(trimmed)
		if err != nil {
			return false
		}
		host = parsed.Hostname()
	} else if at := strings.IndexByte(trimmed, '@'); at >= 0 && strings.Contains(trimmed[at:], ":") {
		// scp-like syntax: git@github.com:owner/repo.git
		remainder := trimmed[at+1:]
		host, _, _ = strings.Cut(remainder, ":")
	} else if colon := strings.IndexByte(trimmed, ':'); colon > 0 {
		// scp-like syntax without a user: github.com:owner/repo.git
		host = trimmed[:colon]
	} else {
		return false
	}
	host = strings.ToLower(strings.TrimSpace(host))
	return host == "github.com" || strings.HasSuffix(host, ".github.com")
}
