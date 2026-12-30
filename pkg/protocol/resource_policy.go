package protocol

import (
	"fmt"
	"math"
)

// Resource budget defaults and bounds. HoneyComb throttles every agent so a
// swarm running on one machine cannot exhaust its memory, CPU or disk.
const (
	// DefaultUpstreamMCPIdleSeconds is how long an upstream MCP connection may
	// sit idle before it is put to sleep (5 minutes).
	DefaultUpstreamMCPIdleSeconds = 300
	// DefaultMaxToolResultBytes is the largest tool result a broker forwards to
	// an agent before truncating it (32 KiB).
	DefaultMaxToolResultBytes = 32768
	// MaxToolResultBytesCeiling is the largest accepted tool result budget
	// (1 MiB).
	MaxToolResultBytesCeiling = 1024 * 1024
	// MinToolResultBytes is the smallest accepted tool result budget.
	MinToolResultBytes = 1
	// DefaultLeadIdleSeconds is the idle timeout of a lead agent (10 minutes).
	DefaultLeadIdleSeconds = 600
	// DefaultSubagentIdleSeconds is the idle timeout of a subagent (30 seconds).
	DefaultSubagentIdleSeconds = 30
	// DefaultEphemeralIdleSeconds is the idle timeout of an ephemeral agent
	// (10 seconds).
	DefaultEphemeralIdleSeconds = 10
	// DefaultGlobalHeavyExecSlots is how many heavy build or test commands may
	// run at the same time across the whole machine.
	DefaultGlobalHeavyExecSlots = 4
	// MinGlobalHeavyExecSlots is the smallest accepted heavy exec slot count.
	MinGlobalHeavyExecSlots = 1
	// MaxGlobalHeavyExecSlots is the largest accepted heavy exec slot count.
	MaxGlobalHeavyExecSlots = 32
	// DefaultToolchainJobsPerAgent is how many parallel compiler jobs one agent
	// may start.
	DefaultToolchainJobsPerAgent = 2
	// MinToolchainJobsPerAgent is the smallest accepted per-agent job count.
	MinToolchainJobsPerAgent = 1
	// MaxToolchainJobsPerAgent is the largest accepted per-agent job count.
	MaxToolchainJobsPerAgent = 16
	// DefaultMinFreeMemoryRatio is the free memory ratio below which heavy work
	// is deferred (15%).
	DefaultMinFreeMemoryRatio = 0.15
	// MinFreeMemoryRatio is the smallest accepted free memory ratio (5%).
	MinFreeMemoryRatio = 0.05
	// MaxFreeMemoryRatio is the largest accepted free memory ratio (50%).
	MaxFreeMemoryRatio = 0.50
	// DefaultCleanWorktreeTTLSeconds is how long a clean subagent worktree is
	// kept before it is reclaimed (2 minutes).
	DefaultCleanWorktreeTTLSeconds = 120
	// MinResourceSeconds is the smallest accepted value of every second-based
	// budget in this policy.
	MinResourceSeconds = 1
	// MaxResourceSeconds is the largest accepted value of every second-based
	// budget in this policy (24 hours).
	MaxResourceSeconds = 24 * 60 * 60
	// DefaultShareToolchainCache lets agents share one build and package cache
	// instead of each downloading and compiling their own.
	DefaultShareToolchainCache = true
	// DefaultPreferHTTPVirtualMCP keeps upstream MCP servers behind one shared
	// HTTP virtual server instead of one process per agent.
	DefaultPreferHTTPVirtualMCP = true
	// DefaultInProcessWorkBee runs WorkBee inside the host process instead of
	// spawning a child process per worker.
	DefaultInProcessWorkBee = true
)

// ResourceBudgetPolicy is the machine-wide resource budget of a swarm: how long
// idle agents and MCP connections may live, how much tool output a broker
// forwards, how many heavy commands may run at once, and which shared-cache
// optimizations are on.
//
// Every numeric field treats zero as "use the default", so a value decoded from
// JSON keeps the defaults for the keys it omitted. Negative and out-of-range
// values are left for Validate to report instead of being silently repaired.
//
// ShareToolchainCache, PreferHTTPVirtualMCP and InProcessWorkBee are optional
// booleans so a value decoded from JSON can still be told apart from an
// explicit false: a nil pointer means "unset", which resolves to true.
// DefaultResourceBudgetPolicy and Normalize fill the default, and the
// ShareToolchainCacheEnabled, PreferHTTPVirtualMCPEnabled and
// InProcessWorkBeeEnabled readers resolve it without a nil check.
type ResourceBudgetPolicy struct {
	// UpstreamMCPIdleSeconds is how long an upstream MCP connection may sit idle
	// before it sleeps.
	UpstreamMCPIdleSeconds int `json:"upstreamMcpIdleSeconds"`
	// MaxToolResultBytes is the largest tool result the broker forwards before
	// truncating it.
	MaxToolResultBytes int `json:"maxToolResultBytes"`
	// LeadIdleSeconds is the idle timeout of a lead agent.
	LeadIdleSeconds int `json:"leadIdleSeconds"`
	// SubagentIdleSeconds is the idle timeout of a subagent.
	SubagentIdleSeconds int `json:"subagentIdleSeconds"`
	// EphemeralIdleSeconds is the idle timeout of an ephemeral agent.
	EphemeralIdleSeconds int `json:"ephemeralIdleSeconds"`
	// GlobalHeavyExecSlots is how many heavy build or test commands may run at
	// the same time across the whole machine.
	GlobalHeavyExecSlots int `json:"globalHeavyExecSlots"`
	// ToolchainJobsPerAgent is how many parallel compiler jobs one agent may
	// start.
	ToolchainJobsPerAgent int `json:"toolchainJobsPerAgent"`
	// MinFreeMemoryRatio is the free memory ratio below which heavy work is
	// deferred, between 0.05 and 0.50.
	MinFreeMemoryRatio float64 `json:"minFreeMemoryRatio"`
	// CleanWorktreeTTLSeconds is how long a clean subagent worktree is kept
	// before it is reclaimed.
	CleanWorktreeTTLSeconds int `json:"cleanWorktreeTtlSeconds"`
	// ShareToolchainCache shares one build and package cache between agents. Nil
	// means DefaultShareToolchainCache.
	ShareToolchainCache *bool `json:"shareToolchainCache,omitempty"`
	// PreferHTTPVirtualMCP keeps upstream MCP servers behind one shared HTTP
	// virtual server. Nil means DefaultPreferHTTPVirtualMCP.
	PreferHTTPVirtualMCP *bool `json:"preferHttpVirtualMcp,omitempty"`
	// InProcessWorkBee runs WorkBee inside the host process instead of spawning a
	// child process per worker. Nil means DefaultInProcessWorkBee.
	InProcessWorkBee *bool `json:"inProcessWorkBee,omitempty"`
}

// DefaultResourceBudgetPolicy returns the budget used when nothing is
// configured: every numeric budget at its default and all three shared-resource
// optimizations switched on.
func DefaultResourceBudgetPolicy() ResourceBudgetPolicy {
	return ResourceBudgetPolicy{
		UpstreamMCPIdleSeconds:  DefaultUpstreamMCPIdleSeconds,
		MaxToolResultBytes:      DefaultMaxToolResultBytes,
		LeadIdleSeconds:         DefaultLeadIdleSeconds,
		SubagentIdleSeconds:     DefaultSubagentIdleSeconds,
		EphemeralIdleSeconds:    DefaultEphemeralIdleSeconds,
		GlobalHeavyExecSlots:    DefaultGlobalHeavyExecSlots,
		ToolchainJobsPerAgent:   DefaultToolchainJobsPerAgent,
		MinFreeMemoryRatio:      DefaultMinFreeMemoryRatio,
		CleanWorktreeTTLSeconds: DefaultCleanWorktreeTTLSeconds,
		ShareToolchainCache:     boolPointer(DefaultShareToolchainCache),
		PreferHTTPVirtualMCP:    boolPointer(DefaultPreferHTTPVirtualMCP),
		InProcessWorkBee:        boolPointer(DefaultInProcessWorkBee),
	}
}

// ShareToolchainCacheEnabled reports whether agents share one toolchain cache.
// An unset flag means on.
func (p ResourceBudgetPolicy) ShareToolchainCacheEnabled() bool {
	if p.ShareToolchainCache == nil {
		return DefaultShareToolchainCache
	}
	return *p.ShareToolchainCache
}

// PreferHTTPVirtualMCPEnabled reports whether upstream MCP servers run behind
// one shared HTTP virtual server. An unset flag means on.
func (p ResourceBudgetPolicy) PreferHTTPVirtualMCPEnabled() bool {
	if p.PreferHTTPVirtualMCP == nil {
		return DefaultPreferHTTPVirtualMCP
	}
	return *p.PreferHTTPVirtualMCP
}

// InProcessWorkBeeEnabled reports whether WorkBee runs inside the host process.
// An unset flag means on.
func (p ResourceBudgetPolicy) InProcessWorkBeeEnabled() bool {
	if p.InProcessWorkBee == nil {
		return DefaultInProcessWorkBee
	}
	return *p.InProcessWorkBee
}

// Normalize returns a copy of p with every unset budget replaced by its default:
// zero numbers become their defaults and unset flags become explicit values.
// Negative and out-of-range numbers are left untouched for Validate to report.
func (p ResourceBudgetPolicy) Normalize() ResourceBudgetPolicy {
	if p.UpstreamMCPIdleSeconds == 0 {
		p.UpstreamMCPIdleSeconds = DefaultUpstreamMCPIdleSeconds
	}
	if p.MaxToolResultBytes == 0 {
		p.MaxToolResultBytes = DefaultMaxToolResultBytes
	}
	if p.LeadIdleSeconds == 0 {
		p.LeadIdleSeconds = DefaultLeadIdleSeconds
	}
	if p.SubagentIdleSeconds == 0 {
		p.SubagentIdleSeconds = DefaultSubagentIdleSeconds
	}
	if p.EphemeralIdleSeconds == 0 {
		p.EphemeralIdleSeconds = DefaultEphemeralIdleSeconds
	}
	if p.GlobalHeavyExecSlots == 0 {
		p.GlobalHeavyExecSlots = DefaultGlobalHeavyExecSlots
	}
	if p.ToolchainJobsPerAgent == 0 {
		p.ToolchainJobsPerAgent = DefaultToolchainJobsPerAgent
	}
	if p.MinFreeMemoryRatio == 0 {
		p.MinFreeMemoryRatio = DefaultMinFreeMemoryRatio
	}
	if p.CleanWorktreeTTLSeconds == 0 {
		p.CleanWorktreeTTLSeconds = DefaultCleanWorktreeTTLSeconds
	}
	p.ShareToolchainCache = boolPointer(p.ShareToolchainCacheEnabled())
	p.PreferHTTPVirtualMCP = boolPointer(p.PreferHTTPVirtualMCPEnabled())
	p.InProcessWorkBee = boolPointer(p.InProcessWorkBeeEnabled())
	return p
}

// Validate returns a *ValidationError describing every invalid resource budget.
// The policy is validated in its normalized form, so an unset budget is accepted
// as its default. Negative budgets, budgets above their ceiling and a free
// memory ratio outside 0.05..0.50 are rejected.
func (p ResourceBudgetPolicy) Validate() error {
	var v ValidationError
	n := p.Normalize()

	checkResourceSeconds(&v, "upstreamMcpIdleSeconds", n.UpstreamMCPIdleSeconds)
	checkResourceSeconds(&v, "leadIdleSeconds", n.LeadIdleSeconds)
	checkResourceSeconds(&v, "subagentIdleSeconds", n.SubagentIdleSeconds)
	checkResourceSeconds(&v, "ephemeralIdleSeconds", n.EphemeralIdleSeconds)
	checkResourceSeconds(&v, "cleanWorktreeTtlSeconds", n.CleanWorktreeTTLSeconds)

	checkBoundedInt(&v, "maxToolResultBytes", n.MaxToolResultBytes,
		MinToolResultBytes, MaxToolResultBytesCeiling)
	checkBoundedInt(&v, "globalHeavyExecSlots", n.GlobalHeavyExecSlots,
		MinGlobalHeavyExecSlots, MaxGlobalHeavyExecSlots)
	checkBoundedInt(&v, "toolchainJobsPerAgent", n.ToolchainJobsPerAgent,
		MinToolchainJobsPerAgent, MaxToolchainJobsPerAgent)

	switch {
	case math.IsNaN(n.MinFreeMemoryRatio) || math.IsInf(n.MinFreeMemoryRatio, 0):
		v.add("minFreeMemoryRatio", "must be a finite number")
	case n.MinFreeMemoryRatio < MinFreeMemoryRatio:
		v.add("minFreeMemoryRatio", fmt.Sprintf("must be at least %g (got %g)",
			float64(MinFreeMemoryRatio), n.MinFreeMemoryRatio))
	case n.MinFreeMemoryRatio > MaxFreeMemoryRatio:
		v.add("minFreeMemoryRatio", fmt.Sprintf("must be at most %g (got %g)",
			float64(MaxFreeMemoryRatio), n.MinFreeMemoryRatio))
	}
	return v.err()
}

// checkResourceSeconds records a violation when a second-based budget is outside
// MinResourceSeconds..MaxResourceSeconds.
func checkResourceSeconds(v *ValidationError, field string, value int) {
	checkBoundedInt(v, field, value, MinResourceSeconds, MaxResourceSeconds)
}

// checkBoundedInt records a violation when value is outside min..max.
func checkBoundedInt(v *ValidationError, field string, value, min, max int) {
	switch {
	case value < min:
		v.add(field, fmt.Sprintf("must be at least %d (got %d)", min, value))
	case value > max:
		v.add(field, fmt.Sprintf("must be at most %d (got %d)", max, value))
	}
}
