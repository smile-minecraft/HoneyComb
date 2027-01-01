//go:build darwin

package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
)

const sandboxExecPath = "/usr/bin/sandbox-exec"

var (
	probeOnce sync.Once
	probeErr  error
)

// Probe checks that sandbox-exec can apply a Seatbelt profile in this environment.
// Nested Seatbelt execution is not always permitted, so callers can degrade to
// process-group supervision when Probe reports an error.
func Probe() error {
	probeOnce.Do(func() {
		probeErr = probeSeatbelt()
	})
	return probeErr
}

func probeSeatbelt() error {
	if _, err := os.Stat(sandboxExecPath); err != nil {
		return fmt.Errorf("sandbox: %s is unavailable: %w", sandboxExecPath, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const profile = "(version 1)\n(deny default)\n(allow process-exec)\n(allow process-fork)\n(allow sysctl-read)\n(allow mach-lookup)\n(allow file-read*)\n"
	cmd := exec.CommandContext(ctx, sandboxExecPath, "-p", profile, "/usr/bin/true")
	cmd.Env = childenv.Strip(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("sandbox: seatbelt probe failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// BuildSeatbeltProfile renders a deny-by-default Seatbelt profile for p. Read-only
// policies deny all file writes; writable policies allow writes only beneath the
// canonical worktree root and spill directory. A policy with ToolCacheRoot also
// allows writes to the per-project toolchain cache leaves, including for read-only
// reviewer policies.
//
// Reads are not global. File contents stay readable only below the worktree
// root, the spill directory, the toolchain cache leaves, the host system tool
// directories and the host toolchain cache directories named by
// seatbeltHomeReadPaths, while path metadata stays readable so tools can
// resolve paths. The root directory itself stays readable as a literal: dyld
// reads it while it loads a process, and a denied root aborts every sandboxed
// command with SIGABRT. The sensitive home paths named by
// seatbeltSensitiveHomePaths (SSH, cloud and registry credentials, agent
// configuration and keychains) are denied after those allows, so credentials
// stay unreadable even when the worktree or a cache root covers them.
//
// Process execution and mach-lookup stay allowed on purpose: an allowlisted
// build command must start compilers, test binaries and the XPC services dyld
// and libSystem use. The preset allowlist therefore constrains the outermost
// command only and is not an OS boundary against a command that execs something
// else; CheckCommand's deny list covers the known exec-style flags.
//
// When p.LocalIPC is set the profile additionally allows loopback TCP/UDP
// binding, inbound and outbound connections, unix sockets below the writable
// directories and PTYs. Seatbelt's "localhost" host matches every address
// assigned to a local interface, not only 127.0.0.1, and adding a remote-ip
// filter to network-inbound makes bind fail with EPERM even on loopback, so
// these rules cannot exclude other machines that can route to a 0.0.0.0
// listener; LocalIPC is for local tests only. Validate rejects LocalIPC on
// platforms other than macOS.
func BuildSeatbeltProfile(p Policy) (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	root, err := canonicalRoot(p.WorktreeRoot)
	if err != nil {
		return "", err
	}
	cacheLeaves, err := existingToolCacheLeafDirs(p)
	if err != nil {
		return "", err
	}
	var writeDirs []string
	if p.IsReadOnly() {
		if p.SpillDir != "" {
			spillPath, spillErr := profilePath(p.SpillDir)
			if spillErr != nil {
				return "", spillErr
			}
			if !isInsideDir(spillPath, p.WorktreeRoot) {
				writeDirs = append(writeDirs, spillPath)
			}
		}
		writeDirs = append(writeDirs, cacheLeaves...)
	} else {
		writeDirs = append(writeDirs, root)
		if strings.TrimSpace(p.SpillDir) != "" {
			spillPath, spillErr := profilePath(p.SpillDir)
			if spillErr != nil {
				return "", spillErr
			}
			if spillPath != root {
				writeDirs = append(writeDirs, spillPath)
			}
		}
		writeDirs = append(writeDirs, cacheLeaves...)
	}
	writeLiterals, err := seatbeltLiterals(writeDirs)
	if err != nil {
		return "", err
	}
	readDirs, readFiles, readDenies, err := seatbeltReadScope(p, root, cacheLeaves)
	if err != nil {
		return "", err
	}
	readLiterals, err := seatbeltLiterals(readDirs)
	if err != nil {
		return "", err
	}
	fileLiterals, err := seatbeltLiterals(readFiles)
	if err != nil {
		return "", err
	}
	denyLiterals, err := seatbeltLiterals(readDenies)
	if err != nil {
		return "", err
	}

	var profile strings.Builder
	profile.WriteString("(version 1)\n")
	profile.WriteString("(deny default)\n")
	// (allow process-exec) and (allow mach-lookup) are deliberate holes: an
	// allowlisted build command (go test, cargo test, npm run, ./gradlew) has
	// to start compilers, test binaries and the XPC services dyld and libSystem
	// talk to. The preset allowlist only constrains the outermost command, so
	// it is not an OS boundary once a command runs; the command deny list in
	// CheckCommand (shells, launchers, find -exec, go -exec/-toolexec) is what
	// keeps those programs out.
	profile.WriteString("(allow process-exec)\n")
	profile.WriteString("(allow process-fork)\n")
	profile.WriteString("(allow signal (target same-sandbox))\n")
	profile.WriteString("(allow sysctl-read)\n")
	profile.WriteString("(allow mach-lookup)\n")
	// Resolving a path stats its parents, so metadata stays readable globally
	// while file contents are limited to the scope below.
	profile.WriteString("(allow file-read-metadata)\n")
	if len(readLiterals) > 0 || len(fileLiterals) > 0 {
		profile.WriteString("(allow file-read*")
		for _, literal := range readLiterals {
			profile.WriteString(" (subpath \"")
			profile.WriteString(literal)
			profile.WriteString("\")")
		}
		for _, literal := range fileLiterals {
			profile.WriteString(" (literal \"")
			profile.WriteString(literal)
			profile.WriteString("\")")
		}
		// dyld reads the root directory itself while it loads a process, and a
		// denied root makes every sandboxed command abort with SIGABRT. The root
		// literal stays readable; contents below it are still limited to the
		// subpaths above.
		profile.WriteString(" (literal \"/\")")
		profile.WriteString(")\n")
	}
	// Seatbelt is last-match-wins, so the sensitive home deny rules follow the
	// read allows and win over any worktree or cache root that covers them.
	for _, literal := range denyLiterals {
		profile.WriteString("(deny file-read* (subpath \"")
		profile.WriteString(literal)
		profile.WriteString("\"))\n")
	}
	profile.WriteString("(deny network*)\n")
	if p.LocalIPC {
		profile.WriteString("(allow network-bind (local ip \"localhost:*\"))\n")
		profile.WriteString("(allow network-inbound (local ip \"localhost:*\"))\n")
		profile.WriteString("(allow network-outbound (remote ip \"localhost:*\"))\n")
		for _, literal := range writeLiterals {
			profile.WriteString("(allow network-bind (subpath \"")
			profile.WriteString(literal)
			profile.WriteString("\"))\n")
			profile.WriteString("(allow network-outbound (subpath \"")
			profile.WriteString(literal)
			profile.WriteString("\"))\n")
		}
	}
	if p.IsReadOnly() {
		profile.WriteString("(deny file-write*)\n")
		profile.WriteString("(allow file-write-data (literal \"/dev/null\"))\n")
		for _, literal := range writeLiterals {
			profile.WriteString("(allow file-write* (subpath \"")
			profile.WriteString(literal)
			profile.WriteString("\"))\n")
		}
	} else {
		profile.WriteString("(allow file-write-data (literal \"/dev/null\"))\n")
		profile.WriteString("(allow file-write*")
		for _, literal := range writeLiterals {
			profile.WriteString(" (subpath \"")
			profile.WriteString(literal)
			profile.WriteString("\")")
		}
		profile.WriteString(")\n")
	}
	if p.LocalIPC {
		profile.WriteString("(allow file-write-data file-ioctl (literal \"/dev/ptmx\"))\n")
		profile.WriteString("(allow file-write-data file-ioctl (regex \"^/dev/ttys[0-9]+$\"))\n")
	}
	return profile.String(), nil
}

// seatbeltSystemReadPaths are the host directories a sandboxed toolchain needs
// to start at all: the system and developer tool directories, the dyld and
// timezone caches and the character devices.
var seatbeltSystemReadPaths = []string{
	"/bin", "/sbin", "/usr", "/System", "/Library", "/opt", "/nix",
	"/private/etc", "/private/var/db", "/dev",
}

// seatbeltHomeReadPaths name the host toolchain caches and configuration below
// the user's home directory. The tool cache deliberately leaves GOMODCACHE,
// Cargo and the other read-only dependency caches where the host configured
// them, so a build still reads them even though the rest of the home directory
// stays closed. A directory becomes a (subpath ...) rule, a file a
// (literal ...) rule, and a missing path is skipped.
var seatbeltHomeReadPaths = []string{
	"go", ".cache", ".cargo", ".rustup", ".gradle", ".m2", ".npm", ".bun",
	".config", "Library/Caches", ".gitconfig", ".gitignore_global",
}

// seatbeltSensitiveHomePaths stay denied even when the worktree, a toolchain
// cache or a home read root would otherwise make them readable, so credentials
// and agent configuration remain unreadable inside the sandbox.
var seatbeltSensitiveHomePaths = []string{
	".ssh", ".aws", ".gnupg", ".kube", ".docker", ".netrc", ".git-credentials",
	".npmrc", ".pypirc", ".local/share/keyrings",
	".cargo/credentials", ".cargo/credentials.toml",
	".m2/settings.xml", ".gradle/gradle.properties",
	".config/gcloud", ".config/gh", ".config/hub", ".config/op", ".config/git/credentials",
	".claude", ".codex", ".anthropic", "Library/Keychains",
}

// seatbeltLiterals turns profile paths into Seatbelt string literals, dropping
// duplicates while keeping the first occurrence.
func seatbeltLiterals(paths []string) ([]string, error) {
	literals := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		if _, ok := seen[path]; ok {
			continue
		}
		literal, err := seatbeltLiteral(path)
		if err != nil {
			return nil, fmt.Errorf("sandbox: %q is not valid in a Seatbelt profile: %w", path, err)
		}
		seen[path] = struct{}{}
		literals = append(literals, literal)
	}
	return literals, nil
}

// seatbeltReadScope returns the read rules of the profile: the directories and
// files a sandboxed command may read, and the sensitive home paths that stay
// denied. The worktree root, the spill directory and the per-project toolchain
// cache leaves are readable in every policy, read-only ones included.
func seatbeltReadScope(p Policy, root string, cacheLeaves []string) ([]string, []string, []string, error) {
	dirs := []string{root}
	if spill := strings.TrimSpace(p.SpillDir); spill != "" {
		resolved, err := profilePath(spill)
		if err != nil {
			return nil, nil, nil, err
		}
		dirs = append(dirs, resolved)
	}
	dirs = append(dirs, cacheLeaves...)
	for _, path := range seatbeltSystemReadPaths {
		if !pathExists(path) {
			continue
		}
		resolved, err := profilePath(path)
		if err != nil {
			return nil, nil, nil, err
		}
		dirs = append(dirs, resolved)
	}
	home, homeErr := os.UserHomeDir()
	if homeErr != nil || strings.TrimSpace(home) == "" {
		return dirs, nil, nil, nil
	}
	var files, denies []string
	for _, rel := range seatbeltHomeReadPaths {
		candidate := filepath.Join(home, rel)
		info, statErr := os.Stat(candidate)
		if statErr != nil {
			continue
		}
		resolved, err := profilePath(candidate)
		if err != nil {
			return nil, nil, nil, err
		}
		if info.IsDir() {
			dirs = append(dirs, resolved)
		} else {
			files = append(files, resolved)
		}
	}
	for _, rel := range seatbeltSensitiveHomePaths {
		resolved, err := profilePath(filepath.Join(home, rel))
		if err != nil {
			return nil, nil, nil, err
		}
		denies = append(denies, resolved)
	}
	return dirs, files, denies, nil
}

// pathExists reports whether path can be stat'ed, following symlinks.
func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func profilePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("sandbox: resolve profile path: %w", err)
	}
	resolved, err := resolvePath(abs, 0)
	if err != nil {
		return "", fmt.Errorf("sandbox: resolve profile path: %w", err)
	}
	if !filepath.IsAbs(resolved) {
		return "", fmt.Errorf("sandbox: profile path %q is not absolute", resolved)
	}
	return resolved, nil
}

func seatbeltLiteral(path string) (string, error) {
	if path == "" || !filepath.IsAbs(path) {
		return "", fmt.Errorf("path %q must be absolute", path)
	}
	for i := 0; i < len(path); i++ {
		c := path[i]
		if c < 0x20 || c == 0x7f {
			return "", fmt.Errorf("path contains control byte 0x%02x", c)
		}
		if c == '"' {
			return "", fmt.Errorf("path contains a double quote")
		}
	}
	return strings.ReplaceAll(path, `\`, `\\`), nil
}

type darwinIsolation struct {
	profile     string
	useSeatbelt bool
}

func newPlatformIsolation(p Policy, program string, argv []string) (platformIsolation, error) {
	return newDarwinIsolationWithProbe(p, program, argv, Probe)
}

// newDarwinIsolationWithProbe lets tests inject a failing Probe to verify the
// AllowUnisolated degradation path without a broken sandbox-exec.
func newDarwinIsolationWithProbe(p Policy, program string, argv []string, probe func() error) (platformIsolation, error) {
	iso := &darwinIsolation{}
	if err := probe(); err != nil {
		if !p.AllowUnisolated {
			return nil, fmt.Errorf("%w: %v", ErrIsolationUnavailable, err)
		}
		return iso, nil
	}
	profile, err := BuildSeatbeltProfile(p)
	if err != nil {
		return nil, err
	}
	iso.profile = profile
	iso.useSeatbelt = true
	return iso, nil
}

func (d *darwinIsolation) enforcesIsolation() bool { return d.useSeatbelt }

func (d *darwinIsolation) wrap(cmd *exec.Cmd) error {
	if d.useSeatbelt {
		target := cmd.Path
		rest := append([]string(nil), cmd.Args[1:]...)
		cmd.Path = sandboxExecPath
		cmd.Args = append([]string{"sandbox-exec", "-p", d.profile, target}, rest...)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

func (d *darwinIsolation) afterStart(cmd *exec.Cmd) error {
	return nil
}

func (d *darwinIsolation) terminate(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func (d *darwinIsolation) cleanup() {}

func detectOOM(ps *os.ProcessState) bool {
	if ps == nil {
		return false
	}
	status, ok := ps.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return false
	}
	return status.Signal() == syscall.SIGKILL
}
