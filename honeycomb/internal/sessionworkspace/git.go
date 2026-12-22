package sessionworkspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// name is the git command without the settings in front of it.
func (c gitCall) name() string {
	args := c.args
	for len(args) > 1 && strings.HasPrefix(args[0], "-") {
		if args[0] == "-c" {
			args = args[1:]
		}
		args = args[1:]
	}
	return args[0]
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
		// A copy always holds every file, also when the project is a sparse
		// checkout, and a file counts as unchanged only on the full evidence.
		"-c", "core.sparseCheckout=false",
		"-c", "core.trustctime=true",
		"-c", "core.checkStat=default",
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
		return out, false, &gitError{command: call.name(), stderr: stderr.String(), err: waitErr}
	case readErr != nil:
		return nil, false, fmt.Errorf("read git %s: %w", call.name(), readErr)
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

// each runs one git command on a list of paths against a private index.
func (g git) each(ctx context.Context, dir, index string, paths []string, args ...string) error {
	if len(paths) == 0 {
		return nil
	}
	_, _, err := g.run(ctx, gitCall{dir: dir, index: index, stdin: strings.Join(paths, "\x00") + "\x00", args: args})
	return err
}

// list runs one git command that prints paths, each ended by a zero byte.
func (g git) list(ctx context.Context, dir, index string, args ...string) ([]string, error) {
	out, _, err := g.run(ctx, gitCall{dir: dir, index: index, args: args})
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}

// record writes every file below dir into a private index, exactly as it is on
// disk. It returns the nested repositories git cannot record.
func (g git) record(ctx context.Context, dir, index string) (skipped []string, err error) {
	if err := g.unmask(ctx, dir, index); err != nil {
		return nil, err
	}
	if skipped, err = g.addAll(ctx, dir, index); err != nil {
		return nil, err
	}
	return skipped, g.recordCase(ctx, dir, index)
}

// unmask clears the marks that make git trust its index instead of the disk.
// Users set them on files they changed for themselves only (update-index
// --skip-worktree and --assume-unchanged), and those edits must be seen. A
// marked file that is not on disk is outside a sparse checkout, not deleted,
// and keeps its mark.
func (g git) unmask(ctx context.Context, dir, index string) error {
	entries, err := g.list(ctx, dir, index, "ls-files", "-v", "-z")
	if err != nil {
		return err
	}
	var assumed, skipped []string
	for _, line := range entries {
		tag, path, ok := strings.Cut(line, " ")
		if !ok || tag == "H" {
			continue
		}
		if tag == strings.ToLower(tag) {
			assumed = append(assumed, path)
		}
		if strings.EqualFold(tag, "S") {
			if _, err := os.Lstat(projectPath(dir, path)); err == nil {
				skipped = append(skipped, path)
			}
		}
	}
	if err := g.each(ctx, dir, index, assumed, "update-index", "--no-assume-unchanged", "-z", "--stdin"); err != nil {
		return err
	}
	return g.each(ctx, dir, index, skipped, "update-index", "--no-skip-worktree", "-z", "--stdin")
}

// recordCase gives files whose name changed only in upper and lower case their
// new name. Where the file system ignores case, git finds the old name on disk
// and reports no change at all.
func (g git) recordCase(ctx context.Context, dir, index string) error {
	others, err := g.list(ctx, dir, index, "-c", "core.ignoreCase=false", "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil || len(others) == 0 {
		return err
	}
	known, err := g.list(ctx, dir, index, "ls-files", "-z")
	if err != nil {
		return err
	}
	byFold := make(map[string]string, len(known))
	for _, path := range known {
		byFold[strings.ToLower(path)] = path
	}
	var before, after []string
	names := spelling{root: dir}
	for _, path := range others {
		old, ok := byFold[strings.ToLower(path)]
		if ok && sameNode(projectPath(dir, old), projectPath(dir, path)) && !names.has(old) {
			before, after = append(before, old), append(after, path)
		}
	}
	if err := g.each(ctx, dir, index, before, "update-index", "--force-remove", "-z", "--stdin"); err != nil {
		return err
	}
	return g.each(ctx, dir, index, after, "-c", "core.ignoreCase=false", "update-index", "--add", "-z", "--stdin")
}

// sameNode reports whether two paths name one file.
func sameNode(a, b string) bool {
	left, leftErr := os.Lstat(a)
	right, rightErr := os.Lstat(b)
	return leftErr == nil && rightErr == nil && os.SameFile(left, right)
}

// spelling tells how the names below a directory are written on disk, which a
// file system that ignores case does not say when it is asked for one path.
type spelling struct {
	root string
	dirs map[string]map[string]bool
}

// has reports whether path is on disk with exactly this spelling.
func (s *spelling) has(path string) bool {
	dir := s.root
	for _, name := range strings.Split(path, "/") {
		names, ok := s.dirs[dir]
		if !ok {
			entries, err := os.ReadDir(dir)
			if err != nil {
				return false
			}
			names = make(map[string]bool, len(entries))
			for _, entry := range entries {
				names[entry.Name()] = true
			}
			if s.dirs == nil {
				s.dirs = map[string]map[string]bool{}
			}
			s.dirs[dir] = names
		}
		if !names[name] {
			return false
		}
		dir = filepath.Join(dir, name)
	}
	return true
}

// noCommit matches what git says about a nested repository without a commit.
// The name comes as it is on disk, so it can hold line breaks.
var noCommit = regexp.MustCompile(`(?s)error: '(.+?)/?' does not have a commit checked out\n(?:error: unable to index file '.+?/'(?:\n|$))?`)

// addAll records every file below dir in a private index. A nested repository
// that has no commit yet cannot be recorded by git at all; its directory is
// returned instead, so the caller decides whether it may be left out.
func (g git) addAll(ctx context.Context, dir, index string) (skipped []string, err error) {
	_, err = g.indexed(ctx, dir, index, "add", "--all", "--sparse", "--ignore-errors", "--", ".")
	if err == nil {
		return nil, nil
	}
	var failure *gitError
	if !errors.As(err, &failure) {
		return nil, err
	}
	for _, match := range noCommit.FindAllStringSubmatch(failure.stderr, -1) {
		skipped = append(skipped, match[1])
	}
	for _, line := range strings.Split(noCommit.ReplaceAllString(failure.stderr, ""), "\n") {
		if strings.HasPrefix(line, "error: ") || strings.HasPrefix(line, "fatal: ") {
			return nil, err
		}
	}
	if len(skipped) == 0 {
		return nil, err
	}
	return skipped, nil
}
