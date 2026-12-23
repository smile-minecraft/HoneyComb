package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Errors of a command that did not run to its end.
var (
	// ErrTimedOut reports a git or gh command that outlived the time the deck
	// gives it.
	ErrTimedOut = errors.New("workspace: the command ran out of time")
	// ErrCancelled reports a command stopped because the window left the
	// project it was started for.
	ErrCancelled = errors.New("workspace: the command was stopped")
)

// waitDelay bounds how long a stopped command may keep its output pipes open.
// A helper the command started can hold them after the command itself is gone,
// and without this bound the read of its output never ends. It is longer than
// signalGrace, so a command that ends when it is asked politely is still waited
// for before its pipes are dropped.
const waitDelay = 12 * time.Second

// signalGrace is how long a stopped command gets to end after the polite
// signal, before the group it leads is ended hard.
const signalGrace = 3 * time.Second

// commandEnv is the environment every git and gh command of the deck runs with:
// no prompt on a terminal, no editor, no pager. The paths the deck sends carry
// their own :(literal) magic instead of an environment flag, so a hook the
// command runs still reads its own pathspecs the way its author wrote them.
var commandEnv = []string{
	"GIT_TERMINAL_PROMPT=0",
	"GIT_OPTIONAL_LOCKS=0",
	"GIT_EDITOR=true",
	"GIT_PAGER=cat",
	"GH_PROMPT_DISABLED=1",
	"GH_PAGER=cat",
	"GH_NO_UPDATE_NOTIFIER=1",
	"PAGER=cat",
	"EDITOR=true",
	"VISUAL=true",
	"LC_ALL=C",
}

// credentialURL matches the login a remote address can carry in front of its
// host, so an error never prints it.
var credentialURL = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s@]+@`)

// redactSecrets hides the credentials of every address in text.
func redactSecrets(text string) string {
	return credentialURL.ReplaceAllString(text, "${1}***@")
}

// runCommand runs one git or gh command with its arguments kept apart, an
// environment that never waits for a person, and a process group of its own so
// a timeout ends the helpers the command started as well.
func runCommand(ctx context.Context, dir, name, stdin string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath(name); err != nil {
		if name == "gh" {
			return nil, ErrGHUnavailable
		}
		return nil, err
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), commandEnv...)
	cmd.WaitDelay = waitDelay
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// done tells the escalation of a stopped group that the command was reaped,
	// so an id the system handed to another process is never signalled.
	done := make(chan struct{})
	ownProcessGroup(cmd, done)
	out, err := cmd.Output()
	close(done)
	if err != nil {
		return nil, commandFailure(ctx, name, args, err, stderr.String())
	}
	return out, nil
}

// CommandError is a git or gh command that failed. It keeps the command apart
// from what it said, so a panel can show one without the other.
type CommandError struct {
	// Line is the command with its arguments.
	Line string
	// Err is how it ended.
	Err error
	// Detail is what it printed about it, "" when it said nothing.
	Detail string
}

// Error names the command, how it ended and what it printed.
func (e *CommandError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("%s: %v: %s", e.Line, e.Err, e.Detail)
	}
	return fmt.Sprintf("%s: %v", e.Line, e.Err)
}

// Unwrap returns how the command ended.
func (e *CommandError) Unwrap() error { return e.Err }

// commandFailure names the command that failed, what it printed, and whether it
// ran out of time or was stopped: "signal: killed" alone says neither.
func commandFailure(ctx context.Context, name string, args []string, err error, stderr string) error {
	line := redactSecrets(strings.Join(append([]string{name}, args...), " "))
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("%w: %s was stopped when its time ran out", ErrTimedOut, line)
	case errors.Is(ctx.Err(), context.Canceled):
		return fmt.Errorf("%w: %s was stopped with the project it belongs to", ErrCancelled, line)
	}
	return &CommandError{Line: line, Err: err, Detail: redactSecrets(strings.TrimSpace(stderr))}
}
