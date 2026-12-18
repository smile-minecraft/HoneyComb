package engine

import (
	"context"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/work"
)

// Clock supplies the current time. Injecting a clock keeps lease expiry and
// evidence ordering reproducible in tests and lets a host share its clock with
// the engine.
type Clock interface {
	Now() time.Time
}

// GitInspector supplies the repository facts the work gates depend on: the
// upstream merge-base, a worktree fingerprint, a diff against a base commit and
// reachability checks. Injecting an inspector drives the gates without a real
// git repository.
type GitInspector interface {
	UpstreamBase(ctx context.Context, worktreePath string) (string, error)
	Fingerprint(ctx context.Context, worktreePath string) (string, error)
	Diff(ctx context.Context, worktreePath, baseCommit string) (string, error)
	IsAncestor(ctx context.Context, worktreePath, ancestor, descendant string) (bool, error)
}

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

// Combined returns stdout and stderr joined by a newline marker.
func (r CommandResult) Combined() string {
	stdout := trimTrailingNewlines(r.Stdout)
	stderr := trimTrailingNewlines(r.Stderr)
	switch {
	case stdout == "":
		return stderr
	case stderr == "":
		return stdout
	default:
		return stdout + "\n" + stderr
	}
}

// trimTrailingNewlines drops the trailing newlines of s.
func trimTrailingNewlines(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

// CommandRunner executes one command. A non-zero exit status is reported as a
// CommandResult with the exit code and a nil error; the error return is
// reserved for failures to start or await the process.
type CommandRunner interface {
	Run(ctx context.Context, name string, args []string, dir string) (CommandResult, error)
}

// runnerAdapter adapts a CommandRunner to the work service's runner.
type runnerAdapter struct {
	inner CommandRunner
}

// Run forwards one command execution.
func (a runnerAdapter) Run(ctx context.Context, name string, args []string, dir string) (work.CommandResult, error) {
	result, err := a.inner.Run(ctx, name, args, dir)
	return work.CommandResult{
		ExitCode: result.ExitCode,
		Stdout:   result.Stdout,
		Stderr:   result.Stderr,
		Duration: result.Duration,
	}, err
}

// systemClock is the default Clock, always reporting UTC.
type systemClock struct{}

// Now returns the current UTC time.
func (systemClock) Now() time.Time { return time.Now().UTC() }

// options collects every injectable dependency of an engine.
type options struct {
	clock       Clock
	git         GitInspector
	runner      CommandRunner
	errorSig    func(string) string
	idGenerator func(prefix string) (string, error)
}

// Option configures an engine at construction time.
type Option func(*options)

// WithClock replaces the clock used for lease expiry, status summaries and
// evidence ordering.
func WithClock(clock Clock) Option {
	return func(o *options) {
		if clock != nil {
			o.clock = clock
		}
	}
}

// WithGitInspector replaces the repository inspector used by the work gates.
func WithGitInspector(inspector GitInspector) Option {
	return func(o *options) {
		if inspector != nil {
			o.git = inspector
		}
	}
}

// WithCommandRunner replaces the runner used to execute verification
// contracts.
func WithCommandRunner(runner CommandRunner) Option {
	return func(o *options) {
		if runner != nil {
			o.runner = runner
		}
	}
}

// WithErrorSignature replaces the function that derives a stable signature
// from verification output.
func WithErrorSignature(derive func(string) string) Option {
	return func(o *options) {
		if derive != nil {
			o.errorSig = derive
		}
	}
}

// WithWorkIDGenerator replaces the identifier generator the work service uses
// for evidence rows.
func WithWorkIDGenerator(generate func(prefix string) (string, error)) Option {
	return func(o *options) {
		if generate != nil {
			o.idGenerator = generate
		}
	}
}

// workOptions renders the injected dependencies as work service options.
func (o options) workOptions() []work.Option {
	opts := make([]work.Option, 0, 5)
	if o.clock != nil {
		opts = append(opts, work.WithClock(o.clock))
	}
	if o.git != nil {
		opts = append(opts, work.WithGitInspector(o.git))
	}
	if o.runner != nil {
		opts = append(opts, work.WithCommandRunner(runnerAdapter{inner: o.runner}))
	}
	if o.errorSig != nil {
		opts = append(opts, work.WithErrorSignature(o.errorSig))
	}
	if o.idGenerator != nil {
		opts = append(opts, work.WithIDGenerator(o.idGenerator))
	}
	return opts
}
