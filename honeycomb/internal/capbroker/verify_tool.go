package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/pkg/engine"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/execgate"
)

// HiveWorkToolVerifyRun is the broker-owned tool that runs the server side
// verification contracts of one work item.
//
// It is the only broker-owned tool that starts host commands on behalf of an
// agent, so three guards wrap every call: the tool is registered as a write
// tool, which keeps it away from a read-only role; the work item must belong to
// the project of the calling session; and the run has to hold a slot of the
// daemon wide execgate, so a swarm of agents verifying at the same time queues
// instead of starting a compile and test run each.
const HiveWorkToolVerifyRun = "hivework_verify_run"

// verifyRunSchema is the input schema of hivework_verify_run. The identity
// fields are absent on purpose: the session context supplies them.
const verifyRunSchema = `{
  "type": "object",
  "properties": {
    "work_id": {"type": "string", "description": "Work item to verify. The session binding wins when it names one."},
    "kind": {"type": "string", "description": "Verification kind recorded on the evidence row."},
    "summary": {"type": "string", "description": "One line summary stored with the evidence row."},
    "contracts": {"type": "array", "items": {"type": "string"}, "description": "Contract ids to run. Every contract of the worktree runs when empty."},
    "timeout_seconds": {"type": "integer", "minimum": 1, "description": "Bound on one contract command."},
    "expected_version": {"type": "integer", "minimum": 1, "description": "Optimistic lock on the work item version."}
  },
  "required": ["work_id"]
}`

// VerifyTool returns the builtin description of hivework_verify_run, ready to be
// registered on a firewall. All the fields are filled from the session context
// and the stored work item, never from the caller.
func VerifyTool() BuiltinTool {
	return BuiltinTool{
		Name:        HiveWorkToolVerifyRun,
		Description: "Run the server side verification contracts of one work item of the session project and record a server issued evidence row stamped with the worktree fingerprint. The run queues behind the daemon wide heavy execution gate, so a busy host slows the caller down instead of overloading it.",
		ReadOnly:    false,
		BindContext: true,
		InputSchema: json.RawMessage(verifyRunSchema),
	}
}

// ErrVerifyToolFirewallMissing is returned when a host asks to register the
// verify tool without a firewall to register it on.
var ErrVerifyToolFirewallMissing = errors.New("capbroker: hivework_verify_run needs a firewall")

// RegisterVerifyTool installs hivework_verify_run on fw, served from eng and
// throttled by gate.
//
// A nil gate runs every verification immediately, which is what a host without
// a heavy execution budget wants. A nil engine is accepted: every call then
// fails closed with ErrHiveWorkEngineMissing instead of panicking, so the tool
// surface can be registered before the database is open.
func RegisterVerifyTool(fw *Firewall, eng engine.Engine, gate *execgate.Gate) error {
	if fw == nil {
		return ErrVerifyToolFirewallMissing
	}
	verifier := &verifyRunTool{adapter: NewHiveWorkHandlers(eng), gate: gate}
	return fw.RegisterBuiltin(VerifyTool(), verifier.handle)
}

// verifyRunTool serves hivework_verify_run.
type verifyRunTool struct {
	adapter *HiveWorkAdapter
	gate    *execgate.Gate
}

// handle runs one verification under the session binding and the execgate slot.
func (v *verifyRunTool) handle(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if err := sess.Validate(); err != nil {
		return ToolResult{}, err
	}
	// Defence in depth: the firewall already refuses a write tool for a
	// read-only role, and the handler refuses it again so a host that registers
	// the handler without the firewall cannot widen a bot's or a reviewer's
	// reach by accident.
	if IsReadOnlyRole(sess.Role) {
		return ToolResult{}, &PolicyError{
			Tool:   HiveWorkToolVerifyRun,
			Server: BuiltinServer,
			Role:   sess.Role,
			Reason: fmt.Sprintf("role %q is read-only and tool %q runs host commands", sess.Role, HiveWorkToolVerifyRun),
		}
	}
	if v == nil || v.adapter == nil || v.adapter.eng == nil {
		return ToolResult{}, fmt.Errorf("%w: %s", ErrHiveWorkEngineMissing, HiveWorkToolVerifyRun)
	}
	scope, err := newHiveWorkScope(HiveWorkToolVerifyRun, sess, args)
	if err != nil {
		return ToolResult{}, err
	}
	if scope.workID == "" {
		return ToolResult{}, fmt.Errorf("%s: a work item id is required", HiveWorkToolVerifyRun)
	}
	// The cross-project guard: the engine is asked to verify, so the work item
	// must be proven to belong to the project of the calling session first.
	detail, err := v.adapter.requireWork(ctx, HiveWorkToolVerifyRun, scope, scope.workID)
	if err != nil {
		return ToolResult{}, err
	}
	input, err := verifyRunInput(detail.Work, scope, args)
	if err != nil {
		return ToolResult{}, err
	}

	release, err := v.acquire(ctx, scope.workID)
	if err != nil {
		return ToolResult{}, err
	}
	defer release()

	result, err := v.adapter.eng.VerifyRun(ctx, input)
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(result)
}

// acquire takes the heavy execution slot of one verification. A host without a
// gate runs the verification directly.
func (v *verifyRunTool) acquire(ctx context.Context, workID string) (func(), error) {
	if v.gate == nil {
		return func() {}, nil
	}
	release, err := v.gate.Acquire(ctx, HiveWorkToolVerifyRun+" "+workID)
	if err != nil {
		return nil, fmt.Errorf("%s: waiting for a heavy execution slot: %w", HiveWorkToolVerifyRun, err)
	}
	if release == nil {
		return func() {}, nil
	}
	return release, nil
}

// verifyRunInput builds the engine input of one verification run. The identity
// comes from the session and the stored work item: a caller chooses what to
// verify, never who verifies it, and never a directory outside the worktree the
// work item is registered with.
func verifyRunInput(work engine.Work, scope hiveWorkScope, args map[string]any) (engine.VerifyRunInput, error) {
	input := engine.VerifyRunInput{
		WorkID:       work.WorkID,
		Actor:        scope.actor,
		Kind:         argString(args, "kind"),
		Summary:      argString(args, "summary", "note"),
		WorktreePath: strings.TrimSpace(work.WorktreePath),
	}
	if version := intArgument(args, "expected_version", intArgument(args, "expectedVersion", 0)); version > 0 {
		input.ExpectedVersion = version
	}
	if requested := argString(args, "worktree_path", "worktreePath"); requested != "" {
		if !sameWorktreePath(requested, work.WorktreePath) {
			return engine.VerifyRunInput{}, scopeDenied(HiveWorkToolVerifyRun,
				"worktree %q is not the worktree %q the work item %q is registered with",
				requested, work.WorktreePath, work.WorkID)
		}
		input.WorktreePath = strings.TrimSpace(work.WorktreePath)
	}
	contracts, err := verifyContractIDs(args)
	if err != nil {
		return engine.VerifyRunInput{}, err
	}
	input.Contracts = contracts
	timeout, err := verifyTimeout(args)
	if err != nil {
		return engine.VerifyRunInput{}, err
	}
	input.Timeout = timeout
	return input, nil
}

// verifyContractIDs reads the contract ids a caller asked for.
func verifyContractIDs(args map[string]any) ([]string, error) {
	for _, name := range []string{"contracts", "contract_ids", "contractIds", "contract"} {
		raw, ok := args[name]
		if !ok || raw == nil {
			continue
		}
		switch value := raw.(type) {
		case string:
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				return []string{trimmed}, nil
			}
		case []string:
			return trimmedVerifyContractIDs(value), nil
		case []any:
			ids := make([]string, 0, len(value))
			for _, item := range value {
				text, ok := item.(string)
				if !ok {
					return nil, fmt.Errorf("%s: contracts must be a list of contract ids", HiveWorkToolVerifyRun)
				}
				if trimmed := strings.TrimSpace(text); trimmed != "" {
					ids = append(ids, trimmed)
				}
			}
			return ids, nil
		default:
			return nil, fmt.Errorf("%s: contracts must be a list of contract ids", HiveWorkToolVerifyRun)
		}
	}
	return nil, nil
}

// trimmedVerifyContractIDs trims and drops the empty entries of a string slice.
func trimmedVerifyContractIDs(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// verifyTimeout reads the bound one contract command may run for. Both the
// numeric seconds and the duration spelling are accepted.
func verifyTimeout(args map[string]any) (time.Duration, error) {
	seconds := intArgument(args, "timeout_seconds", intArgument(args, "timeoutSeconds", 0))
	if seconds < 0 {
		return 0, fmt.Errorf("%s: timeout_seconds must not be negative (got %d)", HiveWorkToolVerifyRun, seconds)
	}
	if seconds > 0 {
		return time.Duration(seconds) * time.Second, nil
	}
	raw := argString(args, "timeout")
	if raw == "" {
		return 0, nil
	}
	timeout, err := time.ParseDuration(raw)
	if err != nil || timeout <= 0 {
		return 0, fmt.Errorf("%s: timeout %q is not a positive duration", HiveWorkToolVerifyRun, raw)
	}
	return timeout, nil
}

// sameWorktreePath reports whether a requested directory is the worktree the
// work item is registered with. Both sides are made absolute and resolved
// through any symlink, so a host that mounts its worktrees under a linked path
// is not refused for a spelling difference.
func sameWorktreePath(requested, recorded string) bool {
	want := strings.TrimSpace(recorded)
	got := strings.TrimSpace(requested)
	if want == "" || got == "" {
		return false
	}
	if got == want {
		return true
	}
	gotAbs, gotErr := filepath.Abs(got)
	wantAbs, wantErr := filepath.Abs(want)
	if gotErr != nil || wantErr != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(gotAbs); err == nil {
		gotAbs = resolved
	}
	if resolved, err := filepath.EvalSymlinks(wantAbs); err == nil {
		wantAbs = resolved
	}
	return filepath.Clean(gotAbs) == filepath.Clean(wantAbs)
}
