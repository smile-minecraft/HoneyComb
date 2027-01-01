//go:build !windows

package nativedriver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestProcessCloseKillsProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := "sleep 60 & echo $! > " + pidFile + "; wait"
	proc, err := startProcess(context.Background(), Executable{Path: "/bin/sh", Args: []string{"-c", script}}, nil, "", nil)
	if err != nil {
		t.Fatalf("startProcess() error = %v", err)
	}
	defer proc.Close()
	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			if parsed, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
				pid = parsed
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("child pid was not written")
	}
	if err := proc.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	killed := false
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			killed = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !killed {
		t.Fatalf("child process %d survived Close(); the process group was not killed", pid)
	}
}
