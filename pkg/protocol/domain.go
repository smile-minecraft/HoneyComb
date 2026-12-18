package protocol

import (
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"
)

// Domain is the top-level assistant domain (for example work, life, or study)
// that owns projects and bot profiles.
type Domain struct {
	ID          string          `json:"id"`
	Slug        string          `json:"slug"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	BotProfile  json.RawMessage `json:"botProfile,omitempty"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
}

// Validate returns a *ValidationError describing every invalid domain field.
func (d Domain) Validate() error {
	var v ValidationError
	requireField(&v, "id", d.ID)
	requireField(&v, "slug", d.Slug)
	requireField(&v, "name", d.Name)
	requireJSON(&v, "botProfile", d.BotProfile)
	requireTime(&v, "createdAt", d.CreatedAt)
	requireTime(&v, "updatedAt", d.UpdatedAt)
	return v.err()
}

// Project is a git repository registered under a domain.
type Project struct {
	ID          string          `json:"id"`
	DomainID    string          `json:"domainId"`
	CommonDir   string          `json:"commonDir,omitempty"`
	RootPath    string          `json:"rootPath"`
	Name        string          `json:"name"`
	LeadProfile json.RawMessage `json:"leadProfile,omitempty"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
	LastSeenAt  *time.Time      `json:"lastSeenAt,omitempty"`
}

// Validate returns a *ValidationError describing every invalid project field.
func (p Project) Validate() error {
	var v ValidationError
	requireField(&v, "id", p.ID)
	requireField(&v, "domainId", p.DomainID)
	requireField(&v, "rootPath", p.RootPath)
	requireField(&v, "name", p.Name)
	requireJSON(&v, "leadProfile", p.LeadProfile)
	requireTime(&v, "createdAt", p.CreatedAt)
	requireTime(&v, "updatedAt", p.UpdatedAt)
	return v.err()
}

// Worktree is a git worktree allocated to a project for isolated agent work.
type Worktree struct {
	ProjectID    string     `json:"projectId"`
	WorktreePath string     `json:"worktreePath"`
	BranchName   string     `json:"branchName"`
	GitDir       string     `json:"gitDir,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	LastSeenAt   *time.Time `json:"lastSeenAt,omitempty"`
}

// Validate returns a *ValidationError describing every invalid worktree field.
func (w Worktree) Validate() error {
	var v ValidationError
	requireField(&v, "projectId", w.ProjectID)
	requireField(&v, "worktreePath", w.WorktreePath)
	requireField(&v, "branchName", w.BranchName)
	requireTime(&v, "createdAt", w.CreatedAt)
	return v.err()
}

// WorkKind distinguishes leaf tasks from multi-task plans.
type WorkKind string

const (
	// WorkKindTask is a single unit of work owned by one agent at a time.
	WorkKindTask WorkKind = "task"
	// WorkKindPlan is a parent work item that groups child tasks.
	WorkKindPlan WorkKind = "plan"
)

var workKinds = newEnumSet("kind", WorkKindTask, WorkKindPlan)

// WorkKindValues returns every defined work kind.
func WorkKindValues() []WorkKind { return workKinds.Values() }

// IsValid reports whether k is a defined work kind.
func (k WorkKind) IsValid() bool { return workKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined work kind.
func (k WorkKind) Validate() error { return workKinds.Validate(k) }

// WorkType classifies the intent of a work item.
type WorkType string

const (
	// WorkTypeFeature adds new behaviour.
	WorkTypeFeature WorkType = "feature"
	// WorkTypeBugfix repairs incorrect behaviour.
	WorkTypeBugfix WorkType = "bugfix"
	// WorkTypeRefactor restructures code without changing behaviour.
	WorkTypeRefactor WorkType = "refactor"
	// WorkTypeDocs changes documentation only.
	WorkTypeDocs WorkType = "docs"
	// WorkTypeChore covers maintenance work outside the other types.
	WorkTypeChore WorkType = "chore"
)

var workTypes = newEnumSet("workType", WorkTypeFeature, WorkTypeBugfix, WorkTypeRefactor, WorkTypeDocs, WorkTypeChore)

// WorkTypeValues returns every defined work type.
func WorkTypeValues() []WorkType { return workTypes.Values() }

// IsValid reports whether t is a defined work type.
func (t WorkType) IsValid() bool { return workTypes.IsValid(t) }

// Validate returns a *ValidationError when t is not a defined work type.
func (t WorkType) Validate() error { return workTypes.Validate(t) }

// WorkStatus is the lifecycle state of a work item.
type WorkStatus string

const (
	// WorkStatusOpen marks work that is ready to be claimed.
	WorkStatusOpen WorkStatus = "open"
	// WorkStatusInProgress marks work owned by a running agent.
	WorkStatusInProgress WorkStatus = "in_progress"
	// WorkStatusBlocked marks work waiting on an external decision or dependency.
	WorkStatusBlocked WorkStatus = "blocked"
	// WorkStatusReview marks work waiting for independent review.
	WorkStatusReview WorkStatus = "review"
	// WorkStatusDone marks work that passed review and is closed as completed.
	WorkStatusDone WorkStatus = "done"
	// WorkStatusCancelled marks work that was abandoned without completion.
	WorkStatusCancelled WorkStatus = "cancelled"
)

var workStatuses = newEnumSet("status",
	WorkStatusOpen, WorkStatusInProgress, WorkStatusBlocked, WorkStatusReview, WorkStatusDone, WorkStatusCancelled)

// WorkStatusValues returns every defined work status.
func WorkStatusValues() []WorkStatus { return workStatuses.Values() }

// IsValid reports whether s is a defined work status.
func (s WorkStatus) IsValid() bool { return workStatuses.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined work status.
func (s WorkStatus) Validate() error { return workStatuses.Validate(s) }

// WorkResolution records how a closed work item ended.
type WorkResolution string

const (
	// WorkResolutionCompleted marks work delivered and accepted.
	WorkResolutionCompleted WorkResolution = "completed"
	// WorkResolutionFailed marks work that ended without a deliverable.
	WorkResolutionFailed WorkResolution = "failed"
	// WorkResolutionAbandoned marks work that was dropped on purpose.
	WorkResolutionAbandoned WorkResolution = "abandoned"
)

var workResolutions = newEnumSet("resolution",
	WorkResolutionCompleted, WorkResolutionFailed, WorkResolutionAbandoned)

// WorkResolutionValues returns every defined work resolution.
func WorkResolutionValues() []WorkResolution { return workResolutions.Values() }

// IsValid reports whether r is a defined work resolution.
func (r WorkResolution) IsValid() bool { return workResolutions.IsValid(r) }

// Validate returns a *ValidationError when r is not a defined work resolution.
func (r WorkResolution) Validate() error { return workResolutions.Validate(r) }

// RiskLevel describes the blast radius of a work item and drives review depth.
type RiskLevel string

const (
	// RiskLow covers contained, easily reversible changes.
	RiskLow RiskLevel = "low"
	// RiskMedium covers changes that need a review pass but no escalation.
	RiskMedium RiskLevel = "medium"
	// RiskHigh covers changes that require escalation or extra verification.
	RiskHigh RiskLevel = "high"
)

var riskLevels = newEnumSet("risk", RiskLow, RiskMedium, RiskHigh)

// RiskLevelValues returns every defined risk level.
func RiskLevelValues() []RiskLevel { return riskLevels.Values() }

// IsValid reports whether r is a defined risk level.
func (r RiskLevel) IsValid() bool { return riskLevels.IsValid(r) }

// Validate returns a *ValidationError when r is not a defined risk level.
func (r RiskLevel) Validate() error { return riskLevels.Validate(r) }

// ReviewVerdict is the outcome of an independent review.
type ReviewVerdict string

const (
	// VerdictApprove marks a review that accepts the change.
	VerdictApprove ReviewVerdict = "approve"
	// VerdictConcerns marks a review that accepts with follow-up notes.
	VerdictConcerns ReviewVerdict = "concerns"
	// VerdictReject marks a review that blocks the change.
	VerdictReject ReviewVerdict = "reject"
)

var reviewVerdicts = newEnumSet("verdict", VerdictApprove, VerdictConcerns, VerdictReject)

// ReviewVerdictValues returns every defined review verdict.
func ReviewVerdictValues() []ReviewVerdict { return reviewVerdicts.Values() }

// IsValid reports whether v is a defined review verdict.
func (v ReviewVerdict) IsValid() bool { return reviewVerdicts.IsValid(v) }

// Validate returns a *ValidationError when v is not a defined review verdict.
func (v ReviewVerdict) Validate() error { return reviewVerdicts.Validate(v) }

// ReviewRecord captures the independent review decision recorded on a work item.
type ReviewRecord struct {
	Verdict         ReviewVerdict `json:"verdict"`
	Reviewer        string        `json:"reviewer"`
	Note            string        `json:"note,omitempty"`
	ReviewedAt      time.Time     `json:"reviewedAt"`
	ReviewedVersion int64         `json:"reviewedVersion"`
}

// Validate returns a *ValidationError describing every invalid review field.
func (r ReviewRecord) Validate() error {
	var v ValidationError
	reviewVerdicts.collect(&v, "verdict", r.Verdict)
	requireField(&v, "reviewer", r.Reviewer)
	requireTime(&v, "reviewedAt", r.ReviewedAt)
	requirePositive(&v, "reviewedVersion", r.ReviewedVersion)
	return v.err()
}

// AcceptanceItemResult records whether a single acceptance criterion was met.
type AcceptanceItemResult struct {
	Criterion   string   `json:"criterion"`
	Met         bool     `json:"met"`
	EvidenceIDs []string `json:"evidenceIds,omitempty"`
}

// Validate returns a *ValidationError describing every invalid acceptance result field.
func (a AcceptanceItemResult) Validate() error {
	var v ValidationError
	requireField(&v, "criterion", a.Criterion)
	requireEntries(&v, "evidenceIds", a.EvidenceIDs, false)
	return v.err()
}

// AcceptanceResults is the recorded verdict for the frozen acceptance criteria.
type AcceptanceResults struct {
	RecordedBy string                 `json:"recordedBy"`
	RecordedAt time.Time              `json:"recordedAt"`
	Items      []AcceptanceItemResult `json:"items"`
}

// Validate returns a *ValidationError describing every invalid acceptance results field.
func (a AcceptanceResults) Validate() error {
	var v ValidationError
	requireField(&v, "recordedBy", a.RecordedBy)
	requireTime(&v, "recordedAt", a.RecordedAt)
	if len(a.Items) == 0 {
		v.add("items", "must contain at least one entry")
	}
	for i, item := range a.Items {
		v.absorb(fmt.Sprintf("items[%d]", i), item.Validate())
	}
	return v.err()
}

// WorkItem is the unit of governed work stored in the work_items table.
type WorkItem struct {
	ID                string             `json:"id"`
	ProjectID         string             `json:"projectId"`
	Kind              WorkKind           `json:"kind"`
	WorkType          WorkType           `json:"workType"`
	Title             string             `json:"title"`
	Status            WorkStatus         `json:"status"`
	Resolution        *WorkResolution    `json:"resolution,omitempty"`
	Owner             string             `json:"owner,omitempty"`
	Priority          Priority           `json:"priority"`
	PlanID            string             `json:"planId,omitempty"`
	Objective         string             `json:"objective,omitempty"`
	NonGoals          []string           `json:"nonGoals,omitempty"`
	ContextRefs       []string           `json:"contextRefs,omitempty"`
	ScopePaths        []string           `json:"scopePaths,omitempty"`
	Acceptance        []string           `json:"acceptance,omitempty"`
	AcceptanceFrozen  bool               `json:"acceptanceFrozen"`
	Risk              RiskLevel          `json:"risk"`
	RequireRepro      bool               `json:"requireRepro"`
	WorktreePath      string             `json:"worktreePath,omitempty"`
	BranchName        string             `json:"branchName,omitempty"`
	BaseCommit        string             `json:"baseCommit,omitempty"`
	CompletedCommit   string             `json:"completedCommit,omitempty"`
	WorkerSessionID   string             `json:"workerSessionId,omitempty"`
	LeaseExpiresAt    *time.Time         `json:"leaseExpiresAt,omitempty"`
	MaxVerifyAttempts int64              `json:"maxVerifyAttempts"`
	VerifyAttempts    int64              `json:"verifyAttempts"`
	LastErrorSig      string             `json:"lastErrorSig,omitempty"`
	SameErrorStreak   int64              `json:"sameErrorStreak"`
	Review            *ReviewRecord      `json:"review,omitempty"`
	AcceptanceResults *AcceptanceResults `json:"acceptanceResults,omitempty"`
	Version           int64              `json:"version"`
	CreatedAt         time.Time          `json:"createdAt"`
	UpdatedAt         time.Time          `json:"updatedAt"`
	CreatedBy         string             `json:"createdBy"`
	UpdatedBy         string             `json:"updatedBy"`
}

// Validate returns a *ValidationError describing every invalid work item field.
func (w WorkItem) Validate() error {
	var v ValidationError
	requireField(&v, "id", w.ID)
	requireField(&v, "projectId", w.ProjectID)
	workKinds.collect(&v, "kind", w.Kind)
	workTypes.collect(&v, "workType", w.WorkType)
	requireField(&v, "title", w.Title)
	workStatuses.collect(&v, "status", w.Status)
	if w.Resolution != nil {
		workResolutions.collect(&v, "resolution", *w.Resolution)
	}
	priorities.collect(&v, "priority", w.Priority)
	requireEntries(&v, "nonGoals", w.NonGoals, false)
	requireEntries(&v, "contextRefs", w.ContextRefs, false)
	requireEntries(&v, "scopePaths", w.ScopePaths, false)
	requireEntries(&v, "acceptance", w.Acceptance, false)
	riskLevels.collect(&v, "risk", w.Risk)
	requireNonNegative(&v, "maxVerifyAttempts", w.MaxVerifyAttempts)
	requireNonNegative(&v, "verifyAttempts", w.VerifyAttempts)
	requireNonNegative(&v, "sameErrorStreak", w.SameErrorStreak)
	if w.Review != nil {
		v.absorb("review", w.Review.Validate())
	}
	if w.AcceptanceResults != nil {
		v.absorb("acceptanceResults", w.AcceptanceResults.Validate())
	}
	requirePositive(&v, "version", w.Version)
	requireTime(&v, "createdAt", w.CreatedAt)
	requireTime(&v, "updatedAt", w.UpdatedAt)
	requireField(&v, "createdBy", w.CreatedBy)
	requireField(&v, "updatedBy", w.UpdatedBy)
	return v.err()
}

// EvidenceKind classifies a piece of evidence attached to a work item.
type EvidenceKind string

const (
	// EvidenceCommand is captured command output.
	EvidenceCommand EvidenceKind = "command"
	// EvidenceTest is a test suite run result.
	EvidenceTest EvidenceKind = "test"
	// EvidenceReview is an independent review record.
	EvidenceReview EvidenceKind = "review"
	// EvidenceRuling is a recorded implementation decision.
	EvidenceRuling EvidenceKind = "ruling"
	// EvidenceHandoff is a handoff note left when work stops.
	EvidenceHandoff EvidenceKind = "handoff"
	// EvidenceLink is an external reference such as a pull request URL.
	EvidenceLink EvidenceKind = "link"
	// EvidenceNote is a free-form note.
	EvidenceNote EvidenceKind = "note"
	// EvidenceArtifact is a produced file or build artefact.
	EvidenceArtifact EvidenceKind = "artifact"
)

var evidenceKinds = newEnumSet("kind",
	EvidenceCommand, EvidenceTest, EvidenceReview, EvidenceRuling,
	EvidenceHandoff, EvidenceLink, EvidenceNote, EvidenceArtifact)

// EvidenceKindValues returns every defined evidence kind.
func EvidenceKindValues() []EvidenceKind { return evidenceKinds.Values() }

// IsValid reports whether k is a defined evidence kind.
func (k EvidenceKind) IsValid() bool { return evidenceKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined evidence kind.
func (k EvidenceKind) Validate() error { return evidenceKinds.Validate(k) }

// Evidence is an auditable record attached to a work item.
type Evidence struct {
	ID           string          `json:"id"`
	ProjectID    string          `json:"projectId"`
	WorkID       string          `json:"workId,omitempty"`
	Kind         EvidenceKind    `json:"kind"`
	Actor        string          `json:"actor"`
	ActorModel   string          `json:"actorModel,omitempty"`
	Summary      string          `json:"summary"`
	Command      string          `json:"command,omitempty"`
	Output       string          `json:"output,omitempty"`
	OutputPath   string          `json:"outputPath,omitempty"`
	ExitCode     *int            `json:"exitCode,omitempty"`
	DurationMs   int64           `json:"durationMs"`
	WorktreeHash string          `json:"worktreeHash,omitempty"`
	ServerIssued bool            `json:"serverIssued"`
	DetailsJSON  json.RawMessage `json:"detailsJson,omitempty"`
	CreatedAt    time.Time       `json:"createdAt"`
}

// Validate returns a *ValidationError describing every invalid evidence field.
func (e Evidence) Validate() error {
	var v ValidationError
	requireField(&v, "id", e.ID)
	requireField(&v, "projectId", e.ProjectID)
	evidenceKinds.collect(&v, "kind", e.Kind)
	requireField(&v, "actor", e.Actor)
	requireField(&v, "summary", e.Summary)
	requireNonNegative(&v, "durationMs", e.DurationMs)
	requireJSON(&v, "detailsJson", e.DetailsJSON)
	requireTime(&v, "createdAt", e.CreatedAt)
	return v.err()
}

// RulingCategory classifies a recorded implementation decision.
type RulingCategory string

const (
	// RulingAcceptanceChange changes an acceptance criterion.
	RulingAcceptanceChange RulingCategory = "acceptance-change"
	// RulingDiffHygiene allows a change set that touches out-of-scope files.
	RulingDiffHygiene RulingCategory = "diff-hygiene"
	// RulingScopeOverride widens the declared scope of a work item.
	RulingScopeOverride RulingCategory = "scope-override"
	// RulingReproOverride waives the reproduction evidence requirement.
	RulingReproOverride RulingCategory = "repro-override"
	// RulingContractOverride overrides a frozen module contract.
	RulingContractOverride RulingCategory = "contract-override"
)

var rulingCategories = newEnumSet("category",
	RulingAcceptanceChange, RulingDiffHygiene, RulingScopeOverride,
	RulingReproOverride, RulingContractOverride)

// RulingCategoryValues returns every defined ruling category.
func RulingCategoryValues() []RulingCategory { return rulingCategories.Values() }

// IsValid reports whether c is a defined ruling category.
func (c RulingCategory) IsValid() bool { return rulingCategories.IsValid(c) }

// Validate returns a *ValidationError when c is not a defined ruling category.
func (c RulingCategory) Validate() error { return rulingCategories.Validate(c) }

// Ruling is a decision that overrides a default governance rule, with its rationale.
type Ruling struct {
	Category  RulingCategory `json:"category"`
	Reason    string         `json:"reason"`
	Actor     string         `json:"actor"`
	CreatedAt time.Time      `json:"createdAt"`
}

// Validate returns a *ValidationError describing every invalid ruling field.
func (r Ruling) Validate() error {
	var v ValidationError
	rulingCategories.collect(&v, "category", r.Category)
	requireField(&v, "reason", r.Reason)
	requireField(&v, "actor", r.Actor)
	requireTime(&v, "createdAt", r.CreatedAt)
	return v.err()
}

// KnowledgeLayer selects the visibility scope of a knowledge entry.
type KnowledgeLayer string

const (
	// KnowledgeLayerGlobal is visible to every domain.
	KnowledgeLayerGlobal KnowledgeLayer = "global"
	// KnowledgeLayerDomain is visible inside one domain.
	KnowledgeLayerDomain KnowledgeLayer = "domain"
	// KnowledgeLayerProject is visible inside one project.
	KnowledgeLayerProject KnowledgeLayer = "project"
)

var knowledgeLayers = newEnumSet("layer",
	KnowledgeLayerGlobal, KnowledgeLayerDomain, KnowledgeLayerProject)

// KnowledgeLayerValues returns every defined knowledge layer.
func KnowledgeLayerValues() []KnowledgeLayer { return knowledgeLayers.Values() }

// IsValid reports whether l is a defined knowledge layer.
func (l KnowledgeLayer) IsValid() bool { return knowledgeLayers.IsValid(l) }

// Validate returns a *ValidationError when l is not a defined knowledge layer.
func (l KnowledgeLayer) Validate() error { return knowledgeLayers.Validate(l) }

// KnowledgeKind distinguishes long-term memory from skills and documents.
type KnowledgeKind string

const (
	// KnowledgeKindMemory is a durable insight stored by agents.
	KnowledgeKindMemory KnowledgeKind = "memory"
	// KnowledgeKindSkill is a loadable agent skill.
	KnowledgeKindSkill KnowledgeKind = "skill"
	// KnowledgeKindDocument is a referenced document.
	KnowledgeKindDocument KnowledgeKind = "document"
)

var knowledgeKinds = newEnumSet("kind",
	KnowledgeKindMemory, KnowledgeKindSkill, KnowledgeKindDocument)

// KnowledgeKindValues returns every defined knowledge kind.
func KnowledgeKindValues() []KnowledgeKind { return knowledgeKinds.Values() }

// IsValid reports whether k is a defined knowledge kind.
func (k KnowledgeKind) IsValid() bool { return knowledgeKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined knowledge kind.
func (k KnowledgeKind) Validate() error { return knowledgeKinds.Validate(k) }

// KnowledgeType classifies the content of a knowledge entry.
type KnowledgeType string

const (
	// KnowledgeDecision records a settled design or process decision.
	KnowledgeDecision KnowledgeType = "decision"
	// KnowledgeReference records reference material.
	KnowledgeReference KnowledgeType = "reference"
	// KnowledgeLesson records something learned from past work.
	KnowledgeLesson KnowledgeType = "lesson"
	// KnowledgePitfall records a trap that should be avoided.
	KnowledgePitfall KnowledgeType = "pitfall"
	// KnowledgePreference records a user or team preference.
	KnowledgePreference KnowledgeType = "preference"
	// KnowledgeDocument records a longer document body.
	KnowledgeDocument KnowledgeType = "document"
)

var knowledgeTypes = newEnumSet("type",
	KnowledgeDecision, KnowledgeReference, KnowledgeLesson,
	KnowledgePitfall, KnowledgePreference, KnowledgeDocument)

// KnowledgeTypeValues returns every defined knowledge type.
func KnowledgeTypeValues() []KnowledgeType { return knowledgeTypes.Values() }

// IsValid reports whether t is a defined knowledge type.
func (t KnowledgeType) IsValid() bool { return knowledgeTypes.IsValid(t) }

// Validate returns a *ValidationError when t is not a defined knowledge type.
func (t KnowledgeType) Validate() error { return knowledgeTypes.Validate(t) }

// KnowledgeStatus is the lifecycle state of a knowledge entry.
type KnowledgeStatus string

const (
	// KnowledgeStatusActive marks an entry that agents can read.
	KnowledgeStatusActive KnowledgeStatus = "active"
	// KnowledgeStatusRetired marks an entry kept only for history.
	KnowledgeStatusRetired KnowledgeStatus = "retired"
)

var knowledgeStatuses = newEnumSet("status",
	KnowledgeStatusActive, KnowledgeStatusRetired)

// KnowledgeStatusValues returns every defined knowledge status.
func KnowledgeStatusValues() []KnowledgeStatus { return knowledgeStatuses.Values() }

// IsValid reports whether s is a defined knowledge status.
func (s KnowledgeStatus) IsValid() bool { return knowledgeStatuses.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined knowledge status.
func (s KnowledgeStatus) Validate() error { return knowledgeStatuses.Validate(s) }

// KnowledgeEntry is a versioned memory, skill, or document owned by a layer.
type KnowledgeEntry struct {
	ID             int64           `json:"id"`
	KnowledgeID    string          `json:"knowledgeId"`
	Layer          KnowledgeLayer  `json:"layer"`
	DomainID       string          `json:"domainId,omitempty"`
	ProjectID      string          `json:"projectId,omitempty"`
	Kind           KnowledgeKind   `json:"kind"`
	Type           KnowledgeType   `json:"type"`
	Title          string          `json:"title"`
	Description    string          `json:"description,omitempty"`
	Body           string          `json:"body,omitempty"`
	ScopePaths     []string        `json:"scopePaths,omitempty"`
	Tags           []string        `json:"tags,omitempty"`
	Pinned         bool            `json:"pinned"`
	Status         KnowledgeStatus `json:"status"`
	CurrentVersion int64           `json:"currentVersion"`
	CreatedAt      time.Time       `json:"createdAt"`
	UpdatedAt      time.Time       `json:"updatedAt"`
	CreatedBy      string          `json:"createdBy"`
	UpdatedBy      string          `json:"updatedBy"`
}

// Validate returns a *ValidationError describing every invalid knowledge entry field.
// A domain-layer entry must carry a domain id and a project-layer entry must carry
// a project id, so that layer visibility stays coherent.
func (e KnowledgeEntry) Validate() error {
	var v ValidationError
	requirePositive(&v, "id", e.ID)
	requireField(&v, "knowledgeId", e.KnowledgeID)
	knowledgeLayers.collect(&v, "layer", e.Layer)
	switch e.Layer {
	case KnowledgeLayerDomain:
		requireField(&v, "domainId", e.DomainID)
	case KnowledgeLayerProject:
		requireField(&v, "projectId", e.ProjectID)
	}
	knowledgeKinds.collect(&v, "kind", e.Kind)
	knowledgeTypes.collect(&v, "type", e.Type)
	requireField(&v, "title", e.Title)
	requireEntries(&v, "scopePaths", e.ScopePaths, false)
	requireEntries(&v, "tags", e.Tags, false)
	knowledgeStatuses.collect(&v, "status", e.Status)
	requirePositive(&v, "currentVersion", e.CurrentVersion)
	requireTime(&v, "createdAt", e.CreatedAt)
	requireTime(&v, "updatedAt", e.UpdatedAt)
	requireField(&v, "createdBy", e.CreatedBy)
	requireField(&v, "updatedBy", e.UpdatedBy)
	return v.err()
}

// SignalScope selects the visibility scope of a captured signal.
type SignalScope string

const (
	// SignalScopeGlobal is visible to every domain.
	SignalScopeGlobal SignalScope = "global"
	// SignalScopeDomain is visible inside one domain.
	SignalScopeDomain SignalScope = "domain"
	// SignalScopeProject is visible inside one project.
	SignalScopeProject SignalScope = "project"
)

var signalScopes = newEnumSet("scope",
	SignalScopeGlobal, SignalScopeDomain, SignalScopeProject)

// SignalScopeValues returns every defined signal scope.
func SignalScopeValues() []SignalScope { return signalScopes.Values() }

// IsValid reports whether s is a defined signal scope.
func (s SignalScope) IsValid() bool { return signalScopes.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined signal scope.
func (s SignalScope) Validate() error { return signalScopes.Validate(s) }

// SignalStatus is the triage state of a signal.
type SignalStatus string

const (
	// SignalStatusOpen marks a signal that was not triaged yet.
	SignalStatusOpen SignalStatus = "open"
	// SignalStatusTriaged marks a signal that was reviewed but not accepted.
	SignalStatusTriaged SignalStatus = "triaged"
	// SignalStatusAccepted marks a signal that was turned into follow-up work.
	SignalStatusAccepted SignalStatus = "accepted"
	// SignalStatusDismissed marks a signal that was intentionally ignored.
	SignalStatusDismissed SignalStatus = "dismissed"
)

var signalStatuses = newEnumSet("status",
	SignalStatusOpen, SignalStatusTriaged, SignalStatusAccepted, SignalStatusDismissed)

// SignalStatusValues returns every defined signal status.
func SignalStatusValues() []SignalStatus { return signalStatuses.Values() }

// IsValid reports whether s is a defined signal status.
func (s SignalStatus) IsValid() bool { return signalStatuses.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined signal status.
func (s SignalStatus) Validate() error { return signalStatuses.Validate(s) }

// SignalSeverity ranks how urgent a signal is.
type SignalSeverity string

const (
	// SignalSeverityInfo marks informational feedback.
	SignalSeverityInfo SignalSeverity = "info"
	// SignalSeverityWarning marks feedback that should be reviewed soon.
	SignalSeverityWarning SignalSeverity = "warning"
	// SignalSeverityError marks feedback caused by a failure.
	SignalSeverityError SignalSeverity = "error"
)

var signalSeverities = newEnumSet("severity",
	SignalSeverityInfo, SignalSeverityWarning, SignalSeverityError)

// SignalSeverityValues returns every defined signal severity.
func SignalSeverityValues() []SignalSeverity { return signalSeverities.Values() }

// IsValid reports whether s is a defined signal severity.
func (s SignalSeverity) IsValid() bool { return signalSeverities.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined signal severity.
func (s SignalSeverity) Validate() error { return signalSeverities.Validate(s) }

// SignalKind classifies the origin of a signal.
type SignalKind string

const (
	// SignalKindCorrection records a user correction of agent behaviour.
	SignalKindCorrection SignalKind = "correction"
	// SignalKindFailure records an observed failure.
	SignalKindFailure SignalKind = "failure"
	// SignalKindFix records a fix applied after a failure.
	SignalKindFix SignalKind = "fix"
	// SignalKindReviewReject records a rejected review.
	SignalKindReviewReject SignalKind = "review-reject"
	// SignalKindLesson records a lesson learned.
	SignalKindLesson SignalKind = "lesson"
	// SignalKindOther covers signals outside the other kinds.
	SignalKindOther SignalKind = "other"
)

var signalKinds = newEnumSet("kind",
	SignalKindCorrection, SignalKindFailure, SignalKindFix,
	SignalKindReviewReject, SignalKindLesson, SignalKindOther)

// SignalKindValues returns every defined signal kind.
func SignalKindValues() []SignalKind { return signalKinds.Values() }

// IsValid reports whether k is a defined signal kind.
func (k SignalKind) IsValid() bool { return signalKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined signal kind.
func (k SignalKind) Validate() error { return signalKinds.Validate(k) }

// MaxSignalContentRunes is the maximum length of a signal body, counted in runes.
const MaxSignalContentRunes = 2000

// Signal is a short piece of feedback captured for later triage and learning.
type Signal struct {
	ID        string         `json:"id"`
	Scope     SignalScope    `json:"scope"`
	DomainID  string         `json:"domainId,omitempty"`
	ProjectID string         `json:"projectId,omitempty"`
	Kind      SignalKind     `json:"kind"`
	Content   string         `json:"content"`
	Status    SignalStatus   `json:"status"`
	Severity  SignalSeverity `json:"severity"`
	WorkID    string         `json:"workId,omitempty"`
	Actor     string         `json:"actor,omitempty"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
}

// Validate returns a *ValidationError describing every invalid signal field.
// A domain-scoped signal must carry a domain id and a project-scoped signal must
// carry a project id, and the content may not exceed MaxSignalContentRunes.
func (s Signal) Validate() error {
	var v ValidationError
	requireField(&v, "id", s.ID)
	signalScopes.collect(&v, "scope", s.Scope)
	switch s.Scope {
	case SignalScopeDomain:
		requireField(&v, "domainId", s.DomainID)
	case SignalScopeProject:
		requireField(&v, "projectId", s.ProjectID)
	}
	signalKinds.collect(&v, "kind", s.Kind)
	if len(s.Content) == 0 {
		v.add("content", "is required")
	} else if runes := utf8.RuneCountInString(s.Content); runes > MaxSignalContentRunes {
		v.add("content", fmt.Sprintf("must be at most %d runes (got %d)", MaxSignalContentRunes, runes))
	}
	signalStatuses.collect(&v, "status", s.Status)
	signalSeverities.collect(&v, "severity", s.Severity)
	requireTime(&v, "createdAt", s.CreatedAt)
	requireTime(&v, "updatedAt", s.UpdatedAt)
	return v.err()
}

// ApprovalKind describes the decision a human is asked to make.
type ApprovalKind string

const (
	// ApprovalPlanEscalation asks to approve or reject a proposed plan.
	ApprovalPlanEscalation ApprovalKind = "plan_escalation"
	// ApprovalPRMerge asks to merge a reviewed pull request.
	ApprovalPRMerge ApprovalKind = "pr_merge"
	// ApprovalPermissionRequest asks to grant a gated tool permission.
	ApprovalPermissionRequest ApprovalKind = "permission_request"
	// ApprovalLoopBreaker asks a human to unblock a looping agent.
	ApprovalLoopBreaker ApprovalKind = "loop_breaker"
	// ApprovalBudgetExceeded asks to continue work past a usage budget.
	ApprovalBudgetExceeded ApprovalKind = "budget_exceeded"
)

var approvalKinds = newEnumSet("kind",
	ApprovalPlanEscalation, ApprovalPRMerge, ApprovalPermissionRequest,
	ApprovalLoopBreaker, ApprovalBudgetExceeded)

// ApprovalKindValues returns every defined approval kind.
func ApprovalKindValues() []ApprovalKind { return approvalKinds.Values() }

// IsValid reports whether k is a defined approval kind.
func (k ApprovalKind) IsValid() bool { return approvalKinds.IsValid(k) }

// Validate returns a *ValidationError when k is not a defined approval kind.
func (k ApprovalKind) Validate() error { return approvalKinds.Validate(k) }

// ApprovalStatus is the lifecycle state of an approval card.
type ApprovalStatus string

const (
	// ApprovalStatusPending marks a card that still waits for a decision.
	ApprovalStatusPending ApprovalStatus = "pending"
	// ApprovalStatusApproved marks a card that was accepted.
	ApprovalStatusApproved ApprovalStatus = "approved"
	// ApprovalStatusRejected marks a card that was declined.
	ApprovalStatusRejected ApprovalStatus = "rejected"
	// ApprovalStatusCancelled marks a card withdrawn by the requester.
	ApprovalStatusCancelled ApprovalStatus = "cancelled"
	// ApprovalStatusExpired marks a card that timed out before a decision.
	ApprovalStatusExpired ApprovalStatus = "expired"
)

var approvalStatuses = newEnumSet("status",
	ApprovalStatusPending, ApprovalStatusApproved, ApprovalStatusRejected,
	ApprovalStatusCancelled, ApprovalStatusExpired)

// ApprovalStatusValues returns every defined approval status.
func ApprovalStatusValues() []ApprovalStatus { return approvalStatuses.Values() }

// IsValid reports whether s is a defined approval status.
func (s ApprovalStatus) IsValid() bool { return approvalStatuses.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined approval status.
func (s ApprovalStatus) Validate() error { return approvalStatuses.Validate(s) }

// ApprovalActionStyle selects the visual weight of an approval action button.
type ApprovalActionStyle string

const (
	// ApprovalActionPrimary is the recommended action.
	ApprovalActionPrimary ApprovalActionStyle = "primary"
	// ApprovalActionDanger is a destructive or blocking action.
	ApprovalActionDanger ApprovalActionStyle = "danger"
	// ApprovalActionSecondary is a neutral alternative action.
	ApprovalActionSecondary ApprovalActionStyle = "secondary"
)

var approvalActionStyles = newEnumSet("style",
	ApprovalActionPrimary, ApprovalActionDanger, ApprovalActionSecondary)

// ApprovalActionStyleValues returns every defined approval action style.
func ApprovalActionStyleValues() []ApprovalActionStyle { return approvalActionStyles.Values() }

// IsValid reports whether s is a defined approval action style.
func (s ApprovalActionStyle) IsValid() bool { return approvalActionStyles.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined approval action style.
func (s ApprovalActionStyle) Validate() error { return approvalActionStyles.Validate(s) }

// ApprovalAction is one selectable choice on an approval card.
type ApprovalAction struct {
	ID    string              `json:"id"`
	Label string              `json:"label"`
	Style ApprovalActionStyle `json:"style"`
}

// Validate returns a *ValidationError describing every invalid approval action field.
func (a ApprovalAction) Validate() error {
	var v ValidationError
	requireField(&v, "id", a.ID)
	requireField(&v, "label", a.Label)
	approvalActionStyles.collect(&v, "style", a.Style)
	return v.err()
}

// ApprovalCard is a human-in-the-loop decision request.
type ApprovalCard struct {
	ID             string           `json:"id"`
	Kind           ApprovalKind     `json:"kind"`
	Status         ApprovalStatus   `json:"status"`
	DomainID       string           `json:"domainId,omitempty"`
	ProjectID      string           `json:"projectId,omitempty"`
	WorkID         string           `json:"workId,omitempty"`
	Title          string           `json:"title"`
	Summary        string           `json:"summary,omitempty"`
	DiffURL        string           `json:"diffUrl,omitempty"`
	Score          *float64         `json:"score,omitempty"`
	Actions        []ApprovalAction `json:"actions,omitempty"`
	CreatedBy      string           `json:"createdBy"`
	ResolvedBy     string           `json:"resolvedBy,omitempty"`
	ResolvedAction string           `json:"resolvedAction,omitempty"`
	CreatedAt      time.Time        `json:"createdAt"`
	ExpiresAt      *time.Time       `json:"expiresAt,omitempty"`
	ResolvedAt     *time.Time       `json:"resolvedAt,omitempty"`
}

// Validate returns a *ValidationError describing every invalid approval card field.
// A pending card must not be resolved yet, and a resolved card must carry a
// resolution timestamp.
func (c ApprovalCard) Validate() error {
	var v ValidationError
	requireField(&v, "id", c.ID)
	approvalKinds.collect(&v, "kind", c.Kind)
	approvalStatuses.collect(&v, "status", c.Status)
	requireField(&v, "title", c.Title)
	if c.Score != nil {
		requireFinite(&v, "score", *c.Score)
	}
	for i, action := range c.Actions {
		v.absorb(fmt.Sprintf("actions[%d]", i), action.Validate())
	}
	requireField(&v, "createdBy", c.CreatedBy)
	requireTime(&v, "createdAt", c.CreatedAt)
	if c.Status == ApprovalStatusPending && c.ResolvedAt != nil {
		v.add("resolvedAt", "must be empty while the card is pending")
	}
	if c.Status != ApprovalStatusPending && c.Status.IsValid() && c.ResolvedAt == nil {
		v.add("resolvedAt", "is required once the card is no longer pending")
	}
	if !c.CreatedAt.IsZero() && c.ResolvedAt != nil {
		requireNotBefore(&v, "resolvedAt", c.CreatedAt, *c.ResolvedAt)
	}
	return v.err()
}

// requireJSON records a violation when raw is non-empty and not valid JSON.
func requireJSON(v *ValidationError, field string, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	if !json.Valid(raw) {
		v.add(field, "must contain valid JSON")
	}
}
