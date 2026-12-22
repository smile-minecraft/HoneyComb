package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// The environment overrides the daemon discovery consults.
const (
	// envDataDir overrides the honeycombd data directory.
	envDataDir = "HONEYCOMB_DATA_DIR"
	// envDaemonBin points at a honeycombd executable.
	envDaemonBin = "HONEYCOMBD_BIN"
)

// daemonLogName is the file an auto-started honeycombd appends its output to.
const daemonLogName = "honeycombd.log"

// The timing the daemon start uses: a honeycombd that is going to answer does
// so within a few seconds, and the health probe repeats until then.
const (
	daemonStartTimeout = 5 * time.Second
	daemonPollInterval = 100 * time.Millisecond
	daemonProbeTimeout = 400 * time.Millisecond
)

// resolveDataDir returns the data directory honeycombd reads and writes: the
// -data-dir flag, then HONEYCOMB_DATA_DIR, then ~/.honeycomb.
func resolveDataDir(flagValue string) string {
	if dir := strings.TrimSpace(flagValue); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(os.Getenv(envDataDir)); dir != "" {
		return dir
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".honeycomb")
	}
	return filepath.Join(os.TempDir(), "honeycomb")
}

// daemonBinaryName is the honeycombd executable name on this system.
func daemonBinaryName() string {
	if runtime.GOOS == "windows" {
		return "honeycombd.exe"
	}
	return "honeycombd"
}

// findHoneycombd looks for a honeycombd executable beside this one, which also
// covers a macOS app bundle where both live in Contents/MacOS, then in
// HONEYCOMBD_BIN and finally on PATH.
func findHoneycombd() string {
	dir := ""
	if exe, err := os.Executable(); err == nil {
		dir = filepath.Dir(exe)
	}
	return findHoneycombdIn(dir, os.Getenv, exec.LookPath)
}

// findHoneycombdIn is findHoneycombd with its environment passed in, so a test
// can point it at a temporary directory without touching the real machine.
func findHoneycombdIn(exeDir string, getenv func(string) string, lookPath func(string) (string, error)) string {
	name := daemonBinaryName()
	if dir := strings.TrimSpace(exeDir); dir != "" {
		if candidate := filepath.Join(dir, name); isExecutableFile(candidate) {
			return candidate
		}
	}
	if configured := strings.TrimSpace(getenv(envDaemonBin)); configured != "" && isExecutableFile(configured) {
		return configured
	}
	if lookPath != nil {
		if found, err := lookPath(name); err == nil && found != "" {
			return found
		}
	}
	return ""
}

// isExecutableFile reports whether path names a regular executable file.
// Windows has no execute permission bit on a file: a regular file is runnable
// when its name carries an executable extension, which is what the daemon
// binary name already does there.
func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".exe", ".com":
			return true
		default:
			return false
		}
	}
	return info.Mode().Perm()&0o111 != 0
}

// daemonLogPath is the log file an auto-started honeycombd appends its output
// to, so a failed start can be read back later.
func daemonLogPath(dataDir string) string {
	return filepath.Join(dataDir, daemonLogName)
}

// startDaemon launches honeycombd in its own process group, with its output
// appended to the data directory log, so the daemon keeps running after
// Studio's window is hidden to the menu bar.
func startDaemon(binary, dataDir string) error {
	if strings.TrimSpace(binary) == "" {
		return errors.New("no honeycombd executable to start")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("create the honeycomb data directory: %w", err)
	}
	log, err := os.OpenFile(daemonLogPath(dataDir), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open the honeycombd log: %w", err)
	}
	defer log.Close()
	cmd := exec.Command(binary, "-data-dir", dataDir)
	cmd.Stdout = log
	cmd.Stderr = log
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start honeycombd: %w", err)
	}
	// The daemon outlives Studio, so its exit is reaped on a goroutine rather
	// than waited for.
	go func() { _ = cmd.Wait() }()
	return nil
}

// startDaemonAndWait starts honeycombd and waits for its health probe, so a
// window opened without a daemon can connect as soon as one answers.
func startDaemonAndWait(ctx context.Context, dataDir string) (*daemonlink.Link, error) {
	if link, _ := discoverDaemon(options{dataDir: dataDir}); link != nil {
		return link, nil
	}
	binary := findHoneycombd()
	if binary == "" {
		return nil, fmt.Errorf("no honeycombd executable found beside Studio, in %s or on PATH", envDaemonBin)
	}
	if err := startDaemon(binary, dataDir); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(daemonStartTimeout)
	if wait, ok := ctx.Deadline(); ok && wait.Before(deadline) {
		deadline = wait
	}
	lastReason := "honeycombd did not answer its health probe"
	for {
		link, reason := discoverDaemon(options{dataDir: dataDir})
		if link != nil {
			return link, nil
		}
		if reason != "" {
			lastReason = reason
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(daemonPollInterval):
		}
	}
	return nil, fmt.Errorf("honeycombd did not start within %s: %s", daemonStartTimeout, lastReason)
}
