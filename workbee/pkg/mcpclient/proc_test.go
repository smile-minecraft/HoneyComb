package mcpclient

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
)

func TestNewExecCmdRequiresACommand(t *testing.T) {
	t.Parallel()
	if _, err := newExecCmd("  ", nil, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("newExecCmd error = %v, want ErrInvalidConfig", err)
	}
}

func TestNewExecCmdLayersTheServerEnvironment(t *testing.T) {
	// t.Setenv forbids t.Parallel, and this test owns the process environment.
	t.Setenv("WORKBEE_MCP_BASE", "base-value")
	cmd, err := newExecCmd("workbee-test-mcp", []string{"--stdio"}, map[string]string{
		"WORKBEE_MCP_BASE":  "overridden",
		"WORKBEE_MCP_TOKEN": "token-value",
	})
	if err != nil {
		t.Fatalf("newExecCmd: %v", err)
	}
	if cmd.Path == "" || len(cmd.Args) != 2 || cmd.Args[1] != "--stdio" {
		t.Fatalf("command = %q args %v, want the server arguments", cmd.Path, cmd.Args)
	}
	found := map[string]string{}
	for _, entry := range cmd.Env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			t.Fatalf("environment entry %q is malformed", entry)
		}
		found[key] = value
	}
	if found["WORKBEE_MCP_BASE"] != "overridden" {
		t.Fatalf("WORKBEE_MCP_BASE = %q, want the spec override", found["WORKBEE_MCP_BASE"])
	}
	if found["WORKBEE_MCP_TOKEN"] != "token-value" {
		t.Fatalf("WORKBEE_MCP_TOKEN = %q, want the spec value", found["WORKBEE_MCP_TOKEN"])
	}
}

func TestMCPChildProcessDoesNotInheritProviderSecrets(t *testing.T) {
	childKeys := []string{
		childenv.WorkBeeAPIKey,
		childenv.WorkBeeExtraHeaders,
		childenv.AnthropicAPIKey,
		childenv.OpenAIAPIKey,
		"WORKBEE_MCP_VISIBLE",
	}
	if os.Getenv("WORKBEE_MCP_ENV_HELPER") == "1" {
		for _, key := range childKeys {
			fmt.Printf("MCP_CHILD_ENV %s=%s\n", key, os.Getenv(key))
		}
		return
	}
	t.Setenv(childenv.WorkBeeAPIKey, "inherited-workbee-secret")
	t.Setenv(childenv.WorkBeeExtraHeaders, "inherited-header-secret")
	t.Setenv(childenv.AnthropicAPIKey, "inherited-anthropic-secret")
	t.Setenv("WORKBEE_MCP_VISIBLE", "visible-from-parent")

	cmd, err := newExecCmd(os.Args[0], []string{"-test.run=^TestMCPChildProcessDoesNotInheritProviderSecrets$"}, map[string]string{
		"WORKBEE_MCP_ENV_HELPER": "1",
		childenv.OpenAIAPIKey:    "explicit-spec-secret",
	})
	if err != nil {
		t.Fatalf("newExecCmd: %v", err)
	}
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		t.Fatalf("child process error: %v\n%s", err, output.String())
	}
	values := map[string]string{}
	for _, line := range strings.Split(output.String(), "\n") {
		rest, ok := strings.CutPrefix(line, "MCP_CHILD_ENV ")
		if !ok {
			continue
		}
		key, value, ok := strings.Cut(rest, "=")
		if !ok {
			t.Fatalf("malformed child output line %q", line)
		}
		values[key] = value
	}
	if got := values[childenv.WorkBeeAPIKey]; got != "" {
		t.Fatalf("child saw inherited %s = %q", childenv.WorkBeeAPIKey, got)
	}
	if got := values[childenv.WorkBeeExtraHeaders]; got != "" {
		t.Fatalf("child saw inherited %s = %q", childenv.WorkBeeExtraHeaders, got)
	}
	if got := values[childenv.AnthropicAPIKey]; got != "" {
		t.Fatalf("child saw inherited %s = %q", childenv.AnthropicAPIKey, got)
	}
	if got := values[childenv.OpenAIAPIKey]; got != "explicit-spec-secret" {
		t.Fatalf("child %s = %q, want the explicit server-spec value", childenv.OpenAIAPIKey, got)
	}
	if got := values["WORKBEE_MCP_VISIBLE"]; got != "visible-from-parent" {
		t.Fatalf("child non-secret inherited env = %q, want visible-from-parent", got)
	}
	raw := output.String()
	for _, secret := range []string{"inherited-workbee-secret", "inherited-header-secret", "inherited-anthropic-secret"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("child output leaked %q", secret)
		}
	}
}

func TestMergeEnvIsDeterministicAndSkipsMalformedOverrides(t *testing.T) {
	t.Parallel()
	base := []string{"PATH=/usr/bin", "HOME=/home/tester", "MALFORMED"}
	overrides := map[string]string{
		"ZED":     "last",
		"ALPHA":   "first",
		"":        "empty-key",
		"A=B":     "equals-in-key",
		"HOME":    "/srv",
		"A_VALUE": "value",
	}
	merged := mergeEnv(base, overrides)
	want := []string{"ALPHA=first", "A_VALUE=value", "HOME=/srv", "PATH=/usr/bin", "ZED=last"}
	if len(merged) != len(want) {
		t.Fatalf("merged environment = %v, want %v", merged, want)
	}
	for index := range want {
		if merged[index] != want[index] {
			t.Fatalf("merged environment = %v, want %v", merged, want)
		}
	}
	if again := mergeEnv(base, overrides); len(again) != len(merged) || again[0] != merged[0] {
		t.Fatal("mergeEnv is not deterministic")
	}
	// A malformed base entry is dropped instead of being forwarded verbatim.
	for _, entry := range merged {
		if entry == "MALFORMED" {
			t.Fatal("mergeEnv forwarded a malformed base entry")
		}
	}
}
