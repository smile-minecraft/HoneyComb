package acp

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// TestRealProviderCLISmoke exercises locally installed provider entrypoints when
// explicitly enabled with HONEYCOMB_ACP_SMOKE=1. Providers whose binaries are
// absent are reported as skipped rather than replaced with a mock, and the
// optional prompt stage only runs when HONEYCOMB_ACP_SMOKE_PROMPT=1 so a
// missing local credential does not mask a successful initialize/session probe.
func TestRealProviderCLISmoke(t *testing.T) {
	if os.Getenv("HONEYCOMB_ACP_SMOKE") != "1" {
		t.Skip("set HONEYCOMB_ACP_SMOKE=1 to run smoke tests against installed provider CLIs")
	}
	strict := os.Getenv("HONEYCOMB_ACP_SMOKE_STRICT") == "1"
	matrix := DefaultMatrix()
	providers := []string{"opencode", "claude", "pi", "codex", "antigravity"}
	for _, id := range providers {
		t.Run(id, func(t *testing.T) {
			skipOrFail := func(format string, args ...any) {
				if strict {
					t.Fatalf(format, args...)
				}
				t.Skipf(format, args...)
			}
			caps, err := matrix.Lookup(id)
			if err != nil {
				t.Fatalf("provider %q missing from the default matrix: %v", id, err)
			}
			binary, err := exec.LookPath(caps.Command)
			if err != nil {
				t.Skipf("provider %s: command %q is not installed on PATH: %v", id, caps.Command, err)
			}
			t.Logf("provider %s: using %s %s", id, binary, strings.Join(caps.Args, " "))

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			profile := AgentProfile{ProviderID: caps.ID, WorkingDir: t.TempDir()}
			client, err := Start(ctx, caps, profile, WithTempRoot(t.TempDir()), WithEventHandler(func(event protocol.AgentStreamEvent) {}))
			if err != nil {
				skipOrFail("provider %s: Start failed: %v", id, err)
			}
			defer func() { _ = client.Close() }()

			if _, err := client.Initialize(ctx); err != nil {
				skipOrFail("provider %s: installed binary did not complete ACP initialize: %v (stderr: %s)", id, err, client.Stderr())
			}
			sessionID, err := client.NewSession(ctx)
			if err != nil {
				skipOrFail("provider %s: ACP session/new failed: %v (stderr: %s)", id, err, client.Stderr())
			}
			if strings.TrimSpace(sessionID) == "" {
				t.Fatalf("NewSession(%s) returned an empty session id", id)
			}
			if os.Getenv("HONEYCOMB_ACP_SMOKE_PROMPT") != "1" {
				t.Logf("provider %s: initialize + session/new succeeded; prompt stage gated behind HONEYCOMB_ACP_SMOKE_PROMPT=1", id)
				return
			}
			result, err := client.Prompt(ctx, sessionID, "Reply with the single word ok.")
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					skipOrFail("provider %s: prompt failed with process exit: %v (stderr: %s)", id, err, client.Stderr())
				}
				skipOrFail("provider %s: prompt failed (likely missing credentials or provider config): %v (stderr: %s)", id, err, client.Stderr())
			}
			t.Logf("provider %s: prompt finished with stop reason %q", id, result.StopReason)
		})
	}
}
