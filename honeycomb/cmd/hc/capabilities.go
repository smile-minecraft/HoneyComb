package main

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// capabilityAPI is the capability surface of the SDK client: the managed MCP
// servers, the canonical skills, the scope overrides and the importer. The
// local client the CLI dials offers every method of it, and a scripted client
// in a test offers the same, so no command reaches for raw JSON-RPC.
type capabilityAPI interface {
	client.HoneyCombClient

	// MCPList lists the managed MCP servers as masked views.
	MCPList(ctx context.Context) ([]client.ManagedMCPServerView, error)
	// MCPUpsert stores one managed MCP server.
	MCPUpsert(ctx context.Context, server client.MCPServerUpsert) (client.ManagedMCPServerView, error)
	// MCPRemove removes one managed MCP server and the secrets it holds.
	MCPRemove(ctx context.Context, id string) error
	// MCPTest probes one managed MCP server through the shared pool.
	MCPTest(ctx context.Context, id string) (client.MCPTestResult, error)

	// SkillList lists the canonical skills matching the filter.
	SkillList(ctx context.Context, params client.SkillListParams) ([]client.SkillSummary, error)
	// SkillUpsert writes one canonical skill.
	SkillUpsert(ctx context.Context, skill client.SkillUpsert) (client.SkillDetail, error)
	// SkillRemove removes one canonical skill and its projections.
	SkillRemove(ctx context.Context, name string) error
	// SkillSync projects the canonical skills onto the isolated accounts.
	SkillSync(ctx context.Context, params client.SkillSyncParams) ([]client.SkillSyncAccountStatus, error)

	// CapabilityBindingsGet returns the four layers of scope overrides.
	CapabilityBindingsGet(ctx context.Context) (client.CapabilityBindings, error)
	// CapabilityBindingsSet replaces the four layers of scope overrides.
	CapabilityBindingsSet(ctx context.Context, bindings client.CapabilityBindings) (client.CapabilityBindings, error)
	// CapabilityImportPreview scans foreign sources and masks every secret.
	CapabilityImportPreview(ctx context.Context, params client.CapabilityImportPreviewParams) (client.CapabilityImportPreviewResult, error)
	// CapabilityImportApply stores the candidates of the scanned sources.
	CapabilityImportApply(ctx context.Context, params client.CapabilityImportApplyParams) (client.CapabilityImportApplyResult, error)
}

// connectCapabilities dials the daemon on socketPath and reports it as the
// typed capability surface. The caller closes the client it returns.
func (c *cli) connectCapabilities(socketPath string) (capabilityAPI, error) {
	daemon, err := c.connect(socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", socketPath, err)
	}
	typed, ok := daemon.(capabilityAPI)
	if !ok {
		_ = daemon.Close()
		return nil, fmt.Errorf("the client of %s does not serve the capability surface", socketPath)
	}
	return typed, nil
}

// parseKeyValues parses a repeatable KEY=VALUE flag. The first = separates the
// key from the value, so a value may hold one. The error names the flag and
// never a value, because the flag package would otherwise echo a credential
// that was written without its key. An empty result is nil, so an unset flag
// sends no key at all.
func parseKeyValues(name string, raw []string) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(raw))
	for _, entry := range raw {
		key, value, ok := strings.Cut(entry, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fmt.Errorf("--%s needs KEY=VALUE", name)
		}
		out[key] = value
	}
	return out, nil
}

// repeatFlag collects a repeatable flag verbatim, so a value may hold a comma
// or a space without being split.
type repeatFlag []string

// String renders the collected values for flag help.
func (f *repeatFlag) String() string { return strings.Join(*f, " ") }

// Set appends one value.
func (f *repeatFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

// orDash renders an empty value as a dash, so a table cell is never blank.
func orDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}

// yesNo renders a boolean for a text table.
func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

// orNone renders an empty list of names as a dash.
func orNone(values []string) string {
	if len(values) == 0 {
		return "-"
	}
	return strings.Join(values, ", ")
}

// reorderArgs moves the positional arguments of a command behind its flags.
// The flag package stops at the first non-flag argument, so hc mcp add <id>
// --command npx would otherwise see the id as its only argument. A value is
// taken from the next argument exactly as the flag package takes it, and a
// boolean flag takes none.
func reorderArgs(fs *flag.FlagSet, args []string) []string {
	flags := make([]string, 0, len(args))
	positional := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if len(arg) < 2 || arg[0] != '-' {
			positional = append(positional, arg)
			continue
		}
		flags = append(flags, arg)
		name := strings.TrimLeft(arg, "-")
		if strings.Contains(name, "=") {
			continue
		}
		defined := fs.Lookup(name)
		if defined == nil {
			continue
		}
		if boolean, ok := defined.Value.(interface{ IsBoolFlag() bool }); ok && boolean.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return append(flags, positional...)
}

// setFlags names the flags a command line actually carried, so a flag set to
// the empty string can be told from one that was left out.
func setFlags(fs *flag.FlagSet) map[string]bool {
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	return seen
}
