// Command hc is the control plane CLI of HoneyComb. It starts honeycombd,
// reports its status, lists work items, reads and acknowledges notifications,
// follows the daemon event stream, mints and revokes device pairing codes,
// lists, enables and disables plugins, and switches the active theme. Exit
// codes are 0 for success, 1 for an execution failure and 2 for a usage error;
// with --json a list command prints one JSON document on stdout and nothing
// else, while events --follow streams one JSON event per line.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// Exit codes of the CLI.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// Environment variables that override the daemon location.
const (
	socketEnv  = "HONEYCOMB_SOCKET"
	dataDirEnv = "HONEYCOMB_DATA_DIR"
	daemonEnv  = "HONEYCOMBD_BIN"
)

// defaultTimeout bounds one CLI request.
const defaultTimeout = 10 * time.Second

// version is the build version of hc. It is replaced at build time through
// -ldflags "-X main.version=...".
var version = "dev"

// cli holds the dependencies of one hc invocation, so the command code is
// exercised by tests without a daemon on disk or a binary on PATH.
type cli struct {
	stdout io.Writer
	stderr io.Writer

	// dial builds the client of one daemon socket. Nil selects the real
	// unix-socket client of the SDK.
	dial func(socketPath string, timeout time.Duration) (client.HoneyCombClient, error)
	// findDaemon resolves the honeycombd executable.
	findDaemon func() (string, error)
	// runDaemon starts honeycombd with the given arguments and waits for it,
	// reporting its exit code.
	runDaemon func(ctx context.Context, binary string, args []string) (int, error)
	// probe reports whether a daemon answers on the socket.
	probe func(socketPath string) bool
	// lookupEnv reads an environment variable.
	lookupEnv func(string) string
	// now reports the current time.
	now func() time.Time
	// timeout bounds one request.
	timeout time.Duration
	// signal builds the context of a follow command that runs until the user
	// interrupts it. Nil follows the process interrupt signal.
	signal func() (context.Context, context.CancelFunc)
}

// newCLI returns a CLI wired to the real filesystem, environment and daemon.
func newCLI(stdout, stderr io.Writer) *cli {
	return &cli{
		stdout:     stdout,
		stderr:     stderr,
		dial:       dialDaemon,
		findDaemon: findDaemonBinary,
		runDaemon:  runDaemonProcess,
		probe:      daemonAnswers,
		lookupEnv:  os.Getenv,
		now:        time.Now,
		timeout:    defaultTimeout,
		signal: func() (context.Context, context.CancelFunc) {
			return signal.NotifyContext(context.Background(), os.Interrupt)
		},
	}
}

func main() {
	os.Exit(newCLI(os.Stdout, os.Stderr).run(os.Args[1:]))
}

// usage writes the command overview.
func (c *cli) usage(w io.Writer) {
	fmt.Fprint(w, `usage: hc <command> [flags]

commands:
  start [--check] [--data-dir dir] [--socket path] [--db file] [--addr host:port]
        serve honeycombd, or validate the configuration with --check
  status [--json]
        report the daemon health summary and unread count
  work list [--project id] [--parent id] [--owner name] [--status name] [--limit n] [--json]
        list the work items of the workspace
  notify [--json]
        report the unread notification badge
  notify read [--id id] [--count n] [--domain name] [--project id] [--channel id] [--json]
        acknowledge notifications as read
  events [--after seq] [--limit n] [--json]
        list the daemon event log after one sequence number
  events --follow [--after seq] [--limit n] [--json]
        stream daemon events until interrupted or --limit is reached
  pair [--name device] [--json]
        mint a one-time pairing code for a device
  revoke <device-id>
        revoke a paired device credential
  plugin list|enable <id>|disable <id> [--json]
        inspect and toggle plugins
  theme get|set <theme-id> [--json]
        read or switch the active theme
  version
        print the hc and protocol versions

flags shared by every command that talks to the daemon:
  --socket path   daemon unix socket (default $HONEYCOMB_SOCKET or
                  <data-dir>/honeycombd.sock)
`)
}

// run dispatches one command line and returns the process exit code.
func (c *cli) run(args []string) int {
	if len(args) == 0 {
		c.usage(c.stderr)
		return exitUsage
	}
	switch args[0] {
	case "start":
		return c.cmdStart(args[1:])
	case "status":
		return c.cmdStatus(args[1:])
	case "work":
		return c.cmdWork(args[1:])
	case "notify":
		return c.cmdNotify(args[1:])
	case "events":
		return c.cmdEvents(args[1:])
	case "pair":
		return c.cmdPair(args[1:])
	case "revoke":
		return c.cmdRevoke(args[1:])
	case "plugin":
		return c.cmdPlugin(args[1:])
	case "theme":
		return c.cmdTheme(args[1:])
	case "version", "--version", "-v":
		return c.cmdVersion(args[1:])
	case "help", "--help", "-h":
		c.usage(c.stdout)
		return exitOK
	default:
		c.errorf("unknown command %q", args[0])
		c.usage(c.stderr)
		return exitUsage
	}
}

// errorf reports one failure on stderr.
func (c *cli) errorf(format string, args ...any) {
	fmt.Fprintf(c.stderr, "hc: "+format+"\n", args...)
}

// usagef reports a usage error and returns the usage exit code.
func (c *cli) usagef(format string, args ...any) int {
	c.errorf(format, args...)
	return exitUsage
}

// printJSON writes one indented JSON document on stdout, which is what the
// --json mode publishes.
func (c *cli) printJSON(value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode result: %w", err)
	}
	if _, err := fmt.Fprintf(c.stdout, "%s\n", raw); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	return nil
}

// requestContext bounds one daemon round trip.
func (c *cli) requestContext() (context.Context, context.CancelFunc) {
	timeout := c.timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return context.WithTimeout(context.Background(), timeout)
}
