package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/acpserver"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/mcpserver"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// serveOptions are the flags shared by the acp and mcp commands.
type serveOptions struct {
	dataDir   string
	model     string
	worktree  string
	branch    string
	scopes    stringList
	presets   stringList
	workID    string
	projectID string
	localIPC  bool
	careful   bool
}

// localIPCFlagUsage documents the macOS-only local IPC switch. Seatbelt's
// "localhost" host matches every address assigned to a local interface and
// inbound rules cannot be narrowed to loopback, so listeners bound to 0.0.0.0
// are reachable by other machines on the same networks.
const localIPCFlagUsage = "allow local IPC in the macOS sandbox: loopback TCP/UDP, unix sockets in writable directories and PTYs " +
	"(off by default; only macOS seatbelt supports it; Linux rejects it and Windows keeps refusing execution; " +
	"Seatbelt's localhost covers all local interface addresses and cannot restrict peers connecting to a 0.0.0.0 listener, " +
	"so enable it only for local tests)"

// carefulFlagUsage documents the careful mode switch.
const carefulFlagUsage = "careful mode: the bee lists what can go wrong before it changes files, the harness checks that " +
	"every listed test failed first and passes now, and an independent reviewer must accept the change before it is published " +
	"(off by default; takes longer and costs more)"

// parseServeOptions parses the flags of a stdio server command.
func parseServeOptions(command string, args []string, errOut io.Writer) (serveOptions, error) {
	opts := serveOptions{}
	flags := flag.NewFlagSet("workbee "+command, flag.ContinueOnError)
	flags.SetOutput(errOut)
	flags.StringVar(&opts.dataDir, "data-dir", "", "directory of telemetry.jsonl, transcripts and sessions")
	flags.StringVar(&opts.model, "model", "", "model identifier of the spawned bees (default "+defaultModel+")")
	flags.StringVar(&opts.worktree, "worktree", "", "worktree directory of the spawned bees (default the current directory)")
	flags.StringVar(&opts.branch, "branch", "", "branch the spawned bees may publish")
	flags.Var(&opts.scopes, "scope", "glob pattern the spawned bees may write; repeat or comma separate")
	flags.Var(&opts.presets, "allowed-preset", "command preset the sandbox allows; repeat or comma separate")
	flags.StringVar(&opts.workID, "work-id", "", "work item the spawned bees are attributed to")
	flags.StringVar(&opts.projectID, "project-id", "", "project the spawned bees are attributed to")
	flags.BoolVar(&opts.localIPC, "local-ipc", false, localIPCFlagUsage)
	flags.BoolVar(&opts.careful, "careful", false, carefulFlagUsage)
	flags.Usage = func() {
		fmt.Fprintf(errOut, "Usage: workbee %s [flags]\n", command)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return opts, err
	}
	if flags.NArg() > 0 {
		return opts, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return opts, nil
}

// acpCommand serves the Agent Client Protocol on stdio.
func acpCommand(ctx context.Context, args []string, io0 streams) int {
	opts, err := parseServeOptions("acp", args, io0.err)
	if err != nil {
		return flagError(io0, "acp", err)
	}
	worktree, err := resolveWorktree(opts.worktree)
	if err != nil {
		fmt.Fprintf(io0.err, "workbee acp: %v\n", err)
		return exitError
	}
	dataDir := resolveDataDir(opts.dataDir)

	broker, err := swarm.NewBroker(swarm.Config{DataDir: dataDir})
	if err != nil {
		fmt.Fprintf(io0.err, "workbee acp: %v\n", err)
		return exitError
	}
	defer closeBroker(broker)

	server, err := acpserver.New(acpserver.Config{
		Broker:  broker,
		DataDir: dataDir,
		In:      io0.in,
		Out:     io0.out,
		Defaults: acpserver.RunDefaults{
			Model:          resolveModel(opts.model),
			WorktreePath:   worktree,
			BranchName:     strings.TrimSpace(opts.branch),
			ProjectID:      strings.TrimSpace(opts.projectID),
			WorkID:         strings.TrimSpace(opts.workID),
			ScopePaths:     opts.scopes.copy(),
			AllowedPresets: opts.presets.copy(),
			LocalIPC:       opts.localIPC,
			Careful:        opts.careful,
		},
	})
	if err != nil {
		fmt.Fprintf(io0.err, "workbee acp: %v\n", err)
		return exitError
	}
	defer func() { _ = server.Close() }()

	if err := server.Serve(ctx); err != nil {
		fmt.Fprintf(io0.err, "workbee acp: %v\n", err)
		return exitError
	}
	return exitOK
}

// mcpCommand serves the Model Context Protocol on stdio.
func mcpCommand(ctx context.Context, args []string, io0 streams) int {
	opts, err := parseServeOptions("mcp", args, io0.err)
	if err != nil {
		return flagError(io0, "mcp", err)
	}
	worktree, err := resolveWorktree(opts.worktree)
	if err != nil {
		fmt.Fprintf(io0.err, "workbee mcp: %v\n", err)
		return exitError
	}
	dataDir := resolveDataDir(opts.dataDir)

	broker, err := swarm.NewBroker(swarm.Config{DataDir: dataDir})
	if err != nil {
		fmt.Fprintf(io0.err, "workbee mcp: %v\n", err)
		return exitError
	}
	defer closeBroker(broker)

	server, err := mcpserver.New(mcpserver.Config{
		Broker: broker,
		In:     io0.in,
		Out:    io0.out,
		Defaults: mcpserver.RunDefaults{
			Model:          resolveModel(opts.model),
			WorktreePath:   worktree,
			BranchName:     strings.TrimSpace(opts.branch),
			ProjectID:      strings.TrimSpace(opts.projectID),
			WorkID:         strings.TrimSpace(opts.workID),
			ScopePaths:     opts.scopes.copy(),
			AllowedPresets: opts.presets.copy(),
			LocalIPC:       opts.localIPC,
			Careful:        opts.careful,
		},
	})
	if err != nil {
		fmt.Fprintf(io0.err, "workbee mcp: %v\n", err)
		return exitError
	}
	defer func() { _ = server.Close() }()

	if err := server.Serve(ctx); err != nil {
		fmt.Fprintf(io0.err, "workbee mcp: %v\n", err)
		return exitError
	}
	return exitOK
}

// resolveWorktree resolves the working directory of a bee: the flag, then the
// current directory.
func resolveWorktree(flagValue string) (string, error) {
	if value := strings.TrimSpace(flagValue); value != "" {
		return value, nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolve the working directory: %w", err)
	}
	return dir, nil
}
