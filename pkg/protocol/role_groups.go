package protocol

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Role group RPC method names shared by the daemon, the desktop client and the
// mobile client. This file fixes the names and the shapes they carry; the daemon
// serves them from its capability surface.
const (
	// RoleGroupMethodList returns the stored role groups.
	RoleGroupMethodList = "role.list"
	// RoleGroupMethodUpsert writes one role group, replacing the group of the
	// same name.
	RoleGroupMethodUpsert = "role.upsert"
	// RoleGroupMethodRemove drops one role group by name.
	RoleGroupMethodRemove = "role.remove"
	// CapabilityMethodExplain reports how one capability of one role was
	// decided, and which layer of the policy decided it.
	CapabilityMethodExplain = "capability.explain"
)

// CapDecision is the three-state answer a capability policy gives. A policy is
// allowed to narrow a decision and never to widen it, so the three states are
// ordered: allow is the widest, deny the narrowest, and ask sits between them.
type CapDecision string

const (
	// CapDecisionAllow lets the capability run without asking anyone.
	CapDecisionAllow CapDecision = "allow"
	// CapDecisionAsk requires a person to confirm the call first.
	CapDecisionAsk CapDecision = "ask"
	// CapDecisionDeny refuses the capability outright.
	CapDecisionDeny CapDecision = "deny"
)

var capDecisions = newEnumSet("decision", CapDecisionAllow, CapDecisionAsk, CapDecisionDeny)

// CapDecisionValues returns every defined capability decision.
func CapDecisionValues() []CapDecision { return capDecisions.Values() }

// IsValid reports whether d is a defined capability decision.
func (d CapDecision) IsValid() bool { return capDecisions.IsValid(d) }

// Validate returns a *ValidationError when d is not a defined capability
// decision.
func (d CapDecision) Validate() error { return capDecisions.Validate(d) }

// Rank orders the decisions from the most permissive to the most restrictive:
// allow ranks above ask and ask above deny. A decision that is not set ranks as
// deny, because a policy that says nothing about a capability grants nothing.
func (d CapDecision) Rank() int {
	switch d {
	case CapDecisionAllow:
		return 3
	case CapDecisionAsk:
		return 2
	default:
		return 1
	}
}

// Cap returns the stricter of d and ceiling. A ceiling narrows what a role may
// do and can never widen a decision above itself, so an ask under a deny ceiling
// is a deny while a deny under an allow ceiling stays a deny. An unset decision
// or an unset ceiling reads as deny, so a half-filled policy fails closed.
func (d CapDecision) Cap(ceiling CapDecision) CapDecision {
	stricter := d
	if ceiling.Rank() < d.Rank() {
		stricter = ceiling
	}
	if !stricter.IsValid() {
		return CapDecisionDeny
	}
	return stricter
}

// RoleCeiling bounds what every role of a group may do: the highest decision any
// capability can reach, and the highest tier an agent of the group may run at.
type RoleCeiling struct {
	// Capabilities maps one capability name to the decision it is capped at.
	Capabilities map[string]CapDecision `json:"capabilities,omitempty"`
	// MaxTier is the highest agent tier the group may dispatch. Empty leaves the
	// ceiling silent about tiers.
	MaxTier AgentTier `json:"maxTier,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field.
func (c RoleCeiling) Validate() error {
	var v ValidationError
	for _, capability := range sortedCapabilityKeys(c.Capabilities) {
		field := fmt.Sprintf("capabilities[%q]", capability)
		requireToken(&v, field, capability)
		capDecisions.collect(&v, field, c.Capabilities[capability])
	}
	if c.MaxTier != "" {
		agentTiers.collect(&v, "maxTier", c.MaxTier)
	}
	return v.err()
}

// RoleGroupSpec is one named group of run roles together with the ceiling they
// share. A group is what a dispatch names instead of listing roles one by one.
type RoleGroupSpec struct {
	// Name identifies the group. It must not be empty and must not carry
	// whitespace, because it is used as a policy subject.
	Name string `json:"name"`
	// Description is the human readable summary of the group.
	Description string `json:"description,omitempty"`
	// Roles are the run roles the group covers. Each role appears at most once.
	Roles []string `json:"roles,omitempty"`
	// Ceiling bounds what the members of the group may do.
	Ceiling RoleCeiling `json:"ceiling"`
	// UpdatedAt is when the group was last written.
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field.
func (s RoleGroupSpec) Validate() error {
	var v ValidationError
	requireToken(&v, "name", s.Name)
	seen := make(map[string]bool, len(s.Roles))
	for i, role := range s.Roles {
		field := fmt.Sprintf("roles[%d]", i)
		if !IsValidRunRole(role) {
			runRoles.collect(&v, field, role)
			continue
		}
		if seen[role] {
			v.add(field, fmt.Sprintf("must not repeat the role %q", role))
			continue
		}
		seen[role] = true
	}
	v.absorb("ceiling", s.Ceiling.Validate())
	return v.err()
}

// DispatchRoleDefaults is the role, role group and tier a dispatch falls back to
// when the caller names none of them.
type DispatchRoleDefaults struct {
	// Role is the run role a dispatch starts as.
	Role string `json:"role"`
	// RoleGroup is the group the dispatch runs under. Empty means the built-in
	// defaults apply.
	RoleGroup string `json:"roleGroup,omitempty"`
	// Tier is the agent tier the dispatch runs at.
	Tier AgentTier `json:"tier"`
}

// Validate returns a *ValidationError describing every invalid field.
func (d DispatchRoleDefaults) Validate() error {
	var v ValidationError
	if !IsValidRunRole(d.Role) {
		runRoles.collect(&v, "role", d.Role)
	}
	agentTiers.collect(&v, "tier", d.Tier)
	// An unset group is allowed; a group name that is only blank space is a
	// mistake, not an absence.
	if d.RoleGroup != "" && strings.TrimSpace(d.RoleGroup) == "" {
		v.add("roleGroup", "must not be blank")
	}
	return v.err()
}

// CapabilityProvenance records how one decision about one capability was
// reached, so a user can be told which layer of the policy decided it.
type CapabilityProvenance struct {
	// Capability is the capability the decision is about.
	Capability string `json:"capability"`
	// Decision is the decision that applies after every layer is merged.
	Decision CapDecision `json:"decision"`
	// Role is the run role the decision was resolved for, when it was resolved
	// for one.
	Role string `json:"role,omitempty"`
	// RoleGroup is the group the decision was resolved for, when one applied.
	RoleGroup string `json:"roleGroup,omitempty"`
	// Source names the layer that decided, for example the group ceiling.
	Source string `json:"source,omitempty"`
	// Reason explains the decision in words for the user.
	Reason string `json:"reason,omitempty"`
}

// Validate returns a *ValidationError describing every invalid field.
func (p CapabilityProvenance) Validate() error {
	var v ValidationError
	requireToken(&v, "capability", p.Capability)
	capDecisions.collect(&v, "decision", p.Decision)
	if p.Role != "" && !IsValidRunRole(p.Role) {
		runRoles.collect(&v, "role", p.Role)
	}
	return v.err()
}

// requireToken records a violation when value is empty, is whitespace only, or
// carries whitespace inside. A key that names a policy subject is one token.
func requireToken(v *ValidationError, field, value string) {
	if strings.TrimSpace(value) == "" {
		v.add(field, "is required")
		return
	}
	if strings.ContainsAny(value, " \t\r\n") {
		v.add(field, "must not contain whitespace")
	}
}

// sortedCapabilityKeys returns the capability names of a ceiling in sorted
// order, so a validation reports its fields in the same order every time.
func sortedCapabilityKeys(capabilities map[string]CapDecision) []string {
	keys := make([]string, 0, len(capabilities))
	for key := range capabilities {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
