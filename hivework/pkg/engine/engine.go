// Package engine is HiveWork's public library API: the governance engine that
// a host process embeds in process, the standalone CLI drives, and the stdio
// MCP server exposes to agents.
//
// An Engine owns one SQLite database and wires together the work item state
// machine, the hybrid three layer knowledge base, signal triage, run telemetry,
// transcript search, the five dimension scorecard and the committed event
// stream. Open migrates the database, so a fresh path is ready on return.
package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/hivework/internal/knowledge"
	"github.com/smile-minecraft/HoneyComb/hivework/internal/store"
	"github.com/smile-minecraft/HoneyComb/hivework/internal/telemetry"
	"github.com/smile-minecraft/HoneyComb/hivework/internal/work"
	"github.com/smile-minecraft/HoneyComb/hivework/pkg/eval"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Info describes the embedded or standalone HiveWork governance engine.
type Info struct {
	Name            string `json:"name"`
	ProtocolVersion string `json:"protocolVersion"`
}

// Describe returns basic runtime metadata for HiveWork.
func Describe() Info {
	return Info{
		Name:            "hivework",
		ProtocolVersion: protocol.Version,
	}
}

// Engine is the HiveWork governance API.
//
// Every method is safe for concurrent use: the store serialises writes and the
// read pool serves readers concurrently. Methods that change state commit the
// row, its evidence and its events in one transaction, so subscribers only
// ever observe state that is really stored.
type Engine interface {
	// Close releases the database handles.
	Close() error
	// Path returns the absolute path of the database the engine serves.
	Path() string
	// Info returns runtime metadata for this engine.
	Info() Info

	// Domain and project registry.
	EnsureDomain(ctx context.Context, in EnsureDomainInput) (Domain, error)
	ListDomains(ctx context.Context) ([]Domain, error)
	RegisterProject(ctx context.Context, in RegisterProjectInput) (Project, error)
	RemoveProject(ctx context.Context, in RemoveProjectInput) (Project, error)
	ListProjects(ctx context.Context) ([]Project, error)
	RegisterWorktree(ctx context.Context, in RegisterWorktreeInput) (Worktree, error)

	// Work lifecycle.
	CreateWork(ctx context.Context, in CreateWorkInput) (Work, error)
	GetWork(ctx context.Context, workID string) (WorkDetail, error)
	ListWork(ctx context.Context, in ListWorkInput) ([]Work, error)
	UpdateWork(ctx context.Context, in UpdateWorkInput) (Work, error)
	RefreshBaseCommit(ctx context.Context, in RefreshBaseInput) (Work, error)
	ReadyWork(ctx context.Context, in ReadyWorkInput) (ReadyResult, error)
	VerifyRun(ctx context.Context, in VerifyRunInput) (VerifyRunResult, error)
	ReviewWork(ctx context.Context, in ReviewWorkInput) (ReviewResult, error)
	CompleteWork(ctx context.Context, in CompleteWorkInput) (Work, error)
	ReportCompletion(ctx context.Context, in ReportCompletionInput) (ReportCompletionResult, error)

	// Memory and signals.
	WriteKnowledge(ctx context.Context, entry protocol.KnowledgeEntry) (protocol.KnowledgeEntry, error)
	GetKnowledge(ctx context.Context, knowledgeID string) (protocol.KnowledgeEntry, error)
	UpdateKnowledge(ctx context.Context, entry protocol.KnowledgeEntry) (protocol.KnowledgeEntry, error)
	RetireKnowledge(ctx context.Context, knowledgeID, actor, reason string) (protocol.KnowledgeEntry, error)
	SetKnowledgeStatus(ctx context.Context, knowledgeID string, status protocol.KnowledgeStatus, actor, reason string) (protocol.KnowledgeEntry, error)
	RevertKnowledge(ctx context.Context, knowledgeID string, version int64, actor string) (protocol.KnowledgeEntry, error)
	PinKnowledge(ctx context.Context, knowledgeID string, pinned bool, actor string) (protocol.KnowledgeEntry, error)
	KnowledgeHistory(ctx context.Context, knowledgeID string) ([]KnowledgeRevision, error)
	SearchKnowledge(ctx context.Context, in KnowledgeSearchInput) ([]KnowledgeHit, error)
	PutVector(ctx context.Context, knowledgeID, model string, vec []float32) error
	RecordSignal(ctx context.Context, signal protocol.Signal) (protocol.Signal, error)
	ListSignals(ctx context.Context, in SignalListInput) ([]protocol.Signal, error)
	UpdateSignalStatus(ctx context.Context, signalID string, status protocol.SignalStatus, actor string) (protocol.Signal, error)

	// Telemetry, transcripts and evaluation.
	IngestTelemetry(ctx context.Context, rec protocol.RunTelemetry) (IngestSummary, error)
	IngestJSONLFile(ctx context.Context, path string) (BatchReport, error)
	IngestRotated(ctx context.Context, path string, generations int) (BatchReport, error)
	AppendTranscript(ctx context.Context, chunk protocol.TranscriptChunk) error
	SearchTranscripts(ctx context.Context, in TranscriptSearchInput) ([]TranscriptHit, error)
	ListTranscripts(ctx context.Context, in TranscriptListInput) ([]TranscriptRecord, error)
	Scorecard(ctx context.Context, in ScorecardInput) (eval.Scorecard, error)
	RecommendModel(ctx context.Context, in RecommendInput) ([]eval.Candidate, error)

	// Event stream.
	Subscribe(ctx context.Context, afterSeq int64) (<-chan protocol.Event, error)

	// Summary reports the at-a-glance state of the database.
	Summary(ctx context.Context, in SummaryInput) (Summary, error)
}

// engine is the concrete Engine implementation.
type engine struct {
	store     *store.Store
	work      *work.Service
	knowledge *knowledge.Service
	telemetry *telemetry.Ingester
	clock     Clock
	path      string
}

// engine satisfies the public interface.
var _ Engine = (*engine)(nil)

// Open opens the HiveWork database at dbPath, applies any pending schema
// migration and returns a ready engine.
//
// Options inject a clock, a git inspector, a command runner, an error
// signature function or a work id generator. Injected dependencies let a host
// process drive the engine in process with its own clock, and let tests
// exercise the gates without a real repository.
func Open(ctx context.Context, dbPath string, opts ...Option) (Engine, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, errors.New("engine: database path is required")
	}
	cfg := options{}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	st, err := store.Open(ctx, dbPath)
	if err != nil {
		return nil, fmt.Errorf("engine: open database: %w", err)
	}
	if err := st.Migrate(ctx); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("engine: migrate database: %w", err)
	}

	workService, err := work.New(st, cfg.workOptions()...)
	if err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("engine: open work service: %w", err)
	}
	knowledgeService, err := knowledge.New(ctx, st)
	if err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("engine: open knowledge service: %w", err)
	}
	if _, err := knowledgeService.LoadVectors(ctx); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("engine: load knowledge vectors: %w", err)
	}
	ingester, err := telemetry.New(st)
	if err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("engine: open telemetry ingester: %w", err)
	}

	clock := cfg.clock
	if clock == nil {
		clock = systemClock{}
	}
	return &engine{
		store:     st,
		work:      workService,
		knowledge: knowledgeService,
		telemetry: ingester,
		clock:     clock,
		path:      st.Path(),
	}, nil
}

// Close releases the database handles.
func (e *engine) Close() error {
	if e == nil || e.store == nil {
		return nil
	}
	return e.store.Close()
}

// Path returns the absolute path of the database the engine serves.
func (e *engine) Path() string { return e.path }

// Info returns runtime metadata for this engine.
func (e *engine) Info() Info { return Describe() }

// Summary reports the at-a-glance state of the database: the registered
// domains and projects, the work items counted by status, the items currently
// in progress or waiting for review and the size of the memory base.
func (e *engine) Summary(ctx context.Context, in SummaryInput) (Summary, error) {
	limit := in.ListLimit
	if limit <= 0 {
		limit = 20
	}
	domains, err := e.store.ListDomains(ctx)
	if err != nil {
		return Summary{}, err
	}
	projects, err := e.store.ListProjects(ctx)
	if err != nil {
		return Summary{}, err
	}

	summary := Summary{
		Name:            Describe().Name,
		ProtocolVersion: Describe().ProtocolVersion,
		DatabasePath:    e.path,
		GeneratedAt:     nowOf(e.clock),
		Domains:         make([]Domain, 0, len(domains)),
		Projects:        make([]Project, 0, len(projects)),
		WorkCounts:      map[string]int{},
	}
	for _, domain := range domains {
		summary.Domains = append(summary.Domains, domainFromStore(domain))
	}
	for _, project := range projects {
		summary.Projects = append(summary.Projects, projectFromStore(project))
	}

	counts, err := e.workCounts(ctx, in.ProjectID)
	if err != nil {
		return Summary{}, err
	}
	for status, count := range counts {
		summary.WorkCounts[status] = count
		summary.TotalWork += count
	}

	inProgress, err := e.ListWork(ctx, ListWorkInput{
		ProjectID: in.ProjectID,
		Statuses:  []string{string(work.StatusInProgress)},
		Limit:     limit,
	})
	if err != nil {
		return Summary{}, err
	}
	inReview, err := e.ListWork(ctx, ListWorkInput{
		ProjectID: in.ProjectID,
		Statuses:  []string{string(work.StatusReview)},
		Limit:     limit,
	})
	if err != nil {
		return Summary{}, err
	}
	summary.InProgress = inProgress
	summary.InReview = inReview

	db := e.store.ReadDB()
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM knowledge_entries`).Scan(&summary.KnowledgeTotal); err != nil {
		return Summary{}, fmt.Errorf("engine: count knowledge entries: %w", err)
	}
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM signals WHERE status = ?`, string(protocol.SignalStatusOpen),
	).Scan(&summary.SignalsOpen); err != nil {
		return Summary{}, fmt.Errorf("engine: count open signals: %w", err)
	}
	return summary, nil
}

// workCounts counts work items by status, optionally restricted to one project.
func (e *engine) workCounts(ctx context.Context, projectID string) (map[string]int, error) {
	query := `SELECT status, count(*) FROM work_items`
	args := []any{}
	if trimmed := strings.TrimSpace(projectID); trimmed != "" {
		query += ` WHERE project_id = ?`
		args = append(args, trimmed)
	}
	query += ` GROUP BY status`

	rows, err := e.store.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("engine: count work items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	counts := map[string]int{}
	for rows.Next() {
		var (
			status string
			count  int
		)
		if err := rows.Scan(&status, &count); err != nil {
			return nil, fmt.Errorf("engine: scan work count: %w", err)
		}
		counts[status] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("engine: count work items: %w", err)
	}
	return counts, nil
}

// Now returns the current time of the engine's clock.
func nowOf(clock Clock) time.Time {
	if clock == nil {
		return systemClock{}.Now()
	}
	return clock.Now().UTC()
}
