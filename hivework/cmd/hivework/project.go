package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
)

// defaultDomainSlug is the domain a project is registered under when the
// caller names none, matching the domain the migrator falls back to.
const defaultDomainSlug = "work"

// runProject implements "hivework project <subcommand>".
func runProject(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "hivework: project needs a subcommand")
		printUsage(stderr)
		return exitUsage
	}
	switch args[0] {
	case "register":
		return runProjectRegister(ctx, args[1:], stdout, stderr)
	case "remove", "unregister":
		return runProjectRemove(ctx, args[1:], stdout, stderr)
	case "help", "-h", "--help":
		printUsage(stdout)
		return exitOK
	default:
		fmt.Fprintf(stderr, "hivework: unknown project subcommand %q\n\n", args[0])
		printUsage(stderr)
		return exitUsage
	}
}

// runProjectRegister implements "hivework project register". Registering a
// project is what makes work_create usable on a fresh database: until a project
// exists there is nothing a work item can belong to.
func runProjectRegister(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlagSet("project register", stderr)
	db := flags.String("db", "", "path of the HiveWork database")
	projectID := flags.String("id", "", "project identifier to use instead of a generated one")
	name := flags.String("name", "", "project name")
	domainID := flags.String("domain-id", "", "existing domain the project belongs to")
	domainSlug := flags.String("domain-slug", defaultDomainSlug, "domain slug; the domain is created when it is missing")
	domainName := flags.String("domain-name", "", "display name of a domain created by --domain-slug")
	root := flags.String("root", "", "repository root of the project, the working directory by default")
	commonDir := flags.String("common-dir", "", "git common directory, <root>/.git by default")
	leadProfile := flags.String("lead-profile", "", "lead profile the project routes work to")
	asJSON := flags.Bool("json", false, "print the registered project as JSON")
	if code, ok := parseArgs(flags, args, stderr); !ok {
		return code
	}
	if strings.TrimSpace(*name) == "" {
		fmt.Fprintln(stderr, "hivework: project register needs --name")
		return exitUsage
	}

	rootPath := strings.TrimSpace(*root)
	if rootPath == "" {
		workingDirectory, err := os.Getwd()
		if err != nil {
			return fail(stderr, "resolve working directory: %v", err)
		}
		rootPath = workingDirectory
	}
	rootPath = filepath.Clean(rootPath)
	gitDir := strings.TrimSpace(*commonDir)
	if gitDir == "" {
		// A plain checkout keeps its git directory inside the root, which is
		// the shape the store requires for a project row.
		gitDir = filepath.Join(rootPath, ".git")
	}

	eng, err := openEngine(ctx, databasePath(*db))
	if err != nil {
		return fail(stderr, "open database: %v", err)
	}
	defer func() { _ = eng.Close() }()

	resolvedDomainID := strings.TrimSpace(*domainID)
	if resolvedDomainID == "" {
		domain, err := eng.EnsureDomain(ctx, engine.EnsureDomainInput{
			Slug: strings.TrimSpace(*domainSlug),
			Name: strings.TrimSpace(*domainName),
		})
		if err != nil {
			return fail(stderr, "register domain: %v", err)
		}
		resolvedDomainID = domain.ID
	}

	project, err := eng.RegisterProject(ctx, engine.RegisterProjectInput{
		ProjectID:   strings.TrimSpace(*projectID),
		DomainID:    resolvedDomainID,
		CommonDir:   gitDir,
		RootPath:    rootPath,
		Name:        strings.TrimSpace(*name),
		LeadProfile: strings.TrimSpace(*leadProfile),
	})
	if err != nil {
		return fail(stderr, "register project: %v", err)
	}
	if *asJSON {
		if err := printJSON(stdout, project); err != nil {
			return fail(stderr, "write project: %v", err)
		}
		return exitOK
	}
	writer := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(writer, "project\t%s\n", project.ID)
	fmt.Fprintf(writer, "name\t%s\n", project.Name)
	fmt.Fprintf(writer, "domain\t%s\n", project.DomainID)
	fmt.Fprintf(writer, "root\t%s\n", project.RootPath)
	fmt.Fprintf(writer, "common\t%s\n", project.CommonDir)
	if err := writer.Flush(); err != nil {
		return fail(stderr, "write project: %v", err)
	}
	return exitOK
}

// runProjectRemove implements "hivework project remove" (and "unregister").
// It removes the project record from the HiveWork database only and never
// deletes or modifies files on disk.
func runProjectRemove(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlagSet("project remove", stderr)
	db := flags.String("db", "", "path of the HiveWork database")
	projectID := flags.String("id", "", "project identifier to unregister")
	asJSON := flags.Bool("json", false, "print the removed project as JSON")
	if code, ok := parseArgs(flags, args, stderr); !ok {
		return code
	}
	id := strings.TrimSpace(*projectID)
	if id == "" {
		fmt.Fprintln(stderr, "hivework: project remove needs --id")
		return exitUsage
	}

	eng, err := openEngine(ctx, databasePath(*db))
	if err != nil {
		return fail(stderr, "open database: %v", err)
	}
	defer func() { _ = eng.Close() }()

	removed, err := eng.RemoveProject(ctx, engine.RemoveProjectInput{ProjectID: id})
	if err != nil {
		return fail(stderr, "remove project: %v", err)
	}
	if *asJSON {
		if err := printJSON(stdout, removed); err != nil {
			return fail(stderr, "write project: %v", err)
		}
		return exitOK
	}
	writer := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(writer, "removed\t%s\n", removed.ID)
	fmt.Fprintf(writer, "name\t%s\n", removed.Name)
	fmt.Fprintf(writer, "root\t%s\n", removed.RootPath)
	if err := writer.Flush(); err != nil {
		return fail(stderr, "write project: %v", err)
	}
	return exitOK
}
