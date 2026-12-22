// Command honeycomb-desktop is the pure Go HoneyComb Studio desktop entrypoint.
//
// It assembles the four column shell from apps/desktop/internal/app and prints a
// structured status document. The binary has no cgo and no web view dependency,
// so all three platforms build it with CGO_ENABLED=0 in seconds.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/app"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Version is the Studio build version, replaced at build time through
// -ldflags "-X main.Version=...".
var Version = "dev"

// exit codes of the CLI.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

// options are the parsed command line flags.
type options struct {
	headless  bool
	check     bool
	socket    string
	daemonBin string
	config    string
	version   bool
}

// versionDocument is the JSON document printed by --version.
type versionDocument struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Protocol string `json:"protocol"`
	Headless bool   `json:"headlessCapable"`
}

// statusDocument is the JSON document printed by a normal and a headless run.
type statusDocument struct {
	Name     string     `json:"name"`
	Version  string     `json:"version"`
	Protocol string     `json:"protocol"`
	Headless bool       `json:"headless"`
	Endpoint string     `json:"endpoint"`
	Shutdown bool       `json:"shutdown,omitempty"`
	Status   app.Status `json:"status"`
}

// checkItem is one line of the --check report.
type checkItem struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// checkReport is the JSON document printed by --check.
type checkReport struct {
	Name     string      `json:"name"`
	Version  string      `json:"version"`
	Protocol string      `json:"protocol"`
	OK       bool        `json:"ok"`
	Checks   []checkItem `json:"checks"`
	Problems []string    `json:"problems,omitempty"`
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, runtime.GOOS)
	stop()
	os.Exit(code)
}

// run is the testable entrypoint: it never touches the process exit code, the
// real argument list or the real signal handlers.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, goos string) int {
	parsed, err := parseFlags(args, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if parsed.version {
		return writeJSON(stdout, stderr, versionDocument{
			Name:     "honeycomb-desktop",
			Version:  Version,
			Protocol: protocol.Version,
			Headless: true,
		})
	}
	endpoint := app.DefaultEndpoint()
	if parsed.socket != "" {
		endpoint = app.Endpoint{SocketPath: parsed.socket}
	}
	var daemonClient app.DaemonClient
	if !parsed.check && endpoint.Validate() == nil {
		var launcher app.Launcher
		if parsed.daemonBin != "" {
			launcher = &app.ProcessLauncher{
				Binary:     parsed.daemonBin,
				SocketPath: endpoint.SocketPath,
			}
		}
		if connector, connErr := app.NewConnector(endpoint, launcher); connErr == nil {
			daemonClient = connector
		}
	}
	shell, err := app.NewShell(app.Options{
		ConfigPath: parsed.config,
		Platform:   app.DetectPlatform(goos),
		Daemon:     daemonClient,
	})
	if err != nil {
		if daemonClient != nil {
			_ = daemonClient.Close()
		}
		fmt.Fprintf(stderr, "honeycomb-desktop: %v\n", err)
		if parsed.check {
			return writeJSON(stdout, stderr, checkReport{
				Name:     "honeycomb-desktop",
				Version:  Version,
				Protocol: protocol.Version,
				OK:       false,
				Problems: []string{err.Error()},
			})
		}
		return exitFailure
	}
	if parsed.check {
		report := runChecks(shell, endpoint)
		code := writeJSON(stdout, stderr, report)
		if !report.OK {
			return exitFailure
		}
		return code
	}
	if daemonClient != nil {
		timeout := 500 * time.Millisecond
		if parsed.daemonBin != "" {
			timeout = app.DefaultRequestTimeout
		}
		connectCtx, cancel := context.WithTimeout(ctx, timeout)
		if err := shell.ConnectDaemon(connectCtx); err != nil {
			fmt.Fprintf(stderr, "honeycomb-desktop: daemon unavailable (%s): %v\n", endpoint.String(), err)
		}
		cancel()
	}
	document := statusDocument{
		Name:     "honeycomb-desktop",
		Version:  Version,
		Protocol: protocol.Version,
		Headless: parsed.headless,
		Endpoint: endpoint.String(),
		Status:   shell.Status(),
	}
	if code := writeJSON(stdout, stderr, document); code != exitOK {
		_ = shell.Shutdown()
		return code
	}
	if !parsed.headless {
		_ = shell.Shutdown()
		return exitOK
	}
	<-ctx.Done()
	if err := shell.Shutdown(); err != nil {
		fmt.Fprintf(stderr, "honeycomb-desktop: shutdown: %v\n", err)
		return exitFailure
	}
	document.Shutdown = true
	document.Status = shell.Status()
	return writeJSON(stdout, stderr, document)
}

// parseFlags parses the supported command line flags.
func parseFlags(args []string, stderr io.Writer) (options, error) {
	var parsed options
	set := flag.NewFlagSet("honeycomb-desktop", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.BoolVar(&parsed.headless, "headless", false, "assemble the shell and stay alive until a termination signal arrives")
	set.BoolVar(&parsed.check, "check", false, "validate the configuration, theme, plugins, icons and daemon endpoint, then exit")
	set.StringVar(&parsed.socket, "socket", "", "unix socket path of the local honeycombd")
	set.StringVar(&parsed.daemonBin, "daemon-bin", os.Getenv("HONEYCOMB_DAEMON_BIN"), "optional honeycombd executable path for auto-start")
	set.StringVar(&parsed.config, "config", "", "path to the Studio JSON configuration file")
	set.BoolVar(&parsed.version, "version", false, "print the build version and exit")
	set.Usage = func() {
		fmt.Fprintln(stderr, "usage: honeycomb-desktop [--headless] [--check] [--socket PATH] [--daemon-bin PATH] [--config PATH] [--version]")
		set.PrintDefaults()
	}
	if err := set.Parse(args); err != nil {
		return options{}, err
	}
	if set.NArg() > 0 {
		fmt.Fprintf(stderr, "honeycomb-desktop: unexpected argument %q\n", set.Arg(0))
		return options{}, fmt.Errorf("unexpected argument %q", set.Arg(0))
	}
	return parsed, nil
}

// runChecks validates everything the shell needs before it draws a frame.
func runChecks(shell *app.Shell, endpoint app.Endpoint) checkReport {
	report := checkReport{Name: "honeycomb-desktop", Version: Version, Protocol: protocol.Version}
	add := func(name string, ok bool, detail string) {
		report.Checks = append(report.Checks, checkItem{Name: name, OK: ok, Detail: detail})
		if !ok {
			report.Problems = append(report.Problems, name+": "+detail)
		}
	}
	status := shell.Status()
	cfg := shell.Config()
	add("platform", status.Platform != "", string(status.Platform))
	add("layout", status.Layout.StageWidth > 0 && status.Layout.DeckWidth >= app.DeckMinWidth && status.Layout.DeckWidth <= app.DeckMaxWidth,
		fmt.Sprintf("window %.0fx%.0f, stage %.0f, deck %.0f", status.Layout.WindowWidth, status.Layout.WindowHeight, status.Layout.StageWidth, status.Layout.DeckWidth))

	active := status.Theme
	palette := shell.ActivePalette()
	themeOK := active.ID != "" && palette != nil && len(status.Themes) > 0
	detail := fmt.Sprintf("%s (%s), %d themes available", active.Name, active.ID, len(status.Themes))
	if !themeOK {
		detail = "no active palette"
	}
	add("theme", themeOK, detail)

	add("plugins", true, fmt.Sprintf("%d installed, %d enabled", len(status.Plugins), countEnabled(status.Plugins)))
	add("commands", status.Commands > 0, fmt.Sprintf("%d palette commands", status.Commands))
	add("shortcuts", len(shell.Keymap().Bindings()) > 0, fmt.Sprintf("%d key bindings", len(shell.Keymap().Bindings())))
	add("menu", len(status.Menu.MenuBar) > 0 && len(status.Menu.Tray.Items) > 0,
		fmt.Sprintf("%d menu groups, %d tray items", len(status.Menu.MenuBar), len(status.Menu.Tray.Items)))
	icons, iconProblem := checkIcons()
	add("icons", iconProblem == "", fmt.Sprintf("%d icon keys resolve to embedded SVG%s", icons, suffix(iconProblem)))
	endpointProblem := endpoint.Validate()
	endpointDetail := endpoint.String()
	if endpointProblem != nil {
		endpointDetail = endpointProblem.Error()
	}
	add("daemon", endpointProblem == nil, endpointDetail)
	add("config", cfg.Version > 0, fmt.Sprintf("schema version %d", cfg.Version))
	report.OK = len(report.Problems) == 0
	return report
}

// checkIcons resolves every UI icon key against the embedded SVG set.
func checkIcons() (int, string) {
	names := app.IconNames()
	for _, name := range names {
		if _, err := app.ResolveIconSVG(name); err != nil {
			return 0, err.Error()
		}
	}
	return len(names), ""
}

// suffix renders a detail suffix for a passing check.
func suffix(problem string) string {
	if problem == "" {
		return ""
	}
	return " (" + problem + ")"
}

// countEnabled counts the enabled plugins in a settings snapshot.
func countEnabled(plugins []app.PluginView) int {
	enabled := 0
	for _, plugin := range plugins {
		if plugin.Enabled {
			enabled++
		}
	}
	return enabled
}

// writeJSON prints a document as indented JSON and reports the exit code.
func writeJSON(stdout, stderr io.Writer, document any) int {
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(document); err != nil {
		fmt.Fprintf(stderr, "honeycomb-desktop: %v\n", err)
		return exitFailure
	}
	return exitOK
}
