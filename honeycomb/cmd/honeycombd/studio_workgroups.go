package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// handleSessionWorkGroups answers session.workgroups: it returns the persisted
// multi-turn work groups for one session, oldest first.
func (d *Daemon) handleSessionWorkGroups(_ context.Context, params json.RawMessage) (any, error) {
	var p client.SessionWorkGroupsParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	if p.SessionID = strings.TrimSpace(p.SessionID); p.SessionID == "" {
		return nil, invalidParams("sessionId is required")
	}
	groups, err := d.sessions.WorkGroups(p.SessionID, p.Limit)
	if err != nil {
		if errors.Is(err, errSessionNotFound) {
			return nil, notFound("%v", err)
		}
		return nil, internalError(err)
	}
	if groups == nil {
		return []protocol.TurnWorkGroup{}, nil
	}
	return groups, nil
}
