package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/childenv"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/llm"
	"github.com/smile-minecraft/HoneyComb/workbee/pkg/swarm"
)

// runOptions are the flags of the run command.
type runOptions struct {
	role      string
	prompt    string
	model     string
	worktree  string
	branch    string
	scopes    stringList
	presets   stringList
	dataDir   string
	workID    string
	projectID string
	maxSteps  int64
	timeLimit time.Duration
	asJSON    bool
	localIPC  bool
	careful   bool
}

// parseRunOptions parses the flags of the run command.
func parseRunOptions(args []string, errOut io.Writer) (runOptions, error) {
	opts := runOptions{}
	flags := flag.NewFlagSet("workbee run", flag.ContinueOnError)
	flags.SetOutput(errOut)
	flags.StringVar(&opts.role, "role", string(protocol.RoleWorker), "bee role: worker or reviewer")
	flags.StringVar(&opts.prompt, "prompt", "", "task statement of the bee (required)")
	flags.StringVar(&opts.model, "model", "", "model identifier (default "+defaultModel+")")
	flags.StringVar(&opts.worktree, "worktree", "", "worktree directory the bee works in (default the current directory)")
	flags.StringVar(&opts.branch, "branch", "", "branch the bee may publish")
	flags.Var(&opts.scopes, "scope", "glob pattern the bee may write; repeat or comma separate")
	flags.Var(&opts.presets, "allowed-preset", "command preset the sandbox allows; repeat or comma separate")
	flags.StringVar(&opts.dataDir, "data-dir", "", "directory of telemetry.jsonl and transcripts")
	flags.StringVar(&opts.workID, "work-id", "", "work item the run is attributed to")
	flags.StringVar(&opts.projectID, "project-id", "", "project the run is attributed to")
	flags.Int64Var(&opts.maxSteps, "max-steps", 0, "step budget of the bee; zero is unbounded")
	flags.DurationVar(&opts.timeLimit, "time-limit", 0, "wall clock budget of the bee; zero uses the broker default")
	flags.BoolVar(&opts.asJSON, "json", false, "print the run status as JSON")
	flags.BoolVar(&opts.localIPC, "local-ipc", false, localIPCFlagUsage)
	flags.BoolVar(&opts.careful, "careful", false, carefulFlagUsage)
	flags.Usage = func() {
		fmt.Fprintln(errOut, "Usage: workbee run --prompt <text> [flags]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return opts, err
	}
	if flags.NArg() > 0 {
		return opts, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return opts, nil
}

// runCommand runs one bee to completion and reports its result.
func runCommand(ctx context.Context, args []string, io0 streams) int {
	opts, err := parseRunOptions(args, io0.err)
	if err != nil {
		return flagError(io0, "run", err)
	}

	// The tracking comment is metadata, so it is stripped before the prompt
	// reaches the bee and copied into the run attribution instead.
	cleaned, tracking := swarm.ParsePrompt(opts.prompt)
	if strings.TrimSpace(cleaned) == "" {
		fmt.Fprintln(io0.err, "workbee run: --prompt is required")
		return exitUsage
	}
	role := protocol.SubagentRole(strings.TrimSpace(opts.role))
	if !role.IsValid() {
		fmt.Fprintf(io0.err, "workbee run: --role %q is not %s or %s\n", opts.role, protocol.RoleWorker, protocol.RoleReviewer)
		return exitUsage
	}

	model := resolveModel(opts.model)
	if err := checkProviderCredentials(model); err != nil {
		fmt.Fprintf(io0.err, "workbee run: %v\n", err)
		return exitError
	}

	worktree := strings.TrimSpace(opts.worktree)
	if worktree == "" {
		worktree, err = os.Getwd()
		if err != nil {
			fmt.Fprintf(io0.err, "workbee run: resolve the working directory: %v\n", err)
			return exitError
		}
	}

	spec := swarm.RunSpec{
		ProjectID:      opts.projectID,
		WorkID:         opts.workID,
		Role:           role,
		Model:          model,
		Prompt:         cleaned,
		WorktreePath:   worktree,
		BranchName:     opts.branch,
		ScopePaths:     opts.scopes.copy(),
		AllowedPresets: opts.presets.copy(),
		LocalIPC:       opts.localIPC,
		Careful:        opts.careful,
		Budget:         swarm.BudgetSpec{MaxSteps: opts.maxSteps, TimeLimit: opts.timeLimit},
	}
	if tracking != nil {
		tracking.Apply(&spec)
	}

	broker, err := swarm.NewBroker(swarm.Config{DataDir: resolveDataDir(opts.dataDir)})
	if err != nil {
		fmt.Fprintf(io0.err, "workbee run: %v\n", err)
		return exitError
	}
	defer closeBroker(broker)

	handle, err := broker.Spawn(ctx, spec)
	if err != nil {
		fmt.Fprintf(io0.err, "workbee run: %v\n", err)
		return exitError
	}
	fmt.Fprintf(io0.err, "run %s started (%s)\n", handle.RunID, handle.State)

	status, err := handle.Wait(ctx)
	if err != nil {
		fmt.Fprintf(io0.err, "workbee run: wait for run %s: %v\n", handle.RunID, err)
		return exitError
	}
	writeRunStatus(io0.out, status, opts.asJSON)
	if status.Error != "" {
		fmt.Fprintf(io0.err, "workbee run: %s\n", status.Error)
	}
	if status.State != swarm.StateCompleted {
		return exitError
	}
	return exitOK
}

// writeRunStatus prints the outcome of a run as JSON or as a short summary.
func writeRunStatus(out io.Writer, status swarm.RunStatus, asJSON bool) {
	if asJSON {
		encoded, err := json.MarshalIndent(status, "", "  ")
		if err != nil {
			fmt.Fprintf(out, "run %s %s\n", status.RunID, status.State)
			return
		}
		fmt.Fprintf(out, "%s\n", encoded)
		return
	}
	fmt.Fprintf(out, "run %s %s\n", status.RunID, status.State)
	if status.FinalMessage != "" {
		fmt.Fprintf(out, "%s\n", status.FinalMessage)
	}
	fmt.Fprintf(out, "steps %d, tokens %d in / %d out, cost $%.4f, exec queue %dms, ram throttle %dms\n",
		status.Steps, status.InputTokens, status.OutputTokens, status.EstimatedCostUSD,
		status.ExecQueueWaitMs, status.RAMThrottleMs)
}

// closeBroker closes a broker with a bounded shutdown budget.
func closeBroker(broker swarm.Broker) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = broker.Close(ctx)
}

// checkProviderCredentials reports why a bee cannot reach the provider of a
// model, before a run is spawned.
func checkProviderCredentials(model string) error {
	settings, err := swarm.ResolveProviderSettings(model)
	if err != nil {
		return err
	}
	if settings.APIKey != "" || settings.BaseURL != "" {
		return nil
	}
	if settings.FromEnv {
		return fmt.Errorf("no API key configured for provider %q: set %s or point %s at a compatible endpoint", settings.Provider, swarm.WorkBeeAPIKeyEnv, swarm.WorkBeeBaseURLEnv)
	}
	keyEnv, baseURLEnv := providerEnvNames(settings.Provider)
	return fmt.Errorf("no API key configured for provider %q: set %s or point %s at a compatible endpoint", settings.Provider, keyEnv, baseURLEnv)
}

// providerEnvNames reports the credential and endpoint variables of a provider.
func providerEnvNames(provider llm.Provider) (keyEnv string, baseURLEnv string) {
	switch provider {
	case llm.ProviderAnthropic:
		return childenv.AnthropicAPIKey, "ANTHROPIC_BASE_URL"
	case llm.ProviderGemini:
		return childenv.GeminiAPIKey, "GEMINI_BASE_URL"
	default:
		return childenv.OpenAIAPIKey, "OPENAI_BASE_URL"
	}
}
