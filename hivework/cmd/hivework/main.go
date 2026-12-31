// Command hivework is the standalone HiveWork governance CLI.
//
// It links the engine, the stdio MCP server and the legacy migrator into one
// static binary with no cgo and no dependency outside the Go standard library,
// so it can be built on its own with GOWORK=off.
//
//	hivework status   [--db path] [--project id] [--json]
//	hivework score    [--db path] [--role role] [--tags a,b] [--json]
//	hivework search   [--db path] [--layer layer] [--project id] [--limit n] <query>
//	hivework migrate  --from-smilework <src.db> [--db path] [--domain slug] [--dry-run]
//	                  [--existing-only] [--project id|name|path] [--json]
//	hivework project register --name <name> [--db path] [--domain-slug <slug>]
//	                  [--root <dir>] [--common-dir <dir>] [--id <projectId>] [--json]
//	hivework mcp      [--db path]
//	hivework verify-contracts [--root dir] [--json]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
)

// version is the CLI release version, replaced at build time through
// -ldflags "-X main.version=...".
var version = "dev"

// Environment and layout names the CLI reads.
const (
	// databaseEnvVar points the CLI at a database without repeating --db.
	databaseEnvVar = "HIVEWORK_DB"
	// defaultDatabasePath is used when neither --db nor the environment names
	// one. It stays inside the working directory on purpose, so the CLI never
	// reads or writes a per-user directory the caller did not choose.
	defaultDatabasePath = ".hivework/hivework.db"
)

// exit codes
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches one CLI invocation and returns its exit code.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return exitUsage
	}
	switch args[0] {
	case "status":
		return runStatus(ctx, args[1:], stdout, stderr)
	case "score":
		return runScore(ctx, args[1:], stdout, stderr)
	case "search":
		return runSearch(ctx, args[1:], stdout, stderr)
	case "migrate":
		return runMigrate(ctx, args[1:], stdout, stderr)
	case "project":
		return runProject(ctx, args[1:], stdout, stderr)
	case "verify-contracts":
		return runVerifyContracts(ctx, args[1:], stdout, stderr)
	case "mcp":
		return runMCP(ctx, args[1:], stdout, stderr)
	case "version", "--version", "-version":
		fmt.Fprintln(stdout, "hivework "+version)
		return exitOK
	case "help", "-h", "--help":
		printUsage(stdout)
		return exitOK
	default:
		fmt.Fprintf(stderr, "hivework: unknown command %q\n\n", args[0])
		printUsage(stderr)
		return exitUsage
	}
}

// printUsage writes the command overview.
func printUsage(out io.Writer) {
	fmt.Fprint(out, usageText)
}

// usageText is the command overview printed by help and on a usage error.
const usageText = "hivework - governance engine, MCP server and migrator\n" +
	"\n" +
	"Usage:\n" +
	"  hivework status  [--db <path>] [--project <id>] [--list <n>] [--json]\n" +
	"        Summarise domains, projects, work items by status, work in progress and\n" +
	"        work waiting for review.\n" +
	"\n" +
	"  hivework score   [--db <path>] [--role worker|reviewer|lead] [--model <name>]\n" +
	"                   [--tags a,b] [--json]\n" +
	"        Print the five dimension scorecard for a role and the routing\n" +
	"        recommendation it implies.\n" +
	"\n" +
	"  hivework search  [--db <path>] [--layer global|domain|project] [--domain <id>]\n" +
	"                   [--project <id>] [--limit <n>] [--tag <t>] [--json] <query>\n" +
	"        Search the three layer memory base with hybrid keyword and vector\n" +
	"        ranking.\n" +
	"\n" +
	"  hivework migrate --from-smilework <source.db> [--db <path>] [--domain <slug>]\n" +
	"                   [--dry-run] [--existing-only] [--project <id|name|path>] [--json]\n" +
	"        Import a legacy database losslessly. Replaying the same source writes\n" +
	"        nothing: every already migrated row is reported as skipped.\n" +
	"        A legacy project registered at the same directory as a project the\n" +
	"        target already has is merged into it instead of being created again.\n" +
	"        --existing-only imports only the projects the target already knows, and\n" +
	"        --project (repeatable) imports only the projects it names.\n" +
	"\n" +
	"  hivework project register --name <name> [--db <path>]\n" +
	"                   [--domain-slug <slug>] [--domain-id <id>] [--domain-name <name>]\n" +
	"                   [--id <projectId>] [--root <dir>] [--common-dir <dir>] [--json]\n" +
	"        Register a repository as a project so work items can be created in it.\n" +
	"        The domain is created when it is missing, which is what makes a fresh\n" +
	"        database usable.\n" +
	"\n" +
	"  hivework mcp     [--db <path>]\n" +
	"        Serve the Model Context Protocol over stdio.\n" +
	"\n" +
	"  hivework verify-contracts [--root <dir>] [--json]\n" +
	"        Suggest verification contracts for the project files in a worktree.\n" +
	"        Nothing runs and nothing is written: --json prints a document that can\n" +
	"        be saved as .hivework/verify-contracts.json.\n" +
	"\n" +
	"  hivework version | help\n" +
	"\n" +
	"The database comes from --db, then from the HIVEWORK_DB environment variable,\n" +
	"and otherwise from .hivework/hivework.db in the working directory.\n"

// databasePath resolves the database path from the flag, the environment and
// the default, in that order.
func databasePath(flagValue string) string {
	if trimmed := strings.TrimSpace(flagValue); trimmed != "" {
		return trimmed
	}
	if fromEnv := strings.TrimSpace(os.Getenv(databaseEnvVar)); fromEnv != "" {
		return fromEnv
	}
	return defaultDatabasePath
}

// openEngine opens the engine at path, creating the parent directory of the
// database the first time it is used.
func openEngine(ctx context.Context, path string) (engine.Engine, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create database directory %s: %w", dir, err)
		}
	}
	return engine.Open(ctx, path)
}

// printJSON writes value as indented JSON.
func printJSON(out io.Writer, value any) error {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", encoded)
	return err
}

// newFlagSet builds a flag set that reports its errors to stderr.
func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	return flags
}

// parseArgs parses flags and reports a usage failure.
func parseArgs(flags *flag.FlagSet, args []string, stderr io.Writer) (int, bool) {
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK, false
		}
		fmt.Fprintf(stderr, "%s: %v\n", flags.Name(), err)
		return exitUsage, false
	}
	return exitOK, true
}

// splitList parses a comma separated flag value.
func splitList(raw string) []string {
	items := []string{}
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			items = append(items, trimmed)
		}
	}
	return items
}

// fail writes an error line and returns the failure exit code.
func fail(stderr io.Writer, format string, args ...any) int {
	fmt.Fprintf(stderr, "hivework: "+format+"\n", args...)
	return exitFailure
}
