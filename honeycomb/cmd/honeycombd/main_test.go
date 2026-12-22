package main

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// TestRunPrintsTheBuildVersion pins the version probe of the daemon, which is
// what a package script calls before starting it.
func TestRunPrintsTheBuildVersion(t *testing.T) {
	for _, arg := range []string{"--version", "version"} {
		var stdout, stderr bytes.Buffer
		if code := run([]string{arg}, &stdout, &stderr); code != 0 {
			t.Fatalf("run(%s) = %d, want 0", arg, code)
		}
		if !strings.Contains(stdout.String(), "honeycombd") {
			t.Fatalf("stdout = %q, want the binary name", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("stderr = %q, want it empty", stderr.String())
		}
	}
}

// TestRunRejectsExtraArguments proves a mistyped command does not start a
// daemon.
func TestRunRejectsExtraArguments(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	for _, extra := range [][]string{{"status"}, {"version", "now"}} {
		var stdout, stderr bytes.Buffer
		if code := run(append([]string{"--data-dir", dir}, extra...), &stdout, &stderr); code != 2 {
			t.Fatalf("run(%v) = %d, want 2", extra, code)
		}
		if !strings.Contains(stderr.String(), "unexpected arguments: "+strings.Join(extra, " ")) {
			t.Errorf("stderr = %q, want the arguments", stderr.String())
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the data directory was created: %v", err)
	}
}

// TestRunNamesABrokenDataDirectoryLink covers a data directory on a drive that
// is not connected.
func TestRunNamesABrokenDataDirectoryLink(t *testing.T) {
	root := t.TempDir()
	linked, missing := filepath.Join(root, "linked"), filepath.Join(root, "drive")
	if err := os.Symlink(missing, linked); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--data-dir", linked}, &stdout, &stderr); code != 1 {
		t.Fatalf("run = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), linked+" is a link to a place that is not there") {
		t.Errorf("stderr = %q, want the link", stderr.String())
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Errorf("the missing folder was created: %v", err)
	}
}

// TestRunRejectsAnUnknownFlag pins the usage exit code.
func TestRunRejectsAnUnknownFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--not-a-flag"}, &stdout, &stderr); code != 2 {
		t.Fatalf("run(--not-a-flag) = %d, want 2", code)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want it empty", stdout.String())
	}
}

func TestRunRejectsAnUnknownPlaceForTheKey(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--data-dir", t.TempDir(), "--credential-key", "pocket"}, &stdout, &stderr); code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "keychain or file") {
		t.Errorf("stderr = %q, want the choices", stderr.String())
	}
}

// TestRunReportsAnUnusableDataDirectory proves a data directory that is a file
// fails the process instead of serving a half-configured daemon.
func TestRunReportsAnUnusableDataDirectory(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocked, []byte("occupied"), 0o600); err != nil {
		t.Fatalf("write the blocking file: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--data-dir", blocked}, &stdout, &stderr); code != 1 {
		t.Fatalf("run(--data-dir <file>) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "honeycombd:") {
		t.Fatalf("stderr = %q, want a described failure", stderr.String())
	}
}

// TestSocketDefaultHonoursTheEnvironment pins the socket override, which is the
// variable hc reads as well.
func TestSocketDefaultHonoursTheEnvironment(t *testing.T) {
	t.Setenv(socketEnv, "")
	if got := socketDefault(); got != "" {
		t.Fatalf("socketDefault() = %q, want an empty default", got)
	}
	t.Setenv(socketEnv, "/data/hc.sock")
	if got := socketDefault(); got != "/data/hc.sock" {
		t.Fatalf("socketDefault() = %q, want the environment value", got)
	}
}

// TestDefaultDataDirHonoursTheEnvironment pins the data directory override.
func TestDefaultDataDirHonoursTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(dataDirEnv, dir)
	if got := defaultDataDir(); got != dir {
		t.Fatalf("defaultDataDir() = %q, want %q", got, dir)
	}
}

// TestRunRefusesAServedSocket proves the binary exits with a described failure
// when another process already serves the socket, instead of taking it over.
// TestAClientCanEndTheDaemon starts a daemon the way a desktop shell does and
// asks it to end.
func TestAClientCanEndTheDaemon(t *testing.T) {
	socket := filepath.Join(shortSocketDir(t), testSocketName)
	exit := make(chan int, 1)
	go func() {
		exit <- run([]string{"-data-dir", t.TempDir(), "-socket", socket, "-agent", "none", "-managed"}, io.Discard, io.Discard)
	}()
	local, err := client.NewLocalClient(client.LocalConfig{SocketPath: socket})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = local.Close() }()
	ctx := testContext(t)
	health, err := local.Health(ctx)
	for err != nil && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
		health, err = local.Health(ctx)
	}
	if err != nil || !health.Managed {
		t.Fatalf("health = %+v, %v; want a managed daemon", health, err)
	}
	if _, err := local.Call(ctx, client.MethodSystemShutdown, nil); err != nil {
		t.Fatalf("system.shutdown: %v", err)
	}
	select {
	case code := <-exit:
		if code != 0 {
			t.Errorf("exit code = %d", code)
		}
	case <-ctx.Done():
		t.Fatal("the daemon goes on")
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Errorf("the socket is still there: %v", err)
	}
}

func TestRunRefusesAServedSocket(t *testing.T) {
	socket := filepath.Join(shortSocketDir(t), testSocketName)
	live, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("serve the socket a second daemon must not take over: %v", err)
	}
	defer func() { _ = live.Close() }()

	var stdout, stderr bytes.Buffer
	if code := run([]string{"--data-dir", t.TempDir(), "--socket", socket}, &stdout, &stderr); code != 1 {
		t.Fatalf("run() on a served socket = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "served by another process") {
		t.Fatalf("stderr = %q, want the refusal of the served socket", stderr.String())
	}
	if _, err := os.Lstat(socket); err != nil {
		t.Fatalf("stat the served socket after the refused start: %v", err)
	}
}

// TestRunRefusesAHeldDataDir proves the binary exits with a described failure
// while another daemon holds its data directory.
func TestRunRefusesAHeldDataDir(t *testing.T) {
	dir := t.TempDir()
	lock, err := acquireDataDirLock(dir)
	if err != nil {
		t.Fatalf("acquire the data directory lock: %v", err)
	}
	t.Cleanup(func() { _ = lock.release() })

	var stdout, stderr bytes.Buffer
	code := run([]string{"--data-dir", dir, "--socket", filepath.Join(shortSocketDir(t), testSocketName)}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run() in a held data directory = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), dir) {
		t.Fatalf("stderr = %q, want it to name the held data directory", stderr.String())
	}
}
