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
// app brings workbee along there. A workbee the user installed comes first.
func adoptOwnPath() {
	self, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	_ = os.Setenv("PATH", mergePath(os.Getenv("PATH"), []string{filepath.Dir(self)}))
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
