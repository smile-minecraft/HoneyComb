package main

import (
	"flag"
	"fmt"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// mcpRemoveAnswer is the JSON document of hc mcp remove --json.
type mcpRemoveAnswer struct {
	ID      string `json:"id"`
	Removed bool   `json:"removed"`
}

// cmdMCP implements hc mcp list, add, remove and test.
func (c *cli) cmdMCP(args []string) int {
	if len(args) == 0 {
		return c.usagef("mcp needs a subcommand: list, add, remove or test")
	}
	switch args[0] {
	case "list":
		return c.cmdMCPList(args[1:])
	case "add":
		return c.cmdMCPAdd(args[1:])
	case "remove":
		return c.cmdMCPRemove(args[1:])
	case "test":
		return c.cmdMCPTest(args[1:])
	default:
		return c.usagef("unknown mcp subcommand %q", args[0])
	}
}

// cmdMCPList implements hc mcp list. The view the daemon answers with names
// the keys the secret store holds and never their values, so the table can
// only ever show key names.
func (c *cli) cmdMCPList(args []string) int {
	fs := flag.NewFlagSet("hc mcp list", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("mcp list takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCapabilities(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	servers, err := daemon.MCPList(ctx)
	if err != nil {
		c.errorf("list the managed mcp servers: %v", err)
		return exitError
	}
	if servers == nil {
		servers = []client.ManagedMCPServerView{}
	}
	if *asJSON {
		if err := c.printJSON(servers); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if len(servers) == 0 {
		fmt.Fprintln(c.stdout, "no managed mcp servers")
		return exitOK
	}
	writer := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(writer, "ID\tNAME\tENABLED\tTRANSPORT\tEXPOSURE\tREAD-ONLY\tHEALTH\tTOOLS\tSECRETS")
	for _, server := range servers {
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n",
			server.ID, orDash(server.DisplayName), yesNo(server.Enabled), mcpTransport(server),
			orDash(server.Exposure), yesNo(server.ReadOnly), orDash(server.Health),
			server.ToolCount, orDash(strings.Join(mcpSecretKeys(server), ",")))
	}
	if err := writer.Flush(); err != nil {
		c.errorf("write the mcp table: %v", err)
		return exitError
	}
	return exitOK
}

// cmdMCPAdd implements hc mcp add. It stores the whole definition of a server:
// the daemon keeps a stored secret key until the caller clears or replaces it,
// while a plain variable or header the caller does not send again is dropped.
func (c *cli) cmdMCPAdd(args []string) int {
	fs := flag.NewFlagSet("hc mcp add", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	displayName := fs.String("display-name", "", "readable name of the server")
	command := fs.String("command", "", "stdio command of the server")
	var commandArgs repeatFlag
	fs.Var(&commandArgs, "arg", "argument of the stdio command; repeat for several")
	url := fs.String("url", "", "streamable http url of the server")
	var env, secretEnv, header, secretHeader repeatFlag
	fs.Var(&env, "env", "plain environment variable as KEY=VALUE; repeat for several")
	fs.Var(&secretEnv, "secret-env", "environment variable the daemon holds in its secret store as KEY=VALUE; repeat for several")
	fs.Var(&header, "header", "plain header as KEY=VALUE; repeat for several")
	fs.Var(&secretHeader, "secret-header", "header the daemon holds in its secret store as KEY=VALUE; repeat for several")
	var scopes stringListFlag
	fs.Var(&scopes, "scope", "scope the server is bound to; repeat or comma separate")
	exposure := fs.String("exposure", "", "tool exposure: auto, eager or deferred")
	readOnly := fs.Bool("read-only", false, "announce every tool of the server read-only")
	disabled := fs.Bool("disabled", false, "store the server turned off")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("mcp add needs exactly one server id")
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" {
		return c.usagef("mcp add needs a server id")
	}
	if strings.TrimSpace(*command) == "" && strings.TrimSpace(*url) == "" {
		return c.usagef("mcp add needs --command or --url")
	}
	mode := strings.ToLower(strings.TrimSpace(*exposure))
	if err := protocol.ValidateMCPExposure(mode); err != nil {
		return c.usagef("mcp add: exposure %v", err)
	}
	plainEnv, err := parseKeyValues("env", env)
	if err != nil {
		return c.usagef("mcp add: %v", err)
	}
	plainHeaders, err := parseKeyValues("header", header)
	if err != nil {
		return c.usagef("mcp add: %v", err)
	}
	secretEnvValues, err := parseKeyValues("secret-env", secretEnv)
	if err != nil {
		return c.usagef("mcp add: %v", err)
	}
	secretHeaderValues, err := parseKeyValues("secret-header", secretHeader)
	if err != nil {
		return c.usagef("mcp add: %v", err)
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCapabilities(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	view, err := daemon.MCPUpsert(ctx, client.MCPServerUpsert{
		ID:            id,
		DisplayName:   strings.TrimSpace(*displayName),
		Enabled:       !*disabled,
		Command:       strings.TrimSpace(*command),
		Args:          []string(commandArgs),
		URL:           strings.TrimSpace(*url),
		Env:           plainEnv,
		Headers:       plainHeaders,
		SecretEnv:     secretEnvValues,
		SecretHeaders: secretHeaderValues,
		ReadOnly:      *readOnly,
		Exposure:      mode,
		Scopes:        []string(scopes),
	})
	if err != nil {
		c.errorf("store mcp server %s: %v", id, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(view); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "saved mcp server %s\n", view.ID)
	if err := c.writeMCPServerSummary(view); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdMCPRemove implements hc mcp remove.
func (c *cli) cmdMCPRemove(args []string) int {
	fs := flag.NewFlagSet("hc mcp remove", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("mcp remove needs exactly one server id")
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" {
		return c.usagef("mcp remove needs a server id")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCapabilities(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	if err := daemon.MCPRemove(ctx, id); err != nil {
		c.errorf("remove mcp server %s: %v", id, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(mcpRemoveAnswer{ID: id, Removed: true}); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "removed mcp server %s\n", id)
	return exitOK
}

// cmdMCPTest implements hc mcp test.
func (c *cli) cmdMCPTest(args []string) int {
	fs := flag.NewFlagSet("hc mcp test", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("mcp test needs exactly one server id")
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" {
		return c.usagef("mcp test needs a server id")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCapabilities(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	result, err := daemon.MCPTest(ctx, id)
	if err != nil {
		c.errorf("probe mcp server %s: %v", id, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(result); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "server   %s\n", orDash(result.ID))
	fmt.Fprintf(c.stdout, "healthy  %t\n", result.Healthy)
	fmt.Fprintf(c.stdout, "latency  %dms\n", result.LatencyMs)
	fmt.Fprintf(c.stdout, "tools    %d\n", result.ToolCount)
	for _, tool := range result.Tools {
		fmt.Fprintf(c.stdout, "tool     %s\n", tool)
	}
	if result.Error != "" {
		fmt.Fprintf(c.stdout, "error    %s\n", result.Error)
	}
	if !result.Healthy {
		c.errorf("mcp server %s is not healthy", id)
		return exitError
	}
	return exitOK
}

// writeMCPServerSummary writes one masked server view as text. Every field it
// prints is either a plain setting or the name of a stored key.
func (c *cli) writeMCPServerSummary(view client.ManagedMCPServerView) error {
	lines := []struct{ label, value string }{
		{"server", orDash(view.ID)},
		{"name", orDash(view.DisplayName)},
		{"enabled", yesNo(view.Enabled)},
		{"transport", mcpTransport(view)},
		{"definition", mcpDefinition(view.Command, view.Args, view.URL)},
		{"exposure", orDash(view.Exposure)},
		{"read-only", yesNo(view.ReadOnly)},
		{"scopes", orNone(view.Scopes)},
		{"secrets", orDash(strings.Join(mcpSecretKeys(view), ","))},
	}
	for _, line := range lines {
		if _, err := fmt.Fprintf(c.stdout, "%-10s %s\n", line.label, line.value); err != nil {
			return fmt.Errorf("write the mcp server: %w", err)
		}
	}
	return nil
}

// mcpTransport names how a managed server is reached: stdio for a command and
// http for a url.
func mcpTransport(server client.ManagedMCPServerView) string {
	return mcpCandidateTransport(client.CapabilityImportMCPServer{
		Command: server.Command,
		URL:     server.URL,
	})
}

// mcpCandidateTransport names how one scanned or managed server is reached.
func mcpCandidateTransport(server client.CapabilityImportMCPServer) string {
	if strings.TrimSpace(server.Command) != "" {
		return "stdio"
	}
	if strings.TrimSpace(server.URL) != "" {
		return "http"
	}
	return "unset"
}

// mcpDefinition renders the command line or the url of a server.
func mcpDefinition(command string, args []string, url string) string {
	if command = strings.TrimSpace(command); command != "" {
		if len(args) == 0 {
			return command
		}
		return command + " " + strings.Join(args, " ")
	}
	if trimmed := strings.TrimSpace(url); trimmed != "" {
		return trimmed
	}
	return "-"
}

// mcpSecretKeys names the keys whose values the daemon holds in its secret
// store. The values themselves are never part of a view, so this can only ever
// report key names.
func mcpSecretKeys(server client.ManagedMCPServerView) []string {
	keys := make([]string, 0, len(server.SecretEnvKeys)+len(server.SecretHeaderKeys))
	keys = append(keys, server.SecretEnvKeys...)
	keys = append(keys, server.SecretHeaderKeys...)
	sort.Strings(keys)
	return keys
}
