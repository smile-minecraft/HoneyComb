package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	// DefaultMaxOutputBytes is the default per-stream capture limit before output spills to disk.
	DefaultMaxOutputBytes = 1 << 20
	// DefaultTimeout is the default command timeout applied by the runner.
	DefaultTimeout = 30 * time.Second
)

var (
	ErrPathOutsideRoot      = errors.New("sandbox: path escapes worktree root")
	ErrPathDenied           = errors.New("sandbox: path matches denied pattern")
	ErrReadOnly             = errors.New("sandbox: policy is read-only")
	ErrScopeViolation       = errors.New("sandbox: path is outside scope paths")
	ErrCommandNotAllowed    = errors.New("sandbox: command is not in allowed presets")
	ErrDangerousCommand     = errors.New("sandbox: dangerous command denied")
	ErrInvalidPolicy        = errors.New("sandbox: invalid policy")
	ErrIsolationUnavailable = errors.New("sandbox: OS isolation is unavailable")
	// ErrToolCacheUnsafe reports a toolchain cache directory that was replaced,
	// linked or pre-populated by something this runner did not create.
	ErrToolCacheUnsafe = errors.New("sandbox: toolchain cache directory is unsafe")
	// ErrLocalIPCUnsupported reports that local IPC access was requested on a
	// platform whose sandbox cannot scope loopback sockets, unix sockets and
	// PTYs to the policy's writable directories.
	ErrLocalIPCUnsupported = errors.New("sandbox: local IPC access is supported only by the macOS seatbelt sandbox")
	// ErrMemoryLimitUnsupported reports that Policy.MaxMemoryBytes cannot be
	// enforced by the sandbox of the current platform, so the limit would be
	// silently ignored instead of failing closed.
	ErrMemoryLimitUnsupported = errors.New("sandbox: memory limit is not enforced by this platform's sandbox")
)

// Role selects the capability level of a sandboxed agent. A reviewer is always read-only.
type Role string

const (
	RoleWorker   Role = "worker"
	RoleReviewer Role = "reviewer"
)

// Valid reports whether the role is a known role.
func (r Role) Valid() bool {
	return r == RoleWorker || r == RoleReviewer
}

// Policy describes filesystem, command, and resource limits for sandboxed execution.
type Policy struct {
	Role            Role
	WorktreeRoot    string
	ScopePaths      []string
	ReadOnly        bool
	AllowedPresets  []string
	DeniedPatterns  []string
	MaxOutputBytes  int
	SpillDir        string
	DefaultTimeout  time.Duration
	MaxMemoryBytes  int64
	AllowUnisolated bool
	// ToolCacheRoot is the per-project parent of toolchain caches (Go, npm,
	// pip, cargo and similar). Empty keeps the host environment's caches.
	ToolCacheRoot string
	// LocalIPC allows loopback TCP/UDP, unix sockets in writable directories
	// and PTYs on macOS seatbelt. It is off by default and can only be set by
	// a workbee CLI flag or a trusted RunSpec, never by tool arguments or
	// repository files. Linux and Windows reject it with
	// ErrLocalIPCUnsupported.
	//
	// The seatbelt rules use the "localhost" host, which matches every address
	// assigned to a local interface rather than only 127.0.0.1, so a listener
	// bound to 0.0.0.0 stays reachable from any machine that can route to this
	// host. LocalIPC is a development and test affordance, not a boundary that
	// keeps services private, and must not be used for untrusted work.
	LocalIPC bool
}

// IsReadOnly reports whether the policy denies writes. Reviewers are always read-only.
func (p Policy) IsReadOnly() bool {
	return p.ReadOnly || p.Role == RoleReviewer
}

// Validate checks policy fields that do not require touching the filesystem.
func (p Policy) Validate() error {
	if p.Role != "" && !p.Role.Valid() {
		return fmt.Errorf("%w: unknown role %q", ErrInvalidPolicy, p.Role)
	}
	if strings.TrimSpace(p.WorktreeRoot) == "" {
		return fmt.Errorf("%w: worktree root is required", ErrInvalidPolicy)
	}
	if strings.ContainsAny(p.WorktreeRoot, "\x00\r\n") {
		return fmt.Errorf("%w: worktree root contains control characters", ErrInvalidPolicy)
	}
	if p.MaxOutputBytes < 0 {
		return fmt.Errorf("%w: max output bytes must not be negative", ErrInvalidPolicy)
	}
	if p.MaxMemoryBytes < 0 {
		return fmt.Errorf("%w: max memory bytes must not be negative", ErrInvalidPolicy)
	}
	if err := validateMemoryLimit(runtime.GOOS, p.MaxMemoryBytes); err != nil {
		return err
	}
	if p.DefaultTimeout < 0 {
		return fmt.Errorf("%w: default timeout must not be negative", ErrInvalidPolicy)
	}
	for _, pattern := range p.ScopePaths {
		if strings.TrimSpace(pattern) == "" || strings.ContainsAny(pattern, "\x00\r\n") {
			return fmt.Errorf("%w: invalid scope pattern %q", ErrInvalidPolicy, pattern)
		}
	}
	for _, pattern := range p.DeniedPatterns {
		if strings.TrimSpace(pattern) == "" || strings.ContainsAny(pattern, "\x00\r\n") {
			return fmt.Errorf("%w: invalid denied pattern %q", ErrInvalidPolicy, pattern)
		}
	}
	for _, preset := range p.AllowedPresets {
		if strings.TrimSpace(preset) == "" || strings.ContainsAny(preset, "\x00\r\n") {
			return fmt.Errorf("%w: invalid allowed preset %q", ErrInvalidPolicy, preset)
		}
	}
	if strings.ContainsAny(p.SpillDir, "\x00\r\n") {
		return fmt.Errorf("%w: spill directory contains control characters", ErrInvalidPolicy)
	}
	if strings.ContainsAny(p.ToolCacheRoot, "\x00\r\n") {
		return fmt.Errorf("%w: tool cache root contains control characters", ErrInvalidPolicy)
	}
	if trimmed := strings.TrimSpace(p.ToolCacheRoot); trimmed != "" {
		cleaned := filepath.Clean(trimmed)
		if cleaned == string(filepath.Separator) || cleaned == filepath.VolumeName(cleaned)+string(filepath.Separator) {
			return fmt.Errorf("%w: tool cache root must not be a filesystem root", ErrInvalidPolicy)
		}
	}
	if err := validateLocalIPC(runtime.GOOS, p.LocalIPC); err != nil {
		return err
	}
	return nil
}

// validateMemoryLimit enforces the platform gate of Policy.MaxMemoryBytes.
// The Linux sandbox helper lowers RLIMIT_AS and the Windows sandbox applies a
// job object memory limit; macOS seatbelt has no memory limit primitive at all,
// so a positive limit was silently ignored and the policy failed open. Reject
// it there instead of running commands with no limit.
func validateMemoryLimit(goos string, maxMemoryBytes int64) error {
	if maxMemoryBytes > 0 && goos == "darwin" {
		return fmt.Errorf("%w: platform %s cannot enforce MaxMemoryBytes", ErrMemoryLimitUnsupported, goos)
	}
	return nil
}

// validateLocalIPC enforces the platform gate of Policy.LocalIPC. Only the
// macOS seatbelt sandbox can confine loopback sockets, unix sockets and PTYs
// to the writable directories; Linux Landlock has no equivalent and Windows
// already refuses to execute without AllowUnisolated.
func validateLocalIPC(goos string, localIPC bool) error {
	if localIPC && goos != "darwin" {
		return fmt.Errorf("%w: platform %s", ErrLocalIPCUnsupported, goos)
	}
	return nil
}

// CheckPath validates path against the policy and returns its canonical absolute path.
// Relative paths are resolved against WorktreeRoot. Symlinks are followed, including
// dangling symlink targets for write checks, so escapes outside the worktree are rejected.
func (p Policy) CheckPath(path string, write bool) (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	if path == "" {
		return "", fmt.Errorf("sandbox: path is empty")
	}
	if strings.IndexByte(path, 0) >= 0 {
		return "", fmt.Errorf("sandbox: path contains a NUL byte")
	}
	if hasParentSegment(path) {
		return "", fmt.Errorf("%w: %q contains a parent traversal segment", ErrPathOutsideRoot, path)
	}

	root, err := canonicalRoot(p.WorktreeRoot)
	if err != nil {
		return "", err
	}
	candidate := path
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	resolved, err := resolvePath(candidate, 0)
	if err != nil {
		return "", fmt.Errorf("sandbox: resolve path %q: %w", path, err)
	}
	if !pathWithinRoot(root, resolved) {
		return "", fmt.Errorf("%w: %q resolves outside %q", ErrPathOutsideRoot, path, root)
	}

	rel, err := relativeInsideRoot(root, resolved)
	if err != nil {
		return "", err
	}
	rel = filepath.ToSlash(rel)
	if pattern, denied := p.matchDenied(rel); denied {
		return "", fmt.Errorf("%w: %q matches %q", ErrPathDenied, path, pattern)
	}
	if write {
		if p.IsReadOnly() {
			return "", fmt.Errorf("%w: %q cannot be modified", ErrReadOnly, path)
		}
		if len(p.ScopePaths) == 0 {
			return "", fmt.Errorf("%w: no scope paths configured for %q", ErrScopeViolation, path)
		}
		if !p.matchScope(root, rel) {
			return "", fmt.Errorf("%w: %q is outside scope paths", ErrScopeViolation, path)
		}
	}
	return resolved, nil
}

// CheckCommand validates a command invocation against preset allowlists, dangerous
// command rules, and read-only constraints.
//
// The preset allowlist constrains the outermost command only. It is not an OS
// boundary: an allowlisted command such as "go test" or "cargo test" can start
// compilers, test binaries and other children, and the sandbox profile allows
// process-exec and mach-lookup for exactly that reason. The allowlist therefore
// carries a deny list of its own (shells, command launchers, find -exec, go
// -exec and -toolexec) rather than pretending those commands cannot run.
func (p Policy) CheckCommand(args []string) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return fmt.Errorf("%w: empty command", ErrCommandNotAllowed)
	}
	if p.Role != "" && !p.Role.Valid() {
		return fmt.Errorf("%w: unknown role %q", ErrInvalidPolicy, p.Role)
	}
	for _, arg := range args {
		if strings.IndexByte(arg, 0) >= 0 {
			return fmt.Errorf("%w: argument contains a NUL byte", ErrDangerousCommand)
		}
	}

	program := commandBase(args[0])
	if program == "" {
		return fmt.Errorf("%w: empty program", ErrCommandNotAllowed)
	}
	key := strings.TrimSuffix(program, ".exe")
	if isForbiddenShell(key) {
		return fmt.Errorf("%w: shell invocation is not allowed (%q)", ErrDangerousCommand, args[0])
	}
	if err := p.checkDangerous(key, args[1:]); err != nil {
		return err
	}
	if !p.presetAllowed(args) {
		return fmt.Errorf("%w: %q", ErrCommandNotAllowed, args[0])
	}
	if p.IsReadOnly() {
		if err := checkReadOnlyCommand(key, args[1:]); err != nil {
			return err
		}
	}
	return nil
}

func canonicalRoot(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("%w: worktree root is required", ErrInvalidPolicy)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("sandbox: resolve worktree root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("sandbox: resolve worktree root: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("sandbox: stat worktree root: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("sandbox: worktree root %q is not a directory", resolved)
	}
	return filepath.Clean(resolved), nil
}

// resolvePath resolves a path that may not exist yet. Existing prefixes are resolved
// with filepath.EvalSymlinks, symlinks found at the path or its parents are expanded
// manually so dangling links resolve to their target, and missing suffixes are appended.
func resolvePath(path string, depth int) (string, error) {
	if depth > 64 {
		return "", fmt.Errorf("too many symlink levels")
	}
	abs := filepath.Clean(path)
	cur := abs
	var rest []string
	for {
		info, err := os.Lstat(cur)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				target, linkErr := os.Readlink(cur)
				if linkErr != nil {
					return "", linkErr
				}
				if !filepath.IsAbs(target) {
					target = filepath.Join(filepath.Dir(cur), target)
				}
				for i := len(rest) - 1; i >= 0; i-- {
					target = filepath.Join(target, rest[i])
				}
				return resolvePath(target, depth+1)
			}
			resolved, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return "", evalErr
			}
			for i := len(rest) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, rest[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		rest = append(rest, filepath.Base(cur))
		cur = parent
	}
}

func hasParentSegment(path string) bool {
	for _, segment := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if segment == ".." {
			return true
		}
	}
	return false
}

func comparablePath(value string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(value)
	}
	return value
}

func pathWithinRoot(root, candidate string) bool {
	rel, err := filepath.Rel(comparablePath(root), comparablePath(candidate))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func relativeInsideRoot(root, candidate string) (string, error) {
	rel, err := filepath.Rel(comparablePath(root), comparablePath(candidate))
	if err != nil {
		return "", fmt.Errorf("%w: relate %q to %q: %v", ErrPathOutsideRoot, candidate, root, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: %q resolves outside %q", ErrPathOutsideRoot, candidate, root)
	}
	// Preserve original casing by trimming the root prefix directly when possible.
	if len(candidate) > len(root) && candidate[:len(root)] == root {
		trimmed := strings.TrimPrefix(candidate[len(root):], string(filepath.Separator))
		if trimmed != "" {
			return trimmed, nil
		}
	}
	return rel, nil
}

func normalizePattern(pattern string) string {
	pat := strings.ReplaceAll(strings.TrimSpace(pattern), "\\", "/")
	pat = strings.TrimLeft(pat, "/")
	for strings.HasPrefix(pat, "./") {
		pat = strings.TrimPrefix(pat, "./")
	}
	if strings.HasSuffix(pat, "/") {
		pat += "**"
	}
	return pat
}

func (p Policy) matchDenied(rel string) (string, bool) {
	for _, raw := range p.DeniedPatterns {
		pat := normalizePattern(raw)
		if pat == "" {
			continue
		}
		if strings.Contains(pat, "/") {
			if matchGlob(pat, rel) {
				return raw, true
			}
			continue
		}
		if matchSegment(pat, baseName(rel)) {
			return raw, true
		}
	}
	return "", false
}

// PathInScope reports whether rel matches at least one scope pattern when
// both are interpreted relative to root. It is the single scope matcher shared
// by sandbox file checks and guarded publishing: "**" spans directories, "*"
// and "?" stay inside one segment, a trailing slash means the whole subtree,
// a pattern without wildcards covers the path itself and everything below it,
// and an absolute pattern is resolved under root while anything outside root
// never matches. Backslashes in patterns are separators on every platform;
// backslashes in rel are separators only on Windows.
func PathInScope(root string, scopes []string, rel string) bool {
	if rel == "" || strings.IndexByte(rel, 0) >= 0 {
		return false
	}
	target := strings.TrimLeft(filepath.ToSlash(rel), "/")
	if target == "" {
		return false
	}
	canonical := ""
	if strings.TrimSpace(root) != "" {
		if resolved, err := canonicalRoot(root); err == nil {
			canonical = resolved
		}
	}
	for _, raw := range scopes {
		pattern, ok := normalizeScopePattern(canonical, raw)
		if !ok {
			continue
		}
		if matchScopePattern(pattern, target) {
			return true
		}
	}
	return false
}

// matchScopePattern applies a normalized scope pattern to a relative path.
func matchScopePattern(pattern, target string) bool {
	if matchGlob(pattern, target) {
		return true
	}
	// A pattern without wildcards names a path and covers that path itself
	// plus everything below it, so "workbee" and "workbee/" behave the same.
	if strings.ContainsAny(pattern, "*?") {
		return false
	}
	return matchGlob(pattern+"/**", target)
}

func (p Policy) matchScope(root, rel string) bool {
	return PathInScope(root, p.ScopePaths, rel)
}

func normalizeScopePattern(root, raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.IndexByte(trimmed, 0) >= 0 {
		return "", false
	}
	if filepath.IsAbs(trimmed) {
		if root == "" {
			return "", false
		}
		resolved, err := resolvePath(filepath.Clean(trimmed), 0)
		if err != nil {
			return "", false
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil {
			return "", false
		}
		rel = filepath.ToSlash(rel)
		if rel == ".." || strings.HasPrefix(rel, "../") {
			return "", false
		}
		trimmed = rel
	}
	pat := strings.ReplaceAll(trimmed, "\\", "/")
	for strings.HasPrefix(pat, "./") {
		pat = strings.TrimPrefix(pat, "./")
	}
	if strings.HasSuffix(pat, "/") {
		pat += "**"
	}
	if pat == "" {
		return "", false
	}
	return pat, true
}

func matchGlob(pattern, name string) bool {
	// Patterns may be written with Windows separators on any platform. A target
	// path may not: on macOS and Linux a backslash is an ordinary file name
	// character, so "src\secret.txt" in the repository root must never match a
	// "src/**" scope. filepath.ToSlash converts backslashes on Windows only.
	pat := strings.TrimPrefix(strings.ReplaceAll(pattern, "\\", "/"), "./")
	target := strings.TrimPrefix(filepath.ToSlash(name), "./")
	return matchSegments(strings.Split(pat, "/"), strings.Split(target, "/"))
}

func matchSegments(pattern, name []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			for len(pattern) > 1 && pattern[1] == "**" {
				pattern = pattern[1:]
			}
			if len(pattern) == 1 {
				return true
			}
			for i := 0; i <= len(name); i++ {
				if matchSegments(pattern[1:], name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		if !matchSegment(pattern[0], name[0]) {
			return false
		}
		pattern = pattern[1:]
		name = name[1:]
	}
	return len(name) == 0
}

// matchSegment matches a single path segment or argv token where '*' matches any
// sequence of bytes and '?' matches exactly one byte.
func matchSegment(pattern, name string) bool {
	pi, ni := 0, 0
	star := -1
	mark := 0
	for ni < len(name) {
		switch {
		case pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == name[ni]):
			pi++
			ni++
		case pi < len(pattern) && pattern[pi] == '*':
			star = pi
			mark = ni
			pi++
		case star >= 0:
			pi = star + 1
			mark++
			ni = mark
		default:
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

// baseName returns the last path segment. A backslash is an ordinary file
// name character outside Windows, so "foo\\.env" is one root level file name
// instead of a path inside a directory called "foo".
func baseName(path string) string {
	if idx := strings.LastIndexByte(path, '/'); idx >= 0 {
		return path[idx+1:]
	}
	return path
}

func commandBase(arg string) string {
	// Commands are matched by name against the deny list, so both separators
	// count on every platform: C:\Windows\System32\cmd.exe is cmd.exe.
	return strings.ToLower(baseName(strings.ReplaceAll(strings.TrimSpace(arg), "\\", "/")))
}

func isForbiddenShell(program string) bool {
	switch program {
	case "sh", "bash", "zsh", "dash", "fish", "ksh", "csh", "tcsh", "ash", "pwsh", "powershell", "cmd":
		return true
	}
	return false
}

func (p Policy) checkDangerous(program string, args []string) error {
	switch program {
	case "sudo", "su", "doas", "pkexec":
		return fmt.Errorf("%w: privilege escalation command %q", ErrDangerousCommand, program)
	case "env", "xargs", "timeout", "nohup", "setsid", "command", "exec", "eval",
		"nice", "stdbuf", "chroot", "nsenter", "unshare", "watch":
		return fmt.Errorf("%w: command launcher %q is not allowed", ErrDangerousCommand, program)
	case "rm":
		return p.checkRM(args)
	case "git":
		return p.checkGitDangerous(args)
	case "gh":
		return p.checkGHDangerous(args)
	case "find":
		for _, arg := range args {
			switch arg {
			case "-exec", "-execdir", "-ok", "-okdir", "-delete":
				return fmt.Errorf("%w: find action %q is not allowed", ErrDangerousCommand, arg)
			}
		}
	case "chmod", "chown":
		if len(args) > 0 {
			for _, arg := range args[1:] {
				if isDangerousSystemTarget(arg) {
					return fmt.Errorf("%w: %s on system path %q", ErrDangerousCommand, program, arg)
				}
			}
		}
	case "go":
		return checkGoDangerous(args)
	case "format", "diskpart", "shutdown", "reboot", "halt", "poweroff", "mkfs":
		return fmt.Errorf("%w: system command %q is not allowed", ErrDangerousCommand, program)
	}
	if strings.HasPrefix(program, "mkfs.") {
		return fmt.Errorf("%w: system command %q is not allowed", ErrDangerousCommand, program)
	}
	return nil
}

// checkGoDangerous rejects the go flags that run an arbitrary program the
// preset allowlist never approved. An allowlist entry such as "go test" covers
// every argument after the matched tokens, so "go test -exec /bin/sh" would
// otherwise escape the allowlist entirely: -exec and -toolexec both execute the
// program they name instead of the go toolchain.
func checkGoDangerous(args []string) error {
	for _, arg := range args {
		flag := arg
		if !strings.HasPrefix(flag, "-") {
			continue
		}
		if idx := strings.IndexByte(flag, '='); idx >= 0 {
			flag = flag[:idx]
		}
		switch strings.TrimLeft(flag, "-") {
		case "exec", "toolexec":
			return fmt.Errorf("%w: go flag %q runs an arbitrary program", ErrDangerousCommand, arg)
		}
	}
	return nil
}

func (p Policy) checkRM(args []string) error {
	for _, arg := range args {
		if arg == "--no-preserve-root" {
			return fmt.Errorf("%w: rm --no-preserve-root is not allowed", ErrDangerousCommand)
		}
	}
	afterDoubleDash := false
	for _, arg := range args {
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") && len(arg) > 1 {
			continue
		}
		if p.dangerousRMTarget(arg) {
			return fmt.Errorf("%w: rm target %q is outside the worktree", ErrDangerousCommand, arg)
		}
	}
	return nil
}

func (p Policy) dangerousRMTarget(target string) bool {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return false
	}
	if trimmed == "/" || strings.HasPrefix(trimmed, "/*") {
		return true
	}
	if isHomeTarget(trimmed) {
		return true
	}
	cleaned := filepath.ToSlash(filepath.Clean(trimmed))
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return true
	}
	if filepath.IsAbs(trimmed) {
		root := ""
		if strings.TrimSpace(p.WorktreeRoot) != "" {
			if canonical, err := canonicalRoot(p.WorktreeRoot); err == nil {
				root = canonical
			}
		}
		if root == "" {
			return true
		}
		candidate := filepath.Clean(trimmed)
		if resolved, err := resolvePath(candidate, 0); err == nil {
			candidate = resolved
		}
		return !pathWithinRoot(root, candidate)
	}
	return false
}

func isHomeTarget(target string) bool {
	if target == "~" || strings.HasPrefix(target, "~/") || strings.HasPrefix(target, "~\\") {
		return true
	}
	for _, prefix := range []string{"$HOME", "${HOME}"} {
		if target == prefix || strings.HasPrefix(target, prefix+"/") || strings.HasPrefix(target, prefix+`\`) {
			return true
		}
	}
	return false
}

func isDangerousSystemTarget(target string) bool {
	cleaned := filepath.ToSlash(filepath.Clean(target))
	if cleaned == "/" || strings.HasPrefix(cleaned, "/*") || isHomeTarget(target) {
		return true
	}
	return false
}

func (p Policy) checkGitDangerous(args []string) error {
	for _, arg := range args {
		name := arg
		if idx := strings.IndexByte(arg, '='); idx >= 0 {
			name = arg[:idx]
		}
		switch name {
		case "-c", "-C", "--git-dir", "--work-tree", "--namespace", "--exec-path", "--config-env", "--upload-pack", "--receive-pack", "--ext-diff":
			return fmt.Errorf("%w: git option %q is not allowed", ErrDangerousCommand, name)
		}
	}
	sub, rest := splitGitSubcommand(args)
	switch sub {
	case "push":
		for _, arg := range rest {
			if arg == "--force" || arg == "-f" || arg == "--force-with-lease" ||
				strings.HasPrefix(arg, "--force-with-lease=") || arg == "--force-if-includes" ||
				arg == "--mirror" || arg == "--delete" || arg == "-d" || arg == "--prune" ||
				strings.HasPrefix(arg, ":") {
				return fmt.Errorf("%w: forced or destructive git push is not allowed", ErrDangerousCommand)
			}
			if strings.HasPrefix(arg, "--") {
				continue
			}
			if strings.HasPrefix(arg, "-") && strings.ContainsAny(arg[1:], "fd") {
				return fmt.Errorf("%w: forced or destructive git push is not allowed", ErrDangerousCommand)
			}
			if strings.HasPrefix(arg, "+") {
				return fmt.Errorf("%w: force refspec in git push is not allowed", ErrDangerousCommand)
			}
		}
	case "reset":
		for _, arg := range rest {
			if arg == "--hard" {
				return fmt.Errorf("%w: git reset --hard is not allowed", ErrDangerousCommand)
			}
		}
	}
	return nil
}

func splitGitSubcommand(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return args[i+1], args[i+2:]
			}
			return "", nil
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return arg, args[i+1:]
	}
	return "", nil
}

func (p Policy) checkGHDangerous(args []string) error {
	positional := make([]string, 0, 3)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-R" || arg == "--repo" || arg == "--hostname" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		positional = append(positional, arg)
		if len(positional) == 3 {
			break
		}
	}
	if len(positional) >= 2 && positional[0] == "pr" && positional[1] == "merge" {
		return fmt.Errorf("%w: gh pr merge is not allowed", ErrDangerousCommand)
	}
	if len(positional) >= 2 && positional[0] == "repo" && positional[1] == "delete" {
		return fmt.Errorf("%w: gh repo delete is not allowed", ErrDangerousCommand)
	}
	return nil
}

func (p Policy) presetAllowed(args []string) bool {
	for _, entry := range p.AllowedPresets {
		if matchPresetEntry(entry, args) {
			return true
		}
	}
	return false
}

func matchPresetEntry(entry string, args []string) bool {
	tokens := strings.Fields(entry)
	if len(tokens) == 0 || len(args) == 0 {
		return false
	}
	for i, token := range tokens {
		if token == "*" && i == len(tokens)-1 {
			return true
		}
		if i >= len(args) {
			return false
		}
		if !matchPresetToken(token, args[i]) {
			return false
		}
	}
	return true
}

func matchPresetToken(token, arg string) bool {
	if runtime.GOOS == "windows" {
		token = strings.TrimSuffix(strings.ToLower(token), ".exe")
		arg = strings.TrimSuffix(strings.ToLower(arg), ".exe")
	}
	return matchSegment(token, arg)
}

func checkReadOnlyCommand(program string, args []string) error {
	switch program {
	case "git":
		return checkReadOnlyGit(args)
	case "go":
		return checkReadOnlyGo(args)
	case "cargo":
		return checkReadOnlyCargo(args)
	case "blood":
		return checkReadOnlyBlood(args)
	case "npm", "pnpm", "yarn", "bun":
		return checkReadOnlyJS(program, args)
	case "npx", "bunx":
		return checkReadOnlyRunner(args)
	case "rm", "rmdir", "mv", "cp", "touch", "mkdir", "chmod", "chown", "ln", "tee", "truncate", "shred", "install", "patch":
		return fmt.Errorf("%w: command %q modifies files", ErrReadOnly, program)
	case "sed", "perl", "ruby":
		if hasInPlaceFlag(args) {
			return fmt.Errorf("%w: in-place editing with %q is not allowed", ErrReadOnly, program)
		}
	}
	return checkReadOnlyToolchain(program, args)
}

func hasInPlaceFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--in-place" || strings.HasPrefix(arg, "--in-place=") {
			return true
		}
		if len(arg) > 1 && arg[0] == '-' && arg[1] != '-' && strings.ContainsRune(arg[1:], 'i') {
			return true
		}
	}
	return false
}

func checkReadOnlyGit(args []string) error {
	sub, rest := splitGitSubcommand(args)
	if sub == "" {
		return nil
	}
	for _, arg := range rest {
		if arg == "--output" || strings.HasPrefix(arg, "--output=") {
			return readOnlySubcommandError("git " + sub + " --output")
		}
	}
	switch sub {
	case "status", "diff", "log", "show", "rev-parse", "ls-files", "ls-tree",
		"blame", "grep", "describe", "show-ref", "shortlog", "cat-file",
		"diff-tree", "merge-base", "name-rev", "for-each-ref", "rev-list",
		"symbolic-ref", "check-ignore", "check-attr", "count-objects", "fsck",
		"whatchanged", "help", "version":
		return nil
	case "branch":
		return checkGitBranch(rest)
	case "tag":
		return checkGitTag(rest)
	case "remote":
		return checkGitRemote(rest)
	case "stash":
		return checkGitStash(rest)
	case "config":
		return checkGitConfig(rest)
	case "worktree":
		if len(rest) == 0 || rest[0] != "list" {
			return readOnlySubcommandError("git worktree")
		}
		return nil
	case "reflog":
		for _, arg := range rest {
			if arg == "expire" || arg == "delete" || arg == "drop" {
				return readOnlySubcommandError("git reflog")
			}
		}
		return nil
	default:
		return readOnlySubcommandError("git " + sub)
	}
}

func readOnlySubcommandError(label string) error {
	return fmt.Errorf("%w: %q is not a read-only subcommand", ErrReadOnly, label)
}

func checkGitBranch(args []string) error {
	mutatingLong := map[string]bool{
		"--delete": true, "--move": true, "--copy": true, "--force": true,
		"--set-upstream-to": true, "--unset-upstream": true, "--edit-description": true,
		"--create-reflog": true, "--track": true, "--no-track": true, "--recurse-submodules": true,
	}
	valueLong := map[string]bool{
		"--contains": true, "--no-contains": true, "--merged": true, "--no-merged": true,
		"--points-at": true, "--sort": true, "--format": true, "--column": true,
	}
	listMode := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) && !listMode {
				return readOnlySubcommandError("git branch")
			}
			continue
		}
		if strings.HasPrefix(arg, "--") {
			name := arg
			hasValue := false
			if idx := strings.IndexByte(arg, '='); idx >= 0 {
				name = arg[:idx]
				hasValue = true
			}
			if mutatingLong[name] {
				return readOnlySubcommandError("git branch " + name)
			}
			if name == "--list" {
				listMode = true
			}
			if valueLong[name] && !hasValue {
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flags := arg[1:]
			if strings.ContainsAny(flags, "dDmMcCutf") {
				return readOnlySubcommandError("git branch " + arg)
			}
			if strings.ContainsRune(flags, 'l') {
				listMode = true
			}
			continue
		}
		if !listMode {
			return readOnlySubcommandError("git branch " + arg)
		}
	}
	return nil
}

func checkGitTag(args []string) error {
	mutatingLong := map[string]bool{
		"--annotate": true, "--sign": true, "--local-user": true, "--delete": true,
		"--force": true, "--message": true, "--file": true, "--edit": true, "--cleanup": true,
	}
	valueLong := map[string]bool{
		"--contains": true, "--no-contains": true, "--merged": true, "--no-merged": true,
		"--points-at": true, "--sort": true, "--format": true, "--column": true,
	}
	listMode := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) && !listMode {
				return readOnlySubcommandError("git tag")
			}
			continue
		}
		if strings.HasPrefix(arg, "--") {
			name := arg
			hasValue := false
			if idx := strings.IndexByte(arg, '='); idx >= 0 {
				name = arg[:idx]
				hasValue = true
			}
			if mutatingLong[name] {
				return readOnlySubcommandError("git tag " + name)
			}
			if name == "--list" {
				listMode = true
			}
			if valueLong[name] && !hasValue {
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flags := arg[1:]
			afterCountFlag := false
			for _, flag := range flags {
				switch {
				case flag == 'l':
					listMode = true
					afterCountFlag = false
				case flag == 'n':
					listMode = true
					afterCountFlag = true
				case afterCountFlag && flag >= '0' && flag <= '9':
				default:
					return readOnlySubcommandError("git tag " + arg)
				}
			}
			continue
		}
		if !listMode {
			return readOnlySubcommandError("git tag " + arg)
		}
	}
	return nil
}

func checkGitRemote(args []string) error {
	if len(args) == 0 {
		return nil
	}
	sub := args[0]
	if strings.HasPrefix(sub, "-") {
		for _, arg := range args {
			if arg != "-v" && arg != "--verbose" {
				return readOnlySubcommandError("git remote " + arg)
			}
		}
		return nil
	}
	if sub == "show" || sub == "get-url" {
		return nil
	}
	return readOnlySubcommandError("git remote " + sub)
}

func checkGitStash(args []string) error {
	if len(args) == 0 {
		return readOnlySubcommandError("git stash")
	}
	if args[0] == "list" || args[0] == "show" {
		return nil
	}
	return readOnlySubcommandError("git stash " + args[0])
}

func checkGitConfig(args []string) error {
	mutating := map[string]bool{
		"--unset": true, "--unset-all": true, "--replace-all": true, "--add": true,
		"--edit": true, "-e": true, "--remove-section": true, "--rename-section": true,
	}
	positional := 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional += len(args) - i - 1
			break
		}
		if strings.HasPrefix(arg, "--") {
			name := arg
			if idx := strings.IndexByte(arg, '='); idx >= 0 {
				name = arg[:idx]
			}
			if mutating[name] {
				return readOnlySubcommandError("git config " + name)
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			if strings.ContainsRune(arg[1:], 'e') {
				return readOnlySubcommandError("git config " + arg)
			}
			continue
		}
		positional++
	}
	if positional > 1 {
		return readOnlySubcommandError("git config <key> <value>")
	}
	return nil
}

func checkReadOnlyGo(args []string) error {
	if len(args) == 0 {
		return nil
	}
	sub := args[0]
	if strings.HasPrefix(sub, "-") {
		return readOnlySubcommandError("go " + sub)
	}
	switch sub {
	case "test":
		for _, arg := range args[1:] {
			if arg == "-c" || arg == "-o" || strings.HasPrefix(arg, "-o=") {
				return readOnlySubcommandError("go test " + arg)
			}
		}
		return nil
	case "vet", "list", "version", "doc", "help":
		return nil
	case "env":
		for _, arg := range args[1:] {
			if arg == "-w" || arg == "-u" || strings.HasPrefix(arg, "-w=") || strings.HasPrefix(arg, "-u=") {
				return readOnlySubcommandError("go env " + arg)
			}
		}
		return nil
	default:
		return readOnlySubcommandError("go " + sub)
	}
}

func checkReadOnlyCargo(args []string) error {
	if len(args) == 0 {
		return nil
	}
	sub := args[0]
	if sub == "--version" || sub == "-V" || sub == "--help" || sub == "-h" {
		return nil
	}
	if strings.HasPrefix(sub, "-") {
		return readOnlySubcommandError("cargo " + sub)
	}
	switch sub {
	case "test", "check", "clippy", "metadata", "tree", "version", "help":
		return nil
	case "fmt":
		for _, arg := range args[1:] {
			if arg == "--check" {
				return nil
			}
		}
		return readOnlySubcommandError("cargo fmt without --check")
	default:
		return readOnlySubcommandError("cargo " + sub)
	}
}

// checkReadOnlyBlood covers what a Blood project is read and verified with: the
// type check, the tests, the lints, and the map and source of its symbols. A
// flag that rewrites files, updates snapshots or writes a trace is refused, and
// so is every other verb.
func checkReadOnlyBlood(args []string) error {
	if len(args) == 0 {
		return nil
	}
	verb := args[0]
	switch verb {
	case "--version", "-V", "--help", "-h":
		return nil
	case "check", "test", "lint", "map", "show", "guide":
	default:
		return readOnlySubcommandError("blood " + verb)
	}
	for _, arg := range args[1:] {
		flag, _, _ := strings.Cut(arg, "=")
		switch flag {
		case "--fix", "--update", "--self-profile-trace":
			return readOnlySubcommandError("blood " + verb + " " + flag)
		}
	}
	return nil
}

func checkReadOnlyJS(program string, args []string) error {
	if len(args) == 0 {
		return nil
	}
	sub := args[0]
	switch sub {
	case "test", "t":
		return nil
	case "run", "run-script":
		if program == "bun" && sub != "run" {
			return readOnlySubcommandError(program + " " + sub)
		}
		return checkJSRunScript(args[1:])
	case "ls", "list":
		if program == "npm" || program == "yarn" || program == "pnpm" {
			return nil
		}
	}
	return readOnlySubcommandError(program + " " + sub)
}

func checkJSRunScript(args []string) error {
	script := ""
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		script = arg
		break
	}
	if script == "" {
		return readOnlySubcommandError("run without a script")
	}
	switch script {
	case "test", "lint", "typecheck", "type-check", "check", "verify", "format:check":
		return nil
	}
	if strings.HasPrefix(script, "test:") || strings.HasPrefix(script, "test-") || strings.HasPrefix(script, "lint:") {
		return nil
	}
	return readOnlySubcommandError("run " + script)
}

func checkReadOnlyRunner(args []string) error {
	toolIndex := -1
	for i, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		toolIndex = i
		break
	}
	if toolIndex < 0 {
		return readOnlySubcommandError("package runner without a tool")
	}
	tool := args[toolIndex]
	if idx := strings.IndexByte(tool, '@'); idx > 0 {
		tool = tool[:idx]
	}
	rest := args[toolIndex+1:]
	switch tool {
	case "tsc", "tsgo":
		for _, arg := range rest {
			if arg == "--noEmit" {
				return nil
			}
		}
		return readOnlySubcommandError(tool + " without --noEmit")
	case "prettier":
		for _, arg := range rest {
			if arg == "--check" || arg == "-c" {
				return nil
			}
		}
		return readOnlySubcommandError("prettier without --check")
	case "eslint", "biome":
		for _, arg := range rest {
			switch {
			case arg == "--fix", arg == "--write", arg == "--apply", arg == "--apply-unsafe":
				return readOnlySubcommandError(tool + " " + arg)
			case strings.HasPrefix(arg, "--fix=") || strings.HasPrefix(arg, "--write="):
				return readOnlySubcommandError(tool + " " + arg)
			}
		}
		return nil
	case "vitest", "jest":
		for _, arg := range rest {
			if arg == "-u" || arg == "--update" || arg == "--updateSnapshot" || arg == "--update-snapshot" {
				return readOnlySubcommandError(tool + " " + arg)
			}
		}
		return nil
	default:
		return readOnlySubcommandError("runner tool " + tool)
	}
}
