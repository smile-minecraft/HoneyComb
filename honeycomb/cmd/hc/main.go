// Command hc is the control plane CLI of HoneyComb. It starts honeycombd,
// reports its status, lists work items, reads and acknowledges notifications,
// follows the daemon event stream, mints and revokes device pairing codes,
// lists, enables and disables plugins, switches the active theme, and manages
// the bots stored on this computer with the escalations they raise. Exit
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
  bot list [--kind native|adapter] [--domain name] [--enabled|--disabled] [--json]
        list the bots stored on this computer; the daemon ships none
  bot get <bot-id> [--json]
        report one bot with its settings and the session it runs
  bot create <name> [--description text] [--avatar text] [--system-prompt text]
          [--agent name] [--account id] [--domain name] [--option K=V] [--disabled] [--json]
        create one bot; every bot is one you created yourself
  bot update <bot-id> [--name text] [--description text] [--avatar text]
          [--system-prompt text] [--agent name] [--account id] [--domain name]
          [--option K=V] [--enabled|--disabled] [--json]
        merge the named fields into one bot and leave the rest untouched
  bot delete <bot-id> --yes [--json]
        remove one bot and the workspace it kept; --yes confirms
  bot reset <bot-id> [--json]
        reopen the conversation session of one bot and keep its workspace files
  bot send <bot-id> <text>... [--json]
        send one message to the session a bot runs
  bot escalate <bot-id> [--title text] [--question text] [--context text]
          [--option text] [--session id] [--json]
        raise a request a person has to answer
  bot escalations [--bot id] [--status pending|approved|rejected] [--limit n] [--json]
        list the escalations bots raised, newest first
  bot decide <escalation-id> <decision> [--note text] [--json]
        answer one escalation, for example with approve or reject
  mcp list [--json]
        list the managed MCP servers with their health and the keys of their secrets
  mcp add <id> [--command cmd] [--arg value] [--url url] [--env K=V] [--secret-env K=V]
          [--header K=V] [--secret-header K=V] [--scope name] [--exposure auto|eager|deferred]
          [--read-only] [--disabled] [--display-name name] [--json]
        store one managed MCP server; a secret value goes to the secret store of the daemon
        and is never shown again
  mcp remove <id> [--json]
        remove one managed MCP server and the secrets it holds
  mcp test <id> [--json]
        probe one managed MCP server and report its health, latency and tools
  skill list [--query text] [--layer name] [--role name] [--all] [--json]
        list the skills of the catalog
  skill add <name> --file SKILL.md | --content text [--description text] [--trigger text]
          [--role name] [--tag name] [--disabled] [--json]
        write one canonical skill
  skill remove <name> [--json]
        remove one canonical skill and the projections it made
  skill sync [--account id] [--force] [--json]
        project the canonical skills onto the isolated accounts
  capability bindings [--json]
        read the four layers of scope overrides
  capability bind --scope global|project:<id>|agent:<id>|account:<id>
          [--enable-mcp id] [--disable-mcp id] [--readonly-mcp id]
          [--enable-skill name] [--disable-skill name] [--exposure mode] [--json]
        merge one scope override into the capability bindings
  capability import --source path[:format] [--select name|kind:name] [--dry-run]
          [--on-conflict skip|rename|overwrite] [--yes] [--json]
        show the masked preview of a foreign MCP or skill location, and import it
        with --yes after the preview; --dry-run only reports what it would store
  prompt show [--socket path] [--json]
        report the prompt injection policy the daemon applies
  prompt set [--enabled bool] [--inject-subagents bool] [--lang code] [--custom text] [--json]
        merge the named fields into the stored prompt injection policy
  prompt preview [--role lead|worker] [--project id] [--system-prompt text] [--json]
        render the Prelude prompt a session would receive
  dispatch quota show [--socket path] [--json]
        report the two-pool swarm concurrency quota
  dispatch quota set [--workbee-per-session n] [--workbee-overall n] [--peer-per-session n]
          [--peer-overall n] [--json]
        merge the named pools into the stored swarm concurrency quota
  resource status [--socket path] [--json]
        report live agent processes, embedded WorkBee sessions, pooled MCP, exec gate and memory telemetry
  resource budget get [--socket path] [--json]
        report the active resource budget policy and its validation bounds
  resource budget set [--upstream-mcp-idle-seconds n] [--max-tool-result-bytes n]
          [--lead-idle-seconds n] [--subagent-idle-seconds n] [--ephemeral-idle-seconds n]
          [--global-heavy-exec-slots n] [--toolchain-jobs-per-agent n] [--min-free-memory-ratio r]
          [--clean-worktree-ttl-seconds n] [--share-toolchain-cache=bool]
          [--prefer-http-virtual-mcp=bool] [--in-process-workbee=bool] [--json]
        merge the named fields into the stored resource budget policy
  resource budget reset [--socket path] [--json]
        restore the default resource budget policy
  pr train status [--train id] [--base-branch name] [--socket path] [--json]
        report the merge train queue of a base branch with the policy it runs with
  pr train enqueue <pull-request>... [--train id] [--base-branch name] [--socket path] [--json]
        add pull requests to the merge train, in the order they must land
  pr train cancel <pull-request> [--train id] [--base-branch name] [--reason text] [--json]
        withdraw one pull request from the merge train
  pr train policy get [--socket path] [--json]
        report the batching and merge policy of the merge train with its bounds
  pr train policy set [--batch-size n] [--merge-method squash|merge|rebase]
          [--delete-branch-after-merge=bool] [--rebase-timeout-seconds n] [--json]
        merge the named fields into the stored merge train policy
  session steer <session-id> <text>... [--mode queued|in_flight|interrupt_and_resume]
          [--run id] [--socket path] [--json]
        steer a running session with a message of the user without ending its turn
  debug profile <cpu|heap|goroutine|mutex> [--seconds n] [--out path] [--socket path]
        read one Go runtime profile out of the daemon profiling socket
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
	case "bot":
		return c.cmdBot(args[1:])
	case "mcp":
		return c.cmdMCP(args[1:])
	case "skill":
		return c.cmdSkill(args[1:])
	case "capability":
		return c.cmdCapability(args[1:])
	case "prompt":
		return c.runPromptCommand(args[1:])
	case "dispatch":
		return c.cmdDispatch(args[1:])
	case "resource":
		return c.runResourceCommand(args[1:])
	case "storage":
		return c.runStorageCommand(args[1:])
	case "checkpoint":
		return c.runCheckpointCommand(args[1:])
	case "debug":
		return c.cmdDebug(args[1:])
	case "pr":
		return c.cmdPR(args[1:])
	case "session":
		return c.cmdSession(args[1:])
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
