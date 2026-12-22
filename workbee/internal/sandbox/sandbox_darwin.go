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
// canonical worktree root and spill directory.
func BuildSeatbeltProfile(p Policy) (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	root, err := canonicalRoot(p.WorktreeRoot)
	if err != nil {
		return "", err
	}
	rootLiteral, err := seatbeltLiteral(root)
	if err != nil {
		return "", fmt.Errorf("sandbox: worktree root is not valid in a Seatbelt profile: %w", err)
	}

	var writePaths []string
	if !p.IsReadOnly() {
		writePaths = append(writePaths, rootLiteral)
		if strings.TrimSpace(p.SpillDir) != "" {
			spill, spillErr := profilePath(p.SpillDir)
			if spillErr != nil {
				return "", spillErr
			}
			if spill != root {
				spillLiteral, literalErr := seatbeltLiteral(spill)
				if literalErr != nil {
					return "", fmt.Errorf("sandbox: spill directory is not valid in a Seatbelt profile: %w", literalErr)
				}
				writePaths = append(writePaths, spillLiteral)
			}
		}
	}

	var profile strings.Builder
	profile.WriteString("(version 1)\n")
	profile.WriteString("(deny default)\n")
	profile.WriteString("(allow process-exec)\n")
	profile.WriteString("(allow process-fork)\n")
	profile.WriteString("(allow signal (target same-sandbox))\n")
	profile.WriteString("(allow sysctl-read)\n")
	profile.WriteString("(allow mach-lookup)\n")
	profile.WriteString("(allow file-read*)\n")
	profile.WriteString("(deny network*)\n")
	if p.IsReadOnly() {
		profile.WriteString("(deny file-write*)\n")
		profile.WriteString("(allow file-write-data (literal \"/dev/null\"))\n")
		if p.SpillDir != "" {
			spillPath, err := profilePath(p.SpillDir)
			if err != nil {
				return "", err
			}
			if !isInsideDir(spillPath, p.WorktreeRoot) {
				spillLit, err := seatbeltLiteral(spillPath)
				if err != nil {
					return "", fmt.Errorf("sandbox: invalid spill path: %w", err)
				}
				profile.WriteString("(allow file-write* (subpath \"")
				profile.WriteString(spillLit)
				profile.WriteString("\"))\n")
			}
		}
	} else {
		profile.WriteString("(allow file-write-data (literal \"/dev/null\"))\n")
		profile.WriteString("(allow file-write*")
		for _, literal := range writePaths {
			profile.WriteString(" (subpath \"")
			profile.WriteString(literal)
			profile.WriteString("\")")
		}
		profile.WriteString(")\n")
	}
	return profile.String(), nil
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
	iso := &darwinIsolation{}
	if err := Probe(); err != nil {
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
