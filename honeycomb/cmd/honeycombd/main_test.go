package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunPrintsTheBuildVersion pins the version probe of the daemon, which is
// what a package script calls before starting it.
func TestRunPrintsTheBuildVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("run(--version) = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "honeycombd") {
		t.Fatalf("stdout = %q, want the binary name", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want it empty", stderr.String())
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
