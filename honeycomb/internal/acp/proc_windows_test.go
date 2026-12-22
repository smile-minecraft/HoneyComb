//go:build windows

package acp

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

// TestKillGroupOfAReapedProvider covers a provider that ends by itself while it
// is being closed.
func TestKillGroupOfAReapedProvider(t *testing.T) {
	cmd := exec.Command("cmd", "/c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if err := killGroup(cmd.Process); !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("killGroup() = %v, want %v", err, os.ErrProcessDone)
	}
}
