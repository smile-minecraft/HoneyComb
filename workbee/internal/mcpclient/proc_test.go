package mcpclient

import (
	"errors"
	"strings"
	"testing"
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
