package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
)

// statusOrder fixes the order work counts are printed in, so the output of two
// runs is comparable.
var statusOrder = []string{"open", "in_progress", "blocked", "review", "done", "cancelled"}

// runStatus implements "hivework status".
func runStatus(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlagSet("status", stderr)
	db := flags.String("db", "", "path of the HiveWork database")
	project := flags.String("project", "", "restrict the summary to one project")
	listLimit := flags.Int("list", 0, "cap how many work items are listed per state")
	asJSON := flags.Bool("json", false, "print the summary as JSON")
	if code, ok := parseArgs(flags, args, stderr); !ok {
		return code
	}

	eng, err := openEngine(ctx, databasePath(*db))
	if err != nil {
		return fail(stderr, "open database: %v", err)
	}
	defer func() { _ = eng.Close() }()

	summary, err := eng.Summary(ctx, engine.SummaryInput{
		ProjectID: *project,
		ListLimit: *listLimit,
	})
	if err != nil {
		return fail(stderr, "read summary: %v", err)
	}
	if *asJSON {
		if err := printJSON(stdout, summary); err != nil {
			return fail(stderr, "write summary: %v", err)
		}
		return exitOK
	}
	if err := printSummary(stdout, summary); err != nil {
		return fail(stderr, "write summary: %v", err)
	}
	return exitOK
}

// printSummary renders the summary for a terminal.
func printSummary(out io.Writer, summary engine.Summary) error {
	writer := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(writer, "hivework %s (protocol %s)\n", version, summary.ProtocolVersion)
	fmt.Fprintf(writer, "database\t%s\n", summary.DatabasePath)
	fmt.Fprintf(writer, "generated\t%s\n", summary.GeneratedAt.Format(time.RFC3339))
	fmt.Fprintln(writer)

	fmt.Fprintf(writer, "domains (%d)\n", len(summary.Domains))
	for _, domain := range summary.Domains {
		fmt.Fprintf(writer, "  %s\t%s\t%s\n", domain.ID, domain.Slug, domain.Name)
	}
	if len(summary.Domains) == 0 {
		fmt.Fprintln(writer, "  (none)")
	}
	fmt.Fprintln(writer)

	fmt.Fprintf(writer, "projects (%d)\n", len(summary.Projects))
	for _, project := range summary.Projects {
		fmt.Fprintf(writer, "  %s\t%s\t%s\tdomain=%s\n",
			project.ID, project.Name, project.RootPath, project.DomainID)
	}
	if len(summary.Projects) == 0 {
		fmt.Fprintln(writer, "  (none)")
	}
	fmt.Fprintln(writer)

	fmt.Fprintf(writer, "work items\t%d\n", summary.TotalWork)
	for _, status := range statusOrder {
		fmt.Fprintf(writer, "  %s\t%d\n", status, summary.WorkCounts[status])
	}
	for _, status := range unknownStatuses(summary.WorkCounts) {
		fmt.Fprintf(writer, "  %s\t%d\n", status, summary.WorkCounts[status])
	}
	fmt.Fprintln(writer)

	printWorkList(writer, "in progress", summary.InProgress)
	printWorkList(writer, "in review", summary.InReview)

	fmt.Fprintf(writer, "open signals\t%d\n", summary.SignalsOpen)
	fmt.Fprintf(writer, "memory entries\t%d\n", summary.KnowledgeTotal)
	return writer.Flush()
}

// unknownStatuses lists stored statuses the fixed order does not know about, so
// a count is never hidden.
func unknownStatuses(counts map[string]int) []string {
	known := map[string]bool{}
	for _, status := range statusOrder {
		known[status] = true
	}
	extra := make([]string, 0, len(counts))
	for status := range counts {
		if !known[status] {
			extra = append(extra, status)
		}
	}
	sort.Strings(extra)
	return extra
}

// printWorkList renders one titled list of work items.
func printWorkList(out io.Writer, title string, items []engine.Work) {
	fmt.Fprintf(out, "%s (%d)\n", title, len(items))
	for _, item := range items {
		details := make([]string, 0, 3)
		if owner := strings.TrimSpace(item.Owner); owner != "" {
			details = append(details, "owner="+owner)
		}
		if item.LeaseExpiresAt != nil {
			details = append(details, "lease="+item.LeaseExpiresAt.Format(time.RFC3339))
		}
		if risk := strings.TrimSpace(item.Risk); risk != "" {
			details = append(details, "risk="+risk)
		}
		if len(details) == 0 {
			details = append(details, "unassigned")
		}
		fmt.Fprintf(out, "  %s\t%s\t%s\t%s\n", item.WorkID, item.Status, item.Title, strings.Join(details, " "))
	}
	if len(items) == 0 {
		fmt.Fprintln(out, "  (none)")
	}
	fmt.Fprintln(out)
}
