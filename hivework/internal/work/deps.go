package work

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Clock supplies the current time. Tests inject a deterministic clock so that
// lease expiry and evidence ordering are reproducible.
type Clock interface {
	Now() time.Time
}

// systemClock is the default Clock, always reporting UTC.
type systemClock struct{}

// Now returns the current UTC time.
func (systemClock) Now() time.Time { return time.Now().UTC() }

// CommandResult is the outcome of one command execution.
type CommandResult struct {
	// ExitCode is the process exit status, or -1 when the process could not
	// be started.
	ExitCode int
	// Stdout and Stderr hold the captured streams.
	Stdout string
	Stderr string
	// Duration is the wall clock time the command took.
	Duration time.Duration
}

// Combined returns stdout and stderr joined by a newline marker, which is what
// error signature derivation and evidence output inspect.
func (r CommandResult) Combined() string {
	stdout := strings.TrimRight(r.Stdout, "\n")
	stderr := strings.TrimRight(r.Stderr, "\n")
	switch {
	case stdout == "":
		return stderr
	case stderr == "":
		return stdout
	default:
		return stdout + "\n" + stderr
	}
}

// CommandRunner executes one command. A non-zero exit status is reported as a
// CommandResult with the exit code and a nil error; the error return is
// reserved for failures to start or await the process, such as a missing
// executable or a cancelled context.
type CommandRunner interface {
	Run(ctx context.Context, name string, args []string, dir string) (CommandResult, error)
}

// processWaitDelay bounds how long a command may keep its captured pipes open
// after it was cancelled. A descendant that inherited the pipes would otherwise
// keep Wait blocked forever, so the pipes are closed once the delay elapses and
// Run returns instead of hanging.
const processWaitDelay = 5 * time.Second

// execRunner is the production CommandRunner built on exec.CommandContext.
type execRunner struct{}

// Run executes the command in dir and captures both streams.
func (execRunner) Run(ctx context.Context, name string, args []string, dir string) (CommandResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// The command runs at the head of its own process group, so a cancelled
	// context ends the whole tree it started, and WaitDelay keeps a descendant
	// holding the captured pipes from blocking the wait.
	isolateProcessGroup(cmd)
	cmd.WaitDelay = processWaitDelay

	started := time.Now()
	err := cmd.Run()
	result := CommandResult{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Duration: time.Since(started),
	}
	if err != nil {
		// A cancelled context is reported as an error of its own: the kill also
		// surfaces as an *exec.ExitError, which would otherwise hide the timeout
		// from callers that inspect the error chain.
		if ctxErr := ctx.Err(); ctxErr != nil {
			result.ExitCode = -1
			return result, fmt.Errorf("work: run %s: %w", name, ctxErr)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			result.ExitCode = exitErr.ExitCode()
			return result, nil
		}
		if errors.Is(err, exec.ErrWaitDelay) {
			// The command itself finished and only a descendant kept the pipes
			// open past the delay. End what is left of its process group and
			// keep the command's own exit status as the verdict.
			if cmd.Process != nil {
				_ = killProcessGroup(cmd.Process.Pid)
			}
			if state := cmd.ProcessState; state != nil {
				result.ExitCode = state.ExitCode()
				return result, nil
			}
		}
		result.ExitCode = -1
		return result, fmt.Errorf("work: run %s: %w", name, err)
	}
	return result, nil
}
