package sessionworkspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// git runs git commands that never touch the state a user sees: no hooks, no
// prompts, no writes to the index of the project, and messages in one language
// so they can be told apart.
type git struct {
	// hooks is an empty directory that stands in for the hooks of the project.
	hooks string
}

// gitCall is one git command.
type gitCall struct {
	dir   string
	index string
	stdin string
	// limit bounds the output that is kept; 0 keeps everything.
	limit int64
	args  []string
}

// gitError is a git command that failed.
type gitError struct {
	command string
	stderr  string
	err     error
}

// Error renders the last line git wrote, which names the reason.
func (e *gitError) Error() string {
	reason := strings.TrimSpace(e.stderr)
	if reason == "" {
		reason = e.err.Error()
	}
	return fmt.Sprintf("git %s: %s", e.command, reason)
}

// Unwrap returns the process error.
func (e *gitError) Unwrap() error { return e.err }

// foreignVariables point git at another repository, index or path syntax. A
// daemon started from a git hook inherits them, and each one would silently
// redirect a snapshot.
var foreignVariables = map[string]bool{
	"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_IMPLICIT_WORK_TREE": true, "GIT_COMMON_DIR": true,
	"GIT_INDEX_FILE": true, "GIT_OBJECT_DIRECTORY": true, "GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
	"GIT_NAMESPACE": true, "GIT_PREFIX": true, "GIT_GRAFT_FILE": true, "GIT_SHALLOW_FILE": true,
	"GIT_NO_REPLACE_OBJECTS": true, "GIT_REPLACE_REF_BASE": true, "GIT_CONFIG": true,
	"GIT_CONFIG_PARAMETERS": true, "GIT_CONFIG_COUNT": true, "GIT_DIFF_OPTS": true,
	"GIT_LITERAL_PATHSPECS": true, "GIT_GLOB_PATHSPECS": true, "GIT_NOGLOB_PATHSPECS": true,
	"GIT_ICASE_PATHSPECS": true, "GIT_ATTR_SOURCE": true,
	"LC_ALL": true, "LANGUAGE": true, "GIT_TERMINAL_PROMPT": true, "GIT_OPTIONAL_LOCKS": true,
}

// environment is the environment of every git command: the user's, so their
// git settings apply, without the variables that would redirect it.
func (g git) environment(index string) []string {
	env := make([]string, 0, len(os.Environ())+4)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if foreignVariables[name] {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	if index != "" {
		env = append(env, "GIT_INDEX_FILE="+index)
	}
	return env
}

// run runs one git command and returns its output and whether it was cut.
func (g git) run(ctx context.Context, call gitCall) ([]byte, bool, error) {
	args := append([]string{
		"-c", "core.hooksPath=" + g.hooks,
		"-c", "core.fsmonitor=false",
		"-c", "core.splitIndex=false",
		"-c", "core.safecrlf=false",
		"-c", "core.quotePath=false",
		"-c", "advice.addEmbeddedRepo=false",
	}, call.args...)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git", args...)
	cmd.Dir = call.dir
	cmd.Env = g.environment(call.index)
	if call.stdin != "" {
		cmd.Stdin = strings.NewReader(call.stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, false, ErrGitMissing
		}
		return nil, false, err
	}
	var out []byte
	var readErr error
	cut := false
	if call.limit > 0 {
		out, readErr = io.ReadAll(io.LimitReader(stdout, call.limit+1))
		if int64(len(out)) > call.limit {
			out, cut = out[:call.limit], true
			cancel()
		}
	} else {
		out, readErr = io.ReadAll(stdout)
	}
	waitErr := cmd.Wait()
	switch {
	case ctx.Err() != nil:
		return nil, false, ctx.Err()
	case cut:
		return out, true, nil
	case waitErr != nil:
		return out, false, &gitError{command: call.args[0], stderr: stderr.String(), err: waitErr}
	case readErr != nil:
		return nil, false, fmt.Errorf("read git %s: %w", call.args[0], readErr)
	}
	return out, false, nil
}

// text runs one git command in dir and returns its trimmed output.
func (g git) text(ctx context.Context, dir string, args ...string) (string, error) {
	out, _, err := g.run(ctx, gitCall{dir: dir, args: args})
	return strings.TrimRight(string(out), "\r\n"), err
}

// indexed runs one git command in dir against a private index.
func (g git) indexed(ctx context.Context, dir, index string, args ...string) (string, error) {
	out, _, err := g.run(ctx, gitCall{dir: dir, index: index, args: args})
	return strings.TrimRight(string(out), "\r\n"), err
}

// addAll records every file below dir in a private index. A nested repository
// that has no commit yet cannot be recorded by git at all; its directory is
// returned instead, so the caller decides whether it may be left out.
func (g git) addAll(ctx context.Context, dir, index string) (skipped []string, err error) {
	_, err = g.indexed(ctx, dir, index, "add", "--all", "--ignore-errors", "--", ".")
	if err == nil {
		return nil, nil
	}
	var failure *gitError
	if !errors.As(err, &failure) {
		return nil, err
	}
	for _, line := range strings.Split(failure.stderr, "\n") {
		message, isError := strings.CutPrefix(strings.TrimSpace(line), "error: ")
		if !isError {
			if strings.HasPrefix(line, "fatal: ") {
				return nil, err
			}
			continue
		}
		if path, ok := strings.CutSuffix(message, "' does not have a commit checked out"); ok {
			skipped = append(skipped, strings.TrimPrefix(path, "'"))
			continue
		}
		// The line git adds after each of the ones above.
		if strings.HasPrefix(message, "unable to index file '") && strings.HasSuffix(message, "/'") {
			continue
		}
		return nil, err
	}
	if len(skipped) == 0 {
		return nil, err
	}
	return skipped, nil
}
