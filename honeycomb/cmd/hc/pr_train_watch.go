package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// pullRequestWatchAPI is the pull request watch surface of the SDK client: one
// session opts in to watch one pull request in the background and reads the
// events that woke it.
type pullRequestWatchAPI interface {
	client.HoneyCombClient

	// PRWatchStart opts a session in to watch one pull request.
	PRWatchStart(ctx context.Context, params client.PRWatchStartParams) (client.PRWatchView, error)
	// PRWatchStatus lists every watch of the daemon.
	PRWatchStatus(ctx context.Context) (client.PRWatchList, error)
	// PRWatchStop ends one watch at the request of its session.
	PRWatchStop(ctx context.Context, params client.PRWatchStopParams) (client.PRWatchView, error)
}

// runPRWatchCommand implements hc pr watch. The first argument is either the
// pull request number or one of the status and stop subcommands.
func (c *cli) cmdPRWatch(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("pr watch needs a pull request number, or the status or stop subcommand")
	}
	switch args[0] {
	case "status":
		return c.cmdPRWatchStatus(args[1:])
	case "stop":
		return c.cmdPRWatchStop(args[1:])
	default:
		return c.cmdPRWatchStart(args)
	}
}

func (c *cli) connectPRWatch(socketPath string) (pullRequestWatchAPI, error) {
	daemon, err := c.connect(socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", socketPath, err)
	}
	typed, ok := daemon.(pullRequestWatchAPI)
	if !ok {
		_ = daemon.Close()
		return nil, fmt.Errorf("the client of %s does not serve the pull request watch surface", socketPath)
	}
	return typed, nil
}

// cmdPRWatchStart implements hc pr watch <number>: one session opts in to watch
// one pull request in the background.
func (c *cli) cmdPRWatchStart(args []string) int {
	fs := flag.NewFlagSet("hc pr watch", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	session := fs.String("session", "", "session that opts in to watch the pull request")
	repo := fs.String("repo", "", "repository of the pull request, owner/name")
	url := fs.String("url", "", "link of the pull request")
	head := fs.String("head", "", "head commit the watch starts from")
	optIn := fs.Bool("opt-in", false, "opt the session in to watch; watching costs tokens, so it stays off without this flag")
	pollSeconds := fs.Int("poll-seconds", 0, "how often the daemon polls the forge; empty keeps the default")
	maxPolls := fs.Int("max-polls", 0, "how many polls the watch may spend; empty keeps the default")
	maxTokens := fs.Int("max-tokens", 0, "how many tokens the watch may spend; empty keeps the default")
	asJSON := fs.Bool("json", false, "print the watch as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("pr watch takes one pull request number")
	}
	number, err := strconv.Atoi(strings.TrimPrefix(fs.Arg(0), "#"))
	if err != nil || number <= 0 {
		return c.usagef("pr watch needs a pull request number, got %q", fs.Arg(0))
	}
	if strings.TrimSpace(*session) == "" {
		return c.usagef("pr watch needs --session: the session that opts in")
	}
	if strings.TrimSpace(*repo) == "" {
		return c.usagef("pr watch needs --repo: the repository of the pull request")
	}
	if !*optIn {
		return c.usagef("pr watch needs --opt-in: watching costs tokens, so the session has to ask for it")
	}
	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPRWatch(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()
	view, err := daemon.PRWatchStart(ctx, client.PRWatchStartParams{
		SessionID:   strings.TrimSpace(*session),
		Repo:        strings.TrimSpace(*repo),
		Number:      number,
		HeadSHA:     strings.TrimSpace(*head),
		PRURL:       strings.TrimSpace(*url),
		OptIn:       *optIn,
		PollSeconds: *pollSeconds,
		MaxPolls:    *maxPolls,
		MaxTokens:   *maxTokens,
	})
	if err != nil {
		c.errorf("watch the pull request: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(view); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := writePRWatchView(c.stdout, view); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdPRWatchStatus lists every watch of the daemon.
func (c *cli) cmdPRWatchStatus(args []string) int {
	fs := flag.NewFlagSet("hc pr watch status", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the watches as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("pr watch status takes no positional argument")
	}
	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPRWatch(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()
	list, err := daemon.PRWatchStatus(ctx)
	if err != nil {
		c.errorf("list the pull request watches: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(list); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if len(list.Watches) == 0 {
		if _, err := fmt.Fprintln(c.stdout, "no pull request watch is running"); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	for _, view := range list.Watches {
		if err := writePRWatchView(c.stdout, view); err != nil {
			c.errorf("%v", err)
			return exitError
		}
	}
	return exitOK
}

// cmdPRWatchStop ends one watch at the request of its session.
func (c *cli) cmdPRWatchStop(args []string) int {
	fs := flag.NewFlagSet("hc pr watch stop", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	session := fs.String("session", "", "session that opted in to watch")
	asJSON := fs.Bool("json", false, "print the watch as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("pr watch stop takes one watch id")
	}
	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPRWatch(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()
	view, err := daemon.PRWatchStop(ctx, client.PRWatchStopParams{
		WatchID:   strings.TrimSpace(fs.Arg(0)),
		SessionID: strings.TrimSpace(*session),
	})
	if err != nil {
		c.errorf("stop the pull request watch: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(view); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := writePRWatchView(c.stdout, view); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// writePRWatchView renders one watch and the events that woke its session.
func writePRWatchView(w io.Writer, view client.PRWatchView) error {
	state := view.State
	if view.StopReason != "" {
		state = fmt.Sprintf("%s (%s)", view.State, view.StopReason)
	}
	if _, err := fmt.Fprintf(w, "watch %s %s#%d %s polls=%d tokens=%d/%d\n",
		view.ID, view.Repo, view.Number, state, view.Polls, view.TokensUsed, view.MaxTokens); err != nil {
		return err
	}
	for _, event := range view.Events {
		stamp := event.At
		if stamp.IsZero() {
			stamp = time.Time{}
		}
		if _, err := fmt.Fprintf(w, "  event %s at %s %s\n", event.Kind, stamp.Format(time.RFC3339), strings.TrimSpace(event.Detail)); err != nil {
			return err
		}
	}
	return nil
}
