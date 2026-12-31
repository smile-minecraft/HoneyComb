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

// importFormats lists the parsers the daemon names, so a --source value can
// tell a format suffix from a colon inside a path.
var importFormats = map[string]bool{
	"claude-json":         true,
	"claude-project-json": true,
	"cursor-json":         true,
	"codex-toml":          true,
	"opencode-json":       true,
	"gemini-json":         true,
	"capabilities-toml":   true,
	"skill-dir":           true,
}

// capabilityImportAnswer is the JSON document of hc capability import --json.
type capabilityImportAnswer struct {
	DryRun  bool                                 `json:"dryRun"`
	Preview client.CapabilityImportPreviewResult `json:"preview"`
	Applied *client.CapabilityImportApplyResult  `json:"applied,omitempty"`
}

// cmdCapability implements hc capability bind, bindings and import.
func (c *cli) cmdCapability(args []string) int {
	if len(args) == 0 {
		return c.usagef("capability needs a subcommand: bind, bindings or import")
	}
	switch args[0] {
	case "bind":
		return c.cmdCapabilityBind(args[1:])
	case "bindings":
		return c.cmdCapabilityBindings(args[1:])
	case "import":
		return c.cmdCapabilityImport(args[1:])
	default:
		return c.usagef("unknown capability subcommand %q", args[0])
	}
}

// scopeUpdate is what one hc capability bind call changes in a scope override.
type scopeUpdate struct {
	enableMCP     []string
	disableMCP    []string
	readonlyMCP   []string
	enableSkills  []string
	disableSkills []string
	exposure      string
	exposureSet   bool
}

// apply merges the flags of one bind call into the override a scope holds
// today. Turning a server on takes it off the disable list and turning it off
// takes it off the enable and read-only lists, so one scope never asks for a
// server both ways.
func (u scopeUpdate) apply(current client.ScopeOverride) client.ScopeOverride {
	next := current
	for _, id := range u.enableMCP {
		next.DisableMCP = withoutValue(next.DisableMCP, id)
		next.EnableMCP = withValue(next.EnableMCP, id)
	}
	for _, id := range u.disableMCP {
		next.EnableMCP = withoutValue(next.EnableMCP, id)
		next.ReadOnlyMCP = withoutValue(next.ReadOnlyMCP, id)
		next.DisableMCP = withValue(next.DisableMCP, id)
	}
	for _, id := range u.readonlyMCP {
		next.DisableMCP = withoutValue(next.DisableMCP, id)
		next.ReadOnlyMCP = withValue(next.ReadOnlyMCP, id)
	}
	for _, name := range u.enableSkills {
		next.DisableSkills = withoutValue(next.DisableSkills, name)
		next.EnableSkills = withValue(next.EnableSkills, name)
	}
	for _, name := range u.disableSkills {
		next.EnableSkills = withoutValue(next.EnableSkills, name)
		next.DisableSkills = withValue(next.DisableSkills, name)
	}
	if u.exposureSet {
		next.ToolExposureOverride = u.exposure
	}
	return next
}

// cmdCapabilityBind implements hc capability bind: it reads the stored
// bindings, merges the flags into one layer and writes all four layers back.
func (c *cli) cmdCapabilityBind(args []string) int {
	fs := flag.NewFlagSet("hc capability bind", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	scope := fs.String("scope", "global", "scope to update: global, project:<id>, agent:<id> or account:<id>")
	var enableMCP, disableMCP, readonlyMCP, enableSkills, disableSkills stringListFlag
	fs.Var(&enableMCP, "enable-mcp", "mcp server id the scope may use; repeat or comma separate")
	fs.Var(&disableMCP, "disable-mcp", "mcp server id the scope may not use; repeat or comma separate")
	fs.Var(&readonlyMCP, "readonly-mcp", "mcp server id the scope may only read; repeat or comma separate")
	fs.Var(&enableSkills, "enable-skill", "skill name the scope may use; repeat or comma separate")
	fs.Var(&disableSkills, "disable-skill", "skill name the scope may not use; repeat or comma separate")
	exposure := fs.String("exposure", "", "tool exposure override: auto, eager, deferred or empty to clear")
	asJSON := fs.Bool("json", false, "print the bindings as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("capability bind takes no positional argument")
	}
	layer, id, err := parseScope(*scope)
	if err != nil {
		return c.usagef("capability bind: %v", err)
	}
	seen := setFlags(fs)
	update := scopeUpdate{
		enableMCP:     enableMCP,
		disableMCP:    disableMCP,
		readonlyMCP:   readonlyMCP,
		enableSkills:  enableSkills,
		disableSkills: disableSkills,
		exposure:      strings.ToLower(strings.TrimSpace(*exposure)),
		exposureSet:   seen["exposure"],
	}
	if update.exposureSet {
		if err := protocol.ValidateMCPExposure(update.exposure); err != nil {
			return c.usagef("capability bind: exposure %v", err)
		}
	}
	if !update.changes() {
		return c.usagef("capability bind needs at least one of --enable-mcp, --disable-mcp, --readonly-mcp, --enable-skill, --disable-skill or --exposure")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCapabilities(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	bindings, err := daemon.CapabilityBindingsGet(ctx)
	if err != nil {
		c.errorf("read the capability bindings: %v", err)
		return exitError
	}
	override := update.apply(scopeOverrideOf(bindings, layer, id))
	bindings = withScopeOverride(bindings, layer, id, override)
	stored, err := daemon.CapabilityBindingsSet(ctx, bindings)
	if err != nil {
		c.errorf("write the capability bindings: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(stored); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "bound    %s\n", scopeName(layer, id))
	if err := c.writeScopeOverride(scopeOverrideOf(stored, layer, id)); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// changes reports whether the call asks for anything at all.
func (u scopeUpdate) changes() bool {
	return u.exposureSet || len(u.enableMCP) > 0 || len(u.disableMCP) > 0 || len(u.readonlyMCP) > 0 ||
		len(u.enableSkills) > 0 || len(u.disableSkills) > 0
}

// cmdCapabilityBindings implements hc capability bindings.
func (c *cli) cmdCapabilityBindings(args []string) int {
	fs := flag.NewFlagSet("hc capability bindings", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the bindings as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("capability bindings takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCapabilities(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	bindings, err := daemon.CapabilityBindingsGet(ctx)
	if err != nil {
		c.errorf("read the capability bindings: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(bindings); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintln(c.stdout, "global")
	if err := c.writeScopeOverride(bindings.Global); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	for _, layer := range []struct {
		title string
		items map[string]client.ScopeOverride
	}{
		{"projects", bindings.Projects},
		{"agents", bindings.Agents},
		{"accounts", bindings.Accounts},
	} {
		fmt.Fprintln(c.stdout, layer.title)
		if len(layer.items) == 0 {
			fmt.Fprintln(c.stdout, "  (none)")
			continue
		}
		for _, id := range sortedScopeKeys(layer.items) {
			fmt.Fprintf(c.stdout, "  %s\n", id)
			if err := c.writeScopeOverride(layer.items[id]); err != nil {
				c.errorf("%v", err)
				return exitError
			}
		}
	}
	return exitOK
}

// cmdCapabilityImport implements hc capability import. It shows the masked
// preview of what the sources hold and stores candidates only after --yes
// confirms the list: what an import stores are capabilities with credentials,
// and the list it stores is the list the preview offered.
func (c *cli) cmdCapabilityImport(args []string) int {
	fs := flag.NewFlagSet("hc capability import", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	var rawSources repeatFlag
	fs.Var(&rawSources, "source", "file or folder to read, optionally suffixed with :format; repeat for several")
	dryRun := fs.Bool("dry-run", false, "only report what an import would store")
	yes := fs.Bool("yes", false, "confirm that the previewed candidates may be stored")
	var rawSelect repeatFlag
	fs.Var(&rawSelect, "select", "name or kind:name of one candidate to store; repeat for several")
	onConflict := fs.String("on-conflict", client.CapabilityImportSkip, "what to do with a stored capability of the same name: skip, rename or overwrite")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("capability import takes no positional argument")
	}
	sources := importSources(rawSources)
	if len(sources) == 0 {
		return c.usagef("capability import needs at least one --source path[:format]")
	}
	strategy := strings.ToLower(strings.TrimSpace(*onConflict))
	switch strategy {
	case client.CapabilityImportSkip, client.CapabilityImportRename, client.CapabilityImportOverwrite:
	default:
		return c.usagef("capability import: on-conflict %q: use skip, rename or overwrite", *onConflict)
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCapabilities(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	preview, err := daemon.CapabilityImportPreview(ctx, client.CapabilityImportPreviewParams{Sources: sources})
	if err != nil {
		c.errorf("preview the import: %v", err)
		return exitError
	}
	if *dryRun {
		if *asJSON {
			if err := c.printJSON(capabilityImportAnswer{DryRun: true, Preview: preview}); err != nil {
				c.errorf("%v", err)
				return exitError
			}
			return exitOK
		}
		if err := c.writeImportPreview(preview); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		fmt.Fprintln(c.stdout, "dry run: nothing was stored")
		return exitOK
	}
	// The selections are taken from the preview the user saw, so the apply stores
	// the list that was shown and a source that changed in between fails a
	// candidate instead of storing something nobody read.
	selections, err := importSelections(preview, rawSelect)
	if err != nil {
		c.errorf("capability import: %v", err)
		return exitUsage
	}
	if len(selections) == 0 {
		c.errorf("capability import: the sources hold no candidate that an import can store")
		return exitError
	}
	if !*yes {
		if err := c.writeImportPreview(preview); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		c.errorf("capability import stores %d candidate(s) and holds their credentials: run it again with --yes to confirm", len(selections))
		return exitError
	}
	applied, err := daemon.CapabilityImportApply(ctx, client.CapabilityImportApplyParams{
		Sources:    sources,
		OnConflict: strategy,
		Selections: selections,
	})
	if err != nil {
		c.errorf("import the candidates: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(capabilityImportAnswer{DryRun: false, Preview: preview, Applied: &applied}); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := c.writeImportPreview(preview); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return c.writeImportResult(applied, strategy)
}

// importSelections narrows a preview to the candidates that may be stored.
// Without a --select every candidate the preview offers is chosen; with one,
// only the named ones, so the list that is stored is the list the user named and
// not whatever a scan finds at the moment of the apply.
func importSelections(preview client.CapabilityImportPreviewResult, wanted []string) ([]client.CapabilityImportSelection, error) {
	blocked := importBlockedNames(preview)
	offered := make([]client.CapabilityImportSelection, 0, len(preview.MCP.Servers)+len(preview.Skills.Skills))
	seen := map[string]bool{}
	for _, server := range preview.MCP.Servers {
		name := server.Preview.Name
		status := server.Preview.Status
		if status != client.CapabilityImportStatusReady && status != client.CapabilityImportStatusDisabled {
			continue
		}
		key := client.CapabilityImportKindMCP + "\x00" + name
		if blocked[name] || seen[key] {
			continue
		}
		seen[key] = true
		offered = append(offered, client.CapabilityImportSelection{
			Kind:   client.CapabilityImportKindMCP,
			Name:   name,
			Source: server.Preview.Source.Path,
		})
	}
	for _, skill := range preview.Skills.Skills {
		key := client.CapabilityImportKindSkill + "\x00" + skill.Name
		if skill.Status != client.CapabilityImportStatusReady || blocked[skill.Name] || seen[key] {
			continue
		}
		seen[key] = true
		offered = append(offered, client.CapabilityImportSelection{
			Kind:   client.CapabilityImportKindSkill,
			Name:   skill.Name,
			Source: skill.Path,
		})
	}
	names := make([]string, 0, len(wanted))
	for _, raw := range wanted {
		if value := strings.TrimSpace(raw); value != "" {
			names = append(names, value)
		}
	}
	if len(names) == 0 {
		return offered, nil
	}
	selected := make([]client.CapabilityImportSelection, 0, len(names))
	matched := map[string]bool{}
	for _, name := range names {
		kind, bare, hasKind := strings.Cut(name, ":")
		found := false
		for _, selection := range offered {
			if hasKind && (!strings.EqualFold(selection.Kind, kind) || selection.Name != bare) {
				continue
			}
			if !hasKind && selection.Name != name {
				continue
			}
			found = true
			key := selection.Kind + "\x00" + selection.Name
			if matched[key] {
				continue
			}
			matched[key] = true
			selected = append(selected, selection)
		}
		if !found {
			return nil, fmt.Errorf("--select %q names no candidate this import can store", name)
		}
	}
	return selected, nil
}

// importBlockedNames are the names of the candidates an import may not settle on
// its own: two sources that declare one server differently, or two skill files
// that claim one name.
func importBlockedNames(preview client.CapabilityImportPreviewResult) map[string]bool {
	blocked := map[string]bool{}
	for _, conflict := range preview.MCP.Conflicts {
		if conflict.Kind == client.CapabilityImportConflictDivergent {
			blocked[conflict.Subject] = true
		}
	}
	for _, conflict := range preview.Skills.Conflicts {
		if conflict.Kind == client.CapabilityImportConflictNameCollision {
			blocked[conflict.Subject] = true
		}
	}
	return blocked
}

// parseScope splits the --scope value into the layer it names and the id
// inside that layer. The global layer has no id.
func parseScope(raw string) (layer, id string, err error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", "", fmt.Errorf("--scope is required")
	}
	layer, id, hasID := strings.Cut(value, ":")
	layer = strings.ToLower(strings.TrimSpace(layer))
	id = strings.TrimSpace(id)
	switch layer {
	case "global":
		if hasID && id != "" {
			return "", "", fmt.Errorf("scope global takes no id")
		}
		return "global", "", nil
	case "project", "agent", "account":
		if id == "" {
			return "", "", fmt.Errorf("scope %s needs an id, for example %s:demo", layer, layer)
		}
		return layer, id, nil
	default:
		return "", "", fmt.Errorf("unknown scope %q: use global, project:<id>, agent:<id> or account:<id>", raw)
	}
}

// scopeName renders one layer and its id as the --scope value names it.
func scopeName(layer, id string) string {
	if layer == "global" || id == "" {
		return layer
	}
	return layer + ":" + id
}

// scopeOverrideOf returns the override one layer holds.
func scopeOverrideOf(bindings client.CapabilityBindings, layer, id string) client.ScopeOverride {
	switch layer {
	case "project":
		return bindings.Projects[id]
	case "agent":
		return bindings.Agents[id]
	case "account":
		return bindings.Accounts[id]
	default:
		return bindings.Global
	}
}

// withScopeOverride returns the bindings with one layer set. A layer that
// holds nothing is dropped from its map, so an empty override never lingers.
func withScopeOverride(bindings client.CapabilityBindings, layer, id string, override client.ScopeOverride) client.CapabilityBindings {
	set := func(layerMap map[string]client.ScopeOverride) map[string]client.ScopeOverride {
		if scopeOverrideEmpty(override) {
			delete(layerMap, id)
			return layerMap
		}
		if layerMap == nil {
			layerMap = map[string]client.ScopeOverride{}
		}
		layerMap[id] = override
		return layerMap
	}
	switch layer {
	case "project":
		bindings.Projects = set(bindings.Projects)
	case "agent":
		bindings.Agents = set(bindings.Agents)
	case "account":
		bindings.Accounts = set(bindings.Accounts)
	default:
		bindings.Global = override
	}
	return bindings
}

// scopeOverrideEmpty reports whether an override asks for nothing.
func scopeOverrideEmpty(override client.ScopeOverride) bool {
	return len(override.EnableMCP) == 0 && len(override.DisableMCP) == 0 && len(override.ReadOnlyMCP) == 0 &&
		len(override.EnableSkills) == 0 && len(override.DisableSkills) == 0 &&
		strings.TrimSpace(override.ToolExposureOverride) == ""
}

// writeScopeOverride writes one override as the lines a person reads.
func (c *cli) writeScopeOverride(override client.ScopeOverride) error {
	if scopeOverrideEmpty(override) {
		_, err := fmt.Fprintln(c.stdout, "  (empty)")
		return err
	}
	lines := []struct{ label, value string }{
		{"enable mcp", strings.Join(override.EnableMCP, ", ")},
		{"disable mcp", strings.Join(override.DisableMCP, ", ")},
		{"readonly mcp", strings.Join(override.ReadOnlyMCP, ", ")},
		{"enable skill", strings.Join(override.EnableSkills, ", ")},
		{"disable skill", strings.Join(override.DisableSkills, ", ")},
		{"exposure", override.ToolExposureOverride},
	}
	for _, line := range lines {
		if strings.TrimSpace(line.value) == "" {
			continue
		}
		if _, err := fmt.Fprintf(c.stdout, "  %-14s %s\n", line.label, line.value); err != nil {
			return fmt.Errorf("write the scope override: %w", err)
		}
	}
	return nil
}

// writeImportPreview writes the masked candidates of one scan. Every value it
// prints came from the daemon with the secrets already replaced, so no
// credential can reach a terminal through it.
func (c *cli) writeImportPreview(preview client.CapabilityImportPreviewResult) error {
	fmt.Fprintf(c.stdout, "mcp servers %d from %d source(s)\n", len(preview.MCP.Servers), preview.MCP.SourcesScanned)
	if len(preview.MCP.Servers) == 0 {
		fmt.Fprintln(c.stdout, "  (none)")
	}
	writer := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	if len(preview.MCP.Servers) > 0 {
		fmt.Fprintln(writer, "  NAME\tSTATUS\tTRANSPORT\tDEFINITION\tSECRETS\tSOURCE")
		for _, candidate := range preview.MCP.Servers {
			server := candidate.Preview
			fmt.Fprintf(writer, "  %s\t%s\t%s\t%s\t%s\t%s\n",
				server.Name, orDash(server.Status), mcpCandidateTransport(server),
				mcpDefinition(server.Command, server.Args, server.URL),
				orDash(strings.Join(importSecretKeys(server), ",")), orDash(server.Source.Path))
		}
	}
	if err := writer.Flush(); err != nil {
		return fmt.Errorf("write the import preview: %w", err)
	}
	for _, candidate := range preview.MCP.Servers {
		if candidate.Preview.Problem == "" {
			continue
		}
		fmt.Fprintf(c.stdout, "  problem %s: %s\n", candidate.Preview.Name, candidate.Preview.Problem)
	}
	if len(preview.MCP.Conflicts) > 0 {
		fmt.Fprintln(c.stdout, "mcp conflicts")
		for _, conflict := range preview.MCP.Conflicts {
			fmt.Fprintf(c.stdout, "  %s %s: %s\n", conflict.Kind, conflict.Subject, conflict.Detail)
		}
	}

	fmt.Fprintf(c.stdout, "skills %d from %d folder(s)\n", len(preview.Skills.Skills), preview.Skills.RootsScanned)
	if len(preview.Skills.Skills) == 0 {
		fmt.Fprintln(c.stdout, "  (none)")
	}
	writer = tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	if len(preview.Skills.Skills) > 0 {
		fmt.Fprintln(writer, "  NAME\tSTATUS\tDESCRIPTION\tPATH")
		for _, candidate := range preview.Skills.Skills {
			fmt.Fprintf(writer, "  %s\t%s\t%s\t%s\n",
				candidate.Name, orDash(candidate.Status), orDash(candidate.Description), orDash(candidate.Path))
		}
	}
	if err := writer.Flush(); err != nil {
		return fmt.Errorf("write the import preview: %w", err)
	}
	for _, candidate := range preview.Skills.Skills {
		if candidate.Problem == "" {
			continue
		}
		fmt.Fprintf(c.stdout, "  problem %s: %s\n", candidate.Name, candidate.Problem)
	}
	if len(preview.Skills.Conflicts) > 0 {
		fmt.Fprintln(c.stdout, "skill conflicts")
		for _, conflict := range preview.Skills.Conflicts {
			fmt.Fprintf(c.stdout, "  %s %s: %s\n", conflict.Kind, conflict.Subject, conflict.Detail)
		}
	}
	if preview.Skills.Truncated {
		fmt.Fprintln(c.stdout, "the skill scan stopped at its bound and did not read every folder")
	}
	return nil
}

// writeImportResult writes what an apply stored, skipped, renamed or refused.
func (c *cli) writeImportResult(result client.CapabilityImportApplyResult, strategy string) int {
	fmt.Fprintf(c.stdout, "imported    %d\n", len(result.Imported))
	for _, selection := range result.Imported {
		fmt.Fprintf(c.stdout, "  %s\n", importSelectionName(selection))
	}
	if len(result.Overwritten) > 0 {
		fmt.Fprintf(c.stdout, "overwritten %d\n", len(result.Overwritten))
		for _, selection := range result.Overwritten {
			fmt.Fprintf(c.stdout, "  %s\n", importSelectionName(selection))
		}
	}
	if len(result.Skipped) > 0 {
		fmt.Fprintf(c.stdout, "skipped     %d (on-conflict %s)\n", len(result.Skipped), strategy)
		for _, selection := range result.Skipped {
			fmt.Fprintf(c.stdout, "  %s\n", importSelectionName(selection))
		}
	}
	for _, from := range sortedRenameKeys(result.Renamed) {
		fmt.Fprintf(c.stdout, "renamed     %s -> %s\n", from, result.Renamed[from])
	}
	if len(result.Failed) > 0 {
		fmt.Fprintf(c.stdout, "failed      %d\n", len(result.Failed))
		for _, failure := range result.Failed {
			fmt.Fprintf(c.stdout, "  %s: %s\n", importSelectionName(failure.Selection), failure.Error)
		}
	}
	if result.Snapshot != nil {
		fmt.Fprintf(c.stdout, "capabilities %d mcp server(s), %d skill(s)\n",
			len(result.Snapshot.Servers), len(result.Snapshot.Skills))
	}
	if len(result.Failed) > 0 {
		c.errorf("%d candidate(s) could not be imported", len(result.Failed))
		return exitError
	}
	return exitOK
}

// importSources turns the --source values into the locations the daemon reads.
func importSources(raw []string) []client.CapabilityImportSource {
	sources := make([]client.CapabilityImportSource, 0, len(raw))
	for _, value := range raw {
		source := parseImportSource(value)
		if source.Path == "" {
			continue
		}
		sources = append(sources, source)
	}
	return sources
}

// parseImportSource splits one --source value into the path the daemon reads
// and the parser it uses. A suffix that is not a known format stays part of the
// path, so a path holding a colon is never cut in half.
func parseImportSource(raw string) client.CapabilityImportSource {
	value := strings.TrimSpace(raw)
	if index := strings.LastIndex(value, ":"); index > 0 {
		suffix := strings.ToLower(strings.TrimSpace(value[index+1:]))
		if importFormats[suffix] {
			return client.CapabilityImportSource{
				Path:   strings.TrimSpace(value[:index]),
				Format: suffix,
			}
		}
	}
	return client.CapabilityImportSource{Path: value}
}

// importSecretKeys names the keys of one scanned server whose values the
// daemon holds back. The preview replaces every one of them with a
// placeholder, so only the names are ever shown.
func importSecretKeys(server client.CapabilityImportMCPServer) []string {
	keys := make([]string, 0, len(server.SecretEnvKeys)+len(server.SecretHeaderKeys))
	keys = append(keys, server.SecretEnvKeys...)
	keys = append(keys, server.SecretHeaderKeys...)
	sort.Strings(keys)
	return keys
}

// importSelectionName renders one candidate as the kind and name a person
// picked.
func importSelectionName(selection client.CapabilityImportSelection) string {
	return selection.Kind + " " + selection.Name
}

// sortedRenameKeys returns the names an import renamed, in a stable order.
func sortedRenameKeys(renamed map[string]string) []string {
	keys := make([]string, 0, len(renamed))
	for key := range renamed {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// sortedScopeKeys returns the ids of one scope layer in a stable order.
func sortedScopeKeys(layer map[string]client.ScopeOverride) []string {
	keys := make([]string, 0, len(layer))
	for key := range layer {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// withValue appends value when the list does not hold it yet.
func withValue(list []string, value string) []string {
	for _, entry := range list {
		if entry == value {
			return list
		}
	}
	return append(list, value)
}

// withoutValue returns the list without value.
func withoutValue(list []string, value string) []string {
	out := make([]string, 0, len(list))
	for _, entry := range list {
		if entry == value {
			continue
		}
		out = append(out, entry)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
