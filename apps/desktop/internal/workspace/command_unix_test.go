//go:build !windows

package workspace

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

// TestRunCommandEndsTheWholeGroupWhenItsTimeRunsOut covers the helper a command
// leaves behind: a shell starts a sleep that holds the output pipe, and without
// ending the whole process group the read of the output never returns, even
// though the shell itself is gone.
func TestRunCommandEndsTheWholeGroupWhenItsTimeRunsOut(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "helper.pid")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := runCommand(ctx, dir, "/bin/sh", "", "-c", "sleep 30 & echo $! > "+pidFile+"; sleep 30")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("runCommand returned no error for a command that never ended")
	}
	if !errors.Is(err, ErrTimedOut) {
		t.Fatalf("error = %v, want ErrTimedOut", err)
	}
	if !strings.Contains(err.Error(), "ran out of time") {
		t.Errorf("error = %v, want the words that say it ran out of time", err)
	}
	if elapsed > waitDelay+5*time.Second {
		t.Errorf("the call took %s, want it back soon after the timeout", elapsed)
	}

	body, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the helper wrote no process id: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(body)))
	if err != nil {
		t.Fatalf("process id %q: %v", body, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the helper %d still runs after the timeout", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
