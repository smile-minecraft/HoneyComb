package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// statusAnswer is the JSON document of hc status --json.
type statusAnswer struct {
	Socket string                           `json:"socket"`
	Health client.HealthStatus              `json:"health"`
	Badge  *protocol.NotificationBadgeState `json:"badge,omitempty"`
}

// pairingAnswer is the JSON document of hc pair --json, and the shape the
// daemon returns from pairing.create.
type pairingAnswer struct {
	Code       string    `json:"code"`
	DeviceName string    `json:"deviceName"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// pluginSummary is one plugin of the plugin.list answer.
type pluginSummary struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	Source        string `json:"source"`
	Runtime       string `json:"runtime"`
	State         string `json:"state"`
	Trusted       bool   `json:"trusted"`
	Contributions int    `json:"contributions"`
	Denials       int64  `json:"denials"`
	Reason        string `json:"reason,omitempty"`
}

// pluginAnswer is the answer of plugin.list, plugin.enable and plugin.disable.
type pluginAnswer struct {
	OK      bool            `json:"ok,omitempty"`
	ID      string          `json:"id,omitempty"`
	Plugins []pluginSummary `json:"plugins"`
}

// themeAnswer is the answer of theme.get and theme.set.
type themeAnswer struct {
	ID        string   `json:"id"`
	Available []string `json:"available,omitempty"`
}

// versionAnswer is the JSON document of hc version --json.
type versionAnswer struct {
	Version         string `json:"version"`
	ProtocolVersion string `json:"protocolVersion"`
}

// parseFlags parses one flag set. The second result reports whether the command
// should continue; when it is false the first result is the exit code to return.
func (c *cli) parseFlags(fs *flag.FlagSet, args []string) (int, bool) {
	fs.SetOutput(c.stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			c.usage(c.stdout)
			return exitOK, false
		}
		return exitUsage, false
	}
	return exitOK, true
}

// cmdStatus implements hc status.
func (c *cli) cmdStatus(args []string) int {
	fs := flag.NewFlagSet("hc status", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	path := c.resolveSocket(*socket)
	daemon, err := c.connect(path)
	if err != nil {
		c.errorf("connect to %s: %v", path, err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	health, err := daemon.Health(ctx)
	if err != nil {
		c.errorf("query the daemon on %s: %v", path, err)
		return exitError
	}
	answer := statusAnswer{Socket: path, Health: health}
	if badge, badgeErr := daemon.NotificationBadge(ctx); badgeErr == nil {
		answer.Badge = &badge
	}
	if *asJSON {
		if err := c.printJSON(answer); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}

	fmt.Fprintf(c.stdout, "daemon   %s\n", health.Status)
	fmt.Fprintf(c.stdout, "socket   %s\n", path)
	fmt.Fprintf(c.stdout, "version  %s\n", health.Version)
	fmt.Fprintf(c.stdout, "protocol %s\n", health.ProtocolVersion)
	fmt.Fprintf(c.stdout, "uptime   %s\n", formatUptime(health.UptimeSeconds))
	if answer.Badge != nil {
		fmt.Fprintf(c.stdout, "unread   %d\n", answer.Badge.TotalUnread)
	}
	if !health.Healthy() {
		c.errorf("the daemon on %s is not healthy (%s)", path, health.Status)
		return exitError
	}
	return exitOK
}

// cmdPair implements hc pair.
func (c *cli) cmdPair(args []string) int {
	fs := flag.NewFlagSet("hc pair", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	name := fs.String("name", "", "name of the device that will pair")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	path := c.resolveSocket(*socket)
	daemon, err := c.connect(path)
	if err != nil {
		c.errorf("connect to %s: %v", path, err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	var answer pairingAnswer
	if err := callResult(ctx, daemon, client.MethodPairingCreate, map[string]string{"name": strings.TrimSpace(*name)}, &answer); err != nil {
		c.errorf("mint a pairing code: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(answer); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}

	device := answer.DeviceName
	if device == "" {
		device = "(unnamed device)"
	}
	fmt.Fprintf(c.stdout, "pairing code %s\n", answer.Code)
	fmt.Fprintf(c.stdout, "device       %s\n", device)
	// The address the device dials is a hint the daemon was started with. A
	// daemon that has none, or one that predates the method, still pairs: the
	// code is what matters and the address is what a person reads beside it.
	var hint client.PairingHint
	if err := callResult(ctx, daemon, client.MethodPairingHint, map[string]any{}, &hint); err == nil && hint.PairingAddress != "" {
		fmt.Fprintf(c.stdout, "address      %s\n", hint.PairingAddress)
	}
	fmt.Fprintf(c.stdout, "expires      %s\n", answer.ExpiresAt.UTC().Format(time.RFC3339))
	fmt.Fprintf(c.stdout, "valid for    %s\n", formatRemaining(answer.ExpiresAt, c.now()))
	fmt.Fprintln(c.stdout, "enter this one-time code on the device to finish pairing")
	return exitOK
}

// cmdRevoke implements hc revoke.
func (c *cli) cmdRevoke(args []string) int {
	fs := flag.NewFlagSet("hc revoke", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("revoke needs exactly one device id")
	}
	deviceID := strings.TrimSpace(fs.Arg(0))
	if deviceID == "" {
		return c.usagef("revoke needs a device id")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	path := c.resolveSocket(*socket)
	daemon, err := c.connect(path)
	if err != nil {
		c.errorf("connect to %s: %v", path, err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	if err := callResult(ctx, daemon, client.MethodPairingRevoke, map[string]string{"deviceId": deviceID}, nil); err != nil {
		c.errorf("revoke %s: %v", deviceID, err)
		return exitError
	}
	fmt.Fprintf(c.stdout, "revoked %s\n", deviceID)
	return exitOK
}

// cmdPlugin implements hc plugin list, enable and disable.
func (c *cli) cmdPlugin(args []string) int {
	if len(args) == 0 {
		return c.usagef("plugin needs a subcommand: list, enable or disable")
	}
	action := args[0]
	fs := flag.NewFlagSet("hc plugin "+action, flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args[1:])); !ok {
		return code
	}

	method := client.MethodPluginList
	params := map[string]any(nil)
	switch action {
	case "list":
		if fs.NArg() != 0 {
			return c.usagef("plugin list takes no argument")
		}
	case "enable", "disable":
		if fs.NArg() != 1 {
			return c.usagef("plugin %s needs exactly one plugin id", action)
		}
		id := strings.TrimSpace(fs.Arg(0))
		if id == "" {
			return c.usagef("plugin %s needs a plugin id", action)
		}
		params = map[string]any{"id": id}
		if action == "enable" {
			method = client.MethodPluginEnable
		} else {
			method = client.MethodPluginDisable
		}
	default:
		return c.usagef("unknown plugin subcommand %q", action)
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	path := c.resolveSocket(*socket)
	daemon, err := c.connect(path)
	if err != nil {
		c.errorf("connect to %s: %v", path, err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	var answer pluginAnswer
	if err := callResult(ctx, daemon, method, params, &answer); err != nil {
		c.errorf("plugin %s: %v", action, err)
		return exitError
	}
	out := struct {
		Action  string          `json:"action"`
		ID      string          `json:"id,omitempty"`
		Plugins []pluginSummary `json:"plugins"`
	}{Action: action, ID: answer.ID, Plugins: answer.Plugins}
	if *asJSON {
		if err := c.printJSON(out); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if action != "list" {
		fmt.Fprintf(c.stdout, "%s plugin %s\n", pastTense(action), answer.ID)
	}
	if len(answer.Plugins) == 0 {
		fmt.Fprintln(c.stdout, "no plugins installed")
		return exitOK
	}
	writer := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(writer, "ID\tSTATE\tVERSION\tSOURCE\tCONTRIBUTIONS\tDENIALS\tREASON")
	for _, plugin := range answer.Plugins {
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%d\t%d\t%s\n",
			plugin.ID, plugin.State, plugin.Version, plugin.Source, plugin.Contributions, plugin.Denials, plugin.Reason)
	}
	if err := writer.Flush(); err != nil {
		c.errorf("write the plugin table: %v", err)
		return exitError
	}
	return exitOK
}

// cmdTheme implements hc theme get and set.
func (c *cli) cmdTheme(args []string) int {
	if len(args) == 0 {
		return c.usagef("theme needs a subcommand: get or set")
	}
	action := args[0]
	fs := flag.NewFlagSet("hc theme "+action, flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args[1:])); !ok {
		return code
	}

	method := client.MethodThemeGet
	params := map[string]any(nil)
	switch action {
	case "get":
		if fs.NArg() != 0 {
			return c.usagef("theme get takes no argument")
		}
	case "set":
		if fs.NArg() != 1 {
			return c.usagef("theme set needs exactly one theme id")
		}
		id := strings.TrimSpace(fs.Arg(0))
		if id == "" {
			return c.usagef("theme set needs a theme id")
		}
		method = client.MethodThemeSet
		params = map[string]any{"id": id}
	default:
		return c.usagef("unknown theme subcommand %q", action)
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	path := c.resolveSocket(*socket)
	daemon, err := c.connect(path)
	if err != nil {
		c.errorf("connect to %s: %v", path, err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	var answer themeAnswer
	if err := callResult(ctx, daemon, method, params, &answer); err != nil {
		c.errorf("theme %s: %v", action, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(answer); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if action == "set" {
		fmt.Fprintf(c.stdout, "theme set to %s\n", answer.ID)
	} else {
		fmt.Fprintf(c.stdout, "theme %s\n", answer.ID)
	}
	if len(answer.Available) > 0 {
		fmt.Fprintf(c.stdout, "available %s\n", strings.Join(answer.Available, ", "))
	}
	return exitOK
}

// cmdDispatch implements the hc dispatch command group. The group serves the
// quota subcommand, which reports and merges the two-pool swarm concurrency
// quota; a command line that opens with a flag names no subcommand.
func (c *cli) cmdDispatch(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("dispatch needs a subcommand: quota")
	}
	switch args[0] {
	case "quota":
		return c.runDispatchQuotaCommand(args[1:])
	default:
		return c.usagef("unknown dispatch subcommand %q", args[0])
	}
}

// stringListFlag collects a repeatable flag whose values may also be comma
// separated.
type stringListFlag []string

// String renders the collected values for flag help.
func (f *stringListFlag) String() string { return strings.Join(*f, ",") }

// Set appends every comma separated non-empty value.
func (f *stringListFlag) Set(value string) error {
	for _, part := range strings.Split(value, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			*f = append(*f, trimmed)
		}
	}
	return nil
}

// cmdWork implements hc work list.
func (c *cli) cmdWork(args []string) int {
	if len(args) == 0 {
		return c.usagef("work needs a subcommand: list")
	}
	action := args[0]
	if action != "list" {
		return c.usagef("unknown work subcommand %q", action)
	}
	fs := flag.NewFlagSet("hc work list", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	project := fs.String("project", "", "restrict to one project id")
	parent := fs.String("parent", "", "restrict to the children of one work item")
	owner := fs.String("owner", "", "restrict to one owner")
	limit := fs.Int("limit", 0, "maximum number of work items")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	var statuses stringListFlag
	fs.Var(&statuses, "status", "restrict to a status; repeat or comma separate")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args[1:])); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("work list takes no positional argument")
	}
	if *limit < 0 {
		return c.usagef("work list needs a non-negative limit")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	path := c.resolveSocket(*socket)
	daemon, err := c.connect(path)
	if err != nil {
		c.errorf("connect to %s: %v", path, err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	items, err := daemon.WorkList(ctx, client.WorkFilter{
		ProjectID: strings.TrimSpace(*project),
		ParentID:  strings.TrimSpace(*parent),
		Owner:     strings.TrimSpace(*owner),
		Statuses:  statuses,
		Limit:     *limit,
	})
	if err != nil {
		c.errorf("list work: %v", err)
		return exitError
	}
	if items == nil {
		items = []client.Work{}
	}
	if *asJSON {
		if err := c.printJSON(items); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if len(items) == 0 {
		fmt.Fprintln(c.stdout, "no work items")
		return exitOK
	}
	writer := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(writer, "ID\tKIND\tSTATUS\tRISK\tOWNER\tTITLE")
	for _, item := range items {
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\n",
			item.WorkID, item.Kind, item.Status, item.Risk, item.Owner, item.Title)
	}
	if err := writer.Flush(); err != nil {
		c.errorf("write the work table: %v", err)
		return exitError
	}
	return exitOK
}

// cmdNotify implements hc notify and hc notify read.
func (c *cli) cmdNotify(args []string) int {
	if len(args) > 0 && args[0] == "read" {
		return c.cmdNotifyRead(args[1:])
	}
	fs := flag.NewFlagSet("hc notify", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("notify takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	path := c.resolveSocket(*socket)
	daemon, err := c.connect(path)
	if err != nil {
		c.errorf("connect to %s: %v", path, err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	badge, err := daemon.NotificationBadge(ctx)
	if err != nil {
		c.errorf("read the notification badge: %v", err)
		return exitError
	}
	return c.printBadge(badge, *asJSON, "")
}

// cmdNotifyRead implements hc notify read.
func (c *cli) cmdNotifyRead(args []string) int {
	fs := flag.NewFlagSet("hc notify read", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	count := fs.Int64("count", 0, "number of notifications to acknowledge")
	domain := fs.String("domain", "", "restrict the acknowledgement to one domain")
	project := fs.String("project", "", "restrict the acknowledgement to one project")
	channel := fs.String("channel", "", "restrict the acknowledgement to one channel")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	var ids stringListFlag
	fs.Var(&ids, "id", "notification id to acknowledge; repeat for several")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("notify read takes no positional argument")
	}
	if *count < 0 {
		return c.usagef("notify read needs a non-negative count")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	path := c.resolveSocket(*socket)
	daemon, err := c.connect(path)
	if err != nil {
		c.errorf("connect to %s: %v", path, err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	ack := client.ReadAck{
		IDs:       []string(ids),
		Count:     *count,
		ProjectID: strings.TrimSpace(*project),
		ChannelID: strings.TrimSpace(*channel),
		Domain:    strings.TrimSpace(*domain),
	}
	if err := daemon.MarkRead(ctx, ack); err != nil {
		c.errorf("mark notifications read: %v", err)
		return exitError
	}
	badge, err := daemon.NotificationBadge(ctx)
	if err != nil {
		c.errorf("read the notification badge: %v", err)
		return exitError
	}
	return c.printBadge(badge, *asJSON, "marked read")
}

// printBadge writes a notification badge as text or JSON.
func (c *cli) printBadge(badge protocol.NotificationBadgeState, asJSON bool, lead string) int {
	if asJSON {
		if err := c.printJSON(badge); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if lead != "" {
		fmt.Fprintln(c.stdout, lead)
	}
	fmt.Fprintf(c.stdout, "unread  %d\n", badge.TotalUnread)
	fmt.Fprintf(c.stdout, "bot dm  %d\n", badge.BotDMUnread)
	if badge.HasAlert {
		fmt.Fprintln(c.stdout, "alert   true")
	}
	printCounts := func(label string, counts map[string]int64) {
		if len(counts) == 0 {
			return
		}
		keys := make([]string, 0, len(counts))
		for key := range counts {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			fmt.Fprintf(c.stdout, "%s %s %d\n", label, key, counts[key])
		}
	}
	printCounts("domain ", badge.ByDomain)
	printCounts("project", badge.ByProject)
	printCounts("channel", badge.ByChannel)
	if !badge.UpdatedAt.IsZero() {
		fmt.Fprintf(c.stdout, "updated %s\n", badge.UpdatedAt.UTC().Format(time.RFC3339))
	}
	return exitOK
}

// cmdEvents implements hc events and hc events --follow.
func (c *cli) cmdEvents(args []string) int {
	fs := flag.NewFlagSet("hc events", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	after := fs.Int64("after", 0, "only report events with a sequence greater than this")
	follow := fs.Bool("follow", false, "stream events until interrupted or the limit is reached")
	limit := fs.Int("limit", 0, "stop after this many events")
	asJSON := fs.Bool("json", false, "print events as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("events takes no positional argument")
	}
	if *after < 0 {
		return c.usagef("events needs a non-negative --after sequence")
	}
	if *limit < 0 {
		return c.usagef("events needs a non-negative --limit")
	}

	path := c.resolveSocket(*socket)
	if *follow {
		return c.followEvents(path, *after, *limit, *asJSON)
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connect(path)
	if err != nil {
		c.errorf("connect to %s: %v", path, err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	events, err := daemon.ListEvents(ctx, *after)
	if err != nil {
		c.errorf("list events: %v", err)
		return exitError
	}
	if *limit > 0 && len(events) > *limit {
		events = events[:*limit]
	}
	if *asJSON {
		if events == nil {
			events = []client.Event{}
		}
		if err := c.printJSON(events); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if len(events) == 0 {
		fmt.Fprintln(c.stdout, "no events")
		return exitOK
	}
	for _, event := range events {
		if err := c.writeEventLine(event, false); err != nil {
			c.errorf("%v", err)
			return exitError
		}
	}
	return exitOK
}

// followEvents subscribes to the daemon event stream and writes each event as
// it arrives. With --limit it stops once that many events were delivered.
func (c *cli) followEvents(path string, after int64, limit int, asJSON bool) int {
	ctx, cancel := c.followContext()
	defer cancel()
	daemon, err := c.connect(path)
	if err != nil {
		c.errorf("connect to %s: %v", path, err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	stream, err := daemon.Subscribe(ctx, after)
	if err != nil {
		c.errorf("follow events: %v", err)
		return exitError
	}
	if stream == nil {
		c.errorf("follow events: the daemon returned no stream")
		return exitError
	}
	seen := 0
	for limit == 0 || seen < limit {
		select {
		case <-ctx.Done():
			return exitOK
		case event, ok := <-stream:
			if !ok {
				return exitOK
			}
			if err := c.writeEventLine(event, asJSON); err != nil {
				c.errorf("%v", err)
				return exitError
			}
			seen++
		}
	}
	return exitOK
}

// followContext builds the context of an event follow command.
func (c *cli) followContext() (context.Context, context.CancelFunc) {
	if c.signal != nil {
		return c.signal()
	}
	return context.WithCancel(context.Background())
}

// writeEventLine writes one event as a single line. With asJSON the line is a
// JSON event document; otherwise it is tab separated text.
func (c *cli) writeEventLine(event client.Event, asJSON bool) error {
	if asJSON {
		raw, err := json.Marshal(event)
		if err != nil {
			return fmt.Errorf("encode event: %w", err)
		}
		if _, err := fmt.Fprintf(c.stdout, "%s\n", raw); err != nil {
			return fmt.Errorf("write event: %w", err)
		}
		return nil
	}
	payload := compactEventPayload(event.Payload)
	stamp := event.Timestamp.UTC().Format(time.RFC3339Nano)
	if _, err := fmt.Fprintf(c.stdout, "%d\t%s\t%s\t%s\n", event.Seq, stamp, event.Type, payload); err != nil {
		return fmt.Errorf("write event: %w", err)
	}
	return nil
}

// compactEventPayload renders an event payload on one line.
func compactEventPayload(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}

// cmdVersion prints the CLI and protocol versions. It never talks to a daemon.
func (c *cli) cmdVersion(args []string) int {
	fs := flag.NewFlagSet("hc version", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if *asJSON {
		if err := c.printJSON(versionAnswer{Version: version, ProtocolVersion: protocol.Version}); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "hc %s (protocol %s)\n", version, protocol.Version)
	return exitOK
}

// formatUptime renders a number of seconds as a short duration.
func formatUptime(seconds float64) string {
	if seconds <= 0 {
		return "0s"
	}
	return time.Duration(seconds * float64(time.Second)).Round(time.Second).String()
}

// formatRemaining renders how long is left until deadline.
func formatRemaining(deadline, now time.Time) string {
	if deadline.IsZero() {
		return "unknown"
	}
	remaining := deadline.Sub(now).Round(time.Second)
	if remaining <= 0 {
		return "expired"
	}
	return remaining.String()
}

// pastTense names the completed plugin action.
func pastTense(action string) string {
	if action == "enable" {
		return "enabled"
	}
	return "disabled"
}
