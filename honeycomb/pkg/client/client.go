package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// JSON-RPC methods the client SDK speaks. The first group is the contract the
// desktop shell depends on; the rest is the daemon control plane.
const (
	// MethodSystemHealth reports the daemon health summary.
	MethodSystemHealth = "system.health"
	// MethodSystemShutdown asks the daemon to end. Only the trusted local socket
	// has it. The daemon answers first and stops its agents on the way down.
	MethodSystemShutdown = "system.shutdown"
	// MethodNotificationBadgeState returns the notification badge projection.
	MethodNotificationBadgeState = "notifications.badge_state"
	// MethodNotificationsMarkRead acknowledges read notifications.
	MethodNotificationsMarkRead = "notifications.mark_read"
	// MethodWorkList returns the work items of the workspace.
	MethodWorkList = "work.list"

	// MethodPing is the gateway liveness probe.
	MethodPing = "gateway.ping"
	// MethodListEvents returns the events after a sequence number.
	MethodListEvents = "gateway.listEvents"
	// MethodNotificationBadge returns the gateway badge projection.
	MethodNotificationBadge = "gateway.notificationBadge"
	// MethodUsageSnapshot returns the usage projection of a session.
	MethodUsageSnapshot = "gateway.usageSnapshot"
	// MethodPlanHexMap returns the hex map projection of a plan.
	MethodPlanHexMap = "gateway.planHexMap"
	// MethodActivePlanHexMap returns the hex map projection of a project, or of
	// the project that changed last when no project is named.
	MethodActivePlanHexMap = "gateway.activePlanHexMap"
	// MethodPairingExchange trades a one-time pairing code for a device token.
	MethodPairingExchange = "pairing.exchange"
	// MethodPairingCreate mints a one-time pairing code.
	MethodPairingCreate = "pairing.create"
	// MethodPairingList lists the paired devices.
	MethodPairingList = "pairing.list"
	// MethodPairingRevoke revokes a paired device.
	MethodPairingRevoke = "pairing.revoke"
	// MethodPluginList lists the installed plugins.
	MethodPluginList = "plugin.list"
	// MethodPluginEnable enables a plugin.
	MethodPluginEnable = "plugin.enable"
	// MethodPluginDisable disables a plugin.
	MethodPluginDisable = "plugin.disable"
	// MethodThemeGet returns the active theme id.
	MethodThemeGet = "theme.get"
	// MethodThemeSet switches the active theme id.
	MethodThemeSet = "theme.set"
)

// JSONRPCVersion is the JSON-RPC envelope version the daemon speaks.
const JSONRPCVersion = "2.0"

// RPC error codes the daemon returns.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
	CodeUnauthorized   = -32001
	CodeNotFound       = -32004
	// CodeRefused reports a request the daemon understood and refused, such as a
	// change it can not make in the state it holds.
	CodeRefused = -32010
)

// IsRefused reports whether err is the daemon refusing a request it understood.
func IsRefused(err error) bool {
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	return rpcErr.Code == CodeRefused
}

// Event is one entry of the daemon event log. Seq is assigned by the daemon
// starting at one and never reused, which makes last_seq resume safe.
type Event struct {
	Seq int64 `json:"seq"`
	// BootID names the daemon boot Seq belongs to. Sequence numbers restart at
	// 1 on every boot, so a cursor is only comparable inside one BootID; the
	// stream rewinds itself when it observes a different one
	// (protocol.ShouldResetEventCursor).
	BootID    string          `json:"bootId,omitempty"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Timestamp time.Time       `json:"timestamp"`
}

// HealthStatus is the answer of system.health.
type HealthStatus struct {
	// Status is "ok" when the daemon serves.
	Status string `json:"status"`
	// OK mirrors Status for callers that prefer a boolean.
	OK bool `json:"ok"`
	// ProtocolVersion is the JSON-RPC protocol version of the daemon.
	ProtocolVersion string `json:"protocolVersion"`
	// Version is the honeycombd build version.
	Version string `json:"version,omitempty"`
	// UptimeSeconds is how long the daemon has been serving.
	UptimeSeconds float64 `json:"uptimeSeconds"`
	// StartedAt is the time the daemon started.
	StartedAt time.Time `json:"startedAt,omitempty"`
	// ListenAddr describes the endpoints the daemon serves.
	ListenAddr string `json:"listenAddr,omitempty"`
	// BootID names the daemon boot the answer came from. A client compares it
	// with the boot of its event cursor to learn whether the daemon restarted.
	BootID string `json:"bootId,omitempty"`
	// Managed tells that a desktop shell started the daemon and ends it when it
	// quits. One that the user started goes on without the shell.
	Managed bool `json:"managed,omitempty"`
}

// Healthy reports whether the daemon answered as healthy.
func (h HealthStatus) Healthy() bool {
	return h.OK || h.Status == "ok"
}

// ReadAck acknowledges read notifications. Every field is optional: an empty
// ack marks everything read.
type ReadAck struct {
	// IDs names the notification ids that were read.
	IDs []string `json:"ids,omitempty"`
	// Count is how many of the newest unread notifications were read, for a
	// client that knows no ids. It is ignored next to IDs.
	Count int64 `json:"count,omitempty"`
	// ProjectID restricts the ack to one project.
	ProjectID string `json:"projectId,omitempty"`
	// ChannelID restricts the ack to one channel.
	ChannelID string `json:"channelId,omitempty"`
	// Domain restricts the ack to one domain.
	Domain string `json:"domain,omitempty"`
}

// WorkFilter narrows a work list query. A zero filter lists every work item.
type WorkFilter struct {
	Offset    int      `json:"offset,omitempty"`
	ProjectID string   `json:"projectId,omitempty"`
	ParentID  string   `json:"parentId,omitempty"`
	Owner     string   `json:"owner,omitempty"`
	Statuses  []string `json:"statuses,omitempty"`
	Limit     int      `json:"limit,omitempty"`
}

// HoneyCombClient is the public client contract of honeycombd.
type HoneyCombClient interface {
	// Health reports the daemon health summary.
	Health(ctx context.Context) (HealthStatus, error)
	// Call sends one JSON-RPC request and returns the raw result payload.
	Call(ctx context.Context, method string, params any) (json.RawMessage, error)
	// ListEvents returns every event after afterSeq. When the daemon no longer
	// holds all of them, the first one is of protocol.EventLogTruncatedType and
	// whatever was built from the events has to be read again. The same goes for
	// Subscribe, where the notice can arrive after a reconnect.
	ListEvents(ctx context.Context, afterSeq int64) ([]Event, error)
	// Subscribe streams every event after afterSeq until ctx is cancelled or
	// the client is closed.
	Subscribe(ctx context.Context, afterSeq int64) (<-chan Event, error)
	// NotificationBadge returns the notification badge projection.
	NotificationBadge(ctx context.Context) (protocol.NotificationBadgeState, error)
	// MarkRead acknowledges read notifications.
	MarkRead(ctx context.Context, ack ReadAck) error
	// WorkList returns the work items matching the filter.
	WorkList(ctx context.Context, filter WorkFilter) ([]Work, error)
	// UsageSnapshot returns the usage projection of one session.
	UsageSnapshot(ctx context.Context, sessionID string) (protocol.UsageAndContextSnapshot, error)
	// PlanHexMap returns the hex map projection of one plan.
	PlanHexMap(ctx context.Context, planID string) (protocol.PlanHexMapSnapshot, error)
	// ActivePlanHexMap returns the hex map a project shows now, or the one of
	// the project that changed last when projectID is empty.
	ActivePlanHexMap(ctx context.Context, projectID string) (protocol.PlanHexMapSnapshot, error)
	// Close releases the underlying transport.
	Close() error
}

// rpcBase implements the typed helpers of HoneyCombClient on top of one call
// function, so every transport shares the same decoding and error mapping.
type rpcBase struct {
	call func(ctx context.Context, method string, params any) (json.RawMessage, error)
}

// Call sends one JSON-RPC request and returns the raw result payload.
func (b *rpcBase) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if b == nil || b.call == nil {
		return nil, fmt.Errorf("%w: transport is not configured", ErrInvalidConfig)
	}
	return b.call(ctx, method, params)
}

// decodeResult unmarshals one raw result payload.
func decodeResult(raw json.RawMessage, out any) error {
	if out == nil {
		return nil
	}
	if len(raw) == 0 || string(raw) == "null" {
		return fmt.Errorf("%w: empty result", ErrRPC)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: decode result: %v", ErrRPC, err)
	}
	return nil
}

// Health reports the daemon health summary.
func (b *rpcBase) Health(ctx context.Context) (HealthStatus, error) {
	raw, err := b.Call(ctx, MethodSystemHealth, nil)
	if err != nil {
		return HealthStatus{}, err
	}
	var status HealthStatus
	if err := decodeResult(raw, &status); err != nil {
		return HealthStatus{}, err
	}
	return status, nil
}

// NotificationBadge returns the notification badge projection.
func (b *rpcBase) NotificationBadge(ctx context.Context) (protocol.NotificationBadgeState, error) {
	raw, err := b.Call(ctx, MethodNotificationBadgeState, nil)
	if err != nil {
		return protocol.NotificationBadgeState{}, err
	}
	var state protocol.NotificationBadgeState
	if err := decodeResult(raw, &state); err != nil {
		return protocol.NotificationBadgeState{}, err
	}
	return state, nil
}

// MarkRead acknowledges read notifications.
func (b *rpcBase) MarkRead(ctx context.Context, ack ReadAck) error {
	_, err := b.Call(ctx, MethodNotificationsMarkRead, ack)
	return err
}

// WorkList returns the work items matching the filter.
func (b *rpcBase) WorkList(ctx context.Context, filter WorkFilter) ([]Work, error) {
	raw, err := b.Call(ctx, MethodWorkList, filter)
	if err != nil {
		return nil, err
	}
	var items []Work
	if err := decodeResult(raw, &items); err != nil {
		return nil, err
	}
	return items, nil
}

// UsageSnapshot returns the usage projection of one session.
func (b *rpcBase) UsageSnapshot(ctx context.Context, sessionID string) (protocol.UsageAndContextSnapshot, error) {
	if sessionID == "" {
		return protocol.UsageAndContextSnapshot{}, fmt.Errorf("%w: session id is required", ErrInvalidConfig)
	}
	raw, err := b.Call(ctx, MethodUsageSnapshot, map[string]string{"sessionId": sessionID})
	if err != nil {
		return protocol.UsageAndContextSnapshot{}, err
	}
	var snap protocol.UsageAndContextSnapshot
	if err := decodeResult(raw, &snap); err != nil {
		return protocol.UsageAndContextSnapshot{}, err
	}
	return snap, nil
}

// PlanHexMap returns the hex map projection of one plan.
func (b *rpcBase) PlanHexMap(ctx context.Context, planID string) (protocol.PlanHexMapSnapshot, error) {
	if planID == "" {
		return protocol.PlanHexMapSnapshot{}, fmt.Errorf("%w: plan id is required", ErrInvalidConfig)
	}
	raw, err := b.Call(ctx, MethodPlanHexMap, map[string]string{"planId": planID})
	if err != nil {
		return protocol.PlanHexMapSnapshot{}, err
	}
	var snap protocol.PlanHexMapSnapshot
	if err := decodeResult(raw, &snap); err != nil {
		return protocol.PlanHexMapSnapshot{}, err
	}
	return snap, nil
}

// ActivePlanHexMap returns the hex map a project shows now. An empty projectID
// asks for the map of the project that changed last, which is what a shell
// that has just connected reads before the first update arrives.
func (b *rpcBase) ActivePlanHexMap(ctx context.Context, projectID string) (protocol.PlanHexMapSnapshot, error) {
	params := map[string]string{}
	if id := strings.TrimSpace(projectID); id != "" {
		params["projectId"] = id
	}
	raw, err := b.Call(ctx, MethodActivePlanHexMap, params)
	if err != nil {
		return protocol.PlanHexMapSnapshot{}, err
	}
	var snap protocol.PlanHexMapSnapshot
	if err := decodeResult(raw, &snap); err != nil {
		return protocol.PlanHexMapSnapshot{}, err
	}
	return snap, nil
}
