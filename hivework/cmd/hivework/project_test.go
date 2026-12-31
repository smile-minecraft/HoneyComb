package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
)

// TestProjectRegisterUnblocksWorkOnAFreshDatabase reproduces the state a brand
// new database starts in: work_create refuses every call because no project
// exists, and the CLI had no way to register one.
func TestProjectRegisterUnblocksWorkOnAFreshDatabase(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "hivework.db")
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("MkdirAll(repo) error = %v", err)
	}

	before, err := engine.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("engine.Open() = %v", err)
	}
	t.Cleanup(func() { _ = before.Close() })
	if _, err := before.CreateWork(ctx, engine.CreateWorkInput{
		ProjectID: "proj-honeycomb",
		Title:     "before registration",
		Actor:     "lead",
	}); err == nil {
		t.Fatal("CreateWork() on a database without projects = nil, want a refusal")
	}

	registered := runCLI(t, "project", "register", "--db", dbPath, "--name", "honeycomb", "--domain-slug", "work", "--root", root, "--json")
	if registered.code != exitOK {
		t.Fatalf("project register = %+v, want success", registered)
	}
	var project engine.Project
	if err := json.Unmarshal([]byte(registered.stdout), &project); err != nil {
		t.Fatalf("decode registered project: %v", err)
	}
	if project.ID != "proj-honeycomb" {
		t.Errorf("project id = %q, want the identifier derived from the name", project.ID)
	}
	if project.DomainID != "dom-work" {
		t.Errorf("domain id = %q, want the domain created from the slug", project.DomainID)
	}
	if project.CommonDir != filepath.Join(root, ".git") {
		t.Errorf("common dir = %q, want the derived git directory", project.CommonDir)
	}

	after, err := engine.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("engine.Open() = %v", err)
	}
	t.Cleanup(func() { _ = after.Close() })
	work, err := after.CreateWork(ctx, engine.CreateWorkInput{
		ProjectID: project.ID,
		Title:     "after registration",
		Actor:     "lead",
	})
	if err != nil {
		t.Fatalf("CreateWork() after registration error = %v, want success", err)
	}
	if work.ProjectID != project.ID {
		t.Errorf("work project id = %q, want %q", work.ProjectID, project.ID)
	}
}

// TestMigrateReportsAMissingSourceOnce keeps the migrator prefix from being
// repeated by the command wrapper, which made the message hard to read.
func TestMigrateReportsAMissingSourceOnce(t *testing.T) {
	out := runCLI(t, "migrate",
		"--from-smilework", filepath.Join(t.TempDir(), "missing.db"),
		"--db", filepath.Join(t.TempDir(), "target.db"),
	)
	if out.code != exitFailure {
		t.Fatalf("migrate with a missing source = %+v, want a failure", out)
	}
	if count := strings.Count(out.stderr, "migrate:"); count != 1 {
		t.Errorf("stderr = %q, want the migrate prefix once, got %d", out.stderr, count)
	}
	if !strings.Contains(out.stderr, "missing.db") {
		t.Errorf("stderr = %q, want it to name the source path", out.stderr)
	}
}

// TestProjectRegisterReportsTheProject covers the human readable output and the
// usage failure for a missing name.
func TestProjectRegisterReportsTheProject(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "hivework.db")
	root := filepath.Join(t.TempDir(), "repo")

	registered := runCLI(t, "project", "register", "--db", dbPath, "--name", "honeycomb", "--root", root)
	if registered.code != exitOK {
		t.Fatalf("project register = %+v, want success", registered)
	}
	for _, want := range []string{"project", "proj-honeycomb", "dom-work", root} {
		if !strings.Contains(registered.stdout, want) {
			t.Errorf("project register stdout = %q, want it to mention %q", registered.stdout, want)
		}
	}

	missingName := runCLI(t, "project", "register", "--db", dbPath)
	if missingName.code != exitUsage {
		t.Fatalf("project register without a name = %+v, want a usage failure", missingName)
	}
	if !strings.Contains(missingName.stderr, "--name") {
		t.Errorf("stderr = %q, want it to name the missing flag", missingName.stderr)
	}

	unknown := runCLI(t, "project", "bogus")
	if unknown.code != exitUsage {
		t.Fatalf("unknown project subcommand = %+v, want a usage failure", unknown)
	}
}
