//go:build windows

package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsDataLockRefusesASecondHolderAndReleases(t *testing.T) {
	dir := t.TempDir()
	first, err := acquireDataDirLock(dir)
	if err != nil {
		t.Fatalf("first acquireDataDirLock: %v", err)
	}
	if _, err := acquireDataDirLock(dir); !errors.Is(err, ErrDataDirInUse) {
		t.Fatalf("second acquireDataDirLock error = %v, want ErrDataDirInUse", err)
	}
	if _, err := os.Stat(filepath.Join(dir, dataLockFileName)); err != nil {
		t.Fatalf("the lock file is missing: %v", err)
	}
	if err := first.release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	second, err := acquireDataDirLock(dir)
	if err != nil {
		t.Fatalf("acquireDataDirLock after release: %v", err)
	}
	if err := second.release(); err != nil {
		t.Fatalf("second release: %v", err)
	}
}

// TestWindowsDataLockHelperProcess is the child half of the kill test: it takes
// the data directory lock and holds it until the parent ends the process.
func TestWindowsDataLockHelperProcess(t *testing.T) {
	if os.Getenv("HONEYCOMB_LOCK_HELPER") != "1" {
		t.Skip("helper process only")
	}
	lock, err := acquireDataDirLock(os.Getenv("HONEYCOMB_LOCK_DIR"))
	if err != nil {
		fmt.Println("ERR", err)
		os.Exit(2)
	}
	defer lock.release()
	fmt.Println("LOCKED")
	select {}
}

func TestWindowsDataLockIsReleasedWhenTheHolderIsKilled(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsDataLockHelperProcess$")
	cmd.Env = append(os.Environ(), "HONEYCOMB_LOCK_HELPER=1", "HONEYCOMB_LOCK_DIR="+dir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()

	locked := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		locked <- line
	}()
	select {
	case line := <-locked:
		if line != "LOCKED\n" {
			t.Fatalf("helper printed %q, want LOCKED", line)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the helper did not take the lock in time")
	}
	if _, err := acquireDataDirLock(dir); !errors.Is(err, ErrDataDirInUse) {
		t.Fatalf("acquireDataDirLock under the live helper = %v, want ErrDataDirInUse", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_, _ = cmd.Process.Wait()
	lock, err := acquireDataDirLock(dir)
	if err != nil {
		t.Fatalf("acquireDataDirLock after the holder was killed: %v", err)
	}
	if err := lock.release(); err != nil {
		t.Fatalf("release: %v", err)
	}
}
