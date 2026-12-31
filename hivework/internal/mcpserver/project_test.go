package mcpserver

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestProjectRegisterUnblocksWorkOnAFreshDatabase reproduces the state a brand
// new database starts in: work_create has nothing to attach a work item to, and
// there is no way through the tool surface to register the project. The
// project_register tool closes that gap by ensuring the domain as well.
func TestProjectRegisterUnblocksWorkOnAFreshDatabase(t *testing.T) {
	env := newTestEnv(t)
	root := filepath.Join(t.TempDir(), "fresh-repo")

	_, errText := env.call("work_create", map[string]any{
		"projectId": "proj-fresh",
		"title":     "before registration",
		"actor":     "lead",
	})
	if !strings.Contains(errText, "project not found") {
		t.Fatalf("work_create against an unregistered project error = %q, want project not found", errText)
	}

	registered, errText := env.call("project_register", map[string]any{
		"projectId":  "proj-fresh",
		"name":       "fresh",
		"domainSlug": "fresh-domain",
		"rootPath":   root,
	})
	if errText != "" {
		t.Fatalf("project_register error = %q, want success", errText)
	}
	if registered["id"] != "proj-fresh" {
		t.Errorf("registered id = %v, want proj-fresh", registered["id"])
	}
	if registered["domainId"] != "dom-fresh-domain" {
		t.Errorf("registered domainId = %v, want the domain created from the slug", registered["domainId"])
	}
	if commonDir, _ := registered["commonDir"].(string); commonDir != filepath.Join(root, ".git") {
		t.Errorf("registered commonDir = %q, want the derived git directory", commonDir)
	}

	created, errText := env.call("work_create", map[string]any{
		"projectId": "proj-fresh",
		"title":     "after registration",
		"actor":     "lead",
	})
	if errText != "" {
		t.Fatalf("work_create after registration error = %q, want success", errText)
	}
	if created["projectId"] != "proj-fresh" {
		t.Errorf("created projectId = %v, want proj-fresh", created["projectId"])
	}
}

// TestProjectRegisterNeedsADomain keeps the failure readable when the caller
// names no domain at all.
func TestProjectRegisterNeedsADomain(t *testing.T) {
	env := newTestEnv(t)
	_, errText := env.call("project_register", map[string]any{
		"projectId": "proj-no-domain",
		"name":      "no domain",
		"rootPath":  filepath.Join(t.TempDir(), "repo"),
	})
	if !strings.Contains(errText, "domainId or domainSlug") {
		t.Fatalf("project_register without a domain error = %q, want it to name the missing domain", errText)
	}
}
