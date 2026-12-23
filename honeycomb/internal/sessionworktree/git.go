package sessionworktree

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// DefaultTimeout bounds one git call when the caller names none.
const DefaultTimeout = 60 * time.Second

// maxErrorText is how much of what git complained about reaches an error, so
// one failure of a repository never fills a log line or an answer of a shell.
const maxErrorText = 240

// gitEnvPrefix is what every variable git reads to decide which repository,
// which object store or which configuration it uses starts with. honeycombd
// itself may have been started from a git hook, a rebase or an IDE, and a
// working copy has to be made in the repository of the project folder, never in
// the one that started the daemon.
const gitEnvPrefix = "GIT_"

// Git runs git. Every call is built from an argument list the caller wrote, so
// nothing reaches a shell, and every call is bounded by a timeout and by the
// environment rules below.
type Git struct {
	// Binary is the git executable. Empty looks for git on PATH.
	Binary string
	// Timeout bounds one call. Zero selects DefaultTimeout. A shorter deadline
	// of the caller still wins.
	Timeout time.Duration
	// NoHooks is the folder every call points core.hooksPath at. It must not
	// exist, so no hook of a repository - a post-checkout hook that would run
	// while a copy is checked out, for one - runs while the daemon works.
	// Empty selects a folder of the system temp directory; a daemon sets it
	// inside its own data directory.
	NoHooks string
	// LookPath finds the executable. Nil uses exec.LookPath, so a test can
	// drive a computer without git.
	LookPath func(string) (string, error)
}

// execPath resolves the executable of one call.
func (g Git) execPath() (string, error) {
	binary := strings.TrimSpace(g.Binary)
	if binary == "" {
		binary = "git"
	}
	look := g.LookPath
	if look == nil {
		look = exec.LookPath
	}
	found, err := look(binary)
	if err != nil {
		return "", ErrNoGit
	}
	return found, nil
}

// hooksPath is the core.hooksPath of every call.
func (g Git) hooksPath() string {
	if path := strings.TrimSpace(g.NoHooks); path != "" {
		return path
	}
	return filepath.Join(os.TempDir(), "honeycomb-no-hooks")
}

// gitEnv builds the environment of one call: the environment of the daemon
// without every GIT_* variable, plus the rules that keep git from asking for a
// login and from taking the optional lock of a repository it only looks at.
// GIT_OPTIONAL_LOCKS=0 is what keeps a read of a project from refreshing and
// rewriting the index of its user.
func gitEnv(base []string) []string {
	out := make([]string, 0, len(base)+2)
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(name), gitEnvPrefix) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
}

// run runs one git command in dir and returns what it wrote, trimmed. Every
// call carries -c core.hooksPath=<a folder that does not exist>, so the hooks of
// the repository never run.
func (g Git) run(ctx context.Context, dir string, args ...string) (string, error) {
	binary, err := g.execPath()
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := g.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	argv := append([]string{"-c", "core.hooksPath=" + g.hooksPath()}, args...)
	cmd := exec.CommandContext(ctx, binary, argv...)
	cmd.Dir = dir
	cmd.Env = gitEnv(os.Environ())
	// No terminal: git must never wait for something the daemon cannot type.
	cmd.Stdin = nil
	// A git that outlasts its context is ended by the timeout, and the wait for
	// it stays bounded instead of hanging the daemon.
	cmd.WaitDelay = time.Second
	var out, complaint bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &complaint
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("git %s ran longer than %s", gitCommand(args), timeout)
		}
		return "", fmt.Errorf("git %s failed: %w: %s", gitCommand(args), err, complaintText(complaint.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// gitCommand names the subcommand of one call for an error sentence: the first
// argument that is not a flag, skipping the value of -c.
func gitCommand(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-c" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return arg
	}
	return "git"
}

// complaintText is what git complained about as one short line.
func complaintText(raw string) string {
	text := firstLine(raw)
	if text == "" {
		return "no reason given"
	}
	if len(text) > maxErrorText {
		text = text[:maxErrorText] + "..."
	}
	return text
}

// firstLine is the first non-empty line of some output, trimmed.
func firstLine(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
