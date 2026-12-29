package main

import (
	"strings"
	"testing"
)

// TestHelpAdvertisesThePromptAndDispatchCommands pins that the command overview
// of hc lists the prompt module and the dispatch quota group with their
// subcommands, so a user reads the whole command tree from --help.
func TestHelpAdvertisesThePromptAndDispatchCommands(t *testing.T) {
	want := []string{
		"prompt show [--socket path] [--json]",
		"prompt set [--enabled bool] [--inject-subagents bool] [--lang code] [--custom text] [--json]",
		"prompt preview [--role lead|worker] [--project id] [--system-prompt text] [--json]",
		"report the prompt injection policy the daemon applies",
		"merge the named fields into the stored prompt injection policy",
		"render the Prelude prompt a session would receive",
		"dispatch quota show [--socket path] [--json]",
		"dispatch quota set [--workbee-per-session n] [--workbee-overall n] [--peer-per-session n]",
		"report the two-pool swarm concurrency quota",
		"merge the named pools into the stored swarm concurrency quota",
	}
	for _, flag := range []string{"help", "--help", "-h"} {
		t.Run(flag, func(t *testing.T) {
			c, stdout, stderr := newTestCLI(newFakeDaemon(t))
			if code := c.run([]string{flag}); code != exitOK {
				t.Fatalf("run(%s) = %d, want %d\nstderr: %s", flag, code, exitOK, stderr.String())
			}
			for _, line := range want {
				if !strings.Contains(stdout.String(), line) {
					t.Errorf("help stdout = %q, want it to hold %q", stdout.String(), line)
				}
			}
			if stderr.Len() != 0 {
				t.Errorf("help stderr = %q, want nothing", stderr.String())
			}
		})
	}
}

// TestPromptAndDispatchReachThePromptModule proves the hc dispatcher hands the
// prompt command and the dispatch quota group to the prompt module, which
// answers over a real daemon socket.
func TestPromptAndDispatchReachThePromptModule(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantOut []string
		// check inspects the stand-in daemon after the command ran.
		check func(t *testing.T, snap promptGatewaySnapshot)
	}{
		{
			name:    "prompt show",
			args:    []string{"prompt", "show"},
			wantOut: []string{promptSummaryLine(promptLabelWidth, "enabled", "yes")},
		},
		{
			name:    "prompt preview",
			args:    []string{"prompt", "preview", "--role", "worker"},
			wantOut: []string{"worker"},
		},
		{
			name:    "dispatch quota show",
			args:    []string{"dispatch", "quota", "show"},
			wantOut: []string{"workbee per session", "peer overall"},
		},
		{
			name:    "dispatch quota set",
			args:    []string{"dispatch", "quota", "set", "--peer-overall", "6"},
			wantOut: []string{"saved dispatch quota"},
			check: func(t *testing.T, snap promptGatewaySnapshot) {
				t.Helper()
				if snap.quotaSetCalls != 1 {
					t.Fatalf("the daemon stored %d quotas, want 1", snap.quotaSetCalls)
				}
				if snap.lastSetQuota == nil || snap.lastSetQuota.PeerOverall != 6 {
					t.Fatalf("the stored quota = %+v, want peerOverall 6", snap.lastSetQuota)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			socket, state := startPromptGateway(t)
			c, stdout, stderr := newSocketCLI(t, socket)
			args := append(append([]string{}, tc.args...), "--socket", socket)
			if code := c.run(args); code != exitOK {
				t.Fatalf("run(%v) = %d, want %d\nstdout: %s\nstderr: %s",
					args, code, exitOK, stdout.String(), stderr.String())
			}
			for _, want := range tc.wantOut {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("run(%v) stdout = %q, want it to hold %q", args, stdout.String(), want)
				}
			}
			if stderr.Len() != 0 {
				t.Errorf("run(%v) stderr = %q, want nothing", args, stderr.String())
			}
			if tc.check != nil {
				tc.check(t, state.snapshot())
			}
		})
	}
}

// TestPromptAndDispatchRejectMissingOrUnknownSubcommands pins that the mounted
// commands report a usage error on stderr, print nothing on stdout and store
// nothing, instead of falling through to an unknown command.
func TestPromptAndDispatchRejectMissingOrUnknownSubcommands(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"prompt without a subcommand", []string{"prompt"}, "prompt needs a subcommand: show, set or preview"},
		{"prompt opened by a flag", []string{"prompt", "--json"},
			"prompt needs a subcommand: show, set or preview"},
		{"unknown prompt subcommand", []string{"prompt", "toggle"}, `unknown prompt subcommand "toggle"`},
		{"dispatch without a subcommand", []string{"dispatch"}, "dispatch needs a subcommand: quota"},
		{"dispatch opened by a flag", []string{"dispatch", "--json"}, "dispatch needs a subcommand: quota"},
		{"unknown dispatch subcommand", []string{"dispatch", "rotate"}, `unknown dispatch subcommand "rotate"`},
		{"quota without a subcommand", []string{"dispatch", "quota"},
			"dispatch quota needs a subcommand: show or set"},
		{"unknown quota subcommand", []string{"dispatch", "quota", "reset"},
			`unknown dispatch quota subcommand "reset"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeDaemon(t)
			c, stdout, stderr := newTestCLI(fake)
			if code := c.run(tc.args); code != exitUsage {
				t.Fatalf("run(%v) = %d, want the usage exit code %d\nstderr: %s",
					tc.args, code, exitUsage, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("run(%v) stderr = %q, want it to hold %q", tc.args, stderr.String(), tc.want)
			}
			if stdout.Len() != 0 {
				t.Errorf("run(%v) stdout = %q, want nothing on a usage error", tc.args, stdout.String())
			}
			if len(fake.calls) != 0 {
				t.Errorf("run(%v) called the daemon %v, want no call", tc.args, fake.calls)
			}
		})
	}
}
