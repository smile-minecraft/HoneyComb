package work

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// Status is the lifecycle state of a work item.
type Status string

// Lifecycle states of a work item.
const (
	StatusOpen       Status = "open"
	StatusInProgress Status = "in_progress"
	StatusBlocked    Status = "blocked"
	StatusReview     Status = "review"
	StatusDone       Status = "done"
	StatusCancelled  Status = "cancelled"
)

// Evidence kinds recorded for a work item.
const (
	// EvidenceVerify is a server issued verification run.
	EvidenceVerify = "verify"
	// EvidenceRepro is a reproduction run that is expected to fail before the
	// fix lands and to pass afterwards.
	EvidenceRepro = "repro"
	// EvidenceRuling records a deliberate exception granted by the owner.
	EvidenceRuling = "ruling"
	// EvidenceHandoff records a handover of a claimed worktree.
	EvidenceHandoff = "handoff"
	// EvidenceReview records a reviewer verdict.
	EvidenceReview = "review"
	// EvidenceCompletion records the structured completion report a dispatched
	// run posted for a work item. It is server issued: the server checked the
	// report against the work item and the verification evidence it quotes.
	EvidenceCompletion = "completion"
)

// Ruling topics. A ruling evidence row waives exactly one gate and names that
// gate in its topic field.
const (
	TopicAcceptanceChange = "acceptance-change"
	TopicContractOverride = "contract-override"
	TopicReproOverride    = "repro-override"
	TopicDiffHygiene      = "diff-hygiene"
	TopicScopeOverride    = "scope-override"
)

// Review verdicts.
const (
	VerdictApprove  = "approve"
	VerdictConcerns = "concerns"
	VerdictReject   = "reject"
)

// Work kinds, work types, priorities and risk levels accepted by the service.
const (
	KindTask = "task"
	KindPlan = "plan"

	WorkTypeFeature  = "feature"
	WorkTypeBugfix   = "bugfix"
	WorkTypeRefactor = "refactor"
	WorkTypeDocs     = "docs"
	WorkTypeChore    = "chore"

	PriorityLow    = "low"
	PriorityNormal = "normal"
	PriorityHigh   = "high"

	RiskLow      = "low"
	RiskMedium   = "medium"
	RiskHigh     = "high"
	RiskCritical = "critical"
)

// allStatuses lists every legal state in table order.
var allStatuses = []Status{
	StatusOpen,
	StatusInProgress,
	StatusBlocked,
	StatusReview,
	StatusDone,
	StatusCancelled,
}

// Valid reports whether s is a known state.
func (s Status) Valid() bool {
	for _, known := range allStatuses {
		if known == s {
			return true
		}
	}
	return false
}

// ParseStatus converts raw into a Status, rejecting unknown values.
func ParseStatus(raw string) (Status, error) {
	s := Status(strings.TrimSpace(raw))
	if !s.Valid() {
		return "", newError(CodeInvalidArgument, "unknown work status "+quote(raw), map[string]any{"status": raw})
	}
	return s, nil
}

// AcceptanceResult records the outcome of one acceptance criterion.
type AcceptanceResult struct {
	Item       string `json:"item"`
	Status     string `json:"status"`
	EvidenceID string `json:"evidence_id,omitempty"`
	Note       string `json:"note,omitempty"`
}

// Evidence is one row of the evidence table.
type Evidence struct {
	EvidenceID   string         `json:"evidence_id"`
	ProjectID    string         `json:"project_id"`
	WorkID       string         `json:"work_id"`
	Kind         string         `json:"kind"`
	Actor        string         `json:"actor"`
	ActorModel   string         `json:"actor_model"`
	Summary      string         `json:"summary"`
	Command      string         `json:"command"`
	Output       string         `json:"output"`
	OutputPath   string         `json:"output_path"`
	ExitCode     *int           `json:"exit_code,omitempty"`
	DurationMS   *int           `json:"duration_ms,omitempty"`
	WorktreeHash string         `json:"worktree_hash"`
	ServerIssued bool           `json:"server_issued"`
	Details      map[string]any `json:"details"`
	CreatedAt    time.Time      `json:"created_at"`
}

// EvidenceInput describes an evidence row supplied by a caller. Server issued
// flags are never taken from the caller: only VerifyRun marks evidence as
// server issued.
type EvidenceInput struct {
	Kind       string
	Actor      string
	ActorModel string
	Summary    string
	Command    string
	Output     string
	OutputPath string
	ExitCode   *int
	Details    map[string]any
}

// Work is one row of the work_items table together with its dependency edges.
type Work struct {
	WorkID            string             `json:"work_id"`
	ProjectID         string             `json:"project_id"`
	Kind              string             `json:"kind"`
	WorkType          string             `json:"work_type"`
	Title             string             `json:"title"`
	Status            Status             `json:"status"`
	Resolution        string             `json:"resolution"`
	Owner             string             `json:"owner"`
	Priority          string             `json:"priority"`
	ParentID          string             `json:"parent_id"`
	Objective         string             `json:"objective"`
	NonGoals          []string           `json:"non_goals"`
	ContextRefs       []string           `json:"context_refs"`
	ScopePaths        []string           `json:"scope_paths"`
	Acceptance        []string           `json:"acceptance"`
	AcceptanceFrozen  bool               `json:"acceptance_frozen"`
	Risk              string             `json:"risk"`
	RequireRepro      bool               `json:"require_repro"`
	WorktreePath      string             `json:"worktree_path"`
	BranchName        string             `json:"branch_name"`
	BaseCommit        string             `json:"base_commit"`
	CompletedCommit   string             `json:"completed_commit"`
	WorkerSessionID   string             `json:"worker_session_id"`
	LeaseExpiresAt    *time.Time         `json:"lease_expires_at,omitempty"`
	MaxVerifyAttempts *int               `json:"max_verify_attempts,omitempty"`
	VerifyAttempts    int                `json:"verify_attempts"`
	LastErrorSig      string             `json:"last_error_sig"`
	SameErrorStreak   int                `json:"same_error_streak"`
	ReviewVerdict     string             `json:"review_verdict"`
	ReviewedBy        string             `json:"reviewed_by"`
	ReviewedVersion   int                `json:"reviewed_version"`
	AcceptanceResults []AcceptanceResult `json:"acceptance_results"`
	Version           int                `json:"version"`
	CreatedAt         time.Time          `json:"created_at"`
	UpdatedAt         time.Time          `json:"updated_at"`
	CreatedBy         string             `json:"created_by"`
	UpdatedBy         string             `json:"updated_by"`
	DependsOn         []string           `json:"depends_on"`
}

// WorkDetail bundles a work item with its dependency edges and evidence.
type WorkDetail struct {
	Work       Work       `json:"work"`
	DependsOn  []string   `json:"depends_on"`
	Dependents []string   `json:"dependents"`
	Evidence   []Evidence `json:"evidence"`
}

// quote renders a value for inclusion in an error message.
func quote(value string) string {
	return "\"" + value + "\""
}

// encodeStringList renders a string slice as a JSON array, so that an absent
// slice is stored as [] instead of disagreeing with the schema defaults.
func encodeStringList(items []string) string {
	if items == nil {
		items = []string{}
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

// decodeStringList parses a JSON string array column. Malformed or empty
// content yields an empty slice so that a hand edited database cannot crash a
// read path.
func decodeStringList(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}
	var items []string
	if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
		return []string{}
	}
	if items == nil {
		return []string{}
	}
	return items
}

// encodeAcceptanceResults renders acceptance results as a JSON array.
func encodeAcceptanceResults(results []AcceptanceResult) string {
	if results == nil {
		results = []AcceptanceResult{}
	}
	raw, err := json.Marshal(results)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

// decodeAcceptanceResults parses the acceptance_results column.
func decodeAcceptanceResults(raw string) []AcceptanceResult {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []AcceptanceResult{}
	}
	var results []AcceptanceResult
	if err := json.Unmarshal([]byte(trimmed), &results); err != nil {
		return []AcceptanceResult{}
	}
	if results == nil {
		return []AcceptanceResult{}
	}
	return results
}

// encodeDetails renders evidence details as a JSON object.
func encodeDetails(details map[string]any) string {
	if len(details) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

// decodeDetails parses the details_json column.
func decodeDetails(raw string) map[string]any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}
	}
	var details map[string]any
	if err := json.Unmarshal([]byte(trimmed), &details); err != nil {
		return map[string]any{}
	}
	if details == nil {
		return map[string]any{}
	}
	return details
}

// sortedUnique returns a de-duplicated, sorted copy of items.
func sortedUnique(items []string) []string {
	seen := make(map[string]bool, len(items))
	unique := make([]string, 0, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		unique = append(unique, trimmed)
	}
	sort.Strings(unique)
	return unique
}

// equalStringSlices compares two string slices ignoring order.
func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	left := sortedUnique(a)
	right := sortedUnique(b)
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
