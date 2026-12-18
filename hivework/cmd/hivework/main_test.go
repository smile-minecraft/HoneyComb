package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	_ "modernc.org/sqlite"
)

// invocation is one CLI run with captured output.
type invocation struct {
	code   int
	stdout string
	stderr string
}

// runCLI runs one command and captures its output.
func runCLI(t *testing.T, args ...string) invocation {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, &stdout, &stderr)
	return invocation{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// seededDatabase creates a database with one domain, one project and one work
// item, and returns the path alongside the identifiers.
func seededDatabase(t *testing.T) (string, engine.Domain, engine.Project, engine.Work) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "hivework.db")
	open, err := engine.Open(ctx, path)
	if err != nil {
		t.Fatalf("engine.Open() = %v", err)
	}
	defer func() { _ = open.Close() }()

	domain, err := open.EnsureDomain(ctx, engine.EnsureDomainInput{Slug: "work", Name: "Work"})
	if err != nil {
		t.Fatalf("EnsureDomain() = %v", err)
	}
	project, err := open.RegisterProject(ctx, engine.RegisterProjectInput{
		ProjectID: "proj-cli",
		DomainID:  domain.ID,
		CommonDir: filepath.Join(t.TempDir(), "repo", ".git"),
		RootPath:  filepath.Join(t.TempDir(), "repo"),
		Name:      "cli project",
	})
	if err != nil {
		t.Fatalf("RegisterProject() = %v", err)
	}
	work, err := open.CreateWork(ctx, engine.CreateWorkInput{
		ProjectID:  project.ID,
		Title:      "Ship the CLI surface",
		WorkType:   "feature",
		Objective:  "give operators a terminal entry point",
		ScopePaths: []string{"hivework/cmd/**"},
		Acceptance: []string{"every subcommand answers"},
		Risk:       "medium",
		Actor:      "lead",
	})
	if err != nil {
		t.Fatalf("CreateWork() = %v", err)
	}
	return path, domain, project, work
}

func TestRunReportsUsageErrors(t *testing.T) {
	if got := runCLI(t); got.code != exitUsage || !strings.Contains(got.stderr, "Usage:") {
		t.Fatalf("run without arguments = %+v, want a usage failure", got)
	}
	unknown := runCLI(t, "bogus")
	if unknown.code != exitUsage {
		t.Fatalf("run with an unknown command = %+v, want a usage failure", unknown)
	}
	if !strings.Contains(unknown.stderr, "unknown command") {
		t.Fatalf("unknown command stderr = %q", unknown.stderr)
	}
	help := runCLI(t, "help")
	if help.code != exitOK || !strings.Contains(help.stdout, "hivework status") {
		t.Fatalf("run help = %+v, want the command overview", help)
	}
	version := runCLI(t, "version")
	if version.code != exitOK || !strings.Contains(version.stdout, "hivework ") {
		t.Fatalf("run version = %+v, want a version line", version)
	}
}

func TestStatusCommandPrintsSummary(t *testing.T) {
	path, _, project, work := seededDatabase(t)

	asJSON := runCLI(t, "status", "--db", path, "--json")
	if asJSON.code != exitOK {
		t.Fatalf("status --json = %+v", asJSON)
	}
	var summary engine.Summary
	if err := json.Unmarshal([]byte(asJSON.stdout), &summary); err != nil {
		t.Fatalf("decode status output %q: %v", asJSON.stdout, err)
	}
	if summary.TotalWork != 1 {
		t.Fatalf("summary total work = %d, want 1", summary.TotalWork)
	}
	if summary.Projects[0].ID != project.ID {
		t.Fatalf("summary projects = %+v, want %s", summary.Projects, project.ID)
	}

	text := runCLI(t, "status", "--db", path, "--list", "5")
	if text.code != exitOK {
		t.Fatalf("status = %+v", text)
	}
	if !strings.Contains(text.stdout, "work items") || !strings.Contains(text.stdout, project.ID) {
		t.Fatalf("status output %q does not summarise the project %q", text.stdout, project.ID)
	}
	if work.WorkID == "" {
		t.Fatal("seeded work has no id")
	}
}

func TestSearchCommandFindsMemory(t *testing.T) {
	path, domain, _, _ := seededDatabase(t)
	ctx := context.Background()
	open, err := engine.Open(ctx, path)
	if err != nil {
		t.Fatalf("engine.Open() = %v", err)
	}
	if _, err := open.WriteKnowledge(ctx, protocol.KnowledgeEntry{
		Layer:       protocol.KnowledgeLayerDomain,
		DomainID:    domain.ID,
		Kind:        protocol.KnowledgeKindMemory,
		Type:        protocol.KnowledgeDecision,
		Title:       "Keep migrations append only",
		Description: "why migrations are never rewritten",
		Body:        "A committed migration is never edited again.",
		CreatedBy:   "lead",
		UpdatedBy:   "lead",
	}); err != nil {
		_ = open.Close()
		t.Fatalf("WriteKnowledge() = %v", err)
	}
	if err := open.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}

	got := runCLI(t, "search", "--db", path, "--layer", "domain", "--domain", domain.ID, "--json", "migrations")
	if got.code != exitOK {
		t.Fatalf("search = %+v", got)
	}
	var payload struct {
		Query string                `json:"query"`
		Layer string                `json:"layer"`
		Hits  []engine.KnowledgeHit `json:"hits"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &payload); err != nil {
		t.Fatalf("decode search output %q: %v", got.stdout, err)
	}
	if payload.Query != "migrations" || payload.Layer != "domain" {
		t.Fatalf("search payload = %+v", payload)
	}
	if len(payload.Hits) == 0 {
		t.Fatalf("search returned no hits: %s", got.stdout)
	}

	text := runCLI(t, "search", "--db", path, "--layer", "domain", "--domain", domain.ID, "migrations")
	if text.code != exitOK {
		t.Fatalf("search (text) = %+v", text)
	}
	if !strings.Contains(text.stdout, "Keep migrations append only") {
		t.Fatalf("search output %q does not name the entry", text.stdout)
	}

	empty := runCLI(t, "search", "--db", path)
	if empty.code != exitFailure {
		t.Fatalf("search without a query = %+v, want a failure", empty)
	}
}

func TestScoreCommandPrintsScorecard(t *testing.T) {
	path, _, project, _ := seededDatabase(t)
	ctx := context.Background()
	open, err := engine.Open(ctx, path)
	if err != nil {
		t.Fatalf("engine.Open() = %v", err)
	}
	started := time.Now().UTC().Add(-2 * time.Hour)
	if _, err := open.IngestTelemetry(ctx, protocol.RunTelemetry{
		RunID:            "run-cli-1",
		SessionID:        "session-cli",
		ProjectID:        project.ID,
		Harness:          "hivework",
		Model:            "model-alpha",
		Role:             protocol.RunRoleWorker,
		StartedAt:        started,
		Steps:            9,
		InputTokens:      1200,
		OutputTokens:     800,
		EstimatedCostUSD: 0.35,
	}); err != nil {
		_ = open.Close()
		t.Fatalf("IngestTelemetry() = %v", err)
	}
	if err := open.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}

	got := runCLI(t, "score", "--db", path, "--role", "worker", "--json")
	if got.code != exitOK {
		t.Fatalf("score = %+v", got)
	}
	var payload struct {
		Scorecard struct {
			Role    string  `json:"role"`
			Samples int     `json:"samples"`
			Score   float64 `json:"score"`
		} `json:"scorecard"`
		Recommendation []map[string]any `json:"recommendation"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &payload); err != nil {
		t.Fatalf("decode score output %q: %v", got.stdout, err)
	}
	if payload.Scorecard.Role != "worker" || payload.Scorecard.Samples != 1 {
		t.Fatalf("scorecard = %+v, want one worker sample", payload.Scorecard)
	}

	text := runCLI(t, "score", "--db", path, "--role", "worker")
	if text.code != exitOK {
		t.Fatalf("score (text) = %+v", text)
	}
	if strings.TrimSpace(text.stdout) == "" {
		t.Fatal("score printed nothing")
	}

	badRole := runCLI(t, "score", "--db", path, "--role", "nobody")
	if badRole.code != exitFailure {
		t.Fatalf("score with an unknown role = %+v, want a failure", badRole)
	}
}

func TestMigrateCommandImportsAndReplays(t *testing.T) {
	source := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", source)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	for _, statement := range []string{
		`CREATE TABLE projects (project_id TEXT PRIMARY KEY, domain_id TEXT, common_dir TEXT, root_path TEXT, name TEXT, lead_profile TEXT, created_at TEXT, updated_at TEXT)`,
		`INSERT INTO projects (project_id, domain_id, common_dir, root_path, name, lead_profile, created_at, updated_at)
			VALUES ('proj-legacy', 'dom-work', '/tmp/repo/.git', '/tmp/repo', 'legacy project', 'lead', '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("exec %q: %v", statement, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	target := filepath.Join(t.TempDir(), "hivework.db")
	dry := runCLI(t, "migrate", "--from-smilework", source, "--db", target, "--dry-run", "--json")
	if dry.code != exitOK {
		t.Fatalf("migrate --dry-run = %+v", dry)
	}
	var dryReport struct {
		DryRun   bool `json:"dryRun"`
		Migrated int  `json:"migrated"`
		Failed   int  `json:"failed"`
	}
	if err := json.Unmarshal([]byte(dry.stdout), &dryReport); err != nil {
		t.Fatalf("decode dry run report %q: %v", dry.stdout, err)
	}
	if !dryReport.DryRun || dryReport.Migrated == 0 || dryReport.Failed != 0 {
		t.Fatalf("dry run report = %+v", dryReport)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("migrate --dry-run created the target database: %v", err)
	}

	real := runCLI(t, "migrate", "--from-smilework", source, "--db", target, "--json")
	if real.code != exitOK {
		t.Fatalf("migrate = %+v", real)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("migrate did not create the target database: %v", err)
	}

	replay := runCLI(t, "migrate", "--from-smilework", source, "--db", target, "--json")
	if replay.code != exitOK {
		t.Fatalf("migrate replay = %+v", replay)
	}
	var replayReport struct {
		Migrated int `json:"migrated"`
		Skipped  int `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(replay.stdout), &replayReport); err != nil {
		t.Fatalf("decode replay report %q: %v", replay.stdout, err)
	}
	if replayReport.Migrated != 0 || replayReport.Skipped == 0 {
		t.Fatalf("replay report = %+v, want everything skipped", replayReport)
	}

	missing := runCLI(t, "migrate", "--db", target)
	if missing.code != exitFailure {
		t.Fatalf("migrate without a source = %+v, want a failure", missing)
	}
	noTarget := runCLI(t, "migrate", "--from-smilework", source)
	if noTarget.code != exitFailure {
		t.Fatalf("migrate without a target = %+v, want a failure", noTarget)
	}
}
