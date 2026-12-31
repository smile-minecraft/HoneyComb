package mcpserver

import (
	"context"
	"encoding/json"
)

// handlerFunc runs one tool call. An error is reported back to the client as a
// tool result with isError set, so a model can read the reason and retry.
type handlerFunc func(ctx context.Context, args json.RawMessage) (any, error)

// annotations are the MCP tool hints. Every tool declares all four hints so a
// client can tell read-only tools from writes and from operations that retire
// or close stored state.
type annotations struct {
	// Title is a human readable name for the tool.
	Title string `json:"title,omitempty"`
	// ReadOnlyHint is true when the tool only reads state.
	ReadOnlyHint bool `json:"readOnlyHint"`
	// DestructiveHint is true when the tool may retire, overwrite or close
	// stored state in a way that a later call cannot undo.
	DestructiveHint bool `json:"destructiveHint"`
	// IdempotentHint is true when repeating the call with the same arguments
	// leaves the same stored state.
	IdempotentHint bool `json:"idempotentHint"`
	// OpenWorldHint is true when the tool reaches outside the database, for
	// example by running verification commands or reading a telemetry file.
	OpenWorldHint bool `json:"openWorldHint"`
}

// tool is one MCP tool: its description, its schema, its hints and its handler.
type tool struct {
	name        string
	title       string
	description string
	annotations annotations
	schema      map[string]any
	handle      handlerFunc
}

// readAnnotations renders the hints for a read-only tool.
func readAnnotations(title string) annotations {
	return annotations{
		Title:           title,
		ReadOnlyHint:    true,
		DestructiveHint: false,
		IdempotentHint:  true,
		OpenWorldHint:   false,
	}
}

// writeAnnotations renders the hints for a tool that creates or changes state.
func writeAnnotations(title string, destructive, idempotent bool) annotations {
	return annotations{
		Title:           title,
		ReadOnlyHint:    false,
		DestructiveHint: destructive,
		IdempotentHint:  idempotent,
		OpenWorldHint:   false,
	}
}

// externalWriteAnnotations renders the hints for a tool that changes state and
// also touches the world outside the database.
func externalWriteAnnotations(title string, idempotent bool) annotations {
	return annotations{
		Title:           title,
		ReadOnlyHint:    false,
		DestructiveHint: false,
		IdempotentHint:  idempotent,
		OpenWorldHint:   true,
	}
}

// toolDefinitions renders the tools/list payload in catalog order.
func (s *Server) toolDefinitions() []map[string]any {
	definitions := make([]map[string]any, 0, len(s.order))
	for _, name := range s.order {
		spec := s.tools[name]
		definitions = append(definitions, map[string]any{
			"name":        spec.name,
			"title":       spec.title,
			"description": spec.description,
			"inputSchema": spec.schema,
			"annotations": spec.annotations,
		})
	}
	return definitions
}

// catalog returns every tool this server exposes.
func (s *Server) catalog() []*tool {
	return []*tool{
		s.statusTool(),
		s.projectRegisterTool(),
		s.workCreateTool(),
		s.workGetTool(),
		s.workListTool(),
		s.workReadyTool(),
		s.workUpdateTool(),
		s.workReviewTool(),
		s.workCompleteTool(),
		s.verifyRunTool(),
		s.signalNoteTool(),
		s.signalListTool(),
		s.signalMarkTool(),
		s.knowledgeSearchTool(),
		s.knowledgeReadTool(),
		s.knowledgeWriteTool(),
		s.knowledgeRetireTool(),
		s.knowledgePromoteTool(),
		s.knowledgeHistoryTool(),
		s.knowledgeRevertTool(),
		s.transcriptSearchTool(),
		s.transcriptReadTool(),
		s.telemetryIngestTool(),
		s.scorecardTool(),
	}
}

// workStatusValues lists every work item status.
var workStatusValues = []string{"open", "in_progress", "blocked", "review", "done", "cancelled"}

// workTypeValues lists every work type.
var workTypeValues = []string{"feature", "bugfix", "refactor", "docs", "chore"}

// riskValues lists every risk level.
var riskValues = []string{"low", "medium", "high", "critical"}

// priorityValues lists every priority.
var priorityValues = []string{"low", "normal", "high"}

// knowledgeLayerValues lists every memory layer.
var knowledgeLayerValues = []string{"global", "domain", "project"}

// knowledgeKindValues lists every memory kind.
var knowledgeKindValues = []string{"memory", "skill", "document"}

// knowledgeTypeValues lists every memory type.
var knowledgeTypeValues = []string{"decision", "reference", "lesson", "pitfall", "preference", "document"}

// statusTool exposes the engine summary.
func (s *Server) statusTool() *tool {
	return &tool{
		name:  "status",
		title: "Engine status",
		description: "Report the registered domains and projects, the work items counted by status, " +
			"the items in progress or waiting for review, and how many memory entries and open " +
			"signals the database holds. Read-only.",
		annotations: readAnnotations("Engine status"),
		schema: objectSchema(map[string]any{
			"projectId": stringProperty("Restrict the work counts and lists to one project."),
			"listLimit": integerProperty("Cap how many in-progress and in-review work items are returned."),
		}),
		handle: s.handleStatus,
	}
}

// projectRegisterTool exposes project registration. Without it a fresh
// database has no project, and work_create rejects every call.
func (s *Server) projectRegisterTool() *tool {
	return &tool{
		name:  "project_register",
		title: "Register project",
		description: "Register a repository as a project so work items can be created in it. Naming the " +
			"domain by slug creates it when it does not exist yet, which is how a fresh database is " +
			"brought to a state where work_create works. Repeating the call with the same project " +
			"identifier refreshes the row.",
		annotations: writeAnnotations("Register project", false, true),
		schema: objectSchema(map[string]any{
			"projectId":   stringProperty("Identifier to use instead of a generated one."),
			"name":        stringProperty("Project name."),
			"domainId":    stringProperty("Existing domain the project belongs to."),
			"domainSlug":  stringProperty("Domain slug; the domain is created when it is missing."),
			"domainName":  stringProperty("Display name of a domain created by domainSlug."),
			"rootPath":    stringProperty("Repository root of the project."),
			"commonDir":   stringProperty("Git common directory of the repository."),
			"leadProfile": stringProperty("Lead profile the project routes work to."),
		}, "name"),
		handle: s.handleProjectRegister,
	}
}

// workCreateTool exposes work item creation.
func (s *Server) workCreateTool() *tool {
	return &tool{
		name:  "work_create",
		title: "Create work item",
		description: "Create a work item in the open state at version 1. The work item carries an " +
			"objective, what it must not do, the paths it may touch, its acceptance criteria, its " +
			"risk and its dependency edges. Creating work does not claim it.",
		annotations: writeAnnotations("Create work item", false, false),
		schema: objectSchema(map[string]any{
			"workId":            stringProperty("Identifier to use instead of a generated one."),
			"projectId":         stringProperty("Project the work belongs to."),
			"kind":              enumProperty("Work item kind: task or plan.", "task", "plan"),
			"workType":          enumProperty("Work type.", workTypeValues...),
			"title":             stringProperty("One line title."),
			"objective":         stringProperty("What the work must achieve."),
			"nonGoals":          stringArrayProperty("What the work must not do."),
			"contextRefs":       stringArrayProperty("References the worker should read first."),
			"scopePaths":        stringArrayProperty("Glob patterns of the paths the work may touch."),
			"acceptance":        stringArrayProperty("Acceptance criteria frozen when the work is claimed."),
			"risk":              enumProperty("Risk level.", riskValues...),
			"priority":          enumProperty("Priority.", priorityValues...),
			"parentId":          stringProperty("Parent plan of this task."),
			"requireRepro":      booleanProperty("Require a failing reproduction before the fix."),
			"maxVerifyAttempts": integerProperty("Attempts allowed before the loop breaker trips."),
			"baseCommit":        stringProperty("Base commit the work starts from."),
			"dependsOn":         stringArrayProperty("Work ids that must be done before this one is ready."),
			"actor":             stringProperty("Identity creating the work."),
		}, "projectId", "title", "actor"),
		handle: s.handleWorkCreate,
	}
}

// workGetTool exposes one work item with its evidence.
func (s *Server) workGetTool() *tool {
	return &tool{
		name:        "work_get",
		title:       "Read work item",
		description: "Load one work item with its dependency edges, its dependents and its evidence log. Read-only.",
		annotations: readAnnotations("Read work item"),
		schema: objectSchema(map[string]any{
			"workId": stringProperty("Work item identifier."),
		}, "workId"),
		handle: s.handleWorkGet,
	}
}

// workListTool exposes the work item listing.
func (s *Server) workListTool() *tool {
	return &tool{
		name:        "work_list",
		title:       "List work items",
		description: "List work items filtered by project, parent, owner or status, oldest first. Read-only.",
		annotations: readAnnotations("List work items"),
		schema: objectSchema(map[string]any{
			"projectId": stringProperty("Restrict to one project."),
			"parentId":  stringProperty("Restrict to the tasks of one plan."),
			"owner":     stringProperty("Restrict to the work one identity holds."),
			"statuses": map[string]any{
				"type":        "array",
				"description": "Restrict to these statuses.",
				"items":       map[string]any{"type": "string", "enum": workStatusValues},
			},
			"limit": integerProperty("Maximum number of work items."),
		}),
		handle: s.handleWorkList,
	}
}

// workReadyTool exposes the dispatch poll.
func (s *Server) workReadyTool() *tool {
	return &tool{
		name:  "work_ready",
		title: "Poll ready work",
		description: "Report the work items whose dependencies are all done, the greedy disjoint batch a " +
			"dispatcher may run in parallel, the withheld candidates with the reason each was withheld, " +
			"the expired leases that may be taken over and any dependency cycles. Read-only.",
		annotations: readAnnotations("Poll ready work"),
		schema: objectSchema(map[string]any{
			"projectId":          stringProperty("Restrict to one project."),
			"parentId":           stringProperty("Restrict to the tasks of one plan."),
			"limit":              integerProperty("Maximum number of ready work items."),
			"excludeConflicting": booleanProperty("Withhold ready items whose scope overlaps an item in progress."),
			"disjointBatch":      booleanProperty("Also return the largest mutually disjoint batch."),
		}),
		handle: s.handleWorkReady,
	}
}

// workUpdateTool exposes the partially applied work item update.
func (s *Server) workUpdateTool() *tool {
	return &tool{
		name:  "work_update",
		title: "Update work item",
		description: "Apply a partial update to a work item under the optimistic lock. Fields left out are " +
			"unchanged. A status change runs the gate for that transition, so claiming requires an owner " +
			"and a lease, and moving to review requires a worktree, a clean scope and passing verification " +
			"when the risk demands it.",
		annotations: writeAnnotations("Update work item", false, false),
		schema: objectSchema(map[string]any{
			"workId":            stringProperty("Work item identifier."),
			"expectedVersion":   integerProperty("Version the caller read; the write fails when it changed."),
			"actor":             stringProperty("Identity making the change."),
			"title":             stringProperty("New one line title."),
			"objective":         stringProperty("New objective."),
			"nonGoals":          stringArrayProperty("New non-goals."),
			"contextRefs":       stringArrayProperty("New context references."),
			"scopePaths":        stringArrayProperty("New scope patterns."),
			"acceptance":        stringArrayProperty("New acceptance criteria, only while unfrozen."),
			"risk":              enumProperty("New risk level.", riskValues...),
			"priority":          enumProperty("New priority.", priorityValues...),
			"workType":          enumProperty("New work type.", workTypeValues...),
			"requireRepro":      booleanProperty("Whether a failing reproduction is required."),
			"maxVerifyAttempts": integerProperty("Attempts allowed before the loop breaker trips."),
			"status":            enumProperty("New status.", workStatusValues...),
			"resolution":        stringProperty("Resolution recorded when closing the work."),
			"owner":             stringProperty("Identity that takes the lease."),
			"worktreePath":      stringProperty("Worktree allocated to the work."),
			"branchName":        stringProperty("Branch checked out in the worktree."),
			"workerSessionId":   stringProperty("Session that holds the lease."),
			"leaseTtlSeconds":   integerProperty("Lease lifetime in seconds."),
			"takeover":          booleanProperty("Take over a lease that already expired."),
			"refreshBaseCommit": booleanProperty("Recompute the base commit while updating."),
			"evidence":          evidenceArrayProperty("Evidence rows to record with the update."),
			"addDependsOn":      stringArrayProperty("Dependency edges to add."),
			"removeDependsOn":   stringArrayProperty("Dependency edges to remove."),
		}, "workId", "expectedVersion", "actor"),
		handle: s.handleWorkUpdate,
	}
}

// workReviewTool exposes the reviewer verdict.
func (s *Server) workReviewTool() *tool {
	return &tool{
		name:  "work_review",
		title: "Review work item",
		description: "Record an independent reviewer verdict on a work item waiting in review. The reviewer " +
			"must not be the worker who wrote the change; approving returns the work to the worker so it " +
			"can be completed, rejecting sends it back with a rejection streak.",
		annotations: writeAnnotations("Review work item", false, false),
		schema: objectSchema(map[string]any{
			"workId":          stringProperty("Work item identifier."),
			"expectedVersion": integerProperty("Version the reviewer read."),
			"reviewer":        stringProperty("Identity of the independent reviewer."),
			"verdict":         enumProperty("Reviewer verdict.", "approve", "concerns", "reject"),
			"summary":         stringProperty("What the review found."),
			"evidence":        evidenceArrayProperty("Evidence rows to record with the verdict."),
		}, "workId", "expectedVersion", "reviewer", "verdict"),
		handle: s.handleWorkReview,
	}
}

// workCompleteTool exposes closing out reviewed work.
func (s *Server) workCompleteTool() *tool {
	return &tool{
		name:  "work_complete",
		title: "Complete work item",
		description: "Close out an approved work item by recording the commit that landed and the outcome " +
			"of every acceptance criterion. The approval must have been recorded for the current worktree " +
			"state, and a passing server issued verification must exist for it. Completion is terminal: it " +
			"cannot be undone by a later call.",
		annotations: writeAnnotations("Complete work item", true, false),
		schema: objectSchema(map[string]any{
			"workId":          stringProperty("Work item identifier."),
			"expectedVersion": integerProperty("Version the caller read."),
			"actor":           stringProperty("Identity completing the work."),
			"completedCommit": stringProperty("Full 40- or 64-character hex SHA of the commit that landed the change."),
			"resolution":      stringProperty("How the work was resolved."),
			"acceptanceResults": map[string]any{
				"type":        "array",
				"description": "Outcome of each acceptance criterion.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"item":       stringProperty("Acceptance criterion."),
						"status":     stringProperty("Outcome of the criterion."),
						"evidenceId": stringProperty("Evidence that supports the outcome."),
						"note":       stringProperty("Free-form note."),
					},
					"required": []string{"item", "status"},
				},
			},
		}, "workId", "expectedVersion", "actor", "completedCommit"),
		handle: s.handleWorkComplete,
	}
}

// verifyRunTool exposes the server issued verification run.
func (s *Server) verifyRunTool() *tool {
	const title = "Run verification contracts"
	return &tool{
		name:  "verify_run",
		title: title,
		description: "Run the verification contracts declared for the worktree and record a server issued " +
			"evidence row stamped with the worktree fingerprint. The runner is the server's, so the result " +
			"cannot be forged by the worker.",
		annotations: externalWriteAnnotations(title, false),
		schema: objectSchema(map[string]any{
			"workId":          stringProperty("Work item identifier."),
			"expectedVersion": integerProperty("Version the caller read."),
			"actor":           stringProperty("Identity requesting the run."),
			"kind":            stringProperty("Evidence kind to record."),
			"summary":         stringProperty("Summary recorded with the evidence."),
			"contracts":       stringArrayProperty("Contract ids to run instead of the default set."),
			"timeoutSeconds":  integerProperty("Per-contract timeout in seconds."),
			"worktreePath":    stringProperty("Worktree to run in; defaults to the work item's worktree."),
		}, "workId", "expectedVersion", "actor"),
		handle: s.handleVerifyRun,
	}
}

// signalNoteTool exposes recording one signal.
func (s *Server) signalNoteTool() *tool {
	return &tool{
		name:  "signal_note",
		title: "Record signal",
		description: "Record one signal for later triage: a correction, a failure, a fix, a review " +
			"rejection, a lesson or anything else a worker or reviewer wants the lead to see. Signals " +
			"stay readable until someone marks them triaged, accepted or dismissed.",
		annotations: writeAnnotations("Record signal", false, false),
		schema: objectSchema(map[string]any{
			"id":        stringProperty("Signal identifier; generated when omitted."),
			"scope":     enumProperty("Visibility of the signal.", "global", "domain", "project"),
			"domainId":  stringProperty("Domain that owns a domain scoped signal."),
			"projectId": stringProperty("Project that owns a project scoped signal."),
			"workId":    stringProperty("Work item the signal relates to."),
			"kind":      enumProperty("Signal kind.", "correction", "failure", "fix", "review-reject", "lesson", "other"),
			"severity":  enumProperty("Signal severity.", "info", "warning", "error"),
			"status":    enumProperty("Initial triage status.", "open", "triaged", "accepted", "dismissed"),
			"content":   stringProperty("What the signal says."),
			"actor":     stringProperty("Identity that observed the signal."),
		}, "scope", "kind", "content"),
		handle: s.handleSignalNote,
	}
}

// signalListTool exposes the signal listing.
func (s *Server) signalListTool() *tool {
	return &tool{
		name:        "signal_list",
		title:       "List signals",
		description: "List signals filtered by scope, domain, project, status, kind, severity or work item, most recently updated first. Read-only.",
		annotations: readAnnotations("List signals"),
		schema: objectSchema(map[string]any{
			"scope":     enumProperty("Scope to read.", "global", "domain", "project"),
			"domainId":  stringProperty("Domain to read domain scoped signals from."),
			"projectId": stringProperty("Project to read project scoped signals from."),
			"inherit":   booleanProperty("Also read the wider layers the scope inherits from."),
			"statuses": map[string]any{
				"type":        "array",
				"description": "Restrict to these triage statuses.",
				"items":       map[string]any{"type": "string", "enum": []string{"open", "triaged", "accepted", "dismissed"}},
			},
			"kinds": map[string]any{
				"type":        "array",
				"description": "Restrict to these signal kinds.",
				"items":       map[string]any{"type": "string", "enum": []string{"correction", "failure", "fix", "review-reject", "lesson", "other"}},
			},
			"severities": map[string]any{
				"type":        "array",
				"description": "Restrict to these severities.",
				"items":       map[string]any{"type": "string", "enum": []string{"info", "warning", "error"}},
			},
			"workId": stringProperty("Restrict to the signals of one work item."),
			"limit":  integerProperty("Maximum number of signals."),
		}),
		handle: s.handleSignalList,
	}
}

// signalMarkTool exposes the triage transition.
func (s *Server) signalMarkTool() *tool {
	return &tool{
		name:        "signal_mark",
		title:       "Triage signal",
		description: "Move a signal along the triage lifecycle. Marking a signal with the status it already has is a no-op.",
		annotations: writeAnnotations("Triage signal", false, true),
		schema: objectSchema(map[string]any{
			"signalId": stringProperty("Signal identifier."),
			"status":   enumProperty("New triage status.", "open", "triaged", "accepted", "dismissed"),
			"actor":    stringProperty("Identity that triaged the signal."),
		}, "signalId", "status", "actor"),
		handle: s.handleSignalMark,
	}
}

// knowledgeSearchTool exposes the hybrid memory search.
func (s *Server) knowledgeSearchTool() *tool {
	return &tool{
		name:  "knowledge_search",
		title: "Search memory",
		description: "Search the three layer memory base with Reciprocal Rank Fusion over two channels: " +
			"SQLite FTS5 BM25 keyword ranking and a cosine scan over the stored embeddings. A project or " +
			"domain scope inherits the wider layers next to its own. Read-only.",
		annotations: readAnnotations("Search memory"),
		schema: objectSchema(map[string]any{
			"text":           stringProperty("Keyword query."),
			"queryVector":    numberArrayProperty("Query embedding for the vector channel."),
			"minVectorScore": numberProperty("Minimum cosine similarity for a vector candidate."),
			"limit":          integerProperty("Maximum number of hits."),
			"rrfK":           integerProperty("Reciprocal rank fusion constant."),
			"layer":          enumProperty("Layer to search.", knowledgeLayerValues...),
			"domainId":       stringProperty("Domain that owns a domain scoped search."),
			"projectId":      stringProperty("Project that owns a project scoped search."),
			"inherit":        booleanProperty("Also search the wider layers the scope inherits from."),
			"kinds": map[string]any{
				"type":        "array",
				"description": "Restrict to these kinds.",
				"items":       map[string]any{"type": "string", "enum": knowledgeKindValues},
			},
			"types": map[string]any{
				"type":        "array",
				"description": "Restrict to these types.",
				"items":       map[string]any{"type": "string", "enum": knowledgeTypeValues},
			},
			"tags":           stringArrayProperty("Restrict to entries carrying all of these tags."),
			"includeRetired": booleanProperty("Include retired entries."),
		}, "layer"),
		handle: s.handleKnowledgeSearch,
	}
}

// knowledgeReadTool exposes reading one entry.
func (s *Server) knowledgeReadTool() *tool {
	return &tool{
		name:        "knowledge_read",
		title:       "Read memory entry",
		description: "Load one memory entry by its knowledge id, including its current status and version. Read-only.",
		annotations: readAnnotations("Read memory entry"),
		schema: objectSchema(map[string]any{
			"knowledgeId": stringProperty("Memory entry identifier."),
		}, "knowledgeId"),
		handle: s.handleKnowledgeRead,
	}
}

// knowledgeWriteTool exposes storing a memory entry.
func (s *Server) knowledgeWriteTool() *tool {
	return &tool{
		name:  "knowledge_write",
		title: "Write memory entry",
		description: "Store a new memory entry and its first version snapshot. A domain layer entry needs a " +
			"domain id and a project layer entry needs a project id, so that layer visibility stays " +
			"coherent. Writing an entry does not overwrite an existing one.",
		annotations: writeAnnotations("Write memory entry", false, false),
		schema: objectSchema(map[string]any{
			"knowledgeId": stringProperty("Identifier to use instead of a generated one."),
			"layer":       enumProperty("Layer the entry lives in.", knowledgeLayerValues...),
			"domainId":    stringProperty("Domain that owns a domain layer entry."),
			"projectId":   stringProperty("Project that owns a project layer entry."),
			"kind":        enumProperty("Entry kind.", knowledgeKindValues...),
			"type":        enumProperty("Entry type.", knowledgeTypeValues...),
			"title":       stringProperty("One line title."),
			"description": stringProperty("Short description."),
			"body":        stringProperty("Entry body."),
			"scopePaths":  stringArrayProperty("Glob patterns the entry applies to."),
			"tags":        stringArrayProperty("Tags used to filter searches."),
			"pinned":      booleanProperty("Pinned entries rank ahead of unpinned ones."),
			"createdBy":   stringProperty("Identity writing the entry."),
		}, "layer", "kind", "type", "title"),
		handle: s.handleKnowledgeWrite,
	}
}

// knowledgeRetireTool exposes retiring an entry.
func (s *Server) knowledgeRetireTool() *tool {
	return &tool{
		name:  "knowledge_retire",
		title: "Retire memory entry",
		description: "Retire a memory entry. Retirement keeps the entry and its versions for history while " +
			"removing it from searches, and retiring an already retired entry is a no-op.",
		annotations: writeAnnotations("Retire memory entry", true, true),
		schema: objectSchema(map[string]any{
			"knowledgeId": stringProperty("Memory entry identifier."),
			"actor":       stringProperty("Identity retiring the entry."),
			"reason":      stringProperty("Why the entry no longer applies."),
		}, "knowledgeId", "actor"),
		handle: s.handleKnowledgeRetire,
	}
}

// knowledgePromoteTool exposes widening a memory entry.
func (s *Server) knowledgePromoteTool() *tool {
	const title = "Promote memory entry"
	return &tool{
		name:  "knowledge_promote",
		title: title,
		description: "Widen a memory entry so more scopes see it. Without toLayer a retired entry is returned " +
			"to active. With toLayer the content is copied into a new entry at the wider domain or global " +
			"layer and the original entry is retired with a pointer to its replacement.",
		annotations: writeAnnotations(title, false, false),
		schema: objectSchema(map[string]any{
			"knowledgeId": stringProperty("Memory entry identifier."),
			"actor":       stringProperty("Identity promoting the entry."),
			"toLayer":     enumProperty("Layer to promote the content into.", "domain", "global"),
			"domainId":    stringProperty("Domain that owns the promoted copy; defaults to the entry's own."),
			"title":       stringProperty("Title for the promoted copy; defaults to the entry's own."),
			"reason":      stringProperty("Why the entry is being promoted."),
		}, "knowledgeId", "actor"),
		handle: s.handleKnowledgePromote,
	}
}

// knowledgeHistoryTool exposes the version history.
func (s *Server) knowledgeHistoryTool() *tool {
	return &tool{
		name:        "knowledge_history",
		title:       "Memory entry history",
		description: "List every recorded version of a memory entry, oldest first, with the content each version held. Read-only.",
		annotations: readAnnotations("Memory entry history"),
		schema: objectSchema(map[string]any{
			"knowledgeId": stringProperty("Memory entry identifier."),
		}, "knowledgeId"),
		handle: s.handleKnowledgeHistory,
	}
}

// knowledgeRevertTool exposes reverting to an older version.
func (s *Server) knowledgeRevertTool() *tool {
	return &tool{
		name:  "knowledge_revert",
		title: "Revert memory entry",
		description: "Write the content of an older version as a new current version. The versions written " +
			"in between stay readable, and each revert adds a version of its own.",
		annotations: writeAnnotations("Revert memory entry", true, false),
		schema: objectSchema(map[string]any{
			"knowledgeId": stringProperty("Memory entry identifier."),
			"version":     integerProperty("Version whose content becomes current again."),
			"actor":       stringProperty("Identity reverting the entry."),
		}, "knowledgeId", "version", "actor"),
		handle: s.handleKnowledgeRevert,
	}
}

// transcriptSearchTool exposes the transcript full-text search.
func (s *Server) transcriptSearchTool() *tool {
	return &tool{
		name:  "transcript_search",
		title: "Search transcripts",
		description: "Full-text search over stored transcript chunks, ranked by FTS5 BM25 with a highlighted " +
			"snippet for each hit. Read-only.",
		annotations: readAnnotations("Search transcripts"),
		schema: objectSchema(map[string]any{
			"query":          stringProperty("Keyword query."),
			"source":         stringProperty("Restrict to one transcript source."),
			"sessionId":      stringProperty("Restrict to one session."),
			"projectId":      stringProperty("Restrict to one project."),
			"workId":         stringProperty("Restrict to one work item."),
			"role":           stringProperty("Restrict to one speaking role."),
			"limit":          integerProperty("Maximum number of hits."),
			"snippetTokens":  integerProperty("Approximate snippet length in tokens."),
			"highlightOpen":  stringProperty("Marker to wrap matches with."),
			"highlightClose": stringProperty("Marker to close matches with."),
		}, "query"),
		handle: s.handleTranscriptSearch,
	}
}

// transcriptReadTool exposes reading stored chunks.
func (s *Server) transcriptReadTool() *tool {
	return &tool{
		name:  "transcript_read",
		title: "Read transcripts",
		description: "Read stored transcript chunks by transcript id, session, project, work item, source or " +
			"role, oldest first. Read-only.",
		annotations: readAnnotations("Read transcripts"),
		schema: objectSchema(map[string]any{
			"transcriptId": stringProperty("Transcript chunk identifier."),
			"sessionId":    stringProperty("Restrict to one session."),
			"projectId":    stringProperty("Restrict to one project."),
			"workId":       stringProperty("Restrict to one work item."),
			"source":       stringProperty("Restrict to one transcript source."),
			"role":         stringProperty("Restrict to one speaking role."),
			"limit":        integerProperty("Maximum number of chunks."),
			"offset":       integerProperty("Chunks to skip."),
		}),
		handle: s.handleTranscriptRead,
	}
}

// telemetryIngestTool exposes run telemetry ingestion.
func (s *Server) telemetryIngestTool() *tool {
	const title = "Ingest run telemetry"
	return &tool{
		name:  "telemetry_ingest",
		title: title,
		description: "Ingest run telemetry either as inline newline delimited JSON or from a JSONL file. " +
			"Ingestion is idempotent: a run whose stored row already matches writes nothing, so replaying " +
			"the same records changes no state.",
		annotations: externalWriteAnnotations(title, true),
		schema: objectSchema(map[string]any{
			"jsonl": stringProperty("Inline newline delimited run telemetry records."),
			"path":  stringProperty("Path of a JSONL file to import."),
		}),
		handle: s.handleTelemetryIngest,
	}
}

// scorecardTool exposes the five dimension scorecard.
func (s *Server) scorecardTool() *tool {
	return &tool{
		name:  "scorecard",
		title: "Run scorecard",
		description: "Score stored runs against the five dimensions - first pass success, diff hygiene, " +
			"stability, efficiency and cost against latency - and return the routing recommendation it " +
			"implies. Read-only.",
		annotations: readAnnotations("Run scorecard"),
		schema: objectSchema(map[string]any{
			"role":  stringProperty("Role the scorecard is for, such as worker, reviewer or lead."),
			"model": stringProperty("Restrict to one model."),
			"tags":  stringArrayProperty("Restrict to runs recorded with all of these tags."),
			"filter": objectProperty("Restrict which runs are read.", map[string]any{
				"runId":     stringProperty("Restrict to one run."),
				"projectId": stringProperty("Restrict to one project."),
				"workId":    stringProperty("Restrict to one work item."),
				"sessionId": stringProperty("Restrict to one session."),
				"role":      stringProperty("Restrict to one role."),
				"model":     stringProperty("Restrict to one model."),
				"harness":   stringProperty("Restrict to one harness."),
				"since":     stringProperty("Only runs at or after this RFC 3339 timestamp."),
				"until":     stringProperty("Only runs before this RFC 3339 timestamp."),
				"limit":     integerProperty("Maximum number of runs."),
				"offset":    integerProperty("Runs to skip."),
			}),
			"meta": objectProperty("Per-run metadata keyed by run id: tags, risk and outcome.", map[string]any{
				"tags": stringArrayProperty("Tech stack tags of the run."),
				"risk": stringProperty("Risk level the run executed under."),
				"outcome": objectProperty("Review outcome of the run.", map[string]any{
					"attempts":        integerProperty("Submissions the run needed before the work was accepted."),
					"verdict":         stringProperty("Final review verdict: approve, reject or empty when never reviewed."),
					"verifiedGreen":   booleanProperty("Whether verification passed without a rejected attempt."),
					"scopeViolations": integerProperty("Files the run wrote outside its declared scope."),
					"bypasses":        integerProperty("Guard rail suppressions the run added by hand."),
					"stalled":         booleanProperty("Whether the run stalled before it finished."),
				}),
			}),
		}, "role"),
		handle: s.handleScorecard,
	}
}
