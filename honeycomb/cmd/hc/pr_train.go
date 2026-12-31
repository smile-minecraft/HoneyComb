package main

import (
	"context"
	"flag"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// prTrainLabelWidth is the label column of the merge train and steering
// summaries, so every value of one summary starts in the same column.
const prTrainLabelWidth = 26

// prTrainPolicyFlagNames names every flag hc pr train policy set accepts, in the
// order the usage text lists them. A command line has to carry at least one of
// them, otherwise it would store back the policy it just read.
var prTrainPolicyFlagNames = []string{
	"batch-size",
	"merge-method",
	"delete-branch-after-merge",
	"rebase-timeout-seconds",
}

// prTrainAPI is the merge train and steering surface of the SDK client: the
// queue that lands pull requests one batch at a time and the steering message
// that reaches a session whose turn is still running. The local client the CLI
// dials offers every method of it, so no command reaches for raw JSON-RPC.
type prTrainAPI interface {
	client.HoneyCombClient

	// PRTrainStatus returns the queue of the train, the policy it runs with and
	// when it last changed.
	PRTrainStatus(ctx context.Context, params client.PRTrainStatusParams) (protocol.MergeTrainSnapshot, error)
	// PRTrainEnqueue adds pull requests to the train and answers the train as
	// it stands afterwards.
	PRTrainEnqueue(ctx context.Context, req client.PRTrainEnqueueRequest) (protocol.MergeTrainSnapshot, error)
	// PRTrainCancel withdraws one pull request from the train.
	PRTrainCancel(ctx context.Context, req client.PRTrainCancelRequest) (protocol.MergeTrainSnapshot, error)
	// PRTrainPolicyGet returns the policy of the train with its bounds.
	PRTrainPolicyGet(ctx context.Context) (client.PRTrainPolicyView, error)
	// PRTrainPolicySet replaces the policy of the train and returns it as the
	// daemon stores it.
	PRTrainPolicySet(ctx context.Context, policy protocol.MergeTrainPolicy) (client.PRTrainPolicyView, error)
	// SteerSession hands a steering message to a session whose agent is working.
	SteerSession(ctx context.Context, req protocol.SteerRequest) (protocol.SteerResult, error)
	// PRWatchStart opts a session in to watch one pull request in the background.
	PRWatchStart(ctx context.Context, params client.PRWatchStartParams) (client.PRWatchView, error)
	// PRWatchStatus lists every pull request watch of the daemon.
	PRWatchStatus(ctx context.Context) (client.PRWatchList, error)
	// PRWatchStop ends one pull request watch at the request of its session.
	PRWatchStop(ctx context.Context, params client.PRWatchStopParams) (client.PRWatchView, error)
}

// connectPRTrain dials the daemon on socketPath and reports it as the typed
// merge train and steering surface. The caller closes the client it returns.
func (c *cli) connectPRTrain(socketPath string) (prTrainAPI, error) {
	daemon, err := c.connect(socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", socketPath, err)
	}
	typed, ok := daemon.(prTrainAPI)
	if !ok {
		_ = daemon.Close()
		return nil, fmt.Errorf("the client of %s does not serve the merge train surface", socketPath)
	}
	return typed, nil
}

// cmdPR implements hc pr. It is mounted by the hc dispatcher, which hands it the
// arguments behind the pr command. A command line that opens with a flag names
// no subcommand.
func (c *cli) cmdPR(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("pr needs a subcommand: train")
	}
	switch args[0] {
	case "train":
		return c.runPRTrainCommand(args[1:])
	case "watch":
		return c.cmdPRWatch(args[1:])
	default:
		return c.usagef("unknown pr subcommand %q", args[0])
	}
}

// runPRTrainCommand implements hc pr train status, enqueue, cancel and policy. A
// command line that opens with a flag names no subcommand.
func (c *cli) runPRTrainCommand(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("pr train needs a subcommand: status, enqueue, cancel or policy")
	}
	switch args[0] {
	case "status":
		return c.cmdPRTrainStatus(args[1:])
	case "enqueue":
		return c.cmdPRTrainEnqueue(args[1:])
	case "cancel":
		return c.cmdPRTrainCancel(args[1:])
	case "policy":
		return c.runPRTrainPolicyCommand(args[1:])
	default:
		return c.usagef("unknown pr train subcommand %q", args[0])
	}
}

// runPRTrainPolicyCommand implements hc pr train policy get and set. A command
// line that opens with a flag names no subcommand.
func (c *cli) runPRTrainPolicyCommand(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("pr train policy needs a subcommand: get or set")
	}
	switch args[0] {
	case "get":
		return c.cmdPRTrainPolicyGet(args[1:])
	case "set":
		return c.cmdPRTrainPolicySet(args[1:])
	default:
		return c.usagef("unknown pr train policy subcommand %q", args[0])
	}
}

// cmdPRTrainStatus implements hc pr train status: the queue of one base branch,
// the policy the train runs with and when it last changed.
func (c *cli) cmdPRTrainStatus(args []string) int {
	fs := flag.NewFlagSet("hc pr train status", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	trainID := fs.String("train", "", "merge train id; empty reads the train of the base branch")
	baseBranch := fs.String("base-branch", "", "branch the train lands on; empty reads the default branch")
	asJSON := fs.Bool("json", false, "print the train as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("pr train status takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPRTrain(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	snapshot, err := daemon.PRTrainStatus(ctx, client.PRTrainStatusParams{
		TrainID:    *trainID,
		BaseBranch: *baseBranch,
	})
	if err != nil {
		c.errorf("read the merge train: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(snapshot); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := c.writePRTrainSnapshot(snapshot); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdPRTrainEnqueue implements hc pr train enqueue. The pull requests are named
// by number and land in the order they are written, so a caller lists the ones
// that must land first before the ones that depend on them.
//
// --scope-path names the paths the pull requests may touch; repeat it or write
// them apart by commas. Every pull request of the call is held to them, and a
// pull request that touches a file outside them is refused by the train instead
// of being merged.
func (c *cli) cmdPRTrainEnqueue(args []string) int {
	fs := flag.NewFlagSet("hc pr train enqueue", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	trainID := fs.String("train", "", "merge train id; empty names the train of the base branch")
	baseBranch := fs.String("base-branch", "", "branch the train lands on; empty names the default branch")
	var scopePaths stringListFlag
	fs.Var(&scopePaths, "scope-path", "path the pull requests may touch; repeat it or write them apart by commas")
	asJSON := fs.Bool("json", false, "print the train as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() == 0 {
		return c.usagef("pr train enqueue needs at least one pull request number")
	}
	items := make([]client.PRTrainEnqueueItem, 0, fs.NArg())
	for _, arg := range fs.Args() {
		number, err := strconv.Atoi(strings.TrimSpace(arg))
		if err != nil {
			return c.usagef("pr train enqueue needs pull request numbers, got %q", arg)
		}
		items = append(items, client.PRTrainEnqueueItem{PullRequestNumber: number, ScopePaths: []string(scopePaths)})
	}
	request := client.PRTrainEnqueueRequest{
		TrainID:      *trainID,
		BaseBranch:   *baseBranch,
		PullRequests: items,
	}
	if err := request.Validate(); err != nil {
		return c.usagef("pr train enqueue: %v", err)
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPRTrain(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	snapshot, err := daemon.PRTrainEnqueue(ctx, request)
	if err != nil {
		c.errorf("enqueue pull requests: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(snapshot); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if _, err := fmt.Fprintln(c.stdout, "enqueued on the merge train"); err != nil {
		c.errorf("write the answer: %v", err)
		return exitError
	}
	if err := c.writePRTrainSnapshot(snapshot); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdPRTrainCancel implements hc pr train cancel: one pull request leaves the
// train with the reason the person who enqueued it reads.
func (c *cli) cmdPRTrainCancel(args []string) int {
	fs := flag.NewFlagSet("hc pr train cancel", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	trainID := fs.String("train", "", "merge train id; empty names the train of the base branch")
	baseBranch := fs.String("base-branch", "", "branch the train lands on; empty names the default branch")
	reason := fs.String("reason", "", "why the pull request leaves the train")
	asJSON := fs.Bool("json", false, "print the train as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("pr train cancel needs one pull request number")
	}
	number, err := strconv.Atoi(strings.TrimSpace(fs.Arg(0)))
	if err != nil {
		return c.usagef("pr train cancel needs a pull request number, got %q", fs.Arg(0))
	}
	request := client.PRTrainCancelRequest{
		TrainID:           *trainID,
		BaseBranch:        *baseBranch,
		PullRequestNumber: number,
		Reason:            *reason,
	}
	if err := request.Validate(); err != nil {
		return c.usagef("pr train cancel: %v", err)
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPRTrain(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	snapshot, err := daemon.PRTrainCancel(ctx, request)
	if err != nil {
		c.errorf("cancel the pull request: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(snapshot); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if _, err := fmt.Fprintf(c.stdout, "withdrew pull request #%d from the merge train\n", number); err != nil {
		c.errorf("write the answer: %v", err)
		return exitError
	}
	if err := c.writePRTrainSnapshot(snapshot); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdPRTrainPolicyGet implements hc pr train policy get.
func (c *cli) cmdPRTrainPolicyGet(args []string) int {
	fs := flag.NewFlagSet("hc pr train policy get", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the policy as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("pr train policy get takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPRTrain(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	view, err := daemon.PRTrainPolicyGet(ctx)
	if err != nil {
		c.errorf("read the merge train policy: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(view); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := c.writePRTrainPolicyView(view); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdPRTrainPolicySet implements hc pr train policy set. It reads the stored
// policy first and overwrites only the fields the user named, so one flag never
// resets the others, then validates the merged policy before it reaches the
// daemon.
func (c *cli) cmdPRTrainPolicySet(args []string) int {
	fs := flag.NewFlagSet("hc pr train policy set", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	batchSize := fs.Int("batch-size", 0,
		"pull requests the train rebases, tests and merges at once; 0 keeps the stored value")
	mergeMethod := fs.String("merge-method", "",
		"how each pull request lands: squash, merge or rebase; empty keeps the stored value")
	deleteBranch := fs.Bool("delete-branch-after-merge", true,
		"remove the head branch once a pull request has merged")
	rebaseTimeout := fs.Int("rebase-timeout-seconds", 0,
		"seconds one rebase may run before the item fails; 0 keeps the stored value")
	asJSON := fs.Bool("json", false, "print the stored policy as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("pr train policy set takes no positional argument")
	}
	seen := setFlags(fs)
	if !prTrainPolicyFlagSet(seen) {
		return c.usagef("pr train policy set needs at least one of %s", prTrainPolicyFlagList())
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPRTrain(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	current, err := daemon.PRTrainPolicyGet(ctx)
	if err != nil {
		c.errorf("read the merge train policy: %v", err)
		return exitError
	}
	next := current.Policy.Normalize()
	if seen["batch-size"] && *batchSize != 0 {
		next.MaxBatchSize = *batchSize
	}
	if seen["merge-method"] && strings.TrimSpace(*mergeMethod) != "" {
		next.MergeMethod = protocol.MergeMethod(strings.TrimSpace(*mergeMethod))
	}
	if seen["delete-branch-after-merge"] {
		enabled := *deleteBranch
		next.DeleteBranchAfterMerge = &enabled
	}
	if seen["rebase-timeout-seconds"] && *rebaseTimeout != 0 {
		next.RebaseTimeoutSeconds = *rebaseTimeout
	}
	next = next.Normalize()
	if err := next.Validate(); err != nil {
		return c.usagef("pr train policy set: %v", err)
	}

	stored, err := daemon.PRTrainPolicySet(ctx, next)
	if err != nil {
		c.errorf("write the merge train policy: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(stored); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if _, err := fmt.Fprintln(c.stdout, "saved merge train policy"); err != nil {
		c.errorf("write the answer: %v", err)
		return exitError
	}
	if err := c.writePRTrainPolicyView(stored); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// prTrainPolicyFlagSet reports whether a command line carried one of the policy
// flags.
func prTrainPolicyFlagSet(seen map[string]bool) bool {
	for _, name := range prTrainPolicyFlagNames {
		if seen[name] {
			return true
		}
	}
	return false
}

// prTrainPolicyFlagList names every policy flag the way the usage error of
// hc pr train policy set spells them.
func prTrainPolicyFlagList() string {
	flags := make([]string, 0, len(prTrainPolicyFlagNames))
	for _, name := range prTrainPolicyFlagNames {
		flags = append(flags, "--"+name)
	}
	return strings.Join(flags, ", ")
}

// cmdSession implements hc session. It is mounted by the hc dispatcher, which
// hands it the arguments behind the session command. A command line that opens
// with a flag names no subcommand.
func (c *cli) cmdSession(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("session needs a subcommand: steer")
	}
	switch args[0] {
	case "steer":
		return c.cmdSessionSteer(args[1:])
	default:
		return c.usagef("unknown session subcommand %q", args[0])
	}
}

// cmdSessionSteer implements hc session steer: one message of the user reaches a
// session whose agent is working, either with the live turn, after it reaches a
// safe boundary, or after the turn was cancelled for it.
func (c *cli) cmdSessionSteer(args []string) int {
	fs := flag.NewFlagSet("hc session steer", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	runID := fs.String("run", "", "run the message must reach; required by in_flight and interrupt_and_resume")
	mode := fs.String("mode", string(protocol.DefaultSteerDeliveryMode),
		"how the message arrives: queued, in_flight or interrupt_and_resume")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() < 2 {
		return c.usagef("session steer needs a session id and a message")
	}
	sessionID := strings.TrimSpace(fs.Arg(0))
	if sessionID == "" {
		return c.usagef("session steer needs a session id")
	}
	text := strings.TrimSpace(strings.Join(fs.Args()[1:], " "))
	if text == "" {
		return c.usagef("session steer needs a message")
	}
	delivery := protocol.SteerDeliveryMode(strings.TrimSpace(*mode))
	if !delivery.IsValid() {
		return c.usagef("session steer needs a mode of %s, got %q",
			strings.Join(steerDeliveryModeList(), ", "), *mode)
	}
	request := protocol.SteerRequest{
		SessionID: sessionID,
		RunID:     *runID,
		Text:      text,
		Mode:      delivery,
	}
	if err := request.Validate(); err != nil {
		return c.usagef("session steer: %v", err)
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPRTrain(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	result, err := daemon.SteerSession(ctx, request)
	if err != nil {
		c.errorf("steer the session: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(result); err != nil {
			c.errorf("%v", err)
			return exitError
		}
	} else if err := c.writeSteerResult(result); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	if !result.Accepted {
		c.errorf("the session refused the message: %s", orDash(result.Reason))
		return exitError
	}
	return exitOK
}

// steerDeliveryModeList names every delivery mode in the order the usage error
// of hc session steer lists them.
func steerDeliveryModeList() []string {
	modes := protocol.SteerDeliveryModeValues()
	names := make([]string, 0, len(modes))
	for _, mode := range modes {
		names = append(names, string(mode))
	}
	return names
}

// writePRTrainSnapshot prints the train of one base branch: what it holds, the
// policy it runs with and every pull request in the order it processes them.
func (c *cli) writePRTrainSnapshot(snapshot protocol.MergeTrainSnapshot) error {
	normalized := snapshot.Normalize()
	entries := []struct{ label, value string }{
		{"train id", orDash(normalized.TrainID)},
		{"base branch", orDash(normalized.BaseBranch)},
		{"updated at", formatPRTrainTime(normalized.UpdatedAt)},
		{"items", formatPRTrainCounts(normalized.Items)},
	}
	for _, entry := range entries {
		if err := c.writeLabelValue(prTrainLabelWidth, entry.label, entry.value); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(c.stdout); err != nil {
		return fmt.Errorf("write the summary: %w", err)
	}
	if _, err := fmt.Fprintln(c.stdout, "policy"); err != nil {
		return fmt.Errorf("write the summary: %w", err)
	}
	if err := c.writePRTrainPolicy(normalized.Policy); err != nil {
		return err
	}
	if len(normalized.Items) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(c.stdout); err != nil {
		return fmt.Errorf("write the summary: %w", err)
	}
	if _, err := fmt.Fprintln(c.stdout, "pull requests"); err != nil {
		return fmt.Errorf("write the summary: %w", err)
	}
	for _, item := range normalized.Items {
		if _, err := fmt.Fprintf(c.stdout, "  %s\n", formatPRTrainItem(item)); err != nil {
			return fmt.Errorf("write the summary: %w", err)
		}
	}
	return nil
}

// writePRTrainPolicy prints the policy fields in their normalized form, so an
// unset field reads as the default the daemon applies.
func (c *cli) writePRTrainPolicy(policy protocol.MergeTrainPolicy) error {
	normalized := policy.Normalize()
	entries := []struct{ label, value string }{
		{"batch size", strconv.Itoa(normalized.MaxBatchSize)},
		{"merge method", orDash(string(normalized.MergeMethod))},
		{"delete branch after merge", yesNo(normalized.DeleteBranchAfterMergeEnabled())},
		{"rebase timeout seconds", strconv.Itoa(normalized.RebaseTimeoutSeconds)},
	}
	for _, entry := range entries {
		if err := c.writeLabelValue(prTrainLabelWidth, entry.label, entry.value); err != nil {
			return err
		}
	}
	return nil
}

// writePRTrainPolicyView prints the stored policy with the bounds the daemon
// validates it against.
func (c *cli) writePRTrainPolicyView(view client.PRTrainPolicyView) error {
	normalized := view.Normalized()
	if err := c.writePRTrainPolicy(normalized.Policy); err != nil {
		return err
	}
	return c.writeLabelValue(prTrainLabelWidth, "limits", formatPRTrainPolicyLimits(normalized.Limits))
}

// writeSteerResult prints how the daemon delivered a steering message.
func (c *cli) writeSteerResult(result protocol.SteerResult) error {
	entries := []struct{ label, value string }{
		{"session", orDash(result.SessionID)},
		{"run", orDash(result.RunID)},
		{"mode", orDash(string(result.Mode))},
		{"accepted", yesNo(result.Accepted)},
		{"interrupted", yesNo(result.Interrupted)},
		{"accepted at", formatPRTrainTime(result.AcceptedAt)},
		{"reason", orDash(result.Reason)},
	}
	for _, entry := range entries {
		if err := c.writeLabelValue(prTrainLabelWidth, entry.label, entry.value); err != nil {
			return err
		}
	}
	return nil
}

// formatPRTrainItem renders one pull request of the train on one line, so a
// terminal shows what the train works on next and why an item stopped.
func formatPRTrainItem(item protocol.MergeTrainItem) string {
	parts := []string{
		"#" + strconv.Itoa(item.PullRequestNumber),
		orDash(string(item.State)),
		orDash(item.BranchName),
	}
	if title := strings.TrimSpace(item.Title); title != "" {
		parts = append(parts, title)
	}
	line := strings.Join(parts, "  ")
	if reason := strings.TrimSpace(item.Reason); reason != "" {
		line += "  (" + reason + ")"
	}
	return line
}

// formatPRTrainCounts counts the items of a train by state, in the order the
// protocol defines them, so two runs of the same queue read the same. A state a
// daemon reports that the protocol does not define is still counted, at the end
// of the line, so nothing the daemon said is hidden.
func formatPRTrainCounts(items []protocol.MergeTrainItem) string {
	if len(items) == 0 {
		return "none"
	}
	counts := make(map[protocol.MergeTrainItemState]int, len(items))
	for _, item := range items {
		counts[item.State]++
	}
	parts := make([]string, 0, len(counts))
	known := make(map[protocol.MergeTrainItemState]bool, len(counts))
	for _, state := range protocol.MergeTrainItemStateValues() {
		known[state] = true
		if count := counts[state]; count > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count, state))
		}
	}
	unknown := make([]string, 0, len(counts))
	for state, count := range counts {
		if known[state] {
			continue
		}
		unknown = append(unknown, fmt.Sprintf("%d %s", count, state))
	}
	sort.Strings(unknown)
	parts = append(parts, unknown...)
	return strings.Join(parts, ", ")
}

// formatPRTrainPolicyLimits renders the bounds of every policy field on one
// line, so a terminal shows what the daemon would accept.
func formatPRTrainPolicyLimits(limits client.MergeTrainPolicyLimits) string {
	methods := make([]string, 0, len(limits.MergeMethods))
	for _, method := range limits.MergeMethods {
		methods = append(methods, string(method))
	}
	return fmt.Sprintf("batch size %d-%d (default %d), merge methods %s (default %s), "+
		"delete branch after merge %s, rebase timeout seconds %d-%d (default %d)",
		limits.MinBatchSize, limits.MaxBatchSize, limits.DefaultBatchSize,
		orNone(methods), orDash(string(limits.DefaultMergeMethod)),
		yesNo(limits.DefaultDeleteBranchAfterMerge),
		limits.MinRebaseTimeoutSeconds, limits.MaxRebaseTimeoutSeconds,
		limits.DefaultRebaseTimeoutSeconds)
}

// formatPRTrainTime renders one timestamp in UTC, so a train that changed never
// reads differently depending on the machine that asked.
func formatPRTrainTime(at time.Time) string {
	if at.IsZero() {
		return "-"
	}
	return at.UTC().Format(time.RFC3339)
}
