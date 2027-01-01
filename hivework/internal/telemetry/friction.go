package telemetry

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Friction observation kinds. A kind is an enum: FrictionEvent.Validate refuses
// anything outside this list, so a record can only describe one of the
// measurements the harness agrees on.
const (
	// FrictionToolError counts a tool call that failed.
	FrictionToolError = "tool_error"
	// FrictionToolRetry counts a tool call the harness retried after a failure.
	FrictionToolRetry = "tool_retry"
	// FrictionRefusal counts a call a gate refused. The refusal code is the
	// Code of the record.
	FrictionRefusal = "refusal"
	// FrictionCapSpill counts one tool result that was spilled to disk because
	// it exceeded the result cap. Bytes is the spilled size.
	FrictionCapSpill = "cap_spill"
	// FrictionExecGateWait counts one wait on the exec gate. DurationMs is the
	// time the command waited for a slot.
	FrictionExecGateWait = "exec_gate_wait"
	// FrictionACPLatency counts one ACP round trip. DurationMs is its latency.
	FrictionACPLatency = "acp_latency"
	// FrictionInterrupt counts one interrupt of a running turn.
	FrictionInterrupt = "interrupt"
	// FrictionSteer counts one steer message sent to a running turn.
	FrictionSteer = "steer"
)

// frictionKinds is the closed list of observation kinds.
var frictionKinds = []string{
	FrictionToolError,
	FrictionToolRetry,
	FrictionRefusal,
	FrictionCapSpill,
	FrictionExecGateWait,
	FrictionACPLatency,
	FrictionInterrupt,
	FrictionSteer,
}

// FrictionKinds returns every accepted observation kind, sorted.
func FrictionKinds() []string { return append([]string(nil), frictionKinds...) }

// Tool names an observation may carry. They are the tools of the WorkBee agent
// registry, so a tool error or retry names a real tool and never free text.
const (
	FrictionToolRead         = "read"
	FrictionToolGrep         = "grep"
	FrictionToolGlob         = "glob"
	FrictionToolWrite        = "write"
	FrictionToolEdit         = "edit"
	FrictionToolDelete       = "delete"
	FrictionToolRunPreset    = "runPreset"
	FrictionToolCodemode     = "codemode"
	FrictionToolPublishPR    = "publishPr"
	FrictionToolSyncBase     = "syncBase"
	FrictionToolSubmitReview = "submitReview"
	FrictionToolSubmitRisk   = "submitRiskList"
)

// frictionTools is the closed list of tool names.
var frictionTools = []string{
	FrictionToolRead,
	FrictionToolGrep,
	FrictionToolGlob,
	FrictionToolWrite,
	FrictionToolEdit,
	FrictionToolDelete,
	FrictionToolRunPreset,
	FrictionToolCodemode,
	FrictionToolPublishPR,
	FrictionToolSyncBase,
	FrictionToolSubmitReview,
	FrictionToolSubmitRisk,
}

// FrictionTools returns every accepted tool name, sorted.
func FrictionTools() []string {
	tools := append([]string(nil), frictionTools...)
	sort.Strings(tools)
	return tools
}

// Refusal codes. Every code is the code of a real gate: the publishPr and
// scopePaths guardrails of workbee/internal/worktree/guard.go, and the
// capability firewall of honeycomb/internal/capbroker. A refusal is therefore
// counted under a code that names the gate that refused it, and the free text
// of the gate is never stored.
const (
	// publishPr and scopePaths guardrails, one code each, matching
	// worktree.Code*.
	RefusalProtectedBranch    = "protected_branch"
	RefusalInvalidBranch      = "invalid_branch"
	RefusalBaseBranchConflict = "base_branch_conflict"
	RefusalForbiddenFile      = "forbidden_file"
	RefusalOutOfScopePath     = "out_of_scope_path"
	RefusalMissingScopePaths  = "missing_scope_paths"
	RefusalInvalidPath        = "invalid_path"
	RefusalEmptyField         = "empty_field"
	RefusalNonEnglishContent  = "non_english_content"
	RefusalPlaceholderContent = "placeholder_content"
	RefusalAIAttribution      = "ai_attribution"
	RefusalInternalIdentifier = "internal_identifier"
	RefusalNoChanges          = "no_changes"
	RefusalGitFailure         = "git_failure"
	RefusalCacheArtifact      = "cache_artifact"
	RefusalEditorArtifact     = "editor_artifact"
	RefusalOversizedFile      = "oversized_file"
	RefusalBinaryFile         = "binary_file"
	RefusalTooManyFiles       = "too_many_files"
	RefusalCommitConvention   = "conventional_commit"
	RefusalMergeInProgress    = "merge_in_progress"
	RefusalPullRequestClient  = "pull_request_client"
	RefusalCommitIdentity     = "commit_identity"
	RefusalNestedRepository   = "nested_repository"
	RefusalStagedContent      = "staged_content"

	// Capability firewall refusals, one code per rule of
	// honeycomb/internal/capbroker/firewall.go.
	RefusalReadOnlyRole     = "read_only_role"
	RefusalServerOutOfScope = "server_out_of_scope"
	RefusalUnknownTool      = "unknown_tool"
	RefusalUpstreamUnavail  = "upstream_unavailable"
	RefusalApprovalDenied   = "approval_denied"
)

// frictionRefusalCodes is the closed list of refusal codes.
var frictionRefusalCodes = []string{
	RefusalProtectedBranch,
	RefusalInvalidBranch,
	RefusalBaseBranchConflict,
	RefusalForbiddenFile,
	RefusalOutOfScopePath,
	RefusalMissingScopePaths,
	RefusalInvalidPath,
	RefusalEmptyField,
	RefusalNonEnglishContent,
	RefusalPlaceholderContent,
	RefusalAIAttribution,
	RefusalInternalIdentifier,
	RefusalNoChanges,
	RefusalGitFailure,
	RefusalCacheArtifact,
	RefusalEditorArtifact,
	RefusalOversizedFile,
	RefusalBinaryFile,
	RefusalTooManyFiles,
	RefusalCommitConvention,
	RefusalMergeInProgress,
	RefusalPullRequestClient,
	RefusalCommitIdentity,
	RefusalNestedRepository,
	RefusalStagedContent,
	RefusalReadOnlyRole,
	RefusalServerOutOfScope,
	RefusalUnknownTool,
	RefusalUpstreamUnavail,
	RefusalApprovalDenied,
}

// FrictionRefusalCodes returns every accepted refusal code, sorted.
func FrictionRefusalCodes() []string {
	codes := append([]string(nil), frictionRefusalCodes...)
	sort.Strings(codes)
	return codes
}

// FrictionEvent is one friction observation: what happened, when, and how much
// it cost. Every field is a number or a member of a closed enum, so the record
// carries no free text at all: there is no reason, message, prompt or
// conversation field, and Validate refuses a record that names an enum value
// the harness does not know.
type FrictionEvent struct {
	// Kind is one of the Friction* constants.
	Kind string `json:"kind"`
	// At is when the observation was made, in UTC.
	At time.Time `json:"at"`
	// Code is the refusal code of a refusal and stays empty for every other
	// kind.
	Code string `json:"code,omitempty"`
	// Tool is the tool name of a tool error or retry and stays empty for every
	// other kind.
	Tool string `json:"tool,omitempty"`
	// Attempt is the one-based attempt number of a retried call.
	Attempt int `json:"attempt,omitempty"`
	// Count is how many occurrences the record folds, one when it is left at
	// zero.
	Count int `json:"count,omitempty"`
	// Bytes is the spilled size of a cap spill.
	Bytes int64 `json:"bytes,omitempty"`
	// DurationMs is the measured latency of an exec gate wait or an ACP round
	// trip.
	DurationMs int64 `json:"durationMs,omitempty"`
}

// frictionJSONFields is the exact set of JSON keys a friction record may
// carry. It is what the "no free text" rule means in practice: a field added
// to the struct without updating this list fails the test, and a file holding
// any other key is refused when it is read back.
var frictionJSONFields = []string{
	"kind", "at", "code", "tool", "attempt", "count", "bytes", "durationMs",
}

// Validate reports every field of the observation that is outside the closed
// enum or negative. A valid record therefore carries only numbers and enum
// members.
func (e FrictionEvent) Validate() error {
	var problems []string
	if !containsString(frictionKinds, e.Kind) {
		problems = append(problems, fmt.Sprintf("kind %q is not one of %s", e.Kind, strings.Join(frictionKinds, ", ")))
	}
	if e.At.IsZero() {
		problems = append(problems, "at is required")
	}
	switch e.Kind {
	case FrictionRefusal:
		if !containsString(frictionRefusalCodes, e.Code) {
			problems = append(problems, fmt.Sprintf("code %q is not a known refusal code", e.Code))
		}
	case FrictionToolError, FrictionToolRetry:
		if !containsString(frictionTools, e.Tool) {
			problems = append(problems, fmt.Sprintf("tool %q is not a known tool", e.Tool))
		}
		if e.Code != "" {
			problems = append(problems, fmt.Sprintf("code %q belongs to a refusal, not to %s", e.Code, e.Kind))
		}
	default:
		if e.Code != "" {
			problems = append(problems, fmt.Sprintf("code %q belongs to a refusal, not to %s", e.Code, e.Kind))
		}
		if e.Tool != "" {
			problems = append(problems, fmt.Sprintf("tool %q belongs to a tool error or retry, not to %s", e.Tool, e.Kind))
		}
	}
	if e.Attempt < 0 {
		problems = append(problems, fmt.Sprintf("attempt %d must not be negative", e.Attempt))
	}
	if e.Kind == FrictionToolRetry && e.Attempt == 0 {
		problems = append(problems, "a retry needs the attempt number it reached")
	}
	if e.Count < 0 {
		problems = append(problems, fmt.Sprintf("count %d must not be negative", e.Count))
	}
	if e.Bytes < 0 {
		problems = append(problems, fmt.Sprintf("bytes %d must not be negative", e.Bytes))
	}
	if e.Kind == FrictionCapSpill && e.Bytes <= 0 {
		problems = append(problems, "a cap spill needs the size it spilled")
	}
	if e.DurationMs < 0 {
		problems = append(problems, fmt.Sprintf("durationMs %d must not be negative", e.DurationMs))
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%w: friction event: %s", ErrInvalidArgument, strings.Join(problems, "; "))
}

// normalized returns the observation with Count folded to one when it was left
// out and the timestamp in UTC, so two records of the same event compare and
// serialise identically.
func (e FrictionEvent) normalized() FrictionEvent {
	if e.Count == 0 {
		e.Count = 1
	}
	e.At = e.At.UTC()
	return e
}

// FrictionRetention is how long one observation is kept. An observation is
// retained while its age is at most FrictionRetention: one that is exactly
// seven days old is still kept, and one that is seven days and one second old
// is evicted.
const FrictionRetention = 7 * 24 * time.Hour

// FrictionCapacity is the number of observations one store keeps at most. When
// a write takes the store past it, the oldest observations are evicted first.
const FrictionCapacity = 4096

// FrictionRetentionExact and FrictionRetentionExpired document the two
// boundary ages the retention rule is defined on.
const (
	FrictionRetentionExact   = FrictionRetention
	FrictionRetentionExpired = FrictionRetention + time.Second
)

// CodeCount is one refusal code with the number of refusals it counted.
type CodeCount struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

// SampleStats summarises a series of measurements in milliseconds.
type SampleStats struct {
	// Samples is how many measurements the series held.
	Samples int `json:"samples"`
	// Total is the sum of the measurements.
	Total int64 `json:"total"`
	// Max is the largest measurement.
	Max int64 `json:"max"`
	// Mean is the average measurement, zero for an empty series.
	Mean float64 `json:"mean"`
}

// RunFriction summarises the friction counters the stored run telemetry already
// carries. The rates divide by the steps of the runs, which is the unit a run
// measures its own work in; a window without steps reports zero rates.
type RunFriction struct {
	// Runs is how many run records the window held.
	Runs int `json:"runs"`
	// Steps is the sum of the steps of every run.
	Steps int64 `json:"steps"`
	// PreflightRejects is the sum of the preflight rejections.
	PreflightRejects int64 `json:"preflightRejects"`
	// PolicyDenies is the sum of the policy denials.
	PolicyDenies int64 `json:"policyDenies"`
	// OutputSpillCount is the sum of the spilled tool results.
	OutputSpillCount int64 `json:"outputSpillCount"`
	// ExecQueueWaitMs is the sum of the time the runs waited on the exec gate.
	ExecQueueWaitMs int64 `json:"execQueueWaitMs"`
	// LoopBreakerTrips is the sum of the loop breaker trips.
	LoopBreakerTrips int64 `json:"loopBreakerTrips"`
	// CompactionCount is the sum of the context compactions.
	CompactionCount int64 `json:"compactionCount"`
	// PolicyDenyRate is PolicyDenies per step.
	PolicyDenyRate float64 `json:"policyDenyRate"`
	// OutputSpillRate is OutputSpillCount per step.
	OutputSpillRate float64 `json:"outputSpillRate"`
	// PreflightRejectRate is PreflightRejects per step.
	PreflightRejectRate float64 `json:"preflightRejectRate"`
}

// FrictionMetrics is the comparable summary of one window of friction. Every
// field is a count, a rate or a sorted list, so two windows compare field by
// field and the same input always serialises to the same bytes: the report
// holds no wall clock time, no identifier and no free text.
type FrictionMetrics struct {
	// Observations is how many friction events the window held.
	Observations int `json:"observations"`
	// ToolErrors is the number of tool failures.
	ToolErrors int `json:"toolErrors"`
	// ToolRetries is the number of tool retries.
	ToolRetries int `json:"toolRetries"`
	// ToolRetryRate is the retries per tool error, zero without errors.
	ToolRetryRate float64 `json:"toolRetryRate"`
	// Refusals is the number of refused calls.
	Refusals int `json:"refusals"`
	// RefusalsByCode is the refusals per code, sorted by code.
	RefusalsByCode []CodeCount `json:"refusalsByCode"`
	// CapSpills is the number of spilled tool results.
	CapSpills int `json:"capSpills"`
	// CapSpillBytes is the total size the spills wrote.
	CapSpillBytes int64 `json:"capSpillBytes"`
	// CapSpillRate is the spills per observation.
	CapSpillRate float64 `json:"capSpillRate"`
	// ExecGateWaitMs is the exec gate wait series.
	ExecGateWaitMs SampleStats `json:"execGateWaitMs"`
	// ACPLatencyMs is the ACP round trip latency series.
	ACPLatencyMs SampleStats `json:"acpLatencyMs"`
	// Interrupts is the number of interrupted turns.
	Interrupts int `json:"interrupts"`
	// Steers is the number of steer messages.
	Steers int `json:"steers"`
	// Runs summarises the stored run telemetry of the same window, and is
	// omitted when the caller passed no run.
	Runs *RunFriction `json:"runs,omitempty"`
}

// FrictionReport summarises a window of friction observations into
// comparable numbers. The result does not depend on the order of the input, on the wall
// clock or on any random source: the same events and runs always produce the
// same report, byte for byte.
//
// Passing no runs leaves the run section out, so a report of observations
// alone stays stable when run telemetry is not available.
func FrictionReport(events []FrictionEvent, runs []protocol.RunTelemetry) FrictionMetrics {
	// The input is sorted by its own content first, so that nothing downstream
	// can depend on the order the caller happened to pass.
	ordered := append([]FrictionEvent(nil), events...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return lessFrictionEvent(ordered[i], ordered[j])
	})

	report := FrictionMetrics{RefusalsByCode: []CodeCount{}}
	counts := map[string]int{}
	var execWait, acpLatency SampleStats

	for _, ev := range ordered {
		report.Observations++
		count := ev.Count
		if count == 0 {
			count = 1
		}
		switch ev.Kind {
		case FrictionToolError:
			report.ToolErrors += count
		case FrictionToolRetry:
			report.ToolRetries += count
		case FrictionRefusal:
			report.Refusals += count
			counts[ev.Code] += count
		case FrictionCapSpill:
			report.CapSpills += count
			report.CapSpillBytes += ev.Bytes * int64(count)
		case FrictionExecGateWait:
			execWait = foldSample(execWait, ev.DurationMs, count)
		case FrictionACPLatency:
			acpLatency = foldSample(acpLatency, ev.DurationMs, count)
		case FrictionInterrupt:
			report.Interrupts += count
		case FrictionSteer:
			report.Steers += count
		}
	}

	report.ToolRetryRate = ratio(report.ToolRetries, report.ToolErrors)
	report.CapSpillRate = ratio(report.CapSpills, report.Observations)
	report.ExecGateWaitMs = execWait
	report.ACPLatencyMs = acpLatency
	report.RefusalsByCode = sortedCodeCounts(counts)
	if len(runs) > 0 {
		runFriction := RunFrictionReport(runs)
		report.Runs = &runFriction
	}
	return report
}

// RunFrictionReport summarises the friction counters of stored run telemetry.
// The result is order independent and holds no wall clock time, so the same
// runs always produce the same summary.
func RunFrictionReport(runs []protocol.RunTelemetry) RunFriction {
	summary := RunFriction{Runs: len(runs)}
	for _, run := range runs {
		summary.Steps += run.Steps
		summary.PreflightRejects += run.PreflightRejects
		summary.PolicyDenies += run.PolicyDenies
		summary.OutputSpillCount += run.OutputSpillCount
		summary.ExecQueueWaitMs += run.ExecQueueWaitMs
		summary.LoopBreakerTrips += run.LoopBreakerTrips
		summary.CompactionCount += run.CompactionCount
	}
	summary.PolicyDenyRate = ratio64(summary.PolicyDenies, summary.Steps)
	summary.OutputSpillRate = ratio64(summary.OutputSpillCount, summary.Steps)
	summary.PreflightRejectRate = ratio64(summary.PreflightRejects, summary.Steps)
	return summary
}

// lessFrictionEvent orders two observations by their own content, so the
// report never depends on the order the caller passed them in.
func lessFrictionEvent(a, b FrictionEvent) bool {
	if !a.At.Equal(b.At) {
		return a.At.Before(b.At)
	}
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	if a.Code != b.Code {
		return a.Code < b.Code
	}
	if a.Tool != b.Tool {
		return a.Tool < b.Tool
	}
	if a.Attempt != b.Attempt {
		return a.Attempt < b.Attempt
	}
	if a.Count != b.Count {
		return a.Count < b.Count
	}
	if a.Bytes != b.Bytes {
		return a.Bytes < b.Bytes
	}
	return a.DurationMs < b.DurationMs
}

// foldSample adds count measurements of value to the series.
func foldSample(stats SampleStats, value int64, count int) SampleStats {
	if count <= 0 {
		return stats
	}
	stats.Samples += count
	stats.Total += value * int64(count)
	if value > stats.Max {
		stats.Max = value
	}
	stats.Mean = round4(float64(stats.Total) / float64(stats.Samples))
	return stats
}

// sortedCodeCounts turns the refusal counts into a slice sorted by code, so the
// report serialises identically every time.
func sortedCodeCounts(counts map[string]int) []CodeCount {
	out := make([]CodeCount, 0, len(counts))
	for code, count := range counts {
		out = append(out, CodeCount{Code: code, Count: count})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// ratio reports numerator per denominator, rounded to four decimals, and zero
// when the denominator is zero.
func ratio(numerator, denominator int) float64 {
	if denominator == 0 {
		return 0
	}
	return round4(float64(numerator) / float64(denominator))
}

// ratio64 is ratio over 64 bit counters.
func ratio64(numerator, denominator int64) float64 {
	if denominator == 0 {
		return 0
	}
	return round4(float64(numerator) / float64(denominator))
}

// round4 rounds a rate to four decimals, so a report reads the same on every
// platform and never carries floating point noise.
func round4(value float64) float64 {
	return math.Round(value*10000) / 10000
}

// containsString reports whether list holds value.
func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// errFrictionFile reports a friction file that holds something the store does
// not recognise, such as a field outside the numeric and enum schema.
var errFrictionFile = errors.New("telemetry: friction file is not readable")
