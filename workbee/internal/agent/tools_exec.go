package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/workbee/internal/codemode"
	"github.com/smile-minecraft/HoneyComb/workbee/internal/sandbox"
)

// Execution tool limits.
const (
	// maxPresetOutputBytes caps the stdout and stderr of one preset run that is
	// shown to the model. The sandbox spill file keeps the full stream.
	maxPresetOutputBytes = 32 << 10
	// maxCodemodeOutputBytes caps the rendered CodeMode result.
	maxCodemodeOutputBytes = 32 << 10
)

// Execution tool schemas.
var (
	runPresetSchema = json.RawMessage(`{"type":"object","properties":{"args":{"type":"array","description":"Command and arguments. The program must be in the sandbox preset allowlist.","items":{"type":"string"}},"dir":{"type":"string","description":"Working directory inside the worktree. Defaults to the worktree root."},"env":{"type":"object","description":"Extra environment variables for the command.","additionalProperties":{"type":"string"}}},"required":["args"]}`)
	codemodeSchema  = json.RawMessage(`{"type":"object","properties":{"script":{"type":"string","description":"JavaScript body that runs in a sandboxed runtime. Use tools.search(query) to discover tools and tools.exec(name, args) to call them, and console.log to record lines."}},"required":["script"]}`)
)

// Search implements codemode.Host. It answers tools.search(query) with the
// registered tools that match every word of the query.
func (s *Session) Search(ctx context.Context, query string) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	catalog := s.registry.Catalog()
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return catalog, nil
	}
	matches := make([]ToolInfo, 0, len(catalog))
	for _, info := range catalog {
		haystack := strings.ToLower(info.Name + " " + info.Description + " " + info.Source)
		for _, term := range terms {
			if strings.Contains(haystack, term) {
				matches = append(matches, info)
				break
			}
		}
	}
	return matches, nil
}

// Exec implements codemode.Host. It answers tools.exec(name, args) by calling
// the registry, so a CodeMode script stays bound by the role matrix and by the
// sandbox policy of the session.
func (s *Session) Exec(ctx context.Context, name string, args any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(name)
	switch trimmed {
	case ToolCodemode:
		return nil, fmt.Errorf("codemode: nested %s calls are not allowed", ToolCodemode)
	case ToolSubmitReview:
		return nil, fmt.Errorf("codemode: %s must be called directly, not from a script", ToolSubmitReview)
	case ToolPublishPR:
		// A script has seconds to finish, and the review of a careful publish
		// takes minutes.
		if s.careful != nil {
			return nil, fmt.Errorf("codemode: careful mode needs %s to be called directly, not from a script", ToolPublishPR)
		}
	}
	encoded := json.RawMessage("{}")
	if args != nil {
		payload, err := json.Marshal(args)
		if err != nil {
			return nil, fmt.Errorf("codemode: %s arguments are not JSON serialisable: %v", trimmed, err)
		}
		if text := strings.TrimSpace(string(payload)); text != "" && text != "null" {
			encoded = payload
		}
	}
	result, err := s.registry.Call(ctx, trimmed, encoded)
	if err != nil {
		var denied *PolicyDenyError
		if errors.As(err, &denied) {
			s.count(func(c *Counters) { c.PolicyDenies++ })
		}
		return nil, err
	}
	return map[string]any{"text": result.Text, "isError": result.IsError}, nil
}

// toolRunPreset implements the runPreset tool.
func (s *Session) toolRunPreset(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var args struct {
		Args []string          `json:"args"`
		Dir  string            `json:"dir"`
		Env  map[string]string `json:"env"`
	}
	if err := decodeArgs(call, &args); err != nil {
		return Result{}, err
	}
	if len(args.Args) == 0 || strings.TrimSpace(args.Args[0]) == "" {
		return Result{Text: "runPreset failed: args must name a command", IsError: true}, nil
	}

	runner, err := s.careful.runnerFor(args.Args, args.Env, s.sandbox)
	if err != nil {
		return Result{}, err
	}
	note := s.careful.readOnlyNote(runner, args.Args)
	var watched *watchedRun
	if dir, err := s.presetDir(args.Dir); err == nil {
		watched = s.careful.watch(ctx, args.Args, dir, args.Env)
	}
	outcome, err := runner.Execute(ctx, args.Args, args.Env, args.Dir)
	s.recordSandboxSpills()
	if err != nil {
		if isSandboxPolicyError(err) {
			reason := err.Error()
			if note != "" && errors.Is(err, sandbox.ErrReadOnly) {
				reason += "; " + note
			}
			return Result{}, &PolicyDenyError{Tool: ToolRunPreset, Reason: reason}
		}
		if errors.Is(err, sandbox.ErrHeavyExecCanceled) {
			// The command never started, so the empty output of a run that did
			// not happen must not be read as a passing one.
			return Result{Text: heavyExecCanceledNote(err), IsError: true}, nil
		}
		return Result{}, err
	}
	text := renderCommandResult(args.Args, outcome)
	if note != "" && outcome.ExitCode != 0 {
		text += "\n[" + note + "]\n"
	}
	if recorded := s.careful.record(ctx, watched, outcome); recorded != "" {
		text += "\n" + recorded
	}
	if outcome.TimedOut {
		s.count(func(c *Counters) { c.SandboxTimeouts++ })
	}
	if outcome.OOMKilled {
		s.count(func(c *Counters) { c.SandboxOOMKills++ })
	}
	return Result{
		Text:    text,
		IsError: outcome.ExitCode != 0 || outcome.TimedOut || outcome.OOMKilled,
	}, nil
}

// presetDir names a working directory relative to the worktree root, empty for
// the root itself.
func (s *Session) presetDir(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", nil
	}
	resolved, err := s.sandbox.Policy().CheckPath(dir, false)
	if err != nil {
		return "", err
	}
	if rel := s.relativePath(resolved); rel != "." {
		return rel, nil
	}
	return "", nil
}

// toolCodemode implements the codemode tool.
func (s *Session) toolCodemode(ctx context.Context, call Call) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	var args struct {
		Script string `json:"script"`
	}
	if err := decodeArgs(call, &args); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(args.Script) == "" {
		return Result{Text: "codemode failed: script is empty", IsError: true}, nil
	}

	result, err := s.codemode.Run(ctx, args.Script)
	if result != nil {
		s.count(func(c *Counters) {
			c.CodemodeSearchCalls += int64(result.SearchCalls)
			c.CodemodeExecCalls += int64(result.ExecCalls)
			c.CodemodeHostCalls += int64(result.HostCalls)
			c.OutputSpillCount += int64(result.OutputSpillCount)
		})
	}
	rendered := renderCodemodeResult(result)
	if err != nil {
		return Result{Text: "codemode failed: " + err.Error() + "\n" + rendered, IsError: true}, nil
	}
	return Result{Text: rendered}, nil
}

// heavyExecCanceledNote tells the model that a heavy command never started
// because its wait for a heavy execution slot was canceled.
func heavyExecCanceledNote(err error) string {
	return "runPreset did not start: waiting for a heavy execution slot was canceled (" +
		err.Error() + "). The command ran nowhere and its output says nothing about the code; retry when the host has a free slot."
}

// isSandboxPolicyError reports whether a sandbox error is a policy refusal that
// belongs in the policy deny counter.
func isSandboxPolicyError(err error) bool {
	for _, target := range []error{
		sandbox.ErrReadOnly,
		sandbox.ErrCommandNotAllowed,
		sandbox.ErrDangerousCommand,
		sandbox.ErrScopeViolation,
		sandbox.ErrPathDenied,
		sandbox.ErrPathOutsideRoot,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// renderCommandResult renders one sandboxed command outcome for the model.
func renderCommandResult(args []string, outcome sandbox.CommandResult) string {
	var out strings.Builder
	fmt.Fprintf(&out, "command: %s\n", strings.Join(args, " "))
	fmt.Fprintf(&out, "exit code: %d\n", outcome.ExitCode)
	fmt.Fprintf(&out, "duration: %s\n", outcome.Duration.Round(time.Millisecond))
	if outcome.TimedOut {
		out.WriteString("timed out: true\n")
	}
	if outcome.OOMKilled {
		out.WriteString("out of memory: true\n")
	}
	if outcome.SpillPath != "" {
		fmt.Fprintf(&out, "full output: %s\n", outcome.SpillPath)
	}
	out.WriteString("stdout:\n")
	out.WriteString(truncateOutput(outcome.Stdout, maxPresetOutputBytes))
	out.WriteString("\nstderr:\n")
	out.WriteString(truncateOutput(outcome.Stderr, maxPresetOutputBytes))
	if outcome.Truncated {
		out.WriteString("\n[the sandbox truncated this output; read the spill file for the full stream]\n")
	}
	if outcome.SandboxBlockedIPC {
		out.WriteString("\n[sandbox note: the OS sandbox blocked this command from using local IPC (sockets or pseudo-terminals). " +
			"This is a sandbox restriction, not evidence that the program is broken; do not report the blocked behavior as verified. " +
			"Local IPC stays disabled by default and cannot be enabled by tool arguments or repository files. " +
			"The user can enable it for a run with `workbee run --local-ipc` (or RunSpec.LocalIPC for embedders) on macOS; " +
			"Linux rejects it and Windows keeps refusing execution.]\n")
	}
	return out.String()
}

// renderCodemodeResult renders one CodeMode outcome for the model.
func renderCodemodeResult(result *codemode.Result) string {
	if result == nil {
		return "codemode produced no result"
	}
	var out strings.Builder
	if len(result.Logs) > 0 {
		out.WriteString("logs:\n")
		out.WriteString(truncateOutput(strings.Join(result.Logs, "\n"), maxCodemodeOutputBytes))
		out.WriteString("\n")
	}
	if result.Value != nil {
		encoded, err := json.MarshalIndent(result.Value, "", "  ")
		if err != nil {
			fmt.Fprintf(&out, "value: %v\n", result.Value)
		} else {
			out.WriteString("value:\n")
			out.WriteString(truncateOutput(string(encoded), maxCodemodeOutputBytes))
			out.WriteString("\n")
		}
	}
	fmt.Fprintf(&out, "host calls: search=%d exec=%d\n", result.SearchCalls, result.ExecCalls)
	if result.Truncated {
		fmt.Fprintf(&out, "output spilled to: %s\n", result.SpillPath)
	}
	return out.String()
}

// truncateOutput keeps the head and the tail of a long output.
func truncateOutput(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	head := limit * 2 / 3
	tail := limit - head
	return text[:head] + fmt.Sprintf("\n[... %d bytes elided ...]\n", len(text)-limit) + text[len(text)-tail:]
}
