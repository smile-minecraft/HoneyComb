package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// executableIn writes an executable file named name into dir and returns its
// path, so the discovery tests run against a directory they own.
func executableIn(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// fakeDaemonBinary builds a small Go program that prints its arguments the way
// a daemon reports its start, so the test runs the same native program on every
// host instead of a POSIX shell script.
func fakeDaemonBinary(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), daemonBinaryName())
	build := exec.Command("go", "build", "-o", out, "./testdata/fakedaemon")
	if combined, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the fake daemon: %v\n%s", err, combined)
	}
	return out
}

// TestResolveDataDirPrefersFlagThenEnv proves the data directory the daemon is
// started with comes from the flag, then HONEYCOMB_DATA_DIR, then the home
// directory of the user.
func TestResolveDataDirPrefersFlagThenEnv(t *testing.T) {
	flagDir := filepath.Join(t.TempDir(), "from-flag")
	envDir := filepath.Join(t.TempDir(), "from-env")
	t.Setenv(envDataDir, envDir)
	if got := resolveDataDir(flagDir); got != flagDir {
		t.Errorf("resolveDataDir(flag) = %q, want %q", got, flagDir)
	}
	if got := resolveDataDir("  "); got != envDir {
		t.Errorf("resolveDataDir(empty) = %q, want the %s value %q", got, envDataDir, envDir)
	}
	t.Setenv(envDataDir, "")
	got := resolveDataDir("")
	if base := filepath.Base(got); base != ".honeycomb" {
		t.Errorf("resolveDataDir(fallback) = %q, want a .honeycomb directory", got)
	}
	home, err := os.UserHomeDir()
	if err == nil && home != "" && !strings.HasPrefix(got, home) {
		t.Errorf("resolveDataDir(fallback) = %q, want it under the home directory %q", got, home)
	}
}

// TestFindHoneycombdPrefersThisExecutablesDirectory proves the search order:
// the directory Studio runs from (which covers a macOS app bundle), then
// HONEYCOMBD_BIN, then PATH.
func TestFindHoneycombdPrefersThisExecutablesDirectory(t *testing.T) {
	name := daemonBinaryName()
	bundle := t.TempDir()
	beside := executableIn(t, bundle, name, "#!/bin/sh\nexit 0\n")
	configured := executableIn(t, t.TempDir(), name, "#!/bin/sh\nexit 0\n")
	onPath := filepath.Join(t.TempDir(), name)
	getenv := func(key string) string {
		if key == envDaemonBin {
			return configured
		}
		return ""
	}
	lookPath := func(string) (string, error) { return onPath, nil }

	if got := findHoneycombdIn(bundle, getenv, lookPath); got != beside {
		t.Errorf("beside Studio = %q, want %q", got, beside)
	}
	app := filepath.Join(t.TempDir(), "Contents")
	if err := os.MkdirAll(filepath.Join(app, "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(app, "Resources", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	resource := executableIn(t, filepath.Join(app, "Resources", "bin"), daemonBinaryName(), "")
	if got := findHoneycombdIn(filepath.Join(app, "MacOS"), getenv, lookPath); got != resource {
		t.Errorf("in an app bundle = %q, want %q", got, resource)
	}
	if got := findHoneycombdIn(t.TempDir(), getenv, lookPath); got != configured {
		t.Errorf("with no daemon beside Studio = %q, want the %s value %q", got, envDaemonBin, configured)
	}
	empty := func(string) string { return "" }
	if got := findHoneycombdIn(t.TempDir(), empty, lookPath); got != onPath {
		t.Errorf("with no bundle and no %s = %q, want the PATH hit %q", envDaemonBin, got, onPath)
	}
	missing := func(string) (string, error) { return "", os.ErrNotExist }
	if got := findHoneycombdIn(t.TempDir(), empty, missing); got != "" {
		t.Errorf("with no daemon anywhere = %q, want an empty path", got)
	}
}

// TestFindHoneycombdSkipsANonExecutableFile proves a file named honeycombd that
// cannot be executed is not mistaken for the daemon.
func TestFindHoneycombdSkipsANonExecutableFile(t *testing.T) {
	dir := t.TempDir()
	plainName := daemonBinaryName()
	if runtime.GOOS == "windows" {
		// Windows has no execute bit; a wrong extension is what makes a file
		// unrunnable there.
		plainName = "honeycombd.txt"
	}
	plain := filepath.Join(dir, plainName)
	if err := os.WriteFile(plain, []byte("not executable"), 0o644); err != nil {
		t.Fatalf("write %s: %v", plain, err)
	}
	dirNamed := filepath.Join(t.TempDir(), daemonBinaryName())
	if err := os.Mkdir(dirNamed, 0o755); err != nil {
		t.Fatalf("make %s: %v", dirNamed, err)
	}
	if isExecutableFile(dirNamed) {
		t.Errorf("%s is a directory, so it must not count as the daemon", dirNamed)
	}
	if isExecutableFile(plain) {
		t.Errorf("%s is not executable, so it must not count as the daemon", plain)
	}
	if isExecutableFile(dir) {
		t.Error("a directory must not count as the daemon")
	}
	if got := findHoneycombdIn(dir, func(string) string { return "" }, nil); got != "" {
		t.Errorf("findHoneycombdIn found %q, want nothing", got)
	}
}

// TestStartDaemonAppendsItsOutputToTheDataDirLog proves an auto-started daemon
// is launched with the data directory flag, in its own session, with its output
// captured in the data directory so a failed start can be read back.
func TestStartDaemonAppendsItsOutputToTheDataDirLog(t *testing.T) {
	dataDir := filepath.Join(shortDir(t), "data")
	binary := fakeDaemonBinary(t)
	if _, err := startDaemon(binary, dataDir); err != nil {
		t.Fatalf("startDaemon: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		data, err := os.ReadFile(daemonLogPath(dataDir))
		if err == nil && strings.Contains(string(data), "honeycombd started with -data-dir "+dataDir) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the daemon log %s never showed the start (err %v, content %q)", daemonLogPath(dataDir), err, string(data))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestStartDaemonReportsLongSocketPath(t *testing.T) {
	t.Setenv("HONEYCOMB_SOCKET", "")
	dir := filepath.Join(t.TempDir(), strings.Repeat("x", 110))
	if _, err := startDaemon(daemonBinaryName(), dir); err == nil || !strings.Contains(err.Error(), "HONEYCOMB_SOCKET") {
		t.Fatalf("startDaemon = %v, want the socket override", err)
	}
}

// TestStartDaemonRejectsAMissingBinary proves the start reports what is wrong
// instead of launching nothing.
func TestStartDaemonRejectsAMissingBinary(t *testing.T) {
	if _, err := startDaemon("  ", t.TempDir()); err == nil {
		t.Error("startDaemon with no binary = nil, want an error")
	}
	missing := filepath.Join(t.TempDir(), daemonBinaryName())
	if _, err := startDaemon(missing, t.TempDir()); err == nil {
		t.Error("startDaemon with a missing binary = nil, want an error")
	}
}

// TestStudioNamesABrokenDataDirectoryLink covers a data directory on a drive
// that is not connected: the reason the user reads names the link, and the
// folder is not created in its place.
func TestStudioNamesABrokenDataDirectoryLink(t *testing.T) {
	root := t.TempDir()
	linked, missing := filepath.Join(root, "linked"), filepath.Join(root, "drive")
	if err := os.Symlink(missing, linked); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	want := linked + " is a link to " + missing
	if _, err := startDaemon(filepath.Join(root, daemonBinaryName()), linked); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("startDaemon = %v, want it to say %q", err, want)
	}
	if path, notice := configPath(options{}, linked); path != "" || !strings.Contains(notice, want) {
		t.Errorf("configPath = %q, %q, want it to say %q", path, notice, want)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Errorf("the missing folder was created: %v", err)
	}
}

// TestConnectReportsWhenNoDaemonCanBeFound proves a machine without
// honeycombd gets a reason it can show the user, and that the wait does not
// spend its whole timeout when there is nothing to start.
func TestConnectReportsWhenNoDaemonCanBeFound(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv(envDataDir, dataDir)
	t.Setenv("HONEYCOMB_SOCKET", "")
	t.Setenv(envDaemonBin, "")
	t.Setenv("PATH", t.TempDir())

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	link, err := (&daemonStarter{dataDir: dataDir}).connect(ctx)
	if link != nil {
		_ = link.Close()
		t.Fatal("a daemon answered although none was installed")
	}
	if err == nil {
		t.Fatal("connect = nil, want a reason the daemon is missing")
	}
	if !strings.Contains(err.Error(), "honeycombd") {
		t.Errorf("error = %q, want it to name honeycombd", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("the search took %s, want it to fail fast when nothing can be started", elapsed)
	}
}
