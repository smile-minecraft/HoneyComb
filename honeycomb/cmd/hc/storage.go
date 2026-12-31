package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// storageAPI is the storage governor surface of the SDK client: what the data
// directory of the daemon holds right now and the one collection entry of this
// computer.
type storageAPI interface {
	client.HoneyCombClient

	// StorageStatus returns the usage, quotas, protection and last collection of
	// the data directory.
	StorageStatus(ctx context.Context) (protocol.StorageStatus, error)
	// StorageGC asks the storage governor to collect storage. A dry run reports
	// what would be collected without deleting anything.
	StorageGC(ctx context.Context, req protocol.StorageGCRequest) (protocol.StorageGCResult, error)
}

// connectStorage dials the daemon on socketPath and reports it as the typed
// storage surface. The caller closes the client it returns.
func (c *cli) connectStorage(socketPath string) (storageAPI, error) {
	daemon, err := c.connect(socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", socketPath, err)
	}
	typed, ok := daemon.(storageAPI)
	if !ok {
		_ = daemon.Close()
		return nil, fmt.Errorf("the client of %s does not serve the storage surface", socketPath)
	}
	return typed, nil
}

// runStorageCommand implements hc storage status and hc storage gc.
func (c *cli) runStorageCommand(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("storage needs a subcommand: status or gc")
	}
	switch args[0] {
	case "status":
		return c.cmdStorageStatus(args[1:])
	case "gc":
		return c.cmdStorageGC(args[1:])
	default:
		return c.usagef("unknown storage subcommand %q", args[0])
	}
}

// cmdStorageStatus implements hc storage status.
func (c *cli) cmdStorageStatus(args []string) int {
	fs := flag.NewFlagSet("hc storage status", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the status as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("storage status takes no positional argument")
	}
	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectStorage(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()
	status, err := daemon.StorageStatus(ctx)
	if err != nil {
		c.errorf("read the storage status: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(status); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := writeStorageStatus(c.stdout, status); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdStorageGC implements hc storage gc. It refuses to collect anything unless
// the caller named a dry run or passed --apply, so an accidental run never
// deletes files of a working computer.
func (c *cli) cmdStorageGC(args []string) int {
	fs := flag.NewFlagSet("hc storage gc", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	dryRun := fs.Bool("dry-run", false, "report what would be collected without deleting anything")
	apply := fs.Bool("apply", false, "delete what the collection reports; the default is a dry run")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	targetBytes := fs.Int64("target-bytes", 0, "stop once this many bytes were collected")
	reason := fs.String("reason", "", "why the collection runs")
	var classes stringListFlag
	fs.Var(&classes, "class", "storage class to collect, repeatable (worktree, cache, logs, artifacts, temp)")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("storage gc takes no positional argument")
	}
	if *apply && *dryRun {
		return c.usagef("storage gc takes --dry-run or --apply, not both")
	}
	request := protocol.StorageGCRequest{
		DryRun:      !*apply,
		TargetBytes: *targetBytes,
		Reason:      strings.TrimSpace(*reason),
		Origin:      client.LocalCLIOrigin("hc"),
	}
	for _, class := range classes {
		request.Classes = append(request.Classes, protocol.StorageClass(strings.TrimSpace(class)))
	}
	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectStorage(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()
	result, err := daemon.StorageGC(ctx, request)
	if err != nil {
		c.errorf("collect storage: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(result); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := writeStorageGCResult(c.stdout, result); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// writeStorageStatus renders the storage status as one block of lines.
func writeStorageStatus(w io.Writer, status protocol.StorageStatus) error {
	mode := "ok"
	if status.Pressure != protocol.StoragePressureOK {
		mode = string(status.Pressure)
	}
	if _, err := fmt.Fprintf(w, "storage: %s of %s (%s)\n",
		formatResourceBytes(uint64(status.Usage.TotalBytes)),
		formatResourceBytes(uint64(status.Usage.TotalLimitBytes)),
		mode); err != nil {
		return err
	}
	for _, entry := range status.Usage.Entries {
		limit := "no limit"
		percent := ""
		if entry.LimitBytes > 0 {
			limit = formatResourceBytes(uint64(entry.LimitBytes))
			percent = fmt.Sprintf(" (%.0f%%)", entry.Percent)
		}
		if _, err := fmt.Fprintf(w, "  %-10s %s of %s%s, %d files, %s reclaimable\n",
			entry.Class,
			formatResourceBytes(uint64(entry.Bytes)),
			limit,
			percent,
			entry.Files,
			formatResourceBytes(uint64(entry.ReclaimableBytes))); err != nil {
			return err
		}
	}
	for _, entry := range status.Protected {
		if _, err := fmt.Fprintf(w, "  protected  %s (%s)\n", entry.Path, entry.Kind); err != nil {
			return err
		}
	}
	if status.LastGC != nil {
		if _, err := fmt.Fprintf(w, "  last gc    dryRun=%t reclaimed=%s candidates=%d skipped=%d\n",
			status.LastGC.DryRun,
			formatResourceBytes(uint64(status.LastGC.ReclaimedBytes)),
			len(status.LastGC.Candidates),
			len(status.LastGC.Skipped)); err != nil {
			return err
		}
	}
	return nil
}

// writeStorageGCResult renders one collection result.
func writeStorageGCResult(w io.Writer, result protocol.StorageGCResult) error {
	head := "collected"
	if result.DryRun {
		head = "would collect"
	}
	if _, err := fmt.Fprintf(w, "storage gc: dryRun=%t %s %s, %d candidates, %d skipped\n",
		result.DryRun, head,
		formatResourceBytes(uint64(result.ReclaimedBytes)),
		len(result.Candidates), len(result.Skipped)); err != nil {
		return err
	}
	for _, candidate := range result.Candidates {
		if _, err := fmt.Fprintf(w, "  %s %s (%s)\n", candidate.Class, candidate.Path, formatResourceBytes(uint64(candidate.Bytes))); err != nil {
			return err
		}
	}
	for _, skip := range result.Skipped {
		if _, err := fmt.Fprintf(w, "  skipped %s: %s (%s)\n", skip.Path, skip.Reason, skip.Kind); err != nil {
			return err
		}
	}
	return nil
}
