package client

import (
	"context"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// PostProgress posts one line of progress for a dispatch and returns the
// checkpoint as the daemon stamped it, with its identifier and its time filled
// in. A run posts a checkpoint while it works, without waiting for a turn to
// end, so a person sees what it is doing right now.
func (b *rpcBase) PostProgress(ctx context.Context, request ProgressCheckpointRequest) (protocol.ProgressCheckpoint, error) {
	if strings.TrimSpace(request.DispatchID) == "" {
		return protocol.ProgressCheckpoint{}, fmt.Errorf("%w: dispatchId is required", ErrInvalidConfig)
	}
	var out protocol.ProgressCheckpoint
	if err := b.callInto(ctx, MethodDispatchProgress, request, &out); err != nil {
		return protocol.ProgressCheckpoint{}, err
	}
	return out, nil
}

// ReportCompletion posts the structured completion report of a dispatch and
// returns the report as the daemon stored it. The report is validated before it
// is sent, so a report missing its outcome or its verification runs never
// reaches the daemon.
func (b *rpcBase) ReportCompletion(ctx context.Context, report protocol.CompletionReport) (protocol.CompletionReport, error) {
	if err := report.Validate(); err != nil {
		return protocol.CompletionReport{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	var out protocol.CompletionReport
	if err := b.callInto(ctx, MethodDispatchComplete, report, &out); err != nil {
		return protocol.CompletionReport{}, err
	}
	return out, nil
}
