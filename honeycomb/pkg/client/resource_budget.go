package client

import (
	"context"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Control-plane methods for the machine-wide resource budget of a swarm and for
// the live resource telemetry of honeycombd.
//
// The methods extend the control plane without changing any earlier method, so
// a daemon that predates one answers method-not-found. The read group reports
// the budget the daemon applies and the throttling state of this machine; the
// write group changes the budget and stays on the trusted local transport
// alone. Nothing in the write group is named by PairedDeviceMethods: a paired
// device reads the budget and the telemetry of the computer it paired with and
// never raises or lowers the ceiling of that computer.
//
// Wire shape of the three methods, frozen here so the daemon, the CLI and the
// desktop studio agree on it:
//
//   - resource.budget.get takes no parameter and answers a ResourceBudgetView.
//   - resource.budget.set takes the ResourceBudgetPolicy itself and answers the
//     view as the daemon stores it.
//   - resource.status takes no parameter and answers a ResourceStatus.
const (
	// MethodResourceBudgetGet returns the machine-wide resource budget honeycombd
	// enforces, with the bounds a settings screen or a CLI renders it from.
	MethodResourceBudgetGet = "resource.budget.get"
	// MethodResourceBudgetSet replaces the machine-wide resource budget and
	// returns it as the daemon stores it. The parameter payload is the policy
	// itself.
	MethodResourceBudgetSet = "resource.budget.set"
	// MethodResourceStatus returns what honeycombd observes right now: the
	// agents and WorkBee sessions it runs, the pooled MCP servers it holds, the
	// heavy-exec gate it gates builds with, the memory it has left and the
	// worktrees it has reclaimed.
	MethodResourceStatus = "resource.status"
)

// Event the daemon appends when the resource budget changes, so a client
// rebuilds the view it caches instead of polling for it.
const (
	// EventResourceBudgetChanged reports that the machine-wide resource budget
	// changed.
	EventResourceBudgetChanged = "resource.budget.changed"
)

// ResourceBudgetView is the machine-wide resource budget as honeycombd
// enforces it, together with the bounds every field is validated against.
//
// Policy holds the budget in its normalized form, so a screen never has to
// resolve an unset field itself. Normalized fills the bounds from the protocol
// constants when a daemon answers with a bare policy.
type ResourceBudgetView struct {
	// Policy is the resource budget in its normalized form.
	Policy protocol.ResourceBudgetPolicy `json:"policy"`
	// Limits are the bounds honeycombd enforces on the budget.
	Limits ResourceBudgetLimits `json:"limits"`
	// Version counts the accepted writes of the budget in this data directory.
	// A caller sends it back with its change, so a field another writer changed
	// in between is refused instead of silently overwritten.
	Version int64 `json:"version,omitempty"`
}

// ResourceBudgetLimits are the bounds honeycombd enforces on the resource
// budget. They mirror the constants of the protocol package, so a settings
// screen or a CLI can show them without reaching into it.
type ResourceBudgetLimits struct {
	// MinSeconds is the smallest accepted value of every second-based budget,
	// which is the MCP idle timeout, the three agent idle timeouts and the clean
	// worktree time to live.
	MinSeconds int `json:"minSeconds"`
	// MaxSeconds is the largest accepted value of every second-based budget.
	MaxSeconds int `json:"maxSeconds"`
	// MinToolResultBytes is the smallest accepted tool result budget, in bytes.
	MinToolResultBytes int `json:"minToolResultBytes"`
	// MaxToolResultBytes is the largest accepted tool result budget, in bytes.
	MaxToolResultBytes int `json:"maxToolResultBytes"`
	// MinGlobalHeavyExecSlots is the smallest accepted count of heavy commands
	// that may run at the same time across the whole machine.
	MinGlobalHeavyExecSlots int `json:"minGlobalHeavyExecSlots"`
	// MaxGlobalHeavyExecSlots is the largest accepted count of heavy commands
	// that may run at the same time across the whole machine.
	MaxGlobalHeavyExecSlots int `json:"maxGlobalHeavyExecSlots"`
	// MinToolchainJobsPerAgent is the smallest accepted count of parallel
	// compiler jobs one agent may start.
	MinToolchainJobsPerAgent int `json:"minToolchainJobsPerAgent"`
	// MaxToolchainJobsPerAgent is the largest accepted count of parallel
	// compiler jobs one agent may start.
	MaxToolchainJobsPerAgent int `json:"maxToolchainJobsPerAgent"`
	// MinFreeMemoryRatio is the lowest accepted free memory ratio below which
	// heavy work is deferred.
	MinFreeMemoryRatio float64 `json:"minFreeMemoryRatio"`
	// MaxFreeMemoryRatio is the highest accepted free memory ratio below which
	// heavy work is deferred.
	MaxFreeMemoryRatio float64 `json:"maxFreeMemoryRatio"`
}

// DefaultResourceBudgetLimits returns the bounds of the protocol package.
func DefaultResourceBudgetLimits() ResourceBudgetLimits {
	return ResourceBudgetLimits{
		MinSeconds:               protocol.MinResourceSeconds,
		MaxSeconds:               protocol.MaxResourceSeconds,
		MinToolResultBytes:       protocol.MinToolResultBytes,
		MaxToolResultBytes:       protocol.MaxToolResultBytesCeiling,
		MinGlobalHeavyExecSlots:  protocol.MinGlobalHeavyExecSlots,
		MaxGlobalHeavyExecSlots:  protocol.MaxGlobalHeavyExecSlots,
		MinToolchainJobsPerAgent: protocol.MinToolchainJobsPerAgent,
		MaxToolchainJobsPerAgent: protocol.MaxToolchainJobsPerAgent,
		MinFreeMemoryRatio:       protocol.MinFreeMemoryRatio,
		MaxFreeMemoryRatio:       protocol.MaxFreeMemoryRatio,
	}
}

// DefaultResourceBudgetView returns the view of a daemon that holds no resource
// budget yet: the default policy and the protocol bounds.
func DefaultResourceBudgetView() ResourceBudgetView {
	return ResourceBudgetView{
		Policy: protocol.DefaultResourceBudgetPolicy(),
		Limits: DefaultResourceBudgetLimits(),
	}
}

// Normalized returns a copy of the view with the policy in its normalized form
// and every bound the daemon left unset filled from the protocol constants. A
// daemon that predates a bound still yields a complete view.
func (v ResourceBudgetView) Normalized() ResourceBudgetView {
	v.Policy = v.Policy.Normalize()
	defaults := DefaultResourceBudgetLimits()
	if v.Limits.MinSeconds <= 0 {
		v.Limits.MinSeconds = defaults.MinSeconds
	}
	if v.Limits.MaxSeconds <= 0 {
		v.Limits.MaxSeconds = defaults.MaxSeconds
	}
	if v.Limits.MinToolResultBytes <= 0 {
		v.Limits.MinToolResultBytes = defaults.MinToolResultBytes
	}
	if v.Limits.MaxToolResultBytes <= 0 {
		v.Limits.MaxToolResultBytes = defaults.MaxToolResultBytes
	}
	if v.Limits.MinGlobalHeavyExecSlots <= 0 {
		v.Limits.MinGlobalHeavyExecSlots = defaults.MinGlobalHeavyExecSlots
	}
	if v.Limits.MaxGlobalHeavyExecSlots <= 0 {
		v.Limits.MaxGlobalHeavyExecSlots = defaults.MaxGlobalHeavyExecSlots
	}
	if v.Limits.MinToolchainJobsPerAgent <= 0 {
		v.Limits.MinToolchainJobsPerAgent = defaults.MinToolchainJobsPerAgent
	}
	if v.Limits.MaxToolchainJobsPerAgent <= 0 {
		v.Limits.MaxToolchainJobsPerAgent = defaults.MaxToolchainJobsPerAgent
	}
	if v.Limits.MinFreeMemoryRatio <= 0 {
		v.Limits.MinFreeMemoryRatio = defaults.MinFreeMemoryRatio
	}
	if v.Limits.MaxFreeMemoryRatio <= 0 {
		v.Limits.MaxFreeMemoryRatio = defaults.MaxFreeMemoryRatio
	}
	return v
}

// ResourceStatus is what honeycombd observes of this machine right now,
// together with the resource budget it throttles under.
//
// The counters are observations and never defaulted: a zero count means the
// daemon reported none, not that the field was missing. Policy is the one
// configured field and Normalized fills it from the protocol defaults, so a
// daemon that answers a bare status still carries the budget it applies.
type ResourceStatus struct {
	// Policy is the resource budget the daemon applies, in its normalized form.
	Policy protocol.ResourceBudgetPolicy `json:"policy"`
	// LiveAgentProcesses is how many agent processes the daemon runs right now.
	LiveAgentProcesses int `json:"liveAgentProcesses"`
	// EmbeddedWorkBeeSessions is how many WorkBee sessions run inside the host
	// process.
	EmbeddedWorkBeeSessions int `json:"embeddedWorkBeeSessions"`
	// EmbeddedWorkBeeEnabled reports whether WorkBee runs inside the host
	// process instead of as a child process per worker.
	EmbeddedWorkBeeEnabled bool `json:"embeddedWorkBeeEnabled"`
	// VirtualMCPHTTPAddr is the address of the shared HTTP virtual MCP server the
	// upstream servers sit behind, empty when it is not serving.
	VirtualMCPHTTPAddr string `json:"virtualMcpHttpAddr"`
	// PooledMCPServers is how many upstream MCP servers the broker holds.
	PooledMCPServers int `json:"pooledMcpServers"`
	// HealthyMCPServers is how many of those upstream MCP servers answer right
	// now.
	HealthyMCPServers int `json:"healthyMcpServers"`
	// ExecGateCapacity is how many heavy commands the gate lets run at once.
	ExecGateCapacity int `json:"execGateCapacity"`
	// ExecGateInUse is how many of those slots are held right now.
	ExecGateInUse int `json:"execGateInUse"`
	// ExecGateQueued is how many heavy commands wait for a slot.
	ExecGateQueued int `json:"execGateQueued"`
	// FreeMemoryBytes is the memory this machine has free right now, in bytes.
	FreeMemoryBytes uint64 `json:"freeMemoryBytes"`
	// MemoryLowWatermark reports whether the free memory sits below the ratio the
	// policy defers heavy work under.
	MemoryLowWatermark bool `json:"memoryLowWatermark"`
	// ReapedWorktrees is how many clean subagent worktrees the daemon has
	// reclaimed since it booted.
	ReapedWorktrees int64 `json:"reapedWorktrees"`
}

// Normalized returns a copy of the status with the budget in its normalized
// form, so a caller never resolves an unset field itself. The observed counters
// are left exactly as the daemon reported them.
func (s ResourceStatus) Normalized() ResourceStatus {
	s.Policy = s.Policy.Normalize()
	return s
}

// ResourceBudget returns the machine-wide resource budget the daemon enforces,
// with the bounds every field is validated against. The answer is normalized,
// so an unset field and a missing bound already carry their default.
func (b *rpcBase) ResourceBudgetGet(ctx context.Context) (ResourceBudgetView, error) {
	var out ResourceBudgetView
	if err := b.callInto(ctx, MethodResourceBudgetGet, nil, &out); err != nil {
		return ResourceBudgetView{}, err
	}
	return out.Normalized(), nil
}

// ResourceBudgetSet replaces the machine-wide resource budget and returns it as
// the daemon stores it. The budget is validated against the protocol rules
// first, so a value the daemon would refuse never reaches it.
func (b *rpcBase) ResourceBudgetSet(ctx context.Context, policy protocol.ResourceBudgetPolicy) (ResourceBudgetView, error) {
	return b.resourceBudgetSet(ctx, policy, nil)
}

// ResourceBudgetSetAt replaces the machine-wide resource budget, but only while
// the daemon still holds the version the caller read. A change somebody else
// made since then is refused, so two writers that each changed one field of one
// budget do not lose each other's change; the caller reads the budget again,
// repeats its change and sends the new version.
func (b *rpcBase) ResourceBudgetSetAt(ctx context.Context, policy protocol.ResourceBudgetPolicy, expectedVersion int64) (ResourceBudgetView, error) {
	return b.resourceBudgetSet(ctx, policy, &expectedVersion)
}

// resourceBudgetSet sends the budget and, when the caller read a version, the
// version it expects the daemon to hold.
func (b *rpcBase) resourceBudgetSet(ctx context.Context, policy protocol.ResourceBudgetPolicy, expectedVersion *int64) (ResourceBudgetView, error) {
	if err := policy.Validate(); err != nil {
		return ResourceBudgetView{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	params := resourceBudgetSetParams{ResourceBudgetPolicy: policy.Normalize(), ExpectedVersion: expectedVersion}
	var out ResourceBudgetView
	if err := b.callInto(ctx, MethodResourceBudgetSet, params, &out); err != nil {
		return ResourceBudgetView{}, err
	}
	return out.Normalized(), nil
}

// resourceBudgetSetParams is the parameter of resource.budget.set: the budget
// itself, plus the version a caller read when it wants its write to fail instead
// of overwriting a change it never saw.
type resourceBudgetSetParams struct {
	protocol.ResourceBudgetPolicy
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

// ResourceStatus returns what the daemon observes of this machine right now,
// together with the resource budget it throttles under. The budget is
// normalized; the observed counters are reported exactly as the daemon gave
// them.
func (b *rpcBase) ResourceStatus(ctx context.Context) (ResourceStatus, error) {
	var out ResourceStatus
	if err := b.callInto(ctx, MethodResourceStatus, nil, &out); err != nil {
		return ResourceStatus{}, err
	}
	return out.Normalized(), nil
}
