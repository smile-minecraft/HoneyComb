//go:build !windows

package acp

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// childOf starts a provider that runs a child of its own, as a connector does
// with the agent, and returns the client and the id the script notes down.
func childOf(t *testing.T, script string) (*Client, int) {
	t.Helper()
	note := filepath.Join(t.TempDir(), "child")
	caps := ProviderCapabilities{
		ID: "connector", DisplayName: "Connector", Command: "/bin/sh",
		Args: []string{"-c", script},
	}
	client, err := Start(t.Context(), caps, AgentProfile{
		ProviderID: caps.ID, WorkingDir: t.TempDir(), Env: map[string]string{"NOTE": note},
	}, WithTempRoot(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(note)
		if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil {
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
			return client, pid
		}
	}
	t.Fatal("the provider never started its child")
	return nil, 0
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
	}
	t.Fatalf("the child %d of the provider still runs", pid)
}

func TestClosingAProviderEndsItsChildren(t *testing.T) {
	client, child := childOf(t, `sleep 300 & echo $! > "$NOTE"; wait`)
	if err := client.Close(); err != nil {
		t.Errorf("Close() = %v", err)
	}
	waitGone(t, child)
}

func TestAProviderThatEndsLeavesNoChildren(t *testing.T) {
	// The child holds none of the pipes, so the provider is seen to end.
	client, child := childOf(t, `sleep 300 >/dev/null 2>&1 </dev/null & echo $! > "$NOTE"`)
	<-client.Done()
	waitGone(t, child)
}
