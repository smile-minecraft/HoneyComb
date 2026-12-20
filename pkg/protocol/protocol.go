// Package protocol defines the zero-dependency v0.1 contracts shared by every
// HoneyComb module: domain records, event envelopes, telemetry records,
// capability snapshots, theme palettes, declarative plugin manifests, and the
// unified GenUI and Intellect UI contracts.
//
// The package carries data contracts and validation rules only. It contains no
// storage, no network I/O, no subprocess management, and no rendering logic,
// and it imports nothing outside the Go standard library.
package protocol

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Version identifies the shared HoneyComb workspace wire/domain protocol version.
const Version = "0.1.0"

// FieldError describes a single missing or invalid field on a contract value.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Error implements the error interface.
func (e FieldError) Error() string {
	return "protocol: " + e.Field + ": " + e.Message
}

// ValidationError aggregates every field violation found by a Validate call.
type ValidationError struct {
	Fields []FieldError `json:"fields"`
}

// Error implements the error interface.
func (e *ValidationError) Error() string {
	if e == nil || len(e.Fields) == 0 {
		return "protocol: invalid value"
	}
	parts := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		parts = append(parts, f.Error())
	}
	return strings.Join(parts, "; ")
}

// add appends a single field violation.
func (e *ValidationError) add(field, message string) {
	e.Fields = append(e.Fields, FieldError{Field: field, Message: message})
}

// err returns nil when no violation was recorded.
func (e *ValidationError) err() error {
	if len(e.Fields) == 0 {
		return nil
	}
	return e
}

// absorb merges the violations of a nested Validate call, prefixing each field.
func (e *ValidationError) absorb(prefix string, err error) {
	if err == nil {
		return
	}
	var nested *ValidationError
	if errors.As(err, &nested) {
		for _, f := range nested.Fields {
			e.Fields = append(e.Fields, FieldError{Field: prefix + "." + f.Field, Message: f.Message})
		}
		return
	}
	e.Fields = append(e.Fields, FieldError{Field: prefix, Message: err.Error()})
}

// Has reports whether a violation was recorded for the given field or one of its
// descendants.
func (e *ValidationError) Has(field string) bool {
	if e == nil {
		return false
	}
	for _, f := range e.Fields {
		if f.Field == field ||
			strings.HasPrefix(f.Field, field+".") ||
			strings.HasPrefix(f.Field, field+"[") {
			return true
		}
	}
	return false
}

// requireField records a violation when value is empty or whitespace only.
func requireField(v *ValidationError, field, value string) {
	if strings.TrimSpace(value) == "" {
		v.add(field, "is required")
	}
}

// requireEntries records a violation for every empty entry of a string list and
// requires the list itself to be non-empty when required is true.
func requireEntries(v *ValidationError, field string, values []string, required bool) {
	if len(values) == 0 {
		if required {
			v.add(field, "must contain at least one entry")
		}
		return
	}
	for i, value := range values {
		if strings.TrimSpace(value) == "" {
			v.add(fmt.Sprintf("%s[%d]", field, i), "must not be empty")
		}
	}
}

// requireNonNegative records a violation when value is negative or NaN.
func requireNonNegative[T ~int | ~int64 | ~float64](v *ValidationError, field string, value T) {
	f := float64(value)
	if math.IsNaN(f) || f < 0 {
		v.add(field, fmt.Sprintf("must be greater than or equal to 0 (got %v)", value))
	}
}

// requirePositive records a violation when value is not greater than zero.
func requirePositive[T ~int | ~int64 | ~float64](v *ValidationError, field string, value T) {
	f := float64(value)
	if math.IsNaN(f) || f <= 0 {
		v.add(field, fmt.Sprintf("must be greater than 0 (got %v)", value))
	}
}

// requireRange records a violation when value is NaN or outside [min, max].
func requireRange(v *ValidationError, field string, value, min, max float64) {
	if math.IsNaN(value) || value < min || value > max {
		v.add(field, fmt.Sprintf("must be between %g and %g (got %g)", min, max, value))
	}
}

// requireFinite records a violation when value is NaN or infinite.
func requireFinite(v *ValidationError, field string, value float64) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		v.add(field, fmt.Sprintf("must be a finite number (got %g)", value))
	}
}

// requireTime records a violation when ts is the zero time.
func requireTime(v *ValidationError, field string, ts time.Time) {
	if ts.IsZero() {
		v.add(field, "is required")
	}
}

// requireNotBefore records a violation when end precedes start.
func requireNotBefore(v *ValidationError, field string, start, end time.Time) {
	if !end.IsZero() && !start.IsZero() && end.Before(start) {
		v.add(field, "must not be before the start timestamp")
	}
}

// enumSet describes the closed value domain of a string enum type.
type enumSet[T ~string] struct {
	field  string
	values []T
}

// newEnumSet builds an enum set that reports violations under field.
func newEnumSet[T ~string](field string, values ...T) enumSet[T] {
	return enumSet[T]{field: field, values: append([]T(nil), values...)}
}

// Values returns a copy of every allowed value.
func (s enumSet[T]) Values() []T {
	return append([]T(nil), s.values...)
}

// IsValid reports whether value belongs to the set.
func (s enumSet[T]) IsValid(value T) bool {
	for _, allowed := range s.values {
		if value == allowed {
			return true
		}
	}
	return false
}

// Validate returns a *ValidationError when value is outside the set.
func (s enumSet[T]) Validate(value T) error {
	var v ValidationError
	s.collect(&v, s.field, value)
	return v.err()
}

// collect records a violation on v when value is outside the set.
func (s enumSet[T]) collect(v *ValidationError, field string, value T) {
	if s.IsValid(value) {
		return
	}
	allowed := make([]string, 0, len(s.values))
	for _, a := range s.values {
		allowed = append(allowed, string(a))
	}
	v.add(field, fmt.Sprintf("must be one of [%s] (got %q)", strings.Join(allowed, ", "), string(value)))
}

// AgentTier models the three-tier agent hierarchy in HoneyComb.
type AgentTier string

const (
	// TierBot represents persistent domain-level assistant bots (work, life, study).
	TierBot AgentTier = "bot"
	// TierLead represents project-scoped lead orchestrator agents.
	TierLead AgentTier = "lead"
	// TierSubagent represents ephemeral task-scoped workers and independent reviewers.
	TierSubagent AgentTier = "subagent"
)

var agentTiers = newEnumSet("agentTier", TierBot, TierLead, TierSubagent)

// AgentTierValues returns every defined agent tier.
func AgentTierValues() []AgentTier { return agentTiers.Values() }

// IsValid reports whether t is a defined agent tier.
func (t AgentTier) IsValid() bool { return agentTiers.IsValid(t) }

// Validate returns a *ValidationError when t is not a defined agent tier.
func (t AgentTier) Validate() error { return agentTiers.Validate(t) }

// SubagentRole distinguishes read-write workers from read-only independent reviewers.
type SubagentRole string

const (
	// RoleWorker is the read-write implementation subagent.
	RoleWorker SubagentRole = "worker"
	// RoleReviewer is the read-only independent review subagent.
	RoleReviewer SubagentRole = "reviewer"
)

var subagentRoles = newEnumSet("role", RoleWorker, RoleReviewer)

// SubagentRoleValues returns every defined subagent role.
func SubagentRoleValues() []SubagentRole { return subagentRoles.Values() }

// IsValid reports whether r is a defined subagent role.
func (r SubagentRole) IsValid() bool { return subagentRoles.IsValid(r) }

// Validate returns a *ValidationError when r is not a defined subagent role.
func (r SubagentRole) Validate() error { return subagentRoles.Validate(r) }

// Priority models scheduling urgency for work items.
type Priority string

const (
	// PriorityLow marks work that can wait behind higher priority items.
	PriorityLow Priority = "low"
	// PriorityNormal is the default priority.
	PriorityNormal Priority = "normal"
	// PriorityHigh marks work that should be scheduled next.
	PriorityHigh Priority = "high"
	// PriorityUrgent marks work that preempts the rest of the queue.
	PriorityUrgent Priority = "urgent"
)

var priorities = newEnumSet("priority", PriorityLow, PriorityNormal, PriorityHigh, PriorityUrgent)

// PriorityValues returns every defined priority.
func PriorityValues() []Priority { return priorities.Values() }

// IsValid reports whether p is a defined priority.
func (p Priority) IsValid() bool { return priorities.IsValid(p) }

// Validate returns a *ValidationError when p is not a defined priority.
func (p Priority) Validate() error { return priorities.Validate(p) }
