package main

import (
	"context"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// resourceLabelWidth is the label column of the resource status and budget
// summaries, so every value of one summary starts in the same column.
const resourceLabelWidth = 26

// resourceBudgetSetAttempts bounds how often a change is read and repeated when
// another writer changed the budget in between.
const resourceBudgetSetAttempts = 3

// resourceBudgetFlagNames names every flag hc resource budget set accepts, in
// the order the usage text lists them. A command line has to carry at least one
// of them, otherwise it would store back the policy it just read.
var resourceBudgetFlagNames = []string{
	"upstream-mcp-idle-seconds",
	"max-tool-result-bytes",
	"lead-idle-seconds",
	"subagent-idle-seconds",
	"ephemeral-idle-seconds",
	"global-heavy-exec-slots",
	"toolchain-jobs-per-agent",
	"min-free-memory-ratio",
	"clean-worktree-ttl-seconds",
	"share-toolchain-cache",
	"prefer-http-virtual-mcp",
	"in-process-workbee",
}

// resourceAPI is the resource budget and live telemetry surface of the SDK
// client: the budget honeycombd enforces, the bounds it validates it against and
// what it observes of this machine right now. The local client the CLI dials
// offers every method of it, so no command reaches for raw JSON-RPC.
type resourceAPI interface {
	client.HoneyCombClient

	// ResourceBudgetGet returns the machine-wide resource budget with the
	// bounds every field is validated against.
	ResourceBudgetGet(ctx context.Context) (client.ResourceBudgetView, error)
	// ResourceBudgetSet replaces the machine-wide resource budget and returns
	// it as the daemon stores it.
	ResourceBudgetSet(ctx context.Context, policy protocol.ResourceBudgetPolicy) (client.ResourceBudgetView, error)
	// ResourceBudgetSetAt replaces the machine-wide resource budget, unless
	// another writer changed it since expectedVersion was read.
	ResourceBudgetSetAt(ctx context.Context, policy protocol.ResourceBudgetPolicy, expectedVersion int64) (client.ResourceBudgetView, error)
	// ResourceStatus returns what the daemon observes of this machine right now.
	ResourceStatus(ctx context.Context) (client.ResourceStatus, error)
}

// connectResource dials the daemon on socketPath and reports it as the typed
// resource surface. The caller closes the client it returns.
func (c *cli) connectResource(socketPath string) (resourceAPI, error) {
	daemon, err := c.connect(socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", socketPath, err)
	}
	typed, ok := daemon.(resourceAPI)
	if !ok {
		_ = daemon.Close()
		return nil, fmt.Errorf("the client of %s does not serve the resource surface", socketPath)
	}
	return typed, nil
}

// resourceFlagBool returns a pointer to a copy of value, so an explicit false is
// told apart from a flag the user never wrote.
func resourceFlagBool(value bool) *bool {
	v := value
	return &v
}

// runResourceCommand implements hc resource status and the resource budget
// commands. It is mounted by the hc dispatcher, which hands it the arguments
// behind the resource command. A command line that opens with a flag names no
// subcommand.
func (c *cli) runResourceCommand(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("resource needs a subcommand: status or budget")
	}
	switch args[0] {
	case "status":
		return c.cmdResourceStatus(args[1:])
	case "budget":
		return c.runResourceBudgetCommand(args[1:])
	default:
		return c.usagef("unknown resource subcommand %q", args[0])
	}
}

// runResourceBudgetCommand implements hc resource budget get, set and reset. A
// command line that opens with a flag names no subcommand.
func (c *cli) runResourceBudgetCommand(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("resource budget needs a subcommand: get, set or reset")
	}
	switch args[0] {
	case "get":
		return c.cmdResourceBudgetGet(args[1:])
	case "set":
		return c.cmdResourceBudgetSet(args[1:])
	case "reset":
		return c.cmdResourceBudgetReset(args[1:])
	default:
		return c.usagef("unknown resource budget subcommand %q", args[0])
	}
}

// cmdResourceStatus implements hc resource status: the agents, WorkBee sessions,
// pooled MCP servers, heavy-exec gate slots, free memory and reclaimed worktrees
// honeycombd observes right now, together with the budget it throttles under.
func (c *cli) cmdResourceStatus(args []string) int {
	fs := flag.NewFlagSet("hc resource status", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the status as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("resource status takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectResource(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	status, err := daemon.ResourceStatus(ctx)
	if err != nil {
		c.errorf("read the resource status: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(status); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := c.writeResourceStatus(status); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdResourceBudgetGet implements hc resource budget get.
func (c *cli) cmdResourceBudgetGet(args []string) int {
	fs := flag.NewFlagSet("hc resource budget get", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the budget as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("resource budget get takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectResource(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	view, err := daemon.ResourceBudgetGet(ctx)
	if err != nil {
		c.errorf("read the resource budget: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(view); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := c.writeResourceBudget(view); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdResourceBudgetSet implements hc resource budget set. It reads the stored
// budget first and overwrites only the fields the user named, so one flag never
// resets the others, then validates the merged budget before it reaches the
// daemon.
func (c *cli) cmdResourceBudgetSet(args []string) int {
	fs := flag.NewFlagSet("hc resource budget set", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	upstreamMCPIdleSeconds := fs.Int("upstream-mcp-idle-seconds", protocol.DefaultUpstreamMCPIdleSeconds,
		"seconds an idle upstream MCP connection may live before it sleeps; 0 restores the default")
	maxToolResultBytes := fs.Int("max-tool-result-bytes", protocol.DefaultMaxToolResultBytes,
		"largest tool result the broker forwards before truncating it; 0 restores the default")
	leadIdleSeconds := fs.Int("lead-idle-seconds", protocol.DefaultLeadIdleSeconds,
		"idle timeout of a lead agent in seconds; 0 restores the default")
	subagentIdleSeconds := fs.Int("subagent-idle-seconds", protocol.DefaultSubagentIdleSeconds,
		"idle timeout of a subagent in seconds; 0 restores the default")
	ephemeralIdleSeconds := fs.Int("ephemeral-idle-seconds", protocol.DefaultEphemeralIdleSeconds,
		"idle timeout of an ephemeral agent in seconds; 0 restores the default")
	globalHeavyExecSlots := fs.Int("global-heavy-exec-slots", protocol.DefaultGlobalHeavyExecSlots,
		"heavy build or test commands that may run at once across the machine; 0 restores the default")
	toolchainJobsPerAgent := fs.Int("toolchain-jobs-per-agent", protocol.DefaultToolchainJobsPerAgent,
		"parallel compiler jobs one agent may start; 0 restores the default")
	minFreeMemoryRatio := fs.Float64("min-free-memory-ratio", protocol.DefaultMinFreeMemoryRatio,
		"free memory ratio below which heavy work is deferred, between 0.05 and 0.50; 0 restores the default")
	cleanWorktreeTTLSeconds := fs.Int("clean-worktree-ttl-seconds", protocol.DefaultCleanWorktreeTTLSeconds,
		"seconds a clean subagent worktree is kept before it is reclaimed; 0 restores the default")
	shareToolchainCache := fs.Bool("share-toolchain-cache", protocol.DefaultShareToolchainCache,
		"share one build and package cache between agents")
	preferHTTPVirtualMCP := fs.Bool("prefer-http-virtual-mcp", protocol.DefaultPreferHTTPVirtualMCP,
		"keep upstream MCP servers behind one shared HTTP virtual server")
	inProcessWorkBee := fs.Bool("in-process-workbee", protocol.DefaultInProcessWorkBee,
		"run WorkBee inside the host process instead of a child process per worker")
	asJSON := fs.Bool("json", false, "print the stored budget as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("resource budget set takes no positional argument")
	}
	seen := setFlags(fs)
	if !resourceBudgetFlagSet(seen) {
		return c.usagef("resource budget set needs at least one of %s", resourceBudgetFlagList())
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectResource(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	// A budget another writer changed between the read and the write is read
	// again and the change repeated, so two changes made at the same time both
	// land instead of one overwriting the other.
	var stored client.ResourceBudgetView
	for attempt := 1; ; attempt++ {
		current, readErr := daemon.ResourceBudgetGet(ctx)
		if readErr != nil {
			c.errorf("read the resource budget: %v", readErr)
			return exitError
		}
		next := current.Policy.Normalize()
		if seen["upstream-mcp-idle-seconds"] {
			next.UpstreamMCPIdleSeconds = *upstreamMCPIdleSeconds
		}
		if seen["max-tool-result-bytes"] {
			next.MaxToolResultBytes = *maxToolResultBytes
		}
		if seen["lead-idle-seconds"] {
			next.LeadIdleSeconds = *leadIdleSeconds
		}
		if seen["subagent-idle-seconds"] {
			next.SubagentIdleSeconds = *subagentIdleSeconds
		}
		if seen["ephemeral-idle-seconds"] {
			next.EphemeralIdleSeconds = *ephemeralIdleSeconds
		}
		if seen["global-heavy-exec-slots"] {
			next.GlobalHeavyExecSlots = *globalHeavyExecSlots
		}
		if seen["toolchain-jobs-per-agent"] {
			next.ToolchainJobsPerAgent = *toolchainJobsPerAgent
		}
		if seen["min-free-memory-ratio"] {
			next.MinFreeMemoryRatio = *minFreeMemoryRatio
		}
		if seen["clean-worktree-ttl-seconds"] {
			next.CleanWorktreeTTLSeconds = *cleanWorktreeTTLSeconds
		}
		if seen["share-toolchain-cache"] {
			next.ShareToolchainCache = resourceFlagBool(*shareToolchainCache)
		}
		if seen["prefer-http-virtual-mcp"] {
			next.PreferHTTPVirtualMCP = resourceFlagBool(*preferHTTPVirtualMCP)
		}
		if seen["in-process-workbee"] {
			next.InProcessWorkBee = resourceFlagBool(*inProcessWorkBee)
		}
		next = next.Normalize()
		if err := next.Validate(); err != nil {
			return c.usagef("resource budget set: %v", err)
		}

		written, setErr := daemon.ResourceBudgetSetAt(ctx, next, current.Version)
		if setErr == nil {
			stored = written
			break
		}
		if !client.IsRefused(setErr) || attempt >= resourceBudgetSetAttempts {
			c.errorf("write the resource budget: %v", setErr)
			return exitError
		}
	}
	if *asJSON {
		if err := c.printJSON(stored); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if _, err := fmt.Fprintln(c.stdout, "saved resource budget"); err != nil {
		c.errorf("write the answer: %v", err)
		return exitError
	}
	if err := c.writeResourceBudget(stored); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdResourceBudgetReset implements hc resource budget reset. It stores the
// default budget of the protocol package, so every optimization is back on and
// every numeric budget is back at its default.
func (c *cli) cmdResourceBudgetReset(args []string) int {
	fs := flag.NewFlagSet("hc resource budget reset", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the stored budget as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("resource budget reset takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectResource(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	stored, err := daemon.ResourceBudgetSet(ctx, protocol.DefaultResourceBudgetPolicy())
	if err != nil {
		c.errorf("reset the resource budget: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(stored); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if _, err := fmt.Fprintln(c.stdout, "reset the resource budget to the defaults"); err != nil {
		c.errorf("write the answer: %v", err)
		return exitError
	}
	if err := c.writeResourceBudget(stored); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// resourceBudgetFlagSet reports whether a command line carried one of the
// budget flags.
func resourceBudgetFlagSet(seen map[string]bool) bool {
	for _, name := range resourceBudgetFlagNames {
		if seen[name] {
			return true
		}
	}
	return false
}

// resourceBudgetFlagList names every budget flag the way the usage error of
// hc resource budget set spells them.
func resourceBudgetFlagList() string {
	flags := make([]string, 0, len(resourceBudgetFlagNames))
	for _, name := range resourceBudgetFlagNames {
		flags = append(flags, "--"+name)
	}
	return strings.Join(flags, ", ")
}

// writeResourceStatus prints what the daemon observes right now and the budget
// it throttles under.
func (c *cli) writeResourceStatus(status client.ResourceStatus) error {
	observed := status.Normalized()
	entries := []struct{ label, value string }{
		{"live agent processes", strconv.Itoa(observed.LiveAgentProcesses)},
		{"embedded workbee", fmt.Sprintf("%s, %d sessions",
			yesNo(observed.EmbeddedWorkBeeEnabled), observed.EmbeddedWorkBeeSessions)},
		{"virtual mcp http", orDash(observed.VirtualMCPHTTPAddr)},
		{"pooled mcp servers", fmt.Sprintf("%d pooled, %d healthy",
			observed.PooledMCPServers, observed.HealthyMCPServers)},
		{"exec gate slots", fmt.Sprintf("%d in use, %d capacity, %d queued",
			observed.ExecGateInUse, observed.ExecGateCapacity, observed.ExecGateQueued)},
		{"free memory", formatResourceBytes(observed.FreeMemoryBytes)},
		{"memory low watermark", yesNo(observed.MemoryLowWatermark)},
		{"reaped worktrees", strconv.FormatInt(observed.ReapedWorktrees, 10)},
	}
	for _, entry := range entries {
		if err := c.writeLabelValue(resourceLabelWidth, entry.label, entry.value); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(c.stdout); err != nil {
		return fmt.Errorf("write the summary: %w", err)
	}
	if _, err := fmt.Fprintln(c.stdout, "resource budget"); err != nil {
		return fmt.Errorf("write the summary: %w", err)
	}
	return c.writeResourceBudgetPolicy(observed.Policy)
}

// writeResourceBudget prints the stored budget with the bounds the daemon
// validates it against.
func (c *cli) writeResourceBudget(view client.ResourceBudgetView) error {
	normalized := view.Normalized()
	if err := c.writeResourceBudgetPolicy(normalized.Policy); err != nil {
		return err
	}
	return c.writeLabelValue(resourceLabelWidth, "limits", formatResourceBudgetLimits(normalized.Limits))
}

// writeResourceBudgetPolicy prints the budget fields in their normalized form,
// so an unset field reads as the default the daemon applies.
func (c *cli) writeResourceBudgetPolicy(policy protocol.ResourceBudgetPolicy) error {
	normalized := policy.Normalize()
	entries := []struct{ label, value string }{
		{"upstream mcp idle seconds", strconv.Itoa(normalized.UpstreamMCPIdleSeconds)},
		{"max tool result bytes", strconv.Itoa(normalized.MaxToolResultBytes)},
		{"lead idle seconds", strconv.Itoa(normalized.LeadIdleSeconds)},
		{"subagent idle seconds", strconv.Itoa(normalized.SubagentIdleSeconds)},
		{"ephemeral idle seconds", strconv.Itoa(normalized.EphemeralIdleSeconds)},
		{"global heavy exec slots", strconv.Itoa(normalized.GlobalHeavyExecSlots)},
		{"toolchain jobs per agent", strconv.Itoa(normalized.ToolchainJobsPerAgent)},
		{"min free memory ratio", formatResourceRatio(normalized.MinFreeMemoryRatio)},
		{"clean worktree ttl seconds", strconv.Itoa(normalized.CleanWorktreeTTLSeconds)},
		{"share toolchain cache", yesNo(normalized.ShareToolchainCacheEnabled())},
		{"prefer http virtual mcp", yesNo(normalized.PreferHTTPVirtualMCPEnabled())},
		{"in process workbee", yesNo(normalized.InProcessWorkBeeEnabled())},
	}
	for _, entry := range entries {
		if err := c.writeLabelValue(resourceLabelWidth, entry.label, entry.value); err != nil {
			return err
		}
	}
	return nil
}

// formatResourceBudgetLimits renders the bounds of every budget field on one
// line, so a terminal shows what the daemon would accept.
func formatResourceBudgetLimits(limits client.ResourceBudgetLimits) string {
	return fmt.Sprintf("seconds %d-%d, tool result bytes %d-%d, heavy exec slots %d-%d, "+
		"toolchain jobs %d-%d, free memory ratio %s-%s",
		limits.MinSeconds, limits.MaxSeconds,
		limits.MinToolResultBytes, limits.MaxToolResultBytes,
		limits.MinGlobalHeavyExecSlots, limits.MaxGlobalHeavyExecSlots,
		limits.MinToolchainJobsPerAgent, limits.MaxToolchainJobsPerAgent,
		formatResourceRatio(limits.MinFreeMemoryRatio), formatResourceRatio(limits.MaxFreeMemoryRatio))
}

// formatResourceRatio renders a free memory ratio without trailing zeros, so
// 0.15 reads as 0.15 and 0.5 as 0.5.
func formatResourceRatio(ratio float64) string {
	return strconv.FormatFloat(ratio, 'f', -1, 64)
}

// formatResourceBytes renders a memory count in the largest unit that keeps it
// readable, so a terminal never shows a raw count of bytes.
func formatResourceBytes(bytes uint64) string {
	const (
		mebibyte = 1024 * 1024
		gibibyte = 1024 * mebibyte
	)
	switch {
	case bytes >= gibibyte:
		return fmt.Sprintf("%.2f GiB", float64(bytes)/float64(gibibyte))
	case bytes >= mebibyte:
		return fmt.Sprintf("%.1f MiB", float64(bytes)/float64(mebibyte))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
