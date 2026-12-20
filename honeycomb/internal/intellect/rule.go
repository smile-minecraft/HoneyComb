package intellect

import (
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Finding is one rule proposal before the engine turns it into a directive. A
// rule fills what it knows; the engine falls back to the project of the
// observation, assigns the directive id and applies the dedupe, throttle and
// expiry bookkeeping every directive shares.
//
// A finding whose RuleID, DedupeKey, Action or Reason is empty, or whose tier,
// priority or target area is not a protocol value, is dropped instead of being
// published as an invalid directive.
type Finding struct {
	// RuleID names the rule that produced the finding. It becomes the RuleID of
	// the directive and the rank the engine orders its findings by.
	RuleID string
	// ProjectID names the project the directive addresses. An empty value falls
	// back to the project of the observation.
	ProjectID string
	// Tier grades how strongly the directive pushes a surface.
	Tier protocol.IntellectTier
	// Priority is the urgency the surface may sort by.
	Priority protocol.Priority
	// TargetArea is the surface the directive addresses.
	TargetArea protocol.IntellectTargetArea
	// Action is the machine readable verb of the directive, for example
	// ActionOpenVerifyOutput.
	Action string
	// Reason is the human readable sentence that explains the directive.
	Reason string
	// DedupeKey names the underlying observation. Two findings of one key
	// collapse into one directive while that directive is valid.
	DedupeKey string
	// TTL bounds how long the directive stays valid, for the client that renders
	// it and for the dedupe entry the engine keeps. Zero selects the rule
	// default.
	TTL time.Duration
}

// Rule turns one Observation into the findings it can justify. Evaluate must be
// pure: the engine calls it on every observation and relies on the same
// observation producing the same findings.
type Rule interface {
	// ID names the rule. It is the RuleID of every finding the rule emits.
	ID() string
	// Evaluate returns the findings of one observation. An observation the rule
	// has nothing to say about yields no finding.
	Evaluate(obs Observation) []Finding
}

// RuleFunc adapts a plain function to the Rule interface, so a test can add one
// deterministic rule without a named type.
type RuleFunc struct {
	RuleID       string
	RuleEvaluate func(Observation) []Finding
}

// ID reports the rule id.
func (r RuleFunc) ID() string { return r.RuleID }

// Evaluate runs the wrapped function. A rule without a function says nothing.
func (r RuleFunc) Evaluate(obs Observation) []Finding {
	if r.RuleEvaluate == nil {
		return nil
	}
	return r.RuleEvaluate(obs)
}

// Inferrer is the optional lightweight inference extension point of the engine.
//
// It exists so a host can later add a cheap suggestion source without touching
// the deterministic rules. The engine itself never calls a language model: the
// default is a nil Inferrer, and no implementation of this interface ships with
// the package. An Inferrer is not called per micro event; the caller decides
// when to evaluate, and the engine applies the same dedupe and throttle to the
// findings an Inferrer suggests as to the findings of a rule.
type Inferrer interface {
	// Name identifies the inference source, for a log line or a reason.
	Name() string
	// Suggest returns the findings the source can justify for one observation.
	Suggest(obs Observation) []Finding
}

// InferrerFunc adapts a plain function to the Inferrer interface.
type InferrerFunc struct {
	InferrerName string
	Infer        func(Observation) []Finding
}

// Name reports the configured name, or "inferrer" when none was set.
func (f InferrerFunc) Name() string {
	if f.InferrerName == "" {
		return "inferrer"
	}
	return f.InferrerName
}

// Suggest runs the wrapped function. A function-less InferrerFunc suggests
// nothing.
func (f InferrerFunc) Suggest(obs Observation) []Finding {
	if f.Infer == nil {
		return nil
	}
	return f.Infer(obs)
}
