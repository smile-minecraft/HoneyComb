package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// daemonSpawn records one honeycombd launch the CLI would have performed.
type daemonSpawn struct {
	binary string
	args   []string
	ran    bool
}

// newStartCLI builds a CLI whose honeycombd spawn is recorded instead of run.
func newStartCLI(t *testing.T, probe func(string) bool, spawnCode int, spawnErr error) (*cli, *bytes.Buffer, *bytes.Buffer, *daemonSpawn) {
	t.Helper()
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	spawn := &daemonSpawn{}
	c := &cli{
		stdout: stdout,
		stderr: stderr,
		dial: func(string, time.Duration) (client.HoneyCombClient, error) {
			return nil, errors.New("hc: no daemon in a start test")
		},
		findDaemon: func() (string, error) { return "/opt/honeycomb/bin/honeycombd", nil },
		runDaemon: func(_ context.Context, binary string, args []string) (int, error) {
			spawn.binary = binary
			spawn.args = args
			spawn.ran = true
			return spawnCode, spawnErr
		},
		probe:     probe,
		lookupEnv: func(string) string { return "" },
		now:       func() time.Time { return timeFixture },
		timeout:   time.Second,
	}
	return c, stdout, stderr, spawn
}

// TestStartNamesABrokenDataDirectoryLink covers a data directory on a drive
// that is not connected.
func TestStartNamesABrokenDataDirectoryLink(t *testing.T) {
	root := t.TempDir()
	linked, missing := filepath.Join(root, "linked"), filepath.Join(root, "drive")
	if err := os.Symlink(missing, linked); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	c, _, stderr, spawn := newStartCLI(t, func(string) bool { return false }, exitOK, nil)
	if code := c.run([]string{"start", "--data-dir", linked}); code != exitError || spawn.ran {
		t.Fatalf("run(start) = %d, spawned %v, want 1 and no daemon", code, spawn.ran)
	}
	if !strings.Contains(stderr.String(), linked+" is a link to "+missing) {
		t.Errorf("stderr = %q, want the link", stderr.String())
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Errorf("the missing folder was created: %v", err)
	}
}

// TestStartCheckReportsTheConfiguration pins hc start --check: it validates the
// paths, reports them and never spawns a daemon.
func TestStartCheckReportsTheConfiguration(t *testing.T) {
	dir := filepath.Join(filepath.Dir(testSocketPath(t)), "data")
	c, stdout, stderr, spawn := newStartCLI(t, func(string) bool { return false }, exitOK, nil)
	if code := c.run([]string{"start", "--check", "--data-dir", dir}); code != exitOK {
		t.Fatalf("run(start --check) = %d, want 0: %s", code, stderr.String())
	}
	if spawn.ran {
		t.Fatal("start --check spawned honeycombd, want a config check only")
	}
	want := []string{
		"configuration ok, not started",
		dir,
		"unix://" + filepath.Join(dir, socketFileName),
		filepath.Join(dir, databaseFileName),
		"address   not enabled",
	}
	for _, text := range want {
		if !strings.Contains(stdout.String(), text) {
			t.Fatalf("stdout = %q, want it to hold %q", stdout.String(), text)
		}
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("the data directory was not prepared: %v", err)
	}
}

func TestStartCheckRejectsLongSocketPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("x", 110))
	c, _, stderr, spawn := newStartCLI(t, func(string) bool { return false }, exitOK, nil)
	if code := c.run([]string{"start", "--check", "--data-dir", dir}); code != exitError ||
		spawn.ran || !strings.Contains(stderr.String(), "HONEYCOMB_SOCKET") {
		t.Fatalf("run(start --check) = %d, spawned %v, stderr %q; want the socket override", code, spawn.ran, stderr)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("data directory %q was created despite invalid socket path length: %v", dir, err)
	}
}

func TestStartUsesSocketEnvironmentWithLongDataDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("x", 110))
	socket := testSocketPath(t)
	c, _, stderr, spawn := newStartCLI(t, func(string) bool { return false }, exitOK, nil)
	c.lookupEnv = func(key string) string {
		if key == socketEnv {
			return socket
		}
		return ""
	}
	if code := c.run([]string{"start", "--data-dir", dir}); code != exitOK || flagValue(spawn.args, "--socket") != socket {
		t.Fatalf("run(start) = %d, args %v, stderr %q; want socket %q", code, spawn.args, stderr, socket)
	}
}

// TestStartRefusesANonLoopbackAddress proves hc start never exposes the daemon
// on a wildcard or public address.
func TestStartRefusesANonLoopbackAddress(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:7727", ":7727", "192.168.1.10:7727"} {
		c, _, stderr, spawn := newStartCLI(t, func(string) bool { return false }, exitOK, nil)
		args := []string{"start", "--check", "--data-dir", filepath.Dir(testSocketPath(t)), "--addr", addr}
		if code := c.run(args); code != exitError {
			t.Fatalf("run(start --addr %s) = %d, want 1", addr, code)
		}
		if !strings.Contains(stderr.String(), "refusing") {
			t.Fatalf("stderr = %q for %s, want a refusal", stderr.String(), addr)
		}
		if spawn.ran {
			t.Fatalf("start --addr %s spawned honeycombd, want a refusal", addr)
		}
	}
}

// TestStartRefusesASocketThatAlreadyAnswers proves hc start does not collide
// with a daemon that is already serving.
func TestStartRefusesASocketThatAlreadyAnswers(t *testing.T) {
	c, _, stderr, spawn := newStartCLI(t, func(string) bool { return true }, exitOK, nil)
	if code := c.run([]string{"start", "--check", "--data-dir", filepath.Dir(testSocketPath(t))}); code != exitError {
		t.Fatalf("run(start --check) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "already serving") {
		t.Fatalf("stderr = %q, want it to name the busy socket", stderr.String())
	}
	if spawn.ran {
		t.Fatal("start spawned honeycombd on a busy socket")
	}
}

// TestStartHandsTheConfigurationToHoneycombd pins the flags hc start passes on,
// which are the flags honeycombd parses.
func TestStartHandsTheConfigurationToHoneycombd(t *testing.T) {
	dir := filepath.Dir(testSocketPath(t))
	socket := filepath.Join(dir, "daemon.sock")
	database := filepath.Join(dir, "workspace.db")
	c, stdout, stderr, spawn := newStartCLI(t, func(string) bool { return false }, exitOK, nil)
	args := []string{
		"start",
		"--data-dir", dir,
		"--socket", socket,
		"--db", database,
		"--addr", "127.0.0.1:7727",
	}
	if code := c.run(args); code != exitOK {
		t.Fatalf("run(start) = %d, want 0: %s", code, stderr.String())
	}
	if !spawn.ran {
		t.Fatal("start did not spawn honeycombd")
	}
	if spawn.binary != "/opt/honeycomb/bin/honeycombd" {
		t.Fatalf("binary = %q, want the resolved honeycombd", spawn.binary)
	}
	wantArgs := map[string]string{
		"--data-dir": dir,
		"--socket":   socket,
		"--db":       database,
		"--addr":     "127.0.0.1:7727",
	}
	for flagName, want := range wantArgs {
		if got := flagValue(spawn.args, flagName); got != want {
			t.Fatalf("args %v: %s = %q, want %q", spawn.args, flagName, got, want)
		}
	}
	if !strings.Contains(stdout.String(), "starting honeycombd on unix://"+socket) {
		t.Fatalf("stdout = %q, want the start announcement", stdout.String())
	}
	if !strings.Contains(stdout.String(), "127.0.0.1:7727 (device tokens required)") {
		t.Fatalf("stdout = %q, want the authenticated listener announced", stdout.String())
	}
}

// flagValue reports the value of one flag in an argument list.
func flagValue(args []string, name string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name {
			return args[i+1]
		}
	}
	return ""
}

// TestStartReportsAFailedDaemon pins the exit code of a honeycombd that stops
// with a failure.
func TestStartReportsAFailedDaemon(t *testing.T) {
	c, _, stderr, _ := newStartCLI(t, func(string) bool { return false }, 1, nil)
	if code := c.run([]string{"start", "--data-dir", filepath.Dir(testSocketPath(t))}); code != exitError {
		t.Fatalf("run(start) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "exited with code 1") {
		t.Fatalf("stderr = %q, want the reported exit code", stderr.String())
	}
}

// TestStartReportsAMissingDaemonBinary pins the message of a machine that has hc
// without honeycombd.
func TestStartReportsAMissingDaemonBinary(t *testing.T) {
	c, _, stderr, _ := newStartCLI(t, func(string) bool { return false }, exitOK, nil)
	c.findDaemon = func() (string, error) { return "", errors.New("honeycombd was not found next to hc or on PATH") }
	if code := c.run([]string{"start", "--data-dir", filepath.Dir(testSocketPath(t))}); code != exitError {
		t.Fatalf("run(start) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "was not found") {
		t.Fatalf("stderr = %q, want a described failure", stderr.String())
	}
}

// TestStartRejectsAPositionalArgument pins the usage error of a stray argument.
func TestStartRejectsAPositionalArgument(t *testing.T) {
	c, _, stderr, _ := newStartCLI(t, func(string) bool { return false }, exitOK, nil)
	if code := c.run([]string{"start", "extra"}); code != exitUsage {
		t.Fatalf("run(start extra) = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "no positional argument") {
		t.Fatalf("stderr = %q, want a usage error", stderr.String())
	}
}

// TestResolveStartConfigDefaults pins the default socket and database paths.
func TestResolveStartConfigDefaults(t *testing.T) {
	dir := t.TempDir()
	cfg, err := resolveStartConfig(dir, "", "", "")
	if err != nil {
		t.Fatalf("resolveStartConfig() error = %v", err)
	}
	if cfg.Socket != filepath.Join(dir, socketFileName) {
		t.Fatalf("Socket = %q, want the socket inside the data directory", cfg.Socket)
	}
	if cfg.Database != filepath.Join(dir, databaseFileName) {
		t.Fatalf("Database = %q, want the database inside the data directory", cfg.Database)
	}
	if cfg.Address != "" {
		t.Fatalf("Address = %q, want no listener by default", cfg.Address)
	}
	if _, err := resolveStartConfig("   ", "", "", ""); err == nil {
		t.Fatal("resolveStartConfig() without a data directory succeeded, want an error")
	}
}

// TestBuildDaemonArgsOmitsAnEmptyAddress pins the flag list of the common case.
func TestBuildDaemonArgsOmitsAnEmptyAddress(t *testing.T) {
	args := buildDaemonArgs(startConfig{DataDir: "/data", Socket: "/data/hc.sock", Database: "/data/hive.db"})
	for _, arg := range args {
		if arg == "--addr" {
			t.Fatalf("args = %v, want no --addr without a listener", args)
		}
	}
	if len(args) != 6 {
		t.Fatalf("args = %v, want three flag pairs", args)
	}
}
