package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/debugprof"
)

// debugCLI builds a CLI whose data directory is dir and whose output is
// captured, so a debug command runs without a daemon of its own.
func debugCLI(t *testing.T, dir string) (*cli, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	c := &cli{
		stdout:    stdout,
		stderr:    stderr,
		lookupEnv: func(string) string { return "" },
		now:       func() time.Time { return timeFixture },
		timeout:   5 * time.Second,
	}
	if dir != "" {
		c.lookupEnv = func(key string) string {
			if key == dataDirEnv {
				return dir
			}
			return ""
		}
	}
	return c, stdout, stderr
}

// shortProfileDir returns a directory whose path is short enough to hold a unix
// socket, which macOS caps at 104 bytes.
func shortProfileDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hcprof-")
	if err != nil {
		t.Fatalf("create a short directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// startProfileServer serves the pprof endpoints on a fresh socket and returns
// its path.
func startProfileServer(t *testing.T) string {
	t.Helper()
	server, err := debugprof.New(debugprof.Options{Path: filepath.Join(shortProfileDir(t), debugprof.DefaultFileName)})
	if err != nil {
		t.Fatalf("debugprof.New() error = %v", err)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return server.SocketPath()
}

// TestDebugProfileFetchesAHeapProfile pins the round trip of the command: the
// profile of the serving process comes back on stdout as a pprof payload.
func TestDebugProfileFetchesAHeapProfile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	socket := startProfileServer(t)
	c, stdout, stderr := debugCLI(t, "")
	if code := c.run([]string{"debug", "profile", "heap", "--socket", socket}); code != exitOK {
		t.Fatalf("hc debug profile heap = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want it empty", stderr.String())
	}
	if !isGzip(t, stdout.Bytes()) {
		t.Errorf("stdout holds %d bytes that are not a compressed profile", stdout.Len())
	}
}

// TestDebugProfileRecordsACPUProfile pins the seconds flag: the recording runs
// for the time it asks for and answers with a profile.
func TestDebugProfileRecordsACPUProfile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	socket := startProfileServer(t)
	c, stdout, stderr := debugCLI(t, "")
	start := time.Now()
	if code := c.run([]string{"debug", "profile", "cpu", "--seconds", "1", "--socket", socket}); code != exitOK {
		t.Fatalf("hc debug profile cpu = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Errorf("the cpu profile took %v, want about the second it was asked for", elapsed)
	}
	if !isGzip(t, stdout.Bytes()) {
		t.Errorf("stdout holds %d bytes that are not a compressed profile", stdout.Len())
	}
}

// TestDebugProfileWritesTheOutFile pins --out: the profile lands in the file
// the caller named, readable by its owner alone, and nothing is written on
// stdout but the one confirmation line.
func TestDebugProfileWritesTheOutFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	socket := startProfileServer(t)
	target := filepath.Join(t.TempDir(), "goroutine.pb.gz")
	c, stdout, stderr := debugCLI(t, "")
	if code := c.run([]string{"debug", "profile", "goroutine", "--out", target, "--socket", socket}); code != exitOK {
		t.Fatalf("hc debug profile goroutine --out = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read the profile: %v", err)
	}
	if !isGzip(t, raw) {
		t.Errorf("the file holds %d bytes that are not a compressed profile", len(raw))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("stat the profile: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("profile mode = %#o, want 0600", perm)
		}
	}
	if !strings.Contains(stdout.String(), "wrote ") || !strings.Contains(stdout.String(), target) {
		t.Errorf("stdout = %q, want the confirmation line", stdout.String())
	}
}

// TestDebugProfileUsesTheDataDirSocketByDefault pins the default socket path:
// the command reads <data-dir>/debug/pprof.sock, which is where a daemon
// started with -debug-profile serves it.
func TestDebugProfileUsesTheDataDirSocketByDefault(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	dir := shortProfileDir(t)
	server, err := debugprof.New(debugprof.Options{Path: debugprof.DefaultSocketPath(dir)})
	if err != nil {
		t.Fatalf("debugprof.New() error = %v", err)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() { _ = server.Close() }()
	c, stdout, stderr := debugCLI(t, dir)
	if code := c.run([]string{"debug", "profile", "mutex"}); code != exitOK {
		t.Fatalf("hc debug profile mutex = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	if !isGzip(t, stdout.Bytes()) {
		t.Errorf("stdout holds %d bytes that are not a compressed profile", stdout.Len())
	}
}

// TestDebugProfileReportsAMissingSocket pins the message of a daemon that runs
// without the profiler: the failure names the socket and how to serve one.
func TestDebugProfileReportsAMissingSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket permissions are not a Windows concept")
	}
	dir := t.TempDir()
	c, stdout, stderr := debugCLI(t, dir)
	if code := c.run([]string{"debug", "profile", "heap"}); code != exitError {
		t.Fatalf("hc debug profile heap = %d, want 1", code)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want it empty", stdout.String())
	}
	want := debugprof.DefaultSocketPath(dir)
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr = %q, want the socket path %q", stderr.String(), want)
	}
	if !strings.Contains(stderr.String(), "-debug-profile") {
		t.Errorf("stderr = %q, want it to name the daemon flag", stderr.String())
	}
}

// TestDebugProfileRejectsAUsageMistake pins the usage exit code of the command.
func TestDebugProfileRejectsAUsageMistake(t *testing.T) {
	cases := [][]string{
		{"debug"},
		{"debug", "nope"},
		{"debug", "profile"},
		{"debug", "profile", "trace"},
		{"debug", "profile", "heap", "goroutine"},
	}
	for _, args := range cases {
		c, stdout, stderr := debugCLI(t, "")
		if code := c.run(args); code != exitUsage {
			t.Errorf("hc %s = %d, want 2", strings.Join(args, " "), code)
		}
		if stdout.Len() != 0 {
			t.Errorf("hc %s wrote %q on stdout, want nothing", strings.Join(args, " "), stdout.String())
		}
		if stderr.Len() == 0 {
			t.Errorf("hc %s said nothing on stderr", strings.Join(args, " "))
		}
	}
}

// TestResolveProfileSocketPrefersTheFlag pins the socket resolution of the
// command: the flag, then the socket inside the data directory.
func TestResolveProfileSocketPrefersTheFlag(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := debugCLI(t, dir)
	if got := c.resolveProfileSocket("/run/hc/pprof.sock"); got != "/run/hc/pprof.sock" {
		t.Errorf("resolveProfileSocket(flag) = %q, want the flag", got)
	}
	if got, want := c.resolveProfileSocket(""), debugprof.DefaultSocketPath(dir); got != want {
		t.Errorf("resolveProfileSocket(empty) = %q, want %q", got, want)
	}
}

// isGzip reports whether a payload is a compressed profile, which is the form
// the pprof endpoints answer in.
func isGzip(t *testing.T, body []byte) bool {
	t.Helper()
	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return false
	}
	defer func() { _ = reader.Close() }()
	raw, err := io.ReadAll(reader)
	return err == nil && len(raw) > 0
}
