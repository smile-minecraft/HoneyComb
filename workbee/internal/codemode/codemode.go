// Package codemode implements a stateless ES6+ scripting sandbox that lets
// agent supplied JavaScript call host tools without gaining access to the
// host process.
//
// Executor.Run builds a brand new sobek runtime for every call. The runtime
// has no module loader, no filesystem, no network, no timers and no dynamic
// code generation: the only capabilities a script can reach are the two host
// callbacks exposed as tools.search and tools.exec. Host callbacks are counted
// against Config.MaxHostCalls, and a watchdog goroutine interrupts runaway
// scripts through sobek's Runtime.Interrupt when the run deadline expires.
package codemode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/grafana/sobek"
)

const (
	// DefaultTimeout is the run deadline used when Config.Timeout is unset.
	DefaultTimeout = 10 * time.Second
	// DefaultMaxOutputBytes is the captured output budget used when
	// Config.MaxOutputBytes is unset.
	DefaultMaxOutputBytes = 64 << 10
	// DefaultMaxHostCalls is the host callback budget used when
	// Config.MaxHostCalls is unset.
	DefaultMaxHostCalls = 64
	// defaultSpillDirName is the directory below os.TempDir() that receives
	// spilled output when Config.SpillDir is empty.
	defaultSpillDirName = "workbee-codemode-spill"
)

var (
	// ErrInvalidConfig reports an Executor built from an unusable host or
	// configuration value.
	ErrInvalidConfig = errors.New("codemode: invalid configuration")
	// ErrEmptyScript reports a Run call whose script is blank.
	ErrEmptyScript = errors.New("codemode: empty script")
	// ErrTimeout reports that a script was interrupted because its run deadline
	// expired.
	ErrTimeout = errors.New("codemode: script timed out")
	// ErrHostCallLimit reports that a script tried to spend more host callbacks
	// than Config.MaxHostCalls allows.
	ErrHostCallLimit = errors.New("codemode: host call limit exceeded")
)

// ScriptError reports an exception raised by the script itself, including
// syntax errors, uncaught runtime exceptions and uncaught host failures.
type ScriptError struct {
	// Message is the JavaScript exception rendered as text.
	Message string
	// Cause holds the underlying runtime error when one is available.
	Cause error
}

// Error implements the error interface.
func (e *ScriptError) Error() string {
	if e.Message == "" {
		return "codemode: script error"
	}
	return "codemode: script error: " + e.Message
}

// Unwrap exposes the underlying runtime error to errors.Is and errors.As.
func (e *ScriptError) Unwrap() error { return e.Cause }

// Host supplies the host capabilities a script may call through tools.search
// and tools.exec.
type Host interface {
	// Search handles tools.search(query) and returns any JSON compatible value.
	Search(ctx context.Context, query string) (any, error)
	// Exec handles tools.exec(name, args) and returns any JSON compatible value.
	// Args is the exported JavaScript argument, for example map[string]any.
	Exec(ctx context.Context, name string, args any) (any, error)
}

// Config bounds a single script run.
type Config struct {
	// Timeout bounds the wall clock duration of one Run. Values <= 0 use
	// DefaultTimeout.
	Timeout time.Duration
	// MaxOutputBytes bounds how much captured output stays in memory before it
	// is spilled to SpillDir. Values <= 0 use DefaultMaxOutputBytes.
	MaxOutputBytes int
	// MaxHostCalls bounds how many host callbacks one Run may spend. Values
	// <= 0 use DefaultMaxHostCalls.
	MaxHostCalls int
	// SpillDir receives overflowed output. An empty value uses
	// <os.TempDir()>/workbee-codemode-spill.
	SpillDir string
}

// normalized applies defaults and resolves the spill directory.
func (c Config) normalized() Config {
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	if c.MaxOutputBytes <= 0 {
		c.MaxOutputBytes = DefaultMaxOutputBytes
	}
	if c.MaxHostCalls <= 0 {
		c.MaxHostCalls = DefaultMaxHostCalls
	}
	c.SpillDir = strings.TrimSpace(c.SpillDir)
	if c.SpillDir == "" {
		c.SpillDir = filepath.Join(os.TempDir(), defaultSpillDirName)
	}
	return c
}

// Result reports the outcome of one script run.
type Result struct {
	// Value is the completion value of the script exported to Go. It is nil
	// when the script completed with undefined or null, and it is replaced by
	// a head/tail summary when it exceeded Config.MaxOutputBytes.
	Value any
	// Logs holds the captured console lines. When the output exceeded
	// Config.MaxOutputBytes it holds a head/marker/tail summary instead and
	// the complete stream lives in SpillPath.
	Logs []string
	// SearchCalls counts the tools.search callbacks that were accepted.
	SearchCalls int
	// ExecCalls counts the tools.exec callbacks that were accepted.
	ExecCalls int
	// HostCalls counts every host callback, i.e. SearchCalls plus ExecCalls.
	HostCalls int
	// Truncated reports that captured output exceeded Config.MaxOutputBytes and
	// was spilled to disk.
	Truncated bool
	// SpillPath is the first spill file written by this run, empty when nothing
	// was spilled.
	SpillPath string
	// OutputSpillCount counts the spill files written by this run.
	OutputSpillCount int
	// Duration is the wall clock time spent in Run.
	Duration time.Duration
}

// Executor runs CodeMode scripts against a Host. It is safe for concurrent
// use: every Run gets its own runtime and its own counters.
type Executor struct {
	host Host
	cfg  Config
}

// New builds an Executor for host. The configuration is normalized with the
// package defaults.
func New(host Host, cfg Config) (*Executor, error) {
	if host == nil {
		return nil, fmt.Errorf("%w: host must not be nil", ErrInvalidConfig)
	}
	normalized := cfg.normalized()
	// Best effort sweep of stale spill logs; SpillPath is never removed while a
	// caller may still read it, so only logs older than spillRetention go.
	pruneExpiredSpillLogs(normalized.SpillDir, time.Now())
	return &Executor{host: host, cfg: normalized}, nil
}

// Config returns the normalized configuration of the Executor.
func (e *Executor) Config() Config { return e.cfg }

// Run executes script in a brand new sandboxed runtime.
//
// A non-nil Result is returned for every run that started, even when err is
// non-nil, so callers can inspect counters and captured logs of a failed or
// timed out run. A nil Result means the run never started. Errors are wrapped
// sentinels from this package (ErrTimeout, ErrHostCallLimit, ErrEmptyScript,
// ErrInvalidConfig) or *ScriptError values, and they stay compatible with
// errors.Is and errors.As.
func (e *Executor) Run(ctx context.Context, script string) (*Result, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: context must not be nil", ErrInvalidConfig)
	}
	if strings.TrimSpace(script) == "" {
		return nil, ErrEmptyScript
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	start := time.Now()
	runCtx, cancel := context.WithTimeout(ctx, e.cfg.Timeout)
	defer cancel()

	run := newRunner(e.host, e.cfg, runCtx)
	vm := sobek.New()
	if err := run.install(vm); err != nil {
		return nil, err
	}

	// The watchdog interrupts runaway JavaScript. Interrupt is safe to call
	// from another goroutine; closing done makes sure the goroutine has exited
	// before the runtime is discarded.
	done := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-runCtx.Done():
			vm.Interrupt(interruptTimeout)
		case <-done:
		}
	}()

	value, runErr := vm.RunScript(scriptName, script)

	close(done)
	<-watchDone
	vm.ClearInterrupt()

	return run.finish(value, runErr, ctx, start)
}
