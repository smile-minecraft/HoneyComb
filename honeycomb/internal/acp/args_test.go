package acp

import (
	"slices"
	"testing"
)

// TestOnlyThePiProviderGetsAnExtensionArgument pins the one argument the ACP
// client adds to a provider command: the pi declaration gains the extension a
// profile names, and every other agent is started with the arguments of its own
// declaration and nothing else.
func TestOnlyThePiProviderGetsAnExtensionArgument(t *testing.T) {
	const extension = "/data/cache/pi-honeycomb-mcp-extension.ts"
	cases := []struct {
		name string
		caps ProviderCapabilities
		env  map[string]string
		want []string
	}{
		{
			name: "pi with an extension",
			caps: ProviderCapabilities{ID: "pi", Command: "pi-acp"},
			env:  map[string]string{PiExtensionEnv: extension},
			want: []string{"--extension", extension},
		},
		{
			name: "pi with an extension and arguments of its own",
			caps: ProviderCapabilities{ID: "pi", Command: "pi-acp", Args: []string{"--verbose"}},
			env:  map[string]string{PiExtensionEnv: extension},
			want: []string{"--verbose", "--extension", extension},
		},
		{
			name: "pi of the default sign-in",
			caps: ProviderCapabilities{ID: "pi", Command: "pi-acp"},
			env:  map[string]string{"PI_CODING_AGENT_DIR": "/accts/acc-1"},
			want: nil,
		},
		{
			name: "pi with an empty extension",
			caps: ProviderCapabilities{ID: "pi", Command: "pi-acp"},
			env:  map[string]string{PiExtensionEnv: "   "},
			want: nil,
		},
		{
			name: "claude never gains one",
			caps: ProviderCapabilities{ID: "claude", Command: "claude-agent-acp"},
			env:  map[string]string{PiExtensionEnv: extension},
			want: nil,
		},
		{
			name: "codex keeps its declaration",
			caps: ProviderCapabilities{ID: "codex", Command: "codex-acp", Args: []string{"--stdio"}},
			env:  map[string]string{PiExtensionEnv: extension},
			want: []string{"--stdio"},
		},
	}
	for _, tc := range cases {
		got := providerArgs(tc.caps, AgentProfile{ProviderID: tc.caps.ID, WorkingDir: "/work", Env: tc.env})
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: providerArgs() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestProviderArgsLeaveTheDeclarationAlone keeps the arguments of a declaration
// from being changed by a launch, so two profiles of one provider never see each
// other.
func TestProviderArgsLeaveTheDeclarationAlone(t *testing.T) {
	caps := ProviderCapabilities{ID: "pi", Command: "pi-acp", Args: []string{"--verbose"}}
	profile := AgentProfile{ProviderID: "pi", WorkingDir: "/work", Env: map[string]string{PiExtensionEnv: "/cache/ext.ts"}}
	if got := providerArgs(caps, profile); len(got) != 3 {
		t.Fatalf("providerArgs() = %v, want the extension added", got)
	}
	if !slices.Equal(caps.Args, []string{"--verbose"}) {
		t.Errorf("the declaration arguments = %v, want them unchanged", caps.Args)
	}
}
