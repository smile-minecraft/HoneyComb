// Command workbee is the standalone WorkBee 2.0 binary: one static, CGO free
// executable that can run a single bee, serve the Agent Client Protocol on
// stdio, serve the Model Context Protocol on stdio and report its own health.
//
// It shares the swarm broker library with the in process embedders, so the
// concurrency limits, the resource throttling and the observability sinks behave
// the same in both modes.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/pkg/dataroot"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// Exit codes of the binary.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// defaultModel is the model a bee uses when no --model flag and no WORKBEE_MODEL
// environment variable is given.
const defaultModel = "claude-sonnet-4-5"

// version is the CLI release version, replaced at build time through
// -ldflags "-X main.version=...". When it is empty, the CLI reports the
// linked swarm package version instead.
var version = ""

// reportedVersion is the version the CLI prints: the injected build version
// when there is one, else the swarm package version.
func reportedVersion() string {
	if version != "" {
		return version
	}
	return swarm.Version
}

// Environment variables read by the binary.
const (
	dataDirEnv = "WORKBEE_DATA_DIR"
	modelEnv   = "WORKBEE_MODEL"
)

// streams carries the standard streams of one invocation so the commands can be
// driven from tests without touching the process streams.
type streams struct {
	in  io.Reader
	out io.Writer
	err io.Writer
}

// command is one subcommand of the binary.
type command struct {
	name    string
	summary string
	run     func(ctx context.Context, args []string, io0 streams) int
}

// commands reports the subcommands of the binary in usage order.
func commands() []command {
	return []command{
		{name: "run", summary: "run one bee and report its result", run: runCommand},
		{name: "acp", summary: "serve the Agent Client Protocol on stdio", run: acpCommand},
		{name: "mcp", summary: "serve the Model Context Protocol on stdio", run: mcpCommand},
		{name: "doctor", summary: "check the sandbox, git and configuration", run: doctorCommand},
		{name: "version", summary: "print the version and the protocol revision", run: versionCommand},
	}
}

func main() {
	os.Exit(dispatch(os.Args[1:], streams{in: os.Stdin, out: os.Stdout, err: os.Stderr}))
}

// dispatch routes one command line to its subcommand.
func dispatch(args []string, io0 streams) int {
	if len(args) == 0 {
		usage(io0.err)
		return exitUsage
	}
	switch args[0] {
	case "help", "-h", "--help":
		usage(io0.out)
		return exitOK
	}
	for _, cmd := range commands() {
		if cmd.name != args[0] {
			continue
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return cmd.run(ctx, args[1:], io0)
	}
	fmt.Fprintf(io0.err, "workbee: unknown command %q\n\n", args[0])
	usage(io0.err)
	return exitUsage
}

// usage writes the command overview.
func usage(w io.Writer) {
	fmt.Fprintf(w, "%s %s (protocol %s)\n\n", swarm.Name, reportedVersion(), protocol.Version)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  workbee <command> [flags]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	for _, cmd := range commands() {
		fmt.Fprintf(w, "  %-8s %s\n", cmd.name, cmd.summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Run \"workbee <command> -h\" for the flags of a command.")
}

// versionCommand prints the version of the binary.
func versionCommand(ctx context.Context, args []string, io0 streams) int {
	flags := flag.NewFlagSet("workbee version", flag.ContinueOnError)
	flags.SetOutput(io0.err)
	if err := flags.Parse(args); err != nil {
		return flagError(io0, "version", err)
	}
	fmt.Fprintf(io0.out, "%s %s (protocol %s)\n", swarm.Name, reportedVersion(), protocol.Version)
	return exitOK
}

// flagError reports a flag parsing failure and returns the exit code.
func flagError(io0 streams, command string, err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	fmt.Fprintf(io0.err, "workbee %s: %v\n", command, err)
	fmt.Fprintf(io0.err, "run \"workbee %s -h\" for the flags of the command\n", command)
	return exitUsage
}

// stringList collects a repeated or comma separated flag value.
type stringList []string

// String implements flag.Value.
func (l *stringList) String() string {
	if l == nil {
		return ""
	}
	return strings.Join(*l, ",")
}

// Set implements flag.Value.
func (l *stringList) Set(value string) error {
	for _, part := range strings.Split(value, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			*l = append(*l, trimmed)
		}
	}
	return nil
}

// copy returns an independent copy of the collected values.
func (l stringList) copy() []string {
	if len(l) == 0 {
		return nil
	}
	return append([]string(nil), l...)
}

// resolveDataDir resolves the data directory of the standalone mode: the flag,
// then WORKBEE_DATA_DIR, then <user config dir>/workbee. An empty result means
// records are dropped instead of written to disk.
func resolveDataDir(flagValue string) string {
	if value := strings.TrimSpace(flagValue); value != "" {
		return value
	}
	if value := strings.TrimSpace(os.Getenv(dataDirEnv)); value != "" {
		return value
	}
	dir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		return ""
	}
	return filepath.Join(dir, swarm.Name)
}

// resolveDataLayout derives the on-disk layout of the standalone mode from the
// data directory resolveDataDir selects, so spills, caches and worktree pools
// all live below one root instead of the system disk. A data directory below an
// unmounted /Volumes/<name> volume is rejected here and nothing is created.
func resolveDataLayout(flagValue string) (dataroot.Layout, error) {
	return dataroot.Resolve(resolveDataDir(flagValue))
}

// resolveModel resolves the model identifier of a bee: the flag, then
// WORKBEE_MODEL, then defaultModel.
func resolveModel(flagValue string) string {
	if value := strings.TrimSpace(flagValue); value != "" {
		return value
	}
	if value := strings.TrimSpace(os.Getenv(modelEnv)); value != "" {
		return value
	}
	return defaultModel
}
