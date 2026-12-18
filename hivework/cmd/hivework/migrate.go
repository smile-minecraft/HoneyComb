package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/migrate"
)

// runMigrate implements "hivework migrate".
func runMigrate(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlagSet("migrate", stderr)
	source := flags.String("from-smilework", "", "path of the legacy source database")
	db := flags.String("db", "", "path of the HiveWork database to import into")
	domain := flags.String("domain", migrate.DefaultDomainSlug, "domain slug rows without a domain are attached to")
	dryRun := flags.Bool("dry-run", false, "report what would be imported without writing anything")
	asJSON := flags.Bool("json", false, "print the report as JSON")
	if code, ok := parseArgs(flags, args, stderr); !ok {
		return code
	}

	if strings.TrimSpace(*source) == "" {
		return fail(stderr, "migrate needs --from-smilework <source.db>")
	}
	target := databasePath(*db)
	if strings.TrimSpace(*db) == "" && target == defaultDatabasePath {
		return fail(stderr, "migrate needs --db <target.db> or the %s environment variable", databaseEnvVar)
	}

	report, err := migrate.Migrate(ctx, migrate.Options{
		SourcePath: *source,
		TargetPath: target,
		DomainSlug: *domain,
		DryRun:     *dryRun,
	})
	if err != nil {
		return fail(stderr, "migrate: %v", err)
	}
	if *asJSON {
		if err := printJSON(stdout, report); err != nil {
			return fail(stderr, "write report: %v", err)
		}
	} else if err := printReport(stdout, report); err != nil {
		return fail(stderr, "write report: %v", err)
	}
	if report.Failed > 0 {
		// A partial import is visible in the exit code so a script notices.
		return exitFailure
	}
	return exitOK
}

// printReport renders a migration report for a terminal.
func printReport(out io.Writer, report migrate.Report) error {
	writer := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	mode := "migration"
	if report.DryRun {
		mode = "dry run (nothing was written)"
	}
	fmt.Fprintf(writer, "%s\n", mode)
	fmt.Fprintf(writer, "source\t%s\n", report.Source)
	fmt.Fprintf(writer, "target\t%s\n", report.Target)
	fmt.Fprintf(writer, "domain\t%s\n", report.DomainSlug)
	fmt.Fprintf(writer, "duration\t%dms\n\n", report.DurationMS)

	fmt.Fprintln(writer, "table\tscanned\tmigrated\tskipped\tfailed")
	for _, table := range report.Tables {
		name := table.SourceTable
		if name == "" {
			name = table.TargetTable
		}
		fmt.Fprintf(writer, "%s\t%d\t%d\t%d\t%d\n",
			name, table.Scanned, table.Migrated, table.Skipped, table.Failed)
	}
	fmt.Fprintf(writer, "total\t%d\t%d\t%d\t%d\n\n",
		report.Scanned, report.Migrated, report.Skipped, report.Failed)

	if len(report.Warnings) > 0 {
		fmt.Fprintf(writer, "warnings (%d)\n", len(report.Warnings))
		for _, warning := range report.Warnings {
			fmt.Fprintf(writer, "  %s\n", warning)
		}
	}
	return writer.Flush()
}
