package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// userPathTimeout bounds how long the login shell may take to answer.
const userPathTimeout = 5 * time.Second

// userPathMark frames the answer of the shell: a startup file can print
// anything around it.
const userPathMark = "__honeycomb_path__"

// adoptUserPath extends PATH with the directories of the user's login shell. A
// daemon started from the Dock or the Finder inherits only the system
// directories, while coding agents live in places like /opt/homebrew/bin and
// ~/.local/bin that a shell startup file adds. A daemon started from a terminal
// has the user's own PATH already, which is what TERM tells.
func adoptUserPath() {
	if runtime.GOOS == "windows" || os.Getenv("TERM") != "" {
		return
	}
	home, _ := os.UserHomeDir()
	extra := filepath.SplitList(shellPath(os.Getenv("SHELL")))
	if home != "" {
		for _, dir := range []string{".local/bin", ".opencode/bin", ".bun/bin", ".npm-global/bin", "go/bin", ".cargo/bin"} {
			extra = append(extra, filepath.Join(home, dir))
		}
	}
	extra = append(extra, "/opt/homebrew/bin", "/usr/local/bin")
	_ = os.Setenv("PATH", mergePath(os.Getenv("PATH"), extra))
}

// adoptOwnPath extends PATH with the directory of the daemon itself: a packaged
// app brings the tools it ships along there. The directory is appended, so the
// user's own PATH keeps deciding what the agents and their commands run.
// workbee is the exception, and daemonLookPath resolves it.
func adoptOwnPath() {
	dir := ownDir()
	if dir == "" {
		return
	}
	_ = os.Setenv("PATH", mergePath(os.Getenv("PATH"), []string{dir}))
}

// bundledWorkbee is the coding agent HoneyComb ships beside the daemon.
const bundledWorkbee = "workbee"

// executablePath names the running binary. A test replaces it to act as if the
// daemon lived somewhere else.
var executablePath = os.Executable

// ownDir returns the directory the daemon runs from, with symlinks resolved so a
// packaged app is seen where its files really are. It reports an empty string
// when the daemon cannot tell where it runs from.
func ownDir() string {
	self, err := executablePath()
	if err != nil || self == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	return filepath.Dir(self)
}

// programFile names a program in a directory. Windows keeps executables under an
// .exe suffix.
func programFile(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// ownProgram returns the path of the program name the daemon carries in its own
// directory, and an empty string when it carries none that can run.
func ownProgram(name string) string {
	dir := ownDir()
	if dir == "" || name == "" {
		return ""
	}
	path := filepath.Join(dir, programFile(name))
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return ""
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return ""
	}
	return path
}

// daemonLookPath locates an agent executable. A packaged app ships its own
// workbee next to the daemon, and a workbee the user installed elsewhere can be
// older and lack the acp subcommand, so the bundled copy wins. Every other
// command, and workbee when the app carries none, is looked up on PATH: an
// agent's own commands keep resolving where the user installed them.
func daemonLookPath(name string) (string, error) {
	if name == bundledWorkbee {
		if own := ownProgram(bundledWorkbee); own != "" {
			return own, nil
		}
	}
	return exec.LookPath(name)
}

// agentLookPath is how a new daemon locates agents. The tests replace it, so no
// daemon of theirs finds an agent of the person who runs them.
var agentLookPath = daemonLookPath

// launchCommand returns the executable a session launches for command. The
// bundled workbee is launched by its path, so the workbee a user has on PATH
// cannot take its place; every other command keeps its bare name.
func launchCommand(command string) string {
	if command != bundledWorkbee {
		return command
	}
	if own := ownProgram(bundledWorkbee); own != "" {
		return own
	}
	return command
}

// mergePath appends the directories a path misses. Relative entries are left
// out: they would resolve against whatever directory a command runs in.
func mergePath(path string, extra []string) string {
	dirs := filepath.SplitList(path)
	known := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		known[dir] = true
	}
	for _, dir := range extra {
		if !filepath.IsAbs(dir) || known[dir] {
			continue
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		known[dir] = true
		dirs = append(dirs, dir)
	}
	return strings.Join(dirs, string(filepath.ListSeparator))
}

// shellPath asks a login shell for its PATH and returns an empty string when it
// has none to give.
func shellPath(shell string) string {
	if !filepath.IsAbs(shell) {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), userPathTimeout)
	defer cancel()
	// Interactive and login: the PATH lives in .zshrc as often as in .zprofile.
	cmd := exec.CommandContext(ctx, shell, "-ilc", `printf '%s%s%s' `+userPathMark+` "$PATH" `+userPathMark)
	cmd.WaitDelay = time.Second
	withoutTerminal(cmd)
	out, _ := cmd.Output()
	_, rest, ok := strings.Cut(string(out), userPathMark)
	if !ok {
		return ""
	}
	path, _, ok := strings.Cut(rest, userPathMark)
	if !ok {
		return ""
	}
	return path
}
