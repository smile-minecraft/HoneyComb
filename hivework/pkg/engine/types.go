package engine

import (
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/hivework/internal/work"
	"github.com/smile-minecraft/HoneyComb/hivework/pkg/eval"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Domain is an assistant domain that owns projects and bot profiles.
type Domain struct {
	ID          string    `json:"id"`
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	BotProfile  string    `json:"botProfile,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Project is a git repository registered under a domain.
type Project struct {
	ID          string    `json:"id"`
	DomainID    string    `json:"domainId"`
	CommonDir   string    `json:"commonDir,omitempty"`
	RootPath    string    `json:"rootPath"`
	Name        string    `json:"name"`
	LeadProfile string    `json:"leadProfile,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	LastSeenAt  time.Time `json:"lastSeenAt"`
}

// Worktree is a git worktree allocated to a project.
type Worktree struct {
	ProjectID    string    `json:"projectId"`
	WorktreePath string    `json:"worktreePath"`
	BranchName   string    `json:"branchName,omitempty"`
	GitDir       string    `json:"gitDir,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	LastSeenAt   time.Time `json:"lastSeenAt"`
}

// AcceptanceResult records the outcome of one acceptance criterion.
type AcceptanceResult struct {
	Item       string `json:"item"`
	Status     string `json:"status"`
	EvidenceID string `json:"evidenceId,omitempty"`
	Note       string `json:"note,omitempty"`
}

// Evidence is one row of a work item's evidence log.
type Evidence struct {
	EvidenceID   string         `json:"evidenceId"`
	ProjectID    string         `json:"projectId"`
	WorkID       string         `json:"workId"`
	Kind         string         `json:"kind"`
	Actor        string         `json:"actor"`
	ActorModel   string         `json:"actorModel,omitempty"`
	Summary      string         `json:"summary,omitempty"`
	Command      string         `json:"command,omitempty"`
	Output       string         `json:"output,omitempty"`
	OutputPath   string         `json:"outputPath,omitempty"`
	ExitCode     *int           `json:"exitCode,omitempty"`
	DurationMS   *int           `json:"durationMs,omitempty"`
	WorktreeHash string         `json:"worktreeHash,omitempty"`
	ServerIssued bool           `json:"serverIssued"`
	Details      map[string]any `json:"details,omitempty"`
	CreatedAt    time.Time      `json:"createdAt"`
}

// EvidenceInput describes an evidence row supplied by a caller. Only a server
// issued verification run marks evidence as server issued.
type EvidenceInput struct {
	Kind       string         `json:"kind"`
	Actor      string         `json:"actor,omitempty"`
	ActorModel string         `json:"actorModel,omitempty"`
	Summary    string         `json:"summary,omitempty"`
	Command    string         `json:"command,omitempty"`
	Output     string         `json:"output,omitempty"`
	OutputPath string         `json:"outputPath,omitempty"`
	ExitCode   *int           `json:"exitCode,omitempty"`
	Details    map[string]any `json:"details,omitempty"`
}

// Work is one work item together with its dependency edges.
type Work struct {
	WorkID            string             `json:"workId"`
	ProjectID         string             `json:"projectId"`
	Kind              string             `json:"kind"`
	WorkType          string             `json:"workType"`
	Title             string             `json:"title"`
	Status            string             `json:"status"`
	Resolution        string             `json:"resolution,omitempty"`
	Owner             string             `json:"owner,omitempty"`
	Priority          string             `json:"priority"`
	ParentID          string             `json:"parentId,omitempty"`
	Objective         string             `json:"objective,omitempty"`
	NonGoals          []string           `json:"nonGoals"`
	ContextRefs       []string           `json:"contextRefs"`
	ScopePaths        []string           `json:"scopePaths"`
	Acceptance        []string           `json:"acceptance"`
	AcceptanceFrozen  bool               `json:"acceptanceFrozen"`
	Risk              string             `json:"risk,omitempty"`
	RequireRepro      bool               `json:"requireRepro"`
	WorktreePath      string             `json:"worktreePath,omitempty"`
	BranchName        string             `json:"branchName,omitempty"`
	BaseCommit        string             `json:"baseCommit,omitempty"`
	CompletedCommit   string             `json:"completedCommit,omitempty"`
	WorkerSessionID   string             `json:"workerSessionId,omitempty"`
	LeaseExpiresAt    *time.Time         `json:"leaseExpiresAt,omitempty"`
	MaxVerifyAttempts *int               `json:"maxVerifyAttempts,omitempty"`
	VerifyAttempts    int                `json:"verifyAttempts"`
	LastErrorSig      string             `json:"lastErrorSig,omitempty"`
	SameErrorStreak   int                `json:"sameErrorStreak"`
	ReviewVerdict     string             `json:"reviewVerdict,omitempty"`
	ReviewedBy        string             `json:"reviewedBy,omitempty"`
	ReviewedVersion   int                `json:"reviewedVersion"`
	AcceptanceResults []AcceptanceResult `json:"acceptanceResults"`
	Version           int                `json:"version"`
	CreatedAt         time.Time          `json:"createdAt"`
	UpdatedAt         time.Time          `json:"updatedAt"`
	CreatedBy         string             `json:"createdBy,omitempty"`
	UpdatedBy         string             `json:"updatedBy,omitempty"`
	DependsOn         []string           `json:"dependsOn"`
}

// WorkDetail bundles a work item with its dependency edges and evidence.
type WorkDetail struct {
	Work       Work       `json:"work"`
	DependsOn  []string   `json:"dependsOn"`
	Dependents []string   `json:"dependents"`
	Evidence   []Evidence `json:"evidence"`
}

// EnsureDomainInput describes a domain to create or update. The domain id is
// derived from the slug when omitted.
type EnsureDomainInput struct {
	DomainID    string `json:"id,omitempty"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	BotProfile  string `json:"botProfile,omitempty"`
}

// RegisterProjectInput describes a project registration.
type RegisterProjectInput struct {
	ProjectID   string `json:"id,omitempty"`
	DomainID    string `json:"domainId"`
	CommonDir   string `json:"commonDir"`
	RootPath    string `json:"rootPath"`
	Name        string `json:"name"`
	LeadProfile string `json:"leadProfile,omitempty"`
}

// RemoveProjectInput identifies a project to unregister from the database.
// Removing a project never touches any files or directories on disk.
type RemoveProjectInput struct {
	ProjectID string `json:"id"`
}

// RegisterWorktreeInput describes a worktree registered for a project.
type RegisterWorktreeInput struct {
	ProjectID    string `json:"projectId"`
	WorktreePath string `json:"worktreePath"`
	BranchName   string `json:"branchName,omitempty"`
	GitDir       string `json:"gitDir,omitempty"`
}

// CreateWorkInput describes a new work item.
type CreateWorkInput struct {
	WorkID            string   `json:"workId,omitempty"`
	ProjectID         string   `json:"projectId"`
	Kind              string   `json:"kind,omitempty"`
	WorkType          string   `json:"workType,omitempty"`
	Title             string   `json:"title"`
	Objective         string   `json:"objective,omitempty"`
	NonGoals          []string `json:"nonGoals,omitempty"`
	ContextRefs       []string `json:"contextRefs,omitempty"`
	ScopePaths        []string `json:"scopePaths,omitempty"`
	Acceptance        []string `json:"acceptance,omitempty"`
	Risk              string   `json:"risk,omitempty"`
	Priority          string   `json:"priority,omitempty"`
	ParentID          string   `json:"parentId,omitempty"`
	RequireRepro      *bool    `json:"requireRepro,omitempty"`
	MaxVerifyAttempts *int     `json:"maxVerifyAttempts,omitempty"`
	BaseCommit        string   `json:"baseCommit,omitempty"`
	DependsOn         []string `json:"dependsOn,omitempty"`
	Actor             string   `json:"actor"`
}

// ListWorkInput filters ListWork.
type ListWorkInput struct {
	Offset    int      `json:"offset,omitempty"`
	ProjectID string   `json:"projectId,omitempty"`
	ParentID  string   `json:"parentId,omitempty"`
	Owner     string   `json:"owner,omitempty"`
	Statuses  []string `json:"statuses,omitempty"`
	Limit     int      `json:"limit,omitempty"`
}

// UpdateWorkInput is a partially applied update. Pointer fields distinguish
// "not provided" from "set to the zero value".
type UpdateWorkInput struct {
	WorkID          string `json:"workId"`
	ExpectedVersion int    `json:"expectedVersion"`
	Actor           string `json:"actor"`

	Title             *string   `json:"title,omitempty"`
	Objective         *string   `json:"objective,omitempty"`
	NonGoals          *[]string `json:"nonGoals,omitempty"`
	ContextRefs       *[]string `json:"contextRefs,omitempty"`
	ScopePaths        *[]string `json:"scopePaths,omitempty"`
	Acceptance        *[]string `json:"acceptance,omitempty"`
	Risk              *string   `json:"risk,omitempty"`
	Priority          *string   `json:"priority,omitempty"`
	WorkType          *string   `json:"workType,omitempty"`
	RequireRepro      *bool     `json:"requireRepro,omitempty"`
	MaxVerifyAttempts *int      `json:"maxVerifyAttempts,omitempty"`
	Status            *string   `json:"status,omitempty"`
	Resolution        *string   `json:"resolution,omitempty"`
	Owner             *string   `json:"owner,omitempty"`
	WorktreePath      *string   `json:"worktreePath,omitempty"`
	BranchName        *string   `json:"branchName,omitempty"`
	WorkerSessionID   *string   `json:"workerSessionId,omitempty"`
	LeaseTTLSeconds   *int      `json:"leaseTtlSeconds,omitempty"`

	Takeover          bool            `json:"takeover,omitempty"`
	RefreshBaseCommit bool            `json:"refreshBaseCommit,omitempty"`
	Evidence          []EvidenceInput `json:"evidence,omitempty"`
	AddDependsOn      []string        `json:"addDependsOn,omitempty"`
	RemoveDependsOn   []string        `json:"removeDependsOn,omitempty"`
}

// RefreshBaseInput requests a base commit refresh.
type RefreshBaseInput struct {
	WorkID          string `json:"workId"`
	ExpectedVersion int    `json:"expectedVersion"`
	Actor           string `json:"actor"`
}

// ReadyWorkInput filters ReadyWork.
type ReadyWorkInput struct {
	ProjectID          string `json:"projectId,omitempty"`
	ParentID           string `json:"parentId,omitempty"`
	Limit              int    `json:"limit,omitempty"`
	ExcludeConflicting bool   `json:"excludeConflicting,omitempty"`
	DisjointBatch      bool   `json:"disjointBatch,omitempty"`
}

// LeaseRef names a work item whose lease has expired and can be taken over.
type LeaseRef struct {
	WorkID         string    `json:"workId"`
	Owner          string    `json:"owner,omitempty"`
	LeaseExpiresAt time.Time `json:"leaseExpiresAt"`
}

// ExcludedWork names a ready candidate that was withheld and explains why.
type ExcludedWork struct {
	WorkID            string   `json:"workId"`
	Reason            string   `json:"reason"`
	ConflictingWorkID string   `json:"conflictingWorkId,omitempty"`
	ConflictingOwner  string   `json:"conflictingOwner,omitempty"`
	ScopePattern      string   `json:"scopePattern,omitempty"`
	ConflictPattern   string   `json:"conflictPattern,omitempty"`
	Cycle             []string `json:"cycle,omitempty"`
}

// ReadyResult answers a dispatch poll.
type ReadyResult struct {
	Ready         []Work         `json:"ready"`
	Batch         []Work         `json:"batch"`
	Excluded      []ExcludedWork `json:"excluded"`
	ExpiredLeases []LeaseRef     `json:"expiredLeases"`
	Cycles        [][]string     `json:"cycles"`
}

// VerifyRunInput requests a server side verification run.
type VerifyRunInput struct {
	WorkID          string        `json:"workId"`
	ExpectedVersion int           `json:"expectedVersion"`
	Actor           string        `json:"actor"`
	Kind            string        `json:"kind,omitempty"`
	Summary         string        `json:"summary,omitempty"`
	Contracts       []string      `json:"contracts,omitempty"`
	Timeout         time.Duration `json:"timeout,omitempty"`
	WorktreePath    string        `json:"worktreePath,omitempty"`
}

// ContractOutcome records the result of one contract command.
type ContractOutcome struct {
	ID       string        `json:"id"`
	Command  string        `json:"command"`
	ExitCode int           `json:"exitCode"`
	Duration time.Duration `json:"duration"`
	TimedOut bool          `json:"timedOut"`
}

// VerifyRunResult reports what a verification run recorded.
type VerifyRunResult struct {
	Work               Work              `json:"work"`
	Evidence           Evidence          `json:"evidence"`
	ContractIDs        []string          `json:"contractIds"`
	WorktreeHash       string            `json:"worktreeHash"`
	Passed             bool              `json:"passed"`
	ExitCode           int               `json:"exitCode"`
	LoopBreakerTripped bool              `json:"loopBreakerTripped"`
	Outcomes           []ContractOutcome `json:"outcomes"`
}

// ReviewWorkInput carries one reviewer verdict.
type ReviewWorkInput struct {
	WorkID          string          `json:"workId"`
	ExpectedVersion int             `json:"expectedVersion"`
	Reviewer        string          `json:"reviewer"`
	Verdict         string          `json:"verdict"`
	Summary         string          `json:"summary,omitempty"`
	Evidence        []EvidenceInput `json:"evidence,omitempty"`
}

// ReviewResult reports the recorded verdict and rejection streak.
type ReviewResult struct {
	Work         Work     `json:"work"`
	Evidence     Evidence `json:"evidence"`
	Verdict      string   `json:"verdict"`
	RejectStreak int      `json:"rejectStreak"`
	Escalated    bool     `json:"escalated"`
}

// CompleteWorkInput closes out a reviewed work item.
type CompleteWorkInput struct {
	WorkID            string             `json:"workId"`
	ExpectedVersion   int                `json:"expectedVersion"`
	Actor             string             `json:"actor"`
	CompletedCommit   string             `json:"completedCommit"`
	Resolution        string             `json:"resolution,omitempty"`
	AcceptanceResults []AcceptanceResult `json:"acceptanceResults,omitempty"`
}

// ReportCompletionInput carries the structured completion report a dispatched
// run posts for one work item.
type ReportCompletionInput struct {
	WorkID          string                    `json:"workId"`
	ExpectedVersion int                       `json:"expectedVersion"`
	Actor           string                    `json:"actor"`
	Report          protocol.CompletionReport `json:"report"`
}

// ReportCompletionResult is what the server recorded for one completion report.
type ReportCompletionResult struct {
	Work     Work                      `json:"work"`
	Evidence Evidence                  `json:"evidence"`
	Report   protocol.CompletionReport `json:"report"`
}

// KnowledgeSearchInput describes a hybrid memory search. Text feeds the BM25
// channel and QueryVector feeds the cosine channel; either may be omitted.
type KnowledgeSearchInput struct {
	Text           string                   `json:"text,omitempty"`
	QueryVector    []float32                `json:"queryVector,omitempty"`
	MinVectorScore float64                  `json:"minVectorScore,omitempty"`
	Limit          int                      `json:"limit,omitempty"`
	RRFK           int                      `json:"rrfK,omitempty"`
	Layer          protocol.KnowledgeLayer  `json:"layer,omitempty"`
	DomainID       string                   `json:"domainId,omitempty"`
	ProjectID      string                   `json:"projectId,omitempty"`
	Inherit        bool                     `json:"inherit,omitempty"`
	Kinds          []protocol.KnowledgeKind `json:"kinds,omitempty"`
	Types          []protocol.KnowledgeType `json:"types,omitempty"`
	Tags           []string                 `json:"tags,omitempty"`
	IncludeRetired bool                     `json:"includeRetired,omitempty"`
}

// KnowledgeHit is one ranked entry together with the evidence of how it was
// found. A zero FTSRank or VectorRank means the channel did not return it.
type KnowledgeHit struct {
	Entry       protocol.KnowledgeEntry `json:"entry"`
	Score       float64                 `json:"score"`
	FTSRank     int                     `json:"ftsRank,omitempty"`
	BM25        float64                 `json:"bm25,omitempty"`
	VectorRank  int                     `json:"vectorRank,omitempty"`
	VectorScore float32                 `json:"vectorScore,omitempty"`
}

// KnowledgeRevision is one recorded version of a memory entry.
type KnowledgeRevision struct {
	EntryID     int64     `json:"entryId"`
	Version     int64     `json:"version"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Body        string    `json:"body,omitempty"`
	ScopePaths  []string  `json:"scopePaths"`
	Tags        []string  `json:"tags"`
	UpdatedBy   string    `json:"updatedBy,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
}

// SignalListInput filters ListSignals.
type SignalListInput struct {
	Scope      protocol.SignalScope      `json:"scope,omitempty"`
	DomainID   string                    `json:"domainId,omitempty"`
	ProjectID  string                    `json:"projectId,omitempty"`
	Inherit    bool                      `json:"inherit,omitempty"`
	Statuses   []protocol.SignalStatus   `json:"statuses,omitempty"`
	Kinds      []protocol.SignalKind     `json:"kinds,omitempty"`
	Severities []protocol.SignalSeverity `json:"severities,omitempty"`
	WorkID     string                    `json:"workId,omitempty"`
	Limit      int                       `json:"limit,omitempty"`
}

// IngestSummary reports what one telemetry ingest changed.
type IngestSummary struct {
	RunID     string `json:"runId"`
	Created   bool   `json:"created"`
	Updated   bool   `json:"updated"`
	Unchanged bool   `json:"unchanged"`
}

// LineError describes one telemetry line that could not be ingested.
type LineError struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Err  string `json:"error"`
}

// BatchReport summarises a JSONL telemetry import.
type BatchReport struct {
	Files     int         `json:"files"`
	Lines     int         `json:"lines"`
	Created   int         `json:"created"`
	Updated   int         `json:"updated"`
	Unchanged int         `json:"unchanged"`
	Failed    int         `json:"failed"`
	Errors    []LineError `json:"errors,omitempty"`
}

// Ingested returns the number of runs that were written.
func (r BatchReport) Ingested() int { return r.Created + r.Updated }

// TranscriptSearchInput narrows a full-text transcript search.
type TranscriptSearchInput struct {
	Query          string `json:"query"`
	Source         string `json:"source,omitempty"`
	SessionID      string `json:"sessionId,omitempty"`
	ProjectID      string `json:"projectId,omitempty"`
	WorkID         string `json:"workId,omitempty"`
	Role           string `json:"role,omitempty"`
	Limit          int    `json:"limit,omitempty"`
	SnippetTokens  int    `json:"snippetTokens,omitempty"`
	HighlightOpen  string `json:"highlightOpen,omitempty"`
	HighlightClose string `json:"highlightClose,omitempty"`
}

// TranscriptHit is one transcript chunk that matched a search.
type TranscriptHit struct {
	Rank         int       `json:"rank"`
	TranscriptID string    `json:"transcriptId"`
	SessionID    string    `json:"sessionId"`
	ProjectID    string    `json:"projectId,omitempty"`
	WorkID       string    `json:"workId,omitempty"`
	Source       string    `json:"source"`
	Role         string    `json:"role"`
	Content      string    `json:"content"`
	Snippet      string    `json:"snippet"`
	Relevance    float64   `json:"relevance"`
	CreatedAt    time.Time `json:"createdAt"`
}

// TranscriptListInput filters ListTranscripts.
type TranscriptListInput struct {
	TranscriptID string `json:"transcriptId,omitempty"`
	SessionID    string `json:"sessionId,omitempty"`
	ProjectID    string `json:"projectId,omitempty"`
	WorkID       string `json:"workId,omitempty"`
	Source       string `json:"source,omitempty"`
	Role         string `json:"role,omitempty"`
	Limit        int    `json:"limit,omitempty"`
	Offset       int    `json:"offset,omitempty"`
}

// TranscriptRecord is one stored transcript chunk.
type TranscriptRecord struct {
	TranscriptID string    `json:"transcriptId"`
	SessionID    string    `json:"sessionId"`
	ProjectID    string    `json:"projectId,omitempty"`
	WorkID       string    `json:"workId,omitempty"`
	Source       string    `json:"source"`
	Role         string    `json:"role"`
	Content      string    `json:"content"`
	CreatedAt    time.Time `json:"createdAt"`
}

// RunFilter narrows the runs a scorecard reads. Empty fields match every run.
type RunFilter struct {
	RunID     string    `json:"runId,omitempty"`
	ProjectID string    `json:"projectId,omitempty"`
	WorkID    string    `json:"workId,omitempty"`
	SessionID string    `json:"sessionId,omitempty"`
	Role      string    `json:"role,omitempty"`
	Model     string    `json:"model,omitempty"`
	Harness   string    `json:"harness,omitempty"`
	Since     time.Time `json:"since,omitempty"`
	Until     time.Time `json:"until,omitempty"`
	Limit     int       `json:"limit,omitempty"`
	Offset    int       `json:"offset,omitempty"`
}

// RunMeta carries the facts the scorecard needs for one run that run telemetry
// does not record: the tech stack it touched, the risk it ran under and its
// review outcome.
type RunMeta struct {
	Tags    []string     `json:"tags,omitempty"`
	Risk    string       `json:"risk,omitempty"`
	Outcome eval.Outcome `json:"outcome"`
}

// ScorecardInput selects the runs of a five dimension scorecard.
type ScorecardInput struct {
	Role   string             `json:"role"`
	Model  string             `json:"model,omitempty"`
	Tags   []string           `json:"tags,omitempty"`
	Filter RunFilter          `json:"filter,omitempty"`
	Meta   map[string]RunMeta `json:"meta,omitempty"`
}

// RecommendInput selects the runs a model routing recommendation reads.
type RecommendInput struct {
	Role   string             `json:"role"`
	Tags   []string           `json:"tags,omitempty"`
	Filter RunFilter          `json:"filter,omitempty"`
	Meta   map[string]RunMeta `json:"meta,omitempty"`
}

// SummaryInput filters the engine status summary.
type SummaryInput struct {
	ProjectID string `json:"projectId,omitempty"`
	// ListLimit caps how many in-progress and in-review work items the summary
	// carries. Non-positive values use a small default.
	ListLimit int `json:"listLimit,omitempty"`
}

// Summary is the at-a-glance state of one HiveWork database.
type Summary struct {
	Name            string         `json:"name"`
	ProtocolVersion string         `json:"protocolVersion"`
	DatabasePath    string         `json:"databasePath"`
	GeneratedAt     time.Time      `json:"generatedAt"`
	Domains         []Domain       `json:"domains"`
	Projects        []Project      `json:"projects"`
	WorkCounts      map[string]int `json:"workCounts"`
	TotalWork       int            `json:"totalWork"`
	InProgress      []Work         `json:"inProgress"`
	InReview        []Work         `json:"inReview"`
	KnowledgeTotal  int            `json:"knowledgeTotal"`
	SignalsOpen     int            `json:"signalsOpen"`
}

// domainFromStore converts a stored domain.
func domainFromStore(d store.Domain) Domain {
	return Domain{
		ID:          d.DomainID,
		Slug:        d.Slug,
		Name:        d.Name,
		Description: d.Description,
		BotProfile:  d.BotProfile,
		CreatedAt:   d.CreatedAt,
		UpdatedAt:   d.UpdatedAt,
	}
}

// domainToStore converts an input domain.
func domainToStore(d EnsureDomainInput) store.Domain {
	return store.Domain{
		DomainID:    d.DomainID,
		Slug:        d.Slug,
		Name:        d.Name,
		Description: d.Description,
		BotProfile:  d.BotProfile,
	}
}

// projectFromStore converts a stored project.
func projectFromStore(p store.Project) Project {
	return Project{
		ID:          p.ProjectID,
		DomainID:    p.DomainID,
		CommonDir:   p.CommonDir,
		RootPath:    p.RootPath,
		Name:        p.Name,
		LeadProfile: p.LeadProfile,
		CreatedAt:   p.CreatedAt,
		UpdatedAt:   p.UpdatedAt,
		LastSeenAt:  p.LastSeenAt,
	}
}

// worktreeFromStore converts a stored worktree.
func worktreeFromStore(w store.Worktree) Worktree {
	return Worktree{
		ProjectID:    w.ProjectID,
		WorktreePath: w.WorktreePath,
		BranchName:   w.BranchName,
		GitDir:       w.GitDir,
		CreatedAt:    w.CreatedAt,
		LastSeenAt:   w.LastSeenAt,
	}
}

// evidenceInputsToWork converts caller evidence into work service evidence.
func evidenceInputsToWork(inputs []EvidenceInput) []work.EvidenceInput {
	if len(inputs) == 0 {
		return nil
	}
	converted := make([]work.EvidenceInput, 0, len(inputs))
	for _, input := range inputs {
		converted = append(converted, work.EvidenceInput{
			Kind:       input.Kind,
			Actor:      input.Actor,
			ActorModel: input.ActorModel,
			Summary:    input.Summary,
			Command:    input.Command,
			Output:     input.Output,
			OutputPath: input.OutputPath,
			ExitCode:   input.ExitCode,
			Details:    input.Details,
		})
	}
	return converted
}

// evidenceFromWork converts a stored evidence row.
func evidenceFromWork(e work.Evidence) Evidence {
	return Evidence{
		EvidenceID:   e.EvidenceID,
		ProjectID:    e.ProjectID,
		WorkID:       e.WorkID,
		Kind:         e.Kind,
		Actor:        e.Actor,
		ActorModel:   e.ActorModel,
		Summary:      e.Summary,
		Command:      e.Command,
		Output:       e.Output,
		OutputPath:   e.OutputPath,
		ExitCode:     e.ExitCode,
		DurationMS:   e.DurationMS,
		WorktreeHash: e.WorktreeHash,
		ServerIssued: e.ServerIssued,
		Details:      e.Details,
		CreatedAt:    e.CreatedAt,
	}
}

// acceptanceFromWork converts stored acceptance results.
func acceptanceFromWork(items []work.AcceptanceResult) []AcceptanceResult {
	converted := make([]AcceptanceResult, 0, len(items))
	for _, item := range items {
		converted = append(converted, AcceptanceResult{
			Item:       item.Item,
			Status:     item.Status,
			EvidenceID: item.EvidenceID,
			Note:       item.Note,
		})
	}
	return converted
}

// acceptanceToWork converts caller acceptance results.
func acceptanceToWork(items []AcceptanceResult) []work.AcceptanceResult {
	if len(items) == 0 {
		return nil
	}
	converted := make([]work.AcceptanceResult, 0, len(items))
	for _, item := range items {
		converted = append(converted, work.AcceptanceResult{
			Item:       item.Item,
			Status:     item.Status,
			EvidenceID: item.EvidenceID,
			Note:       item.Note,
		})
	}
	return converted
}

// workFromService converts a work item.
func workFromService(w work.Work) Work {
	return Work{
		WorkID:            w.WorkID,
		ProjectID:         w.ProjectID,
		Kind:              w.Kind,
		WorkType:          w.WorkType,
		Title:             w.Title,
		Status:            string(w.Status),
		Resolution:        w.Resolution,
		Owner:             w.Owner,
		Priority:          w.Priority,
		ParentID:          w.ParentID,
		Objective:         w.Objective,
		NonGoals:          nonNilStrings(w.NonGoals),
		ContextRefs:       nonNilStrings(w.ContextRefs),
		ScopePaths:        nonNilStrings(w.ScopePaths),
		Acceptance:        nonNilStrings(w.Acceptance),
		AcceptanceFrozen:  w.AcceptanceFrozen,
		Risk:              w.Risk,
		RequireRepro:      w.RequireRepro,
		WorktreePath:      w.WorktreePath,
		BranchName:        w.BranchName,
		BaseCommit:        w.BaseCommit,
		CompletedCommit:   w.CompletedCommit,
		WorkerSessionID:   w.WorkerSessionID,
		LeaseExpiresAt:    w.LeaseExpiresAt,
		MaxVerifyAttempts: w.MaxVerifyAttempts,
		VerifyAttempts:    w.VerifyAttempts,
		LastErrorSig:      w.LastErrorSig,
		SameErrorStreak:   w.SameErrorStreak,
		ReviewVerdict:     w.ReviewVerdict,
		ReviewedBy:        w.ReviewedBy,
		ReviewedVersion:   w.ReviewedVersion,
		AcceptanceResults: acceptanceFromWork(w.AcceptanceResults),
		Version:           w.Version,
		CreatedAt:         w.CreatedAt,
		UpdatedAt:         w.UpdatedAt,
		CreatedBy:         w.CreatedBy,
		UpdatedBy:         w.UpdatedBy,
		DependsOn:         nonNilStrings(w.DependsOn),
	}
}

// worksFromService converts a list of work items.
func worksFromService(items []work.Work) []Work {
	converted := make([]Work, 0, len(items))
	for _, item := range items {
		converted = append(converted, workFromService(item))
	}
	return converted
}

// nonNilStrings returns a slice that is never nil, so JSON output carries an
// empty array instead of null.
func nonNilStrings(items []string) []string {
	if items == nil {
		return []string{}
	}
	return items
}
