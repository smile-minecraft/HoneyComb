// Package migrate imports a legacy SmileWork SQLite database into a HiveWork
// database without losing rows, and without importing them twice.
//
// The migrator reads the legacy database read-only, resolves every legacy table
// and column by name (accepting the older spellings), preserves identifiers and
// timestamps, and records each source to target pair in the id_mappings table.
// A second run over the same source therefore finds every row already mapped
// and writes nothing: no duplicate rows, no duplicate events, only skipped
// counts.
//
// Options.DryRun reports exactly what a real run would do while writing nothing
// at all, neither rows nor mappings nor events.
package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
)

// DefaultDomainSlug is the domain every imported row is attached to when the
// legacy database has no domain of its own.
const DefaultDomainSlug = "work"

// Options configures one migration run.
type Options struct {
	// SourcePath is the legacy database, opened read-only.
	SourcePath string
	// TargetPath is the HiveWork database to import into.
	TargetPath string
	// DomainSlug names the domain created (or reused) for rows that have none.
	// An empty slug uses DefaultDomainSlug.
	DomainSlug string
	// DryRun reports what would be imported while writing nothing.
	DryRun bool
	// ExistingProjectsOnly imports only the projects the target database
	// already knows, either by identifier or by registered directory. Rows that
	// belong to any other project are skipped instead of being imported or
	// pushed into the global layer.
	ExistingProjectsOnly bool
	// ProjectFilters limits the import to the named projects. Each entry names
	// a project by identifier, name or registered directory, on either side of
	// the migration, and an empty list imports every project. Combined with
	// ExistingProjectsOnly both filters must accept the project.
	ProjectFilters []string
	// EvidenceSpillDir holds the compressed evidence outputs that grew too
	// large to keep in the database. An empty value writes them to an
	// evidence directory beside the target database.
	EvidenceSpillDir string
	// EvidenceThreshold is the output size from which an evidence row is
	// compressed and, when it stays large, spilled out of the database. Zero
	// uses store.DefaultEvidenceThreshold; a negative value imports every
	// output verbatim.
	EvidenceThreshold int
	// Now overrides the clock, so tests can assert on stored timestamps.
	Now func() time.Time
}

// validate checks the options and fills in the defaults.
func (o *Options) validate() error {
	o.SourcePath = strings.TrimSpace(o.SourcePath)
	o.TargetPath = strings.TrimSpace(o.TargetPath)
	o.DomainSlug = strings.ToLower(strings.TrimSpace(o.DomainSlug))
	if o.DomainSlug == "" {
		o.DomainSlug = DefaultDomainSlug
	}
	filters := make([]string, 0, len(o.ProjectFilters))
	for _, filter := range o.ProjectFilters {
		if trimmed := strings.TrimSpace(filter); trimmed != "" {
			filters = append(filters, trimmed)
		}
	}
	o.ProjectFilters = filters
	o.EvidenceSpillDir = strings.TrimSpace(o.EvidenceSpillDir)
	if o.EvidenceSpillDir == "" && o.TargetPath != "" {
		o.EvidenceSpillDir = filepath.Join(filepath.Dir(o.TargetPath), store.DefaultEvidenceDirName)
	}
	if o.EvidenceThreshold == 0 {
		o.EvidenceThreshold = store.DefaultEvidenceThreshold
	}
	switch {
	case o.SourcePath == "":
		return errors.New("migrate: source database path is required")
	case o.TargetPath == "":
		return errors.New("migrate: target database path is required")
	case o.SourcePath == o.TargetPath:
		return errors.New("migrate: source and target databases must differ")
	}
	return nil
}

// TableReport counts what happened to one legacy table.
type TableReport struct {
	// SourceTable is the legacy table name, empty when the source has none.
	SourceTable string `json:"sourceTable"`
	// TargetTable is the HiveWork table the rows landed in.
	TargetTable string `json:"targetTable"`
	// Scanned is the number of legacy rows read.
	Scanned int `json:"scanned"`
	// Migrated is the number of rows written.
	Migrated int `json:"migrated"`
	// Skipped is the number of rows already present, so a replay skips them.
	Skipped int `json:"skipped"`
	// Failed is the number of rows that could not be imported.
	Failed int `json:"failed"`
}

// Report is the outcome of one migration run.
type Report struct {
	// DryRun reports whether anything was written.
	DryRun bool `json:"dryRun"`
	// Source and Target are the database paths of the run.
	Source string `json:"source"`
	Target string `json:"target"`
	// DomainSlug is the domain rows without one were attached to.
	DomainSlug string `json:"domainSlug"`
	// StartedAt and DurationMS describe when the run happened.
	StartedAt  time.Time `json:"startedAt"`
	DurationMS int64     `json:"durationMs"`
	// Tables holds one entry per legacy table, in import order.
	Tables []TableReport `json:"tables"`
	// Scanned, Migrated, Skipped and Failed are the totals over every table.
	Scanned  int `json:"scanned"`
	Migrated int `json:"migrated"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
	// Maintenance reports the checkpoint and the incremental vacuum the run
	// finished with, so an import leaves a database that is not carrying the
	// free pages the import itself created.
	Maintenance *store.MaintenanceReport `json:"maintenance,omitempty"`
	// Warnings explains every row that was skipped or altered.
	Warnings []string `json:"warnings,omitempty"`
}

// Table returns the report of one legacy table, or a zero report when the
// source did not have it.
func (r Report) Table(name string) TableReport {
	for _, table := range r.Tables {
		if table.SourceTable == name || table.TargetTable == name {
			return table
		}
	}
	return TableReport{SourceTable: name}
}

// reportBuilder accumulates per table counts during a run.
type reportBuilder struct {
	report *Report
	index  map[string]int
}

// newReportBuilder starts a report for one run.
func newReportBuilder(opts Options, started time.Time) *reportBuilder {
	return &reportBuilder{
		report: &Report{
			DryRun:     opts.DryRun,
			Source:     opts.SourcePath,
			Target:     opts.TargetPath,
			DomainSlug: opts.DomainSlug,
			StartedAt:  started.UTC(),
			Tables:     []TableReport{},
		},
		index: map[string]int{},
	}
}

// table returns the mutable report of one legacy table, creating it on first
// use so the report keeps import order.
func (b *reportBuilder) table(sourceTable, targetTable string) *TableReport {
	key := sourceTable + "\x00" + targetTable
	if position, ok := b.index[key]; ok {
		return &b.report.Tables[position]
	}
	b.report.Tables = append(b.report.Tables, TableReport{
		SourceTable: sourceTable,
		TargetTable: targetTable,
	})
	b.index[key] = len(b.report.Tables) - 1
	return &b.report.Tables[len(b.report.Tables)-1]
}

// warn records a warning line.
func (b *reportBuilder) warn(format string, args ...any) {
	b.report.Warnings = append(b.report.Warnings, fmt.Sprintf(format, args...))
}

// finish totals the per table counts.
func (b *reportBuilder) finish(elapsed time.Duration) Report {
	report := *b.report
	report.DurationMS = elapsed.Milliseconds()
	for _, table := range report.Tables {
		report.Scanned += table.Scanned
		report.Migrated += table.Migrated
		report.Skipped += table.Skipped
		report.Failed += table.Failed
	}
	report.Tables = append([]TableReport(nil), report.Tables...)
	return report
}

// session carries the state of one migration run.
type session struct {
	src *sourceDB
	st  *store.Store
	tx  *sql.Tx
	// readDB is the read-only target handle a dry run probes. It is nil when
	// there is no target database yet, in which case every probe reports that
	// the row is missing.
	readDB *sql.DB
	// planned holds the ids a dry run would have created, so a later probe in
	// the same run sees them as present.
	planned map[string]map[string]bool
	// workProjects maps a work id to its project id, so a dry run resolves the
	// project of a work item it did not write.
	workProjects map[string]string
	opts         Options
	dryRun       bool
	clock        func() time.Time
	mappings     *mappingCache
	builder      *reportBuilder
	// defaultDomainID is the domain rows without one are attached to.
	defaultDomainID string
	// sourceEntryIDs maps a legacy knowledge entry row id to the destination
	// row id, so stored embeddings keep pointing at their entry.
	sourceEntryIDs map[string]int64
	// newEntryIDs maps a destination knowledge_id to its row id, so revisions
	// can be attached without another query.
	newEntryIDs map[string]int64
	// domainTable, projectTable and workTable remember the legacy table names
	// actually found, so cross references resolve through the right mappings.
	domainTable    string
	projectTable   string
	workTable      string
	knowledgeTable string
	// importedEntries records the memory entries this run wrote, so a missing
	// version snapshot can be filled in.
	importedEntries []importedEntry
	// plannedRevisions tracks the versions a dry run would write, keyed by
	// "row:<sourceRowID>" or "kn:<knowledgeID>" and then by version, so a second
	// legacy row that resolves to the same entry version is counted as skipped
	// and ensureRevisionCoverage does not double-count a synthetic baseline.
	plannedRevisions map[string]map[int64]bool
	// legacySnapshots holds the snapshot file of every legacy version row, keyed
	// by legacy entry row id and version.
	legacySnapshots map[string]map[int64]legacySnapshot
	// legacyEntryMeta holds the entry level content of every legacy memory
	// entry, so a version row inherits what the version table did not keep.
	legacyEntryMeta map[string]legacyEntryMeta
	// entryRowKnowledgeIDs maps a legacy entry row id to its knowledge id, so a
	// dry run knows which target entry the versions of that row belong to.
	entryRowKnowledgeIDs map[string]string
	// projects records the destination projects this run created, aligned or
	// already mapped, so a dry run resolves them without rows and a later row
	// aligns with a project this run planned.
	projects map[string]projectTarget
	// selectedProjects holds the destination project ids this run imports. It is
	// only consulted while a project filter is active.
	selectedProjects map[string]bool
	// skippedWork records the legacy work items a project filter left out, so
	// their dependent rows are skipped instead of reported as broken.
	skippedWork map[string]bool
	// skippedKnowledge and skippedEntryRows record the legacy memory entries a
	// project filter left out, by knowledge id and by legacy row id, so their
	// versions and embeddings are skipped with them.
	skippedKnowledge map[string]bool
	skippedEntryRows map[string]bool
}

// importedEntry is one memory entry written by this run.
type importedEntry struct {
	knowledgeID    string
	sourceRowID    string
	rowID          int64
	currentVersion int64
	title          string
	description    string
	body           string
	scopePaths     string
	tags           string
	updatedBy      string
	updatedAt      string
}

// now returns the current time of the run.
func (s *session) now() time.Time {
	if s.clock != nil {
		return s.clock().UTC()
	}
	return time.Now().UTC()
}

// rowScanner is the part of *sql.Row the importers use.
type rowScanner interface {
	Scan(dest ...any) error
}

// missingRow reports every scan as sql.ErrNoRows, which is how a dry run
// against a target database that does not exist yet answers a probe without
// creating anything.
type missingRow struct{}

// Scan always reports a missing row.
func (missingRow) Scan(dest ...any) error { return sql.ErrNoRows }

// queryRow reads one row from the transaction. A dry run has no transaction, so
// it reads the target database directly, or reports a missing row when there is
// no target to read.
func (s *session) queryRow(ctx context.Context, query string, args ...any) rowScanner {
	switch {
	case s.tx != nil:
		return s.tx.QueryRowContext(ctx, query, args...)
	case s.readDB != nil:
		return s.readDB.QueryRowContext(ctx, query, args...)
	default:
		return missingRow{}
	}
}

// query reads rows from the transaction, or from the read-only target handle
// during a dry run. A dry run without a target database reports a missing row,
// so callers treat the target as empty.
func (s *session) query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	switch {
	case s.tx != nil:
		return s.tx.QueryContext(ctx, query, args...)
	case s.readDB != nil:
		return s.readDB.QueryContext(ctx, query, args...)
	default:
		return nil, sql.ErrNoRows
	}
}

// exec writes one statement. A dry run executes nothing and reports success.
func (s *session) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if s.dryRun {
		return nil, nil
	}
	if s.tx == nil {
		return nil, errors.New("migrate: write outside a transaction")
	}
	return s.tx.ExecContext(ctx, query, args...)
}

// appendEvent records one migration event inside the transaction. A dry run
// records nothing.
func (s *session) appendEvent(ctx context.Context, record store.EventRecord) error {
	if s.dryRun {
		return nil
	}
	record.Kind = "migration.imported"
	if record.Actor == "" {
		record.Actor = "migrate"
	}
	if record.CreatedAt.IsZero() {
		record.CreatedAt = s.now()
	}
	return s.st.AppendEventTx(ctx, s.tx, &record)
}

// Migrate imports the legacy database named in opts into the HiveWork database
// named in opts and reports what happened.
func Migrate(ctx context.Context, opts Options) (Report, error) {
	started := time.Now().UTC()
	if err := opts.validate(); err != nil {
		return Report{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	builder := newReportBuilder(opts, started)

	source, err := openSource(ctx, opts.SourcePath)
	if err != nil {
		return *builder.report, err
	}
	defer func() { _ = source.Close() }()

	if opts.DryRun {
		return dryRun(ctx, opts, source, builder, started)
	}

	st, err := store.Open(ctx, opts.TargetPath)
	if err != nil {
		return *builder.report, fmt.Errorf("migrate: open target: %w", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Migrate(ctx); err != nil {
		return *builder.report, fmt.Errorf("migrate: migrate target schema: %w", err)
	}

	s := &session{
		src:            source,
		st:             st,
		opts:           opts,
		dryRun:         opts.DryRun,
		clock:          opts.Now,
		mappings:       newMappingCache(),
		builder:        builder,
		sourceEntryIDs: map[string]int64{},
		newEntryIDs:    map[string]int64{},
	}

	if err := ensureIDMappings(ctx, st.DB()); err != nil {
		return *builder.report, err
	}

	if err := st.WithTx(ctx, func(tx *sql.Tx) error {
		s.tx = tx
		return s.runAll(ctx)
	}); err != nil {
		return builder.finish(time.Since(started)), err
	}

	// The import is done, so the database is checkpointed and the pages the
	// import itself freed are reclaimed incrementally. The event log is left
	// alone: a migration keeps the history it just imported.
	maintenance, err := st.RunMaintenance(ctx, store.MaintenanceOptions{
		EventRetention: -1,
		Now:            opts.Now,
		Evidence:       store.EvidenceOptions{Dir: opts.EvidenceSpillDir, Threshold: -1},
	})
	if err != nil {
		return builder.finish(time.Since(started)), fmt.Errorf("migrate: maintain target: %w", err)
	}
	builder.report.Maintenance = &maintenance
	return builder.finish(time.Since(started)), nil
}

// openTargetReadOnly opens an existing HiveWork database read-only for a dry
// run. It returns a nil handle when the target file does not exist yet, so a dry
// run never creates a database.
func openTargetReadOnly(ctx context.Context, path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("migrate: stat target %s: %w", path, err)
	}
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(path))
	if err != nil {
		return nil, fmt.Errorf("migrate: open target: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate: open target %s: %w", path, err)
	}
	return db, nil
}

// dryRun counts what a migration would import without writing anything: the
// target is opened read-only, no schema object is created and no row, mapping
// or event is written.
func dryRun(ctx context.Context, opts Options, source *sourceDB, builder *reportBuilder, started time.Time) (Report, error) {
	readDB, err := openTargetReadOnly(ctx, opts.TargetPath)
	if err != nil {
		return *builder.report, err
	}
	if readDB != nil {
		defer func() { _ = readDB.Close() }()
	}
	s := &session{
		src:            source,
		readDB:         readDB,
		opts:           opts,
		dryRun:         true,
		clock:          opts.Now,
		mappings:       newMappingCache(),
		builder:        builder,
		sourceEntryIDs: map[string]int64{},
		newEntryIDs:    map[string]int64{},
	}
	if err := s.runAll(ctx); err != nil {
		return builder.finish(time.Since(started)), err
	}
	return builder.finish(time.Since(started)), nil
}

// runAll runs every importer in dependency order: a row is imported only after
// the rows it references.
func (s *session) runAll(ctx context.Context) error {
	if err := s.importDomains(ctx); err != nil {
		return err
	}
	if err := s.ensureDefaultDomain(ctx); err != nil {
		return err
	}
	if err := s.importProjects(ctx); err != nil {
		return err
	}
	if err := s.importWorktrees(ctx); err != nil {
		return err
	}
	if err := s.importWorkItems(ctx); err != nil {
		return err
	}
	if err := s.importWorkDependencies(ctx); err != nil {
		return err
	}
	if err := s.importEvidence(ctx); err != nil {
		return err
	}
	if err := s.importEvents(ctx); err != nil {
		return err
	}
	if err := s.importKnowledge(ctx); err != nil {
		return err
	}
	if err := s.importSignals(ctx); err != nil {
		return err
	}
	if err := s.importTelemetry(ctx); err != nil {
		return err
	}
	return s.importTranscripts(ctx)
}
