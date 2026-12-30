package daemonlink

import (
	"context"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Control-plane methods of the machine-wide resource budget of a swarm and of
// the live resource telemetry of honeycombd.
//
// They extend the control plane without changing any earlier method, so a daemon
// that predates one answers method-not-found, which callers detect with
// IsMethodNotFound. The read group reports the budget the daemon applies and
// the throttling state of this machine; the write group changes the budget and
// stays on the trusted local transport alone.
//
// The wire shape of the three methods is frozen here so the daemon, the CLI and
// the desktop studio agree on it:
//
//   - resource.budget.get takes no parameter and answers a ResourceBudgetView.
//   - resource.budget.set takes the ResourceBudgetPolicy itself and answers the
//     view as the daemon stores it.
//   - resource.status takes no parameter and answers a ResourceStatus.
const (
	// MethodResourceBudgetGet returns the machine-wide resource budget honeycombd
	// enforces, with the bounds a settings screen renders it from.
	MethodResourceBudgetGet = "resource.budget.get"
	// MethodResourceBudgetSet replaces the machine-wide resource budget and
	// returns it as the daemon stores it. The parameter payload is the policy
	// itself.
	MethodResourceBudgetSet = "resource.budget.set"
	// MethodResourceStatus returns what honeycombd observes right now: the agent
	// processes and WorkBee sessions it runs, the pooled MCP servers it holds,
	// the heavy-exec gate it gates builds with and the memory it has left.
	MethodResourceStatus = "resource.status"
)

// Event the daemon appends when the resource budget changes, so a window
// rebuilds the view it caches instead of polling for it.
const (
	// EventResourceBudgetChanged reports that the machine-wide resource budget
	// changed.
	EventResourceBudgetChanged = "resource.budget.changed"
)

// IsResourceBudgetEvent reports whether an event type asks for a fresh view of
// the machine-wide resource budget, so a window reads that surface again
// instead of waiting for the next poll.
func IsResourceBudgetEvent(eventType string) bool {
	return eventType == EventResourceBudgetChanged
}

// ResourceBudgetView is the machine-wide resource budget as honeycombd enforces
// it, together with the bounds every field is validated against.
//
// Policy holds the budget in its normalized form, so a settings screen never has
// to resolve an unset field itself. Normalized fills the bounds from the
// protocol constants when a daemon answers with a bare policy.
type ResourceBudgetView struct {
	// Policy is the machine-wide resource budget in its normalized form.
	Policy protocol.ResourceBudgetPolicy `json:"policy"`
	// Limits are the bounds honeycombd enforces on the budget.
	Limits ResourceBudgetLimits `json:"limits"`
}

// ResourceBudgetLimits are the bounds honeycombd enforces on the resource
// budget. They mirror the constants of the protocol package, so a settings
// screen can show them without reaching into it.
type ResourceBudgetLimits struct {
	// MinSeconds is the smallest accepted value of every second-based budget in
	// this policy.
	MinSeconds int `json:"minSeconds"`
	// MaxSeconds is the largest accepted value of every second-based budget in
	// this policy.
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
	// EmbeddedWorkBeeEnabled reports whether WorkBee runs inside the host process
	// instead of as a child process per worker.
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

// DefaultResourceStatus is what a daemon that predates the resource telemetry
// reports: the default budget and none of the observed counters.
func DefaultResourceStatus() ResourceStatus {
	return ResourceStatus{Policy: protocol.DefaultResourceBudgetPolicy()}
}

// Normalized returns a copy of the status with the budget in its normalized
// form, so a caller never resolves an unset field itself. The observed counters
// are left exactly as the daemon reported them.
func (s ResourceStatus) Normalized() ResourceStatus {
	s.Policy = s.Policy.Normalize()
	return s
}

// ResourceBudgetReport is the machine-wide resource budget a daemon answered
// with, and whether the daemon serves the resource control plane at all. A
// honeycombd that predates it answers method-not-found, which ResourceBudget
// reports as the default policy with Supported false, so a settings screen shows
// the budget the protocol applies instead of a failure.
type ResourceBudgetReport struct {
	// View is the budget as the daemon stores it, or the default policy when the
	// daemon does not serve the budget yet.
	View ResourceBudgetView
	// Supported reports whether this daemon serves resource.budget.get.
	Supported bool
}

// ResourceTelemetryReport is what a daemon observes of this machine right now,
// and whether the daemon serves the live telemetry at all. A honeycombd that
// predates it answers method-not-found, which ResourceTelemetry reports as the
// default status with Supported false.
type ResourceTelemetryReport struct {
	// Status is what the daemon observes, or the default status when the daemon
	// does not report the telemetry yet.
	Status ResourceStatus
	// Supported reports whether this daemon serves resource.status.
	Supported bool
}

// ResourceBudgetGet returns the machine-wide resource budget the daemon enforces,
// with the bounds every field is validated against. The answer is normalized, so
// an unset field and a missing bound already carry their default. A honeycombd
// that predates resource.budget.get answers method-not-found.
func (l *Link) ResourceBudgetGet(ctx context.Context) (ResourceBudgetView, error) {
	var out ResourceBudgetView
	if err := l.Call(ctx, MethodResourceBudgetGet, nil, &out); err != nil {
		return ResourceBudgetView{}, err
	}
	return out.Normalized(), nil
}

// ResourceBudgetSet replaces the machine-wide resource budget and returns it as
// the daemon stores it. The budget is validated against the protocol rules
// first, so a value the daemon would refuse never reaches it.
func (l *Link) ResourceBudgetSet(ctx context.Context, policy protocol.ResourceBudgetPolicy) (ResourceBudgetView, error) {
	if err := policy.Validate(); err != nil {
		return ResourceBudgetView{}, fmt.Errorf("daemonlink: resource budget: %w", err)
	}
	var out ResourceBudgetView
	if err := l.Call(ctx, MethodResourceBudgetSet, policy.Normalize(), &out); err != nil {
		return ResourceBudgetView{}, err
	}
	return out.Normalized(), nil
}

// ResourceStatus returns what the daemon observes of this machine right now,
// together with the resource budget it throttles under. The budget is normalized;
// the observed counters are reported exactly as the daemon gave them. A honeycombd
// that predates resource.status answers method-not-found.
func (l *Link) ResourceStatus(ctx context.Context) (ResourceStatus, error) {
	var out ResourceStatus
	if err := l.Call(ctx, MethodResourceStatus, nil, &out); err != nil {
		return ResourceStatus{}, err
	}
	return out.Normalized(), nil
}

// ResourceBudget reads the machine-wide resource budget for a settings screen. A
// daemon that predates resource.budget.get answers method-not-found, which this
// reports as the default policy of the protocol with Supported false and no
// error, so an older honeycombd degrades to the defaults instead of failing the
// window.
func (l *Link) ResourceBudget(ctx context.Context) (ResourceBudgetReport, error) {
	view, err := l.ResourceBudgetGet(ctx)
	switch {
	case IsMethodNotFound(err):
		return ResourceBudgetReport{View: DefaultResourceBudgetView(), Supported: false}, nil
	case err != nil:
		return ResourceBudgetReport{}, err
	default:
		return ResourceBudgetReport{View: view, Supported: true}, nil
	}
}

// ResourceTelemetry reads what the daemon observes of this machine right now. A
// daemon that predates resource.status answers method-not-found, which this
// reports as the default status with Supported false and no error, so an older
// honeycombd degrades to the defaults instead of failing the window.
func (l *Link) ResourceTelemetry(ctx context.Context) (ResourceTelemetryReport, error) {
	status, err := l.ResourceStatus(ctx)
	switch {
	case IsMethodNotFound(err):
		return ResourceTelemetryReport{Status: DefaultResourceStatus(), Supported: false}, nil
	case err != nil:
		return ResourceTelemetryReport{}, err
	default:
		return ResourceTelemetryReport{Status: status, Supported: true}, nil
	}
}
