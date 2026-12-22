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
	if e.cause != nil {
		return fmt.Sprintf("%s (in %s): %v", command, e.Dir, e.cause)
	}
	detail := strings.TrimSpace(e.Result.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(e.Result.Stdout)
	}
	if detail == "" {
		detail = "exit status " + strconv.Itoa(e.Result.ExitCode)
	}
	return fmt.Sprintf("%s (in %s): exit %d: %s", command, e.Dir, e.Result.ExitCode, detail)
}

// Unwrap exposes the underlying execution error, if any.
func (e *GitCommandError) Unwrap() error { return e.cause }

// CLIGit runs the git binary found on PATH.
type CLIGit struct {
	// Env holds extra KEY=VALUE pairs layered over the process environment.
	Env []string
}

// Run implements GitRunner.
func (g CLIGit) Run(ctx context.Context, dir string, args ...string) (GitResult, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = childenv.Strip(append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), g.Env...))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	result := GitResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if runErr != nil {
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
