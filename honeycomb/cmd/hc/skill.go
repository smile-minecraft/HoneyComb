package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// skillRemoveAnswer is the JSON document of hc skill remove --json.
type skillRemoveAnswer struct {
	Name    string `json:"name"`
	Removed bool   `json:"removed"`
}

// cmdSkill implements hc skill list, add, remove and sync.
func (c *cli) cmdSkill(args []string) int {
	if len(args) == 0 {
		return c.usagef("skill needs a subcommand: list, add, remove or sync")
	}
	switch args[0] {
	case "list":
		return c.cmdSkillList(args[1:])
	case "add":
		return c.cmdSkillAdd(args[1:])
	case "remove":
		return c.cmdSkillRemove(args[1:])
	case "sync":
		return c.cmdSkillSync(args[1:])
	default:
		return c.usagef("unknown skill subcommand %q", args[0])
	}
}

// cmdSkillList implements hc skill list.
func (c *cli) cmdSkillList(args []string) int {
	fs := flag.NewFlagSet("hc skill list", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	query := fs.String("query", "", "only report the skills matching this text")
	layer := fs.String("layer", "", "only report the skills of one layer")
	role := fs.String("role", "", "only report the skills of one role")
	all := fs.Bool("all", false, "report the skills a scope turned off as well")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("skill list takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCapabilities(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	skills, err := daemon.SkillList(ctx, client.SkillListParams{
		Query:           strings.TrimSpace(*query),
		Layer:           strings.TrimSpace(*layer),
		Role:            strings.TrimSpace(*role),
		IncludeDisabled: *all,
	})
	if err != nil {
		c.errorf("list the skill catalog: %v", err)
		return exitError
	}
	if skills == nil {
		skills = []client.SkillSummary{}
	}
	if *asJSON {
		if err := c.printJSON(skills); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if len(skills) == 0 {
		fmt.Fprintln(c.stdout, "no skills in the catalog")
		return exitOK
	}
	writer := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(writer, "NAME\tLAYER\tTOKENS\tLAZY\tDISABLED\tTRIGGERS\tROLES\tDESCRIPTION")
	for _, skill := range skills {
		fmt.Fprintf(writer, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n",
			skill.Name, orDash(skill.Layer), skill.BodyTokens, yesNo(skill.LazyLoad), yesNo(skill.Disabled),
			orNone(skill.Triggers), orNone(skill.Roles), orDash(skill.Description))
	}
	if err := writer.Flush(); err != nil {
		c.errorf("write the skill table: %v", err)
		return exitError
	}
	return exitOK
}

// cmdSkillAdd implements hc skill add. The body comes either from a SKILL.md
// file or from --content, never from both.
func (c *cli) cmdSkillAdd(args []string) int {
	fs := flag.NewFlagSet("hc skill add", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	file := fs.String("file", "", "markdown file that holds the skill body")
	content := fs.String("content", "", "markdown body of the skill")
	description := fs.String("description", "", "one line description of the skill")
	var triggers, roles, tags stringListFlag
	fs.Var(&triggers, "trigger", "phrase that selects the skill; repeat or comma separate")
	fs.Var(&roles, "role", "role the skill applies to; repeat or comma separate")
	fs.Var(&tags, "tag", "stack tag of the skill; repeat or comma separate")
	disabled := fs.Bool("disabled", false, "store the skill turned off")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("skill add needs exactly one skill name")
	}
	name := strings.TrimSpace(fs.Arg(0))
	if name == "" {
		return c.usagef("skill add needs a skill name")
	}
	body, code := c.skillBody(*file, *content)
	if code != exitOK {
		return code
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCapabilities(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	detail, err := daemon.SkillUpsert(ctx, client.SkillUpsert{
		Name:        name,
		Description: strings.TrimSpace(*description),
		Content:     body,
		Triggers:    []string(triggers),
		StackTags:   []string(tags),
		Roles:       []string(roles),
		Disabled:    *disabled,
	})
	if err != nil {
		c.errorf("store skill %s: %v", name, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(detail); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "saved skill %s\n", detail.Name)
	if err := c.writeSkillSummary(detail); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// skillBody reads the markdown body of one skill from --file or --content.
func (c *cli) skillBody(file, content string) (string, int) {
	file = strings.TrimSpace(file)
	switch {
	case file != "" && content != "":
		return "", c.usagef("skill add takes either --file or --content, not both")
	case file != "":
		raw, err := os.ReadFile(file)
		if err != nil {
			c.errorf("read %s: %v", file, err)
			return "", exitError
		}
		if strings.TrimSpace(string(raw)) == "" {
			return "", c.usagef("skill add: %s holds no body", file)
		}
		return string(raw), exitOK
	case strings.TrimSpace(content) != "":
		return content, exitOK
	default:
		return "", c.usagef("skill add needs --file or --content")
	}
}

// cmdSkillRemove implements hc skill remove.
func (c *cli) cmdSkillRemove(args []string) int {
	fs := flag.NewFlagSet("hc skill remove", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("skill remove needs exactly one skill name")
	}
	name := strings.TrimSpace(fs.Arg(0))
	if name == "" {
		return c.usagef("skill remove needs a skill name")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCapabilities(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	if err := daemon.SkillRemove(ctx, name); err != nil {
		c.errorf("remove skill %s: %v", name, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(skillRemoveAnswer{Name: name, Removed: true}); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "removed skill %s\n", name)
	return exitOK
}

// cmdSkillSync implements hc skill sync.
func (c *cli) cmdSkillSync(args []string) int {
	fs := flag.NewFlagSet("hc skill sync", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	var accounts stringListFlag
	fs.Var(&accounts, "account", "isolated account to project onto; repeat or comma separate")
	force := fs.Bool("force", false, "project again even where the digest already matches")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("skill sync takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCapabilities(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	statuses, err := daemon.SkillSync(ctx, client.SkillSyncParams{
		AccountIDs: []string(accounts),
		Force:      *force,
	})
	if err != nil {
		c.errorf("sync the skill catalog: %v", err)
		return exitError
	}
	if statuses == nil {
		statuses = []client.SkillSyncAccountStatus{}
	}
	if *asJSON {
		if err := c.printJSON(statuses); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if len(statuses) == 0 {
		fmt.Fprintln(c.stdout, "no isolated accounts to sync")
		return exitOK
	}
	for _, status := range statuses {
		if err := c.writeSkillSyncStatus(status); err != nil {
			c.errorf("%v", err)
			return exitError
		}
	}
	return exitOK
}

// writeSkillSyncStatus writes the projection of the catalog onto one isolated
// account: what the placement engine did, which mechanism it used and where
// every skill landed.
func (c *cli) writeSkillSyncStatus(status client.SkillSyncAccountStatus) error {
	account := orDash(status.AccountID)
	if status.AccountName != "" {
		account += " (" + status.AccountName + ")"
	}
	lines := []struct{ label, value string }{
		{"account", account},
		{"agent", orDash(status.Agent)},
		{"status", skillSyncStatusName(status.Status)},
		{"mechanism", skillSyncMechanismName(status.Mechanism)},
		{"skills", fmt.Sprintf("%d", len(status.Items))},
	}
	if status.Error != "" {
		lines = append(lines, struct{ label, value string }{"error", status.Error})
	}
	for _, line := range lines {
		if _, err := fmt.Fprintf(c.stdout, "%-10s %s\n", line.label, line.value); err != nil {
			return fmt.Errorf("write the skill sync status: %w", err)
		}
	}
	if len(status.Items) == 0 {
		return nil
	}
	writer := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	for _, item := range status.Items {
		note := item.Error
		if note == "" {
			note = item.Target
		}
		if _, err := fmt.Fprintf(writer, "  %s\t%s\t%s\t%s\n",
			item.Skill, skillSyncStatusName(item.Status), skillSyncMechanismName(item.Mechanism), orDash(note)); err != nil {
			return fmt.Errorf("write the skill sync item: %w", err)
		}
	}
	if err := writer.Flush(); err != nil {
		return fmt.Errorf("write the skill sync table: %w", err)
	}
	return nil
}

// writeSkillSummary writes one stored skill as text.
func (c *cli) writeSkillSummary(detail client.SkillDetail) error {
	lines := []struct{ label, value string }{
		{"description", orDash(detail.Description)},
		{"layer", orDash(detail.Layer)},
		{"tokens", fmt.Sprintf("%d", detail.BodyTokens)},
		{"triggers", orNone(detail.Triggers)},
		{"roles", orNone(detail.Roles)},
		{"tags", orNone(detail.StackTags)},
		{"disabled", yesNo(detail.Disabled)},
	}
	if detail.Path != "" {
		lines = append(lines, struct{ label, value string }{"path", detail.Path})
	}
	for _, line := range lines {
		if _, err := fmt.Fprintf(c.stdout, "%-12s %s\n", line.label, line.value); err != nil {
			return fmt.Errorf("write the skill: %w", err)
		}
	}
	return nil
}

// skillSyncStatusName renders one projection status as the word a person
// reads: Synced, Conflict or Failed.
func skillSyncStatusName(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case client.SkillSyncStatusSynced:
		return "Synced"
	case client.SkillSyncStatusConflict:
		return "Conflict"
	case client.SkillSyncStatusFailed:
		return "Failed"
	case client.SkillSyncStatusPending:
		return "Pending"
	case "":
		return "-"
	default:
		return status
	}
}

// skillSyncMechanismName renders how a skill reached an account. A copy is the
// fallback the engine takes where the platform cannot link.
func skillSyncMechanismName(mechanism string) string {
	switch strings.ToLower(strings.TrimSpace(mechanism)) {
	case client.SkillSyncMechanismSymlink:
		return "symlink"
	case client.SkillSyncMechanismJunction:
		return "junction"
	case client.SkillSyncMechanismCopy:
		return "copy (fallback)"
	case "":
		return "-"
	default:
		return mechanism
	}
}
