package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
)

// Config configures a Runner.
type Config struct {
	Policy Policy
}

// CommandResult is the outcome of a sandboxed command execution.
type CommandResult struct {
	Stdout     string
	Stderr     string
	ExitCode   int
	Duration   time.Duration
	TimedOut   bool
	OOMKilled  bool
	SpillPath  string
	SpillCount int
	Truncated  bool
	// SandboxBlockedIPC is set when local IPC is disabled, OS isolation is
	// enforced and the command failed with an explicit socket/PTY denial.
	// Callers should tell the model this was a sandbox restriction and not a
	// verified program failure.
	SandboxBlockedIPC bool
}

// Runner executes commands under a policy and records output spill activity.
type Runner struct {
	policy Policy
	spills atomic.Int64
	cache  *toolCache
	// heavy is the guard the heavy presets of this runner queue behind. It
	// wins over the guard installed for the process; see SetHeavyExecGuard.
	heavy HeavyExecGuard
}

type platformIsolation interface {
	wrap(cmd *exec.Cmd) error
	afterStart(cmd *exec.Cmd) error
	terminate(cmd *exec.Cmd)
	cleanup()
	enforcesIsolation() bool
}

// NewRunner validates cfg, normalizes its policy, and prepares the spill directory.
func NewRunner(cfg Config) (*Runner, error) {
	policy := cfg.Policy
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	if policy.Role == "" {
		policy.Role = RoleWorker
	}
	if policy.Role == RoleReviewer {
		policy.ReadOnly = true
	}
	root, err := canonicalRoot(policy.WorktreeRoot)
	if err != nil {
		return nil, err
	}
	policy.WorktreeRoot = root

	if policy.MaxOutputBytes == 0 {
		policy.MaxOutputBytes = DefaultMaxOutputBytes
	}
	if policy.DefaultTimeout == 0 {
		policy.DefaultTimeout = DefaultTimeout
	}

	spillDir := strings.TrimSpace(policy.SpillDir)
	if spillDir == "" {
		spillDir = filepath.Join(os.TempDir(), "workbee-spill")
	}
	absSpill, err := filepath.Abs(spillDir)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve spill directory: %w", ErrInvalidPolicy, err)
	}
	if absSpill == string(filepath.Separator) || absSpill == filepath.VolumeName(absSpill)+string(filepath.Separator) {
		return nil, fmt.Errorf("%w: spill directory must not be a filesystem root", ErrInvalidPolicy)
	}
	if err := os.MkdirAll(absSpill, 0o700); err != nil {
		return nil, fmt.Errorf("%w: create spill directory: %w", ErrInvalidPolicy, err)
	}
	resolvedSpill, err := filepath.EvalSymlinks(absSpill)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve spill directory: %w", ErrInvalidPolicy, err)
	}
	info, err := os.Stat(resolvedSpill)
	if err != nil {
		return nil, fmt.Errorf("%w: stat spill directory: %w", ErrInvalidPolicy, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: spill path %q is not a directory", ErrInvalidPolicy, resolvedSpill)
	}
	resolvedSpill = filepath.Clean(resolvedSpill)
	if resolvedSpill == string(filepath.Separator) || resolvedSpill == filepath.VolumeName(resolvedSpill)+string(filepath.Separator) {
		return nil, fmt.Errorf("%w: spill directory must not be a filesystem root", ErrInvalidPolicy)
	}
	policy.SpillDir = resolvedSpill
	// Best effort sweep of stale spill logs; SpillPath is never removed while a
	// caller may still read it, so only logs older than spillRetention go.
	pruneExpiredSpillLogs(resolvedSpill, time.Now())

	var cache *toolCache
	if strings.TrimSpace(policy.ToolCacheRoot) != "" {
		cache, err = prepareToolCache(root, policy.ToolCacheRoot, time.Now())
		if err != nil {
			return nil, err
		}
		if cache == nil {
			// A cache root overlapping the worktree falls back to the same
			// environment as an empty ToolCacheRoot.
			policy.ToolCacheRoot = ""
		} else {
			policy.ToolCacheRoot = cache.root
		}
	}
	runner := &Runner{policy: policy, cache: cache}
	if cache != nil {
		runtime.SetFinalizer(runner, (*Runner).finalize)
	}
	return runner, nil
}

// Close releases the shared toolchain cache lock held by the runner and then
// runs the throttled best-effort cache prune. It is safe to call more than once
// and is also invoked by a finalizer when the runner becomes unreachable.
func (r *Runner) Close() error {
	if r == nil {
		return nil
	}
	if r.cache != nil {
		root := r.cache.root
		r.cache.close()
		// Pruning runs here instead of NewRunner so starting a bee never waits
		// for a full cache scan.
		pruneToolCache(root, time.Now(), toolCacheTTL, toolCacheMaxBytes)
	}
	runtime.SetFinalizer(r, nil)
	return nil
}

func (r *Runner) finalize() {
	if r != nil && r.cache != nil {
		r.cache.close()
	}
}

// Policy returns a copy of the normalized runner policy.
func (r *Runner) Policy() Policy {
	policy := r.policy
	policy.ScopePaths = append([]string(nil), r.policy.ScopePaths...)
	policy.AllowedPresets = append([]string(nil), r.policy.AllowedPresets...)
	policy.DeniedPatterns = append([]string(nil), r.policy.DeniedPatterns...)
	return policy
}

// SpillCount returns the total number of spilled streams since creation.
func (r *Runner) SpillCount() int64 {
	return r.spills.Load()
}

// Execute runs args under the runner policy. A policy or validation failure returns an
// error without starting a process; a non-zero process exit is reported via ExitCode.
// Timeouts terminate the whole process group and set TimedOut.
func (r *Runner) Execute(ctx context.Context, args []string, env map[string]string, dir string) (CommandResult, error) {
	start := time.Now()
	result := CommandResult{ExitCode: -1}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.policy.CheckCommand(args); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	// A heavy compile, type check or test takes a slot of the shared heavy
	// execution gate before it starts, so a swarm of agents does not start as
	// many builds as it has bees. A command the gate does not cover, and a
	// process without a gate, pass through here without waiting.
	release, err := r.acquireHeavySlot(ctx, args)
	if err != nil {
		return result, err
	}
	defer release()
	if r.cache != nil {
		if err := r.cache.verify(); err != nil {
			return result, err
		}
		if err := r.cache.touch(time.Now()); err != nil {
			return result, err
		}
	}

	workDir := r.policy.WorktreeRoot
	if strings.TrimSpace(dir) != "" {
		checked, err := r.policy.CheckPath(dir, false)
		if err != nil {
			return result, err
		}
		workDir = checked
	}
	info, err := os.Stat(workDir)
	if err != nil {
		return result, fmt.Errorf("sandbox: stat working directory: %w", err)
	}
	if !info.IsDir() {
		return result, fmt.Errorf("sandbox: working directory %q is not a directory", workDir)
	}

	program, err := resolveProgram(args[0], r.policy)
	if err != nil {
		return result, err
	}
	argv := append([]string(nil), args...)
	argv[0] = program

	isolation, err := newPlatformIsolation(r.policy, program, argv)
	if err != nil {
		return result, err
	}
	defer isolation.cleanup()

	outR, outW, err := os.Pipe()
	if err != nil {
		return result, fmt.Errorf("sandbox: create stdout pipe: %w", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = outR.Close()
		_ = outW.Close()
		return result, fmt.Errorf("sandbox: create stderr pipe: %w", err)
	}
	closeAllPipes := func() {
		_ = outR.Close()
		_ = outW.Close()
		_ = errR.Close()
		_ = errW.Close()
	}

	cmd := exec.Command(program, argv[1:]...)
	cmd.Dir = workDir
	cmd.Env = r.buildEnv(env)
	cmd.Stdin = nil
	cmd.Stdout = outW
	cmd.Stderr = errW
	if err := isolation.wrap(cmd); err != nil {
		closeAllPipes()
		return result, err
	}
	if err := cmd.Start(); err != nil {
		closeAllPipes()
		return result, err
	}
	_ = outW.Close()
	_ = errW.Close()

	outBuf := NewSpillBuffer(r.policy.SpillDir, r.policy.MaxOutputBytes, "workbee-stdout-")
	errBuf := NewSpillBuffer(r.policy.SpillDir, r.policy.MaxOutputBytes, "workbee-stderr-")

	var readers sync.WaitGroup
	readErrs := make(chan error, 2)
	startReader := func(src *os.File, dst *SpillBuffer) {
		readers.Add(1)
		go func() {
			defer readers.Done()
			defer src.Close()
			_, copyErr := io.CopyBuffer(dst, src, make([]byte, 32*1024))
			readErrs <- copyErr
		}()
	}
	startReader(outR, outBuf)
	startReader(errR, errBuf)

	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	runCtx, cancel := context.WithTimeout(ctx, r.policy.DefaultTimeout)
	defer cancel()

	var waitErr error
	var contextErr error
	var setupErr error
	if err := isolation.afterStart(cmd); err != nil {
		setupErr = err
		isolation.terminate(cmd)
		waitErr = <-waitCh
	} else {
		select {
		case waitErr = <-waitCh:
		case <-runCtx.Done():
			select {
			case waitErr = <-waitCh:
			default:
				contextErr = runCtx.Err()
				isolation.terminate(cmd)
				waitErr = <-waitCh
			}
		}
	}

	drainDone := make(chan struct{})
	go func() {
		readers.Wait()
		close(drainDone)
	}()
	forcedClose := false
	select {
	case <-drainDone:
	case <-time.After(2 * time.Second):
		forcedClose = true
		_ = outR.Close()
		_ = errR.Close()
		<-drainDone
	}
	close(readErrs)
	var copyErr error
	for readErr := range readErrs {
		if readErr == nil {
			continue
		}
		if forcedClose && errors.Is(readErr, os.ErrClosed) {
			continue
		}
		if copyErr == nil {
			copyErr = readErr
		}
	}

	outResult, outErr := outBuf.Finish()
	errResult, errErr := errBuf.Finish()
	result.Stdout = outResult.Text
	result.Stderr = errResult.Text
	result.Truncated = outResult.Truncated || errResult.Truncated
	result.SpillPath = outResult.SpillPath
	if result.SpillPath == "" {
		result.SpillPath = errResult.SpillPath
	}
	spilled := 0
	if outResult.Truncated {
		spilled++
	}
	if errResult.Truncated {
		spilled++
	}
	if spilled > 0 {
		r.spills.Add(int64(spilled))
	}
	result.SpillCount = int(r.spills.Load())

	timedOut := contextErr != nil && errors.Is(contextErr, context.DeadlineExceeded)
	exitCode := -1
	oomKilled := false
	runErr := setupErr
	if waitErr == nil {
		if setupErr == nil {
			exitCode = 0
		}
	} else {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
			if contextErr == nil {
				oomKilled = detectOOM(exitErr.ProcessState)
			}
		} else if runErr == nil {
			runErr = waitErr
		}
	}
	if contextErr != nil && errors.Is(contextErr, context.Canceled) && runErr == nil {
		runErr = contextErr
	}
	if copyErr != nil && runErr == nil {
		runErr = fmt.Errorf("sandbox: capture process output: %w", copyErr)
	}
	if outErr != nil && runErr == nil {
		runErr = outErr
	}
	if errErr != nil && runErr == nil {
		runErr = errErr
	}

	result.ExitCode = exitCode
	result.TimedOut = timedOut
	result.OOMKilled = oomKilled
	result.Duration = time.Since(start)
	if isolation.enforcesIsolation() && !r.policy.LocalIPC && exitCode != 0 && !timedOut && !oomKilled {
		if looksLikeSandboxBlockedIPC(result.Stdout + "\n" + result.Stderr) {
			result.SandboxBlockedIPC = true
		}
	}
	return result, runErr
}

func (r *Runner) buildEnv(overrides map[string]string) []string {
	values := make(map[string]string)
	for _, entry := range childenv.Strip(os.Environ()) {
		if key, value, ok := strings.Cut(entry, "="); ok {
			values[key] = value
		}
	}
	values["TMPDIR"] = r.policy.SpillDir
	if runtime.GOOS == "windows" {
		values["TEMP"] = r.policy.SpillDir
		values["TMP"] = r.policy.SpillDir
	}
	if r.cache != nil {
		for key, value := range r.cache.env() {
			values[key] = value
		}
	}
	for key, value := range overrides {
		if key == "" || strings.ContainsAny(key, "=\x00") || childenv.IsSecret(key) {
			continue
		}
		if strings.EqualFold(key, "PATH") {
			continue
		}
		values[key] = value
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		env = append(env, key+"="+values[key])
	}
	return env
}

func resolveProgram(name string, policy Policy) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("%w: executable name is empty", ErrCommandNotAllowed)
	}
	if strings.ContainsAny(name, `/\`) {
		abs, err := filepath.Abs(name)
		if err != nil {
			return "", err
		}
		if err := checkExecutable(abs); err != nil {
			return "", fmt.Errorf("sandbox: executable %q: %w", name, err)
		}
		return abs, nil
	}
	// Resolve bare command names strictly from the trusted host PATH and never
	// from caller-supplied overrides or directories inside the worktree/spill dir.
	pathValue := os.Getenv("PATH")
	for _, dir := range filepath.SplitList(pathValue) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		if isInsideDir(dir, policy.WorktreeRoot) || isInsideDir(dir, policy.SpillDir) {
			continue
		}
		candidates := []string{name}
		if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
			candidates = []string{name + ".exe", name}
		}
		for _, candidate := range candidates {
			full := filepath.Join(dir, candidate)
			if checkExecutable(full) == nil {
				return full, nil
			}
		}
	}
	return "", fmt.Errorf("sandbox: executable %q not found", name)
}

func isInsideDir(path, root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	cleanPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	cleanRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	if resolved, err := resolvePath(cleanPath, 0); err == nil {
		cleanPath = resolved
	}
	if resolved, err := resolvePath(cleanRoot, 0); err == nil {
		cleanRoot = resolved
	}
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

func checkExecutable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("not a regular file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("not executable")
	}
	return nil
}
