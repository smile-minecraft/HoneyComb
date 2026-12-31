package migrate

import (
	"context"
	"fmt"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
)

// legacyEvidenceDB builds a legacy database that holds one project and one
// evidence row with the given identity and output.
func legacyEvidenceDB(t *testing.T, evidenceID, output string) string {
	t.Helper()
	statements := []string{
		`CREATE TABLE projects (
			project_id TEXT PRIMARY KEY,
			domain_id TEXT,
			common_dir TEXT,
			root_path TEXT,
			name TEXT,
			lead_profile TEXT,
			created_at TEXT,
			updated_at TEXT
		)`,
		`CREATE TABLE evidence (
			evidence_id TEXT PRIMARY KEY,
			project_id TEXT,
			work_id TEXT,
			kind TEXT,
			summary TEXT,
			output TEXT,
			output_path TEXT,
			created_at TEXT
		)`,
		`INSERT INTO projects (project_id, domain_id, common_dir, root_path, name, lead_profile, created_at, updated_at)
		VALUES ('proj-legacy', 'dom-work', '/tmp/repo/.git', '/tmp/repo', 'legacy project', 'lead', '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`,
	}
	quoted := strings.ReplaceAll(output, "'", "''")
	statements = append(statements, fmt.Sprintf(`INSERT INTO evidence (evidence_id, project_id, kind, summary, output, created_at)
		VALUES ('%s', 'proj-legacy', 'verify', 'the long run', '%s', '2026-01-02T03:04:05Z')`, evidenceID, quoted))
	return legacyDB(t, statements...)
}

// noisyOutput returns size bytes of output that compresses only a little, the
// shape a log of many distinct tokens has.
func noisyOutput(size int) string {
	words := make([]string, 256)
	for i := range words {
		words[i] = fmt.Sprintf("word%03d", i)
	}
	rng := mrand.New(mrand.NewPCG(3, 5))
	var sb strings.Builder
	for sb.Len() < size {
		sb.WriteString(words[rng.IntN(len(words))])
		sb.WriteByte(' ')
	}
	return sb.String()
}

// countFiles reports how many files a directory holds, zero when it is missing.
func countFiles(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("read %s: %v", dir, err)
	}
	return len(entries)
}

func TestMigrateSpillsAnEvidenceOutputThatGrewTooLarge(t *testing.T) {
	ctx := context.Background()
	output := noisyOutput(400 << 10)
	source := legacyEvidenceDB(t, "ev-big", output)
	dir := t.TempDir()
	target := filepath.Join(dir, "hivework.db")
	spill := filepath.Join(dir, "evidence")

	report, err := Migrate(ctx, Options{SourcePath: source, TargetPath: target, EvidenceSpillDir: spill, EvidenceThreshold: 32 << 10})
	if err != nil {
		t.Fatalf("Migrate(): %v", err)
	}
	if got := report.Table("evidence").Migrated; got != 1 {
		t.Fatalf("evidence migrated = %d, want 1", got)
	}
	if countFiles(t, spill) != 1 {
		t.Fatalf("spill directory holds %d files, want the one spilled output", countFiles(t, spill))
	}

	st, err := store.Open(ctx, target)
	if err != nil {
		t.Fatalf("open target: %v", err)
	}
	defer func() { _ = st.Close() }()

	var (
		stored string
		path   string
		codec  string
		full   int
	)
	if err := st.ReadDB().QueryRowContext(ctx,
		`SELECT output, output_path, output_codec, output_bytes FROM evidence WHERE evidence_id = ?`, "ev-big").
		Scan(&stored, &path, &codec, &full); err != nil {
		t.Fatalf("read imported evidence: %v", err)
	}
	if stored != "" {
		t.Fatalf("imported row holds %d bytes of output, want them spilled", len(stored))
	}
	if filepath.Dir(path) != spill {
		t.Fatalf("output_path = %q, want a file inside %q", path, spill)
	}
	if codec != store.CodecDeflate {
		t.Fatalf("output_codec = %q, want %q", codec, store.CodecDeflate)
	}
	if full != len(output) {
		t.Fatalf("output_bytes = %d, want %d", full, len(output))
	}
	back, err := st.EvidenceOutput(ctx, "ev-big")
	if err != nil {
		t.Fatalf("EvidenceOutput(): %v", err)
	}
	if back != output {
		t.Fatalf("EvidenceOutput() returned %d bytes, want the %d bytes imported", len(back), len(output))
	}

	if report.Maintenance == nil {
		t.Fatal("report.Maintenance is nil, want the checkpoint the run finished with")
	}
	if report.Maintenance.Retention != -1 {
		t.Fatalf("maintenance retention = %s, want the imported event log left alone", report.Maintenance.Retention)
	}
	if report.Maintenance.Checkpoint.Busy {
		t.Fatalf("maintenance checkpoint = %+v, want a passive checkpoint that never blocks", report.Maintenance.Checkpoint)
	}
}

func TestMigrateKeepsASmallEvidenceOutputInTheRow(t *testing.T) {
	ctx := context.Background()
	source := legacyEvidenceDB(t, "ev-small", "unit suite passed")
	dir := t.TempDir()
	target := filepath.Join(dir, "hivework.db")
	spill := filepath.Join(dir, "evidence")

	if _, err := Migrate(ctx, Options{SourcePath: source, TargetPath: target, EvidenceSpillDir: spill}); err != nil {
		t.Fatalf("Migrate(): %v", err)
	}
	if got := countFiles(t, spill); got != 0 {
		t.Fatalf("spill directory holds %d files, want a small output kept in the row", got)
	}

	st, err := store.Open(ctx, target)
	if err != nil {
		t.Fatalf("open target: %v", err)
	}
	defer func() { _ = st.Close() }()
	back, err := st.EvidenceOutput(ctx, "ev-small")
	if err != nil {
		t.Fatalf("EvidenceOutput(): %v", err)
	}
	if back != "unit suite passed" {
		t.Fatalf("EvidenceOutput() = %q, want the imported output", back)
	}
}

func TestMigrateDoesNotSpillDuringADryRun(t *testing.T) {
	ctx := context.Background()
	output := noisyOutput(400 << 10)
	source := legacyEvidenceDB(t, "ev-dry", output)
	dir := t.TempDir()
	spill := filepath.Join(dir, "evidence")

	report, err := Migrate(ctx, Options{SourcePath: source, TargetPath: filepath.Join(dir, "hivework.db"), DryRun: true, EvidenceSpillDir: spill, EvidenceThreshold: 32 << 10})
	if err != nil {
		t.Fatalf("dry run Migrate(): %v", err)
	}
	if got := report.Table("evidence").Migrated; got != 1 {
		t.Fatalf("dry run evidence migrated = %d, want 1", got)
	}
	if got := countFiles(t, spill); got != 0 {
		t.Fatalf("a dry run wrote %d spill files, want none", got)
	}
	if report.Maintenance != nil {
		t.Fatalf("a dry run reported maintenance %+v, want none", report.Maintenance)
	}
}

func TestMigrateSpillsTheSameEvidenceOutputOnce(t *testing.T) {
	ctx := context.Background()
	output := noisyOutput(400 << 10)
	source := legacyEvidenceDB(t, "ev-repeat", output)
	dir := t.TempDir()
	target := filepath.Join(dir, "hivework.db")
	spill := filepath.Join(dir, "evidence")
	opts := Options{SourcePath: source, TargetPath: target, EvidenceSpillDir: spill, EvidenceThreshold: 32 << 10}

	if _, err := Migrate(ctx, opts); err != nil {
		t.Fatalf("first Migrate(): %v", err)
	}
	if got := countFiles(t, spill); got != 1 {
		t.Fatalf("spill directory holds %d files after the first run, want 1", got)
	}
	second, err := Migrate(ctx, opts)
	if err != nil {
		t.Fatalf("second Migrate(): %v", err)
	}
	if got := second.Table("evidence").Skipped; got != 1 {
		t.Fatalf("second run evidence skipped = %d, want the already imported row to be skipped", got)
	}
	if got := countFiles(t, spill); got != 1 {
		t.Fatalf("spill directory holds %d files after the second run, want the single file kept", got)
	}

	st, err := store.Open(ctx, target)
	if err != nil {
		t.Fatalf("open target: %v", err)
	}
	defer func() { _ = st.Close() }()
	back, err := st.EvidenceOutput(ctx, "ev-repeat")
	if err != nil {
		t.Fatalf("EvidenceOutput(): %v", err)
	}
	if back != output {
		t.Fatalf("EvidenceOutput() returned %d bytes after the second run, want the %d bytes imported", len(back), len(output))
	}
}
