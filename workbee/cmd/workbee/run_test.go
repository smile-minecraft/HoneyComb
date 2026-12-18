package main

import (
	"strings"
	"testing"
	"time"
)

// clearProviderEnv unsets every provider credential and endpoint for one test.
func clearProviderEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL",
		"OPENAI_API_KEY", "OPENAI_BASE_URL",
		"GEMINI_API_KEY", "GEMINI_BASE_URL",
		modelEnv, dataDirEnv,
	} {
		t.Setenv(name, "")
	}
}

func TestParseRunOptionsCollectsEveryFlag(t *testing.T) {
	var errOut strings.Builder
	opts, err := parseRunOptions([]string{
		"--role", "reviewer",
		"--prompt", "review the change",
		"--model", "gpt-5-codex",
		"--worktree", "/tmp/worktree",
		"--branch", "feat/review",
		"--scope", "workbee/pkg/**",
		"--scope", "workbee/cmd/**",
		"--allowed-preset", "go test",
		"--data-dir", "/tmp/data",
		"--work-id", "item-1",
		"--project-id", "project-1",
		"--max-steps", "7",
		"--time-limit", "90s",
		"--json",
	}, &errOut)
	if err != nil {
		t.Fatalf("parseRunOptions: %v (stderr %q)", err, errOut.String())
	}
	if opts.role != "reviewer" || opts.prompt != "review the change" || opts.model != "gpt-5-codex" {
		t.Fatalf("options = %+v, want the role, prompt and model", opts)
	}
	if opts.worktree != "/tmp/worktree" || opts.branch != "feat/review" || opts.dataDir != "/tmp/data" {
		t.Fatalf("options = %+v, want the worktree, branch and data dir", opts)
	}
	if opts.workID != "item-1" || opts.projectID != "project-1" {
		t.Fatalf("options = %+v, want the attribution", opts)
	}
	if opts.maxSteps != 7 || opts.timeLimit != 90*time.Second || !opts.asJSON {
		t.Fatalf("options = %+v, want the budget flags", opts)
	}
	if got := opts.scopes.copy(); len(got) != 2 || got[0] != "workbee/pkg/**" || got[1] != "workbee/cmd/**" {
		t.Fatalf("scopes = %v, want both patterns", got)
	}
	if got := opts.presets.copy(); len(got) != 1 || got[0] != "go test" {
		t.Fatalf("presets = %v, want the allowed preset", got)
	}
}

func TestParseRunOptionsRejectsPositionalArguments(t *testing.T) {
	var errOut strings.Builder
	if _, err := parseRunOptions([]string{"--prompt", "x", "extra"}, &errOut); err == nil {
		t.Fatal("parseRunOptions accepted a positional argument")
	}
}

func TestRunRequiresAPrompt(t *testing.T) {
	clearProviderEnv(t)
	io0, _, errOut := bufferStreams("")

	if code := dispatch([]string{"run"}, io0); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut.String(), "--prompt is required") {
		t.Fatalf("stderr = %q, want the missing prompt error", errOut.String())
	}
}

func TestRunTreatsATrackingCommentAsMetadata(t *testing.T) {
	clearProviderEnv(t)
	io0, _, errOut := bufferStreams("")

	prompt := "<!-- workbee: {\"workId\":\"item-1\"} -->"
	if code := dispatch([]string{"run", "--prompt", prompt}, io0); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut.String(), "--prompt is required") {
		t.Fatalf("stderr = %q, want the prompt to be empty after the comment", errOut.String())
	}
}

func TestRunRejectsAnInvalidRole(t *testing.T) {
	clearProviderEnv(t)
	io0, _, errOut := bufferStreams("")

	if code := dispatch([]string{"run", "--role", "queen", "--prompt", "summarise the change"}, io0); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut.String(), "--role") {
		t.Fatalf("stderr = %q, want the invalid role error", errOut.String())
	}
}

func TestRunRejectsAnUnknownFlag(t *testing.T) {
	clearProviderEnv(t)
	io0, _, errOut := bufferStreams("")

	if code := dispatch([]string{"run", "--prompt", "x", "--turbo"}, io0); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut.String(), "turbo") {
		t.Fatalf("stderr = %q, want the unknown flag error", errOut.String())
	}
}

func TestRunReportsAMissingCredentialBeforeSpawning(t *testing.T) {
	clearProviderEnv(t)
	io0, out, errOut := bufferStreams("")

	code := dispatch([]string{"run", "--prompt", "summarise the change", "--worktree", t.TempDir(), "--data-dir", t.TempDir()}, io0)

	if code != exitError {
		t.Fatalf("exit code = %d, want %d", code, exitError)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want no run output", out.String())
	}
	if !strings.Contains(errOut.String(), "no API key configured") {
		t.Fatalf("stderr = %q, want the missing credential error", errOut.String())
	}
	if strings.Contains(errOut.String(), "started") {
		t.Fatalf("stderr = %q, want no spawned run", errOut.String())
	}
}

func TestRunSelectsTheProviderFromTheModel(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "http://127.0.0.1:1/v1")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GEMINI_BASE_URL", "")

	if err := checkProviderCredentials("gpt-5-codex"); err != nil {
		t.Fatalf("checkProviderCredentials(gpt-5-codex) = %v, want the endpoint to satisfy it", err)
	}
	err := checkProviderCredentials("claude-sonnet-4-5")
	if err == nil {
		t.Fatal("checkProviderCredentials(claude-sonnet-4-5) succeeded without a credential")
	}
	if !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") || !strings.Contains(err.Error(), "ANTHROPIC_BASE_URL") {
		t.Fatalf("error = %q, want it to name both anthropic variables", err)
	}
}
