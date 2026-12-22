package client

import "time"

// Wire types of the read models honeycombd serves. They mirror the JSON of the
// HiveWork engine types the daemon marshals, but this package depends on
// neither the engine nor the daemon: the SDK is what a phone links, and a phone
// must not drag the SQLite store or the internal gateway into its binary. The
// honeycomb module pins the two sides together: its tests decode a fully
// populated engine value from the JSON of these types and the other way round,
// so a field that drifts fails there instead of on a device.

// AcceptanceResult is the outcome of one acceptance criterion of a work item.
type AcceptanceResult struct {
	Item       string `json:"item"`
	Status     string `json:"status"`
	EvidenceID string `json:"evidenceId,omitempty"`
	Note       string `json:"note,omitempty"`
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

// Work is one work item of a project, as work.list and work.get serve it.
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
