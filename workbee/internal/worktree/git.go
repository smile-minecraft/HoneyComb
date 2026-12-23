// Package worktree provides a warm git worktree pool and guarded pull request
// publishing primitives for WorkBee.
//
// Every operation shells out to the git CLI through GitRunner, so the package
// stays pure Go with no cgo and no third-party dependencies, and tests can
// inject a fake runner when needed.
package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
)

// GitResult captures the outcome of a single git invocation.
type GitResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// GitRunner executes git commands inside a working directory. Tests inject a
// fake implementation; production code uses CLIGit.
type GitRunner interface {
	Run(ctx context.Context, dir string, args ...string) (GitResult, error)
}

// GitCommandError reports a git invocation that could not start or that exited
// with a non-zero status. The captured output stays available for diagnostics.
type GitCommandError struct {
	Dir    string
	Args   []string
	Result GitResult
	cause  error
}

// Error implements error.
func (e *GitCommandError) Error() string {
	command := "git " + strings.Join(e.Args, " ")
	// git echoes the remote URL in push, fetch and ls-remote failures, and a
	// remote URL may carry a token in its userinfo, so the command line and the
	// captured output are masked before they reach an error message.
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
func (e *GitCommandError) Unwrap() error { return e.cause }

// defaultGitTimeout bounds every git invocation so a stuck fetch, merge or
// push cannot hang the worker.
const defaultGitTimeout = 2 * time.Minute

// CLIGit runs the git binary found on PATH.
type CLIGit struct {
	// Env holds extra KEY=VALUE pairs layered over the process environment.
	Env []string
	// Timeout bounds one git invocation. Zero uses defaultGitTimeout.
	Timeout time.Duration
}

// GitEnvRunner is the optional capability of a GitRunner that accepts extra
// environment variables for one invocation. CLIGit implements it, and a test
// runner that only implements GitRunner keeps working for every command that
// needs no extra environment.
type GitEnvRunner interface {
	RunWithEnv(ctx context.Context, dir string, env []string, args ...string) (GitResult, error)
}

// gitWithEnv runs one git command with extra environment variables layered over
// the runner environment. It fails instead of silently dropping env, because
// dropping GIT_INDEX_FILE would turn a read-only candidate lookup into a
// mutation of the repository index.
func gitWithEnv(ctx context.Context, git GitRunner, dir string, env []string, args ...string) (GitResult, error) {
	if len(env) == 0 {
		return git.Run(ctx, dir, args...)
	}
	runner, ok := git.(GitEnvRunner)
	if !ok {
		return GitResult{}, fmt.Errorf("worktree: the git runner %T cannot carry environment variables, so GIT_INDEX_FILE cannot isolate the commit candidate", git)
	}
	return runner.RunWithEnv(ctx, dir, env, args...)
}

// Run implements GitRunner. Repository hooks are disabled for every call so
// hooks installed in a worktree can never run during guarded automation.
func (g CLIGit) Run(ctx context.Context, dir string, args ...string) (GitResult, error) {
	return g.RunWithEnv(ctx, dir, nil, args...)
}

// RunWithEnv implements GitEnvRunner. The extra environment variables are
// layered over the configured Env for this one invocation.
func (g CLIGit) RunWithEnv(ctx context.Context, dir string, env []string, args ...string) (GitResult, error) {
	timeout := g.Timeout
	if timeout <= 0 {
		timeout = defaultGitTimeout
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	runArgs := append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)
	cmd := exec.CommandContext(ctx, "git", runArgs...)
	cmd.Dir = dir
	overlay := append([]string{"GIT_TERMINAL_PROMPT=0"}, g.Env...)
	overlay = append(overlay, env...)
	cmd.Env = childenv.Strip(append(os.Environ(), overlay...))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	result := GitResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if runErr != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.ExitCode = -1
			return result, &GitCommandError{Dir: dir, Args: args, Result: result, cause: fmt.Errorf("timed out after %s", timeout)}
		}
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			result.ExitCode = exitErr.ExitCode()
			return result, &GitCommandError{Dir: dir, Args: args, Result: result}
		}
		result.ExitCode = -1
		return result, &GitCommandError{Dir: dir, Args: args, Result: result, cause: runErr}
	}
	return result, nil
}

// gitOrCLI returns the injected runner or the default git CLI runner.
func gitOrCLI(runner GitRunner) GitRunner {
	if runner == nil {
		return CLIGit{}
	}
	return runner
}

// canonicalPath resolves symlinks so paths reported by git can be compared with
// paths supplied by callers.
func canonicalPath(path string) string {
	cleaned := filepath.Clean(path)
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		return cleaned
	}
	return filepath.Clean(resolved)
}
