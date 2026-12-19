package main

import (
	"errors"
	"flag"
	"fmt"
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
	if code, ok := c.parseFlags(fs, args); !ok {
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
	if code, ok := c.parseFlags(fs, args); !ok {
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
	fmt.Fprintf(c.stdout, "expires      %s\n", answer.ExpiresAt.UTC().Format(time.RFC3339))
	fmt.Fprintf(c.stdout, "valid for    %s\n", formatRemaining(answer.ExpiresAt, c.now()))
	fmt.Fprintln(c.stdout, "enter this one-time code on the device to finish pairing")
	return exitOK
}

// cmdRevoke implements hc revoke.
func (c *cli) cmdRevoke(args []string) int {
	fs := flag.NewFlagSet("hc revoke", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	if code, ok := c.parseFlags(fs, args); !ok {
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
	if code, ok := c.parseFlags(fs, args[1:]); !ok {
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
	if code, ok := c.parseFlags(fs, args[1:]); !ok {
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

// cmdVersion prints the CLI and protocol versions. It never talks to a daemon.
func (c *cli) cmdVersion(args []string) int {
	fs := flag.NewFlagSet("hc version", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, args); !ok {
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
