package capbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// HiveWorkToolCheckpoint is the broker-owned tool a running dispatch calls to
// post one line of progress. A run posts a checkpoint as it works instead of
// waiting for a turn to end, so a person watching the plan sees what it is doing
// right now.
const HiveWorkToolCheckpoint = "honeycomb_checkpoint"

// checkpointSchema is the input schema of honeycomb_checkpoint. The identity of
// the caller comes from the session context, never from the arguments.
const checkpointSchema = `{
  "type": "object",
  "properties": {
    "dispatch_id": {"type": "string", "description": "Dispatch the checkpoint reports on."},
    "work_id": {"type": "string", "description": "Work item of the dispatch. The session binding wins when it names one."},
    "phase": {"type": "string", "description": "Orchestration phase the run is in, for example working or verifying."},
    "percent": {"type": "number", "minimum": 0, "maximum": 100, "description": "How far the run believes it is, from 0 to 100."},
    "activity": {"type": "string", "description": "One line about what the run is doing right now."}
  },
  "required": ["dispatch_id", "activity"]
}`

// CheckpointLine is one line of progress a dispatch posts, as the tool received
// it. The daemon stamps the identifier and the time.
type CheckpointLine struct {
	DispatchID string
	WorkID     string
	Sequence   int64
	Phase      protocol.OrchestrationPhase
	Percent    float64
	Activity   string
}

// CheckpointSink records the checkpoint line of a running dispatch. The daemon
// implements it; the tool never writes to the dispatch store itself.
type CheckpointSink interface {
	RecordCheckpoint(ctx context.Context, sess SessionContext, line CheckpointLine) (protocol.ProgressCheckpoint, error)
}

var (
	// ErrCheckpointToolFirewallMissing is returned when a host asks to register
	// the checkpoint tool without a firewall to register it on.
	ErrCheckpointToolFirewallMissing = errors.New("capbroker: honeycomb_checkpoint needs a firewall")
	// ErrCheckpointSinkMissing is returned by a checkpoint tool that was built
	// without a sink: the call fails closed instead of losing the line.
	ErrCheckpointSinkMissing = errors.New("capbroker: honeycomb_checkpoint needs a sink")
)

// CheckpointTool returns the builtin description of honeycomb_checkpoint.
func CheckpointTool() BuiltinTool {
	return BuiltinTool{
		Name:        HiveWorkToolCheckpoint,
		Description: "Post one line of progress for a dispatched run. A run calls this while it works, without waiting for a turn to end, so a person watching the plan reads what it is doing right now instead of a stream of text.",
		ReadOnly:    false,
		BindContext: true,
		InputSchema: json.RawMessage(checkpointSchema),
	}
}

// RegisterCheckpointTool installs honeycomb_checkpoint on fw, served by sink.
func RegisterCheckpointTool(fw *Firewall, sink CheckpointSink) error {
	if fw == nil {
		return ErrCheckpointToolFirewallMissing
	}
	return fw.RegisterBuiltin(CheckpointTool(), (&checkpointTool{sink: sink}).handle)
}

// checkpointTool serves honeycomb_checkpoint.
type checkpointTool struct {
	sink CheckpointSink
}

// handle posts one line of progress under the session binding.
func (t *checkpointTool) handle(ctx context.Context, sess SessionContext, args map[string]any) (ToolResult, error) {
	if err := sess.Validate(); err != nil {
		return ToolResult{}, err
	}
	if t == nil || t.sink == nil {
		return ToolResult{}, ErrCheckpointSinkMissing
	}
	line := CheckpointLine{
		DispatchID: strings.TrimSpace(argString(args, "dispatch_id")),
		WorkID:     strings.TrimSpace(firstNonEmpty(sess.WorkID, argString(args, "work_id"))),
		Phase:      protocol.OrchestrationPhase(strings.TrimSpace(argString(args, "phase"))),
		Percent:    argFloat(args, "percent"),
		Activity:   strings.TrimSpace(argString(args, "activity")),
	}
	if line.Phase == "" {
		line.Phase = protocol.OrchestrationPhaseWorking
	}
	if line.DispatchID == "" {
		return ToolResult{}, fmt.Errorf("%s: dispatch_id is required", HiveWorkToolCheckpoint)
	}
	if line.Activity == "" {
		return ToolResult{}, fmt.Errorf("%s: activity is required: one line about what the run is doing right now", HiveWorkToolCheckpoint)
	}
	checkpoint, err := t.sink.RecordCheckpoint(ctx, sess, line)
	if err != nil {
		return ToolResult{}, err
	}
	return jsonToolResult(checkpoint)
}

// argFloat reads a number argument, accepting the JSON number the firewall
// decoded and the integer types a test passes by hand.
func argFloat(args map[string]any, name string) float64 {
	raw, ok := args[name]
	if !ok || raw == nil {
		return 0
	}
	switch value := raw.(type) {
	case float64:
		return value
	case float32:
		return float64(value)
	case int:
		return float64(value)
	case int64:
		return float64(value)
	case json.Number:
		parsed, err := value.Float64()
		if err == nil {
			return parsed
		}
	}
	return 0
}
