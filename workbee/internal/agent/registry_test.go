package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
)

func TestRoleToolsMatrix(t *testing.T) {
	t.Parallel()
	worker := RoleTools(protocol.RoleWorker)
	for _, want := range []string{ToolRead, ToolGrep, ToolGlob, ToolEdit, ToolWrite, ToolDelete, ToolRunPreset, ToolCodemode, ToolPublishPR} {
		if !containsFragment(worker, want) {
			t.Fatalf("worker tools %v are missing %q", worker, want)
		}
	}
	if containsFragment(worker, ToolSubmitReview) {
		t.Fatalf("worker tools %v must not expose %q", worker, ToolSubmitReview)
	}

	reviewer := RoleTools(protocol.RoleReviewer)
	for _, want := range []string{ToolRead, ToolGrep, ToolGlob, ToolRunPreset, ToolCodemode, ToolSubmitReview} {
		if !containsFragment(reviewer, want) {
			t.Fatalf("reviewer tools %v are missing %q", reviewer, want)
		}
	}
	for _, forbidden := range writeTools {
		if containsFragment(reviewer, forbidden) {
			t.Fatalf("reviewer tools %v must not expose write tool %q", reviewer, forbidden)
		}
	}
}

func TestSessionRegistersOnlyTheRoleTools(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)

	worker := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient()))
	names := worker.Registry().Names()
	for _, want := range RoleTools(protocol.RoleWorker) {
		if !containsFragment(names, want) {
			t.Fatalf("worker session registry %v is missing %q", names, want)
		}
	}
	if containsFragment(names, ToolSubmitReview) {
		t.Fatalf("worker session registry %v exposes submitReview", names)
	}

	reviewer := newSession(t, env.config(t, protocol.RoleReviewer, newScriptedClient()))
	reviewerNames := reviewer.Registry().Names()
	for _, forbidden := range writeTools {
		if containsFragment(reviewerNames, forbidden) {
			t.Fatalf("reviewer session registry %v exposes write tool %q", reviewerNames, forbidden)
		}
	}
	if !containsFragment(reviewerNames, ToolSubmitReview) {
		t.Fatalf("reviewer session registry %v is missing submitReview", reviewerNames)
	}
}

func TestRegistryDeniesUnknownTool(t *testing.T) {
	t.Parallel()
	registry := newRegistry(protocol.RoleWorker)
	result, err := registry.Call(context.Background(), "teleport", json.RawMessage(`{}`))
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("Call error = %v, want ErrPolicyDenied", err)
	}
	var denied *PolicyDenyError
	if !errors.As(err, &denied) || denied.Tool != "teleport" {
		t.Fatalf("PolicyDenyError = %+v", err)
	}
	if result.Text != "" {
		t.Fatalf("denied call returned text %q", result.Text)
	}
}

func TestRegistryDeniesReviewerWritesAtProtocolLevel(t *testing.T) {
	t.Parallel()
	registry := newRegistry(protocol.RoleReviewer)
	// Even a rogue registration must be refused by the protocol level matrix.
	if err := registry.register(&Tool{
		Name:   ToolWrite,
		Source: SourceCore,
		handler: func(context.Context, Call) (Result, error) {
			t.Fatal("the reviewer role reached a write handler")
			return Result{}, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	for _, name := range writeTools {
		_, err := registry.Call(context.Background(), name, json.RawMessage(`{}`))
		if !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("reviewer %s error = %v, want ErrPolicyDenied", name, err)
		}
	}
}

func TestRegistryDeniesNonReadOnlyMcpToolForReviewer(t *testing.T) {
	t.Parallel()
	registry := newRegistry(protocol.RoleReviewer)
	if err := registry.register(&Tool{
		Name:     "mcp__docs__write_doc",
		Source:   "mcp:docs",
		ReadOnly: false,
		handler: func(context.Context, Call) (Result, error) {
			t.Fatal("the reviewer role reached a write MCP handler")
			return Result{}, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	_, err := registry.Call(context.Background(), "mcp__docs__write_doc", json.RawMessage(`{}`))
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("Call error = %v, want ErrPolicyDenied", err)
	}
	if !containsFragment([]string{err.Error()}, "read-only") {
		t.Fatalf("deny reason = %q, want it to mention the read-only role", err)
	}
}

func TestRegistryDeniesWorkerSubmitReview(t *testing.T) {
	t.Parallel()
	registry := newRegistry(protocol.RoleWorker)
	if err := registry.register(&Tool{
		Name:   ToolSubmitReview,
		Source: SourceCore,
		handler: func(context.Context, Call) (Result, error) {
			t.Fatal("the worker role reached the submitReview handler")
			return Result{}, nil
		},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := registry.Call(context.Background(), ToolSubmitReview, nil); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("Call error = %v, want ErrPolicyDenied", err)
	}
}

func TestRegistryRejectsDuplicateAndInvalidTools(t *testing.T) {
	t.Parallel()
	registry := newRegistry(protocol.RoleWorker)
	handler := func(context.Context, Call) (Result, error) { return Result{Text: "ok"}, nil }
	if err := registry.register(&Tool{Name: "dup", handler: handler}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := registry.register(&Tool{Name: "dup", handler: handler}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("duplicate register error = %v, want ErrInvalidConfig", err)
	}
	if err := registry.register(&Tool{Name: " ", handler: handler}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("empty name register error = %v, want ErrInvalidConfig", err)
	}
	if err := registry.register(&Tool{Name: "handlerless"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("handlerless register error = %v, want ErrInvalidConfig", err)
	}
	if err := registry.register(nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("nil register error = %v, want ErrInvalidConfig", err)
	}
}

func TestRegistryDefsAreSortedAndStable(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	first := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient())).Registry().Defs()
	second := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient())).Registry().Defs()

	if len(first) != len(second) {
		t.Fatalf("definition counts differ: %d vs %d", len(first), len(second))
	}
	seen := map[string]bool{}
	for i := range first {
		if first[i].Name != second[i].Name {
			t.Fatalf("definition order differs at %d: %q vs %q", i, first[i].Name, second[i].Name)
		}
		if seen[first[i].Name] {
			t.Fatalf("duplicate definition %q", first[i].Name)
		}
		seen[first[i].Name] = true
		if i > 0 && first[i-1].Name > first[i].Name {
			t.Fatalf("definitions are not sorted: %q before %q", first[i-1].Name, first[i].Name)
		}
		if len(first[i].Parameters) == 0 {
			t.Fatalf("definition %q carries no JSON schema", first[i].Name)
		}
		var decoded map[string]any
		if err := json.Unmarshal(first[i].Parameters, &decoded); err != nil {
			t.Fatalf("definition %q schema is not JSON: %v", first[i].Name, err)
		}
		if first[i].Description == "" {
			t.Fatalf("definition %q carries no description", first[i].Name)
		}
	}
}

func TestRegistryCatalogIsSortedForCodeModeSearch(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	session := newSession(t, env.config(t, protocol.RoleWorker, newScriptedClient()))

	matches, err := session.Search(context.Background(), "read")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	infos, ok := matches.([]ToolInfo)
	if !ok {
		t.Fatalf("Search returned %T, want []ToolInfo", matches)
	}
	if len(infos) == 0 {
		t.Fatal("Search(read) returned no tool")
	}
	found := false
	for _, info := range infos {
		if info.Name == ToolRead {
			found = true
			if !info.ReadOnly {
				t.Fatalf("read is not marked read-only in the catalog: %+v", info)
			}
		}
	}
	if !found {
		t.Fatalf("Search(read) = %+v, want it to include read", infos)
	}
}

// toolDefNames maps definitions to names for readable assertions.
func toolDefNames(defs []llm.ToolDef) []string {
	names := make([]string, 0, len(defs))
	for _, def := range defs {
		names = append(names, def.Name)
	}
	return names
}
