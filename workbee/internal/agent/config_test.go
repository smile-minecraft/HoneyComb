package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

func TestNewSessionValidatesConfig(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	client := newScriptedClient()

	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{
			name:    "unknown role",
			mutate:  func(c *Config) { c.Role = "intern" },
			wantErr: "role",
		},
		{
			name:    "missing model",
			mutate:  func(c *Config) { c.Model = " " },
			wantErr: "model is required",
		},
		{
			name:    "missing llm client",
			mutate:  func(c *Config) { c.LLM = nil },
			wantErr: "llm client is required",
		},
		{
			name:    "missing sandbox",
			mutate:  func(c *Config) { c.Sandbox = nil },
			wantErr: "sandbox runner is required",
		},
		{
			name:    "missing run id",
			mutate:  func(c *Config) { c.RunID = "" },
			wantErr: "run id is required",
		},
		{
			name:    "missing project id",
			mutate:  func(c *Config) { c.ProjectID = "" },
			wantErr: "project id is required",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			cfg := env.config(t, protocol.RoleWorker, client)
			testCase.mutate(&cfg)
			_, err := NewSession(context.Background(), cfg)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("NewSession error = %v, want ErrInvalidConfig", err)
			}
			if err != nil && !containsFragment([]string{err.Error()}, testCase.wantErr) {
				t.Fatalf("NewSession error = %q, want it to mention %q", err, testCase.wantErr)
			}
		})
	}
}

func TestConfigDefaults(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.Limits = Limits{}
	cfg.Context = ContextConfig{}

	normalized, err := cfg.normalized()
	if err != nil {
		t.Fatalf("normalized: %v", err)
	}
	if normalized.Limits.MaxSteps != 0 {
		t.Fatalf("MaxSteps = %d, want 0 for an unlimited run", normalized.Limits.MaxSteps)
	}
	if normalized.Limits.TimeLimit != 5400*time.Second {
		t.Fatalf("TimeLimit = %v, want 90 minutes", normalized.Limits.TimeLimit)
	}
	if normalized.Limits.StallWindow != DefaultStallWindow {
		t.Fatalf("StallWindow = %d, want %d", normalized.Limits.StallWindow, DefaultStallWindow)
	}
	if normalized.Limits.MaxConsecutiveErrors != DefaultMaxConsecutiveErrors {
		t.Fatalf("MaxConsecutiveErrors = %d, want %d",
			normalized.Limits.MaxConsecutiveErrors, DefaultMaxConsecutiveErrors)
	}
	if normalized.Context.MaxTokens != 200000 {
		t.Fatalf("Context.MaxTokens = %d, want 200000", normalized.Context.MaxTokens)
	}
	if normalized.Context.PruneThresholdPercent != 65 {
		t.Fatalf("PruneThresholdPercent = %v, want 65", normalized.Context.PruneThresholdPercent)
	}
	if normalized.Context.CompactThresholdPercent != 80 {
		t.Fatalf("CompactThresholdPercent = %v, want 80", normalized.Context.CompactThresholdPercent)
	}
	if normalized.Context.MaxTailTokens != 16384 {
		t.Fatalf("MaxTailTokens = %d, want 16384", normalized.Context.MaxTailTokens)
	}
	if normalized.Context.MinPruneReclaimTokens != 8192 {
		t.Fatalf("MinPruneReclaimTokens = %d, want 8192",
			normalized.Context.MinPruneReclaimTokens)
	}
	if normalized.Harness != "workbee" || normalized.HarnessVersion == "" {
		t.Fatalf("harness defaults = %q %q", normalized.Harness, normalized.HarnessVersion)
	}
	if normalized.ScopePaths == nil || len(normalized.ScopePaths) != 1 {
		t.Fatalf("ScopePaths = %v, want the sandbox scope paths", normalized.ScopePaths)
	}
	if normalized.SystemPrompt != DefaultSystemPrompt(protocol.RoleWorker) {
		t.Fatal("SystemPrompt was not defaulted to the worker prompt")
	}
}

func TestContextConfigKeepsCompactionAbovePruning(t *testing.T) {
	t.Parallel()
	cfg := ContextConfig{PruneThresholdPercent: 70, CompactThresholdPercent: 60}.normalized()
	if cfg.CompactThresholdPercent <= cfg.PruneThresholdPercent {
		t.Fatalf("compact %v must stay above prune %v", cfg.CompactThresholdPercent, cfg.PruneThresholdPercent)
	}
}

func TestReviewerSessionForcesReadOnlySandbox(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	// The caller hands the reviewer a worker runner with write scope: the
	// session must still force the read-only reviewer policy.
	workerRunner := env.runner(t, protocol.RoleWorker, []string{"echo *"}, []string{"**"})
	cfg := env.config(t, protocol.RoleReviewer, newScriptedClient())
	cfg.Sandbox = workerRunner

	session := newSession(t, cfg)
	policy := session.Sandbox().Policy()
	if policy.Role != sandbox.RoleReviewer {
		t.Fatalf("policy.Role = %q, want %q", policy.Role, sandbox.RoleReviewer)
	}
	if !policy.ReadOnly || !policy.IsReadOnly() {
		t.Fatalf("reviewer policy is not read-only: %+v", policy)
	}
	if _, err := policy.CheckPath("notes.md", true); !errors.Is(err, sandbox.ErrReadOnly) {
		t.Fatalf("reviewer write check error = %v, want ErrReadOnly", err)
	}
	// Read access inside the worktree stays available.
	if _, err := policy.CheckPath("notes.md", false); err != nil {
		t.Fatalf("reviewer read check: %v", err)
	}
}

func TestWorkerSessionDoesNotEscalateASandbox(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	restricted := env.runner(t, protocol.RoleReviewer, []string{"echo *"}, []string{"**"})
	cfg := env.config(t, protocol.RoleWorker, newScriptedClient())
	cfg.Sandbox = restricted

	session := newSession(t, cfg)
	policy := session.Sandbox().Policy()
	if !policy.IsReadOnly() {
		t.Fatal("the worker session escalated the read-only runner it was given")
	}
	if _, err := policy.CheckPath("notes.md", true); !errors.Is(err, sandbox.ErrReadOnly) {
		t.Fatalf("write check error = %v, want ErrReadOnly", err)
	}
}

func TestDefaultSystemPromptIsStableAndRoleSpecific(t *testing.T) {
	t.Parallel()
	if DefaultSystemPrompt(protocol.RoleWorker) != DefaultSystemPrompt(protocol.RoleWorker) {
		t.Fatal("the worker system prompt is not deterministic")
	}
	if DefaultSystemPrompt(protocol.RoleReviewer) != DefaultSystemPrompt(protocol.RoleReviewer) {
		t.Fatal("the reviewer system prompt is not deterministic")
	}
	if DefaultSystemPrompt(protocol.RoleWorker) == DefaultSystemPrompt(protocol.RoleReviewer) {
		t.Fatal("the worker and reviewer system prompts are identical")
	}
}
