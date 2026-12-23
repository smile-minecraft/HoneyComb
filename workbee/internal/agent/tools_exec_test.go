package agent

import (
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

func TestRenderCommandResultSandboxIPCHint(t *testing.T) {
	args := []string{"node", "server.js"}
	base := sandbox.CommandResult{
		ExitCode: 1,
		Stderr:   "listen tcp 127.0.0.1:0: bind: operation not permitted",
	}
	plain := renderCommandResult(args, base)
	if !strings.Contains(plain, base.Stderr) {
		t.Fatalf("command result lost stderr: %q", plain)
	}
	if strings.Contains(plain, "sandbox note") {
		t.Fatalf("command result has a sandbox hint without SandboxBlockedIPC:\n%s", plain)
	}

	blocked := base
	blocked.SandboxBlockedIPC = true
	withHint := renderCommandResult(args, blocked)
	for _, want := range []string{
		"sandbox note",
		"blocked this command from using local IPC",
		"not evidence that the program is broken",
		"do not report the blocked behavior as verified",
		"disabled by default",
		"cannot be enabled by tool arguments or repository files",
		"workbee run --local-ipc",
		"RunSpec.LocalIPC",
		"on macOS; Linux rejects it and Windows keeps refusing execution",
	} {
		if !strings.Contains(withHint, want) {
			t.Errorf("sandbox hint misses %q:\n%s", want, withHint)
		}
	}

	truncatedBlocked := blocked
	truncatedBlocked.Truncated = true
	both := renderCommandResult(args, truncatedBlocked)
	if !strings.Contains(both, "the sandbox truncated this output") || !strings.Contains(both, "sandbox note") {
		t.Fatalf("truncated blocked result misses truncation or hint:\n%s", both)
	}
}
