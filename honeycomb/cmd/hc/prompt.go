package main

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Label columns of the summaries the prompt module prints, so every value of
// one summary starts in the same column.
const (
	// promptLabelWidth is the label column of the injection policy summary.
	promptLabelWidth = 16
	// promptPreviewLabelWidth is the label column of the preview header.
	promptPreviewLabelWidth = 8
	// quotaLabelWidth is the label column of the swarm quota summary.
	quotaLabelWidth = 20
)

// promptPreviewRoles are the roles hc prompt preview renders a Prelude for.
var promptPreviewRoles = []string{protocol.RunRoleLead, protocol.RunRoleWorker}

// promptAPI is the prompt injection and swarm quota surface of the SDK client:
// the injection policy, the live Prelude preview and the two-pool concurrency
// quota. The local client the CLI dials offers every method of it, so no
// command reaches for raw JSON-RPC.
type promptAPI interface {
	client.HoneyCombClient

	// PromptSettings returns the prompt injection policy the daemon applies.
	PromptSettings(ctx context.Context) (client.PromptSettingsView, error)
	// SetPromptSettings replaces the prompt injection policy.
	SetPromptSettings(ctx context.Context, policy protocol.PromptInjectionPolicy) (client.PromptSettingsView, error)
	// PreviewPrompt renders the Prelude prompt a session would receive.
	PreviewPrompt(ctx context.Context, request client.PromptPreviewRequest) (client.PromptPreviewResult, error)
	// DispatchQuota returns the two-pool swarm concurrency quota.
	DispatchQuota(ctx context.Context) (client.DispatchQuotaView, error)
	// SetDispatchQuota replaces the two-pool swarm concurrency quota.
	SetDispatchQuota(ctx context.Context, quota protocol.SwarmConcurrencyPolicy) (client.DispatchQuotaView, error)
}

// connectPrompt dials the daemon on socketPath and reports it as the typed
// prompt surface. The caller closes the client it returns.
func (c *cli) connectPrompt(socketPath string) (promptAPI, error) {
	daemon, err := c.connect(socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", socketPath, err)
	}
	typed, ok := daemon.(promptAPI)
	if !ok {
		_ = daemon.Close()
		return nil, fmt.Errorf("the client of %s does not serve the prompt surface", socketPath)
	}
	return typed, nil
}

// promptFlagBool returns a pointer to a copy of value, so an explicit false is
// told apart from a flag the user never wrote.
func promptFlagBool(value bool) *bool {
	v := value
	return &v
}

// runPromptCommand implements hc prompt show, set and preview. It is mounted by
// the hc dispatcher, which hands it the arguments behind the prompt command. A
// command line that opens with a flag names no subcommand.
func (c *cli) runPromptCommand(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("prompt needs a subcommand: show, set or preview")
	}
	switch args[0] {
	case "show":
		return c.cmdPromptShow(args[1:])
	case "set":
		return c.cmdPromptSet(args[1:])
	case "preview":
		return c.cmdPromptPreview(args[1:])
	default:
		return c.usagef("unknown prompt subcommand %q", args[0])
	}
}

// cmdPromptShow implements hc prompt show.
func (c *cli) cmdPromptShow(args []string) int {
	fs := flag.NewFlagSet("hc prompt show", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the settings as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("prompt show takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPrompt(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	view, err := daemon.PromptSettings(ctx)
	if err != nil {
		c.errorf("read the prompt settings: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(view); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := c.writePromptSettings(view); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdPromptSet implements hc prompt set. It reads the stored policy first and
// overwrites only the fields the user named, so one flag never resets the
// others, then validates the merged policy before it reaches the daemon.
func (c *cli) cmdPromptSet(args []string) int {
	fs := flag.NewFlagSet("hc prompt set", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	enabled := fs.Bool("enabled", protocol.DefaultPromptInjectionEnabled, "inject the shared prompt into agent sessions")
	injectSubagents := fs.Bool("inject-subagents", protocol.DefaultInjectSubagents, "share the injected prompt with spawned subagents")
	lang := fs.String("lang", "", "response language of the agent, for example auto, en, zh-TW or ja; empty resets it to auto")
	custom := fs.String("custom", "", "extra instruction text appended to the injected prompt; empty clears it")
	asJSON := fs.Bool("json", false, "print the stored settings as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("prompt set takes no positional argument")
	}
	seen := setFlags(fs)
	if !seen["enabled"] && !seen["inject-subagents"] && !seen["lang"] && !seen["custom"] {
		return c.usagef("prompt set needs at least one of --enabled, --lang, --custom or --inject-subagents")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPrompt(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	current, err := daemon.PromptSettings(ctx)
	if err != nil {
		c.errorf("read the prompt settings: %v", err)
		return exitError
	}
	next := current.Policy.Normalize()
	if seen["enabled"] {
		next.Enabled = promptFlagBool(*enabled)
	}
	if seen["inject-subagents"] {
		next.InjectSubagents = promptFlagBool(*injectSubagents)
	}
	if seen["lang"] {
		next.ResponseLanguage = *lang
	}
	if seen["custom"] {
		next.CustomInstructions = *custom
	}
	next = next.Normalize()
	if err := next.Validate(); err != nil {
		return c.usagef("prompt set: %v", err)
	}

	stored, err := daemon.SetPromptSettings(ctx, next)
	if err != nil {
		c.errorf("write the prompt settings: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(stored); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if _, err := fmt.Fprintln(c.stdout, "saved prompt settings"); err != nil {
		c.errorf("write the answer: %v", err)
		return exitError
	}
	if err := c.writePromptSettings(stored); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdPromptPreview implements hc prompt preview. The daemon renders the Prelude
// a session would receive without starting an agent, so a settings screen or a
// terminal shows the injection live.
func (c *cli) cmdPromptPreview(args []string) int {
	fs := flag.NewFlagSet("hc prompt preview", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	role := fs.String("role", protocol.RunRoleWorker, "role the prompt is rendered for: lead or worker")
	project := fs.String("project", "", "project id whose project prompt and scope rules ride along")
	systemPrompt := fs.String("system-prompt", "", "system prompt of the session the preview stands in for")
	asJSON := fs.Bool("json", false, "print the preview as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("prompt preview takes no positional argument")
	}
	previewRole := strings.ToLower(strings.TrimSpace(*role))
	if !promptRoleSupported(previewRole) {
		return c.usagef("prompt preview: --role must be %s (got %q)",
			strings.Join(promptPreviewRoles, " or "), *role)
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPrompt(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	result, err := daemon.PreviewPrompt(ctx, client.PromptPreviewRequest{
		Role:         previewRole,
		ProjectID:    strings.TrimSpace(*project),
		SystemPrompt: *systemPrompt,
	})
	if err != nil {
		c.errorf("render the prompt preview: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(result); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := c.writePromptPreview(result); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// promptRoleSupported reports whether role is one of the roles the preview
// renders.
func promptRoleSupported(role string) bool {
	for _, candidate := range promptPreviewRoles {
		if role == candidate {
			return true
		}
	}
	return false
}

// runDispatchQuotaCommand implements hc dispatch quota show and set. It is
// mounted by the hc dispatcher, which hands it the arguments behind the
// dispatch quota command. A command line that opens with a flag names no
// subcommand.
func (c *cli) runDispatchQuotaCommand(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("dispatch quota needs a subcommand: show or set")
	}
	switch args[0] {
	case "show":
		return c.cmdDispatchQuotaShow(args[1:])
	case "set":
		return c.cmdDispatchQuotaSet(args[1:])
	default:
		return c.usagef("unknown dispatch quota subcommand %q", args[0])
	}
}

// cmdDispatchQuotaShow implements hc dispatch quota show.
func (c *cli) cmdDispatchQuotaShow(args []string) int {
	fs := flag.NewFlagSet("hc dispatch quota show", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the quota as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("dispatch quota show takes no positional argument")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPrompt(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	view, err := daemon.DispatchQuota(ctx)
	if err != nil {
		c.errorf("read the dispatch quota: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(view); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := c.writeDispatchQuota(view); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdDispatchQuotaSet implements hc dispatch quota set. It reads the stored
// quota first and overwrites only the pools the user named, so one flag never
// resets the other pool, then validates the merged quota against the hard
// ceilings before it reaches the daemon.
func (c *cli) cmdDispatchQuotaSet(args []string) int {
	fs := flag.NewFlagSet("hc dispatch quota set", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	workBeePerSession := fs.Int("workbee-per-session", 0, "concurrent WorkBee workers inside one session; 0 restores the default")
	workBeeOverall := fs.Int("workbee-overall", 0, "concurrent WorkBee workers across all sessions; 0 restores the default")
	peerPerSession := fs.Int("peer-per-session", 0, "concurrent peer agents inside one session; 0 restores the default")
	peerOverall := fs.Int("peer-overall", 0, "concurrent peer agents across all sessions; 0 restores the default")
	asJSON := fs.Bool("json", false, "print the stored quota as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("dispatch quota set takes no positional argument")
	}
	seen := setFlags(fs)
	if !seen["workbee-per-session"] && !seen["workbee-overall"] && !seen["peer-per-session"] && !seen["peer-overall"] {
		return c.usagef("dispatch quota set needs at least one of --workbee-per-session, --workbee-overall, " +
			"--peer-per-session or --peer-overall")
	}

	ctx, cancel := c.requestContext()
	defer cancel()
	daemon, err := c.connectPrompt(c.resolveSocket(*socket))
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer func() { _ = daemon.Close() }()

	current, err := daemon.DispatchQuota(ctx)
	if err != nil {
		c.errorf("read the dispatch quota: %v", err)
		return exitError
	}
	next := current.Policy.Normalize()
	if seen["workbee-per-session"] {
		next.WorkBeePerSession = *workBeePerSession
	}
	if seen["workbee-overall"] {
		next.WorkBeeOverall = *workBeeOverall
	}
	if seen["peer-per-session"] {
		next.PeerPerSession = *peerPerSession
	}
	if seen["peer-overall"] {
		next.PeerOverall = *peerOverall
	}
	next = next.Normalize()
	if err := next.Validate(); err != nil {
		return c.usagef("dispatch quota set: %v", err)
	}

	stored, err := daemon.SetDispatchQuota(ctx, next)
	if err != nil {
		c.errorf("write the dispatch quota: %v", err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(stored); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if _, err := fmt.Fprintln(c.stdout, "saved dispatch quota"); err != nil {
		c.errorf("write the answer: %v", err)
		return exitError
	}
	if err := c.writeDispatchQuota(stored); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// writePromptSettings prints the injection policy, the response language
// presets and the caps honeycombd enforces on the policy.
func (c *cli) writePromptSettings(view client.PromptSettingsView) error {
	policy := view.Policy.Normalize()
	entries := []struct{ label, value string }{
		{"enabled", yesNo(policy.IsEnabled())},
		{"language", policy.ResponseLanguage},
		{"inject subagents", yesNo(policy.InjectsSubagents())},
	}
	for _, entry := range entries {
		if err := c.writeLabelValue(promptLabelWidth, entry.label, entry.value); err != nil {
			return err
		}
	}
	if err := c.writeLabelBlock(promptLabelWidth, "custom", policy.CustomInstructions); err != nil {
		return err
	}
	if err := c.writeLabelValue(promptLabelWidth, "languages", orNone(view.ResponseLanguages)); err != nil {
		return err
	}
	limits := fmt.Sprintf("language %d characters, custom instructions %d bytes",
		view.Limits.MaxResponseLanguageLength, view.Limits.MaxCustomInstructionsBytes)
	return c.writeLabelValue(promptLabelWidth, "limits", limits)
}

// writePromptPreview prints the rendered Prelude in full, under the header that
// names the role, the response language and the estimated token count.
func (c *cli) writePromptPreview(result client.PromptPreviewResult) error {
	header := []struct{ label, value string }{
		{"role", orDash(result.Role)},
		{"language", orDash(result.ResponseLanguage)},
		{"tokens", fmt.Sprintf("%d", result.EstimatedTokens)},
	}
	for _, entry := range header {
		if err := c.writeLabelValue(promptPreviewLabelWidth, entry.label, entry.value); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(c.stdout); err != nil {
		return fmt.Errorf("write the answer: %w", err)
	}
	rendered := strings.TrimRight(result.Rendered, "\n")
	if strings.TrimSpace(rendered) == "" {
		rendered = "(the daemon rendered an empty prompt)"
	}
	if _, err := fmt.Fprintln(c.stdout, rendered); err != nil {
		return fmt.Errorf("write the rendered prompt: %w", err)
	}
	return nil
}

// writeDispatchQuota prints the two-pool quota and the hard ceilings of both
// pools.
func (c *cli) writeDispatchQuota(view client.DispatchQuotaView) error {
	policy := view.Policy.Normalize()
	entries := []struct{ label, value string }{
		{"workbee per session", fmt.Sprintf("%d", policy.WorkBeePerSession)},
		{"workbee overall", fmt.Sprintf("%d", policy.WorkBeeOverall)},
		{"peer per session", fmt.Sprintf("%d", policy.PeerPerSession)},
		{"peer overall", fmt.Sprintf("%d", policy.PeerOverall)},
		{"max workbee", fmt.Sprintf("%d", view.Limits.MaxWorkBeeConcurrency)},
		{"max peer", fmt.Sprintf("%d", view.Limits.MaxPeerConcurrency)},
	}
	for _, entry := range entries {
		if err := c.writeLabelValue(quotaLabelWidth, entry.label, entry.value); err != nil {
			return err
		}
	}
	return nil
}

// writeLabelValue prints one label and value pair, aligned to width.
func (c *cli) writeLabelValue(width int, label, value string) error {
	if _, err := fmt.Fprintf(c.stdout, "%-*s %s\n", width, label, value); err != nil {
		return fmt.Errorf("write the summary: %w", err)
	}
	return nil
}

// writeLabelBlock prints one label and a value that may hold several lines, so
// the custom instructions of the policy stay readable. The continuation lines
// are indented under the first one.
func (c *cli) writeLabelBlock(width int, label, value string) error {
	trimmed := strings.TrimRight(value, "\n")
	if strings.TrimSpace(trimmed) == "" {
		return c.writeLabelValue(width, label, "-")
	}
	indent := strings.Repeat(" ", width+1)
	for i, line := range strings.Split(trimmed, "\n") {
		if i == 0 {
			if err := c.writeLabelValue(width, label, line); err != nil {
				return err
			}
			continue
		}
		if _, err := fmt.Fprintf(c.stdout, "%s%s\n", indent, line); err != nil {
			return fmt.Errorf("write the summary: %w", err)
		}
	}
	return nil
}
