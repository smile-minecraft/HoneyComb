package client

import (
	"context"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// LocalCLIOrigin builds the origin of a change the command line tool on this
// computer makes. Every origin names the client and the session that acted, so
// a change a lead agent made stays traceable to the session it came from.
func LocalCLIOrigin(clientID string) protocol.ConfigOrigin {
	trimmed := strings.TrimSpace(clientID)
	if trimmed == "" {
		trimmed = "hc"
	}
	return protocol.ConfigOrigin{
		Kind:      protocol.CallerScopeLocalCLI,
		ClientID:  trimmed,
		SessionID: "local",
	}
}

// StorageStatus reports what the data directory of the daemon holds right now:
// the usage of every class, its quota and how close it is to it, the paths that
// stay protected and the last collection the governor ran.
func (b *rpcBase) StorageStatus(ctx context.Context) (protocol.StorageStatus, error) {
	var out protocol.StorageStatus
	if err := b.callInto(ctx, MethodStorageStatus, nil, &out); err != nil {
		return protocol.StorageStatus{}, err
	}
	return out, nil
}

// StorageGC asks the one storage governor of the daemon to give storage back. A
// dry run reports what would be given back without deleting anything. The
// request is validated before it is sent, so a class that is never collected
// never reaches the daemon.
func (b *rpcBase) StorageGC(ctx context.Context, req protocol.StorageGCRequest) (protocol.StorageGCResult, error) {
	if req.Origin.Kind == "" {
		req.Origin = LocalCLIOrigin("hc")
	}
	if err := req.Validate(); err != nil {
		return protocol.StorageGCResult{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	var out protocol.StorageGCResult
	if err := b.callInto(ctx, MethodStorageGC, req, &out); err != nil {
		return protocol.StorageGCResult{}, err
	}
	return out, nil
}
