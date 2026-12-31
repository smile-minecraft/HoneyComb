package main

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// checkpointAPI is the dispatch report surface of the SDK client: one line of
// progress a run posts while it works, and the structured completion report it
// posts when it stops.
type checkpointAPI interface {
	client.HoneyCombClient

	// PostProgress appends one progress checkpoint to a dispatch.
	PostProgress(ctx context.Context, request client.ProgressCheckpointRequest) (protocol.ProgressCheckpoint, error)
	// ReportCompletion posts the structured completion report of a dispatch.
	ReportCompletion(ctx context.Context, report protocol.CompletionReport) (protocol.CompletionReport, error)
}

func (c *cli) connectCheckpoint(socketPath string) (checkpointAPI, error) {
	daemon, err := c.connect(socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", socketPath, err)
	}
	typed, ok := daemon.(checkpointAPI)
	if !ok {
		_ = daemon.Close()
		return nil, fmt.Errorf("the client of %s does not serve the dispatch report surface", socketPath)
	}
	return typed, nil
}

// runCheckpointCommand implements hc checkpoint. It posts one line of progress
// for a dispatch and prints the line the daemon stored, so the caller and every
// other reader show the same text.
func (c *cli) runCheckpointCommand(args []string) int {
	fs := flag.NewFlagSet("hc checkpoint", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	dispatch := fs.String("dispatch", "", "dispatch the checkpoint reports on")
	work := fs.String("work", "", "work item of the dispatch")
	phase := fs.String("phase", string(protocol.OrchestrationPhaseWorking), "orchestration phase the run is in")
	percent := fs.Float64("percent", 0, "how far the run believes it is, from 0 to 100")
	sequence := fs.Int64("sequence", 0, "sequence of the checkpoint, left open to take the next one")
	asJSON := fs.Bool("json", false, "print the checkpoint as JSON")
	help := fs.Bool("help", false, "show this help")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if *help {
		fs.SetOutput(c.stdout)
		fs.Usage()
		return exitOK
	}
	activity := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if strings.TrimSpace(*dispatch) == "" {
		return c.usagef("checkpoint needs --dispatch")
	}
	if activity == "" {
		return c.usagef("checkpoint needs the one line about what the run is doing right now")
	}
	request := client.ProgressCheckpointRequest{
		DispatchID: strings.TrimSpace(*dispatch),
		WorkID:     strings.TrimSpace(*work),
		Sequence:   *sequence,
		Phase:      protocol.OrchestrationPhase(strings.TrimSpace(*phase)),
		Percent:    *percent,
		Activity:   activity,
	}
	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectCheckpoint(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()
	checkpoint, err := daemon.PostProgress(ctx, request)
	if err != nil {
		c.errorf("post the checkpoint: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(checkpoint); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if _, err := fmt.Fprintln(c.stdout, checkpoint.Line()); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}
